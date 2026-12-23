package config_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
)

const (
	violatingConstraintBody = `{"server":{"port":808,"level":"verbose","ttl":"-5s","tags":[]}}`
	correctedConstraintBody = `{"server":{"port":1,"level":"info","ttl":"30s","tags":["api","web"]}}`
)

type constraintServerOptions struct {
	Port  int           `config:"port"`
	Level string        `config:"level"`
	TTL   time.Duration `config:"ttl"`
	Tags  []string      `config:"tags"`
}

type constraintFailureWant struct {
	path     string
	expected string
	value    string
	layer    config.Layer
	redacted bool
}

func newConstraintRegistry(locator string, extra ...core.Module) *core.Registry {
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: "MYAPP", DefaultLocator: locator}},
	})
	reg.Register(jsonformat.Module())
	reg.Register(filesource.Module())
	for _, m := range extra {
		reg.Register(m)
	}
	return reg
}

func writeConstraintSource(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("writing the primary config source failed: %v", err)
	}
	return "file://" + path
}

func constraintServerModule() core.Module {
	defaults := constraintServerOptions{
		Port:  8080,
		Level: "info",
		TTL:   time.Minute,
		Tags:  []string{"api"},
	}
	return core.Module{
		Name: "server",
		Resources: []any{config.Schema{
			Namespace: "server",
			Mounts:    []config.Mount{{Value: &defaults}},
			Items: map[string]config.Item{
				"port": {
					Constraints: []config.Constraint{config.Range(1, 1000)},
				},
				"level": {
					Constraints: []config.Constraint{config.OneOf("debug", "info", "warn", "error")},
				},
				"ttl": {
					Constraints: []config.Constraint{config.Positive()},
				},
				"tags": {
					Constraints: []config.Constraint{config.NonEmpty()},
				},
			},
		}},
	}
}

func serverConstraintWants(t *testing.T) []constraintFailureWant {
	t.Helper()
	return []constraintFailureWant{
		{
			path:     "server.port",
			expected: "between 1 and 1000",
			value:    "0",
			layer:    config.LayerEnvironment,
		},
		{
			path:     "server.level",
			expected: `one of "debug", "info", "warn", "error"`,
			value:    "verbose",
			layer:    config.LayerPrimary,
		},
		{
			path:     "server.ttl",
			expected: "greater than zero",
			value:    "-5s",
			layer:    config.LayerPrimary,
		},
		{
			path:     "server.tags",
			expected: "not empty",
			value:    "''",
			layer:    config.LayerPrimary,
		},
	}
}

func joinedConstraintFailures(t *testing.T, err error) []*config.KeyError {
	t.Helper()
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("Decode returned %v (%T), want the errors.Join result", err, err)
	}
	members := joined.Unwrap()
	failures := make([]*config.KeyError, len(members))
	for i, member := range members {
		var ke *config.KeyError
		if !errors.As(member, &ke) {
			t.Fatalf("failure %d is %v (%T), want a *config.KeyError", i, member, member)
		}
		failures[i] = ke
	}
	return failures
}

func requireConstraintFailureFields(t *testing.T, failures []*config.KeyError, wants []constraintFailureWant) {
	t.Helper()
	if len(failures) != len(wants) {
		t.Fatalf("Decode reported %d failures (%v), want %d", len(failures), failures, len(wants))
	}
	for i, want := range wants {
		ke := failures[i]
		if ke.Path != want.path || ke.Layer != want.layer || ke.Expected != want.expected ||
			ke.Value != want.value || ke.Redacted != want.redacted || ke.Spelled != nil {
			t.Errorf("failure %d = %+v, want Path=%q Layer=%d Expected=%q Value=%q Redacted=%v Spelled=nil",
				i, *ke, want.path, want.layer, want.expected, want.value, want.redacted)
		}
		if !errors.Is(ke, config.ErrConstraintViolated) {
			t.Errorf("failure %d (%v) does not match ErrConstraintViolated", i, ke)
		}
		if ke.Err == nil {
			t.Errorf("failure %d has a nil Err", i)
		}
		if !strings.Contains(ke.Error(), want.path) {
			t.Errorf("failure %d reads %q, which does not name path %q", i, ke.Error(), want.path)
		}
		if !strings.Contains(ke.Error(), want.expected) {
			t.Errorf("failure %d reads %q, which does not state requirement %q", i, ke.Error(), want.expected)
		}
		if !want.redacted && want.value != "" && !strings.Contains(ke.Error(), want.value) {
			t.Errorf("failure %d reads %q, which does not repeat value %q", i, ke.Error(), want.value)
		}
	}
}

