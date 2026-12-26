package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/clock"
	"github.com/vislake/speed/pkg/authn/internal/model"
	"github.com/vislake/speed/pkg/event"
)

// The metric the operations are reported on, and the meter it is created on. A
// dashboard reads the names, so they are fixed.
const (
	meterName            = "authn"
	operationsInstrument = "authn.session.operations"
	operationAttribute   = "operation"
)

// The values of the operation attribute.
const (
	opCreated    = "created"
	opElevated   = "elevated"
	opRevoked    = "revoked"
	opRevokedAll = "revoked-all"
	opPurged     = "purged"
)

// The longest a client address is kept: an IPv6 address with a zone is shorter.
const maxClientIP = 64

const maxGrantIDLen = 128

// retryLimit is how many times a conditional update that lost a race is read
// back and tried again before the call gives up.
const retryLimit = 3

// errChanged is what a call reports when its conditional update lost to a
// concurrent change more often than retryLimit allows.
var errChanged = fmt.Errorf("%w: the session kept changing under the update", authn.ErrUnavailable)

// Create makes a browser, token or workload session.
func (p *product) Create(ctx context.Context, in authn.NewSession) (authn.Issued, error) {
	in = in.Clone()
	if err := checkNew(in); err != nil {
		return authn.Issued{}, err
	}
	tm := p.settings.timing()
	ttl, err := period(in, tm)
	if err != nil {
		return authn.Issued{}, err
	}

	now := p.now()
	id := authn.SessionID(event.NewID())
	pl := payload{
		SID:         string(id),
		Account:     string(in.Account),
		Kind:        string(in.Kind),
		Methods:     in.Methods,
		Assurance:   in.Assurance,
		IDPAssured:  in.IDPAssured,
		AuthTime:    clock.UTC(in.AuthTime),
		Provider:    in.Provider,
		Attributes:  in.Attributes,
		OAuthClient: payloadClient{ID: in.OAuthClient.ID, Name: in.OAuthClient.Name},
		BoundTenant: in.BoundTenant,
		Expires:     now.Add(ttl),
	}
	if in.Kind == authn.SessionBrowser {
		pl.Idle = now.Add(tm.idle)
	}
	blob, err := encodePayload(pl)
	if err != nil {
		return authn.Issued{}, fmt.Errorf("%w: the payload cannot be written", authn.ErrInvalidArgument)
	}
	if len(blob) > maxDataBytes {
		return authn.Issued{}, fmt.Errorf("%w: the payload is longer than %d bytes", authn.ErrInvalidArgument, maxDataBytes)
	}

	issued := authn.Issued{ID: id, ExpiresAt: pl.Expires}
	c := client{ip: model.TruncateUTF8(in.Client.IP, maxClientIP), userAgent: model.TruncateUTF8(in.Client.UserAgent, maxUserAgent)}
	if in.Kind == authn.SessionBrowser {
		issued.Token, err = p.commitBrowser(ctx, c, pl)
	} else {
		err = p.insert(ctx, sessionRow{
			ID: pl.SID, AccountID: pl.Account, Kind: pl.Kind, Data: string(blob),
			ClientIP: c.ip, UserAgent: c.userAgent, CreatedAt: now, LastSeenAt: now,
			ExpiresAt: nullTime(pl.Expires),
		})
	}
	if err != nil {
		return authn.Issued{}, err
	}

	if in.Kind != authn.SessionWorkload {
		p.evict(ctx, in.Account, id)
	}
	p.count(ctx, opCreated)
	return issued, nil
}

const maxUserAgent = 200

func (p *product) commitBrowser(ctx context.Context, c client, pl payload) (string, error) {
	sctx, err := p.sm.Load(context.WithValue(ctx, clientKey, c), "")
	if err != nil {
		return "", unavailable("starting a session", err)
	}
	p.sm.Put(sctx, payloadKey, pl)
	token, _, err := p.sm.Commit(sctx)
	if err != nil {
		if errors.Is(err, authn.ErrInvalidArgument) || errors.Is(err, authn.ErrUnavailable) {
			return "", err
		}
		return "", unavailable("committing a session", err)
	}
	return token, nil
}

