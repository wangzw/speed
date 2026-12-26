package token

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/bearer"
)

// schemeBearer is the one Authorization scheme this backend takes whole; a token
// arrives only under it.
const schemeBearer = "bearer"

// maxTokenLen is the longest an access token may be, in bytes, checked before it
// is parsed: go-jose has a disclosed malformed-input panic, and this limit with
// the gateway's recover is what contains it.
const maxTokenLen = 8192

// maxTokenLifetime is the longest interval an access token may claim between its
// issue and its expiry. It is the access-ttl setting's own upper bound, and the
// backend refuses a token whose exp - iat is past it whatever was configured.
const maxTokenLifetime = accessTTLUpperBound

// verifyClaims is the claim set of an access token. It is decoded by
// signedToken.validate, which checks the signature and the library's standard
// claims first; the rules the library leaves out are checkRequiredClaims'.
type verifyClaims struct {
	Issuer    string   `json:"iss"`
	Subject   string   `json:"sub"`
	Audience  []string `json:"aud"`
	Expiry    *int64   `json:"exp"`
	NotBefore *int64   `json:"nbf"`
	IssuedAt  *int64   `json:"iat"`
	ID        string   `json:"jti"`
	Session   string   `json:"sid"`

	Methods   []string `json:"amr"`
	Assurance string   `json:"acr"`
	AuthTime  *int64   `json:"auth_time"`

	ClientID string `json:"client_id"`

	// Tenant is the bound tenant the token was issued for. When the session row
	// is read it must equal the row's bound tenant, one side empty included; it
	// is the identity's bound tenant only in the stateless mode, where the row is
	// not read.
	Tenant string `json:"tenant"`

	// The impersonation claims, present only on an impersonation token. imp_tenant
	// is not read here; the scope comes from the impersonation record.
	Actor *actorClaim `json:"act"`
	Imp   string      `json:"imp"`
}

func (p *product) Name() string { return backendName }

// Accepts declares what this backend takes and what it may hand back: the bearer
// scheme, accounts of the library namespace, and impersonation and SSO facts an
// access token can carry. It claims no cookie.
func (p *product) Accepts() authn.Accepts {
	return authn.Accepts{
		Schemes:       []string{schemeBearer},
		Accounts:      "",
		Impersonation: true,
		SSO:           true,
	}
}

// Challenge writes this backend's part of a 401. With a refused token it adds
// error="invalid_token" as RFC 6750 and RFC 9068 require; realm is already escaped
// by the gateway.
func (p *product) Challenge(realm string, rejected bool) []string {
	value := `Bearer realm="` + realm + `"`
	if rejected {
		value += `, error="invalid_token"`
	}
	return []string{value}
}

