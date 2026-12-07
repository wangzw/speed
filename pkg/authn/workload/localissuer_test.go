package workload

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	stlog "log"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// localIssuer is a discovery document and a key set served over TLS, with the
// keys to sign identity tokens the way the issuer would.
type localIssuer struct {
	t      *testing.T
	server *httptest.Server
	pool   *x509.CertPool

	mu              sync.Mutex
	keys            map[string]localKey
	discoveryCalls  int
	jwksCalls       int
	discoveryStatus int
	jwksStatus      int
	jwksBody        string
	discoveryIssuer string
	gate            chan struct{}
	gateEntered     chan struct{}
}

type localKey struct {
	sign   any
	public any
	alg    jose.SignatureAlgorithm
}

func newLocalIssuer(t *testing.T) *localIssuer {
	t.Helper()
	d := &localIssuer{t: t, keys: map[string]localKey{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", d.discovery)
	mux.HandleFunc("/jwks", d.jwks)
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.ErrorLog = stlog.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	d.server = srv
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	d.pool = pool
	return d
}

func (d *localIssuer) issuerURL() string { return d.server.URL }

// certPEM returns the server certificate as a PEM block, for a root-ca-file.
func (d *localIssuer) certPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d.server.Certificate().Raw})
}

func (d *localIssuer) addRSAKey(kid string) *rsa.PrivateKey {
	d.t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		d.t.Fatal(err)
	}
	d.setKey(kid, localKey{sign: key, public: key.Public(), alg: jose.RS256})
	return key
}

func (d *localIssuer) addECDSAKey(kid string) *ecdsa.PrivateKey {
	d.t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		d.t.Fatal(err)
	}
	d.setKey(kid, localKey{sign: key, public: key.Public(), alg: jose.ES256})
	return key
}

func (d *localIssuer) setKey(kid string, k localKey) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.keys[kid] = k
}

func (d *localIssuer) setDiscoveryStatus(status int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.discoveryStatus = status
}

func (d *localIssuer) setJWKSStatus(status int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.jwksStatus = status
}

// setJWKSBody makes the key-set endpoint answer 200 with body instead of the
// registered keys; an empty body restores the key set.
func (d *localIssuer) setJWKSBody(body string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.jwksBody = body
}

// setDiscoveryIssuer makes the discovery document name an issuer other than the
// server's own address.
func (d *localIssuer) setDiscoveryIssuer(issuer string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.discoveryIssuer = issuer
}

// blockDiscovery holds the next discovery response until the release channel is
// closed and signals when the request has entered the handler.
func (d *localIssuer) blockDiscovery() (entered, release chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entered = make(chan struct{})
	release = make(chan struct{})
	d.gateEntered = entered
	d.gate = release
	return entered, release
}

func (d *localIssuer) discovery(w http.ResponseWriter, _ *http.Request) {
	d.mu.Lock()
	d.discoveryCalls++
	status := d.discoveryStatus
	issuer := d.discoveryIssuer
	if issuer == "" {
		issuer = d.server.URL
	}
	entered, gate := d.gateEntered, d.gate
	d.gateEntered, d.gate = nil, nil
	d.mu.Unlock()
	if entered != nil {
		close(entered)
	}
	if gate != nil {
		<-gate
	}
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	writeJSON(d.t, w, map[string]any{
		"issuer":                                issuer,
		"jwks_uri":                              d.server.URL + "/jwks",
		"id_token_signing_alg_values_supported": []string{"RS256", "ES256"},
	})
}

func (d *localIssuer) jwks(w http.ResponseWriter, _ *http.Request) {
	d.mu.Lock()
	d.jwksCalls++
	status := d.jwksStatus
	body := d.jwksBody
	keys := make([]jose.JSONWebKey, 0, len(d.keys))
	for kid, k := range d.keys {
		keys = append(keys, jose.JSONWebKey{Key: k.public, KeyID: kid, Algorithm: string(k.alg), Use: "sig"})
	}
	d.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if body != "" {
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(body)); err != nil {
			d.t.Errorf("writing a key-set body: %v", err)
		}
		return
	}
	writeJSON(d.t, w, jose.JSONWebKeySet{Keys: keys})
}

// claims returns a fresh set of claims this issuer signs.
func (d *localIssuer) claims() map[string]any {
	now := time.Now()
	return map[string]any{
		"iss":        d.server.URL,
		"sub":        "repo:example/owner/repo:ref:refs/heads/main",
		"aud":        []string{"speed"},
		"exp":        now.Add(time.Hour).Unix(),
		"iat":        now.Unix(),
		"repository": "example/owner/repo",
	}
}

// sign signs claims with the key registered under kid.
func (d *localIssuer) sign(claims map[string]any, kid string) (string, error) {
	d.t.Helper()
	d.mu.Lock()
	k, ok := d.keys[kid]
	d.mu.Unlock()
	if !ok {
		d.t.Fatalf("no key is registered under %q", kid)
	}
	return signClaims(claims, kid, k.alg, k.sign)
}

func signClaims(claims map[string]any, kid string, alg jose.SignatureAlgorithm, key any) (string, error) {
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: alg, Key: jose.JSONWebKey{Key: key, KeyID: kid, Algorithm: string(alg)}},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		return "", err
	}
	obj, err := signer.Sign(payload)
	if err != nil {
		return "", err
	}
	return obj.CompactSerialize()
}

// signClaimsWithHeader signs claims with the given extra protected header
// member, so a test can spell a header name the signer would not write itself.
func signClaimsWithHeader(t *testing.T, claims map[string]any, alg jose.SignatureAlgorithm, key any,
	name jose.HeaderKey, value any,
) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: alg, Key: jose.JSONWebKey{Key: key, Algorithm: string(alg)}},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader(name, value),
	)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := signer.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := obj.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (d *localIssuer) counts() (discovery, jwks int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.discoveryCalls, d.jwksCalls
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("writing a JSON response: %v", err)
	}
}
