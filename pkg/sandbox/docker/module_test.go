package docker

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/sandbox"
)

// readerFor loads the configuration body as the primary source of the module's schema.
func readerFor(t *testing.T, body string) config.Reader {
	t.Helper()
	locator := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(locator, []byte(body), 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}
	loader := core.New()
	loader.Register(jsonformat.Module())
	loader.Register(filesource.Module())
	loader.Register(core.Module{
		Name: "host",
		Resources: []any{config.HostIdentity{
			Prefix:         "SPEEDSANDBOXDOCKERTEST",
			DefaultLocator: "file://" + locator,
		}},
	})
	loader.Register(newModule())
	var diagnostics strings.Builder
	reader, err := config.LoadWith(t.Context(), loader, nil, config.LoadOptions{Stderr: &diagnostics})
	if err != nil {
		t.Fatalf("loading the configuration for this case: %v", err)
	}
	// The loader reports where the sensitive registries item gets its value, the primary source or
	// its default; anything else it prints is a problem.
	for line := range strings.SplitSeq(strings.TrimSpace(diagnostics.String()), "\n") {
		if line != "" && !strings.HasPrefix(line, `config: sensitive item "`+ModuleName+`.registries" takes its value from `) {
			t.Errorf("the loader reported %q", line)
		}
	}
	return reader
}

// decodeConfig reads the module's configuration the way the module does: from the prototype
// that carries the defaults.
func decodeConfig(t *testing.T, body string) *moduleConfig {
	t.Helper()
	cfg := new(moduleConfig)
	*cfg = configDefaults
	if err := readerFor(t, body).Decode(ModuleName, cfg); err != nil {
		t.Fatalf("decoding the configuration: %v", err)
	}
	return cfg
}

// registryFor is a registry holding the module and a reader over the body.
func registryFor(t *testing.T, body string) *core.Registry {
	t.Helper()
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(readerFor(t, body), config.ModuleName)
	reg.Register(newModule())
	return reg
}

// TestTheModuleDeliversTheRuntimeExclusively checks the module's declaration: its name, the Runtime
// it provides exclusively, the optional logging capability it requires and its one input-item
// schema.
func TestTheModuleDeliversTheRuntimeExclusively(t *testing.T) {
	m := newModule()
	if m.Name != ModuleName || ModuleName != "sandbox.docker" {
		t.Errorf("Name = %q, ModuleName = %q, want sandbox.docker", m.Name, ModuleName)
	}
	if len(m.Provides) != 1 {
		t.Fatalf("Provides = %+v, want the Runtime alone", m.Provides)
	}
	if p := m.Provides[0]; p.Token != core.Token((*sandbox.Runtime)(nil)) || !p.Exclusive {
		t.Errorf("Provides[0] = %+v, want Runtime delivered exclusively", p)
	}
	if len(m.Requires) != 1 {
		t.Fatalf("Requires = %+v, want the one optional logging capability", m.Requires)
	}
	if r := m.Requires[0]; r.Token != core.Token((*log.Logger)(nil)) || !r.Optional {
		t.Errorf("Requires[0] = %+v, want an optional logging capability", r)
	}
	if len(m.Resources) != 1 {
		t.Errorf("Resources = %v, want the one input-item schema", m.Resources)
	}
}

// patternLogger is a log.Logger stand-in that keeps the redaction rules registered with it.
type patternLogger struct{ patterns map[string]log.Matcher }

func (patternLogger) Named(string) *slog.Logger { return slog.New(slog.DiscardHandler) }

func (l patternLogger) Redaction() log.Redaction { return patternRedaction(l) }

type patternRedaction struct{ patterns map[string]log.Matcher }

func (patternRedaction) AddKeys(...string) {}

func (r patternRedaction) AddPattern(name string, match log.Matcher) { r.patterns[name] = match }

