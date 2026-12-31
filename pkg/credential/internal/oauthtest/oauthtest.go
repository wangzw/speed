// Package oauthtest is a fake OAuth 2.0 provider for tests: an https server on
// the loopback address whose certificate a test certificate authority signs.
// Only tests import it.
package oauthtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	// ClientID is the client identifier the provider accepts.
	ClientID = "oauthtest-client"
	// ClientSecret is the client secret the provider accepts.
	ClientSecret = "oauthtest-secret"
	// BodyMarker is the text every error response carries in its
	// error_description, so a test can assert that no error or log line of the
	// code under test repeats a provider's response body.
	BodyMarker = "provider-body-marker"
)

const (
	caFileName   = "oauthtest-ca.pem"
	certLifetime = 24 * time.Hour
)

// CA is the test certificate authority that signs the certificate of every
// Provider.
type CA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	der  []byte
}

// WriteCA generates a certificate authority and writes its certificate in PEM
// form to a file under dir, which must exist. It returns the absolute path of
// the file, for a TestMain to set SSL_CERT_FILE to, and the authority.
func WriteCA(dir string) (certFile string, ca *CA, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", nil, fmt.Errorf("oauthtest: generating the CA key: %w", err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "oauthtest CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(certLifetime),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return "", nil, fmt.Errorf("oauthtest: creating the CA certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return "", nil, fmt.Errorf("oauthtest: parsing the CA certificate: %w", err)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", nil, fmt.Errorf("oauthtest: resolving %q: %w", dir, err)
	}
	certFile = filepath.Join(abs, caFileName)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certFile, pemBytes, 0o600); err != nil {
		return "", nil, fmt.Errorf("oauthtest: writing the CA certificate: %w", err)
	}
	return certFile, &CA{cert: cert, key: key, der: der}, nil
}

// Pool returns a new pool that holds this authority's certificate and nothing
// else, for a client or a configuration that trusts the providers it signs.
func (c *CA) Pool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(c.cert)
	return pool
}

// issue signs a server certificate that is valid for the loopback addresses.
func (c *CA) issue() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("oauthtest: generating the server key: %w", err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: "oauthtest provider"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(certLifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.cert, &key.PublicKey, c.key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("oauthtest: creating the server certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der, c.der}, PrivateKey: key}, nil
}

func serial() *big.Int {
	limit := new(big.Int).Lsh(big.NewInt(1), 62)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		panic(fmt.Errorf("oauthtest: reading randomness: %w", err))
	}
	return n.Add(n, big.NewInt(1))
}
