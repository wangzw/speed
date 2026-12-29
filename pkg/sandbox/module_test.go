package sandbox_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/sandbox"
)

const (
	backendName = "sandbox.stand-in"
	namespace   = "sandbox.stand-in"
	credential  = "tok-3n-s3cr3t"
)

type standInConfig struct {
	Endpoint string `config:"endpoint"`
	Token    string `config:"token"`
}

type standInRuntime struct{ sandbox.Runtime }

func standInSpec() sandbox.Spec[standInConfig] {
	return sandbox.Spec[standInConfig]{
		ModuleName:      backendName,
		ConfigNamespace: namespace,
		Config:          &standInConfig{},
		Items: map[string]config.Item{
			"endpoint": {Description: "where the stand-in backend connects"},
			"token":    {Sensitive: true, Description: "the credential the stand-in backend holds"},
		},
		Stance: func(*standInConfig) (core.Enablement, error) {
			return core.Enablement{State: core.StateEnabled}, nil
		},
		Open: func(context.Context, *standInConfig, *slog.Logger) (sandbox.Runtime, error) {
			return standInRuntime{}, nil
		},
	}
}

type maskingLogger struct {
	buf      *bytes.Buffer
	matchers *[]log.Matcher
}

func newMaskingLogger() maskingLogger {
	return maskingLogger{buf: &bytes.Buffer{}, matchers: new([]log.Matcher)}
}

func (l maskingLogger) Named(name string) *slog.Logger {
	handler := slog.NewTextHandler(l.buf, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Value.Kind() == slog.KindString {
				return slog.String(a.Key, log.RedactWith(a.Value.String(), *l.matchers...))
			}
			return a
		},
	})
	return slog.New(handler).With("module", name)
}

func (l maskingLogger) Redaction() log.Redaction { return maskingRedaction{matchers: l.matchers} }

type maskingRedaction struct{ matchers *[]log.Matcher }

func (maskingRedaction) AddKeys(...string) {}

func (r maskingRedaction) AddPattern(_ string, match log.Matcher) {
	*r.matchers = append(*r.matchers, match)
}

func loggingModule(l maskingLogger) core.Module {
	return core.Module{
		Name:     "stand-in.logging",
		Provides: []core.Provision{{Token: (*log.Logger)(nil), Exclusive: true}},
		New: func(context.Context, *core.Registry) (any, error) {
			return l, nil
		},
	}
}

func registryFor(t *testing.T, spec sandbox.Spec[standInConfig], body string) *core.Registry {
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
			Prefix:         "SPEEDSANDBOXFACTORYTEST",
			DefaultLocator: "file://" + locator,
		}},
	})
	loader.Register(sandbox.NewModule(spec))
	var diagnostics strings.Builder
	reader, err := config.LoadWith(t.Context(), loader, nil, config.LoadOptions{Stderr: &diagnostics})
	if err != nil {
		t.Fatalf("loading the configuration for this case: %v", err)
	}
	// The loader reports where the sensitive token item gets its value, the primary source or its
	// default, once; anything else it prints is a problem.
	reported := 0
	for line := range strings.SplitSeq(strings.TrimSpace(diagnostics.String()), "\n") {
		switch {
		case line == "":
		case strings.HasPrefix(line, `config: sensitive item "`+namespace+`.token" takes its value from `):
			reported++
		default:
			t.Errorf("the loader reported %q", line)
		}
	}
	if reported != 1 {
		t.Errorf("the loader reported the token item's source %d times, want once", reported)
	}

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Register(sandbox.NewModule(spec))
	return reg
}

const completeBody = `{"sandbox":{"stand-in":{"endpoint":"unix:///run/stand-in.sock","token":"` + credential + `"}}}`

func resolveRuntime(t *testing.T, reg *core.Registry, extra ...string) error {
	t.Helper()
	return reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageInit,
		Participants: append([]string{backendName, config.ModuleName}, extra...),
		Action: func(_ context.Context, reg *core.Registry) error {
			_, err := core.Resolve[sandbox.Runtime](reg)
			return err
		},
	})
}