// Verify checks one bearer credential. A credential that starts with a
// registered prefix goes whole to its registrant and skips JWT parsing; any
// other credential is checked as an access token from its length and shape
// through the local key, signature, standard claims, account, session and
// impersonation record. A failing step denies, and an unreachable store is
// never a pass.
func (p *product) Verify(ctx context.Context, c authn.Credential) authn.Verdict {
	if len(c.Value) > maxTokenLen {
		return p.deny(ctx, slog.LevelInfo, "the token is longer than the limit")
	}
	if h, ok := p.prefixHandler(c.Value); ok {
		return p.verifyPresented(ctx, c, h)
	}
	if strings.Count(c.Value, ".") != 2 {
		return p.deny(ctx, slog.LevelInfo, "the token is not three segments")
	}

	// Parsed under the configured algorithms only, with a kid and an access-token
	// typ required and any critical extension refused. A header pointing at key
	// material elsewhere is never used: the key comes from the local set alone.
	st, err := parseSigned(c.Value, p.keys.algorithms)
	if err != nil {
		return p.deny(ctx, slog.LevelInfo, "the token does not parse under the configured algorithms",
			slog.Any("error", err))
	}
	kid := st.headerKID()
	if kid == "" {
		return p.deny(ctx, slog.LevelInfo, "the token carries no kid")
	}
	typ, present := st.headerType()
	if !present || !isAccessTokenType(typ) {
		return p.deny(ctx, slog.LevelInfo, "the token's typ is not an access token", slog.String("typ", typ))
	}
	if st.criticalHeader() {
		return p.deny(ctx, slog.LevelInfo, "the token names a critical header extension")
	}

	key, ok := p.keys.lookup(kid)
	if !ok {
		return p.deny(ctx, slog.LevelInfo, "the token's kid is not in the configured key set")
	}
	if st.headerAlgorithm() != key.alg {
		return p.deny(ctx, slog.LevelInfo, "the token's algorithm is not the one its key carries")
	}

	now := p.clock.Now()
	var vc verifyClaims
	if verr := st.validate(key.pub, &vc, p.cfg.issuer, p.cfg.audience, now, p.settings.leeway()); verr != nil {
		return p.deny(ctx, slog.LevelInfo, "the token's signature or standard claims do not hold",
			slog.Any("error", verr))
	}

	if refused := p.checkRequiredClaims(ctx, vc); refused != nil {
		return *refused
	}
	sub := authn.AccountID(vc.Subject)

	// The account snapshot through the cache, so an unreachable database still
	// serves an identity read within check-ttl. The account must be enabled and the
	// token not issued before its valid-after instant.
	acct, err := p.accountFor(ctx, sub)
	switch {
	case errors.Is(err, authn.ErrAccountNotFound):
		return p.deny(ctx, slog.LevelInfo, "the account does not exist")
	case err != nil:
		return p.denyUnavailable(ctx, "reading the account snapshot", err)
	}
	if acct.Status != authn.StatusActive {
		return p.deny(ctx, slog.LevelInfo, "the account is not enabled")
	}
	if time.Unix(*vc.IssuedAt, 0).Unix() < acct.ValidAfter.Unix() {
		return p.deny(ctx, slog.LevelInfo, "the token was issued before the account's valid-after instant")
	}

	return p.authenticate(ctx, vc, sub, acct)
}

func (p *product) verifyPresented(ctx context.Context, c authn.Credential, h bearer.Handler) authn.Verdict {
	presented, err := h(ctx, c.Value, authn.ClientInfo{IP: c.Peer})
	if err != nil {
		switch {
		case errors.Is(err, authn.ErrTokenInvalid):
			return p.deny(ctx, slog.LevelInfo, "the bearer prefix handler refused the credential", slog.Any("error", err))
		case errors.Is(err, authn.ErrUnavailable):
			return p.denyUnavailable(ctx, "asking the bearer prefix handler", err)
		default:
			p.logger.Log(ctx, slog.LevelError,
				diagnosticPrefix+ModuleName+": the bearer prefix handler returned an error outside its sentinels",
				slog.Any("error", err))
			return authn.Unavailable(fmt.Errorf("%w: the bearer prefix handler failed", authn.ErrUnavailable))
		}
	}
	if presented.Account == "" || presented.Session == "" || presented.BoundTenant == "" {
		p.logger.Log(ctx, slog.LevelError,
			diagnosticPrefix+ModuleName+": the bearer prefix handler returned no error and an empty account, session or bound tenant")
		return authn.Unavailable(fmt.Errorf("%w: the bearer prefix handler returned an incomplete presentation",
			authn.ErrUnavailable))
	}

	acct, err := p.accountFor(ctx, presented.Account)
	switch {
	case errors.Is(err, authn.ErrAccountNotFound):
		return p.deny(ctx, slog.LevelInfo, "the account does not exist")
	case err != nil:
		return p.denyUnavailable(ctx, "reading the account snapshot", err)
	}
	if acct.Status != authn.StatusActive {
		return p.deny(ctx, slog.LevelInfo, "the account is not enabled")
	}

	boundTenant := presented.BoundTenant
	var established time.Time
	if p.settings.checkSession() {
		if p.sessions == nil {
			return p.deny(ctx, slog.LevelError, "the session check is on and no session capability is present")
		}
		s, err := p.sessions.Status(ctx, presented.Session)
		switch {
		case errors.Is(err, authn.ErrSessionNotFound):
			return p.deny(ctx, slog.LevelInfo, "the session does not exist")
		case err != nil:
			return p.denyUnavailable(ctx, "reading the session", err)
		}
		if !s.Active {
			return p.deny(ctx, slog.LevelInfo, "the session is not valid")
		}
		if s.Kind != authn.SessionService {
			return p.deny(ctx, slog.LevelInfo, "a presented service secret names a session that is not a service session")
		}
		if s.Account != presented.Account {
			return p.deny(ctx, slog.LevelInfo, "the session belongs to another account")
		}
		if s.BoundTenant != presented.BoundTenant {
			return p.deny(ctx, slog.LevelInfo, "the session's bound tenant differs from the presented one")
		}
		boundTenant = s.BoundTenant
		established = s.CreatedAt
	}

	return authn.Authenticated(authn.Principal{
		Account:       presented.Account,
		Session:       presented.Session,
		Methods:       []authn.Method{authn.MethodClientSecret},
		Assurance:     authn.AssuranceSingle,
		AuthTime:      p.clock.Now(),
		EstablishedAt: established,
		BoundTenant:   boundTenant,
		Attributes:    principalAttributes(acct.Attributes, nil),
	})
}

