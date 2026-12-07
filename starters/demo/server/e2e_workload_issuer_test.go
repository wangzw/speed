package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	workloadIssuerRSAKeyID = "rsa-1"
	workloadIssuerECKeyID  = "ec-1"

	workloadIssuerRS256 = "RS256"
	workloadIssuerES256 = "ES256"
)

// localWorkloadIssuer is a self-signed OIDC issuer the workload server cases
// run: discovery and a key set over TLS on a loopback address, with the keys to
// sign identity tokens the way the declared issuer would. Each issuer owns its
// own root certificate and key material.
type localWorkloadIssuer struct {
	issuer  string
	rootPEM []byte

	mu   sync.Mutex
	keys map[string]localWorkloadKey
}

type localWorkloadKey struct {
	algorithm string
	rsa       *rsa.PrivateKey
	ecdsa     *ecdsa.PrivateKey
}

// workloadToken is what one identity token minted by the issuer carries.
type workloadToken struct {
	Algorithm string
	KeyID     string
	Subject   string
	Audience  []string
	ExpiresAt time.Time
	Claims    map[string]any
}

func newLocalWorkloadIssuer(t *testing.T) *localWorkloadIssuer {
	t.Helper()

	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating the issuer's root key: %v", err)
	}
	rootTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "speed workload issuer root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("signing the issuer's root certificate: %v", err)
	}
	rootCA, err := x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatalf("parsing the issuer's root certificate: %v", err)
	}

	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating the issuer's server key: %v", err)
	}
	serverTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTemplate, rootCA, &serverKey.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("signing the issuer's server certificate: %v", err)
	}
	serverCert, err := tls.X509KeyPair(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverDER}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: mustMarshalECKey(t, serverKey)}),
	)
	if err != nil {
		t.Fatalf("assembling the issuer's server certificate: %v", err)
	}

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating the issuer's RSA signing key: %v", err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating the issuer's ECDSA signing key: %v", err)
	}

	issuer := &localWorkloadIssuer{
		rootPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}),
		keys: map[string]localWorkloadKey{
			workloadIssuerRSAKeyID: {algorithm: workloadIssuerRS256, rsa: rsaKey},
			workloadIssuerECKeyID:  {algorithm: workloadIssuerES256, ecdsa: ecKey},
		},
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("binding the issuer's loopback listener: %v", err)
	}
	issuer.issuer = "https://" + listener.Addr().String()
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", issuer.discovery)
	mux.HandleFunc("/jwks", issuer.jwks)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		_ = server.Serve(tls.NewListener(listener, &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{serverCert},
		}))
	}()
	t.Cleanup(func() {
		_ = server.Close()
		_ = listener.Close()
	})
	return issuer
}

func mustMarshalECKey(t *testing.T, key *ecdsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshalling an ECDSA key: %v", err)
	}
	return der
}

// rootCAFile writes the issuer's root certificate into the case's temporary
// directory and answers the path a root-ca-file item takes.
func (i *localWorkloadIssuer) rootCAFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "workload-issuer-root.pem")
	if err := os.WriteFile(path, i.rootPEM, 0o600); err != nil {
		t.Fatalf("writing the issuer's root certificate: %v", err)
	}
	return path
}

func (i *localWorkloadIssuer) discovery(w http.ResponseWriter, _ *http.Request) {
	writeLocalIssuerJSON(w, map[string]any{
		"issuer":                                i.issuer,
		"jwks_uri":                              i.issuer + "/jwks",
		"id_token_signing_alg_values_supported": []string{workloadIssuerRS256, workloadIssuerES256},
	})
}

