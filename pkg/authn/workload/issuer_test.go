package workload

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/log"
)

const testAudience = "speed"

func testContext(t *testing.T) context.Context {
	t.Helper()
	return log.WithLogger(t.Context(), slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func useClient(t *testing.T, client *http.Client) {
	t.Helper()
	previous := newClient
	newClient = func(resolved) *http.Client { return client }
	t.Cleanup(func() { newClient = previous })
}

func useEgressClient(t *testing.T) {
	t.Helper()
	previous := newClient
	newClient = newEgressClient
	t.Cleanup(func() { newClient = previous })
}

func testVerifier(t *testing.T, d *localIssuer, audiences, algorithms []string) *verifier {
	t.Helper()
	useClient(t, d.server.Client())
	return newVerifier(resolved{
		issuers: []issuerConfig{{Issuer: d.issuerURL(), Audiences: audiences, Algorithms: algorithms}},
	})
}

func mustSign(t *testing.T, d *localIssuer, claims map[string]any, kid string) string {
	t.Helper()
	raw, err := d.sign(claims, kid)
	if err != nil {
		t.Fatalf("signing an identity token: %v", err)
	}
	return raw
}

// TestADeclaredIssuerIsVerifiedOnFirstUse checks that a declared issuer's token
// verifies with one discovery fetch and its claims reach the workload.
func TestADeclaredIssuerIsVerifiedOnFirstUse(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})

	if discovery, _ := d.counts(); discovery != 0 {
		t.Fatalf("the verifier fetched discovery %d times at construction, want none", discovery)
	}
	w, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "rsa"))
	if err != nil {
		t.Fatalf("verifying a token from a declared issuer: %v", err)
	}
	if w.Issuer != d.issuerURL() || w.Subject != "repo:example/owner/repo:ref:refs/heads/main" {
		t.Errorf("the workload is %#v, want the token's issuer and subject", w)
	}
	if w.Claims["repository"] != "example/owner/repo" {
		t.Errorf("the claims are %v, want the token's repository claim", w.Claims)
	}
	if discovery, _ := d.counts(); discovery != 1 {
		t.Errorf("discovery was fetched %d times, want once", discovery)
	}
}

// TestAnES256TokenIsAccepted checks that a token signed with a declared ES256
// algorithm verifies.
func TestAnES256TokenIsAccepted(t *testing.T) {
	d := newLocalIssuer(t)
	d.addECDSAKey("ec")
	v := testVerifier(t, d, []string{testAudience}, []string{"ES256"})

	if _, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "ec")); err != nil {
		t.Fatalf("verifying an ES256 token: %v", err)
	}
}

// TestAnUndeclaredIssuerIsRefused checks that an issuer outside the
// configuration is refused without a discovery fetch.
func TestAnUndeclaredIssuerIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	claims := d.claims()
	claims["iss"] = "https://issuer.example.com"

	_, err := v.verify(testContext(t), mustSign(t, d, claims, "rsa"))
	if !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("an undeclared issuer gave %v, want ErrTokenInvalid", err)
	}
	if discovery, _ := d.counts(); discovery != 0 {
		t.Errorf("discovery was fetched %d times for an undeclared issuer, want none", discovery)
	}
}

// TestABadSignatureIsRefused checks that a token signed with another key is
// refused.
func TestABadSignatureIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := signClaims(d.claims(), "rsa", jose.RS256, other)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := v.verify(testContext(t), raw); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("a bad signature gave %v, want ErrTokenInvalid", err)
	}
}

// TestAnAlgorithmOffTheListIsRefused checks that a token signed with an
// algorithm the issuer does not declare is refused.
func TestAnAlgorithmOffTheListIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	d.addECDSAKey("ec")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})

	if _, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "ec")); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("an ES256 token where only RS256 is declared gave %v, want ErrTokenInvalid", err)
	}
}

