package workload

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
)

func readerFor(t *testing.T, workload map[string]any) config.Reader {
	t.Helper()
	body, err := json.Marshal(map[string]any{"authn": map[string]any{"workload": workload}})
	if err != nil {
		t.Fatal(err)
	}
	return authntest.ConfigReaderAll(t, string(body), core.Module{Name: ModuleName, Resources: []any{schema()}})
}

func validIssuer(issuer string) map[string]any {
	return map[string]any{"issuer": issuer, "audiences": []string{"https://api.example.com"}}
}

// TestAnEmptyIssuerListResolvesToNoIssuers checks that an empty issuer list
// names no issuer and leaves the switches at their defaults.
func TestAnEmptyIssuerListResolvesToNoIssuers(t *testing.T) {
	cfg, err := readConfig(readerFor(t, map[string]any{}))
	if err != nil {
		t.Fatalf("reading an empty configuration: %v", err)
	}
	if len(cfg.issuers) != 0 {
		t.Errorf("the issuers are %v, want none", cfg.issuers)
	}
	if cfg.allowLoopback {
		t.Error("allow-loopback is on, want the default off")
	}
	if cfg.rootCAs != nil {
		t.Error("the root CA pool is set, want the system roots")
	}
}

// TestAnIssuerDefaultsToRS256 checks that an issuer without an algorithm list
// accepts only RS256.
func TestAnIssuerDefaultsToRS256(t *testing.T) {
	cfg, err := readConfig(readerFor(t, map[string]any{
		"issuers": []any{validIssuer("https://issuer.example.com")},
	}))
	if err != nil {
		t.Fatalf("reading a minimal issuer: %v", err)
	}
	got := cfg.issuers[0].Algorithms
	if len(got) != 1 || got[0] != "RS256" {
		t.Errorf("the algorithms are %v, want only the RS256 default", got)
	}
}

// TestTheConfiguredAudiencesAndAlgorithmsAreKept checks that audiences are
// trimmed and both lists keep their order.
func TestTheConfiguredAudiencesAndAlgorithmsAreKept(t *testing.T) {
	item := validIssuer("https://issuer.example.com")
	item["audiences"] = []string{" https://one.example.com ", "https://two.example.com"}
	item["algorithms"] = []string{"RS256", "ES256"}
	cfg, err := readConfig(readerFor(t, map[string]any{"issuers": []any{item}}))
	if err != nil {
		t.Fatalf("reading a full issuer: %v", err)
	}
	issuer := cfg.issuers[0]
	if len(issuer.Audiences) != 2 || issuer.Audiences[0] != "https://one.example.com" {
		t.Errorf("the audiences are %v, want them trimmed and kept", issuer.Audiences)
	}
	if len(issuer.Algorithms) != 2 || issuer.Algorithms[1] != "ES256" {
		t.Errorf("the algorithms are %v, want RS256 and ES256", issuer.Algorithms)
	}
}

// TestAnIssuerWithoutAnIssuerIsRefused checks that an empty issuer identifier is
// an invalid configuration.
func TestAnIssuerWithoutAnIssuerIsRefused(t *testing.T) {
	item := validIssuer("")
	_, err := readConfig(readerFor(t, map[string]any{"issuers": []any{item}}))
	if !errors.Is(err, authn.ErrInvalidConfig) {
		t.Fatalf("an issuer with no identifier gave %v, want ErrInvalidConfig", err)
	}
}

// TestAnIssuerWithoutAudiencesIsRefused checks that an issuer with no non-blank
// audience is an invalid configuration.
func TestAnIssuerWithoutAudiencesIsRefused(t *testing.T) {
	for _, audiences := range [][]string{nil, {"", "  "}} {
		item := validIssuer("https://issuer.example.com")
		item["audiences"] = audiences
		_, err := readConfig(readerFor(t, map[string]any{"issuers": []any{item}}))
		if !errors.Is(err, authn.ErrInvalidConfig) {
			t.Fatalf("audiences %v gave %v, want ErrInvalidConfig", audiences, err)
		}
	}
}

// TestAnIssuerThatIsNotHTTPSIsRefused checks that a plain http issuer is an
// invalid configuration.
func TestAnIssuerThatIsNotHTTPSIsRefused(t *testing.T) {
	_, err := readConfig(readerFor(t, map[string]any{
		"issuers": []any{validIssuer("http://issuer.example.com")},
	}))
	if !errors.Is(err, authn.ErrInvalidConfig) {
		t.Fatalf("an http issuer gave %v, want ErrInvalidConfig", err)
	}
}