func (i *localWorkloadIssuer) jwks(w http.ResponseWriter, _ *http.Request) {
	i.mu.Lock()
	keys := make([]map[string]any, 0, len(i.keys))
	var encodeErr error
	for kid, key := range i.keys {
		switch {
		case key.rsa != nil:
			keys = append(keys, map[string]any{
				"kty": "RSA",
				"kid": kid,
				"use": "sig",
				"alg": key.algorithm,
				"n":   base64.RawURLEncoding.EncodeToString(key.rsa.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.rsa.E)).Bytes()),
			})
		case key.ecdsa != nil:
			point, err := key.ecdsa.PublicKey.Bytes()
			if err != nil {
				encodeErr = err
				break
			}
			keys = append(keys, map[string]any{
				"kty": "EC",
				"kid": kid,
				"use": "sig",
				"alg": key.algorithm,
				"crv": "P-256",
				"x":   base64.RawURLEncoding.EncodeToString(point[1:33]),
				"y":   base64.RawURLEncoding.EncodeToString(point[33:]),
			})
		}
	}
	i.mu.Unlock()
	if encodeErr != nil {
		http.Error(w, "the issuer's ECDSA key is not encodable", http.StatusInternalServerError)
		return
	}
	writeLocalIssuerJSON(w, map[string]any{"keys": keys})
}

func writeLocalIssuerJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

// mint signs an identity token for this issuer. The issuer claim is the
// issuer's own address; the caller names the subject, audience, expiry and any
// extra claims, and picks one of the two published keys.
func (i *localWorkloadIssuer) mint(t *testing.T, token workloadToken) string {
	t.Helper()
	i.mu.Lock()
	key, ok := i.keys[token.KeyID]
	i.mu.Unlock()
	if !ok {
		t.Fatalf("the issuer publishes no key %q", token.KeyID)
	}
	claims := map[string]any{
		"iss": i.issuer,
		"sub": token.Subject,
		"aud": token.Audience,
		"exp": token.ExpiresAt.Unix(),
		"iat": time.Now().Add(-time.Minute).Unix(),
	}
	for name, value := range token.Claims {
		claims[name] = value
	}
	return signLocalWorkloadToken(t, token.Algorithm, token.KeyID, key, claims)
}

// mintFromAnUnpublishedKey signs a token with fresh key material the published
// key set does not hold, under an identifier it does not name.
func (i *localWorkloadIssuer) mintFromAnUnpublishedKey(t *testing.T, token workloadToken) string {
	t.Helper()
	claims := map[string]any{
		"iss": i.issuer,
		"sub": token.Subject,
		"aud": token.Audience,
		"exp": token.ExpiresAt.Unix(),
		"iat": time.Now().Add(-time.Minute).Unix(),
	}
	for name, value := range token.Claims {
		claims[name] = value
	}
	switch token.Algorithm {
	case workloadIssuerRS256:
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("generating an unpublished signing key: %v", err)
		}
		return signLocalWorkloadToken(t, token.Algorithm, "unpublished-rsa", localWorkloadKey{
			algorithm: token.Algorithm, rsa: key,
		}, claims)
	case workloadIssuerES256:
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generating an unpublished signing key: %v", err)
		}
		return signLocalWorkloadToken(t, token.Algorithm, "unpublished-ec", localWorkloadKey{
			algorithm: token.Algorithm, ecdsa: key,
		}, claims)
	default:
		t.Fatalf("the issuer mints no token with algorithm %q", token.Algorithm)
		return ""
	}
}