// TestAnUnsignedTokenIsRefused checks that an alg none token is refused.
func TestAnUnsignedTokenIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT","kid":"rsa"}`))
	payload, err := json.Marshal(d.claims())
	if err != nil {
		t.Fatal(err)
	}
	raw := header + "." + base64.RawURLEncoding.EncodeToString(payload) + "."

	if _, err := v.verify(testContext(t), raw); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("an unsigned token gave %v, want ErrTokenInvalid", err)
	}
}

// TestASymmetricTokenIsRefused checks that a symmetric HS256 token is refused.
func TestASymmetricTokenIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	raw, err := signClaims(d.claims(), "rsa", jose.HS256, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := v.verify(testContext(t), raw); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("an HS256 token gave %v, want ErrTokenInvalid", err)
	}
}

// TestADisjointAudienceIsRefused checks that a token whose audience does not
// intersect the issuer's is refused.
func TestADisjointAudienceIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	claims := d.claims()
	claims["aud"] = []string{"someone-else"}

	if _, err := v.verify(testContext(t), mustSign(t, d, claims, "rsa")); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("a disjoint audience gave %v, want ErrTokenInvalid", err)
	}
}

// TestAnExpiredTokenIsRefused checks that a token past its expiry is refused.
func TestAnExpiredTokenIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	claims := d.claims()
	claims["exp"] = time.Now().Add(-time.Minute).Unix()

	if _, err := v.verify(testContext(t), mustSign(t, d, claims, "rsa")); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("an expired token gave %v, want ErrTokenInvalid", err)
	}
}

// TestAMissingSubjectIsRefused checks that a token naming no subject is refused.
func TestAMissingSubjectIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	claims := d.claims()
	delete(claims, "sub")

	if _, err := v.verify(testContext(t), mustSign(t, d, claims, "rsa")); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("a token with no subject gave %v, want ErrTokenInvalid", err)
	}
}

// TestAMissingKeyIdentifierIsRefused checks that a token naming no key
// identifier is refused.
func TestAMissingKeyIdentifierIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	key := d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	raw, err := signClaims(d.claims(), "", jose.RS256, key)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := v.verify(testContext(t), raw); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("a token with no key identifier gave %v, want ErrTokenInvalid", err)
	}
}

// TestDiscoveryFailureIsUnavailableAndNotKept checks that a failed discovery is
// unavailable and retried on the next verification.
func TestDiscoveryFailureIsUnavailableAndNotKept(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	raw := mustSign(t, d, d.claims(), "rsa")

	d.setDiscoveryStatus(http.StatusServiceUnavailable)
	if _, err := v.verify(testContext(t), raw); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("a failed discovery gave %v, want ErrUnavailable", err)
	}
	d.setDiscoveryStatus(0)
	if _, err := v.verify(testContext(t), raw); err != nil {
		t.Fatalf("verifying after discovery recovered: %v", err)
	}
	if discovery, _ := d.counts(); discovery != 2 {
		t.Errorf("discovery was fetched %d times, want the failed attempt and the retry", discovery)
	}
}

// TestAFailedKeySetFetchIsUnavailable checks that a failed key-set fetch is
// unavailable.
func TestAFailedKeySetFetchIsUnavailable(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	d.setJWKSStatus(http.StatusServiceUnavailable)

	if _, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "rsa")); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("a failed key-set fetch gave %v, want ErrUnavailable", err)
	}
}

// TestAKeySetThatDoesNotDecodeLeavesTheFetchFailed checks that a 200 response
// whose body is not a key set is a failed fetch, so a throttled refetch within
// the minute answers unavailable rather than invalid.
func TestAKeySetThatDoesNotDecodeLeavesTheFetchFailed(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	clock := time.Now()
	v.now = func() time.Time { return clock }

	d.setJWKSBody(`{"keys": not json`)
	_, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "rsa"))
	if !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("a key set that does not decode gave %v, want ErrUnavailable", err)
	}
	if !strings.Contains(err.Error(), "decod") {
		t.Errorf("the refusal is %v, want it to name the decode failure", err)
	}

	d.setJWKSBody("")
	second := d.addRSAKey("second")
	raw, err := signClaims(d.claims(), "second", jose.RS256, second)
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Second)
	_, err = v.verify(testContext(t), raw)
	if !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("a new key within the interval after a failed decode gave %v, want ErrUnavailable", err)
	}
	if errors.Is(err, authn.ErrTokenInvalid) {
		t.Errorf("the refusal counts as ErrTokenInvalid: %v", err)
	}
}

