package manager

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/oauth2"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/internal/egress"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	// authStateBytes is the amount of randomness in a callback state.
	authStateBytes = 32
	// authDefaultPollInterval is the device poll interval when the provider
	// advertises none (RFC 8628 3.2).
	authDefaultPollInterval = 5 * time.Second
	// authMaxAnswer is the largest provider answer read.
	authMaxAnswer = 1 << 20
)

// Begin starts an authorization. See credential.Authorizer.
func (m *manager) Begin(ctx context.Context, r credential.AuthRequest) (credential.AuthSession, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return credential.AuthSession{}, err
	}
	p, err := m.authProviderFor(r)
	if err != nil {
		return credential.AuthSession{}, err
	}
	if err = m.authCheckAddresses(ctx, p); err != nil {
		return credential.AuthSession{}, err
	}
	if r.Credential != "" {
		err = m.authCheckTarget(ctx, r)
	} else {
		err = m.authCheckQuota(ctx, m.db.WithContext(ctx), tenantID, r.Owner.User)
	}
	if err != nil {
		return credential.AuthSession{}, err
	}
	if r.NewID != "" {
		inUse, lookupErr := authIDInUse(m.db.WithContext(ctx), tenantID, r.NewID)
		if lookupErr != nil {
			return credential.AuthSession{}, lookupErr
		}
		if inUse {
			return credential.AuthSession{}, fmt.Errorf("%w: the credential ID %q is in use in the tenant",
				credential.ErrInvalidSpec, r.NewID)
		}
	}

	scopes := r.Scopes
	if len(scopes) == 0 {
		scopes = p.scopes
	}
	encodedScopes, err := encodeScopes(scopes)
	if err != nil {
		return credential.AuthSession{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return credential.AuthSession{}, fmt.Errorf("credential.manager: generating a session ID: %w", err)
	}
	row := authSessionRow{
		TenantID:         tenant.ID(tenantID),
		ID:               id.String(),
		Provider:         p.name,
		Flow:             string(r.Flow),
		OwnerUser:        r.Owner.User,
		Name:             r.Name,
		Description:      r.Description,
		CreatedBy:        r.CreatedBy,
		Scopes:           encodedScopes,
		Unattended:       r.Unattended,
		NewID:            r.NewID,
		TargetCredential: r.Credential,
		Status:           string(credential.AuthPending),
	}
	ttl := m.tunables.authSessionTTL(ctx)
	var state, address string
	var deviceLifetime time.Duration
	if r.Flow == credential.FlowCode {
		state, err = authNewState()
		if err != nil {
			return credential.AuthSession{}, err
		}
		digest := authStateDigest(state)
		row.StateDigest = &digest
		row.Verifier = oauth2.GenerateVerifier()
		address = p.authConfig(scopes).AuthCodeURL(state, oauth2.S256ChallengeOption(row.Verifier))
	} else {
		if deviceLifetime, err = m.authRequestDevice(ctx, p, scopes, &row); err != nil {
			return credential.AuthSession{}, err
		}
	}
	now, err := m.authDatabaseNow(ctx)
	if err != nil {
		return credential.AuthSession{}, err
	}
	row.ExpiresAt = now + ttl.Milliseconds()
	if deviceLifetime > 0 {
		row.ExpiresAt = min(row.ExpiresAt, now+deviceLifetime.Milliseconds())
	}
	if err = m.authInsertSession(ctx, &row); err != nil {
		return credential.AuthSession{}, err
	}
	session := row.view()
	session.State = state
	session.URL = address
	return session, nil
}

// Session reads a session without asking the provider. See
// credential.Authorizer.
func (m *manager) Session(ctx context.Context, id string) (credential.AuthSession, error) {
	if _, err := tenantOf(ctx); err != nil {
		return credential.AuthSession{}, err
	}
	row, err := m.authLiveSession(ctx, id)
	if err != nil {
		return credential.AuthSession{}, err
	}
	return row.view(), nil
}

// Cancel deletes an unfinished session. A completed or failed session is left
// as it is and answers nil. See credential.Authorizer.
func (m *manager) Cancel(ctx context.Context, id string) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	deleted, err := m.authDeleteUnclaimed(ctx, tenantID, id)
	if err != nil || deleted {
		return err
	}
	row, err := m.authLiveSession(ctx, id)
	if err != nil {
		return err
	}
	if row.Status == string(credential.AuthPending) {
		return fmt.Errorf("%w: authorization session %s is being completed", credential.ErrPending, id)
	}
	return nil
}