func signLocalWorkloadToken(t *testing.T, algorithm, kid string, key localWorkloadKey, claims map[string]any) string {
	t.Helper()
	header, err := json.Marshal(map[string]any{"alg": algorithm, "typ": "JWT", "kid": kid})
	if err != nil {
		t.Fatalf("encoding a token header: %v", err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("encoding token claims: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." +
		base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(signingInput))

	var signature []byte
	switch algorithm {
	case workloadIssuerRS256:
		signature, err = rsa.SignPKCS1v15(rand.Reader, key.rsa, crypto.SHA256, digest[:])
	case workloadIssuerES256:
		var r, s *big.Int
		r, s, err = ecdsa.Sign(rand.Reader, key.ecdsa, digest[:])
		if err == nil {
			signature = make([]byte, 64)
			r.FillBytes(signature[:32])
			s.FillBytes(signature[32:])
		}
	default:
		t.Fatalf("the issuer signs no token with algorithm %q", algorithm)
	}
	if err != nil {
		t.Fatalf("signing a token: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
}

// TestLocalWorkloadIssuerServesDiscoveryAndAKeySetBehindItsOwnRoot holds that a
// client trusting only the written root reads both documents, that the
// published addresses match the server, and that two issuers share no root or
// key material.
func TestLocalWorkloadIssuerServesDiscoveryAndAKeySetBehindItsOwnRoot(t *testing.T) {
	t.Parallel()
	first := newLocalWorkloadIssuer(t)
	second := newLocalWorkloadIssuer(t)

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(first.rootPEM) {
		t.Fatal("the issuer's written root is not a certificate")
	}
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool},
	}, Timeout: 10 * time.Second}

	discovery := fetchLocalIssuerDocument(t, client, first.issuer+"/.well-known/openid-configuration")
	if got := discovery["issuer"]; got != first.issuer {
		t.Errorf("the discovery document names issuer %v, want %q", got, first.issuer)
	}
	if got := discovery["jwks_uri"]; got != first.issuer+"/jwks" {
		t.Errorf("the discovery document names jwks_uri %v, want %q", got, first.issuer+"/jwks")
	}

	keySet := fetchLocalIssuerDocument(t, client, first.issuer+"/jwks")
	keys, ok := keySet["keys"].([]any)
	if !ok || len(keys) != 2 {
		t.Fatalf("the key set holds %v, want the RSA and ECDSA keys", keySet["keys"])
	}

	untrusted := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	}, Timeout: 10 * time.Second}
	if _, err := untrusted.Get(first.issuer + "/jwks"); err == nil {
		t.Error("a client trusting only the system roots read the issuer's key set, so the run does not need the written root")
	}

	if string(first.rootPEM) == string(second.rootPEM) {
		t.Error("two issuers were issued the same root certificate")
	}
	firstKeys := keyMaterialOf(t, fetchLocalIssuerDocument(t, localIssuerClient(t, first), first.issuer+"/jwks"))
	secondKeys := keyMaterialOf(t, fetchLocalIssuerDocument(t, localIssuerClient(t, second), second.issuer+"/jwks"))
	if firstKeys == secondKeys {
		t.Error("two issuers published the same key material")
	}
}

func localIssuerClient(t *testing.T, issuer *localWorkloadIssuer) *http.Client {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(issuer.rootPEM) {
		t.Fatalf("the issuer's written root is not a certificate")
	}
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool},
	}, Timeout: 10 * time.Second}
}

func fetchLocalIssuerDocument(t *testing.T, client *http.Client, url string) map[string]any {
	t.Helper()
	res, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = res.Body.Close() }()
	var document map[string]any
	if err := json.NewDecoder(res.Body).Decode(&document); err != nil {
		t.Fatalf("reading GET %s: %v", url, err)
	}
	return document
}

// keyMaterialOf renders a key set's public key material so that two sets can be
// compared without comparing key identifiers, which are fixed by the helper.
func keyMaterialOf(t *testing.T, keySet map[string]any) string {
	t.Helper()
	keys, ok := keySet["keys"].([]any)
	if !ok {
		t.Fatalf("the key set holds no keys: %v", keySet)
	}
	rendered := make([]string, 0, len(keys))
	for _, raw := range keys {
		key, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("a key set entry is not an object: %v", raw)
		}
		rendered = append(rendered, fmt.Sprintf("%v/%v/%v", key["n"], key["x"], key["y"]))
	}
	return fmt.Sprint(rendered)
}

