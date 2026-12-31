package manager

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"golang.org/x/oauth2"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/tenant"
)

// The reasons a session fails with, as AuthSession.Reason carries them.
const (
	authReasonDenied        = "denied"
	authReasonRejected      = "rejected"
	authReasonExpired       = "expired"
	authReasonNameTaken     = "name-taken"
	authReasonQuotaExceeded = "quota-exceeded"
	authReasonAccountChange = "account-changed"
	authReasonConflict      = "conflict"
	authReasonNotFound      = "not-found"
)

const (
	// authClaimRecheck is how often a call waiting for another call's claim
	// reads the session again.
	authClaimRecheck = 50 * time.Millisecond
	// authSlowDownStep is what a slow_down answer adds to the poll interval
	// (RFC 8628 3.5).
	authSlowDownStep = 5 * time.Second
	// authDeviceGrant is the grant type of a device access token request.
	authDeviceGrant = "urn:ietf:params:oauth:grant-type:device_code"
	// authDefaultTokenType is the token type of an answer that names none.
	authDefaultTokenType = "Bearer"
)

// errAuthClaimLost is what the storing transaction answers when the session is
// gone or no longer claimed by this call; it rolls the transaction back.
var errAuthClaimLost = errors.New("credential.manager: the authorization session is no longer claimed by this call")

// authRefusal is a completion the stored state refuses: the transaction rolls
// back and the session fails with reason.
type authRefusal struct {
	reason string
	err    error
}

func (r *authRefusal) Error() string { return r.err.Error() }

func (r *authRefusal) Unwrap() error { return r.err }

// authTokens is what a token endpoint answered. expiresIn is seconds, zero
// when the answer carried none.
type authTokens struct {
	access    string
	tokenType string
	refresh   string
	expiresIn int64
}

// Complete finishes a code flow. See credential.Authorizer.
func (m *manager) Complete(ctx context.Context, owner credential.Owner, state, code string) (credential.Credential, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return credential.Credential{}, err
	}
	row, err := m.authSessionByState(ctx, state)
	if err != nil {
		return credential.Credential{}, err
	}
	if row.Flow != string(credential.FlowCode) || row.OwnerUser != owner.User {
		return credential.Credential{}, fmt.Errorf("%w: no authorization session of the owner matches the state",
			credential.ErrNotFound)
	}
	if row, err = m.authRun(ctx, tenantID, row, code); err != nil {
		return credential.Credential{}, err
	}
	return m.authCredentialView(ctx, row.CredentialID)
}

// Poll asks the provider once whether a device flow has completed. See
// credential.Authorizer.
func (m *manager) Poll(ctx context.Context, id string) (credential.AuthSession, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return credential.AuthSession{}, err
	}
	row, err := m.authLiveSession(ctx, id)
	if err != nil {
		return credential.AuthSession{}, err
	}
	if settled, _ := authSettled(row); !settled && row.Flow != string(credential.FlowDevice) {
		return credential.AuthSession{}, fmt.Errorf("%w: authorization session %s is not a device flow",
			credential.ErrInvalidSpec, id)
	}
	if row, err = m.authRun(ctx, tenantID, row, ""); err != nil {
		return credential.AuthSession{}, err
	}
	if _, err = m.authCredentialView(ctx, row.CredentialID); err != nil {
		return credential.AuthSession{}, err
	}
	return row.view(), nil
}

