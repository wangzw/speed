package workload

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	jose "github.com/go-jose/go-jose/v4"

	"github.com/vislake/speed/pkg/authn"
	pkgclock "github.com/vislake/speed/pkg/clock"
)

const keySetRefetchInterval = time.Minute

// errKeySetRefetchLimited marks a key-set request the gate refused, so the
// verifier can classify the refusal.
var errKeySetRefetchLimited = errors.New("the key set was fetched less than a minute ago")

// errIssuerNotDeclared marks an identity token whose issuer the configuration
// does not declare, so the exchange can name that rejection's class.
var errIssuerNotDeclared = errors.New("the issuer is not declared")

// verifier verifies identity tokens against the declared issuers.
type verifier struct {
	client  *http.Client
	now     func() time.Time
	issuers map[string]*issuerState
}

type issuerState struct {
	config issuerConfig
	client *http.Client
	now    func() time.Time

	mu          sync.Mutex
	provider    *oidc.Provider
	keys        oidc.KeySet
	discovering chan struct{}
	discoverErr error

	gateMu      sync.Mutex
	lastFetch   time.Time
	lastFetchOK bool
}

// keySetFailure is the context slot through which the key set reports the
// classified cause of its own refusal, because go-oidc flattens the error it
// returns into a plain string.
type keySetFailure struct {
	err error
}

type keySetFailureKey struct{}

func newVerifier(c resolved) *verifier {
	v := &verifier{client: newClient(c), now: pkgclock.Real().Now, issuers: make(map[string]*issuerState, len(c.issuers))}
	for _, item := range c.issuers {
		v.issuers[item.Issuer] = &issuerState{
			config: item,
			client: v.client,
			now:    func() time.Time { return v.now() },
		}
	}
	return v
}

// verify turns a raw identity token into the workload it states. Its errors wrap
// authn.ErrTokenInvalid for a token this deployment does not accept and
// authn.ErrUnavailable when the issuer cannot be reached.
func (v *verifier) verify(ctx context.Context, raw string) (authn.Workload, error) {
	issuer, err := unverifiedIssuer(raw)
	if err != nil {
		return authn.Workload{}, err
	}
	state, ok := v.issuers[issuer]
	if !ok {
		return authn.Workload{}, fmt.Errorf("%w: %w: %q", authn.ErrTokenInvalid, errIssuerNotDeclared, issuer)
	}
	if err = state.discover(ctx); err != nil {
		return authn.Workload{}, err
	}

	failure := &keySetFailure{}
	verifyCtx := context.WithValue(ctx, keySetFailureKey{}, failure)
	verifier := oidc.NewVerifier(state.config.Issuer, state, &oidc.Config{
		SkipClientIDCheck:    true,
		SupportedSigningAlgs: state.config.Algorithms,
		Now:                  v.now,
	})
	idToken, err := verifier.Verify(oidc.ClientContext(verifyCtx, v.client), raw)
	if err != nil {
		if failure.err != nil {
			return authn.Workload{}, failure.err
		}
		return authn.Workload{}, fmt.Errorf("%w: the identity token is not valid: %w", authn.ErrTokenInvalid, err)
	}
	if idToken.Subject == "" {
		return authn.Workload{}, fmt.Errorf("%w: the identity token names no subject", authn.ErrTokenInvalid)
	}
	if !audienceIntersects(idToken.Audience, state.config.Audiences) {
		return authn.Workload{}, fmt.Errorf("%w: the identity token's audience is not one the issuer may serve",
			authn.ErrTokenInvalid)
	}
	claims := make(map[string]any)
	if err := idToken.Claims(&claims); err != nil {
		return authn.Workload{}, fmt.Errorf("%w: reading the identity token's claims: %w", authn.ErrTokenInvalid, err)
	}
	return authn.Workload{Issuer: idToken.Issuer, Subject: idToken.Subject, Claims: claims}, nil
}

