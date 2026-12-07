package workload

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	jose "github.com/go-jose/go-jose/v4"

	"github.com/vislake/speed/pkg/authn"
)

// keySetSample is one key-set body the differential test feeds both decoders.
type keySetSample struct {
	name string
	body string
}

// TestKeySetDecodingMatchesGoOIDC holds the two decoders to the same
// accept/refuse outcome for every sample, so a go-oidc or Go upgrade that moves
// the accepted algorithm set fails here rather than in production.
func TestKeySetDecodingMatchesGoOIDC(t *testing.T) {
	probe := probeJWT(t)
	for _, sample := range keySetSamples(t) {
		t.Run(sample.name, func(t *testing.T) {
			moduleRefused := decodeKeySet([]byte(sample.body)) != nil
			oidcRefused := oidcRefusesKeySet(t, sample.body, probe)
			if moduleRefused != oidcRefused {
				t.Errorf("decodeKeySet refused = %v, go-oidc refused = %v for %s", moduleRefused, oidcRefused, sample.body)
			}
		})
	}
}

// TestAMalformedMLDSAKeyLeavesTheFetchFailed checks that a malformed key whose
// algorithm go-oidc parses is not skipped, so the key-set fetch is recorded as
// failed and a new key within the minute answers unavailable, not invalid.
func TestAMalformedMLDSAKeyLeavesTheFetchFailed(t *testing.T) {
	for _, alg := range []string{"ML-DSA-44", "ML-DSA-65", "ML-DSA-87"} {
		t.Run(alg, func(t *testing.T) {
			d := newLocalIssuer(t)
			key := d.addRSAKey("rsa")
			useClient(t, d.server.Client())
			v := newVerifier(resolved{
				issuers: []issuerConfig{{Issuer: d.issuerURL(), Audiences: []string{testAudience}, Algorithms: []string{"RS256"}}},
			})
			clock := time.Now()
			v.now = func() time.Time { return clock }

			public, err := json.Marshal(jose.JSONWebKey{Key: key.Public(), KeyID: "rsa", Algorithm: "RS256", Use: "sig"})
			if err != nil {
				t.Fatal(err)
			}
			d.setJWKSBody(`{"keys":[` + string(public) +
				`,{"kty":"AKP","alg":"` + alg + `","pub":"!!"}]}`)

			if _, verifyErr := v.verify(testContext(t), mustSign(t, d, d.claims(), "rsa")); !errors.Is(verifyErr, authn.ErrUnavailable) {
				t.Fatalf("a key set carrying a malformed %s key gave %v, want ErrUnavailable", alg, verifyErr)
			}
			second := d.addRSAKey("second")
			raw, err := signClaims(d.claims(), "second", jose.RS256, second)
			if err != nil {
				t.Fatal(err)
			}
			clock = clock.Add(time.Second)
			if _, verifyErr := v.verify(testContext(t), raw); !errors.Is(verifyErr, authn.ErrUnavailable) {
				t.Fatalf("a new key within the minute after a failed fetch gave %v, want ErrUnavailable", verifyErr)
			} else if errors.Is(verifyErr, authn.ErrTokenInvalid) {
				t.Errorf("the refusal counts as ErrTokenInvalid: %v", verifyErr)
			}
		})
	}
}

// oidcRefusesKeySet reports whether go-oidc's own key-set parsing refuses body.
func oidcRefusesKeySet(t *testing.T, body, probe string) bool {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("writing a key set: %v", err)
		}
	}))
	t.Cleanup(server.Close)

	keys := oidc.NewRemoteKeySet(context.Background(), server.URL)
	if _, err := keys.VerifySignature(context.Background(), probe); err != nil {
		return strings.Contains(err.Error(), "failed to decode keys")
	}
	return false
}