// TestNewModulePanicsNamingTheMissingField checks that each required field, left out alone, makes
// NewModule panic with a message that names that field.
func TestNewModulePanicsNamingTheMissingField(t *testing.T) {
	for _, c := range []struct {
		field  string
		needle string
		clear  func(*sandbox.Spec[standInConfig])
	}{
		{"ModuleName", "a Spec carries ModuleName", func(s *sandbox.Spec[standInConfig]) { s.ModuleName = "" }},
		{"ConfigNamespace", "no ConfigNamespace,", func(s *sandbox.Spec[standInConfig]) { s.ConfigNamespace = "" }},
		{"Config", "no Config prototype", func(s *sandbox.Spec[standInConfig]) { s.Config = nil }},
		{"Stance", "no Stance,", func(s *sandbox.Spec[standInConfig]) { s.Stance = nil }},
		{"Open", "no Open,", func(s *sandbox.Spec[standInConfig]) { s.Open = nil }},
	} {
		t.Run(c.field, func(t *testing.T) {
			spec := standInSpec()
			c.clear(&spec)
			defer func() {
				got := recover()
				if got == nil {
					t.Fatalf("NewModule without %s did not panic", c.field)
				}
				msg, _ := got.(string)
				if !strings.Contains(msg, c.needle) {
					t.Errorf("the panic %q does not name %s", msg, c.field)
				}
				if c.field != "ModuleName" && !strings.Contains(msg, backendName) {
					t.Errorf("the panic %q does not name the module %s", msg, backendName)
				}
			}()
			sandbox.NewModule(spec)
		})
	}
}