// authRun brings a session to its end and returns the completed session row.
// A settled session answers at once; otherwise the call claims the session
// and completes it, or waits up to renew-timeout for the call that holds the
// claim. A device session whose poll interval has not passed answers
// credential.ErrPending without asking the provider.
func (m *manager) authRun(ctx context.Context, tenantID string, row authSessionRow, code string) (authSessionRow, error) {
	holder := rand.Text()
	deadline := time.Now().Add(m.tunables.renewTimeout(ctx))
	for {
		if settled, err := authSettled(row); settled {
			return row, err
		}
		claimed, err := m.authClaim(ctx, tenantID, row, holder)
		if err != nil {
			return authSessionRow{}, err
		}
		if claimed {
			return m.authFinish(ctx, tenantID, row, holder, code)
		}
		var live bool
		if row, live, err = m.authReread(ctx, row.ID); err != nil {
			return authSessionRow{}, err
		}
		if settled, _ := authSettled(row); settled {
			continue
		}
		if !live && row.Flow == string(credential.FlowDevice) {
			return authSessionRow{}, fmt.Errorf("%w: authorization session %s: the poll interval has not passed",
				credential.ErrPending, row.ID)
		}
		if !time.Now().Before(deadline) {
			return authSessionRow{}, fmt.Errorf("%w: authorization session %s is being completed by another call",
				credential.ErrPending, row.ID)
		}
		if live {
			timer := time.NewTimer(authClaimRecheck)
			select {
			case <-ctx.Done():
				timer.Stop()
				return authSessionRow{}, ctx.Err()
			case <-timer.C:
			}
		}
	}
}

// authSettled reports whether row is completed or failed, with the error a
// failed session answers: one wrapping credential.ErrAuthFailed whose text
// adds only the reason.
func authSettled(row authSessionRow) (bool, error) {
	switch credential.AuthStatus(row.Status) {
	case credential.AuthCompleted:
		return true, nil
	case credential.AuthFailed:
		return true, fmt.Errorf("%w: %s", credential.ErrAuthFailed, row.Reason)
	}
	return false, nil
}

// authFinish completes a session this call has claimed: it obtains the tokens,
// reads the account and stores the credential. Every way out leaves the claim
// released, the session failed or the session completed.
func (m *manager) authFinish(ctx context.Context, tenantID string, row authSessionRow, holder, code string) (authSessionRow, error) {
	p, ok := m.cfg.providers[row.Provider]
	if !ok {
		m.authRelease(ctx, tenantID, row.ID, holder, 0)
		return authSessionRow{}, fmt.Errorf("%w: provider %q of authorization session %s is not configured",
			credential.ErrInvalidSpec, row.Provider, row.ID)
	}
	if row.Flow == string(credential.FlowCode) && code == "" {
		return authSessionRow{}, m.authFail(ctx, tenantID, row.ID, holder, authReasonDenied, nil)
	}
	tokens, err := m.authObtainTokens(ctx, p, row, code)
	if err != nil {
		return authSessionRow{}, m.authObtainFailure(ctx, tenantID, row, holder, p.name, err)
	}
	account := m.authReadAccount(ctx, p, tokens.access)
	credentialID, err := m.authStore(ctx, tenantID, row, holder, p, tokens, account)
	if err != nil {
		if refusal, refused := errors.AsType[*authRefusal](err); refused {
			return authSessionRow{}, m.authFail(ctx, tenantID, row.ID, holder, refusal.reason, refusal.err)
		}
		if errors.Is(err, errAuthClaimLost) {
			return authSessionRow{}, fmt.Errorf("%w: authorization session %s was cancelled or taken over",
				credential.ErrNotFound, row.ID)
		}
		m.authRelease(ctx, tenantID, row.ID, holder, 0)
		return authSessionRow{}, err
	}
	row.Status = string(credential.AuthCompleted)
	row.CredentialID = credentialID
	row.ClaimHolder, row.ClaimUntil = "", nil
	return row, nil
}

// authObtainTokens exchanges the code of a code flow, or asks the token
// endpoint once about a device code, through the provider's client within
// renew-timeout.
func (m *manager) authObtainTokens(ctx context.Context, p provider, row authSessionRow, code string) (authTokens, error) {
	ctx, cancel := context.WithTimeout(ctx, m.tunables.renewTimeout(ctx))
	defer cancel()
	client := m.kinds.providerClient(p.name)
	if row.Flow == string(credential.FlowDevice) {
		return authPollDevice(ctx, client, p, row.DeviceCode)
	}
	scopes, err := decodeScopes(row.ID, row.Scopes)
	if err != nil {
		return authTokens{}, err
	}
	tok, err := p.authConfig(scopes).Exchange(context.WithValue(ctx, oauth2.HTTPClient, client), code,
		oauth2.VerifierOption(row.Verifier))
	if err != nil {
		return authTokens{}, err
	}
	return authTokens{access: tok.AccessToken, tokenType: tok.TokenType, refresh: tok.RefreshToken, expiresIn: authExpiresIn(tok)}, nil
}