// Providers returns the configured provider names in alphabetical order, an
// empty slice when there are none. See credential.Authorizer.
func (m *manager) Providers(ctx context.Context) ([]string, error) {
	if _, err := tenantOf(ctx); err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(m.cfg.providers))
	if names == nil {
		names = []string{}
	}
	return names, nil
}

// authProviderFor returns the provider r names, or an error wrapping
// credential.ErrInvalidSpec when r cannot start an authorization.
func (m *manager) authProviderFor(r credential.AuthRequest) (provider, error) {
	p, ok := m.cfg.providers[r.Provider]
	if !ok {
		return provider{}, fmt.Errorf("%w: provider %q is not configured", credential.ErrInvalidSpec, r.Provider)
	}
	switch r.Flow {
	case credential.FlowCode:
		if p.authURL == nil {
			return provider{}, fmt.Errorf("%w: provider %q has no authorization address",
				credential.ErrInvalidSpec, r.Provider)
		}
	case credential.FlowDevice:
		if p.deviceURL == nil {
			return provider{}, fmt.Errorf("%w: provider %q has no device authorization address",
				credential.ErrInvalidSpec, r.Provider)
		}
	default:
		return provider{}, fmt.Errorf("%w: unknown authorization flow %q", credential.ErrInvalidSpec, r.Flow)
	}
	if r.Name == "" {
		return provider{}, fmt.Errorf("%w: the credential name is empty", credential.ErrInvalidSpec)
	}
	return p, nil
}

// authCheckAddresses judges p's addresses as its outbound client would,
// within renew-timeout.
func (m *manager) authCheckAddresses(ctx context.Context, p provider) error {
	ctx, cancel := context.WithTimeout(ctx, m.tunables.renewTimeout(ctx))
	defer cancel()
	return checkProviderAddresses(ctx, p, net.DefaultResolver.LookupNetIP, p.egressOptions(nil))
}

// authCheckTarget answers an error wrapping credential.ErrNotFound unless the
// credential r reauthorizes exists in the tenant, is not being deleted, is of
// the oauth kind and belongs to r's provider and owner.
func (m *manager) authCheckTarget(ctx context.Context, r credential.AuthRequest) error {
	row, found, err := m.authTarget(ctx, r.Credential)
	if err != nil {
		return err
	}
	if !found || row.Deleting || row.Kind != kindOAuth || row.Provider != r.Provider ||
		row.OwnerUser != r.Owner.User {
		return fmt.Errorf("%w: the owner has no %s credential %s of provider %q",
			credential.ErrNotFound, kindOAuth, r.Credential, r.Provider)
	}
	return nil
}

// authCheckQuota answers an error wrapping credential.ErrQuotaExceeded when
// the owner already holds as many credentials as its limit allows, counted
// through db; a limit of zero is no limit.
func (m *manager) authCheckQuota(ctx context.Context, db *gorm.DB, tenantID, ownerUser string) error {
	limit := m.tunables.userMaxCredentials(ctx)
	if ownerUser == "" {
		limit = m.tunables.tenantMaxCredentials(ctx, tenantID)
	}
	if limit <= 0 {
		return nil
	}
	n, err := authCountCredentials(db, tenantID, ownerUser)
	if err != nil {
		return err
	}
	if n >= int64(limit) {
		return fmt.Errorf("%w: the owner holds %d credentials, the limit is %d", credential.ErrQuotaExceeded, n, limit)
	}
	return nil
}