// checkNew refuses what a session is not made from: a kind Create does not make,
// an account no session may be for, a method set the kind does not carry, a
// workload session without a bound tenant, level or provider the gateway would
// refuse at the exit check, and attributes beyond the bounds of its kind.
func checkNew(in authn.NewSession) error {
	switch in.Kind {
	case authn.SessionBrowser, authn.SessionToken, authn.SessionWorkload:
	case authn.SessionService:
		return fmt.Errorf("%w: a service session is made through ForCredential", authn.ErrInvalidArgument)
	default:
		return fmt.Errorf("%w: the session kind is not browser, token or workload", authn.ErrInvalidArgument)
	}
	if err := checkAccount(in.Account); err != nil {
		return err
	}
	if err := checkMethods(in.Methods); err != nil {
		return err
	}
	if err := checkKindMethods(in.Kind, in.Methods); err != nil {
		return err
	}
	if err := checkAssurance(in.Assurance); err != nil {
		return err
	}
	if in.Kind == authn.SessionWorkload && in.Assurance != authn.AssuranceSingle {
		return fmt.Errorf("%w: a workload session is single-factor", authn.ErrInvalidArgument)
	}
	if err := checkProvider(in.Provider); err != nil {
		return err
	}
	if in.Kind == authn.SessionWorkload && in.BoundTenant == "" {
		return fmt.Errorf("%w: a workload session must be bound to a tenant", authn.ErrInvalidArgument)
	}
	if in.BoundTenant != "" {
		if in.Kind == authn.SessionBrowser {
			return fmt.Errorf("%w: a browser session cannot be bound to a tenant", authn.ErrInvalidArgument)
		}
		if slices.Contains(in.Methods, authn.MethodClientSecret) {
			return fmt.Errorf("%w: a service credential cannot be bound to a tenant", authn.ErrInvalidArgument)
		}
		if !model.TenantShaped(in.BoundTenant) {
			return fmt.Errorf("%w: the bound tenant is not tenant-shaped", authn.ErrInvalidArgument)
		}
	}
	if in.OAuthClient != (authn.OAuthClient{}) {
		if in.Kind != authn.SessionToken {
			return fmt.Errorf("%w: only a token session may record an OAuth client", authn.ErrInvalidArgument)
		}
		if in.OAuthClient.ID == "" {
			return fmt.Errorf("%w: the OAuth client has no identifier", authn.ErrInvalidArgument)
		}
	}
	if in.IDPAssured && (in.Assurance != authn.AssuranceMulti || in.Provider == "") {
		return fmt.Errorf("%w: an IdP's multi-factor declaration needs the multi-factor level and a provider", authn.ErrInvalidArgument)
	}
	if in.AuthTime.IsZero() {
		return fmt.Errorf("%w: the authentication time is not set", authn.ErrInvalidArgument)
	}
	if in.Kind == authn.SessionWorkload {
		if in.AbsoluteTTL <= 0 {
			return fmt.Errorf("%w: a workload session needs a positive absolute period", authn.ErrInvalidArgument)
		}
		if in.AbsoluteTTL > time.Hour {
			return fmt.Errorf("%w: a workload session's absolute period is longer than one hour", authn.ErrInvalidArgument)
		}
	} else if in.AbsoluteTTL < 0 {
		return fmt.Errorf("%w: the absolute period is negative", authn.ErrInvalidArgument)
	}
	if in.Kind == authn.SessionWorkload {
		return model.CheckWorkloadAttributes(in.Attributes)
	}
	return model.CheckIDPAttributes(in.Attributes)
}

func checkKindMethods(kind authn.SessionKind, methods []authn.Method) error {
	if kind == authn.SessionWorkload {
		if len(methods) != 1 || methods[0] != authn.MethodWorkload {
			return fmt.Errorf("%w: a workload session carries the workload method alone", authn.ErrInvalidArgument)
		}
		return nil
	}
	if slices.Contains(methods, authn.MethodWorkload) {
		return fmt.Errorf("%w: the workload method is only for a workload session", authn.ErrInvalidArgument)
	}
	if kind != authn.SessionService && slices.Contains(methods, authn.MethodClientSecret) {
		return fmt.Errorf("%w: the client-secret method is only for a service session", authn.ErrInvalidArgument)
	}
	return nil
}