// authExpiresIn returns the expires_in of tok in seconds, zero when the answer
// carried none, and at most math.MaxInt32 as x/oauth2 caps a JSON answer.
// x/oauth2 fills Token.ExpiresIn only from a JSON answer; a form-encoded one
// leaves the value in Extra.
func authExpiresIn(tok *oauth2.Token) int64 {
	if tok.ExpiresIn > 0 {
		return min(tok.ExpiresIn, math.MaxInt32)
	}
	switch v := tok.Extra("expires_in").(type) {
	case int64:
		return min(v, math.MaxInt32)
	case float64:
		return authFloatSeconds(v)
	}
	return 0
}

// authFloatSeconds converts seconds read as a float to whole seconds, capped
// at math.MaxInt32. A value that is not above zero is zero; the comparison
// comes first because a float outside the int64 range converts to an
// unspecified value.
func authFloatSeconds(v float64) int64 {
	switch {
	case v >= math.MaxInt32:
		return math.MaxInt32
	case v > 0:
		return int64(v)
	}
	return 0
}

// authPollDevice sends one device access token request (RFC 8628 3.4). An
// error answer comes back as an *oauth2.RetrieveError that carries the status
// and the error code but not the body.
func authPollDevice(ctx context.Context, client *http.Client, p provider, deviceCode string) (authTokens, error) {
	form := url.Values{"grant_type": {authDeviceGrant}, "device_code": {deviceCode}}
	status, body, err := authProviderPost(ctx, client, p, p.tokenURL, form)
	if err != nil {
		return authTokens{}, err
	}
	var answer struct {
		AccessToken  string      `json:"access_token"`
		TokenType    string      `json:"token_type"`
		RefreshToken string      `json:"refresh_token"`
		ExpiresIn    json.Number `json:"expires_in"`
		Error        string      `json:"error"`
	}
	if err = json.Unmarshal(body, &answer); err != nil {
		return authTokens{}, authAnswered(status, "")
	}
	if answer.Error != "" || status < 200 || status > 299 {
		return authTokens{}, authAnswered(status, answer.Error)
	}
	if answer.AccessToken == "" {
		return authTokens{}, errors.New("the answer carries no access token")
	}
	expiresIn, err := answer.ExpiresIn.Int64()
	if err != nil {
		seconds, _ := answer.ExpiresIn.Float64()
		expiresIn = authFloatSeconds(seconds)
	}
	expiresIn = min(expiresIn, math.MaxInt32)
	return authTokens{
		access: answer.AccessToken, tokenType: answer.TokenType, refresh: answer.RefreshToken, expiresIn: expiresIn,
	}, nil
}

// authObtainFailure settles a session whose token request failed. An error
// the provider answered plainly fails the session, except that a device code
// still waiting for the user, or polled too often, keeps the session pending
// and answers credential.ErrPending; anything else releases the claim and
// answers what authProviderFailure classifies.
func (m *manager) authObtainFailure(ctx context.Context, tenantID string, row authSessionRow, holder, providerName string, err error) error {
	code, explicit := authProviderError(err)
	if !explicit {
		m.authRelease(ctx, tenantID, row.ID, holder, 0)
		return authProviderFailure(providerName, "token request", err)
	}
	if row.Flow == string(credential.FlowDevice) {
		switch code {
		case "authorization_pending":
			m.authRelease(ctx, tenantID, row.ID, holder, 0)
			return fmt.Errorf("%w: the user has not approved authorization session %s yet", credential.ErrPending, row.ID)
		case "slow_down":
			m.authRelease(ctx, tenantID, row.ID, holder, authSlowDownStep)
			return fmt.Errorf("%w: authorization session %s is polled too often", credential.ErrPending, row.ID)
		case "access_denied":
			return m.authFail(ctx, tenantID, row.ID, holder, authReasonDenied, nil)
		case "expired_token":
			return m.authFail(ctx, tenantID, row.ID, holder, authReasonExpired, nil)
		}
	}
	return m.authFail(ctx, tenantID, row.ID, holder, authReasonRejected, nil)
}