// authRequestDevice asks the provider's device authorization endpoint for a
// device code (RFC 8628 3.1) through the provider's client, within ctx and
// renew-timeout, and fills the device columns of row. It returns how long the
// provider keeps the code, zero when it did not say.
func (m *manager) authRequestDevice(ctx context.Context, p provider, scopes []string, row *authSessionRow) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, m.tunables.renewTimeout(ctx))
	defer cancel()
	form := url.Values{}
	if len(scopes) > 0 {
		form.Set("scope", strings.Join(scopes, " "))
	}
	status, body, err := authProviderPost(ctx, m.kinds.providerClient(p.name), p, p.deviceURL, form)
	if err != nil {
		return 0, authProviderFailure(p.name, "device authorization", err)
	}
	if status < 200 || status > 299 {
		return 0, authProviderFailure(p.name, "device authorization", authAnswered(status, ""))
	}
	var answer oauth2.DeviceAuthResponse
	if json.Unmarshal(body, &answer) != nil || answer.DeviceCode == "" || answer.UserCode == "" {
		return 0, fmt.Errorf("%w: provider %q: the device authorization answer lacks a code",
			credential.ErrUpstream, p.name)
	}
	row.DeviceCode = answer.DeviceCode
	row.UserCode = answer.UserCode
	row.VerificationURL = answer.VerificationURI
	interval := time.Duration(answer.Interval) * time.Second
	if interval <= 0 {
		interval = authDefaultPollInterval
	}
	row.PollInterval = interval.Milliseconds()
	if answer.Expiry.IsZero() {
		return 0, nil
	}
	// x/oauth2 turns expires_in into an instant on the process clock.
	return max(time.Until(answer.Expiry), time.Millisecond), nil
}

// authProviderPost posts form to target through client, authenticating as p:
// with HTTP Basic when p has a secret (RFC 6749 2.3.1), with client_id in the
// form otherwise. It returns the answer's status and body, and refuses a body
// larger than authMaxAnswer.
func authProviderPost(ctx context.Context, client *http.Client, p provider, target *url.URL, form url.Values) (int, []byte, error) {
	if p.clientSecret == "" {
		form.Set("client_id", p.clientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, authURLString(target), strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, fmt.Errorf("building the request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if p.clientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(p.clientID), url.QueryEscape(p.clientSecret))
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, authMaxAnswer+1))
	if err != nil {
		return 0, nil, err
	}
	if len(body) > authMaxAnswer {
		return 0, nil, errors.New("the answer is too large")
	}
	return resp.StatusCode, body, nil
}

// authAnswered is the error of a provider answer with status and the OAuth
// error code code, in the form authProviderFailure and authProviderError
// classify; it carries no body.
func authAnswered(status int, code string) error {
	return &oauth2.RetrieveError{Response: &http.Response{StatusCode: status}, ErrorCode: code}
}

// authProviderFailure classifies a failed request to a provider without
// repeating anything the provider answered: a destination the outbound client
// refused wraps credential.ErrAddressNotAllowed, everything else
// credential.ErrUpstream.
func authProviderFailure(providerName, step string, err error) error {
	if errors.Is(err, egress.ErrDestinationDenied) {
		return fmt.Errorf("%w: provider %q: %s: the outbound client refused the destination address",
			credential.ErrAddressNotAllowed, providerName, step)
	}
	if retrieve, ok := errors.AsType[*oauth2.RetrieveError](err); ok && retrieve.Response != nil {
		return fmt.Errorf("%w: provider %q: %s: the provider answered status %d",
			credential.ErrUpstream, providerName, step, retrieve.Response.StatusCode)
	}
	if transport, ok := errors.AsType[*url.Error](err); ok {
		return fmt.Errorf("%w: provider %q: %s: %w", credential.ErrUpstream, providerName, step, transport.Err)
	}
	return fmt.Errorf("%w: provider %q: %s: the provider's answer could not be read",
		credential.ErrUpstream, providerName, step)
}

// authNewState returns a fresh callback state: random bytes in base64url.
func authNewState() (string, error) {
	b := make([]byte, authStateBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("credential.manager: generating a state: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// authConfig returns the x/oauth2 configuration of p for scopes. The client
// authentication style is detected at the first token request.
func (p provider) authConfig(scopes []string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     p.clientID,
		ClientSecret: p.clientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:       authURLString(p.authURL),
			TokenURL:      authURLString(p.tokenURL),
			DeviceAuthURL: authURLString(p.deviceURL),
			AuthStyle:     oauth2.AuthStyleAutoDetect,
		},
		RedirectURL: authURLString(p.redirectURL),
		Scopes:      scopes,
	}
}

func authURLString(u *url.URL) string {
	if u == nil {
		return ""
	}
	return u.String()
}