// probeJWT is a well-formed token no sample can verify, so VerifySignature
// reaches the key-set fetch and its outcome is the decoder's alone.
func probeJWT(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		t.Fatal(err)
	}
	object, err := signer.Sign([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := object.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// keySetSamples covers every algorithm keySetAlgorithms accepts with a
// malformed key, so dropping one makes the module skip what go-oidc refuses,
// plus algorithms outside the set, so adding one makes the module refuse what
// go-oidc skips.
func keySetSamples(t *testing.T) []keySetSample {
	t.Helper()

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	validRSA := marshalJWK(t, jose.JSONWebKey{Key: rsaKey.Public(), KeyID: "rsa", Algorithm: "RS256", Use: "sig"})
	validEC := marshalJWK(t, jose.JSONWebKey{Key: ecKey.Public(), KeyID: "ec", Algorithm: "ES256", Use: "sig"})

	samples := []keySetSample{
		{"empty object", `{}`},
		{"empty key list", `{"keys":[]}`},
		{"null key list", `{"keys":null}`},
		{"invalid JSON", `not json`},
		{"valid RS256 key", `{"keys":[` + validRSA + `]}`},
		{"valid ES256 key", `{"keys":[` + validEC + `]}`},
		{"unsupported key type without an algorithm", `{"keys":[{"kty":"OKP","crv":"Ed448","x":"AAAA"}]}`},
		{"malformed key without an algorithm", `{"keys":[{"kty":"RSA","n":"!!","e":"AQAB"}]}`},
		{"good key beside a malformed ML-DSA-44 key", `{"keys":[` + validRSA + `,{"kty":"AKP","alg":"ML-DSA-44","pub":"!!"}]}`},
	}

	for _, params := range []struct {
		alg    string
		params mldsa.Parameters
	}{
		{"ML-DSA-44", mldsa.MLDSA44()},
		{"ML-DSA-65", mldsa.MLDSA65()},
		{"ML-DSA-87", mldsa.MLDSA87()},
	} {
		private, err := mldsa.GenerateKey(params.params)
		if err != nil {
			t.Fatal(err)
		}
		body := marshalJWK(t, jose.JSONWebKey{Key: private.PublicKey(), KeyID: params.alg, Use: "sig"})
		samples = append(samples, keySetSample{"valid " + params.alg + " key", `{"keys":[` + body + `]}`})
	}

	for _, alg := range []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512"} {
		samples = append(samples, keySetSample{
			"malformed " + alg + " key",
			`{"keys":[{"kty":"RSA","alg":"` + alg + `","n":"!!","e":"AQAB"}]}`,
		})
	}
	for _, alg := range []string{"ES256", "ES384", "ES512"} {
		samples = append(samples, keySetSample{
			"malformed " + alg + " key",
			`{"keys":[{"kty":"EC","alg":"` + alg + `","crv":"P-256","x":"!!","y":"!!"}]}`,
		})
	}
	samples = append(samples,
		keySetSample{"malformed EdDSA key", `{"keys":[{"kty":"OKP","alg":"EdDSA","crv":"Ed25519","x":"!!"}]}`},
	)
	for _, alg := range []string{"ML-DSA-44", "ML-DSA-65", "ML-DSA-87"} {
		samples = append(samples, keySetSample{
			"malformed " + alg + " key",
			`{"keys":[{"kty":"AKP","alg":"` + alg + `","pub":"!!"}]}`,
		})
	}

	// Algorithms outside the set: go-oidc skips them before parsing, so the
	// module must skip them too even though the key is malformed.
	samples = append(samples,
		keySetSample{"unsupported ES256K key", `{"keys":[{"kty":"EC","alg":"ES256K","crv":"secp256k1","x":"!!","y":"!!"}]}`},
		keySetSample{"unknown XS256 key", `{"keys":[{"kty":"RSA","alg":"XS256","n":"!!","e":"AQAB"}]}`},
		keySetSample{"unsupported ECDH-ES key", `{"keys":[{"kty":"EC","alg":"ECDH-ES","crv":"P-256","x":"!!","y":"!!"}]}`},
	)
	return samples
}

func marshalJWK(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