// authProviderError returns the OAuth error code of an answer the provider
// gave below status 500; some providers answer an error with status 200.
func authProviderError(err error) (string, bool) {
	retrieve, ok := errors.AsType[*oauth2.RetrieveError](err)
	if !ok || retrieve.ErrorCode == "" || retrieve.Response == nil || retrieve.Response.StatusCode >= 500 {
		return "", false
	}
	return retrieve.ErrorCode, true
}

// authReadAccount reads the account from the provider's userinfo address with
// the access token, within renew-timeout: the sub member, a string or a
// number. It is empty when the provider has no such address or the request or
// the answer does not yield one.
func (m *manager) authReadAccount(ctx context.Context, p provider, accessToken string) string {
	if p.userinfoURL == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, m.tunables.renewTimeout(ctx))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.userinfoURL.String(), http.NoBody)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := m.kinds.providerClient(p.name).Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, authMaxAnswer))
	decoder.UseNumber()
	var answer map[string]any
	if decoder.Decode(&answer) != nil {
		return ""
	}
	switch sub := answer["sub"].(type) {
	case string:
		return sub
	case json.Number:
		return sub.String()
	}
	return ""
}

// authStore writes the credential of a session in one transaction, on the
// condition that the session is still claimed by holder, and returns the
// credential's ID. A refusal comes back as an *authRefusal and a lost claim as
// errAuthClaimLost; both roll the transaction back, discarding the tokens
// without revoking them.
func (m *manager) authStore(ctx context.Context, tenantID string, row authSessionRow, holder string, p provider, tokens authTokens, account string) (string, error) {
	var credentialID string
	err := m.transact(ctx, func(tx *gorm.DB) error {
		var err error
		if row.TargetCredential != "" {
			credentialID = row.TargetCredential
			err = m.authWriteBack(tx, tenantID, row, p, tokens, account)
		} else {
			credentialID, err = m.authInsertCredential(ctx, tx, tenantID, row, p, tokens, account)
		}
		if err != nil {
			return err
		}
		res := tx.Exec("UPDATE "+authSessionsTable+
			" SET status = ?, credential_id = ?, claim_holder = '', claim_until = NULL"+
			" WHERE tenant_id = ? AND id = ? AND status = ? AND claim_holder = ?",
			string(credential.AuthCompleted), credentialID, tenantID, row.ID, string(credential.AuthPending), holder)
		if res.Error != nil {
			return fmt.Errorf("credential.manager: completing authorization session %s: %w", row.ID, res.Error)
		}
		if res.RowsAffected == 0 {
			return errAuthClaimLost
		}
		return nil
	})
	return credentialID, err
}

