package config_test

import (
	"context"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
)

type greetOptions struct {
	Addr string `config:"addr"`
}

func greetApp(t *testing.T, onPrepare func(*strings.Builder, *strings.Builder) func(context.Context, *core.Registry) error) (*config.App, *strings.Builder, *strings.Builder) {
	t.Helper()
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: "MYAPP"}},
	})
	reg.Register(core.Module{
		Name: "greeter",
		Resources: []any{config.Schema{
			Namespace: "greeter",
			Mounts:    []config.Mount{{Value: &greetOptions{}}},
			Items: map[string]config.Item{
				"addr": {Origins: config.OriginFlag, FlagName: "greeter-addr"},
			},
		}},
	})
	stdout, stderr := &strings.Builder{}, &strings.Builder{}
	app := config.NewApp(reg)
	greet := app.Root().Sub("greet")
	greet.Include("greeter")
	greet.Do(core.StagePrepare, onPrepare(stdout, stderr))
	return app, stdout, stderr
}

// TestAppWithArgsAndWithStreamsAreChainable checks that both methods return the receiver.
func TestAppWithArgsAndWithStreamsAreChainable(t *testing.T) {
	reg := core.New()
	reg.Register(config.Module())
	app := config.NewApp(reg)
	if got := app.WithArgs("greet"); got != app {
		t.Fatal("WithArgs did not return the App it was called on")
	}
	if got := app.WithStreams(&strings.Builder{}, &strings.Builder{}); got != app {
		t.Fatal("WithStreams did not return the App it was called on")
	}
}

// TestAppWithArgsAndWithStreamsFeedTheRun checks that the exported methods supply the command line and the output streams.
func TestAppWithArgsAndWithStreamsFeedTheRun(t *testing.T) {
	t.Run("the action receives the injected argument", func(t *testing.T) {
		addr := ""
		app, stdout, stderr := greetApp(t, func(_, _ *strings.Builder) func(context.Context, *core.Registry) error {
			return func(_ context.Context, reg *core.Registry) error {
				reader, err := core.Resolve[config.Reader](reg)
				if err != nil {
					return err
				}
				var opts greetOptions
				if err := reader.Decode("greeter", &opts); err != nil {
					return err
				}
				addr = opts.Addr
				return nil
			}
		})
		app.WithArgs("greet", "--greeter-addr=:1").WithStreams(stdout, stderr)
		if err := app.Execute(t.Context()); err != nil {
			t.Fatalf("the run failed: %v", err)
		}
		if addr != ":1" {
			t.Errorf("greeter.addr reads %q, want the value given in the injected arguments", addr)
		}
		if stdout.Len() != 0 || stderr.Len() != 0 {
			t.Errorf("the run wrote to the injected streams on a plain run: stdout %q, stderr %q",
				stdout.String(), stderr.String())
		}
	})

	t.Run("help goes to the injected stdout", func(t *testing.T) {
		app, stdout, stderr := greetApp(t, func(_, _ *strings.Builder) func(context.Context, *core.Registry) error {
			return func(context.Context, *core.Registry) error {
				t.Error("the action ran although the run only asked for help")
				return nil
			}
		})
		app.WithArgs("greet", "--help").WithStreams(stdout, stderr)
		if err := app.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		if !strings.Contains(stdout.String(), "--greeter-addr") {
			t.Errorf("the injected stdout reads %q, which omits the command's own argument", stdout.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("asking for help wrote %q to the injected stderr", stderr.String())
		}
	})

	t.Run("an error goes to the injected stderr", func(t *testing.T) {
		app, stdout, stderr := greetApp(t, func(_, _ *strings.Builder) func(context.Context, *core.Registry) error {
			return func(context.Context, *core.Registry) error { return nil }
		})
		app.WithArgs("nonesuch").WithStreams(stdout, stderr)
		if err := app.Execute(t.Context()); err == nil {
			t.Fatal("an unknown subcommand ran to success")
		}
		if !strings.Contains(stderr.String(), "nonesuch") {
			t.Errorf("the injected stderr reads %q, which does not quote the unknown subcommand", stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("the failed run wrote %q to the injected stdout", stdout.String())
		}
	})
}
