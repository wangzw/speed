package serviceaccount

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const (
	actionAccountCreate  = "authn.account.create"
	actionAccountUpdate  = "authn.account.update"
	actionAccountDisable = "authn.account.disable"
	actionAccountDelete  = "authn.account.delete"
	actionSecretCreate   = "authn.secret.create" //nolint:gosec // G101: an audit action name, not a credential.
	actionSecretRevoke   = "authn.secret.revoke" //nolint:gosec // G101: an audit action name, not a credential.

	outcomeSuccess = audit.OutcomeSuccess
	outcomeFailed  = audit.OutcomeFailed

	detailActionID = "action_id"
	detailTenant   = "tenant"
	detailKind     = "kind"
	detailSource   = "source"
	detailChange   = "change"
	detailSecretID = "secret_id"
)

// vocabulary declares the actions this module writes and the outcomes it
// defines. The authn.account.* actions share their keys with authn.admin, whose
// catalog carries their text.
func vocabulary() audit.Vocabulary {
	return audit.Vocabulary{
		Actions: []audit.ActionTerm{
			{Name: actionAccountCreate, TitleKey: actionAccountCreate + ".title"},
			{Name: actionAccountUpdate, TitleKey: actionAccountUpdate + ".title"},
			{Name: actionAccountDisable, TitleKey: actionAccountDisable + ".title"},
			{Name: actionAccountDelete, TitleKey: actionAccountDelete + ".title"},
			{Name: actionSecretCreate, TitleKey: actionSecretCreate + ".title"},
			{Name: actionSecretRevoke, TitleKey: actionSecretRevoke + ".title"},
			{Name: actionSecretExchange, TitleKey: actionSecretExchange + ".title"},
		},
		Outcomes: []audit.OutcomeTerm{
			{Name: exchangeOutcomeInvalid, TitleKey: ModuleName + ".outcome." + exchangeOutcomeInvalid, Kind: audit.OutcomeKindFailure},
			{Name: exchangeOutcomeRevoked, TitleKey: ModuleName + ".outcome." + exchangeOutcomeRevoked, Kind: audit.OutcomeKindFailure},
		},
	}
}

var errNotFound = errors.New("authn.serviceaccount: no such object")

type group struct {
	platform bool
	tenant   string
}

func platformGroup() group            { return group{platform: true, tenant: authn.SystemTenant} }
func tenantGroup(tenant string) group { return group{tenant: tenant} }

func (g group) readAction() authn.Action {
	if g.platform {
		return authn.ActionAccountRead
	}
	return authn.ActionTenantClientManage
}

func (g group) writeAction() authn.Action {
	if g.platform {
		return authn.ActionClientManage
	}
	return authn.ActionTenantClientManage
}

func (g group) withTenant(detail map[string]string) map[string]string {
	if !g.platform {
		return detail
	}
	detail[detailTenant] = authn.SystemTenant
	return detail
}

func authnFailure(status int, code string) error {
	return speedhttp.Fault{Status: status, Type: typePrefix + code}
}

func mandatory(action, object string, detail map[string]string) audit.Entry {
	if detail == nil {
		detail = map[string]string{}
	}
	return audit.Entry{Action: action, Object: object, Outcome: outcomeSuccess, Detail: detail}
}

func failedAudit(action, object, actionID string) audit.Entry {
	return audit.Entry{
		Action: action, Object: object, Outcome: outcomeFailed,
		Detail: map[string]string{detailActionID: actionID},
	}
}

func newActionID() string { return uuid.NewString() }

func (p *product) caller(ctx context.Context) (authn.Identity, error) {
	id, ok := authn.FromContext(ctx)
	if !ok {
		endpoint := ""
		if p.mounter != nil {
			endpoint = p.mounter.Endpoint()
		}
		return authn.Identity{}, speedhttp.Fault{
			Status: http.StatusUnauthorized,
			Headers: []speedhttp.HeaderValue{{
				Name: "WWW-Authenticate", Value: mount.UnauthorizedChallenge(endpoint),
			}},
		}
	}
	return id, nil
}

// admit applies the group's impersonation restriction and refuses every caller
// when no Decider is assembled.
func (p *product) admit(group group, id authn.Identity, restrictImpersonation bool) error {
	if (group.platform || restrictImpersonation) && id.Impersonating() {
		return authnFailure(http.StatusForbidden, mount.CodeImpersonationRestricted)
	}
	if p.decider == nil {
		return authnFailure(http.StatusForbidden, mount.CodeForbidden)
	}
	return nil
}