// authInsertCredential writes the new credential of row after checking again
// the owner's limit, the name and the requested ID, and returns its ID.
func (m *manager) authInsertCredential(ctx context.Context, tx *gorm.DB, tenantID string, row authSessionRow, p provider, tokens authTokens, account string) (string, error) {
	if err := m.authCheckQuota(ctx, tx, tenantID, row.OwnerUser); err != nil {
		if errors.Is(err, credential.ErrQuotaExceeded) {
			return "", &authRefusal{reason: authReasonQuotaExceeded, err: err}
		}
		return "", err
	}
	var named int64
	err := tx.Raw("SELECT COUNT(*) FROM "+credentialsTable+" WHERE tenant_id = ? AND owner_user = ? AND name = ?",
		tenantID, row.OwnerUser, row.Name).Row().Scan(&named)
	if err != nil {
		return "", fmt.Errorf("credential.manager: looking up credential name %q: %w", row.Name, err)
	}
	if named > 0 {
		return "", authNameTaken(row.Name)
	}
	id := row.NewID
	if id != "" {
		inUse, lookupErr := authIDInUse(tx, tenantID, id)
		if lookupErr != nil {
			return "", lookupErr
		}
		if inUse {
			return "", &authRefusal{reason: authReasonConflict, err: fmt.Errorf(
				"%w: the credential ID %q is in use in the tenant", credential.ErrInvalidSpec, id)}
		}
	} else {
		generated, genErr := uuid.NewV7()
		if genErr != nil {
			return "", fmt.Errorf("credential.manager: generating a credential ID: %w", genErr)
		}
		id = generated.String()
	}
	original, err := m.authOriginal(row.ID, p, tokens)
	if err != nil {
		return "", err
	}
	now := m.clock.Now().UnixMilli()
	cred := credentialRow{
		TenantID:       tenant.ID(tenantID),
		ID:             id,
		OwnerUser:      row.OwnerUser,
		Name:           row.Name,
		Kind:           kindOAuth,
		Form:           string(credential.FormValue),
		Provider:       p.name,
		Version:        1,
		State:          string(credential.StateValid),
		Account:        account,
		ExpiresAt:      original.expiresAt,
		Unattended:     row.Unattended,
		Description:    row.Description,
		CreatedBy:      row.CreatedBy,
		CreatedAt:      now,
		UpdatedAt:      now,
		Fields:         original.fields,
		Value:          original.value,
		ValueIssuedAt:  &original.issuedAt,
		ValueExpiresAt: original.valueExpiresAt,
	}
	if err = tx.Create(&cred).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return "", authNameTaken(row.Name)
		}
		return "", fmt.Errorf("credential.manager: writing credential %s: %w", id, err)
	}
	return id, nil
}

func authNameTaken(name string) error {
	return &authRefusal{reason: authReasonNameTaken, err: fmt.Errorf(
		"%w: the owner already has a credential named %q", credential.ErrNameTaken, name)}
}

// authWriteBack writes the tokens of a reauthorization back into the target
// credential, as an original that changed. The credential must still exist,
// not be being deleted and match the session's owner and provider, and both
// accounts must be readable and equal. The holders hear of the change through
// changes.bump alone.
func (m *manager) authWriteBack(tx *gorm.DB, tenantID string, row authSessionRow, p provider, tokens authTokens, account string) error {
	id := row.TargetCredential
	var ownerUser, kind, providerName, oldAccount string
	var deleting bool
	var version int64
	err := tx.Raw("SELECT owner_user, kind, provider, account, deleting, version FROM "+credentialsTable+
		" WHERE tenant_id = ? AND id = ?"+m.stmts.Lock, tenantID, id).
		Row().Scan(&ownerUser, &kind, &providerName, &oldAccount, &deleting, &version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("credential.manager: reading credential %s: %w", id, err)
	}
	if err != nil || deleting || kind != kindOAuth || ownerUser != row.OwnerUser || providerName != p.name {
		return &authRefusal{reason: authReasonNotFound, err: fmt.Errorf(
			"%w: the owner has no %s credential %s of provider %q", credential.ErrNotFound, kindOAuth, id, p.name)}
	}
	if oldAccount == "" || account == "" || oldAccount != account {
		return &authRefusal{reason: authReasonAccountChange, err: fmt.Errorf(
			"%w: the reauthorization of credential %s did not yield the same readable account",
			credential.ErrAccountChange, id)}
	}
	original, err := m.authOriginal(row.ID, p, tokens)
	if err != nil {
		return err
	}
	changed := credentialRow{
		Version:        version + 1,
		State:          string(credential.StateValid),
		Account:        account,
		ExpiresAt:      original.expiresAt,
		UpdatedAt:      m.clock.Now().UnixMilli(),
		Fields:         original.fields,
		Value:          original.value,
		ValueIssuedAt:  &original.issuedAt,
		ValueExpiresAt: original.valueExpiresAt,
	}
	err = tx.Model(&credentialRow{}).Where("id = ?", id).
		Select("version", "state", "invalid_reason", "account", "expires_at", "expiry_notified", "updated_at",
			"fields", "value", "value_issued_at", "value_expires_at",
			"lease_holder", "lease_until", "attempts", "next_attempt_at", "last_error", "failure_notified").
		Updates(&changed).Error
	if err != nil {
		return fmt.Errorf("credential.manager: writing credential %s back: %w", id, err)
	}
	holders := []credential.Holder{}
	err = tx.Raw("SELECT DISTINCT holder_kind AS kind, holder_id AS id FROM "+usesTable+
		" WHERE tenant_id = ? AND credential_id = ? AND credential_deleted = ? ORDER BY holder_kind, holder_id",
		tenantID, id, false).Scan(&holders).Error
	if err != nil {
		return fmt.Errorf("credential.manager: reading the holders of credential %s: %w", id, err)
	}
	if len(holders) > 0 {
		if err = m.changes.bump(tx, tenantID, holders); err != nil {
			return err
		}
	}
	err = tx.Model(&useRow{}).Where("credential_id = ? AND credential_deleted = ?", id, false).
		Updates(map[string]any{
			"lease_holder": "", "lease_until": nil, "attempts": 0, "next_attempt_at": nil, "last_error": "",
			"failure_notified": false,
		}).Error
	if err != nil {
		return fmt.Errorf("credential.manager: clearing the uses of credential %s: %w", id, err)
	}
	return m.changes.stage(tx, event.Event{
		Type:     credential.EventCredentialChanged,
		TenantID: tenantID,
		Payload:  credential.CredentialChanged{CredentialID: id, Version: version + 1, Holders: holders},
	})
}

