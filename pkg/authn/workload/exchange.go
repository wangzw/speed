package workload

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/model"
)

// The token exchange's fixed values: the access token type it answers with and
// the subject token types it accepts. An actor token is not supported.
const (
	issuedAccessTokenType   = "urn:ietf:params:oauth:token-type:access_token" //nolint:gosec // G101: an OAuth token-type URN, not a credential.
	subjectTokenTypeJWT     = "urn:ietf:params:oauth:token-type:jwt"          //nolint:gosec // G101: an OAuth token-type URN, not a credential.
	subjectTokenTypeIDToken = "urn:ietf:params:oauth:token-type:id_token"     //nolint:gosec // G101: an OAuth token-type URN, not a credential.
)

// writeTimeout bounds the writes that must outlive the request: the audit row of
// an exchange and the revocation of a session whose token was not issued.
const writeTimeout = 5 * time.Second

// exchange serves the token exchange: it checks the form, verifies the identity
// token, asks the host's resolver which account acts, and creates a workload
// session and an access token from the grant. It returns the handler's sentinels
// so the token endpoint maps each failure to its OAuth error.
func (p *product) exchange(ctx context.Context, r grant.Request) (grant.Response, error) {
	form := r.Form
	if err := checkExchangeForm(form); err != nil {
		return grant.Response{}, err
	}
	if target := form.Get("resource"); target != "" && !p.addresses.Within(target) {
		return grant.Response{}, fmt.Errorf("%w: resource is not an address within the audience", authn.ErrInvalidTarget)
	}
	if target := form.Get("audience"); target != "" && !p.addresses.Within(target) {
		return grant.Response{}, fmt.Errorf("%w: audience is not an address within the audience", authn.ErrInvalidTarget)
	}

	workload, err := p.verifier.verify(ctx, form.Get("subject_token"))
	if err != nil {
		p.record(ctx, outcomeOfVerification(err), nil, "")
		return grant.Response{}, err
	}

	decision, err := p.resolver.Resolve(ctx, workload)
	if err != nil {
		if errors.Is(err, authn.ErrWorkloadRejected) {
			p.record(ctx, outcomeRejected, &workload, "")
			return grant.Response{}, fmt.Errorf("%w: the host rejected the workload", authn.ErrWorkloadRejected)
		}
		return grant.Response{}, fmt.Errorf("%w: the host's resolver is unavailable: %s", authn.ErrUnavailable, err.Error())
	}

	resolved, err := p.serviceAccounts.ServiceAccount(ctx, decision.Account)
	switch {
	case errors.Is(err, authn.ErrAccountNotFound), errors.Is(err, authn.ErrInvalidAccountID):
		p.record(ctx, outcomeAccount, &workload, decision.Account)
		return grant.Response{}, fmt.Errorf("%w: the account the host returned is not an enabled service account",
			authn.ErrWorkloadRejected)
	case err != nil:
		return grant.Response{}, fmt.Errorf("%w: reading the service account: %s", authn.ErrUnavailable, err.Error())
	case resolved.Account.Kind != authn.KindService || resolved.Account.Status != authn.StatusActive:
		p.record(ctx, outcomeAccount, &workload, decision.Account)
		return grant.Response{}, fmt.Errorf("%w: the account the host returned is not an enabled service account",
			authn.ErrWorkloadRejected)
	}
	if !model.TenantShaped(resolved.Tenant) {
		return grant.Response{}, fmt.Errorf("%s%s: the service account's owning tenant is not tenant-shaped",
			diagnosticPrefix, ModuleName)
	}

	attributes, err := bindAttributes(decision)
	if err != nil {
		return grant.Response{}, err
	}

	ttl := p.accessTTL()
	now := p.now()
	issued, err := p.sessions.Create(ctx, authn.NewSession{
		Account:     decision.Account,
		Kind:        authn.SessionWorkload,
		Methods:     []authn.Method{authn.MethodWorkload},
		Assurance:   authn.AssuranceSingle,
		AuthTime:    now,
		Attributes:  attributes,
		Client:      r.Client,
		BoundTenant: resolved.Tenant,
		AbsoluteTTL: ttl,
	})
	if err != nil {
		return grant.Response{}, err
	}

	access, err := p.tokens.Issue(ctx, authn.IssueToken{
		Account:     decision.Account,
		Session:     issued.ID,
		Methods:     []authn.Method{authn.MethodWorkload},
		Assurance:   authn.AssuranceSingle,
		AuthTime:    now,
		BoundTenant: resolved.Tenant,
		ClientID:    string(decision.Account),
		TTL:         ttl,
	})
	if err != nil {
		p.revokeIssued(ctx, issued.ID)
		return grant.Response{}, fmt.Errorf("issuing the access token: %w", err)
	}

	p.record(ctx, outcomeSuccess, &workload, decision.Account)
	return grant.Response{Access: access, IssuedType: issuedAccessTokenType}, nil
}

// checkExchangeForm holds the request to the fields the exchange reads.
func checkExchangeForm(form url.Values) error {
	if form.Get("subject_token") == "" {
		return fmt.Errorf("%w: subject_token is missing", grant.ErrInvalidRequest)
	}
	switch form.Get("subject_token_type") {
	case subjectTokenTypeJWT, subjectTokenTypeIDToken:
	default:
		return fmt.Errorf("%w: subject_token_type is not a type the exchange accepts", grant.ErrInvalidRequest)
	}
	if requested := form.Get("requested_token_type"); requested != "" && requested != issuedAccessTokenType {
		return fmt.Errorf("%w: requested_token_type is not the access token type", grant.ErrInvalidRequest)
	}
	if form.Get("actor_token") != "" {
		return fmt.Errorf("%w: actor_token is not supported", grant.ErrInvalidRequest)
	}
	return nil
}

// outcomeOfVerification names the rejection an identity token's failure falls
// into: an undeclared issuer, or any other refusal of the token itself. An
// unreachable issuer and a cancelled request name no outcome, so they write no
// audit row.
func outcomeOfVerification(err error) string {
	switch {
	case errors.Is(err, errIssuerNotDeclared):
		return outcomeIssuer
	case errors.Is(err, authn.ErrTokenInvalid):
		return outcomeToken
	default:
		return ""
	}
}

// bindAttributes prefixes the host's attribute keys and holds them to what a
// workload session carries. A violation is the host's defect: it is a plain
// error, which the token endpoint answers with temporarily_unavailable and logs
// at Error.
func bindAttributes(g authn.WorkloadGrant) (map[string]string, error) {
	attributes := make(map[string]string, len(g.Attributes))
	for key, value := range g.Attributes {
		attributes[authn.ReservedPrefixWorkload+key] = value
	}
	if err := model.CheckWorkloadAttributes(attributes); err != nil {
		return nil, fmt.Errorf("%s%s: the host returned attributes outside what a workload session holds: %w",
			diagnosticPrefix, ModuleName, err)
	}
	return attributes, nil
}

// revokeIssued ends a session whose access token was not issued, best effort, on
// a context detached from the request.
func (p *product) revokeIssued(ctx context.Context, id authn.SessionID) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	if err := p.sessions.Revoke(writeCtx, id, authn.ReasonIssueFailed); err != nil {
		p.logger.Warn(diagnosticPrefix+ModuleName+": a session whose token was not issued could not be revoked",
			slog.String("cause", err.Error()))
	}
}