func (p *product) checkGroup(group group) error {
	if group.platform {
		return nil
	}
	if group.tenant == "" || group.tenant == authn.SystemTenant {
		return errNotFound
	}
	return nil
}

func (p *product) asks(ctx context.Context, d authn.Decision) error {
	allow, err := p.callDecider(ctx, d)
	switch {
	case err != nil:
		p.logger.Error("authn: "+ModuleName+": asking the Decider failed", slog.String("cause", err.Error()))
		return authnFailure(http.StatusServiceUnavailable, mount.CodeUnavailable)
	case !allow:
		return authnFailure(http.StatusForbidden, mount.CodeForbidden)
	}
	return nil
}

func (p *product) callDecider(ctx context.Context, d authn.Decision) (allow bool, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			allow, err = false, fmt.Errorf("%w: the Decider panicked", authn.ErrUnavailable)
		}
	}()
	allow, err = p.decider.Decide(ctx, d)
	if err != nil {
		return false, fmt.Errorf("%w: the Decider could not answer", authn.ErrUnavailable)
	}
	return allow, nil
}

func (p *product) gateSignup(ctx context.Context, id authn.Identity) error {
	actor := id.Actor()
	account, err := p.accounts.Get(ctx, actor)
	switch {
	case accountNotFound(err):
		return nil
	case err != nil:
		return p.faultUnavailable("reading the acting account", err)
	}
	if account.Kind != authn.KindUser {
		return nil
	}
	status, err := p.verification.SignupStateOf(ctx, actor)
	if err != nil {
		return p.faultUnavailable("reading the signup state", err)
	}
	if status.State == authn.SignupPending {
		return authnFailure(http.StatusForbidden, mount.CodeContactRequired)
	}
	return nil
}

func (p *product) freshLocalMulti() authn.Requirement {
	return authn.FreshLocalMulti(p.settings.recentWindow())
}

func (p *product) require(id authn.Identity, req authn.Requirement) error {
	if req == (authn.Requirement{}) {
		return nil
	}
	if id.Satisfies(req, p.now.Now()) {
		return nil
	}
	return stepUpRequired(id, req)
}

func stepUpRequired(id authn.Identity, r authn.Requirement) error {
	return speedhttp.Fault{
		Status: http.StatusUnauthorized,
		Type:   typePrefix + mount.CodeInsufficientUserAuthentication,
		Headers: []speedhttp.HeaderValue{{
			Name:  "WWW-Authenticate",
			Value: stepUpChallenge(id.Challenge(), r),
		}},
	}
}

const stepUpDescription = "A stronger or more recent authentication is required"

func stepUpChallenge(scheme string, r authn.Requirement) string {
	var b strings.Builder
	b.WriteString(challengeScheme(scheme))
	b.WriteString(` error="insufficient_user_authentication", error_description="`)
	b.WriteString(stepUpDescription)
	b.WriteString(`", acr_values="`)
	b.WriteString(strconv.Itoa(int(r.Assurance)))
	b.WriteByte('"')
	if r.MaxAge > 0 {
		b.WriteString(`, max_age="`)
		b.WriteString(strconv.FormatInt(int64((r.MaxAge+time.Second-1)/time.Second), 10))
		b.WriteByte('"')
	}
	return b.String()
}

func challengeScheme(scheme string) string {
	if scheme == "" {
		return "Bearer"
	}
	for i := 0; i < len(scheme); i++ {
		ch := scheme[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9',
			strings.IndexByte("!#$%&'*+-.^_`|~", ch) >= 0:
		default:
			return "Bearer"
		}
	}
	return scheme
}

func (p *product) auditRequired(ctx context.Context, e audit.Entry) error {
	if p.audit == nil {
		p.logger.Error("authn: "+ModuleName+": the mandatory audit row could not be written, so the action was not carried out",
			slog.String("action", e.Action), slog.String("cause", "no audit capability"))
		p.recordAuditFailure(ctx, true)
		return authnFailure(http.StatusServiceUnavailable, mount.CodeUnavailable)
	}
	if err := p.audit.Record(ctx, e); err != nil {
		p.logger.Error("authn: "+ModuleName+": the mandatory audit row could not be written, so the action was not carried out",
			slog.String("action", e.Action), slog.String("cause", err.Error()))
		p.recordAuditFailure(ctx, true)
		return authnFailure(http.StatusServiceUnavailable, mount.CodeUnavailable)
	}
	return nil
}