// authStoredOriginal is the encoded original and shared value of an oauth
// credential, with the instants that go with them.
type authStoredOriginal struct {
	fields         string
	value          string
	issuedAt       int64
	valueExpiresAt *int64
	expiresAt      *int64
}

// authOriginal encodes tokens as the original state, provider and
// refresh_token, and the shared value, access_token and token_type. The value
// is issued now on m.clock and expires expires_in later, never without one;
// without a refresh token the original's deadline is the value's expiry.
func (m *manager) authOriginal(sessionID string, p provider, tokens authTokens) (authStoredOriginal, error) {
	state := map[string][]byte{"provider": []byte(p.name)}
	if tokens.refresh != "" {
		state["refresh_token"] = []byte(tokens.refresh)
	}
	tokenType := tokens.tokenType
	if tokenType == "" {
		tokenType = authDefaultTokenType
	}
	fields, err := encodeObject("fields", state)
	if err != nil {
		return authStoredOriginal{}, fmt.Errorf("credential.manager: authorization session %s: %w", sessionID, err)
	}
	value, err := encodeObject("value", map[string][]byte{
		"access_token": []byte(tokens.access), "token_type": []byte(tokenType),
	})
	if err != nil {
		return authStoredOriginal{}, fmt.Errorf("credential.manager: authorization session %s: %w", sessionID, err)
	}
	issued := m.clock.Now()
	out := authStoredOriginal{fields: fields, value: value, issuedAt: issued.UnixMilli()}
	if tokens.expiresIn > 0 {
		expires := issued.Add(time.Duration(tokens.expiresIn) * time.Second).UnixMilli()
		out.valueExpiresAt = &expires
		if tokens.refresh == "" {
			out.expiresAt = &expires
		}
	}
	return out, nil
}

// authSessionByState reads the unexpired session of the tenant ctx carries
// whose state digest matches state; none answers an error wrapping
// credential.ErrNotFound.
func (m *manager) authSessionByState(ctx context.Context, state string) (authSessionRow, error) {
	var row authSessionRow
	err := m.db.WithContext(ctx).Where("state_digest = ? AND expires_at > "+m.stmts.Now, authStateDigest(state)).
		Take(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return authSessionRow{}, fmt.Errorf("%w: no authorization session of the owner matches the state",
			credential.ErrNotFound)
	case err != nil:
		return authSessionRow{}, fmt.Errorf("credential.manager: reading an authorization session: %w", err)
	}
	return row, nil
}

