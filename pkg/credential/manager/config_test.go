package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	hostconfig "github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
)

const (
	configTestPrefix = "SPEEDCREDENTIALCONFIG"
	configTestSecret = "config-test-client-secret-9f3a"
)

// configReadWith loads a configuration document holding section under
// credential.manager, with env set as the environment, and reads it back with
// readConfig. The loader's diagnostics are collected and checked: the only
// lines it may write are those of the sensitive providers item, and none may
// carry a value.
func configReadWith(t *testing.T, section map[string]any, env map[string]string) (config, error) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"credential": map[string]any{"manager": section}})
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	locator := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(locator, body, 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}
	for name, value := range env {
		t.Setenv(name, value)
	}
	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name:      "host",
		Resources: []any{hostconfig.HostIdentity{Prefix: configTestPrefix, DefaultLocator: "file:" + locator}},
	})
	loading.Register(core.Module{Name: "credential.manager.config-test", Resources: []any{schema()}})
	var diagnostics bytes.Buffer
	reader, err := hostconfig.LoadWith(t.Context(), loading, nil, hostconfig.LoadOptions{Stderr: &diagnostics})
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	wantPrefix := "config: sensitive item \"" + ConfigNamespace + "." + configProvidersItem + "\""
	for line := range strings.SplitSeq(diagnostics.String(), "\n") {
		if line != "" && !strings.HasPrefix(line, wantPrefix) {
			t.Errorf("loading the configuration wrote the unexpected diagnostic %q", line)
		}
		if strings.Contains(line, configTestSecret) {
			t.Errorf("a diagnostic carries the client secret: %q", line)
		}
	}
	return readConfig(reader)
}

func configRead(t *testing.T, section map[string]any) (config, error) {
	t.Helper()
	return configReadWith(t, section, nil)
}

func configMustRead(t *testing.T, section map[string]any) config {
	t.Helper()
	cfg, err := configRead(t, section)
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	return cfg
}

// configExpectInvalid fails the case unless the section is refused with an
// error that wraps ErrInvalidConfig and names key.
func configExpectInvalid(t *testing.T, section map[string]any, key string) {
	t.Helper()
	_, err := configRead(t, section)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("readConfig = %v, want an error wrapping ErrInvalidConfig", err)
	}
	if want := ConfigNamespace + "." + key; !strings.Contains(err.Error(), want) {
		t.Errorf("the error %q does not name %q", err, want)
	}
}

// configProviderOf returns a provider element with the required keys; a nil
// value in overrides removes the key.
func configProviderOf(overrides map[string]any) map[string]any {
	p := map[string]any{
		"name":      "acme",
		"token-url": "https://auth.acme.example/token",
		"client-id": "acme-client",
	}
	for k, v := range overrides {
		if v == nil {
			delete(p, k)
		} else {
			p[k] = v
		}
	}
	return p
}

func configProvidersSection(providers ...map[string]any) map[string]any {
	list := make([]any, 0, len(providers))
	for _, p := range providers {
		list = append(list, p)
	}
	return map[string]any{"providers": list}
}

func configAgentsSection(agents any) map[string]any {
	return map[string]any{"kinds": map[string]any{"ssh-agent": map[string]any{"agents": agents}}}
}

func TestConfigDefaults(t *testing.T) {
	cfg := configMustRead(t, map[string]any{})
	if cfg.directoryRoot != "" {
		t.Errorf("directoryRoot = %q, want empty", cfg.directoryRoot)
	}
	if len(cfg.providers) != 0 {
		t.Errorf("providers = %v, want none", cfg.providers)
	}
	if len(cfg.kinds) != 0 {
		t.Errorf("kinds = %v, want none", cfg.kinds)
	}
	if ModuleName != ConfigNamespace {
		t.Errorf("ConfigNamespace = %q, want ModuleName %q", ConfigNamespace, ModuleName)
	}
}