func (p *product) auditBestEffort(ctx context.Context, e audit.Entry) {
	if p.audit == nil {
		return
	}
	if err := p.audit.Record(ctx, e); err != nil {
		p.logger.Error("authn: "+ModuleName+": an audit row could not be written",
			slog.String("action", e.Action), slog.String("cause", err.Error()))
		p.recordAuditFailure(ctx, false)
	}
}

func (p *product) bad() error { return authnFailure(http.StatusBadRequest, mount.CodeBadRequest) }

func (p *product) faultUnavailable(op string, err error) error {
	if err != nil {
		p.logger.Error("authn: "+ModuleName+": "+op+" failed", slog.String("cause", err.Error()))
	}
	return authnFailure(http.StatusServiceUnavailable, mount.CodeUnavailable)
}

func (p *product) answer(op string, err error) error {
	switch {
	case errors.Is(err, authn.ErrAccountNotFound), errors.Is(err, authn.ErrInvalidAccountID),
		errors.Is(err, authn.ErrSecretNotFound):
		return errNotFound
	case errors.Is(err, authn.ErrInvalidArgument):
		return authnFailure(http.StatusBadRequest, mount.CodeBadRequest)
	case errors.Is(err, authn.ErrSecretExpiryRequired):
		return authnFailure(http.StatusBadRequest, mount.CodeSecretExpiryRequired)
	case errors.Is(err, authn.ErrSecretExpiryTooLong):
		return authnFailure(http.StatusBadRequest, mount.CodeSecretExpiryTooLong)
	case errors.Is(err, authn.ErrSecretEscalation):
		return authnFailure(http.StatusForbidden, mount.CodeSecretEscalation)
	case errors.Is(err, authn.ErrContactRequired):
		return authnFailure(http.StatusForbidden, mount.CodeContactRequired)
	case errors.Is(err, authn.ErrImpersonationRestricted):
		return authnFailure(http.StatusForbidden, mount.CodeImpersonationRestricted)
	case errors.Is(err, authn.ErrAccountExists):
		return authnFailure(http.StatusConflict, mount.CodeConflict)
	case errors.Is(err, authn.ErrCleanupIncomplete):
		return p.faultUnavailable(op, err)
	case errors.Is(err, authn.ErrUnavailable):
		return p.faultUnavailable(op, err)
	default:
		return p.faultUnavailable(op, err)
	}
}

func (p *product) replyFailure(op string, err error) (speedhttp.Reply, error) {
	mapped := p.answer(op, err)
	if errors.Is(mapped, errNotFound) {
		return speedhttp.EmptyReply(http.StatusNotFound), nil
	}
	return nil, mapped
}

func (p *product) ownedAccount(ctx context.Context, group group, rawID string) (authn.ServiceAccount, error) {
	sa, err := p.ServiceAccount(ctx, authn.AccountID(rawID))
	if errors.Is(err, authn.ErrAccountNotFound) {
		return authn.ServiceAccount{}, errNotFound
	}
	if err != nil {
		return authn.ServiceAccount{}, err
	}
	if sa.Tenant != group.tenant {
		return authn.ServiceAccount{}, errNotFound
	}
	return sa, nil
}

func (p *product) ownedSecret(ctx context.Context, accountID, secretID string) error {
	_, found, err := p.secretRowByID(ctx, authn.AccountID(accountID), secretID)
	if err != nil {
		return err
	}
	if !found {
		return errNotFound
	}
	return nil
}

func (p *product) tenantName(ctx context.Context, id string) string {
	if p.names == nil {
		return ""
	}
	name, err := p.names.TenantNameOf(ctx, id)
	if err != nil {
		p.logger.Error("authn: "+ModuleName+": the tenant name could not be read",
			slog.String("cause", err.Error()))
		return ""
	}
	return name
}

func accountView(account authn.Account, tenantName string) AuthnServiceAccount {
	return AuthnServiceAccount{
		ID:          string(account.ID),
		Tenant:      tenantName,
		DisplayName: account.DisplayName,
		Status:      account.Status.String(),
		CreatedAt:   account.CreatedAt.UTC(),
	}
}

func (p *product) serviceAccountView(ctx context.Context, sa authn.ServiceAccount) AuthnServiceAccount {
	return accountView(sa.Account, p.tenantName(ctx, sa.Tenant))
}

type issuerNames struct {
	displayName string
	username    string
}

