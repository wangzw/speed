package authorize

import (
	"context"
	"testing"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	granttestpkg "github.com/vislake/speed/pkg/authn/internal/grant/granttest"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/kv"
)

const assemblyConfig = `{
	"authn": {
		"gate": {"mount": {"public-url": "https://app.example.com"}},
		"token": {"issuer": "https://issuer.example.com"},
		"authorize": {"clients": [
			{"id": "cli", "name": "Example CLI", "redirect-uris": ["http://127.0.0.1/callback"]}
		]}
	}
}`

type standInSessions struct{ authn.Sessions }

type standInTokens struct{ authn.Tokens }

type standInAccounts struct{ authn.Accounts }

type standInMemberships struct{ authn.Memberships }

func standIn(name string, instance any, token core.Token) core.Module {
	return core.Module{
		Name:     name,
		Provides: []core.Provision{{Token: token, Exclusive: true}},
		New:      func(context.Context, *core.Registry) (any, error) { return instance, nil },
	}
}

// The config reader is built over the smallest schemas that declare the keys
// tokenaddr.Resolve reads, so the case carries no other module's defaults.
type tokenConfig struct {
	Issuer   string   `config:"issuer"`
	Audience []string `config:"audience"`
}

type gateMountConfig struct {
	PublicURL string `config:"public-url"`
}

func configReader(t *testing.T, body string) config.Reader {
	t.Helper()
	return authntest.ConfigReaderAll(t, body, Module(),
		core.Module{Name: "test.token", Resources: []any{config.Schema{
			Namespace: "authn.token",
			Mounts:    []config.Mount{{Value: &tokenConfig{}}},
			Items: map[string]config.Item{
				"issuer":   {Description: "the issuer"},
				"audience": {Description: "the audience"},
			},
		}}},
		core.Module{Name: "test.gate", Resources: []any{config.Schema{
			Namespace: "authn.gate",
			Mounts:    []config.Mount{{Path: "mount", Value: &gateMountConfig{}}},
			Items: map[string]config.Item{
				"mount.public-url": {Description: "the public address"},
			},
		}}},
	)
}

// The descriptor names the module and its required and optional capabilities.
func TestTheDescriptorNamesWhatItRequires(t *testing.T) {
	m := Module()
	if m.Name != ModuleName || ModuleName != "authn.authorize" {
		t.Errorf("module name = %q (constant %q), want authn.authorize", m.Name, ModuleName)
	}
	if len(m.Provides) != 0 {
		t.Errorf("Provides = %+v, want nothing: the module only mounts routes and registers a grant", m.Provides)
	}
	wantRequired := []core.Token{
		(*mount.Mounter)(nil), (*grant.Registrar)(nil), (*kv.KV)(nil),
		(*authn.Sessions)(nil), (*authn.Tokens)(nil), (*authn.Accounts)(nil), (*authn.Memberships)(nil),
	}
	var required []core.Token
	for _, r := range m.Requires {
		if !r.Optional {
			required = append(required, r.Token)
		}
	}
	if len(required) != len(wantRequired) {
		t.Fatalf("Requires = %+v, want the required capabilities %v", m.Requires, wantRequired)
	}
	for i, token := range wantRequired {
		if required[i] != token {
			t.Errorf("Requires[%d] = %v, want %v", i, required[i], token)
		}
	}
	if len(m.Requires) != len(wantRequired)+5 {
		t.Fatalf("Requires = %+v, want the optional dependencies beside the required ones", m.Requires)
	}
	for _, r := range m.Requires[len(wantRequired):] {
		if !r.Optional {
			t.Errorf("the dependency %v is not optional", r.Token)
		}
	}
}

// Importing the package registers the module with the process registry.
func TestImportingThePackageRegistersTheModuleWithTheProcess(t *testing.T) {
	got, ok := core.ProcessRegistry.Lookup(ModuleName)
	if !ok {
		t.Fatalf("the process registry holds no module named %s", ModuleName)
	}
	if got.Name != ModuleName {
		t.Errorf("the registered module is %q, want %q", got.Name, ModuleName)
	}
}

// A real registry builds the module and registers the code grant.
func TestARealRegistryBuildsTheModule(t *testing.T) {
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(Module())
	names := []string{ModuleName}
	reg.Supply(configReader(t, assemblyConfig), config.ModuleName)
	reg.Register(standIn("stand-in.mounter", mounttest.New(t), (*mount.Mounter)(nil)))
	names = append(names, "stand-in.mounter")
	registrar := granttestpkg.New()
	reg.Register(standIn("stand-in.grant", registrar, (*grant.Registrar)(nil)))
	names = append(names, "stand-in.grant")
	reg.Register(standIn("stand-in.kv", memoryKV(t), (*kv.KV)(nil)))
	names = append(names, "stand-in.kv")
	reg.Register(standIn("stand-in.sessions", &standInSessions{}, (*authn.Sessions)(nil)))
	names = append(names, "stand-in.sessions")
	reg.Register(standIn("stand-in.tokens", &standInTokens{}, (*authn.Tokens)(nil)))
	names = append(names, "stand-in.tokens")
	reg.Register(standIn("stand-in.accounts", &standInAccounts{}, (*authn.Accounts)(nil)))
	names = append(names, "stand-in.accounts")
	reg.Register(standIn("stand-in.memberships", &standInMemberships{}, (*authn.Memberships)(nil)))
	names = append(names, "stand-in.memberships")

	if err := reg.Drive(t.Context(), core.Drive{Depth: core.StageInit, Participants: names}); err != nil {
		t.Fatalf("building the module through a real registry: %v", err)
	}
	if _, ok := registrar.Handler(grant.AuthorizationCode); !ok {
		t.Fatal("the module registered no authorization_code handler")
	}
}

// A registry with no grant registrar fails before construction.
func TestARegistryWithoutTheGrantRegistrarFailsBeforeConstruction(t *testing.T) {
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(Module())
	names := []string{ModuleName}
	reg.Supply(configReader(t, assemblyConfig), config.ModuleName)
	reg.Register(standIn("stand-in.mounter", mounttest.New(t), (*mount.Mounter)(nil)))
	names = append(names, "stand-in.mounter")
	reg.Register(standIn("stand-in.kv", memoryKV(t), (*kv.KV)(nil)))
	names = append(names, "stand-in.kv")
	reg.Register(standIn("stand-in.sessions", &standInSessions{}, (*authn.Sessions)(nil)))
	names = append(names, "stand-in.sessions")
	reg.Register(standIn("stand-in.tokens", &standInTokens{}, (*authn.Tokens)(nil)))
	names = append(names, "stand-in.tokens")
	reg.Register(standIn("stand-in.accounts", &standInAccounts{}, (*authn.Accounts)(nil)))
	names = append(names, "stand-in.accounts")
	reg.Register(standIn("stand-in.memberships", &standInMemberships{}, (*authn.Memberships)(nil)))
	names = append(names, "stand-in.memberships")

	if err := reg.Drive(t.Context(), core.Drive{Depth: core.StageNew, Participants: names}); err == nil {
		t.Fatal("an assembly with no grant registrar built the module, want core.ErrMissingProvider")
	}
}
