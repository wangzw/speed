package docker

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/sandbox"
)

// validConfig is a configuration every domain accepts.
func validConfig() moduleConfig {
	cfg := configDefaults
	cfg.Deployment = "prod"
	return cfg
}

// TestConfigDefaults checks the value every configuration item takes when only the deployment is
// set, and that those defaults validate.
func TestConfigDefaults(t *testing.T) {
	cfg := decodeConfig(t, `{"sandbox":{"docker":{"deployment":"prod"}}}`)
	if cfg.Host != "" || cfg.TLSCA != "" || cfg.TLSCert != "" || cfg.TLSKey != "" {
		t.Errorf("host and TLS files default to empty, got %q %q %q %q", cfg.Host, cfg.TLSCA, cfg.TLSCert, cfg.TLSKey)
	}
	if cfg.Deployment != "prod" {
		t.Errorf("deployment = %q", cfg.Deployment)
	}
	if len(cfg.MountSources) != 0 || len(cfg.Registries) != 0 {
		t.Errorf("mount-sources %v and registries %v default to empty", cfg.MountSources, cfg.Registries)
	}
	if cfg.Network != "speed-sandbox" || cfg.IsolatedNetwork != "speed-sandbox-isolated" {
		t.Errorf("network %q, isolated-network %q", cfg.Network, cfg.IsolatedNetwork)
	}
	if cfg.Isolation || cfg.DiskLimit {
		t.Errorf("isolation %v and disk-limit %v default to false", cfg.Isolation, cfg.DiskLimit)
	}
	if cfg.PublishAddress != "127.0.0.1" || cfg.Pull != "missing" {
		t.Errorf("publish-address %q, pull %q", cfg.PublishAddress, cfg.Pull)
	}
	if _, err := cfg.validate(); err != nil {
		t.Errorf("the defaults with a deployment are refused: %v", err)
	}
}

// TestConfigDecodesTheMapsAndFlags checks that the isolation and disk-limit flags, the pull policy,
// the mount source map and the registry credentials decode from the configuration document.
func TestConfigDecodesTheMapsAndFlags(t *testing.T) {
	cfg := decodeConfig(t, `{"sandbox":{"docker":{"deployment":"prod","isolation":true,"disk-limit":true,"pull":"always",`+
		`"mount-sources":{"repo":"/srv/repo"},`+
		`"registries":{"registry.example.com":{"username":"u","password":"p"}}}}}`)
	if !cfg.Isolation || !cfg.DiskLimit || cfg.Pull != "always" {
		t.Errorf("flags and pull not decoded: %+v", cfg)
	}
	if cfg.MountSources["repo"] != "/srv/repo" {
		t.Errorf("mount-sources = %v", cfg.MountSources)
	}
	if r := cfg.Registries["registry.example.com"]; r.Username != "u" || r.Password != "p" {
		t.Errorf("registries = %v", cfg.Registries)
	}
}