func (p *product) issuerNamesOf(ctx context.Context, secrets []authn.ServiceSecretInfo) map[authn.AccountID]issuerNames {
	names := make(map[authn.AccountID]issuerNames, len(secrets))
	live := make([]authn.AccountID, 0, len(secrets))
	seen := make(map[authn.AccountID]bool, len(secrets))
	for _, item := range secrets {
		if item.IssuedBy == "" || seen[item.IssuedBy] {
			continue
		}
		seen[item.IssuedBy] = true
		account, err := p.accounts.Get(ctx, item.IssuedBy)
		switch {
		case accountNotFound(err):
			continue
		case err != nil:
			p.logger.Error("authn: "+ModuleName+": the issuer's display name could not be read, so the view names no issuer",
				slog.String("secret", item.ID), slog.String("cause", err.Error()))
			continue
		}
		names[item.IssuedBy] = issuerNames{displayName: account.DisplayName}
		live = append(live, item.IssuedBy)
	}
	if len(live) == 0 {
		return names
	}
	identifiers, err := p.accounts.IdentifiersMany(ctx, live)
	if err != nil {
		p.logger.Error("authn: "+ModuleName+": the issuers' usernames could not be read, so the views name no username",
			slog.Int("issuers", len(live)), slog.String("cause", err.Error()))
		return names
	}
	for id, list := range identifiers {
		for _, identifier := range list {
			if identifier.Kind == authn.IdentifierUsername {
				names[id] = issuerNames{displayName: names[id].displayName, username: identifier.Value}
				break
			}
		}
	}
	return names
}

func nullableUTC(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	value := utc(t)
	return &value
}

func secretStatus(info authn.ServiceSecretInfo, now time.Time) string {
	if !info.RevokedAt.IsZero() {
		return "revoked"
	}
	if !info.ExpiresAt.IsZero() && !info.ExpiresAt.After(now) {
		return "expired"
	}
	return "active"
}

func secretViewOf(info authn.ServiceSecretInfo, names map[authn.AccountID]issuerNames, now time.Time) AuthnServiceAccountSecret {
	issuer := names[info.IssuedBy]
	return AuthnServiceAccountSecret{
		ID:               info.ID,
		Label:            info.Label,
		IssuedByName:     issuer.displayName,
		IssuedByUsername: issuer.username,
		CreatedAt:        info.CreatedAt.UTC(),
		ExpiresAt:        nullableUTC(info.ExpiresAt),
		LastUsedAt:       nullableUTC(info.LastUsedAt),
		Status:           secretStatus(info, now),
	}
}

func (p *product) secretList(ctx context.Context, secrets []authn.ServiceSecretInfo) AuthnServiceAccountSecretList {
	names := p.issuerNamesOf(ctx, secrets)
	now := p.now.Now()
	entries := make([]AuthnServiceAccountSecret, 0, len(secrets))
	for _, info := range secrets {
		entries = append(entries, secretViewOf(info, names, now))
	}
	return AuthnServiceAccountSecretList{Entries: entries}
}

func (p *product) issuedView(ctx context.Context, info authn.ServiceSecretInfo, secret string) AuthnServiceAccountSecretIssued {
	names := p.issuerNamesOf(ctx, []authn.ServiceSecretInfo{info})
	base := secretViewOf(info, names, p.now.Now())
	return AuthnServiceAccountSecretIssued{
		ID:               base.ID,
		Label:            base.Label,
		IssuedByName:     base.IssuedByName,
		IssuedByUsername: base.IssuedByUsername,
		CreatedAt:        base.CreatedAt,
		ExpiresAt:        base.ExpiresAt,
		LastUsedAt:       base.LastUsedAt,
		Status:           base.Status,
		Secret:           secret,
	}
}

func secretInfoOf(row secretRow) authn.ServiceSecretInfo {
	return authn.ServiceSecretInfo{
		ID:         row.ID,
		Label:      row.Label,
		IssuedBy:   authn.AccountID(row.IssuedBy),
		CreatedAt:  utc(row.CreatedAt),
		ExpiresAt:  timeOrZero(row.ExpiresAt),
		RevokedAt:  timeOrZero(row.RevokedAt),
		LastUsedAt: timeOrZero(row.LastUsedAt),
	}
}

func guardedIn(m mount.Mounter, scope speedhttp.Scope) func(speedhttp.Declared, string, gin.HandlerFunc, ...mount.Option) {
	return func(operation speedhttp.Declared, rel string, h gin.HandlerFunc, opts ...mount.Option) {
		mount.Declared(m, operation, rel, h, append(opts, mount.InScope(scope))...)
	}
}