func (s *issuerState) discover(ctx context.Context) error {
	s.mu.Lock()
	if s.provider != nil {
		s.mu.Unlock()
		return nil
	}
	if wait := s.discovering; wait != nil {
		s.mu.Unlock()
		select {
		case <-wait:
			s.mu.Lock()
			err := s.discoverErr
			s.mu.Unlock()
			return err
		case <-ctx.Done():
			return fmt.Errorf("%w: waiting for the issuer %q's discovery: %w",
				authn.ErrUnavailable, s.config.Issuer, ctx.Err())
		}
	}
	done := make(chan struct{})
	s.discovering = done
	s.mu.Unlock()

	// The fetch is detached from the request that started it, so cancelling
	// that request does not fail the ones waiting on the same discovery.
	go s.runDiscovery(context.WithoutCancel(ctx), done)

	select {
	case <-done:
		s.mu.Lock()
		err := s.discoverErr
		s.mu.Unlock()
		return err
	case <-ctx.Done():
		return fmt.Errorf("%w: waiting for the issuer %q's discovery: %w",
			authn.ErrUnavailable, s.config.Issuer, ctx.Err())
	}
}

// runDiscovery fetches the discovery document and records its outcome for the
// waiters, independently of the request that started it.
func (s *issuerState) runDiscovery(ctx context.Context, done chan struct{}) {
	provider, keys, err := s.fetchDiscovery(ctx)
	s.mu.Lock()
	if err == nil {
		s.provider = provider
		s.keys = keys
	}
	s.discoverErr = err
	s.discovering = nil
	close(done)
	s.mu.Unlock()
}

func (s *issuerState) fetchDiscovery(ctx context.Context) (*oidc.Provider, oidc.KeySet, error) {
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, s.client), s.config.Issuer)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: discovering the issuer %q: %w", authn.ErrUnavailable, s.config.Issuer, err)
	}
	var metadata struct {
		JWKSURL string `json:"jwks_uri"`
	}
	if err := provider.Claims(&metadata); err != nil {
		return nil, nil, fmt.Errorf("%w: reading the discovery document of %q: %w",
			authn.ErrUnavailable, s.config.Issuer, err)
	}
	if metadata.JWKSURL == "" {
		return nil, nil, fmt.Errorf("%w: the discovery document of %q names no key set", authn.ErrUnavailable, s.config.Issuer)
	}
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), s.keyClient()), metadata.JWKSURL)
	return provider, keys, nil
}

// keyClient is a copy of the issuer's restricted client whose transport gates
// the key-set fetches.
func (s *issuerState) keyClient() *http.Client {
	client := *s.client
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client.Transport = &keyFetchTransport{base: base, state: s}
	return &client
}

type keyFetchTransport struct {
	base  http.RoundTripper
	state *issuerState
}

func (t *keyFetchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !t.state.allowKeyFetch() {
		return nil, errKeySetRefetchLimited
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		t.state.recordKeyFetch(false)
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		t.state.recordKeyFetch(false)
		return resp, nil
	}
	original := resp.Body
	defer func() { _ = original.Close() }()
	data, err := io.ReadAll(original)
	if err != nil {
		t.state.recordKeyFetch(false)
		return nil, err
	}
	if err := decodeKeySet(data); err != nil {
		t.state.recordKeyFetch(false)
		return nil, err
	}
	t.state.recordKeyFetch(true)
	resp.Body = io.NopCloser(bytes.NewReader(data))
	return resp, nil
}

// keySetAlgorithms are the JWK algorithms go-oidc parses; a key that advertises
// another is skipped there, so it is skipped here too. go-oidc adds ML-DSA on
// Go 1.27 (oidc/mldsa.go), and a differential test holds this list to its
// decoding.
var keySetAlgorithms = map[string]bool{
	oidc.RS256: true, oidc.RS384: true, oidc.RS512: true,
	oidc.PS256: true, oidc.PS384: true, oidc.PS512: true,
	oidc.ES256: true, oidc.ES384: true, oidc.ES512: true,
	oidc.EdDSA: true, string(jose.MLDSA44): true, string(jose.MLDSA65): true, string(jose.MLDSA87): true,
}

// decodeKeySet reports whether body carries a key set go-oidc can read.
func decodeKeySet(body []byte) error {
	var raw struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return fmt.Errorf("decoding the key set: %w", err)
	}
	for _, item := range raw.Keys {
		var metadata struct {
			Alg string `json:"alg"`
		}
		if err := json.Unmarshal(item, &metadata); err != nil {
			return fmt.Errorf("decoding the key set: %w", err)
		}
		if metadata.Alg != "" && !keySetAlgorithms[metadata.Alg] {
			continue
		}
		var key jose.JSONWebKey
		if err := json.Unmarshal(item, &key); err != nil && !errors.Is(err, jose.ErrUnsupportedKeyType) {
			return fmt.Errorf("decoding the key set: %w", err)
		}
	}
	return nil
}