// checkRequiredClaims applies the standard-claim rules the library omits: exp, iat,
// jti, sub, sid and client_id are required, the lifetime is bounded, and the
// subject must be a well-formed account identifier.
func (p *product) checkRequiredClaims(ctx context.Context, vc verifyClaims) *authn.Verdict {
	if vc.Expiry == nil || vc.IssuedAt == nil {
		v := p.deny(ctx, slog.LevelError, "the token carries no exp or no iat, which the bridge requires")
		return &v
	}
	if vc.ID == "" {
		v := p.deny(ctx, slog.LevelError, "the token carries no jti")
		return &v
	}
	if vc.Session == "" {
		v := p.deny(ctx, slog.LevelError, "the token carries no sid")
		return &v
	}
	if vc.Subject == "" {
		v := p.deny(ctx, slog.LevelError, "the token carries no sub")
		return &v
	}
	if exp, iat := time.Unix(*vc.Expiry, 0), time.Unix(*vc.IssuedAt, 0); exp.Sub(iat) > maxTokenLifetime {
		v := p.deny(ctx, slog.LevelError, "the token's lifetime is longer than the limit")
		return &v
	}
	if _, err := authn.ParseAccountID(vc.Subject); err != nil {
		v := p.deny(ctx, slog.LevelError, "the sub is not a well-formed account identifier")
		return &v
	}
	if vc.ClientID == "" {
		v := p.deny(ctx, slog.LevelError, "the token carries no client_id")
		return &v
	}
	return nil
}