func mountRel(declared string) string {
	spec, scope := platformSpec, speedhttp.ScopeSystem
	if strings.HasPrefix(declared, "/:tenant/") {
		spec, scope = tenantsSpec, speedhttp.ScopeTenants
	}
	base := mount.DefaultBaseFor(scope)
	relative, err := mount.RelativePath(base, spec.ResolvePath(declared))
	if err != nil {
		panic("authn: " + ModuleName + ": the declared route " + declared +
			" is not under the capability's mounted path " + base)
	}
	return relative
}

func tenantSystemGuard(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Param("tenant") == authn.SystemTenant {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		next(c)
	}
}

func (p *product) mountRoutes() {
	if p.mounter == nil {
		return
	}
	platform := guardedIn(p.mounter, speedhttp.ScopeSystem)
	platform(platformAccountListOperation, mountRel(platformAccountListOperation.Path),
		platformAccountListOperation.Handle(p.handleAccountList))
	platform(platformAccountCreateOperation, mountRel(platformAccountCreateOperation.Path),
		mount.GuardBody(nil, platformAccountCreateOperation.Handle(p.handleAccountCreate)))
	platform(platformAccountGetOperation, mountRel(platformAccountGetOperation.Path),
		platformAccountGetOperation.Handle(p.handleAccountGet))
	platform(platformAccountPatchOperation, mountRel(platformAccountPatchOperation.Path),
		mount.GuardBody(nil, platformAccountPatchOperation.Handle(p.handleAccountPatch)))
	platform(platformAccountDeleteOperation, mountRel(platformAccountDeleteOperation.Path),
		platformAccountDeleteOperation.Handle(p.handleAccountDelete))
	platform(platformAccountStatusOperation, mountRel(platformAccountStatusOperation.Path),
		mount.GuardBody(nil, platformAccountStatusOperation.Handle(p.handleAccountStatus)))
	platform(platformSecretListOperation, mountRel(platformSecretListOperation.Path),
		platformSecretListOperation.Handle(p.handleSecretList))
	platform(platformSecretCreateOperation, mountRel(platformSecretCreateOperation.Path),
		mount.GuardBody(nil, platformSecretCreateOperation.Handle(p.handleSecretCreate)))
	platform(platformSecretRevokeOperation, mountRel(platformSecretRevokeOperation.Path),
		platformSecretRevokeOperation.Handle(p.handleSecretRevoke))

	tenant := guardedIn(p.mounter, speedhttp.ScopeTenants)
	tenant(tenantAccountListOperation, mountRel(tenantAccountListOperation.Path),
		tenantSystemGuard(tenantAccountListOperation.Handle(p.handleTenantAccountList)), mount.Impersonable())
	tenant(tenantAccountCreateOperation, mountRel(tenantAccountCreateOperation.Path),
		tenantSystemGuard(mount.GuardBody(nil, tenantAccountCreateOperation.Handle(p.handleTenantAccountCreate))), mount.Impersonable())
	tenant(tenantAccountGetOperation, mountRel(tenantAccountGetOperation.Path),
		tenantSystemGuard(tenantAccountGetOperation.Handle(p.handleTenantAccountGet)), mount.Impersonable())
	tenant(tenantAccountPatchOperation, mountRel(tenantAccountPatchOperation.Path),
		tenantSystemGuard(mount.GuardBody(nil, tenantAccountPatchOperation.Handle(p.handleTenantAccountPatch))), mount.Impersonable())
	tenant(tenantAccountDeleteOperation, mountRel(tenantAccountDeleteOperation.Path),
		tenantSystemGuard(tenantAccountDeleteOperation.Handle(p.handleTenantAccountDelete)), mount.Impersonable())
	tenant(tenantAccountStatusOperation, mountRel(tenantAccountStatusOperation.Path),
		tenantSystemGuard(mount.GuardBody(nil, tenantAccountStatusOperation.Handle(p.handleTenantAccountStatus))), mount.Impersonable())
	tenant(tenantSecretListOperation, mountRel(tenantSecretListOperation.Path),
		tenantSystemGuard(tenantSecretListOperation.Handle(p.handleTenantSecretList)), mount.Impersonable())
	tenant(tenantSecretCreateOperation, mountRel(tenantSecretCreateOperation.Path),
		tenantSystemGuard(mount.GuardBody(nil, tenantSecretCreateOperation.Handle(p.handleTenantSecretCreate))), mount.Impersonable())
	tenant(tenantSecretRevokeOperation, mountRel(tenantSecretRevokeOperation.Path),
		tenantSystemGuard(tenantSecretRevokeOperation.Handle(p.handleTenantSecretRevoke)), mount.Impersonable())
}
