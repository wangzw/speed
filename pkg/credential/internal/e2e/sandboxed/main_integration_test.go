//go:build integration

package sandboxed

import (
	"fmt"
	"os"
	"testing"

	"github.com/vislake/speed/pkg/credential/internal/oauthtest"
)

// credCA signs the certificate of every oauthtest provider a case starts. TestMain sets it before
// any case runs.
var credCA *oauthtest.CA

// TestMain writes the test certificate authority under TMPDIR and points SSL_CERT_FILE at it before
// any case runs, and removes it after the last one.
func TestMain(m *testing.M) {
	os.Exit(runWithTestCA(m))
}

func runWithTestCA(m *testing.M) (code int) {
	dir, err := os.MkdirTemp("", "credential-sandboxed-ca-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating the directory of the test certificate authority: %v\n", err)
		return 1
	}
	defer func() {
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			fmt.Fprintf(os.Stderr, "removing %s: %v\n", dir, rmErr)
			code = 1
		}
	}()
	certFile, ca, err := oauthtest.WriteCA(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "writing the test certificate authority: %v\n", err)
		return 1
	}
	// The system certificate pool reads SSL_CERT_FILE once, at the first TLS call of the process,
	// so it is set here rather than with t.Setenv.
	if err := os.Setenv("SSL_CERT_FILE", certFile); err != nil {
		fmt.Fprintf(os.Stderr, "setting SSL_CERT_FILE: %v\n", err)
		return 1
	}
	credCA = ca
	return m.Run()
}