// TestKnownKeyIsServedWithoutARefetch checks that two tokens from the same key
// cost one key-set fetch.
func TestKnownKeyIsServedWithoutARefetch(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	raw := mustSign(t, d, d.claims(), "rsa")

	for range 2 {
		if _, err := v.verify(testContext(t), raw); err != nil {
			t.Fatalf("verifying: %v", err)
		}
	}
	if _, jwks := d.counts(); jwks != 1 {
		t.Errorf("the key set was fetched %d times, want once for a known key", jwks)
	}
}

// TestASecondUnknownKeyWithinAMinuteIsRefused checks that a second unknown key
// inside the interval is refused without a fetch.
func TestASecondUnknownKeyWithinAMinuteIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	clock := time.Now()
	v.now = func() time.Time { return clock }

	if _, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "rsa")); err != nil {
		t.Fatalf("verifying the first token: %v", err)
	}
	second, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := signClaims(d.claims(), "second", jose.RS256, second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.verify(testContext(t), raw); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("a second unknown key within a minute gave %v, want ErrTokenInvalid", err)
	}
	if _, jwks := d.counts(); jwks != 1 {
		t.Errorf("the key set was fetched %d times, want no fetch for a throttled unknown key", jwks)
	}
}

// TestAnUnknownKeyIsAllowedAfterAMinute checks that an unknown key fetches the
// key set again after the interval.
func TestAnUnknownKeyIsAllowedAfterAMinute(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	clock := time.Now()
	v.now = func() time.Time { return clock }

	if _, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "rsa")); err != nil {
		t.Fatalf("verifying the first token: %v", err)
	}
	second := d.addRSAKey("second")
	raw, err := signClaims(d.claims(), "second", jose.RS256, second)
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute + time.Second)
	if _, err := v.verify(testContext(t), raw); err != nil {
		t.Fatalf("verifying a new key after the interval: %v", err)
	}
	if _, jwks := d.counts(); jwks != 2 {
		t.Errorf("the key set was fetched %d times, want the initial fetch and the one after the interval", jwks)
	}
}

// TestABadSignatureWithAKnownKeyDoesNotRefetch checks that five bad-signature
// tokens naming a verified key identifier leave the key set fetched once.
func TestABadSignatureWithAKnownKeyDoesNotRefetch(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	if _, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "rsa")); err != nil {
		t.Fatalf("verifying a token from the issuer: %v", err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	forged, err := signClaims(d.claims(), "rsa", jose.RS256, other)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		if _, err := v.verify(testContext(t), forged); !errors.Is(err, authn.ErrTokenInvalid) {
			t.Fatalf("forged token %d gave %v, want ErrTokenInvalid", i, err)
		}
	}
	if _, jwks := d.counts(); jwks != 1 {
		t.Errorf("the key set was fetched %d times, want once", jwks)
	}
}

// TestACaseSensitiveKeyIdentifierIsRefused checks that a validly signed token
// spelling its key identifier KID is refused without fetching the key set.
func TestACaseSensitiveKeyIdentifierIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	key := d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	raw := signClaimsWithHeader(t, d.claims(), jose.RS256, key, jose.HeaderKey("KID"), "rsa")

	if _, err := v.verify(testContext(t), raw); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("a token with a KID header gave %v, want ErrTokenInvalid", err)
	}
	if _, jwks := d.counts(); jwks != 0 {
		t.Errorf("the key set was fetched %d times, want none", jwks)
	}
}