func TestConfigDecodesProviders(t *testing.T) {
	full := map[string]any{
		"name":          "acme",
		"auth-url":      "https://auth.acme.example/authorize",
		"token-url":     "https://auth.acme.example/token",
		"device-url":    "https://auth.acme.example/device",
		"revoke-url":    "https://auth.acme.example/revoke",
		"userinfo-url":  "https://api.acme.example/user",
		"client-id":     "acme-client",
		"client-secret": configTestSecret,
		"redirect-url":  "https://speed.example/callback",
		"scopes":        []any{"read", "write"},
		"allow-private": true,
	}
	cfg := configMustRead(t, map[string]any{
		"directory-root": "/var/lib/speed/credentials",
		"providers":      []any{full, configProviderOf(map[string]any{"name": "plain"})},
	})
	if cfg.directoryRoot != "/var/lib/speed/credentials" {
		t.Errorf("directoryRoot = %q", cfg.directoryRoot)
	}
	if len(cfg.providers) != 2 {
		t.Fatalf("providers = %v, want two", cfg.providers)
	}
	acme := cfg.providers["acme"]
	addresses := map[string]string{
		"authURL":     "https://auth.acme.example/authorize",
		"tokenURL":    "https://auth.acme.example/token",
		"deviceURL":   "https://auth.acme.example/device",
		"revokeURL":   "https://auth.acme.example/revoke",
		"userinfoURL": "https://api.acme.example/user",
		"redirectURL": "https://speed.example/callback",
	}
	got := map[string]string{
		"authURL":     acme.authURL.String(),
		"tokenURL":    acme.tokenURL.String(),
		"deviceURL":   acme.deviceURL.String(),
		"revokeURL":   acme.revokeURL.String(),
		"userinfoURL": acme.userinfoURL.String(),
		"redirectURL": acme.redirectURL.String(),
	}
	if !maps.Equal(got, addresses) {
		t.Errorf("addresses = %v, want %v", got, addresses)
	}
	if acme.name != "acme" || acme.clientID != "acme-client" || acme.clientSecret != configTestSecret {
		t.Errorf("identity = %q %q, and the secret matches = %v", acme.name, acme.clientID, acme.clientSecret == configTestSecret)
	}
	if !slices.Equal(acme.scopes, []string{"read", "write"}) {
		t.Errorf("scopes = %v", acme.scopes)
	}
	if !acme.allowPrivate {
		t.Error("allowPrivate = false, want true")
	}

	plain := cfg.providers["plain"]
	if plain.tokenURL == nil || plain.clientID != "acme-client" {
		t.Errorf("the required keys of plain = %+v", plain)
	}
	if plain.authURL != nil || plain.deviceURL != nil || plain.revokeURL != nil ||
		plain.userinfoURL != nil || plain.redirectURL != nil {
		t.Errorf("an address that is not configured is not nil: %+v", plain)
	}
	if len(plain.scopes) != 0 || plain.allowPrivate || plain.clientSecret != "" {
		t.Errorf("the optional keys of plain are not at their defaults: %+v", plain)
	}

	t.Run("from the environment", func(t *testing.T) {
		list, err := json.Marshal([]any{full})
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := configReadWith(t, map[string]any{}, map[string]string{
			configTestPrefix + "_CREDENTIAL__MANAGER__PROVIDERS": string(list),
		})
		if err != nil {
			t.Fatalf("readConfig: %v", err)
		}
		if got := cfg.providers["acme"]; got.clientSecret != configTestSecret || got.tokenURL == nil || !got.allowPrivate {
			t.Errorf("the provider from the environment = %+v", got)
		}
	})
}

func TestConfigRejectsInvalidDirectoryRoot(t *testing.T) {
	configExpectInvalid(t, map[string]any{"directory-root": "relative/credentials"}, "directory-root")
}