// TestLocalWorkloadIssuerMintsVerifiableTokens holds that both published keys
// sign tokens their own public key verifies, with the issuer, subject, audience
// and extra claims the caller names, and that the unpublished-key mint names a
// key the key set does not carry.
func TestLocalWorkloadIssuerMintsVerifiableTokens(t *testing.T) {
	t.Parallel()
	issuer := newLocalWorkloadIssuer(t)
	expiry := time.Now().Add(time.Hour)
	for _, kid := range []string{workloadIssuerRSAKeyID, workloadIssuerECKeyID} {
		token := issuer.mint(t, workloadToken{
			Algorithm: keyAlgorithm(issuer, kid),
			KeyID:     kid,
			Subject:   "repo:example/owner/repo:ref:refs/heads/main",
			Audience:  []string{"speed"},
			ExpiresAt: expiry,
			Claims:    map[string]any{"repository": "example/owner/repo"},
		})
		header, claims, signature, signingInput := splitLocalWorkloadToken(t, token)
		if header["alg"] != keyAlgorithm(issuer, kid) || header["kid"] != kid {
			t.Errorf("the token header = %v, want alg %q and kid %q", header, keyAlgorithm(issuer, kid), kid)
		}
		if claims["iss"] != issuer.issuer {
			t.Errorf("the token names issuer %v, want %q", claims["iss"], issuer.issuer)
		}
		if claims["sub"] != "repo:example/owner/repo:ref:refs/heads/main" {
			t.Errorf("the token names subject %v, want the caller's", claims["sub"])
		}
		if claims["repository"] != "example/owner/repo" {
			t.Errorf("the token carries no extra claim: %v", claims)
		}
		verifyLocalWorkloadSignature(t, issuer, kid, signingInput, signature)
	}

	for _, alg := range []string{workloadIssuerRS256, workloadIssuerES256} {
		header, _, _, _ := splitLocalWorkloadToken(t, issuer.mintFromAnUnpublishedKey(t, workloadToken{
			Algorithm: alg,
			Subject:   "repo:example/owner/repo",
			Audience:  []string{"speed"},
			ExpiresAt: expiry,
		}))
		kid, _ := header["kid"].(string)
		if kid == workloadIssuerRSAKeyID || kid == workloadIssuerECKeyID {
			t.Errorf("a token signed by an unpublished key names the published key %q", kid)
		}
	}
}

func keyAlgorithm(issuer *localWorkloadIssuer, kid string) string {
	issuer.mu.Lock()
	defer issuer.mu.Unlock()
	return issuer.keys[kid].algorithm
}

func splitLocalWorkloadToken(t *testing.T, token string) (header, claims map[string]any, signature []byte, signingInput string) {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("the token is not a compact JWT: %q", token)
	}
	header = decodeLocalWorkloadSegment(t, parts[0])
	claims = decodeLocalWorkloadSegment(t, parts[1])
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decoding the token's signature: %v", err)
	}
	return header, claims, signature, parts[0] + "." + parts[1]
}

func decodeLocalWorkloadSegment(t *testing.T, segment string) map[string]any {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		t.Fatalf("decoding a token segment: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("reading a token segment: %v", err)
	}
	return decoded
}

func verifyLocalWorkloadSignature(t *testing.T, issuer *localWorkloadIssuer, kid, signingInput string, signature []byte) {
	t.Helper()
	digest := sha256.Sum256([]byte(signingInput))
	issuer.mu.Lock()
	key := issuer.keys[kid]
	issuer.mu.Unlock()
	switch {
	case key.rsa != nil:
		if err := rsa.VerifyPKCS1v15(&key.rsa.PublicKey, crypto.SHA256, digest[:], signature); err != nil {
			t.Errorf("the RS256 signature does not verify: %v", err)
		}
	case key.ecdsa != nil:
		if len(signature) != 64 {
			t.Fatalf("the ES256 signature is %d bytes, want 64", len(signature))
		}
		r := new(big.Int).SetBytes(signature[:32])
		s := new(big.Int).SetBytes(signature[32:])
		if !ecdsa.Verify(&key.ecdsa.PublicKey, digest[:], r, s) {
			t.Error("the ES256 signature does not verify")
		}
	default:
		t.Fatalf("the issuer holds no key %q to verify against", kid)
	}
}