// TestTheDescriptorDeliversTheRuntimeExclusively checks that the descriptor delivers Runtime
// exclusively, requires only optional logging and declares one input schema.
func TestTheDescriptorDeliversTheRuntimeExclusively(t *testing.T) {
	m := sandbox.NewModule(standInSpec())
	if m.Name != backendName {
		t.Errorf("Name = %q, want %q", m.Name, backendName)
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

// TestPrepareStatesTheBackendsStance checks that Prepare hands back what Stance returned for the
// decoded configuration, and its error as it is.
func TestPrepareStatesTheBackendsStance(t *testing.T) {
	t.Run("the stance is returned", func(t *testing.T) {
		spec := standInSpec()
		var seen standInConfig
		spec.Stance = func(cfg *standInConfig) (core.Enablement, error) {
			seen = *cfg
			return core.Enablement{State: core.StateEnabled}, nil
		}
		reg := registryFor(t, spec, completeBody)
		got, err := sandbox.NewModule(spec).Prepare(t.Context(), reg)
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		if got != (core.Enablement{State: core.StateEnabled}) {
			t.Errorf("Prepare = %+v, want the enabled stance alone", got)
		}
		if seen.Endpoint != "unix:///run/stand-in.sock" || seen.Token != credential {
			t.Errorf("Stance saw %+v, want the decoded configuration", seen)
		}
	})
	t.Run("the stance's error is returned as it is", func(t *testing.T) {
		want := errors.New("stance refused")
		spec := standInSpec()
		spec.Stance = func(*standInConfig) (core.Enablement, error) { return core.Enablement{}, want }
		reg := registryFor(t, spec, completeBody)
		if _, err := sandbox.NewModule(spec).Prepare(t.Context(), reg); !errors.Is(err, want) {
			t.Errorf("Prepare error = %v, want %v", err, want)
		}
	})
}

// TestCredentialsAreMaskedBeforeOpen checks that a value Secrets returns is already a redaction
// rule when Open runs, so a line Open writes through its logger does not carry it.
func TestCredentialsAreMaskedBeforeOpen(t *testing.T) {
	logger := newMaskingLogger()
	spec := standInSpec()
	spec.Secrets = func(cfg *standInConfig) []string { return []string{cfg.Token} }
	spec.Open = func(_ context.Context, cfg *standInConfig, l *slog.Logger) (sandbox.Runtime, error) {
		l.Info("opening", "token", cfg.Token, "endpoint", cfg.Endpoint)
		return standInRuntime{}, nil
	}
	reg := registryFor(t, spec, completeBody)
	reg.Register(loggingModule(logger))

	if err := resolveRuntime(t, reg, "stand-in.logging"); err != nil {
		t.Fatalf("the drive failed: %v", err)
	}
	line := logger.buf.String()
	if !strings.Contains(line, "opening") {
		t.Fatalf("Open wrote no line: %q", line)
	}
	if strings.Contains(line, credential) {
		t.Errorf("the line Open wrote carries the credential: %s", line)
	}
	if !strings.Contains(line, "unix:///run/stand-in.sock") {
		t.Errorf("the line lost a value that is not a credential: %s", line)
	}
}

// TestOpenGetsTheLoggerNamedAfterTheModule checks that the logger handed to Open carries the
// module name.
func TestOpenGetsTheLoggerNamedAfterTheModule(t *testing.T) {
	logger := newMaskingLogger()
	spec := standInSpec()
	spec.Open = func(_ context.Context, _ *standInConfig, l *slog.Logger) (sandbox.Runtime, error) {
		l.Info("opened")
		return standInRuntime{}, nil
	}
	reg := registryFor(t, spec, completeBody)
	reg.Register(loggingModule(logger))

	if err := resolveRuntime(t, reg, "stand-in.logging"); err != nil {
		t.Fatalf("the drive failed: %v", err)
	}
	if want := "module=" + backendName; !strings.Contains(logger.buf.String(), want) {
		t.Errorf("the line lacks %q: %s", want, logger.buf.String())
	}
}

// TestOpenWithoutALoggerGetsTheDefault checks that an assembly without a logging module still
// opens the backend, with the default logger.
func TestOpenWithoutALoggerGetsTheDefault(t *testing.T) {
	spec := standInSpec()
	spec.Secrets = func(cfg *standInConfig) []string { return []string{cfg.Token} }
	var got *slog.Logger
	spec.Open = func(_ context.Context, _ *standInConfig, l *slog.Logger) (sandbox.Runtime, error) {
		got = l
		return standInRuntime{}, nil
	}
	reg := registryFor(t, spec, completeBody)

	if err := resolveRuntime(t, reg); err != nil {
		t.Fatalf("the drive failed: %v", err)
	}
	if got != log.Default() {
		t.Errorf("Open got %v, want the default logger", got)
	}
}

// TestErrorsPassThroughUnchanged checks that Open's error and a configuration decode error reach the
// caller of the drive, and that Open is not called after the second.
func TestErrorsPassThroughUnchanged(t *testing.T) {
	t.Run("Open's error", func(t *testing.T) {
		want := errors.New("open refused")
		spec := standInSpec()
		spec.Open = func(context.Context, *standInConfig, *slog.Logger) (sandbox.Runtime, error) {
			return nil, want
		}
		reg := registryFor(t, spec, completeBody)
		if err := resolveRuntime(t, reg); !errors.Is(err, want) {
			t.Errorf("the drive error = %v, want %v", err, want)
		}
	})
	t.Run("a configuration that does not decode", func(t *testing.T) {
		opened := false
		spec := standInSpec()
		spec.Open = func(context.Context, *standInConfig, *slog.Logger) (sandbox.Runtime, error) {
			opened = true
			return standInRuntime{}, nil
		}
		reg := registryFor(t, spec, `{"sandbox":{"stand-in":{"endpoint":{"nested":1}}}}`)
		if err := resolveRuntime(t, reg); err == nil {
			t.Error("the drive succeeded on a configuration that does not decode")
		}
		if opened {
			t.Error("Open was called after the configuration failed to decode")
		}
	})
}