// TestAnIssuerWithAQueryOrFragmentIsRefused checks that an issuer carrying a
// query or a fragment is an invalid configuration.
func TestAnIssuerWithAQueryOrFragmentIsRefused(t *testing.T) {
	for _, raw := range []string{
		"https://issuer.example.com/?tenant=one",
		"https://issuer.example.com/#section",
	} {
		_, err := readConfig(readerFor(t, map[string]any{"issuers": []any{validIssuer(raw)}}))
		if !errors.Is(err, authn.ErrInvalidConfig) {
			t.Fatalf("the issuer %q gave %v, want ErrInvalidConfig", raw, err)
		}
	}
}

// TestADuplicateIssuerIsRefused checks that naming the same issuer twice is an
// invalid configuration.
func TestADuplicateIssuerIsRefused(t *testing.T) {
	_, err := readConfig(readerFor(t, map[string]any{
		"issuers": []any{
			validIssuer("https://issuer.example.com"),
			validIssuer("https://issuer.example.com"),
		},
	}))
	if !errors.Is(err, authn.ErrInvalidConfig) {
		t.Fatalf("a duplicate issuer gave %v, want ErrInvalidConfig", err)
	}
}

// TestAnAlgorithmOutsideTheSetIsRefused checks that an algorithm outside the
// accepted set is an invalid configuration.
func TestAnAlgorithmOutsideTheSetIsRefused(t *testing.T) {
	for _, alg := range []string{"HS256", "none", "EdDSA"} {
		item := validIssuer("https://issuer.example.com")
		item["algorithms"] = []string{alg}
		_, err := readConfig(readerFor(t, map[string]any{"issuers": []any{item}}))
		if !errors.Is(err, authn.ErrInvalidConfig) {
			t.Fatalf("the algorithm %q gave %v, want ErrInvalidConfig", alg, err)
		}
	}
}

// TestTheLoopbackSwitchIsRead checks that the allow-loopback switch reaches the
// resolved configuration.
func TestTheLoopbackSwitchIsRead(t *testing.T) {
	cfg, err := readConfig(readerFor(t, map[string]any{"allow-loopback": true}))
	if err != nil {
		t.Fatalf("reading allow-loopback: %v", err)
	}
	if !cfg.allowLoopback {
		t.Error("allow-loopback is off, want the configured value")
	}
}

// TestTheRootCAFileIsRead checks that a readable certificate file is appended to
// the root pool.
func TestTheRootCAFileIsRead(t *testing.T) {
	d := newLocalIssuer(t)
	path := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(path, d.certPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := readConfig(readerFor(t, map[string]any{"root-ca-file": path}))
	if err != nil {
		t.Fatalf("reading a root CA file: %v", err)
	}
	if cfg.rootCAs == nil {
		t.Error("the root CA pool is nil, want the file's certificate appended to the system roots")
	}
}

// TestAnUnreadableRootCAFileIsRefused checks that a missing root CA file is an
// invalid configuration.
func TestAnUnreadableRootCAFileIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.pem")
	_, err := readConfig(readerFor(t, map[string]any{"root-ca-file": path}))
	if !errors.Is(err, authn.ErrInvalidConfig) {
		t.Fatalf("an unreadable root CA file gave %v, want ErrInvalidConfig", err)
	}
}

// TestARootCAFileWithoutACertificateIsRefused checks that a root CA file holding
// no certificate is an invalid configuration.
func TestARootCAFileWithoutACertificateIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.pem")
	if err := os.WriteFile(path, []byte("not a certificate\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := readConfig(readerFor(t, map[string]any{"root-ca-file": path}))
	if !errors.Is(err, authn.ErrInvalidConfig) {
		t.Fatalf("a root CA file with no certificate gave %v, want ErrInvalidConfig", err)
	}
}

// TestTheConfigurationTakesThePrimarySourceOnly checks that every configuration
// key is read from the primary source alone.
func TestTheConfigurationTakesThePrimarySourceOnly(t *testing.T) {
	items := schema().Items
	for _, key := range []string{issuersItem, allowLoopbackItem, rootCAFileItem} {
		if items[key].Origins != config.OriginPrimary {
			t.Errorf("%s takes the origins %v, want the primary source alone", key, items[key].Origins)
		}
	}
}

// TestTheModuleNameIsTheConfigurationNamespace checks that the module name is
// authn.workload and doubles as the schema namespace.
func TestTheModuleNameIsTheConfigurationNamespace(t *testing.T) {
	if ModuleName != "authn.workload" {
		t.Errorf("ModuleName reads %q, want authn.workload", ModuleName)
	}
	if namespace := schema().Namespace; namespace != ModuleName {
		t.Errorf("the schema namespace reads %q and ModuleName %q", namespace, ModuleName)
	}
	if !strings.HasPrefix(ModuleName, "authn.") {
		t.Errorf("ModuleName reads %q, want the authn. prefix", ModuleName)
	}
}
