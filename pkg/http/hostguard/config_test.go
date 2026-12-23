package hostguard

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
)

func policy(p Policy) Config {
	return Config{Endpoints: map[string]Policy{"public": p}}
}

func loadConfig(t *testing.T, document string) Config {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("writing the config document: %v", err)
	}

	reg := core.New()
	reg.Register(jsonformat.Module())
	reg.Register(filesource.Module())
	reg.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: "HOSTGUARDTEST", DefaultLocator: "file:" + path}},
	})
	reg.Register(Module())

	reader, err := config.Load(t.Context(), reg, nil)
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	cfg, err := readConfig(reader)
	if err != nil {
		t.Fatalf("reading the configuration: %v", err)
	}
	return cfg
}

// TestTheEndpointsItemTakesThePrimarySourceAlone checks that the endpoint table accepts only the primary source.
func TestTheEndpointsItemTakesThePrimarySourceAlone(t *testing.T) {
	t.Parallel()

	item, ok := schema().Items[endpointsKey]
	if !ok {
		t.Fatalf("the schema declares no %q item, so its origins are the default set", endpointsKey)
	}
	if item.Origins != config.OriginPrimary {
		t.Errorf("the %q item takes the origins %v, want the primary source alone (%v)",
			endpointsKey, item.Origins, config.OriginPrimary)
	}
}

// TestAPolicyDecodesFromThePrimarySource checks that a policy's fields and unknown keys decode as the schema names them.
func TestAPolicyDecodesFromThePrimarySource(t *testing.T) {
	t.Parallel()

	cfg := loadConfig(t, `{"http.hostguard": {"endpoints": {"public": {`+
		`"allow-hosts": ["example.com"], "reject-origin": true}}}}`)
	if len(cfg.Endpoints) != 1 {
		t.Fatalf("the endpoint table holds %d entries, want 1", len(cfg.Endpoints))
	}
	got := cfg.Endpoints["public"]
	if want := []string{"example.com"}; !slices.Equal(got.AllowHosts, want) {
		t.Errorf("allow-hosts is %v, want %v", got.AllowHosts, want)
	}
	if !got.RejectOrigin {
		t.Error("reject-origin decoded as false, want true")
	}
	if len(got.Unknown) != 0 {
		t.Errorf("the policy of known keys collected unknown keys: %v", got.Unknown)
	}
	if err := cfg.validate(); err != nil {
		t.Errorf("validating the decoded configuration gave %v, want no error", err)
	}
}

// TestAnEmptyEndpointSetIsRefused checks that a configuration guarding no endpoint is refused as missing required input.
func TestAnEmptyEndpointSetIsRefused(t *testing.T) {
	t.Parallel()

	err := Config{}.validate()
	if !errors.Is(err, config.ErrMissingRequired) {
		t.Fatalf("validating an empty endpoint set gave %v, want config.ErrMissingRequired", err)
	}
	if !strings.Contains(err.Error(), endpointsPath) {
		t.Fatalf("the failure does not name %s: %v", endpointsPath, err)
	}
}

// TestAPolicyNeedsOneCheck checks that a policy enabling neither allow-hosts nor reject-origin is refused.
func TestAPolicyNeedsOneCheck(t *testing.T) {
	t.Parallel()

	err := policy(Policy{}).validate()
	if !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("validating a policy with neither option gave %v, want ErrInvalidPolicy", err)
	}
	for _, want := range []string{"public", "allow-hosts", "reject-origin"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the failure does not name %q: %v", want, err)
		}
	}
}