// authClaim writes holder and a deadline of lease-duration onto a pending,
// unexpired session that holds no unexpired claim, in one statement, and
// reports whether it did. A device session must also have waited its poll
// interval since the last poll, and the statement records this poll.
func (m *manager) authClaim(ctx context.Context, tenantID string, row authSessionRow, holder string) (bool, error) {
	now := m.stmts.Now
	lease := m.tunables.leaseDuration(ctx, m.tunables.renewTimeout(ctx)).Milliseconds()
	set := "claim_holder = ?, claim_until = " + now + " + ?"
	where := " WHERE tenant_id = ? AND id = ? AND status = ? AND expires_at > " + now +
		" AND (claim_until IS NULL OR claim_until <= " + now + ")"
	if row.Flow == string(credential.FlowDevice) {
		set += ", last_polled_at = " + now
		where += " AND (last_polled_at IS NULL OR last_polled_at + poll_interval <= " + now + ")"
	}
	res := m.db.WithContext(ctx).Exec("UPDATE "+authSessionsTable+" SET "+set+where,
		holder, lease, tenantID, row.ID, string(credential.AuthPending))
	if res.Error != nil {
		return false, fmt.Errorf("credential.manager: claiming authorization session %s: %w", row.ID, res.Error)
	}
	return res.RowsAffected > 0, nil
}

// authReread reads the session again and reports whether another call holds
// an unexpired claim on it.
func (m *manager) authReread(ctx context.Context, id string) (authSessionRow, bool, error) {
	row, err := m.authLiveSession(ctx, id)
	if err != nil {
		return authSessionRow{}, false, err
	}
	if row.ClaimUntil == nil {
		return row, false, nil
	}
	now, err := m.authDatabaseNow(ctx)
	if err != nil {
		return authSessionRow{}, false, err
	}
	return row, *row.ClaimUntil > now, nil
}

// authRelease gives up holder's claim on the session, adding slowDown to its
// poll interval. A failure is not returned: the claim then lapses at its
// deadline.
func (m *manager) authRelease(ctx context.Context, tenantID, id, holder string, slowDown time.Duration) {
	m.db.WithContext(context.WithoutCancel(ctx)).Exec("UPDATE "+authSessionsTable+
		" SET claim_holder = '', claim_until = NULL, poll_interval = poll_interval + ?"+
		" WHERE tenant_id = ? AND id = ? AND claim_holder = ?",
		slowDown.Milliseconds(), tenantID, id, holder)
}

// authFail marks the session holder claims as failed for reason and returns
// cause, or an error wrapping credential.ErrAuthFailed with the reason when
// cause is nil.
func (m *manager) authFail(ctx context.Context, tenantID, id, holder, reason string, cause error) error {
	if cause == nil {
		cause = fmt.Errorf("%w: %s", credential.ErrAuthFailed, reason)
	}
	res := m.db.WithContext(context.WithoutCancel(ctx)).Exec("UPDATE "+authSessionsTable+
		" SET status = ?, reason = ?, claim_holder = '', claim_until = NULL"+
		" WHERE tenant_id = ? AND id = ? AND status = ? AND claim_holder = ?",
		string(credential.AuthFailed), reason, tenantID, id, string(credential.AuthPending), holder)
	if res.Error != nil {
		return errors.Join(cause, fmt.Errorf("credential.manager: failing authorization session %s: %w", id, res.Error))
	}
	return cause
}

// authCredentialView reads the view of credential id of the tenant ctx
// carries; a missing one, or one being deleted, answers an error wrapping
// credential.ErrNotFound.
func (m *manager) authCredentialView(ctx context.Context, id string) (credential.Credential, error) {
	var row credentialRow
	err := m.db.WithContext(ctx).Where("id = ?", id).Take(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound) || err == nil && row.Deleting:
		return credential.Credential{}, fmt.Errorf("%w: no credential %s", credential.ErrNotFound, id)
	case err != nil:
		return credential.Credential{}, fmt.Errorf("credential.manager: reading credential %s: %w", id, err)
	}
	return row.view(m.kinds.unavailable(ctx, row)), nil
}