// TestAValidTokenVerifiesAfterAThrottledUnknownKey checks that a forged unknown
// key does not stop a valid token from verifying within the same minute. The
// forged token comes first, so a key copied from the fetched set but not used
// yet must still verify from the cache.
func TestAValidTokenVerifiesAfterAThrottledUnknownKey(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	clock := time.Now()
	v.now = func() time.Time { return clock }

	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	forged, err := signClaims(d.claims(), "unknown", jose.RS256, other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.verify(testContext(t), forged); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("a forged unknown key gave %v, want ErrTokenInvalid", err)
	}

	clock = clock.Add(5 * time.Second)
	valid := mustSign(t, d, d.claims(), "rsa")
	if _, err := v.verify(testContext(t), valid); err != nil {
		t.Fatalf("verifying a valid token after a throttled unknown key: %v", err)
	}
	if _, jwks := d.counts(); jwks != 1 {
		t.Errorf("the key set was fetched %d times, want once", jwks)
	}
}

// TestAKeySetFailureBeforeTheIntervalOnlyAnswersUnavailable checks that after a
// failed key-set fetch a valid token within the minute passes or is unavailable.
func TestAKeySetFailureBeforeTheIntervalOnlyAnswersUnavailable(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	clock := time.Now()
	v.now = func() time.Time { return clock }
	raw := mustSign(t, d, d.claims(), "rsa")

	d.setJWKSStatus(http.StatusServiceUnavailable)
	if _, err := v.verify(testContext(t), raw); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("a failed key-set fetch gave %v, want ErrUnavailable", err)
	}
	d.setJWKSStatus(0)
	for i := range 3 {
		clock = clock.Add(time.Second)
		_, err := v.verify(testContext(t), raw)
		if err != nil && !errors.Is(err, authn.ErrUnavailable) {
			t.Fatalf("attempt %d within the minute gave %v, want success or ErrUnavailable", i, err)
		}
	}
	clock = clock.Add(time.Minute)
	if _, err := v.verify(testContext(t), raw); err != nil {
		t.Fatalf("verifying after the interval: %v", err)
	}
}

// TestADiscoveryIssuerMismatchIsUnavailable checks that a discovery document
// naming another issuer is unavailable and fetches no key set.
func TestADiscoveryIssuerMismatchIsUnavailable(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	d.setDiscoveryIssuer("https://issuer.example.com")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})

	if _, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "rsa")); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("a mismatched discovery issuer gave %v, want ErrUnavailable", err)
	}
	if _, jwks := d.counts(); jwks != 0 {
		t.Errorf("the key set was fetched %d times, want none", jwks)
	}
}

// TestASecondDiscoveryWaitsWithItsOwnContext checks that a held discovery fetch
// does not block another verification past its own deadline.
func TestASecondDiscoveryWaitsWithItsOwnContext(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	raw := mustSign(t, d, d.claims(), "rsa")
	entered, release := d.blockDiscovery()

	first := make(chan error, 1)
	go func() {
		_, err := v.verify(testContext(t), raw)
		first <- err
	}()
	<-entered

	ctx, cancel := context.WithTimeout(testContext(t), 100*time.Millisecond)
	defer cancel()
	second := make(chan error, 1)
	go func() {
		_, err := v.verify(ctx, raw)
		second <- err
	}()

	select {
	case err := <-second:
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, authn.ErrUnavailable) {
			close(release)
			t.Fatalf("the waiting verify gave %v, want its own deadline and unavailable", err)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the waiting verify did not return on its own context")
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatalf("the first verify: %v", err)
	}
}

// doneWatched closes observed when Done is first called, so a test can see that
// a waiter reached its select without sleeping.
type doneWatched struct {
	context.Context
	once     sync.Once
	observed chan struct{}
}

func (d *doneWatched) Done() <-chan struct{} {
	d.once.Do(func() { close(d.observed) })
	return d.Context.Done()
}