func checkAccount(id authn.AccountID) error {
	if _, err := authn.ParseAccountID(string(id)); err != nil {
		return fmt.Errorf("%w: the account identifier is not well formed", authn.ErrInvalidArgument)
	}
	if id.IsStatic() {
		return fmt.Errorf("%w: a subject of the static table has no session", authn.ErrInvalidArgument)
	}
	return nil
}

// period computes the absolute period of a new session: the setting of its kind,
// or the shorter the caller asked for, which may not exceed it; a workload
// session takes the caller's period, which checkNew holds to an hour. For a
// session that came from SSO the shorter of that and the SSO setting.
func period(in authn.NewSession, tm timing) (time.Duration, error) {
	var ttl time.Duration
	if in.Kind == authn.SessionWorkload {
		ttl = in.AbsoluteTTL
	} else {
		limit := tm.absolute
		if in.Kind == authn.SessionToken {
			limit = tm.tokenAbsolute
		}
		ttl = limit
		if in.AbsoluteTTL > 0 {
			if in.AbsoluteTTL > limit {
				return 0, fmt.Errorf("%w: the absolute period is longer than the setting for the kind", authn.ErrInvalidArgument)
			}
			ttl = in.AbsoluteTTL
		}
	}
	if in.Provider != "" && tm.ssoAbsolute < ttl {
		ttl = tm.ssoAbsolute
	}
	return ttl, nil
}

// evict revokes the account's least recently used sessions while it holds more
// than the setting allows, never the one just made. The session was made, so a
// failure here is written and does not undo the call.
func (p *product) evict(ctx context.Context, account authn.AccountID, keep authn.SessionID) {
	limit := p.settings.maxPerAccount()
	rows, err := p.liveRows(ctx, account, p.now(), "last_seen_at ASC, id ASC")
	if err != nil {
		p.logger.Warn(diagnosticPrefix+ModuleName+": counting an account's sessions failed, so the limit was not enforced",
			slog.String("account", string(account)), slog.Any("error", err))
		return
	}
	excess := len(rows) - limit
	for _, r := range rows {
		if excess <= 0 {
			break
		}
		if r.ID == string(keep) {
			continue
		}
		if err := p.Revoke(ctx, authn.SessionID(r.ID), authn.ReasonEvicted); err != nil {
			p.logger.Warn(diagnosticPrefix+ModuleName+": revoking the least recently used session failed",
				slog.String("account", string(account)), slog.Any("error", err))
			return
		}
		excess--
	}
}

// Get reads one session row by its public identifier, a revoked or expired one
// included.
func (p *product) Get(ctx context.Context, id authn.SessionID) (authn.SessionInfo, error) {
	row, err := p.byID(ctx, id)
	if errors.Is(err, errNoRow) {
		return authn.SessionInfo{}, authn.ErrSessionNotFound
	}
	if err != nil {
		return authn.SessionInfo{}, err
	}
	return p.info(row), nil
}

func (p *product) info(r sessionRow) authn.SessionInfo {
	info := authn.SessionInfo{
		ID:              authn.SessionID(r.ID),
		Account:         authn.AccountID(r.AccountID),
		Kind:            authn.SessionKind(r.Kind),
		ImpersonationID: r.ImpersonationID.String,
		CredentialID:    r.CredentialID.String,
		CreatedAt:       r.CreatedAt,
		LastSeenAt:      r.LastSeenAt,
		Revoked:         r.RevokedAt.Valid,
	}
	info.Client.IP = r.ClientIP
	info.Client.UserAgent = r.UserAgent
	if r.ExpiresAt.Valid {
		info.ExpiresAt = r.ExpiresAt.Time
	}
	if pl, ok, err := decodePayload([]byte(r.Data)); err == nil && ok {
		info.Assurance = pl.Assurance
		info.AuthTime = pl.AuthTime
		info.OAuthClient = authn.OAuthClient{ID: pl.OAuthClient.ID, Name: pl.OAuthClient.Name}
	}
	return info
}