func (s *issuerState) allowKeyFetch() bool {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	now := s.now()
	if !s.lastFetch.IsZero() && now.Sub(s.lastFetch) < keySetRefetchInterval {
		return false
	}
	s.lastFetch = now
	return true
}

func (s *issuerState) recordKeyFetch(ok bool) {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	s.lastFetchOK = ok
}

func (s *issuerState) lastFetchSucceeded() bool {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	return s.lastFetchOK
}

// VerifySignature is the key set the verifier hands go-oidc.
func (s *issuerState) VerifySignature(ctx context.Context, jwt string) ([]byte, error) {
	kid, err := keyID(jwt, s.config.Algorithms)
	if err != nil {
		return nil, s.fail(ctx, err)
	}
	if kid == "" {
		return nil, s.fail(ctx, fmt.Errorf("%w: the identity token names no key identifier", authn.ErrTokenInvalid))
	}

	s.mu.Lock()
	keys := s.keys
	s.mu.Unlock()
	if keys == nil {
		return nil, s.fail(ctx, fmt.Errorf("%w: the issuer's key set is not loaded", authn.ErrUnavailable))
	}

	payload, err := keys.VerifySignature(ctx, jwt)
	if err != nil {
		if errors.Is(err, errKeySetRefetchLimited) {
			if s.lastFetchSucceeded() {
				return nil, s.fail(ctx, fmt.Errorf("%w: the key-set refetch is throttled and the key set was "+
					"fetched less than a minute ago", authn.ErrTokenInvalid))
			}
			return nil, s.fail(ctx, fmt.Errorf("%w: the issuer's key set failed to fetch and may not be retried "+
				"yet: %w", authn.ErrUnavailable, err))
		}
		if isKeyFetchFailure(err) {
			return nil, s.fail(ctx, fmt.Errorf("%w: fetching the issuer's keys: %w", authn.ErrUnavailable, err))
		}
		return nil, s.fail(ctx, fmt.Errorf("%w: the identity token's signature does not verify: %w",
			authn.ErrTokenInvalid, err))
	}
	return payload, nil
}

func (s *issuerState) fail(ctx context.Context, err error) error {
	if holder, ok := ctx.Value(keySetFailureKey{}).(*keySetFailure); ok {
		holder.err = err
	}
	return err
}

func unverifiedIssuer(raw string) (string, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("%w: the identity token is not a compact JWT", authn.ErrTokenInvalid)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("%w: the identity token's payload is not base64url: %w", authn.ErrTokenInvalid, err)
	}
	var claims struct {
		Issuer string `json:"iss"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", fmt.Errorf("%w: the identity token's claims are not JSON: %w", authn.ErrTokenInvalid, err)
	}
	if claims.Issuer == "" {
		return "", fmt.Errorf("%w: the identity token names no issuer", authn.ErrTokenInvalid)
	}
	return claims.Issuer, nil
}

func keyID(raw string, algorithms []string) (string, error) {
	allowed := make([]jose.SignatureAlgorithm, 0, len(algorithms))
	for _, alg := range algorithms {
		allowed = append(allowed, jose.SignatureAlgorithm(alg))
	}
	jws, err := jose.ParseSignedCompact(raw, allowed)
	if err != nil {
		return "", fmt.Errorf("%w: the identity token's header is not a signed JWT header: %w",
			authn.ErrTokenInvalid, err)
	}
	if len(jws.Signatures) != 1 {
		return "", fmt.Errorf("%w: the identity token does not carry exactly one signature", authn.ErrTokenInvalid)
	}
	return jws.Signatures[0].Header.KeyID, nil
}

// isKeyFetchFailure reports whether go-oidc failed to fetch the key set rather
// than to verify the signature: it wraps the former with this prefix and the
// latter without it.
func isKeyFetchFailure(err error) bool {
	return strings.Contains(err.Error(), "fetching keys")
}

func audienceIntersects(audience, accepted []string) bool {
	for _, a := range audience {
		for _, b := range accepted {
			if a == b {
				return true
			}
		}
	}
	return false
}