// TestConfigRejectsOutOfDomainValues checks that each out-of-domain item value fails validation
// with ErrInvalidConfig naming the item, and that the valid TLS, unix host and IPv6 publish address
// forms are accepted.
func TestConfigRejectsOutOfDomainValues(t *testing.T) {
	dir := t.TempDir()
	cert := filepath.Join(dir, "cert.pem")
	if err := os.WriteFile(cert, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.pem")

	for _, tc := range []struct {
		name   string
		item   string
		mutate func(*moduleConfig)
	}{
		{"no deployment", "deployment", func(c *moduleConfig) { c.Deployment = "" }},
		{"upper-case deployment", "deployment", func(c *moduleConfig) { c.Deployment = "Prod" }},
		{"underscore in deployment", "deployment", func(c *moduleConfig) { c.Deployment = "a_b" }},
		{"deployment of 33 characters", "deployment", func(c *moduleConfig) { c.Deployment = strings.Repeat("a", 33) }},
		{"publish address that is a name", "publish-address", func(c *moduleConfig) { c.PublishAddress = "localhost" }},
		{"publish address with a zone", "publish-address", func(c *moduleConfig) { c.PublishAddress = "fe80::1%eth0" }},
		{"empty publish address", "publish-address", func(c *moduleConfig) { c.PublishAddress = "" }},
		{"pull of another value", "pull", func(c *moduleConfig) { c.Pull = "sometimes" }},
		{"empty network", "network", func(c *moduleConfig) { c.Network = "" }},
		{"empty isolated network", "isolated-network", func(c *moduleConfig) { c.IsolatedNetwork = "" }},
		{"both networks the same", "isolated-network", func(c *moduleConfig) { c.IsolatedNetwork = c.Network }},
		{"a host that is no address", "host", func(c *moduleConfig) { c.Host = "garbage" }},
		{"two TLS files", "tls-ca", func(c *moduleConfig) {
			c.Host, c.TLSCA, c.TLSCert = "tcp://daemon:2376", cert, cert
		}},
		{"one TLS file", "tls-key", func(c *moduleConfig) { c.Host, c.TLSKey = "tcp://daemon:2376", cert }},
		{"TLS with no host", "host", func(c *moduleConfig) { c.TLSCA, c.TLSCert, c.TLSKey = cert, cert, cert }},
		{"TLS with a unix host", "host", func(c *moduleConfig) {
			c.Host, c.TLSCA, c.TLSCert, c.TLSKey = "unix:///var/run/docker.sock", cert, cert, cert
		}},
		{"an unreadable CA file", "tls-ca", func(c *moduleConfig) {
			c.Host, c.TLSCA, c.TLSCert, c.TLSKey = "tcp://daemon:2376", missing, cert, cert
		}},
		{"an unreadable certificate file", "tls-cert", func(c *moduleConfig) {
			c.Host, c.TLSCA, c.TLSCert, c.TLSKey = "tcp://daemon:2376", cert, missing, cert
		}},
		{"an unreadable key file", "tls-key", func(c *moduleConfig) {
			c.Host, c.TLSCA, c.TLSCert, c.TLSKey = "tcp://daemon:2376", cert, cert, missing
		}},
		{"a source name in upper case", "mount-sources", func(c *moduleConfig) {
			c.MountSources = map[string]string{"Repo": "/srv/repo"}
		}},
		{"a source name that is empty", "mount-sources", func(c *moduleConfig) {
			c.MountSources = map[string]string{"": "/srv/repo"}
		}},
		{"a relative root", "mount-sources", func(c *moduleConfig) {
			c.MountSources = map[string]string{"repo": "srv/repo"}
		}},
		{"a source whose volume name is too long", "mount-sources", func(c *moduleConfig) {
			c.MountSources = map[string]string{strings.Repeat("a", 250): "/srv/repo"}
		}},
		{"a registry with no address", "registries", func(c *moduleConfig) {
			c.Registries = map[string]registryConfig{"": {Username: "u", Password: "p"}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.mutate(&cfg)
			_, err := cfg.validate()
			if !errors.Is(err, sandbox.ErrInvalidConfig) {
				t.Fatalf("validate = %v, want an error wrapping ErrInvalidConfig", err)
			}
			if want := ModuleName + "." + tc.item; !strings.Contains(err.Error(), want) {
				t.Errorf("the error %q does not name %s", err, want)
			}
		})
	}

	t.Run("a complete TLS setup on a TCP host is accepted", func(t *testing.T) {
		cfg := validConfig()
		cfg.Host, cfg.TLSCA, cfg.TLSCert, cfg.TLSKey = "tcp://daemon:2376", cert, cert, cert
		if _, err := cfg.validate(); err != nil {
			t.Errorf("validate = %v", err)
		}
	})
	t.Run("a unix host without TLS is accepted", func(t *testing.T) {
		cfg := validConfig()
		cfg.Host = "unix:///var/run/docker.sock"
		if _, err := cfg.validate(); err != nil {
			t.Errorf("validate = %v", err)
		}
	})
	t.Run("an IPv6 publish address is accepted", func(t *testing.T) {
		cfg := validConfig()
		cfg.PublishAddress = "::1"
		if _, err := cfg.validate(); err != nil {
			t.Errorf("validate = %v", err)
		}
	})
}

// TestMountSourceRootsMustNotNest checks that mount source roots which are equal after cleaning or
// nested in one another are refused, while siblings sharing only a name prefix are accepted.
func TestMountSourceRootsMustNotNest(t *testing.T) {
	check := func(t *testing.T, sources map[string]string) (validated, error) {
		t.Helper()
		cfg := validConfig()
		cfg.MountSources = sources
		return cfg.validate()
	}
	for _, tc := range []struct {
		name    string
		sources map[string]string
	}{
		{"the same root", map[string]string{"a": "/data/a", "b": "/data/a"}},
		{"the same root after cleaning", map[string]string{"a": "/data/a", "b": "/data/x/../a/"}},
		{"one inside the other", map[string]string{"a": "/data", "b": "/data/b"}},
		{"the other way round", map[string]string{"a": "/data/b/c", "b": "/data/b"}},
		{"the root directory holds everything", map[string]string{"a": "/", "b": "/data"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := check(t, tc.sources)
			if !errors.Is(err, sandbox.ErrInvalidConfig) || !strings.Contains(err.Error(), ModuleName+".mount-sources") {
				t.Fatalf("validate = %v, want ErrInvalidConfig naming mount-sources", err)
			}
		})
	}
	t.Run("siblings that share a name prefix are apart", func(t *testing.T) {
		got, err := check(t, map[string]string{"a": "/data/a", "b": "/data/ab", "c": "/data/c/"})
		if err != nil {
			t.Fatalf("validate = %v", err)
		}
		want := map[string]string{"a": "/data/a", "b": "/data/ab", "c": "/data/c"}
		for name, root := range want {
			if got.mountRoots[name] != root {
				t.Errorf("root of %s = %q, want %q", name, got.mountRoots[name], root)
			}
		}
	})
}

// TestSecretsAreTheRegistryPasswords checks that the secrets to mask are exactly the non-empty
// registry passwords, never the usernames.
func TestSecretsAreTheRegistryPasswords(t *testing.T) {
	cfg := validConfig()
	cfg.Registries = map[string]registryConfig{
		"registry.example.com": {Username: "alice", Password: "pw-one"},
		"ghcr.example.org":     {Username: "bob", Password: "pw-two"},
		"open.example.net":     {Username: "carol"},
	}
	got := registrySecrets(&cfg)
	if want := []string{"pw-two", "pw-one"}; !slices.Equal(got, want) {
		t.Errorf("secrets = %v, want %v (every password, no username, none empty)", got, want)
	}
	if got := registrySecrets(&moduleConfig{}); len(got) != 0 {
		t.Errorf("secrets of no registry = %v", got)
	}
}