// List lists the account's live browser and token sessions, the most recently
// made first.
func (p *product) List(ctx context.Context, account authn.AccountID) ([]authn.SessionInfo, error) {
	rows, err := p.liveRows(ctx, account, p.now(), "created_at DESC, id DESC")
	if err != nil {
		return nil, err
	}
	out := make([]authn.SessionInfo, len(rows))
	for i, r := range rows {
		out[i] = p.info(r)
	}
	return out, nil
}

// Revoke revokes a session, idempotently, and clears what this replica cached
// for it. The row's revoked_at is the only thing that makes a session revoked.
func (p *product) Revoke(ctx context.Context, id authn.SessionID, reason string) error {
	if !authn.ValidPayloadReasonClass(reason) {
		return fmt.Errorf("%w: the reason is not one of the closed classes", authn.ErrInvalidArgument)
	}
	row, err := p.byID(ctx, id)
	if errors.Is(err, errNoRow) {
		p.caches().forgetSession(id)
		return nil
	}
	if err != nil {
		return err
	}
	n, err := p.revokeRow(ctx, id, reason, p.now())
	if err != nil {
		return err
	}
	p.caches().forgetSession(id, row.TokenHash.String)
	if n > 0 {
		p.count(ctx, opRevoked)
		p.publishRevoked(ctx, authn.SessionRevoked{
			SessionID: string(id), AccountID: row.AccountID, Scope: "one", ReasonClass: reason,
		})
	}
	return nil
}

// RevocableSessions lists the identifiers RevokeAccount ends: the account's
// unrevoked browser and token rows, in the order the rows come back.
func (p *product) RevocableSessions(ctx context.Context, account authn.AccountID) ([]authn.SessionID, error) {
	return p.returnedIDs(ctx, "listing an account's revocable sessions",
		"SELECT id FROM "+tableName+" WHERE "+revocableCondition, string(account))
}

// RevokeAccount revokes the account's browser and token sessions in one statement,
// keeping the one named by except, and reports the identifiers the statement
// itself returned.
func (p *product) RevokeAccount(ctx context.Context, account authn.AccountID, except authn.SessionID, reason string) ([]authn.SessionID, error) {
	if !authn.ValidPayloadReasonClass(reason) {
		return nil, fmt.Errorf("%w: the reason is not one of the closed classes", authn.ErrInvalidArgument)
	}
	statement := "UPDATE " + tableName + " SET revoked_at = ?, revoke_reason = ? " +
		"WHERE " + revocableCondition
	args := []any{clock.UTC(p.now()), reason, string(account)}
	if except != "" {
		statement += " AND id <> ?"
		args = append(args, string(except))
	}
	revoked, err := p.returnedIDs(ctx, "revoking an account's sessions", statement+" RETURNING id", args...)
	if err != nil {
		return nil, err
	}
	p.caches().forgetAccount(account)
	if len(revoked) > 0 {
		p.count(ctx, opRevokedAll)
		p.publishRevoked(ctx, authn.SessionRevoked{AccountID: string(account), Scope: "all", ReasonClass: reason})
	}
	return revoked, nil
}

// Rotate gives a browser session a new token. The other kinds have no token to
// change and the call leaves them as they are.
func (p *product) Rotate(ctx context.Context, id authn.SessionID) (authn.Issued, error) {
	return p.change(ctx, id, change{rotate: true})
}