// TestConstraintLoadReportsEveryViolationAndAcceptsCorrectedValues checks that
// Load and Decode report four real-constructor violations together and accept
// the corrected values.
func TestConstraintLoadReportsEveryViolationAndAcceptsCorrectedValues(t *testing.T) {
	t.Run("violations from file and environment", func(t *testing.T) {
		t.Setenv("MYAPP_SERVER__PORT", "0")
		locator := writeConstraintSource(t, violatingConstraintBody)
		r, err := config.Load(t.Context(), newConstraintRegistry(locator, constraintServerModule()), nil)
		if err != nil {
			t.Fatalf("Load failed: %v", err)
		}
		var got constraintServerOptions
		err = r.Decode("server", &got)
		if !errors.Is(err, config.ErrConstraintViolated) {
			t.Fatalf("Decode returned %v, want ErrConstraintViolated", err)
		}
		failures := joinedConstraintFailures(t, err)
		wants := serverConstraintWants(t)
		requireConstraintFailureFields(t, failures, wants)
		if count := strings.Count(err.Error(), config.ErrConstraintViolated.Error()); count != len(wants) {
			t.Fatalf("joined error names ErrConstraintViolated %d times, want %d:\n%v", count, len(wants), err)
		}
	})

	t.Run("corrected values decode", func(t *testing.T) {
		t.Setenv("MYAPP_SERVER__PORT", "808")
		locator := writeConstraintSource(t, correctedConstraintBody)
		r, err := config.Load(t.Context(), newConstraintRegistry(locator, constraintServerModule()), nil)
		if err != nil {
			t.Fatalf("Load failed: %v", err)
		}
		var got constraintServerOptions
		if err := r.Decode("server", &got); err != nil {
			t.Fatalf("Decode of corrected values failed: %v", err)
		}
		want := constraintServerOptions{
			Port:  808,
			Level: "info",
			TTL:   30 * time.Second,
			Tags:  []string{"api", "web"},
		}
		if got.Port != want.Port || got.Level != want.Level || got.TTL != want.TTL ||
			!slices.Equal(got.Tags, want.Tags) {
			t.Fatalf("Decode wrote %+v, want %+v", got, want)
		}
	})
}

// TestConstraintLoadRedactsSensitiveAndJudgesPointerLeaves checks that Load
// and Decode keep a sensitive violating value out and judge pointer leaves by
// the type they point at.
func TestConstraintLoadRedactsSensitiveAndJudgesPointerLeaves(t *testing.T) {
	type options struct {
		Pin     *int
		Retries *int
	}

	t.Run("sensitive and pointer violations", func(t *testing.T) {
		const distinctive = "-987654321"
		t.Setenv("MYAPP_VAULT__PIN", distinctive)
		defaults := options{}
		locator := writeConstraintSource(t, `{"vault":{"retries":0}}`)
		reg := newConstraintRegistry(locator, core.Module{
			Name: "vault",
			Resources: []any{config.Schema{
				Namespace: "vault",
				Mounts:    []config.Mount{{Value: &defaults}},
				Items: map[string]config.Item{
					"pin": {
						Origins:     config.OriginEnv,
						Sensitive:   true,
						Description: "the unlock PIN",
						Constraints: []config.Constraint{config.Positive()},
					},
					"retries": {
						Origins:     config.OriginPrimary,
						Constraints: []config.Constraint{config.Range(1, 10)},
					},
				},
			}},
		})
		r, err := config.Load(t.Context(), reg, nil)
		if err != nil {
			t.Fatalf("Load failed: %v", err)
		}
		var got options
		err = r.Decode("vault", &got)
		if !errors.Is(err, config.ErrConstraintViolated) {
			t.Fatalf("Decode returned %v, want ErrConstraintViolated", err)
		}
		failures := joinedConstraintFailures(t, err)
		requireConstraintFailureFields(t, failures, []constraintFailureWant{
			{
				path:     "vault.pin",
				expected: "greater than zero",
				layer:    config.LayerEnvironment,
				redacted: true,
			},
			{
				path:     "vault.retries",
				expected: "between 1 and 10",
				value:    "0",
				layer:    config.LayerPrimary,
			},
		})
		if strings.Contains(err.Error(), distinctive) || strings.Contains(failures[0].Error(), distinctive) {
			t.Fatalf("the failure reads %q, which repeats the sensitive value", err)
		}
		if !strings.Contains(failures[0].Error(), "sensitive") {
			t.Fatalf("the sensitive failure reads %q, which does not say the value was left out", failures[0].Error())
		}
	})

	t.Run("unset nil pointer is not checked", func(t *testing.T) {
		type carrier struct{ Retries *int }
		defaults := carrier{}
		locator := writeConstraintSource(t, `{}`)
		reg := newConstraintRegistry(locator, core.Module{
			Name: "vault",
			Resources: []any{config.Schema{
				Namespace: "vault",
				Mounts:    []config.Mount{{Value: &defaults}},
				Items: map[string]config.Item{
					"retries": {Constraints: []config.Constraint{config.Positive()}},
				},
			}},
		})
		r, err := config.Load(t.Context(), reg, nil)
		if err != nil {
			t.Fatalf("Load failed: %v", err)
		}
		var got carrier
		if err := r.Decode("vault", &got); err != nil {
			t.Fatalf("Decode returned %v for an unset nil pointer leaf", err)
		}
		if got.Retries != nil {
			t.Fatalf("Decode wrote %d into a nil pointer leaf nobody gave", *got.Retries)
		}
	})
}