// authenticate runs the session and impersonation steps and builds the principal
// the token's kind calls for. The impersonation step runs whenever the token names
// a record, whatever check-session says; an absent capability refuses.
func (p *product) authenticate(ctx context.Context, vc verifyClaims, sub authn.AccountID, acct authn.Account) authn.Verdict {
	sid := authn.SessionID(vc.Session)
	service := slices.Contains(vc.Methods, string(authn.MethodClientSecret))
	workload := slices.Contains(vc.Methods, string(authn.MethodWorkload))
	if service && vc.Tenant == "" {
		return p.deny(ctx, slog.LevelInfo, "a service token carries no bound tenant")
	}
	if service && !p.serviceTokensAllowed() {
		return p.deny(ctx, slog.LevelInfo, "service tokens are refused while no client_credentials handler is registered")
	}
	impersonation := vc.Imp != ""
	var actor authn.AccountID
	if vc.Actor != nil {
		actor = authn.AccountID(vc.Actor.Subject)
	}

	var status authn.SessionStatus
	haveSession := false
	if p.settings.checkSession() {
		if p.sessions == nil {
			return p.deny(ctx, slog.LevelError, "the session check is on and no session capability is present")
		}
		s, err := p.sessions.Status(ctx, sid)
		switch {
		case errors.Is(err, authn.ErrSessionNotFound):
			return p.deny(ctx, slog.LevelInfo, "the session does not exist")
		case err != nil:
			return p.denyUnavailable(ctx, "reading the session", err)
		}
		if !s.Active {
			return p.deny(ctx, slog.LevelInfo, "the session is not valid")
		}
		owner := sub
		if impersonation {
			owner = actor
		}
		if s.Account != owner {
			return p.deny(ctx, slog.LevelInfo, "the session belongs to another account")
		}
		if service && s.Kind != authn.SessionService {
			return p.deny(ctx, slog.LevelInfo, "a service-account token names a session that is not a service session")
		}
		if workload && s.Kind != authn.SessionWorkload {
			return p.deny(ctx, slog.LevelInfo, "a workload token names a session that is not a workload session")
		}
		if vc.Tenant != s.BoundTenant {
			return p.deny(ctx, slog.LevelInfo, "the token's tenant claim differs from the session's bound tenant")
		}
		status = s
		haveSession = true
	}

	var grant authn.ImpersonationGrant
	if impersonation {
		if p.impersonation == nil {
			return p.deny(ctx, slog.LevelError,
				"the token names an impersonation record and no impersonation capability is present")
		}
		g, active, err := p.activeGrant(ctx, vc.Imp)
		if err != nil {
			return p.denyUnavailable(ctx, "asking whether the impersonation record holds", err)
		}
		if !active {
			return p.deny(ctx, slog.LevelInfo, "the impersonation record is not valid")
		}
		if g.Actor != actor {
			return p.deny(ctx, slog.LevelInfo, "the impersonation record's actor is not the token's actor")
		}
		if g.Target != sub {
			return p.deny(ctx, slog.LevelInfo, "the impersonation record's target is not the token's subject")
		}
		grant = g
	}

	principal := authn.Principal{Account: sub, Session: sid}
	switch {
	case impersonation:
		// The identity is the target's; the actor and tenant come from the record,
		// never from the imp_tenant claim. Authentication facts are the operator
		// session's own.
		principal.Actor = actor
		principal.Scope = grant.Tenant
		if haveSession {
			principal.Methods = slices.Clone(status.Methods)
			principal.AuthTime = status.AuthTime
			principal.Assurance = status.Assurance
			principal.IDPAssured = status.IDPAssured
			principal.Provider = status.Provider
		} else {
			principal.Methods = methodsOf(vc.Methods)
			principal.AuthTime = authTimeOf(vc)
			principal.Assurance = assuranceOf(vc.Assurance)
		}
		principal.Attributes = principalAttributes(acct.Attributes, nil)
	case service:
		principal.Methods = []authn.Method{authn.MethodClientSecret}
		principal.Assurance = authn.AssuranceSingle
		principal.AuthTime = time.Unix(*vc.IssuedAt, 0)
		if haveSession {
			principal.BoundTenant = status.BoundTenant
		} else {
			principal.BoundTenant = vc.Tenant
		}
		principal.Attributes = principalAttributes(acct.Attributes, nil)
	case workload:
		principal.Methods = []authn.Method{authn.MethodWorkload}
		principal.Assurance = authn.AssuranceSingle
		if haveSession {
			principal.AuthTime = status.AuthTime
			principal.Attributes = principalAttributes(acct.Attributes, status.Attributes)
			principal.BoundTenant = status.BoundTenant
		} else {
			principal.AuthTime = authTimeOf(vc)
			principal.Attributes = principalAttributes(acct.Attributes, nil)
			principal.BoundTenant = vc.Tenant
		}
	default:
		if haveSession {
			principal.Methods = slices.Clone(status.Methods)
			principal.Assurance = status.Assurance
			principal.IDPAssured = status.IDPAssured
			principal.AuthTime = status.AuthTime
			principal.Provider = status.Provider
			principal.BoundTenant = status.BoundTenant
			principal.Attributes = principalAttributes(acct.Attributes, status.Attributes)
		} else {
			principal.Methods = methodsOf(vc.Methods)
			principal.Assurance = assuranceOf(vc.Assurance)
			principal.AuthTime = authTimeOf(vc)
			principal.BoundTenant = vc.Tenant
			principal.Attributes = principalAttributes(acct.Attributes, nil)
		}
	}

	if haveSession {
		principal.EstablishedAt = status.CreatedAt
	}

	// The gateway stamps AssuranceNone as a single factor, but a principal this
	// backend hands over carries a stated level and a method set.
	if principal.Assurance == authn.AssuranceNone {
		principal.Assurance = authn.AssuranceSingle
	}
	if len(principal.Methods) == 0 {
		return p.deny(ctx, slog.LevelError, "the token yields no authentication method")
	}
	return authn.Authenticated(principal)
}