// Elevate records a completed step-up on the session and gives a browser session
// a new token.
func (p *product) Elevate(ctx context.Context, id authn.SessionID, e authn.Elevation) (authn.Issued, error) {
	e = e.Clone()
	if err := checkMethods(e.Methods); err != nil {
		return authn.Issued{}, err
	}
	if err := checkAssurance(e.Assurance); err != nil {
		return authn.Issued{}, err
	}
	if e.AuthTime.IsZero() {
		return authn.Issued{}, fmt.Errorf("%w: the authentication time is not set", authn.ErrInvalidArgument)
	}
	issued, err := p.change(ctx, id, change{rotate: true, elevation: &e})
	if err == nil {
		p.count(ctx, opElevated)
	}
	return issued, err
}

// SetImpersonation sets the impersonation record, the empty string ending it.
// Attaching a record gives a browser session a new token; ending one only clears
// the marker, so a request still in flight with the token is not refused.
func (p *product) SetImpersonation(ctx context.Context, id authn.SessionID, grantID string) (authn.Issued, error) {
	if len(grantID) > maxGrantIDLen || strings.IndexFunc(grantID, unicode.IsControl) >= 0 {
		return authn.Issued{}, fmt.Errorf("%w: the record identifier is not well formed", authn.ErrInvalidArgument)
	}
	return p.change(ctx, id, change{rotate: grantID != "", impersonation: &grantID})
}

// change is one conditional update of a session row, with a new token for a browser
// session when asked. A revocation or another change that comes first leaves the
// row as it was, and the call reads the row again to say why.
type change struct {
	rotate        bool
	elevation     *authn.Elevation
	impersonation *string
}

func (c change) changesRow() bool { return c.elevation != nil || c.impersonation != nil }

func (p *product) change(ctx context.Context, id authn.SessionID, c change) (authn.Issued, error) {
	for range retryLimit {
		row, err := p.byID(ctx, id)
		if errors.Is(err, errNoRow) {
			return authn.Issued{}, authn.ErrSessionNotFound
		}
		if err != nil {
			return authn.Issued{}, err
		}
		if row.RevokedAt.Valid {
			return authn.Issued{}, authn.ErrSessionRevoked
		}
		now := p.now()
		if !row.live(now) {
			return authn.Issued{}, authn.ErrSessionNotFound
		}
		issued := authn.Issued{ID: id, ExpiresAt: row.ExpiresAt.Time}
		kind := authn.SessionKind(row.Kind)
		if c.elevation != nil {
			if methodErr := checkKindMethods(kind, c.elevation.Methods); methodErr != nil {
				return authn.Issued{}, methodErr
			}
		}
		if kind == authn.SessionService || kind == authn.SessionWorkload {
			if c.changesRow() {
				return authn.Issued{}, fmt.Errorf("%w: a %s session has no step-up and no impersonation", authn.ErrInvalidArgument, kind)
			}
			return issued, nil
		}
		if !c.changesRow() && kind != authn.SessionBrowser {
			return issued, nil
		}

		var sets []string
		var args []any
		if c.elevation != nil {
			data, dataErr := elevatedData(row, *c.elevation)
			if dataErr != nil {
				return authn.Issued{}, dataErr
			}
			sets = append(sets, "data = ?")
			args = append(args, data)
		}
		if c.impersonation != nil {
			sets = append(sets, "impersonation_id = ?")
			args = append(args, optionalText(*c.impersonation))
		}
		browser := kind == authn.SessionBrowser
		if browser && c.rotate {
			token, tokenErr := newToken()
			if tokenErr != nil {
				return authn.Issued{}, tokenErr
			}
			sets = append(sets, "token_hash = ?")
			args = append(args, storeKey(token))
			issued.Token = token
		}
		if len(sets) == 0 {
			return issued, nil
		}

		statement := "UPDATE " + tableName + " SET " + strings.Join(sets, ", ") + " WHERE id = ? AND revoked_at IS NULL"
		args = append(args, string(id))
		if browser && c.rotate {
			if row.TokenHash.Valid {
				statement += " AND token_hash = ?"
				args = append(args, row.TokenHash.String)
			} else {
				statement += " AND token_hash IS NULL"
			}
		}
		n, err := p.exec(ctx, "changing a session", statement, args...)
		if err != nil {
			return authn.Issued{}, err
		}
		if n == 1 {
			p.caches().forgetSession(id, row.TokenHash.String)
			return issued, nil
		}
	}
	return authn.Issued{}, errChanged
}