// TestACancelledDiscoveryLeaderDoesNotFailWaiters checks that cancelling the
// request that started the first discovery leaves a waiting request to finish
// by its own live context.
func TestACancelledDiscoveryLeaderDoesNotFailWaiters(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	raw := mustSign(t, d, d.claims(), "rsa")
	entered, release := d.blockDiscovery()
	releaseOnce := sync.OnceFunc(func() { close(release) })
	defer releaseOnce()

	leaderCtx, cancelLeader := context.WithCancel(testContext(t))
	defer cancelLeader()
	leader := make(chan error, 1)
	go func() {
		_, err := v.verify(leaderCtx, raw)
		leader <- err
	}()
	<-entered

	observed := make(chan struct{})
	waiterCtx := &doneWatched{Context: testContext(t), observed: observed}
	waiter := make(chan error, 1)
	go func() {
		_, err := v.verify(waiterCtx, raw)
		waiter <- err
	}()
	<-observed

	cancelLeader()
	select {
	case err := <-leader:
		if !errors.Is(err, context.Canceled) || !errors.Is(err, authn.ErrUnavailable) {
			t.Fatalf("the cancelled leader gave %v, want its own cancellation and unavailable", err)
		}
	case <-time.After(5 * time.Second):
		releaseOnce()
		t.Fatal("the cancelled leader did not return on its own context")
	}

	releaseOnce()
	select {
	case err := <-waiter:
		if err != nil {
			t.Fatalf("the waiter gave %v, want the discovery the cancelled leader started", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiter did not return")
	}
}

// TestATokenThreeMinutesBeforeItsNotBeforeIsAccepted checks that a token whose
// nbf is three minutes ahead is within the clock-skew leeway.
func TestATokenThreeMinutesBeforeItsNotBeforeIsAccepted(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	claims := d.claims()
	claims["nbf"] = time.Now().Add(3 * time.Minute).Unix()

	if _, err := v.verify(testContext(t), mustSign(t, d, claims, "rsa")); err != nil {
		t.Fatalf("a token three minutes before its nbf was refused: %v", err)
	}
}

// TestATokenTenMinutesBeforeItsNotBeforeIsRefused checks that a token whose nbf
// is ten minutes ahead is beyond the clock-skew leeway.
func TestATokenTenMinutesBeforeItsNotBeforeIsRefused(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	claims := d.claims()
	claims["nbf"] = time.Now().Add(10 * time.Minute).Unix()

	if _, err := v.verify(testContext(t), mustSign(t, d, claims, "rsa")); !errors.Is(err, authn.ErrTokenInvalid) {
		t.Fatalf("a token ten minutes before its nbf gave %v, want ErrTokenInvalid", err)
	}
}

// countingTransport counts the requests it carries, to show the verifier uses
// the client it was handed.
type countingTransport struct {
	base http.RoundTripper
	n    atomic.Int64
}

func (c *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return c.base.RoundTrip(req)
}

func (c *countingTransport) count() int64 { return c.n.Load() }

// TestEveryOutboundRequestUsesTheInjectedClient checks that discovery and
// key-set requests both leave through the injected client.
func TestEveryOutboundRequestUsesTheInjectedClient(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	counter := &countingTransport{base: d.server.Client().Transport}
	useClient(t, &http.Client{Transport: counter})
	v := newVerifier(resolved{
		issuers: []issuerConfig{{Issuer: d.issuerURL(), Audiences: []string{testAudience}, Algorithms: []string{"RS256"}}},
	})

	if _, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "rsa")); err != nil {
		t.Fatalf("verifying: %v", err)
	}
	discovery, jwks := d.counts()
	if discovery == 0 || jwks == 0 {
		t.Fatalf("the server saw %d discovery and %d key-set requests, want both", discovery, jwks)
	}
	if got, want := counter.count(), int64(discovery+jwks); got != want {
		t.Errorf("the injected client carried %d requests, and the server saw %d: some request left through another client", got, want)
	}
}