// TestAnUnknownPolicyKeyIsRefused checks that a policy key no field takes is refused naming the endpoint and the key.
func TestAnUnknownPolicyKeyIsRefused(t *testing.T) {
	t.Parallel()

	cfg := loadConfig(t, `{"http.hostguard": {"endpoints": {"public": {`+
		`"allow-hosts": ["example.com"], "allowed-hosts": ["example.com"]}}}}`)
	err := cfg.validate()
	if !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("validating an unknown key gave %v, want ErrInvalidPolicy", err)
	}
	for _, want := range []string{"public", `"allowed-hosts"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the failure does not name %q: %v", want, err)
		}
	}
}

// TestInvalidAllowHostsEntriesAreRefused checks that every class of malformed allow-hosts entry is refused naming the endpoint and the entry.
func TestInvalidAllowHostsEntriesAreRefused(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		entry string
	}{
		{"empty string", ""},
		{"host with port", "example.com:80"},
		{"bracketed IPv6", "[::1]"},
		{"scheme", "http://example.com"},
		{"path", "example.com/a"},
		{"wildcard", "*.example.com"},
		{"space", "example com"},
		{"non-ASCII hostname", "exämple.com"},
		{"zoned IPv6", "fe80::1%eth0"},
		{"IPv6 with trailing dot", "::1."},
		{"IPv4-mapped IPv6 with trailing dot", "::ffff:127.0.0.1."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := policy(Policy{AllowHosts: []string{tc.entry}}).validate()
			if !errors.Is(err, ErrInvalidPolicy) {
				t.Fatalf("validating allow-hosts entry %q gave %v, want ErrInvalidPolicy", tc.entry, err)
			}
			for _, want := range []string{"public", "allow-hosts"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the failure does not name %q: %v", want, err)
				}
			}
			if tc.entry != "" && !strings.Contains(err.Error(), tc.entry) {
				t.Errorf("the failure does not name the entry %q: %v", tc.entry, err)
			}
			if tc.entry == "" && !strings.Contains(err.Error(), `""`) {
				t.Errorf("the failure does not show the empty entry: %v", err)
			}
		})
	}
}

// TestValidPoliciesPassValidation checks that each accepted entry form and each single-enabled policy validates.
func TestValidPoliciesPassValidation(t *testing.T) {
	t.Parallel()

	lookup := func() (string, error) { return "build-host.example", nil }
	cases := []struct {
		name   string
		policy Policy
	}{
		{"hostname", Policy{AllowHosts: []string{"example.com"}}},
		{"uppercase hostname with trailing dot", Policy{AllowHosts: []string{"EXAMPLE.com."}}},
		{"IPv4 literal", Policy{AllowHosts: []string{"127.0.0.1"}}},
		{"IPv4 literal with trailing dot", Policy{AllowHosts: []string{"127.0.0.1."}}},
		{"IPv6 literal", Policy{AllowHosts: []string{"::1"}}},
		{"any-ip", Policy{AllowHosts: []string{"any-ip"}}},
		{"local-hostname", Policy{AllowHosts: []string{"local-hostname"}}},
		{"localhost", Policy{AllowHosts: []string{"localhost"}}},
		{"reject-origin alone", Policy{RejectOrigin: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg := Config{Endpoints: map[string]Policy{"public": tc.policy}}
			if err := cfg.validateWithHostname(lookup); err != nil {
				t.Errorf("validating a policy with %s gave %v, want no error", tc.name, err)
			}
			if _, err := cfg.buildWithHostname(lookup); err != nil {
				t.Errorf("building a policy with %s gave %v, want no error", tc.name, err)
			}
		})
	}
}

// TestLocalHostnameUnavailableIsRefused checks that a policy using local-hostname fails validation and building when the hostname lookup fails.
func TestLocalHostnameUnavailableIsRefused(t *testing.T) {
	t.Parallel()

	cause := errors.New("hostname lookup failed")
	lookup := func() (string, error) { return "", cause }
	cfg := policy(Policy{AllowHosts: []string{"local-hostname"}})

	check := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, ErrInvalidPolicy) {
			t.Fatalf("the failure is %v, want ErrInvalidPolicy", err)
		}
		if !errors.Is(err, cause) {
			t.Errorf("the failure does not carry the lookup error: %v", err)
		}
		for _, want := range []string{"public", "local-hostname", cause.Error()} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the failure does not name %q: %v", want, err)
			}
		}
	}

	t.Run("validate", func(t *testing.T) {
		t.Parallel()
		check(t, cfg.validateWithHostname(lookup))
	})
	t.Run("build", func(t *testing.T) {
		t.Parallel()
		layers, err := cfg.buildWithHostname(lookup)
		check(t, err)
		if layers != nil {
			t.Errorf("building with an unavailable hostname returned %d layers, want none", len(layers))
		}
	})
}

// TestEmptyLocalHostnameIsRefused checks that a policy using local-hostname fails when the lookup returns an empty hostname.
func TestEmptyLocalHostnameIsRefused(t *testing.T) {
	t.Parallel()

	lookup := func() (string, error) { return "", nil }
	cfg := policy(Policy{AllowHosts: []string{"local-hostname"}})

	check := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, ErrInvalidPolicy) {
			t.Fatalf("the failure is %v, want ErrInvalidPolicy", err)
		}
		for _, want := range []string{"public", "local-hostname"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the failure does not name %q: %v", want, err)
			}
		}
	}

	t.Run("validate", func(t *testing.T) {
		t.Parallel()
		check(t, cfg.validateWithHostname(lookup))
	})
	t.Run("build", func(t *testing.T) {
		t.Parallel()
		_, err := cfg.buildWithHostname(lookup)
		check(t, err)
	})
}