func elevatedData(row sessionRow, e authn.Elevation) (string, error) {
	pl, ok, err := decodePayload([]byte(row.Data))
	if err != nil || !ok || pl.SID != row.ID {
		return "", errCorrupt
	}
	if e.IDPAssured && (e.Assurance != authn.AssuranceMulti || pl.Provider == "") {
		return "", fmt.Errorf("%w: an IdP's multi-factor declaration needs the multi-factor level and a provider", authn.ErrInvalidArgument)
	}
	pl.Methods = e.Methods
	pl.Assurance = e.Assurance
	pl.IDPAssured = e.IDPAssured
	pl.AuthTime = clock.UTC(e.AuthTime)
	blob, err := encodePayload(pl)
	if err != nil {
		return "", fmt.Errorf("%w: the payload cannot be written", authn.ErrInvalidArgument)
	}
	if len(blob) > maxDataBytes {
		return "", fmt.Errorf("%w: the payload is longer than %d bytes", authn.ErrInvalidArgument, maxDataBytes)
	}
	return string(blob), nil
}

// ForCredential gets or makes the service session of a secret in one atomic
// step against the uniqueness of the credential identifier.
func (p *product) ForCredential(ctx context.Context, account authn.AccountID, credentialID string, expires *time.Time, boundTenant string) (authn.SessionID, error) {
	if err := checkAccount(account); err != nil {
		return "", err
	}
	if credentialID == "" || len(credentialID) > maxGrantIDLen || strings.IndexFunc(credentialID, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("%w: the credential identifier is not well formed", authn.ErrInvalidArgument)
	}
	if boundTenant == "" {
		return "", fmt.Errorf("%w: the bound tenant of a service session is required", authn.ErrInvalidArgument)
	}
	// The account is read from the store, not the cache: a stale snapshot of the
	// instant after which sessions are void would renew a row that still fails.
	acct, err := p.accounts.Get(ctx, account)
	if err != nil {
		return "", accountError(err)
	}

	var exp time.Time
	if expires != nil {
		exp = clock.UTC(*expires)
	}
	for range retryLimit {
		now := p.now()
		row, readErr := p.byCredential(ctx, credentialID)
		if errors.Is(readErr, errNoRow) {
			id := authn.SessionID(event.NewID())
			pl := payload{
				SID: string(id), Account: string(account), Kind: string(authn.SessionService),
				Methods: []authn.Method{authn.MethodClientSecret}, Assurance: authn.AssuranceSingle,
				AuthTime: now, BoundTenant: boundTenant, Expires: exp,
			}
			blob, encodeErr := encodePayload(pl)
			if encodeErr != nil {
				return "", fmt.Errorf("%w: the payload cannot be written", authn.ErrInvalidArgument)
			}
			created, insertErr := p.insertService(ctx, sessionRow{
				ID: pl.SID, AccountID: pl.Account, Kind: pl.Kind, CredentialID: textOf(credentialID),
				Data: string(blob), CreatedAt: now, LastSeenAt: now, ExpiresAt: nullTime(exp),
			})
			if insertErr != nil {
				return "", insertErr
			}
			if created {
				return id, nil
			}
			continue
		}
		if readErr != nil {
			return "", readErr
		}
		if row.AccountID != string(account) {
			return "", fmt.Errorf("%w: the credential belongs to another account", authn.ErrInvalidArgument)
		}
		held, payloadErr := rowPayload(row)
		if payloadErr != nil {
			return "", unavailable("reading the service session", payloadErr)
		}
		if held.BoundTenant != boundTenant {
			return "", fmt.Errorf("%w: the credential is bound to another tenant", authn.ErrInvalidArgument)
		}
		if row.RevokedAt.Valid {
			return "", authn.ErrSessionRevoked
		}
		if sameExpiry(row.ExpiresAt, exp) && !row.CreatedAt.Before(acct.ValidAfter) {
			return authn.SessionID(row.ID), nil
		}
		n, err := p.renewService(ctx, row.ID, exp, acct.ValidAfter, now)
		if err != nil {
			return "", err
		}
		if n == 1 {
			p.caches().forgetSession(authn.SessionID(row.ID))
			return authn.SessionID(row.ID), nil
		}
	}
	return "", errChanged
}