func TestConfigRejectsInvalidProviders(t *testing.T) {
	cases := []struct {
		name    string
		section map[string]any
		key     string
	}{
		{"a missing name", configProvidersSection(configProviderOf(map[string]any{"name": nil})), "providers[0].name"},
		{"a blank name", configProvidersSection(configProviderOf(map[string]any{"name": "  "})), "providers[0].name"},
		{"a repeated name", configProvidersSection(configProviderOf(nil), configProviderOf(nil)), "providers[acme].name"},
		{"a missing token-url", configProvidersSection(configProviderOf(map[string]any{"token-url": nil})), "providers[acme].token-url"},
		{"a missing client-id", configProvidersSection(configProviderOf(map[string]any{"client-id": nil})), "providers[acme].client-id"},
		{"an http token-url", configProvidersSection(configProviderOf(map[string]any{"token-url": "http://auth.acme.example/token"})), "providers[acme].token-url"},
		{"an http device-url", configProvidersSection(configProviderOf(map[string]any{"device-url": "http://auth.acme.example/device"})), "providers[acme].device-url"},
		{"an address without a host", configProvidersSection(configProviderOf(map[string]any{"revoke-url": "https:///revoke"})), "providers[acme].revoke-url"},
		{"an address with user information", configProvidersSection(configProviderOf(map[string]any{"userinfo-url": "https://user:pw@api.acme.example/user"})), "providers[acme].userinfo-url"},
		{"an address that does not parse", configProvidersSection(configProviderOf(map[string]any{"token-url": "https://auth.acme.example/%zz"})), "providers[acme].token-url"},
		{"an auth-url without a redirect-url", configProvidersSection(configProviderOf(map[string]any{"auth-url": "https://auth.acme.example/authorize"})), "providers[acme].redirect-url"},
		{"a key that names no setting", configProvidersSection(configProviderOf(map[string]any{"token_url": "https://auth.acme.example/token2"})), "providers[acme]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { configExpectInvalid(t, c.section, c.key) })
	}

	t.Run("an address with user information is not repeated", func(t *testing.T) {
		_, err := configRead(t, configProvidersSection(configProviderOf(map[string]any{
			"userinfo-url": "https://user:" + configTestSecret + "@api.acme.example/user",
		})))
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("readConfig = %v, want ErrInvalidConfig", err)
		}
		if strings.Contains(err.Error(), configTestSecret) {
			t.Errorf("the error repeats the credential in the address: %v", err)
		}
	})
}

func TestConfigRejectsInvalidKinds(t *testing.T) {
	configExpectInvalid(t, map[string]any{
		"kinds": map[string]any{"directory": map[string]any{"image": "tool:1", "idle-after": "-1h"}},
	}, "kinds.directory.idle-after")

	t.Run("zero idle-after and an empty image are the kind's own values", func(t *testing.T) {
		cfg := configMustRead(t, map[string]any{
			"kinds": map[string]any{"directory": map[string]any{"image": "", "idle-after": "0s"}},
		})
		got := cfg.kinds["directory"]
		if got.image != "" || got.idleAfter != 0 {
			t.Errorf("kinds[directory] = %+v, want the zero values", got)
		}
		if _, has := got.tree["image"]; has {
			t.Errorf("an empty image is in the tree: %v", got.tree)
		}
	})

	t.Run("agents under another kind are that kind's own key", func(t *testing.T) {
		cfg := configMustRead(t, map[string]any{
			"kinds": map[string]any{"other": map[string]any{"agents": "whatever", "idle-after": "30m"}},
		})
		got := cfg.kinds["other"]
		if got.idleAfter != 30*time.Minute {
			t.Errorf("idleAfter = %v, want 30m", got.idleAfter)
		}
		if got.tree["agents"] != "whatever" {
			t.Errorf("tree = %v, want agents kept as written", got.tree)
		}
	})

	t.Run("agents under another kind are not checked", func(t *testing.T) {
		cfg := configMustRead(t, map[string]any{
			"kinds": map[string]any{"other": map[string]any{"agents": map[string]any{"Bad Name": map[string]any{"socket": 1}}}},
		})
		if _, ok := cfg.kinds["other"]; !ok {
			t.Error("the kind is missing")
		}
	})
}

func TestConfigKeepsKindSubtreeVerbatim(t *testing.T) {
	cfg := configMustRead(t, map[string]any{
		"kinds": map[string]any{
			"gh-config": map[string]any{
				"image":      "tool:2",
				"idle-after": "2h",
				"hosts": map[string]any{
					"github.com": map[string]any{"user": "octocat", "teams": []any{"a", "b"}},
				},
				"retries": "3",
			},
		},
	})
	got, ok := cfg.kinds["gh-config"]
	if !ok {
		t.Fatalf("kinds = %v, want gh-config", cfg.kinds)
	}
	if got.image != "tool:2" || got.idleAfter != 2*time.Hour {
		t.Errorf("image, idleAfter = %q, %v", got.image, got.idleAfter)
	}
	want := map[string]any{
		"image": "tool:2",
		"hosts": map[string]any{
			"github.com": map[string]any{"user": "octocat", "teams": []any{"a", "b"}},
		},
		"retries": "3",
	}
	if !reflect.DeepEqual(got.tree, want) {
		t.Errorf("tree = %#v, want %#v", got.tree, want)
	}
	if _, doubled := got.tree["idle-after"]; doubled {
		t.Error("idle-after is in the tree as well as in idleAfter")
	}
}