// brokenJWKSBody serves the request normally and replaces every key-set response
// body with one whose read fails.
type brokenJWKSBody struct{ base http.RoundTripper }

func (b brokenJWKSBody) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := b.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(req.URL.Path, "/jwks") {
		resp.Body = failingBody{}
	}
	return resp, nil
}

type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("the body was cut short") }
func (failingBody) Close() error             { return nil }

// TestAKeySetReadFailureLeavesTheFetchFailed checks that a 200 whose body cannot
// be read counts as a failed fetch, so a new key within the minute answers
// unavailable rather than invalid.
func TestAKeySetReadFailureLeavesTheFetchFailed(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	useClient(t, &http.Client{Transport: brokenJWKSBody{base: d.server.Client().Transport}})
	v := newVerifier(resolved{
		issuers: []issuerConfig{{Issuer: d.issuerURL(), Audiences: []string{testAudience}, Algorithms: []string{"RS256"}}},
	})
	clock := time.Now()
	v.now = func() time.Time { return clock }

	if _, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "rsa")); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("a key-set body that cannot be read gave %v, want ErrUnavailable", err)
	}
	second := d.addRSAKey("second")
	raw, err := signClaims(d.claims(), "second", jose.RS256, second)
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Second)
	if _, err := v.verify(testContext(t), raw); !errors.Is(err, authn.ErrUnavailable) {
		t.Fatalf("a new key within the minute after a failed read gave %v, want ErrUnavailable", err)
	} else if errors.Is(err, authn.ErrTokenInvalid) {
		t.Errorf("the refusal counts as ErrTokenInvalid: %v", err)
	}
}

// TestAKeySetWithAnUnsupportedKeyStillLoads checks that a key whose algorithm
// go-oidc does not parse is skipped, so a malformed encryption key beside the
// signing key does not make the issuer unavailable.
func TestAKeySetWithAnUnsupportedKeyStillLoads(t *testing.T) {
	d := newLocalIssuer(t)
	key := d.addRSAKey("rsa")
	v := testVerifier(t, d, []string{testAudience}, []string{"RS256"})
	public, err := json.Marshal(jose.JSONWebKey{Key: key.Public(), KeyID: "rsa", Algorithm: "RS256", Use: "sig"})
	if err != nil {
		t.Fatal(err)
	}
	d.setJWKSBody(`{"keys":[` + string(public) +
		`,{"kty":"EC","crv":"P-256","alg":"ECDH-ES","x":"!!!","y":"???"}]}`)

	if _, err := v.verify(testContext(t), mustSign(t, d, d.claims(), "rsa")); err != nil {
		t.Fatalf("verifying with an unsupported key beside the signing key: %v", err)
	}
}

// TestALoopbackIssuerNeedsTheSwitchAndTheRootCA checks that a loopback issuer
// needs both allow-loopback and its root CA.
func TestALoopbackIssuerNeedsTheSwitchAndTheRootCA(t *testing.T) {
	d := newLocalIssuer(t)
	d.addRSAKey("rsa")
	raw := mustSign(t, d, d.claims(), "rsa")
	useEgressClient(t)

	for _, c := range []struct {
		name  string
		allow bool
		roots *x509.CertPool
		want  error
	}{
		{"without allow-loopback", false, d.pool, authn.ErrUnavailable},
		{"without the root CA", true, nil, authn.ErrUnavailable},
		{"with both", true, d.pool, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := newVerifier(resolved{
				issuers:       []issuerConfig{{Issuer: d.issuerURL(), Audiences: []string{testAudience}, Algorithms: []string{"RS256"}}},
				allowLoopback: c.allow,
				rootCAs:       c.roots,
			})
			_, err := v.verify(testContext(t), raw)
			if c.want == nil {
				if err != nil {
					t.Fatalf("verifying a loopback issuer: %v", err)
				}
				return
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("the refusal gave %v, want %v", err, c.want)
			}
		})
	}
}
