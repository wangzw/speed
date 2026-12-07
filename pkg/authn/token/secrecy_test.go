package token

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

// TestAConfigurationErrorNeverRepeatsTheSigningKeyMaterial checks a key-load
// failure never repeats the key material.
func TestAConfigurationErrorNeverRepeatsTheSigningKeyMaterial(t *testing.T) {
	const secret = "s3cr3t-signing-key-material-sentinel-9f8e7d6c"
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "signing-key.pem")
	if err := os.WriteFile(keyFile, []byte(secret), 0o600); err != nil {
		t.Fatalf("writing the key file: %v", err)
	}
	cfg, err := loadConfig(t, `{"authn":{"gate":{"mount":{"public-url":"https://auth.example.com"}}}}`)
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	cfg.signingFile = keyFile
	_, _, err = loadKeySet(cfg)
	if !errors.Is(err, authn.ErrInvalidKey) {
		t.Fatalf("loadKeySet = %v, want one wrapping ErrInvalidKey", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("the failure %q repeats the private key material", err)
	}
}