func TestConfigRejectsMalformedAgents(t *testing.T) {
	socket := "/run/agent.sock"
	cases := []struct {
		name    string
		agents  any
		wantKey string
	}{
		{"agents that are not a map", []any{"main"}, "kinds.ssh-agent.agents"},
		{"an entry that is not a map", map[string]any{"main": "/run/agent.sock"}, "kinds.ssh-agent.agents.main"},
		{"a key beside socket and tenants", map[string]any{"main": map[string]any{"socket": socket, "sockets": "x"}}, "kinds.ssh-agent.agents.main"},
		{"a socket that is not a string", map[string]any{"main": map[string]any{"socket": 7}}, "kinds.ssh-agent.agents.main.socket"},
		{"no socket", map[string]any{"main": map[string]any{"tenants": []any{"acme"}}}, "kinds.ssh-agent.agents.main.socket"},
		{"an empty socket", map[string]any{"main": map[string]any{"socket": ""}}, "kinds.ssh-agent.agents.main.socket"},
		{"a relative socket", map[string]any{"main": map[string]any{"socket": "run/agent.sock"}}, "kinds.ssh-agent.agents.main.socket"},
		{"tenants that are not a list", map[string]any{"main": map[string]any{"socket": socket, "tenants": "acme"}}, "kinds.ssh-agent.agents.main.tenants"},
		{"a tenant that is not a string", map[string]any{"main": map[string]any{"socket": socket, "tenants": []any{"acme", 3}}}, "kinds.ssh-agent.agents.main.tenants"},
		{"a tenant that is not an identifier", map[string]any{"main": map[string]any{"socket": socket, "tenants": []any{"acme", "has space"}}}, "kinds.ssh-agent.agents.main.tenants[1]"},
		{"an empty tenant", map[string]any{"main": map[string]any{"socket": socket, "tenants": []any{""}}}, "kinds.ssh-agent.agents.main.tenants[0]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { configExpectInvalid(t, configAgentsSection(c.agents), c.wantKey) })
	}
}

func TestConfigRejectsBadAgentNames(t *testing.T) {
	entry := map[string]any{"socket": "/run/agent.sock"}
	cases := []struct{ label, name string }{
		{"a dot", "a.b"},
		{"an upper-case letter", "Main"},
		{"a space", "has space"},
		{"an empty name", ""},
		{"more than 64 characters", strings.Repeat("a", 65)},
		{"a leading dash", "-lead"},
		{"a leading underscore", "_lead"},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			configExpectInvalid(t, configAgentsSection(map[string]any{c.name: entry}), "kinds.ssh-agent.agents[")
		})
	}
}

func TestAgentNameValidation(t *testing.T) {
	entry := map[string]any{"socket": "/run/agent.sock", "tenants": []any{"acme"}}
	names := []string{"main", "prod-1", "a_b", "0", strings.Repeat("z", 64)}
	agents := make(map[string]any, len(names))
	for _, name := range names {
		agents[name] = entry
	}
	cfg := configMustRead(t, configAgentsSection(agents))
	tree := cfg.kinds[kindSSHAgent].tree
	for _, name := range names {
		if got := configValue(tree, "agents."+name+".socket"); got != "/run/agent.sock" {
			t.Errorf("agents.%s.socket = %v, want the configured socket", name, got)
		}
		if !validAgentName(name) {
			t.Errorf("validAgentName(%q) = false, but the configuration accepted it", name)
		}
	}
}

func TestConfigAcceptsNoSSHAgents(t *testing.T) {
	for name, section := range map[string]map[string]any{
		"no ssh-agent entry":       {},
		"an entry without agents":  {"kinds": map[string]any{"ssh-agent": map[string]any{"idle-after": "1h"}}},
		"an empty agents map":      configAgentsSection(map[string]any{}),
		"an agent without tenants": configAgentsSection(map[string]any{"main": map[string]any{"socket": "/run/agent.sock"}}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := configRead(t, section); err != nil {
				t.Errorf("readConfig = %v, want success", err)
			}
		})
	}
}

