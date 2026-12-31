package manager

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/vislake/speed/pkg/credential"
)

// The keys of an oauth credential's original state and shared value.
const (
	oauthStateProvider = "provider"
	oauthStateRefresh  = "refresh_token"
	oauthValueAccess   = "access_token"
	oauthValueType     = "token_type"
)

// oauthRenewer is the Renewer of the built-in oauth kind. It reads the
// provider configuration through m when it is called, and keeps nothing
// between calls.
type oauthRenewer struct {
	m *manager
}

func newOAuthRenewer(m *manager) credential.Renewer { return oauthRenewer{m: m} }

// PerHolder is false: every use of an oauth credential shares one value.
func (oauthRenewer) PerHolder() bool { return false }

// Renew trades the refresh token of state for an access token through s.HTTP.
// The new state carries a refresh token only when the provider rotated it;
// otherwise the old one stays in use. See credential.Renewer.
func (r oauthRenewer) Renew(ctx context.Context, s credential.Support, state map[string][]byte, _ map[string]string) (credential.Renewed, error) {
	p, err := r.provider(state)
	if err != nil {
		return credential.Renewed{}, err
	}
	refresh := string(state[oauthStateRefresh])
	if refresh == "" {
		return credential.Renewed{}, fmt.Errorf("%w: the original of provider %q holds no refresh token",
			credential.ErrRejected, p.name)
	}
	source := p.authConfig(nil).TokenSource(context.WithValue(ctx, oauth2.HTTPClient, s.HTTP),
		&oauth2.Token{RefreshToken: refresh})
	tok, err := source.Token()
	if err != nil {
		if code, explicit := authProviderError(err); explicit && code == "invalid_grant" {
			return credential.Renewed{}, fmt.Errorf("%w: provider %q refused the refresh token",
				credential.ErrRejected, p.name)
		}
		return credential.Renewed{}, authProviderFailure(p.name, "token refresh", err)
	}
	tokenType := tok.TokenType
	if tokenType == "" {
		tokenType = authDefaultTokenType
	}
	out := credential.Renewed{Fields: map[string][]byte{
		oauthValueAccess: []byte(tok.AccessToken),
		oauthValueType:   []byte(tokenType),
	}}
	if expiresIn := authExpiresIn(tok); expiresIn > 0 {
		out.ExpiresAt = s.Now().Add(time.Duration(expiresIn) * time.Second)
	}
	if tok.RefreshToken != "" && tok.RefreshToken != refresh {
		out.State = map[string][]byte{
			oauthStateProvider: []byte(p.name),
			oauthStateRefresh:  []byte(tok.RefreshToken),
		}
	}
	return out, nil
}

// Revoke revokes the access token in fields when the provider has a
// revocation address, and does nothing when it has none. See
// credential.Renewer.
func (r oauthRenewer) Revoke(ctx context.Context, s credential.Support, state, fields map[string][]byte) error {
	p, err := r.provider(state)
	if err != nil || p.revokeURL == nil {
		return err
	}
	return oauthRevoke(ctx, s.HTTP, p, string(fields[oauthValueAccess]), oauthValueAccess)
}

// Discard revokes the refresh token of state and the access token of value,
// each once, when the provider has a revocation address. A failure of one
// does not keep the other from being revoked; the first failure is returned.
// See credential.Renewer.
func (r oauthRenewer) Discard(ctx context.Context, s credential.Support, state, value map[string][]byte) error {
	p, err := r.provider(state)
	if err != nil || p.revokeURL == nil {
		return err
	}
	refreshErr := oauthRevoke(ctx, s.HTTP, p, string(state[oauthStateRefresh]), oauthStateRefresh)
	accessErr := oauthRevoke(ctx, s.HTTP, p, string(value[oauthValueAccess]), oauthValueAccess)
	return cmp.Or(refreshErr, accessErr)
}

// provider returns the configured provider state names. A state naming none,
// or a provider no longer configured, answers an error that wraps no
// sentinel: the provider has not rejected anything.
func (r oauthRenewer) provider(state map[string][]byte) (provider, error) {
	name := string(state[oauthStateProvider])
	p, ok := r.m.cfg.providers[name]
	if name == "" || !ok {
		return provider{}, fmt.Errorf("credential.manager: provider %q of the oauth original is not configured", name)
	}
	return p, nil
}

// oauthRevoke asks p's revocation endpoint to revoke token (RFC 7009) through
// client, authenticating as the device token request does. An empty token is
// not sent.
func oauthRevoke(ctx context.Context, client *http.Client, p provider, token, hint string) error {
	if token == "" {
		return nil
	}
	form := url.Values{"token": {token}, "token_type_hint": {hint}}
	if p.clientSecret == "" {
		form.Set("client_id", p.clientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.revokeURL.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("credential.manager: building the revocation request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if p.clientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(p.clientID), url.QueryEscape(p.clientSecret))
	}
	resp, err := client.Do(req)
	if err != nil {
		return authProviderFailure(p.name, "revocation", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, authMaxAnswer))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return authProviderFailure(p.name, "revocation", &oauth2.RetrieveError{Response: resp})
	}
	return nil
}