// TestConstraintExecuteServerCommandReportsViolations checks that Execute runs
// a server command whose Decode returns the joined real-constructor violations.
func TestConstraintExecuteServerCommandReportsViolations(t *testing.T) {
	t.Setenv("MYAPP_SERVER__PORT", "0")
	locator := writeConstraintSource(t, violatingConstraintBody)
	reg := newConstraintRegistry(locator, constraintServerModule())
	app := config.NewApp(reg).WithArgs("serve").WithStreams(&strings.Builder{}, &strings.Builder{})

	var decodeErr error
	serve := app.Root().Sub("serve")
	serve.Include("server")
	serve.Do(core.StagePrepare, func(_ context.Context, reg *core.Registry) error {
		r, err := core.Resolve[config.Reader](reg)
		if err != nil {
			return err
		}
		var got constraintServerOptions
		decodeErr = r.Decode("server", &got)
		return decodeErr
	})

	err := app.Execute(t.Context())
	if decodeErr == nil {
		t.Fatal("the server command's Decode returned nil")
	}
	if !errors.Is(decodeErr, config.ErrConstraintViolated) {
		t.Fatalf("the server command's Decode returned %v, want ErrConstraintViolated", decodeErr)
	}
	wants := serverConstraintWants(t)
	requireConstraintFailureFields(t, joinedConstraintFailures(t, decodeErr), wants)
	if err == nil {
		t.Fatal("Execute returned nil")
	}
	if !errors.Is(err, config.ErrConstraintViolated) {
		t.Fatalf("Execute returned %v, want ErrConstraintViolated", err)
	}
	if !errors.Is(err, decodeErr) {
		t.Fatalf("Execute returned %v, which does not wrap the action's Decode error %v", err, decodeErr)
	}
	if count := strings.Count(err.Error(), config.ErrConstraintViolated.Error()); count != len(wants) {
		t.Fatalf("Execute's error names ErrConstraintViolated %d times, want %d:\n%v", count, len(wants), err)
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want.expected) {
			t.Errorf("Execute's error reads %q, which does not state requirement %q", err, want.expected)
		}
	}
}

type clientConstraintOptions struct {
	Count int
	Level string
}

func runConstraintClient(t *testing.T, args ...string) (bool, clientConstraintOptions, error) {
	t.Helper()
	reg := newConstraintRegistry("")
	app := config.NewApp(reg).WithArgs(args...).WithStreams(&strings.Builder{}, &strings.Builder{})
	prototype := clientConstraintOptions{Count: 5, Level: "info"}
	ran := false
	var got clientConstraintOptions
	app.Root().Sub("task").Sub("submit").Client(config.ClientSpec{
		Params: &prototype,
		Items: map[string]config.Item{
			"count": {
				Origins:     config.OriginFlag,
				FlagName:    "count",
				Constraints: []config.Constraint{config.Range(1, 1000)},
			},
			"level": {
				Origins:     config.OriginFlag,
				FlagName:    "level",
				Constraints: []config.Constraint{config.OneOf("debug", "info", "warn", "error")},
			},
		},
	}, func(_ context.Context, in config.Invocation) error {
		ran = true
		return in.Decode(&got)
	})
	return ran, got, app.Execute(t.Context())
}

// TestConstraintClientCommandReportsFlagViolationsFromInvocationDecode checks
// that a client command's Invocation.Decode reports real-constructor flag
// violations and accepts corrected flags.
func TestConstraintClientCommandReportsFlagViolationsFromInvocationDecode(t *testing.T) {
	t.Run("violating flags", func(t *testing.T) {
		ran, _, err := runConstraintClient(t, "task", "submit", "--count=0", "--level=verbose")
		if !ran {
			t.Fatal("the client action did not run")
		}
		if !errors.Is(err, config.ErrConstraintViolated) {
			t.Fatalf("Invocation.Decode returned %v, want ErrConstraintViolated", err)
		}
		failures := joinedConstraintFailures(t, err)
		requireConstraintFailureFields(t, failures, []constraintFailureWant{
			{
				path:     "count",
				expected: "between 1 and 1000",
				value:    "0",
				layer:    config.LayerCommandLine,
			},
			{
				path:     "level",
				expected: `one of "debug", "info", "warn", "error"`,
				value:    "verbose",
				layer:    config.LayerCommandLine,
			},
		})
	})

	t.Run("corrected flags", func(t *testing.T) {
		ran, got, err := runConstraintClient(t, "task", "submit", "--count=10", "--level=debug")
		if !ran {
			t.Fatal("the client action did not run")
		}
		if err != nil {
			t.Fatalf("Invocation.Decode of corrected flags returned %v", err)
		}
		if got.Count != 10 || got.Level != "debug" {
			t.Fatalf("Invocation.Decode wrote %+v, want Count=10 Level=debug", got)
		}
	})
}
