package authorize

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const (
	decisionApprove = "approve"
	decisionDeny    = "deny"
	errAccessDenied = "access_denied"
)

// The audit row an approval or a refusal writes.
const (
	actionDecide    = "authn.authorize.decide"
	outcomeApproved = "approved"
	outcomeDenied   = "denied"
)

func (p *product) mountConsentRoutes() {
	mount.Declared(p.mounter, authorizeReadRequestOperation, mountRel(pathRequest),
		authorizeReadRequestOperation.Handle(p.handleReadRequest))
	mount.Declared(p.mounter, authorizeDecideOperation, mountRel(pathRequest),
		authorizeDecideOperation.Handle(p.handleDecide))
}

func (p *product) handleReadRequest(ctx context.Context, in requestInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, browserSessionFault()
	}
	if _, err := p.browserSession(ctx, identity); err != nil {
		return nil, err
	}
	pending, err := p.store.readPending(ctx, in.ID)
	if err != nil {
		return nil, p.requestFailure(err)
	}
	tenants, err := p.tenantNames(ctx, identity.Account())
	if err != nil {
		return nil, p.unavailableFault()
	}
	return speedhttp.JSONReply(http.StatusOK, AuthnAuthorizeRequest{
		Client: AuthnAuthorizeClient{
			ID:            pending.ClientID,
			Name:          pending.ClientName,
			SelfDescribed: pending.SelfDescribed,
		},
		RedirectHost: hostOf(pending.RedirectURI),
		Resource:     pending.Resource,
		Tenants:      tenants,
	}), nil
}

func (p *product) handleDecide(ctx context.Context, in decideInput, _ *speedhttp.Meta) (speedhttp.Reply, error) {
	identity, ok := authn.FromContext(ctx)
	if !ok {
		return nil, browserSessionFault()
	}
	status, err := p.browserSession(ctx, identity)
	if err != nil {
		return nil, err
	}
	if in.Decision != decisionApprove && in.Decision != decisionDeny {
		return nil, badRequestFault()
	}
	tenant := ""
	if in.Decision == decisionApprove && in.Tenant != "" {
		tenant, err = p.bindTenant(ctx, identity.Account(), in.Tenant)
		if err != nil {
			return nil, err
		}
	}

	pending, err := p.store.takePending(ctx, in.ID)
	if err != nil {
		return nil, p.requestFailure(err)
	}

	if in.Decision == decisionDeny {
		p.auditDecision(ctx, identity, pending.ClientID, outcomeDenied, "")
		return speedhttp.JSONReply(http.StatusOK, AuthnAuthorizeRedirect{
			RedirectTo: clientRedirectURL(pending.RedirectURI, pending.State, p.addresses.Issuer,
				url.Values{"error": {errAccessDenied}}),
		}), nil
	}

	code, err := newOpaque()
	if err != nil {
		return nil, p.unavailableFault()
	}
	record := codeRecord{
		Phase:         phaseIssued,
		ClientID:      pending.ClientID,
		ClientName:    pending.ClientName,
		RedirectURI:   pending.RedirectURI,
		CodeChallenge: pending.CodeChallenge,
		Resource:      pending.Resource,
		BoundTenant:   tenant,
		Account:       identity.Account(),
		Methods:       slices.Clone(status.Methods),
		Assurance:     status.Assurance,
		IDPAssured:    status.IDPAssured,
		AuthTime:      status.AuthTime,
		Provider:      status.Provider,
		Attributes:    status.Attributes,
	}
	if err := p.store.writeCode(ctx, code, record); err != nil {
		p.logger.Warn(diagnosticPrefix+ModuleName+": the code record could not be written",
			slog.String("cause", err.Error()))
		return nil, p.unavailableFault()
	}
	p.auditDecision(ctx, identity, pending.ClientID, outcomeApproved, tenant)
	return speedhttp.JSONReply(http.StatusOK, AuthnAuthorizeRedirect{
		RedirectTo: clientRedirectURL(pending.RedirectURI, pending.State, p.addresses.Issuer,
			url.Values{"code": {code}}),
	}), nil
}