// serviceTokensAllowed reports whether the sealed grant table holds a
// client_credentials handler.
func (p *product) serviceTokensAllowed() bool {
	return p.clientCredentialsAvailable.Load()
}

// deny writes the cause of a refusal at the level it belongs to and answers
// Denied. The token, its claims and any secret are never written.
func (p *product) deny(ctx context.Context, level slog.Level, reason string, args ...any) authn.Verdict {
	p.logger.Log(ctx, level, diagnosticPrefix+ModuleName+": "+reason, args...)
	return authn.Denied(fmt.Errorf("%s: %w: %s", ModuleName, authn.ErrTokenInvalid, reason))
}

// denyUnavailable answers Unavailable for a store that cannot be reached, which
// is a 503 and never a pass. The cause wraps the dependency's own error.
func (p *product) denyUnavailable(ctx context.Context, op string, err error) authn.Verdict {
	p.logger.WarnContext(ctx, diagnosticPrefix+ModuleName+": "+op+" failed, so the token is neither accepted nor refused",
		slog.Any("error", err))
	return authn.Unavailable(fmt.Errorf("%w: %s: %w", authn.ErrUnavailable, op, err))
}

func isAccessTokenType(typ string) bool {
	return strings.EqualFold(typ, accessTokenType) || strings.EqualFold(typ, accessTokenTypeAlt)
}

func (ks *keySet) lookup(kid string) (keyEntry, bool) {
	for i := range ks.entries {
		if ks.entries[i].kid == kid {
			return ks.entries[i], true
		}
	}
	return keyEntry{}, false
}

// methodsOf reads the amr claim as the method set of a principal. What the claims
// hold is trusted here because the token verified; the gateway holds the set to
// its own closed set on the way out.
func methodsOf(raw []string) []authn.Method {
	out := make([]authn.Method, len(raw))
	for i, m := range raw {
		out[i] = authn.Method(m)
	}
	return out
}

func authTimeOf(vc verifyClaims) time.Time {
	if vc.AuthTime != nil {
		return time.Unix(*vc.AuthTime, 0)
	}
	return time.Unix(*vc.IssuedAt, 0)
}

func assuranceOf(acr string) authn.Assurance {
	if acr == "2" {
		return authn.AssuranceMulti
	}
	return authn.AssuranceSingle
}

// principalAttributes is the account's attributes plus the session's idp.* entries,
// dropping any account attribute under a reserved prefix.
func principalAttributes(account, idp map[string]string) map[string]string {
	out := make(map[string]string, len(account)+len(idp))
	for k, v := range account {
		if strings.HasPrefix(k, authn.ReservedPrefixIDP) || strings.HasPrefix(k, authn.ReservedPrefixAuthn) {
			continue
		}
		out[k] = v
	}
	maps.Copy(out, idp)
	if len(out) == 0 {
		return nil
	}
	return out
}