// renewService sets a live service row's expiry to the secret's current one and,
// when the row predates the account's valid-after instant, its creation time to
// now. It never touches revoked_at.
func (p *product) renewService(ctx context.Context, id string, exp, validAfter, now time.Time) (int64, error) {
	if validAfter.IsZero() {
		return p.exec(ctx, "renewing a service session",
			"UPDATE "+tableName+" SET expires_at = ? WHERE id = ? AND revoked_at IS NULL", optionalTime(exp), id)
	}
	return p.exec(ctx, "renewing a service session",
		"UPDATE "+tableName+" SET expires_at = ?, created_at = CASE WHEN created_at < ? THEN ? ELSE created_at END "+
			"WHERE id = ? AND revoked_at IS NULL",
		optionalTime(exp), clock.UTC(validAfter), clock.UTC(now), id)
}

func sameExpiry(stored sql.NullTime, exp time.Time) bool {
	if !stored.Valid {
		return exp.IsZero()
	}
	if exp.IsZero() {
		return false
	}
	return stored.Time.Truncate(time.Microsecond).Equal(exp.Truncate(time.Microsecond))
}

// RevokeCredential revokes the service session of a secret, idempotently.
func (p *product) RevokeCredential(ctx context.Context, credentialID, reason string) error {
	if !authn.ValidPayloadReasonClass(reason) {
		return fmt.Errorf("%w: the reason is not one of the closed classes", authn.ErrInvalidArgument)
	}
	row, err := p.byCredential(ctx, credentialID)
	if errors.Is(err, errNoRow) {
		return nil
	}
	if err != nil {
		return err
	}
	return p.Revoke(ctx, authn.SessionID(row.ID), reason)
}

// SetCookie writes the Set-Cookie header of a browser session's token. An Issued
// with no token has no cookie to set and the call writes nothing.
func (p *product) SetCookie(w http.ResponseWriter, in authn.Issued) {
	if in.Token == "" {
		return
	}
	expires := in.ExpiresAt
	if expires.IsZero() {
		// The library reads a zero expiry as a request to delete the cookie.
		expires = p.now().Add(time.Hour)
	}
	p.sm.WriteSessionCookie(p.cookieCtx, w, in.Token, expires)
}

// ClearCookie writes a Set-Cookie header that has the browser drop the cookie.
func (p *product) ClearCookie(w http.ResponseWriter) {
	p.sm.WriteSessionCookie(p.cookieCtx, w, "", time.Time{})
}

// clearingCookie is the cookie a reply attaches with WithCookies: the manager's own
// cookie, with no value and Max-Age=0, which a browser acts on ahead of Expires.
func (p *product) clearingCookie() *http.Cookie {
	return p.cookie.cookie("", -1)
}

// Current finds the live session the request's cookie belongs to, by the digest
// of the token. It is no defence and has nothing to do with authentication: a
// login that completes uses it to revoke the session the request came with.
func (p *product) Current(r *http.Request) (authn.SessionID, bool, error) {
	c, err := r.Cookie(p.cookie.name())
	if err != nil || c.Value == "" || len(c.Value) > maxTokenLen {
		return "", false, nil
	}
	row, err := p.byStoreKey(r.Context(), storeKey(c.Value), p.now())
	if errors.Is(err, errNoRow) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return authn.SessionID(row.ID), true, nil
}

func accountError(err error) error {
	if errors.Is(err, authn.ErrAccountNotFound) || errors.Is(err, authn.ErrUnavailable) {
		return err
	}
	return fmt.Errorf("%w: reading the account: %w", authn.ErrUnavailable, err)
}

func textOf(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func nullTime(t time.Time) sql.NullTime { return sql.NullTime{Time: clock.UTC(t), Valid: !t.IsZero()} }