// browserSession reads the identity's session and requires a browser session.
// An impersonating identity never reaches the handler under the gateway, but a
// host's gateway may differ, so it is refused here too.
func (p *product) browserSession(ctx context.Context, identity authn.Identity) (authn.SessionStatus, error) {
	if identity.Impersonating() || identity.Session() == "" {
		return authn.SessionStatus{}, browserSessionFault()
	}
	status, err := p.sessions.Status(ctx, identity.Session())
	if err != nil {
		if errors.Is(err, authn.ErrSessionNotFound) {
			return authn.SessionStatus{}, browserSessionFault()
		}
		p.logger.Warn(diagnosticPrefix+ModuleName+": the session could not be read",
			slog.String("cause", err.Error()))
		return authn.SessionStatus{}, p.unavailableFault()
	}
	if !status.Active || status.Kind != authn.SessionBrowser {
		return authn.SessionStatus{}, browserSessionFault()
	}
	return status, nil
}

// tenantNames lists the names of the account's active memberships, sorted. A
// tenant the resolver cannot name is left out; no resolver names none.
func (p *product) tenantNames(ctx context.Context, account authn.AccountID) ([]string, error) {
	memberships, err := p.memberships.Tenants(ctx, account)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(memberships))
	if p.names == nil {
		return names, nil
	}
	for _, membership := range memberships {
		if !membership.Active {
			continue
		}
		name, err := p.names.TenantNameOf(ctx, membership.Tenant)
		if err != nil {
			return nil, err
		}
		if name != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// bindTenant resolves a tenant name and confirms the account is an effective
// member. A name that does not resolve, a missing directory and non-membership
// are one refusal, so the surface cannot be used to probe tenants.
func (p *product) bindTenant(ctx context.Context, account authn.AccountID, name string) (string, error) {
	if p.directory == nil {
		return "", tenantInvalidFault()
	}
	id, found, err := p.directory.TenantIDOf(ctx, name)
	if err != nil {
		p.logger.Warn(diagnosticPrefix+ModuleName+": the tenant directory could not answer",
			slog.String("cause", err.Error()))
		return "", p.unavailableFault()
	}
	if !found || id == "" {
		return "", tenantInvalidFault()
	}
	member, err := p.memberships.IsMember(ctx, account, id)
	if err != nil {
		p.logger.Warn(diagnosticPrefix+ModuleName+": the membership could not be read",
			slog.String("cause", err.Error()))
		return "", p.unavailableFault()
	}
	if !member {
		return "", tenantInvalidFault()
	}
	return id, nil
}

func (p *product) requestFailure(err error) error {
	if errors.Is(err, authn.ErrUnavailable) {
		return p.unavailableFault()
	}
	if errors.Is(err, authn.ErrAuthorizeRequestInvalid) {
		return fmt.Errorf("%w: %w", authn.ErrAuthorizeRequestInvalid,
			speedhttp.Fault{Status: http.StatusNotFound, Type: typePrefix + mount.CodeAuthorizeRequestInvalid})
	}
	return p.unavailableFault()
}

func (p *product) auditDecision(ctx context.Context, identity authn.Identity, clientID, outcome, tenant string) {
	if p.audit == nil {
		return
	}
	detail := map[string]string{"sid": string(identity.Session())}
	if tenant != "" {
		detail["tenant"] = tenant
	}
	if err := p.audit.Record(ctx, audit.Entry{
		Action:  actionDecide,
		Object:  clientID,
		Outcome: outcome,
		Detail:  detail,
	}); err != nil {
		p.meters.auditFailed(ctx)
		p.logger.Error(diagnosticPrefix+ModuleName+": the consent decision's audit row could not be written",
			slog.String("cause", err.Error()))
	}
}

func browserSessionFault() error {
	return fmt.Errorf("%w: %w", authn.ErrBrowserSessionRequired,
		speedhttp.Fault{Status: http.StatusForbidden, Type: typePrefix + mount.CodeBrowserSessionRequired})
}

func tenantInvalidFault() error {
	return fmt.Errorf("%w: %w", authn.ErrBoundTenantInvalid,
		speedhttp.Fault{Status: http.StatusBadRequest, Type: typePrefix + mount.CodeAuthorizeTenantInvalid})
}

func badRequestFault() error {
	return speedhttp.Fault{Status: http.StatusBadRequest, Type: typePrefix + mount.CodeBadRequest}
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}