// TestTheRegistryPasswordsAreMaskedBeforeOpen checks that opening the runtime registers a redaction
// rule with the logger that masks every configured registry password, even when the daemon turns
// out to be unreachable.
func TestTheRegistryPasswordsAreMaskedBeforeOpen(t *testing.T) {
	const first, second = "pw-first-8f3a1c", "pw-second-52be9d"
	logger := patternLogger{patterns: map[string]log.Matcher{}}
	t.Chdir(t.TempDir())
	reg := registryFor(t, `{"sandbox":{"docker":{"deployment":"prod","host":"unix://nobody-listens.sock",`+
		`"registries":{"a.example.com":{"username":"u","password":"`+first+`"},`+
		`"b.example.com":{"username":"u","password":"`+second+`"}}}}}`)
	reg.Register(core.Module{
		Name:     "stand-in.logging",
		Provides: []core.Provision{{Token: (*log.Logger)(nil), Exclusive: true}},
		New:      func(context.Context, *core.Registry) (any, error) { return logger, nil },
	})
	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: []string{ModuleName, config.ModuleName, "stand-in.logging"},
		Action: func(_ context.Context, reg *core.Registry) error {
			_, err := core.Resolve[sandbox.Runtime](reg)
			return err
		},
	})
	if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		t.Fatalf("the drive = %v, want the unreachable daemon's error", err)
	}
	match := logger.patterns[ModuleName+".credentials"]
	if match == nil {
		t.Fatalf("no rule named %s.credentials was registered: %v", ModuleName, logger.patterns)
	}
	line := log.RedactWith("pulling with "+first+" and "+second, match)
	if strings.Contains(line, first) || strings.Contains(line, second) {
		t.Errorf("the registered rule leaves a password in %q", line)
	}
}

// TestThePreparedModuleStatesEnabled checks that preparing the module yields the enabled stance and
// nothing else.
func TestThePreparedModuleStatesEnabled(t *testing.T) {
	reg := registryFor(t, `{"sandbox":{"docker":{"deployment":"prod"}}}`)
	got, err := newModule().Prepare(t.Context(), reg)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if got != (core.Enablement{State: core.StateEnabled}) {
		t.Errorf("Prepare = %+v, want the enabled stance alone", got)
	}
}

// TestOpenFailsWhenTheDaemonIsUnreachable checks that opening a backend whose daemon cannot be
// reached fails with ErrRuntimeUnavailable.
func TestOpenFailsWhenTheDaemonIsUnreachable(t *testing.T) {
	cfg := &moduleConfig{}
	*cfg = configDefaults
	cfg.Deployment = "prod"
	// A relative address keeps the socket path within the limit of a unix socket whatever TMPDIR is.
	t.Chdir(t.TempDir())
	cfg.Host = "unix://nobody-listens.sock"
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(30*time.Second))
	defer cancel()
	rt, err := openBackend(ctx, cfg, nil)
	if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		t.Fatalf("Open = %v, %v, want an error wrapping ErrRuntimeUnavailable", rt, err)
	}
}

// TestOpenRefusesAnInvalidConfigurationBeforeTheDaemon checks that opening with an invalid
// configuration fails with ErrInvalidConfig before the daemon is contacted.
func TestOpenRefusesAnInvalidConfigurationBeforeTheDaemon(t *testing.T) {
	cfg := &moduleConfig{}
	*cfg = configDefaults
	cfg.Deployment = "Prod"
	cfg.Host = "unix://" + filepath.Join(t.TempDir(), "nobody-listens.sock")
	if _, err := openBackend(t.Context(), cfg, nil); !errors.Is(err, sandbox.ErrInvalidConfig) {
		t.Fatalf("Open = %v, want an error wrapping ErrInvalidConfig", err)
	}
}

// TestCapabilitiesFollowTheConfig checks that the runtime reports disk limit and isolation as
// capabilities exactly when the configuration enables them, preparation always, and reports the
// module name.
func TestCapabilitiesFollowTheConfig(t *testing.T) {
	for _, tc := range []struct{ disk, isolation bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		cfg := configDefaults
		cfg.Deployment = "prod"
		cfg.DiskLimit, cfg.Isolation = tc.disk, tc.isolation
		checked, err := cfg.validate()
		if err != nil {
			t.Fatal(err)
		}
		rt := newConfiguredRuntime(newFakeDaemon(), &cfg, checked, nil)
		want := sandbox.Capabilities{DiskLimit: tc.disk, Isolation: tc.isolation, Preparation: true}
		if got := rt.Capabilities(); got != want {
			t.Errorf("disk-limit %v, isolation %v: Capabilities = %+v", tc.disk, tc.isolation, got)
		}
		if rt.Name() != ModuleName {
			t.Errorf("Name = %q", rt.Name())
		}
	}
}
