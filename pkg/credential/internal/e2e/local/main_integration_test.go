//go:build integration

package local

import (
	"fmt"
	"os"
	"testing"

	"github.com/vislake/speed/pkg/credential/internal/oauthtest"
)

// journeyCA signs the certificate of every fake provider the journeys start; TestMain sets it.
var journeyCA *oauthtest.CA

// TestMain writes the test certificate authority and points SSL_CERT_FILE at it before any case
// runs, so that the default outbound client of credential.manager trusts the fake providers.
func TestMain(m *testing.M) {
	os.Exit(runJourneys(m))
}

func runJourneys(m *testing.M) (code int) {
	// SSL_CERT_FILE is read once, by the first TLS handshake or x509.SystemCertPool, so it is set
	// here and not with t.Setenv.
	dir, err := os.MkdirTemp("", "cj")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating the directory of the test certificate authority: %v\n", err)
		return 1
	}
	defer func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			fmt.Fprintf(os.Stderr, "removing the directory of the test certificate authority: %v\n", removeErr)
			code = 1
		}
	}()
	certFile, ca, err := oauthtest.WriteCA(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "writing the test certificate authority: %v\n", err)
		return 1
	}
	if err = os.Setenv("SSL_CERT_FILE", certFile); err != nil {
		fmt.Fprintf(os.Stderr, "setting SSL_CERT_FILE: %v\n", err)
		return 1
	}
	journeyCA = ca
	return m.Run()
}