func TestConfigClientSecrets(t *testing.T) {
	section := configProvidersSection(
		configProviderOf(map[string]any{"name": "zeta", "client-secret": "zeta-secret"}),
		configProviderOf(map[string]any{"name": "none"}),
		configProviderOf(map[string]any{"name": "alpha", "client-secret": configTestSecret}),
	)
	cfg := configMustRead(t, section)
	want := []configSecret{{provider: "alpha", secret: configTestSecret}, {provider: "zeta", secret: "zeta-secret"}}
	if got := configSecrets(cfg); !slices.Equal(got, want) {
		t.Errorf("configSecrets = %v, want %v", got, want)
	}
	if got := configSecrets(config{}); len(got) != 0 {
		t.Errorf("configSecrets of an empty configuration = %v", got)
	}

	t.Run("the secret is in no error", func(t *testing.T) {
		secret := map[string]any{"client-secret": configTestSecret}
		for name, bad := range map[string]map[string]any{
			"a validation error": configProviderOf(map[string]any{
				"client-secret": configTestSecret, "token-url": "http://auth.acme.example/token",
			}),
			"a decoding error": configProviderOf(map[string]any{
				"client-secret": configTestSecret, "allow-private": "perhaps",
			}),
			"a second provider that fails": configProviderOf(map[string]any{
				"name": "acme2", "client-secret": configTestSecret, "scopes": map[string]any{"x": configTestSecret},
			}),
		} {
			_, err := configRead(t, configProvidersSection(configProviderOf(secret), bad))
			if err == nil {
				t.Errorf("%s: readConfig succeeded", name)
				continue
			}
			if strings.Contains(err.Error(), configTestSecret) {
				t.Errorf("%s: the error carries the client secret: %v", name, err)
			}
		}
	})
}

// TestConfigProvidersAreSensitive checks that the providers item is declared
// sensitive, so a decoding error inside a provider repeats no value.
func TestConfigProvidersAreSensitive(t *testing.T) {
	if !schema().Items[configProvidersItem].Sensitive {
		t.Errorf("the %s item is not declared sensitive", configProvidersItem)
	}
	_, err := configRead(t, configProvidersSection(configProviderOf(map[string]any{"client-secret": 4242})))
	var keyErr *hostconfig.KeyError
	if !errors.As(err, &keyErr) {
		t.Fatalf("readConfig = %v, want a *config.KeyError", err)
	}
	if !keyErr.Redacted {
		t.Error("the decoding error is not redacted")
	}
}

func TestConfigKindSubtreeReadableThroughSupport(t *testing.T) {
	cfg := configMustRead(t, map[string]any{
		"kinds": map[string]any{
			"ssh-agent": map[string]any{
				"agents": map[string]any{
					"main": map[string]any{"socket": "/run/main.sock", "tenants": []any{"acme", "globex"}},
				},
			},
			"directory": map[string]any{"image": "tool:3", "extra": map[string]any{"mode": "fast"}},
		},
	})
	m := kindsTestManager(t, deps{
		Config: cfg,
		Kinds:  declare("mod", credential.Kind{Name: "ssh-agent"}, credential.Kind{Name: "directory"}),
	})
	s := m.kinds.support(context.Background(), "ssh-agent", "acme", "")

	if got, ok := s.Config("agents.main.socket"); !ok || got != "/run/main.sock" {
		t.Errorf("Config(agents.main.socket) = %q, %v", got, ok)
	}
	if got, ok := s.ConfigList("agents.main.tenants"); !ok || !slices.Equal(got, []string{"acme", "globex"}) {
		t.Errorf("ConfigList(agents.main.tenants) = %v, %v", got, ok)
	}
	if got, ok := s.Config("agents.other.socket"); ok {
		t.Errorf("Config(agents.other.socket) = %q, true", got)
	}
	if got, ok := s.ConfigList("agents.main.nothing"); ok {
		t.Errorf("ConfigList(agents.main.nothing) = %v, true", got)
	}

	other := m.kinds.support(context.Background(), "directory", "acme", "")
	if got, ok := other.Config("image"); !ok || got != "tool:3" {
		t.Errorf("Config(image) of another kind = %q, %v", got, ok)
	}
	if got, ok := other.Config("extra.mode"); !ok || got != "fast" {
		t.Errorf("Config(extra.mode) of another kind = %q, %v", got, ok)
	}
	if got, ok := other.Config("absent"); ok {
		t.Errorf("Config(absent) = %q, true", got)
	}
}
