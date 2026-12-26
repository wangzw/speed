package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"github.com/vislake/speed/pkg/core"
)

func validateClientSpec(t *testing.T, m *manifest, spec ClientSpec) error {
	t.Helper()
	c := &Command{use: "app"}
	c.Client(spec, nil)
	_, err := validateClient(m, c)
	return err
}

func rejectsClientSpec(t *testing.T, m *manifest, spec ClientSpec, class error, want string) {
	t.Helper()
	err := validateClientSpec(t, m, spec)
	if !errors.Is(err, class) {
		t.Fatalf("the specification was accepted with %v, want %v", err, class)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("the rejection reads %q, want it to mention %q", err, want)
	}
}

func acceptsClientSpec(t *testing.T, m *manifest, spec ClientSpec) {
	t.Helper()
	if err := validateClientSpec(t, m, spec); err != nil {
		t.Fatalf("the specification was rejected: %v", err)
	}
}

// TestClientSpecRejectsOriginsOutsideTheCommandLineAndEnvironment checks that a leaf takes only the command line and the environment.
func TestClientSpecRejectsOriginsOutsideTheCommandLineAndEnvironment(t *testing.T) {
	m := collect(t)
	params := struct{ Project string }{}
	t.Run("unset", func(t *testing.T) {
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {FlagName: "project"}},
		}, ErrInvalidSchema, "project")
	})
	t.Run("primary source", func(t *testing.T) {
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginPrimary}},
		}, ErrInvalidSchema, "project")
	})
}

// TestClientSpecRejectsAnEnvironmentItemWithoutAPinnedName checks that a client command derives no environment variable name.
func TestClientSpecRejectsAnEnvironmentItemWithoutAPinnedName(t *testing.T) {
	m := collect(t)
	params := struct{ Server string }{}
	rejectsClientSpec(t, m, ClientSpec{
		Params: &params,
		Items:  map[string]Item{"server": {Origins: OriginEnv}},
	}, ErrInvalidSchema, "EnvName")
}

// TestClientSpecRejectsALeafDeclaredTwiceOrNowhere checks that a leaf is either an Items entry or a positional argument.
func TestClientSpecRejectsALeafDeclaredTwiceOrNowhere(t *testing.T) {
	m := collect(t)
	params := struct {
		Project string
		Server  string
	}{}
	t.Run("both", func(t *testing.T) {
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
			Args:   []Arg{{Path: "project", Name: "PROJECT"}},
		}, ErrInvalidSchema, "project")
	})
	t.Run("neither", func(t *testing.T) {
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
		}, ErrInvalidSchema, "server")
	})
}

// TestClientSpecRejectsAnOptionalPositionalBeforeARequiredOne checks that required positionals come first.
func TestClientSpecRejectsAnOptionalPositionalBeforeARequiredOne(t *testing.T) {
	m := collect(t)
	params := struct {
		Project string
		Server  string
	}{}
	rejectsClientSpec(t, m, ClientSpec{
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
		Args: []Arg{
			{Path: "server", Name: "SERVER"},
			{Path: "project", Name: "PROJECT", Required: true},
		},
	}, ErrInvalidSchema, "required")
}

// TestClientSpecRejectsAVariadicThatIsNotLastOrNotAStringList checks the shape of a variadic positional.
func TestClientSpecRejectsAVariadicThatIsNotLastOrNotAStringList(t *testing.T) {
	m := collect(t)
	t.Run("not last", func(t *testing.T) {
		params := struct {
			Tags []string
			Text string
		}{}
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Args: []Arg{
				{Path: "tags", Name: "TAG", Variadic: true},
				{Path: "text", Name: "TEXT"},
			},
		}, ErrInvalidSchema, "last")
	})
	t.Run("not a string list", func(t *testing.T) {
		params := struct{ Nodes map[string]string }{}
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Args:   []Arg{{Path: "nodes", Name: "NODE", Variadic: true}},
		}, ErrInvalidSchema, "list of strings")
	})
}

// TestClientSpecRejectsAContainerAsAPlainPositional checks that a positional carries one value.
func TestClientSpecRejectsAContainerAsAPlainPositional(t *testing.T) {
	m := collect(t)
	params := struct{ Nodes map[string]string }{}
	rejectsClientSpec(t, m, ClientSpec{
		Params: &params,
		Args:   []Arg{{Path: "nodes", Name: "NODE"}},
	}, ErrInvalidSchema, "scalar")
}

// TestClientSpecRejectsARepeatedOrUnmatchedArgPath checks the paths the positional arguments bind.
func TestClientSpecRejectsARepeatedOrUnmatchedArgPath(t *testing.T) {
	m := collect(t)
	params := struct{ Project string }{}
	t.Run("repeated", func(t *testing.T) {
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Args: []Arg{
				{Path: "project", Name: "FIRST"},
				{Path: "project", Name: "SECOND"},
			},
		}, ErrInvalidSchema, "project")
	})
	t.Run("unmatched", func(t *testing.T) {
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Args:   []Arg{{Path: "missing", Name: "MISSING"}},
		}, ErrInvalidSchema, "missing")
	})
}

// TestClientSpecRejectsAnEmptyPositionalName checks that every positional has a placeholder.
func TestClientSpecRejectsAnEmptyPositionalName(t *testing.T) {
	m := collect(t)
	params := struct{ Project string }{}
	rejectsClientSpec(t, m, ClientSpec{
		Params: &params,
		Args:   []Arg{{Path: "project"}},
	}, ErrInvalidSchema, "Name")
}

// TestClientSpecRejectsARepeatedFlagNameOnTheCommand checks that flag names are unique on the command.
func TestClientSpecRejectsARepeatedFlagNameOnTheCommand(t *testing.T) {
	m := collect(t)
	params := struct {
		Project string
		Server  string
	}{}
	t.Run("long", func(t *testing.T) {
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Items: map[string]Item{
				"project": {Origins: OriginFlag, FlagName: "target"},
				"server":  {Origins: OriginFlag, FlagName: "target"},
			},
		}, ErrInvalidSchema, "target")
	})
	t.Run("short", func(t *testing.T) {
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Items: map[string]Item{
				"project": {Origins: OriginFlag, FlagName: "project", FlagShort: "t"},
				"server":  {Origins: OriginFlag, FlagName: "server", FlagShort: "t"},
			},
		}, ErrInvalidSchema, "t")
	})
}

// TestClientSpecRejectsAFlagNameTheLibraryProvides checks that --help and -h stay the library's.
func TestClientSpecRejectsAFlagNameTheLibraryProvides(t *testing.T) {
	m := collect(t)
	params := struct{ Project string }{}
	t.Run("long help", func(t *testing.T) {
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "help"}},
		}, ErrInvalidSchema, "help")
	})
	t.Run("short help", func(t *testing.T) {
		rejectsClientSpec(t, m, ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project", FlagShort: "h"}},
		}, ErrInvalidSchema, "h")
	})
}

// TestClientSpecRejectsAnEnvironmentNameTheManifestReads checks that a client name may not collide with a server command's.
func TestClientSpecRejectsAnEnvironmentNameTheManifestReads(t *testing.T) {
	m := collect(t,
		identifying("host", HostIdentity{Prefix: "MYAPP"}),
		declaring("cache", Schema{Namespace: "cache", Mounts: []Mount{{Value: &addrCarrier{}}}}),
	)
	params := struct{ Server string }{}
	rejectsClientSpec(t, m, ClientSpec{
		Params: &params,
		Items:  map[string]Item{"server": {Origins: OriginEnv, EnvName: "MYAPP_CACHE__ADDR"}},
	}, ErrConfigConflict, "cache")
}

// TestClientSpecRejectsTheLocatorEnvironmentName checks that a client name may not take <PREFIX>_CONFIG.
func TestClientSpecRejectsTheLocatorEnvironmentName(t *testing.T) {
	m := collect(t, identifying("host", HostIdentity{Prefix: "MYAPP"}))
	params := struct{ Server string }{}
	rejectsClientSpec(t, m, ClientSpec{
		Params: &params,
		Items:  map[string]Item{"server": {Origins: OriginEnv, EnvName: "MYAPP_CONFIG"}},
	}, ErrConfigConflict, "MYAPP_CONFIG")
}

// TestClientSpecFollowsTheMountRulesForItsCarrier checks that Params is judged like a Mount value.
func TestClientSpecFollowsTheMountRulesForItsCarrier(t *testing.T) {
	m := collect(t)
	t.Run("nil", func(t *testing.T) {
		rejectsClientSpec(t, m, ClientSpec{}, ErrInvalidSchema, "mount")
	})
	t.Run("a struct value", func(t *testing.T) {
		acceptsClientSpec(t, m, ClientSpec{
			Params: struct{ Project string }{},
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
		})
	})
}

// TestClientSpecsOnTwoCommandsMayShareAName checks that a flag name and an environment name need not be global for client commands.
func TestClientSpecsOnTwoCommandsMayShareAName(t *testing.T) {
	m := collect(t)
	first := struct{ Project string }{}
	second := struct{ Project string }{}
	acceptsClientSpec(t, m, ClientSpec{
		Params: &first,
		Items:  map[string]Item{"project": {Origins: OriginFlag | OriginEnv, FlagName: "project", EnvName: "MYAPP_PROJECT"}},
	})
	acceptsClientSpec(t, m, ClientSpec{
		Params: &second,
		Items:  map[string]Item{"project": {Origins: OriginFlag | OriginEnv, FlagName: "project", EnvName: "MYAPP_PROJECT"}},
	})
}

// TestAValidClientSpecificationAcceptsFlagsPositionsAndTheEnvironment checks that a well-formed declaration passes.
func TestAValidClientSpecificationAcceptsFlagsPositionsAndTheEnvironment(t *testing.T) {
	m := collect(t)
	params := struct {
		Project string
		Server  string
		Text    string
		Tags    []string
	}{}
	acceptsClientSpec(t, m, ClientSpec{
		Params: &params,
		Items: map[string]Item{
			"project": {Origins: OriginFlag, FlagName: "project", FlagShort: "p", Required: true},
			"server":  {Origins: OriginFlag | OriginEnv, FlagName: "server", EnvName: "MYAPP_SERVER"},
		},
		Args: []Arg{
			{Path: "text", Name: "TEXT", Required: true},
			{Path: "tags", Name: "TAG", Variadic: true},
		},
	})
}

// TestExecuteSurfacesAClientSpecificationDefect checks that the specification is judged during the static checks of a run.
func TestExecuteSurfacesAClientSpecificationDefect(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "task", "submit")
	params := struct{ Project string }{}
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginPrimary}},
	}, nil)

	err := executesWithoutPanicking(t, a)
	if !errors.Is(err, ErrInvalidSchema) {
		t.Fatalf("Execute returned %v, want the client specification's ErrInvalidSchema", err)
	}
	if !strings.Contains(err.Error(), "task submit") {
		t.Fatalf("the rejection reads %q, which does not name the client command", err)
	}
}

// TestExecuteSurfacesAClientEnvironmentConflict checks that a client environment name colliding with the manifest fails the run.
func TestExecuteSurfacesAClientEnvironmentConflict(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "task", "submit")
	params := struct{ Server string }{}
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"server": {Origins: OriginEnv, EnvName: "MYAPP_CACHE__ADDR"}},
	}, nil)

	err := executesWithoutPanicking(t, a)
	if !errors.Is(err, ErrConfigConflict) {
		t.Fatalf("Execute returned %v, want the client environment name's ErrConfigConflict", err)
	}
}

// TestAClientCommandRunsWithoutLoadingOrDriving checks that a client command skips the loader, the supplied reader and the drive.
func TestAClientCommandRunsWithoutLoadingOrDriving(t *testing.T) {
	run := &treeRun{}
	reg := treeRegistry(t, run, nil)
	t.Setenv("MYAPP_CONFIG", "nosuchscheme://nowhere")
	params := struct{ Project string }{}
	acted := false
	a, _, _ := treeApp(reg, "task", "submit")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
	}, func(context.Context, Invocation) error {
		acted = true
		return nil
	})

	if err := executesWithoutPanicking(t, a); err != nil {
		t.Fatalf("the client run failed: %v", err)
	}
	if !acted {
		t.Fatal("the client command's action did not run")
	}
	if len(run.steps) != 0 {
		t.Fatalf("%v ran under a client command", run.steps)
	}
	if _, err := reg.Resolve((*Reader)(nil)); !errors.Is(err, core.ErrMissingProvider) {
		t.Errorf("the reader is in the registry (%v), and a client command supplies nothing", err)
	}
}

// TestAClientCommandLayersCommandLineThenEnvironmentThenFieldValue checks the precedence of the three sources.
func TestAClientCommandLayersCommandLineThenEnvironmentThenFieldValue(t *testing.T) {
	type params struct {
		Project string
		Server  string
		Text    string
	}
	run := func(t *testing.T, env string, args ...string) params {
		t.Helper()
		reg := treeRegistry(t, &treeRun{}, nil)
		if env != "" {
			name, value, _ := strings.Cut(env, "=")
			t.Setenv(name, value)
		}
		got := params{}
		prototype := params{Project: "field-project", Server: "field-server"}
		a, _, _ := treeApp(reg, args...)
		a.Root().Sub("task").Sub("submit").Client(ClientSpec{
			Params: &prototype,
			Items: map[string]Item{
				"project": {Origins: OriginFlag, FlagName: "project"},
				"server":  {Origins: OriginFlag | OriginEnv, FlagName: "server", EnvName: "MYAPP_TASK_SERVER"},
			},
			Args: []Arg{{Path: "text", Name: "TEXT", Required: true}},
		}, func(_ context.Context, in Invocation) error { return in.Decode(&got) })
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("the client run failed: %v", err)
		}
		return got
	}

	if got := run(t, "", "task", "submit", "hello"); got != (params{Project: "field-project", Server: "field-server", Text: "hello"}) {
		t.Errorf("with nothing given the command read %+v, want the field values and the positional", got)
	}
	if got := run(t, "MYAPP_TASK_SERVER=env-server", "task", "submit", "hello"); got.Server != "env-server" {
		t.Errorf("the environment gave server %q, want it to beat the field value", got.Server)
	}
	if got := run(t, "MYAPP_TASK_SERVER=env-server", "task", "submit", "--server=flag-server", "--project=flag-project", "hello"); got.Server != "flag-server" || got.Project != "flag-project" {
		t.Errorf("the command line read %+v, want the flags to beat the environment and the field value", got)
	}
}

// TestAClientCommandReadsTheEnvironmentSnapshotTakenAtExecuteStart checks that a later change to the process environment does not reach Decode.
func TestAClientCommandReadsTheEnvironmentSnapshotTakenAtExecuteStart(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	t.Setenv("MYAPP_TASK_SERVER", "at-start")
	got := ""
	params := struct{ Server string }{}
	a, _, _ := treeApp(reg, "task", "submit")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"server": {Origins: OriginEnv, EnvName: "MYAPP_TASK_SERVER"}},
	}, func(_ context.Context, in Invocation) error {
		if err := os.Setenv("MYAPP_TASK_SERVER", "changed"); err != nil {
			return err
		}
		var read struct{ Server string }
		if err := in.Decode(&read); err != nil {
			return err
		}
		got = read.Server
		return nil
	})

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the client run failed: %v", err)
	}
	if got != "at-start" {
		t.Errorf("the command read %q, want the snapshot taken when Execute began", got)
	}
}

// TestAClientCommandRaisesMissingRequiredOnlyAtDecode checks that a missing value does not fail the run before the action reads it.
func TestAClientCommandRaisesMissingRequiredOnlyAtDecode(t *testing.T) {
	check := func(t *testing.T, spec ClientSpec, target any) {
		t.Helper()
		reg := treeRegistry(t, &treeRun{}, nil)
		ran := false
		a, _, _ := treeApp(reg, "task", "submit")
		a.Root().Sub("task").Sub("submit").Client(spec, func(_ context.Context, in Invocation) error {
			ran = true
			return in.Decode(target)
		})
		err := executesWithoutPanicking(t, a)
		if !ran {
			t.Fatal("the action did not run, so requiredness was judged before Decode")
		}
		if !errors.Is(err, ErrMissingRequired) {
			t.Fatalf("Decode returned %v, want ErrMissingRequired", err)
		}
	}

	t.Run("a flag", func(t *testing.T) {
		params := struct{ Project string }{}
		check(t, ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project", Required: true}},
		}, &struct{ Project string }{})
	})
	t.Run("an environment variable", func(t *testing.T) {
		params := struct{ Server string }{}
		check(t, ClientSpec{
			Params: &params,
			Items:  map[string]Item{"server": {Origins: OriginEnv, EnvName: "MYAPP_TASK_SERVER", Required: true}},
		}, &struct{ Server string }{})
	})
	t.Run("a positional", func(t *testing.T) {
		params := struct{ Text string }{}
		check(t, ClientSpec{
			Params: &params,
			Args:   []Arg{{Path: "text", Name: "TEXT", Required: true}},
		}, &struct{ Text string }{})
	})
}

// TestAClientCommandRejectsExtraPositionals checks that a positional the declaration does not name is a malformed command line.
func TestAClientCommandRejectsExtraPositionals(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	params := struct{ Text string }{}
	ran := false
	a, _, _ := treeApp(reg, "task", "submit", "one", "two")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Args:   []Arg{{Path: "text", Name: "TEXT"}},
	}, func(context.Context, Invocation) error {
		ran = true
		return nil
	})

	err := executesWithoutPanicking(t, a)
	if !errors.Is(err, ErrMalformedCommandLine) {
		t.Fatalf("two positionals where one is declared returned %v, want ErrMalformedCommandLine", err)
	}
	if ran {
		t.Error("the action ran although the command line did not fit it")
	}
}

// TestAClientCommandCollectsTheRestIntoAVariadic checks that a variadic positional takes every remaining word.
func TestAClientCommandCollectsTheRestIntoAVariadic(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	params := struct {
		Text string
		Tags []string
	}{}
	var got struct {
		Text string
		Tags []string
	}
	a, _, _ := treeApp(reg, "task", "submit", "hello", "a", "b", "c")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Args: []Arg{
			{Path: "text", Name: "TEXT", Required: true},
			{Path: "tags", Name: "TAG", Variadic: true},
		},
	}, func(_ context.Context, in Invocation) error { return in.Decode(&got) })

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the client run failed: %v", err)
	}
	if got.Text != "hello" || !slices.Equal(got.Tags, []string{"a", "b", "c"}) {
		t.Errorf("the command read %+v, want the first word and the rest in the variadic", got)
	}
}

// TestAClientCommandRejectsAFlagOfACommandAboveIt checks that an inherited flag is an unknown key with a client-specific message.
func TestAClientCommandRejectsAFlagOfACommandAboveIt(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		add  func(*App)
	}{
		{name: "the config locator", args: []string{"task", "submit", "--config=file:///etc/app.yaml"}},
		{
			name: "a module the command above takes in",
			args: []string{"task", "submit", "--cache-addr=x"},
			add:  func(a *App) { a.Root().Include("cache") },
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			reg := treeRegistry(t, &treeRun{}, nil)
			params := struct{ Project string }{}
			ran := false
			a, _, _ := treeApp(reg, c.args...)
			if c.add != nil {
				c.add(a)
			}
			a.Root().Sub("task").Sub("submit").Client(ClientSpec{
				Params: &params,
				Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
			}, func(context.Context, Invocation) error {
				ran = true
				return nil
			})

			err := executesWithoutPanicking(t, a)
			if !errors.Is(err, ErrUnknownKey) {
				t.Fatalf("an inherited flag returned %v, want ErrUnknownKey", err)
			}
			if !strings.Contains(err.Error(), "client command") {
				t.Errorf("the rejection reads %q, which is not about a client command", err)
			}
			if ran {
				t.Error("the action ran although the command line carried a flag it does not take")
			}
		})
	}
}

// TestAClientCommandsHelpShowsItsUsageAndRequiredMark checks the usage line, the required mark and the absence of inherited flags.
func TestAClientCommandsHelpShowsItsUsageAndRequiredMark(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	params := struct {
		Project string
		Text    string
		Tags    []string
	}{}
	a, stdout, _ := treeApp(reg, "help", "task", "submit")
	a.Root().Include("cache")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Short:  "submit a task",
		Long:   "Submit a task for execution.",
		Params: &params,
		Items: map[string]Item{"project": {
			Origins: OriginFlag, FlagName: "project", Description: "the project", Required: true,
		}},
		Args: []Arg{
			{Path: "text", Name: "TEXT", Required: true},
			{Path: "tags", Name: "TAG", Variadic: true},
		},
	}, nil)

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("asking for help returned %v", err)
	}
	help := stdout.String()
	if !strings.Contains(help, "Submit a task for execution.") {
		t.Errorf("the help reads\n%s\nand does not show Long", help)
	}
	if !strings.Contains(help, "app task submit TEXT TAG...") {
		t.Errorf("the help reads\n%s\nand carries no usage line with the positional placeholders", help)
	}
	if !strings.Contains(help, "(required)") {
		t.Errorf("the help reads\n%s\nand does not mark the required argument", help)
	}
	for _, hidden := range []string{"--config", "--cache-addr"} {
		if strings.Contains(help, hidden) {
			t.Errorf("the help reads\n%s\nand lists %s, which belongs to a command above", help, hidden)
		}
	}
}

// TestClientHelpFallsBackToShortWhenLongIsEmpty checks that the command's own help shows Short in its body when it declares no Long.
func TestClientHelpFallsBackToShortWhenLongIsEmpty(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	params := struct{ Project string }{}
	a, stdout, _ := treeApp(reg, "help", "task", "submit")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Short:  "submit a task",
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
	}, nil)

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("asking for help returned %v", err)
	}
	if help := stdout.String(); !strings.HasPrefix(help, "submit a task\n\n") {
		t.Errorf("the help reads\n%s\nand does not open with Short", help)
	}
}

// TestAClientCommandsActionErrorComesBackAsIs checks that the action's failure is neither classified nor wrapped.
func TestAClientCommandsActionErrorComesBackAsIs(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	params := struct{ Project string }{}
	boom := errors.New("the task service is unavailable")
	a, _, _ := treeApp(reg, "task", "submit")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
	}, func(context.Context, Invocation) error { return boom })

	err := executesWithoutPanicking(t, a)
	if !errors.Is(err, boom) {
		t.Fatalf("Execute returned %v, want the action's error itself", err)
	}
	for _, sentinel := range []error{ErrUnknownKey, ErrMalformedCommandLine, ErrMissingRequired, ErrConfigConflict, ErrInvalidSchema} {
		if errors.Is(err, sentinel) {
			t.Errorf("the action's error was classified as %v", sentinel)
		}
	}
}

// TestAManifestConflictStillFailsAClientRun checks that the static checks of the binary run before a client action.
func TestAManifestConflictStillFailsAClientRun(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	reg.Register(declaring("clone", Schema{Namespace: "cache", Mounts: []Mount{{Value: &treeAddr{}}}}))
	params := struct{ Project string }{}
	ran := false
	a, _, _ := treeApp(reg, "task", "submit")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
	}, func(context.Context, Invocation) error {
		ran = true
		return nil
	})

	if err := executesWithoutPanicking(t, a); !errors.Is(err, ErrConfigConflict) {
		t.Fatalf("a conflicting declaration let the run return %v, want ErrConfigConflict", err)
	}
	if ran {
		t.Error("the action ran although the binary's declarations conflict")
	}
}

// TestAClientEnvironmentNameIsNotReportedUnclaimed checks that a client name counts as claimed by a server command's diagnostic.
func TestAClientEnvironmentNameIsNotReportedUnclaimed(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	t.Setenv("MYAPP_TASK_SERVER", "set")
	t.Setenv("MYAPP_NOBODY_READS", "set")
	params := struct{ Server string }{}
	a, _, stderr := treeApp(reg, "version")
	a.Root().Sub("version").Do(core.StagePrepare, nil)
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"server": {Origins: OriginEnv, EnvName: "MYAPP_TASK_SERVER"}},
	}, nil)

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the server run failed: %v", err)
	}
	report := stderr.String()
	if strings.Contains(report, "MYAPP_TASK_SERVER") {
		t.Errorf("the diagnostics read\n%s\nand report a name a client command reads", report)
	}
	if !strings.Contains(report, "MYAPP_NOBODY_READS") {
		t.Errorf("the diagnostics read\n%s\nand miss a name nothing claims", report)
	}
}

// TestAClientCommandCanBeTheRoot checks that Client works on the root node.
func TestAClientCommandCanBeTheRoot(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	params := struct {
		Project string
		Text    string
	}{}
	var got struct {
		Project string
		Text    string
	}
	a, _, _ := treeApp(reg, "--project=p", "hello")
	a.Root().Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
		Args:   []Arg{{Path: "text", Name: "TEXT", Required: true}},
	}, func(_ context.Context, in Invocation) error { return in.Decode(&got) })

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the root client run failed: %v", err)
	}
	if got.Project != "p" || got.Text != "hello" {
		t.Errorf("the root client read %+v, want the flag and the positional", got)
	}
}

// TestInvocationDecodeLeavesUndeclaredFieldsAlone checks that a target may carry fields outside Params.
func TestInvocationDecodeLeavesUndeclaredFieldsAlone(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	params := struct{ Project string }{}
	got := struct {
		Project string
		Extra   string
	}{Extra: "keep"}
	a, _, _ := treeApp(reg, "task", "submit", "--project=p")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
	}, func(_ context.Context, in Invocation) error { return in.Decode(&got) })

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the client run failed: %v", err)
	}
	if got.Project != "p" {
		t.Errorf("the target read project %q, want the command line's value", got.Project)
	}
	if got.Extra != "keep" {
		t.Errorf("the target read extra %q, and a path the command does not declare leaves it alone", got.Extra)
	}
}

type levelCarrier struct{ Level string }

func levelModule() core.Module {
	return declaring("leveler", Schema{
		Namespace: "leveler",
		Mounts:    []Mount{{Value: &levelCarrier{}}},
		Items:     map[string]Item{"level": {Origins: OriginFlag, FlagName: "level", FlagShort: "l"}},
	})
}

// TestAClientCommandParsesOnlyItsOwnFlags checks that an ancestor's persistent flags never take part in parsing a client command line, and that the command's own short name may equal one of them.
func TestAClientCommandParsesOnlyItsOwnFlags(t *testing.T) {
	newApp := func(t *testing.T, args ...string) (*App, *strings.Builder) {
		t.Helper()
		reg := treeRegistry(t, &treeRun{}, nil)
		reg.Register(levelModule())
		a, stdout, _ := treeApp(reg, args...)
		a.Root().Include("leveler")
		return a, stdout
	}
	limitSpec := func(params *struct{ Limit int }) ClientSpec {
		return ClientSpec{
			Params: params,
			Items:  map[string]Item{"limit": {Origins: OriginFlag, FlagName: "limit", FlagShort: "l"}},
		}
	}

	t.Run("no arguments", func(t *testing.T) {
		a, _ := newApp(t, "task", "submit")
		ran := false
		params := struct{ Limit int }{}
		a.Root().Sub("task").Sub("submit").Client(limitSpec(&params), func(context.Context, Invocation) error {
			ran = true
			return nil
		})
		if err := executesWithoutPanicking(t, a); err != nil {
			t.Fatalf("the client run failed: %v", err)
		}
		if !ran {
			t.Fatal("the action did not run")
		}
	})

	for _, args := range [][]string{
		{"task", "submit", "--limit=3"},
		{"task", "submit", "-l", "3"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			a, _ := newApp(t, args...)
			params := struct{ Limit int }{}
			got := struct{ Limit int }{}
			a.Root().Sub("task").Sub("submit").Client(limitSpec(&params), func(_ context.Context, in Invocation) error {
				return in.Decode(&got)
			})
			if err := a.Execute(t.Context()); err != nil {
				t.Fatalf("the client run failed: %v", err)
			}
			if got.Limit != 3 {
				t.Errorf("the command read limit %d, want the value its own short name carried", got.Limit)
			}
		})
	}

	t.Run("its own --help", func(t *testing.T) {
		a, stdout := newApp(t, "task", "submit", "--help")
		params := struct{ Limit int }{}
		a.Root().Sub("task").Sub("submit").Client(limitSpec(&params), nil)
		if err := executesWithoutPanicking(t, a); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		if !strings.Contains(stdout.String(), "app task submit") {
			t.Errorf("the help reads\n%s\nand carries no usage line", stdout)
		}
	})

	t.Run("help task submit", func(t *testing.T) {
		a, stdout := newApp(t, "help", "task", "submit")
		params := struct{ Limit int }{}
		a.Root().Sub("task").Sub("submit").Client(limitSpec(&params), nil)
		if err := executesWithoutPanicking(t, a); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		if !strings.Contains(stdout.String(), "app task submit") {
			t.Errorf("the help reads\n%s\nand carries no usage line", stdout)
		}
	})

	for _, arg := range []string{"--level=x", "--level", "--config", "--config=x", "--nosuch"} {
		t.Run(arg, func(t *testing.T) {
			a, _ := newApp(t, "task", "submit", arg)
			params := struct{ Limit int }{}
			ran := false
			a.Root().Sub("task").Sub("submit").Client(limitSpec(&params), func(context.Context, Invocation) error {
				ran = true
				return nil
			})
			err := executesWithoutPanicking(t, a)
			if !errors.Is(err, ErrUnknownKey) {
				t.Fatalf("%s returned %v, want ErrUnknownKey", arg, err)
			}
			if !strings.Contains(err.Error(), "client command") {
				t.Errorf("the rejection reads %q, which is not about a client command", err)
			}
			if ran {
				t.Error("the action ran although the command line carried an argument it does not take")
			}
		})
	}
}

// TestAClientCommandsCompletionOffersItsOwnFlags checks that completion offers a client command's own flags and none inherited from a command above it.
func TestAClientCommandsCompletionOffersItsOwnFlags(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	reg.Register(levelModule())
	params := struct{ Limit int }{}
	a, stdout, _ := treeApp(reg, "__complete", "task", "submit", "--")
	a.Root().Include("leveler")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"limit": {Origins: OriginFlag, FlagName: "limit"}},
	}, nil)

	if err := executesWithoutPanicking(t, a); err != nil {
		t.Fatalf("completion returned %v", err)
	}
	offered := completionNames(stdout.String())
	for _, want := range []string{"--limit", "--help"} {
		if !slices.Contains(offered, want) {
			t.Errorf("completion offered %v, want it to offer %s", offered, want)
		}
	}
	for _, unwanted := range []string{"--config", "--level"} {
		if slices.Contains(offered, unwanted) {
			t.Errorf("completion offered %v, want it to leave out %s, which the command rejects", offered, unwanted)
		}
	}
}

// completionNames reads the candidate names out of a __complete run's output, which writes one name and its description per line, then a directive line.
func completionNames(out string) []string {
	names := []string{}
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		name, _, _ := strings.Cut(line, "\t")
		names = append(names, name)
	}
	return names
}

type storeCarrier struct{ Level string }

// TestAClientCommandsShortAppearsInTheParentsList checks that the parent lists the client command by its Short.
func TestAClientCommandsShortAppearsInTheParentsList(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	params := struct{ Project string }{}
	a, stdout, _ := treeApp(reg, "task", "--help")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Short:  "submit a task",
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
	}, nil)

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("asking for the parent's help returned %v", err)
	}
	if !strings.Contains(stdout.String(), "submit a task") {
		t.Errorf("the parent's help reads\n%s\nand does not list the client command by its Short", stdout)
	}
}

// TestAClientEnvironmentNameDoesNotHideADerivedPathDiagnostic checks that a client name exempts its variable only from the unclaimed report, not from the report naming a path whose origins exclude the environment.
func TestAClientEnvironmentNameDoesNotHideADerivedPathDiagnostic(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	reg.Register(declaring("store", Schema{
		Namespace: "store",
		Mounts:    []Mount{{Value: &storeCarrier{}}},
		Items:     map[string]Item{"level": {Origins: OriginPrimary}},
	}))
	t.Setenv("MYAPP_STORE__LEVEL", "debug")
	params := struct{ Server string }{}
	a, _, stderr := treeApp(reg, "version")
	a.Root().Sub("version").Do(core.StagePrepare, nil)
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"server": {Origins: OriginEnv, EnvName: "MYAPP_STORE__LEVEL"}},
	}, nil)

	if err := executesWithoutPanicking(t, a); err != nil {
		t.Fatalf("the server run failed: %v", err)
	}
	report := stderr.String()
	if !strings.Contains(report, "store.level") {
		t.Errorf("the diagnostics read\n%s\nand do not name the path whose derived variable is set", report)
	}
	if !strings.Contains(report, "only accepts the primary config source") {
		t.Errorf("the diagnostics read\n%s\nand do not say which sources the path accepts", report)
	}
}

// TestARootClientCommandRejectsTheConfigArgument checks that a client root gets no reserved argument either.
func TestARootClientCommandRejectsTheConfigArgument(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	params := struct{ Project string }{}
	ran := false
	a, _, _ := treeApp(reg, "--config=file:///etc/app.yaml")
	a.Root().Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
	}, func(context.Context, Invocation) error {
		ran = true
		return nil
	})

	err := executesWithoutPanicking(t, a)
	if !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("a root client given --config returned %v, want ErrUnknownKey", err)
	}
	if !strings.Contains(err.Error(), "client command") {
		t.Errorf("the rejection reads %q, which is not about a client command", err)
	}
	if ran {
		t.Error("the action ran although the root client does not take --config")
	}
}

// TestAClientCommandRaisesMissingRequiredForAnEmptyVariadic checks that a required variadic given no word is missing.
func TestAClientCommandRaisesMissingRequiredForAnEmptyVariadic(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	params := struct{ Tags []string }{}
	ran := false
	a, _, _ := treeApp(reg, "task", "submit")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Args:   []Arg{{Path: "tags", Name: "TAG", Required: true, Variadic: true}},
	}, func(_ context.Context, in Invocation) error {
		ran = true
		return in.Decode(&struct{ Tags []string }{})
	})

	err := executesWithoutPanicking(t, a)
	if !ran {
		t.Fatal("the action did not run, so requiredness was judged before Decode")
	}
	if !errors.Is(err, ErrMissingRequired) {
		t.Fatalf("an empty required variadic returned %v, want ErrMissingRequired", err)
	}
}

// TestClientCommandsMayShareAnEnvironmentNameThroughExecute checks that the full run accepts two client commands reading one variable.
func TestClientCommandsMayShareAnEnvironmentNameThroughExecute(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	ran := 0
	a, _, _ := treeApp(reg, "task", "submit")
	task := a.Root().Sub("task")
	first := struct{ Server string }{}
	task.Sub("submit").Client(ClientSpec{
		Params: &first,
		Items:  map[string]Item{"server": {Origins: OriginEnv, EnvName: "MYAPP_TASK_SERVER"}},
	}, func(context.Context, Invocation) error {
		ran++
		return nil
	})
	second := struct{ Server string }{}
	task.Sub("sync").Client(ClientSpec{
		Params: &second,
		Items:  map[string]Item{"server": {Origins: OriginEnv, EnvName: "MYAPP_TASK_SERVER"}},
	}, nil)

	if err := executesWithoutPanicking(t, a); err != nil {
		t.Fatalf("two client commands sharing an environment name failed the run: %v", err)
	}
	if ran != 1 {
		t.Errorf("the selected action ran %d time(s), want once", ran)
	}
}

// TestClientHelpMarksAnOptionalPositional checks that an optional positional is written between brackets in the usage line.
func TestClientHelpMarksAnOptionalPositional(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	params := struct{ Text string }{}
	a, stdout, _ := treeApp(reg, "help", "task", "submit")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Args:   []Arg{{Path: "text", Name: "NAME"}},
	}, nil)

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("asking for help returned %v", err)
	}
	if !strings.Contains(stdout.String(), "[NAME]") {
		t.Errorf("the help reads\n%s\nand does not bracket the optional positional", stdout)
	}
}

// TestAClientCommandReportsAnEnvironmentValueThatDoesNotConvert checks that Decode classifies a failed environment conversion.
func TestAClientCommandReportsAnEnvironmentValueThatDoesNotConvert(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	t.Setenv("MYAPP_TASK_COUNT", "many")
	params := struct{ Count int }{}
	a, _, _ := treeApp(reg, "task", "submit")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"count": {Origins: OriginEnv, EnvName: "MYAPP_TASK_COUNT"}},
	}, func(_ context.Context, in Invocation) error {
		return in.Decode(&struct{ Count int }{})
	})

	err := executesWithoutPanicking(t, a)
	if !errors.Is(err, ErrTypeMismatch) {
		t.Fatalf("an environment value that does not convert returned %v, want ErrTypeMismatch", err)
	}
}

func executeClientFailure(t *testing.T, env map[string]string, args []string, nested bool, spec ClientSpec, target any) (bool, error) {
	t.Helper()
	reg := treeRegistry(t, &treeRun{}, nil)
	for name, value := range env {
		t.Setenv(name, value)
	}
	a, _, _ := treeApp(reg, args...)
	ran := false
	action := func(_ context.Context, in Invocation) error {
		ran = true
		if target == nil {
			return nil
		}
		return in.Decode(target)
	}
	if nested {
		a.Root().Sub("task").Sub("submit").Client(spec, action)
	} else {
		a.Root().Client(spec, action)
	}
	return ran, executesWithoutPanicking(t, a)
}

func requireClientKeyError(t *testing.T, err error, want KeyError) *KeyError {
	t.Helper()
	var ke *KeyError
	if !errors.As(err, &ke) {
		t.Fatalf("the error %v is not a *KeyError", err)
	}
	if ke.Path != want.Path || ke.Layer != want.Layer || ke.Expected != want.Expected ||
		ke.Value != want.Value || ke.Redacted != want.Redacted || ke.Spelled != nil {
		t.Fatalf("KeyError = %+v, want Path=%q Layer=%d Expected=%q Value=%q Redacted=%v Spelled=nil",
			*ke, want.Path, want.Layer, want.Expected, want.Value, want.Redacted)
	}
	if ke.Error() != err.Error() {
		t.Fatalf("KeyError.Error() = %q, want the returned text %q", ke.Error(), err.Error())
	}
	if ke.Err == nil {
		t.Fatal("KeyError.Err is nil")
	}
	return ke
}

func boolFlagSpec(params *struct{ Flag bool }, sensitive bool) ClientSpec {
	item := Item{Origins: OriginFlag, FlagName: "flag"}
	if sensitive {
		item.Sensitive = true
		item.Description = "a secret flag"
	}
	return ClientSpec{Params: params, Items: map[string]Item{"flag": item}}
}

// TestClientCommandSensitiveFlagDoesNotRepeatTheValue checks that a refused value of a sensitive client flag stays out of the error and its KeyError.
func TestClientCommandSensitiveFlagDoesNotRepeatTheValue(t *testing.T) {
	const secret = "maybe-secret"
	for _, c := range []struct {
		name        string
		nested      bool
		args        []string
		commandPath string
	}{
		{name: "nested under a group", nested: true, args: []string{"task", "submit", "--flag=" + secret}, commandPath: "app task submit"},
		{name: "client command root", args: []string{"--flag=" + secret}, commandPath: "app"},
	} {
		t.Run(c.name, func(t *testing.T) {
			params := struct{ Flag bool }{}
			ran, err := executeClientFailure(t, nil, c.args, c.nested, boolFlagSpec(&params, true), nil)
			if ran {
				t.Error("the action ran although the flag value was refused")
			}
			if err == nil {
				t.Fatal("Execute returned nil")
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("the error repeats the sensitive value: %v", err)
			}
			if !errors.Is(err, ErrTypeMismatch) {
				t.Fatalf("the error %v is not ErrTypeMismatch", err)
			}
			requireClientKeyError(t, err, KeyError{Path: "flag", Layer: LayerCommandLine, Expected: "bool", Redacted: true})
			for _, want := range []string{c.commandPath, "--flag", `"flag"`, "not repeated here, since the item is sensitive"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error %q does not mention %q", err, want)
				}
			}
		})
	}
}

// TestClientCommandLineFailuresCarryKeyError checks the structured fields of an unknown flag and a refused flag value on both client parse paths.
func TestClientCommandLineFailuresCarryKeyError(t *testing.T) {
	t.Run("unknown flag", func(t *testing.T) {
		for _, c := range []struct {
			name        string
			nested      bool
			args        []string
			commandPath string
		}{
			{name: "nested under a group", nested: true, args: []string{"task", "submit", "--nosuch"}, commandPath: "app task submit"},
			{name: "client command root", args: []string{"--nosuch"}, commandPath: "app"},
		} {
			t.Run(c.name, func(t *testing.T) {
				params := struct{ Flag bool }{}
				ran, err := executeClientFailure(t, nil, c.args, c.nested, boolFlagSpec(&params, false), nil)
				if ran {
					t.Error("the action ran although the command line carried an undeclared flag")
				}
				if !errors.Is(err, ErrUnknownKey) {
					t.Fatalf("the error %v is not ErrUnknownKey", err)
				}
				requireClientKeyError(t, err, KeyError{Layer: LayerCommandLine})
				want := fmt.Sprintf("config: source gave a key it does not accept: client command %q has no argument --nosuch. "+
					"It runs no module and loads no configuration, so it accepts only the arguments it declares, and none from a command above it", c.commandPath)
				if err.Error() != want {
					t.Fatalf("the error reads %q, want %q", err, want)
				}
			})
		}
	})

	t.Run("invalid value", func(t *testing.T) {
		const wantText = `config: value does not convert to the type of the field: invalid argument "maybe" for "--flag" flag: "maybe" is not a boolean: write true or false`
		for _, c := range []struct {
			name   string
			nested bool
			args   []string
		}{
			{name: "nested under a group", nested: true, args: []string{"task", "submit", "--flag=maybe"}},
			{name: "client command root", args: []string{"--flag=maybe"}},
		} {
			t.Run(c.name, func(t *testing.T) {
				params := struct{ Flag bool }{}
				ran, err := executeClientFailure(t, nil, c.args, c.nested, boolFlagSpec(&params, false), nil)
				if ran {
					t.Error("the action ran although the flag value was refused")
				}
				if !errors.Is(err, ErrTypeMismatch) {
					t.Fatalf("the error %v is not ErrTypeMismatch", err)
				}
				requireClientKeyError(t, err, KeyError{Path: "flag", Layer: LayerCommandLine, Expected: "bool", Value: "maybe"})
				if err.Error() != wantText {
					t.Fatalf("the error reads %q, want %q", err, wantText)
				}
				var bad *pflag.InvalidValueError
				if !errors.As(err, &bad) {
					t.Errorf("the error %v no longer reaches the pflag value error", err)
				}
			})
		}
	})
}

// TestInvocationDecodeFailuresCarryKeyError checks the structured fields of client Decode failures from each source and both parse paths.
func TestInvocationDecodeFailuresCarryKeyError(t *testing.T) {
	const missingRequiredText = `config: required input item has no value: %q is required and the command line, the positional arguments and the environment gave it no value. The field value in the carrier struct does not count`
	const conversionText = `config: value does not convert to the type of the field: "count" takes int, and "many" is not a whole number`
	check := func(t *testing.T, env map[string]string, args []string, nested bool, spec ClientSpec, target any, class error, want KeyError, wantText string) error {
		t.Helper()
		ran, err := executeClientFailure(t, env, args, nested, spec, target)
		if !ran {
			t.Fatal("the action did not run, so the failure came before Decode")
		}
		if !errors.Is(err, class) {
			t.Fatalf("Decode returned %v, want %v", err, class)
		}
		requireClientKeyError(t, err, want)
		if err.Error() != wantText {
			t.Fatalf("Decode returned %q, want %q", err, wantText)
		}
		return err
	}

	t.Run("missing required positional", func(t *testing.T) {
		textParams := struct{ Text string }{}
		spec := ClientSpec{Params: &textParams, Args: []Arg{{Path: "text", Name: "TEXT", Required: true}}}
		for _, c := range []struct {
			name   string
			nested bool
			args   []string
		}{
			{name: "nested under a group", nested: true, args: []string{"task", "submit"}},
			{name: "client command root"},
		} {
			t.Run(c.name, func(t *testing.T) {
				check(t, nil, c.args, c.nested, spec, &struct{ Text string }{}, ErrMissingRequired,
					KeyError{Path: "text", Expected: "string"}, fmt.Sprintf(missingRequiredText, "text"))
			})
		}
	})

	t.Run("missing required flag", func(t *testing.T) {
		params := struct{ Project string }{}
		spec := ClientSpec{Params: &params, Items: map[string]Item{"project": {Origins: OriginFlag, FlagName: "project", Required: true}}}
		check(t, nil, []string{"task", "submit"}, true, spec, &struct{ Project string }{}, ErrMissingRequired,
			KeyError{Path: "project", Expected: "string"}, fmt.Sprintf(missingRequiredText, "project"))
	})

	t.Run("sensitive missing required flag", func(t *testing.T) {
		params := struct{ Token string }{}
		spec := ClientSpec{Params: &params, Items: map[string]Item{"token": {
			Origins: OriginFlag, FlagName: "token", Required: true, Sensitive: true, Description: "a secret token",
		}}}
		check(t, nil, []string{"task", "submit"}, true, spec, &struct{ Token string }{}, ErrMissingRequired,
			KeyError{Path: "token", Expected: "string", Redacted: true}, fmt.Sprintf(missingRequiredText, "token"))
	})

	t.Run("missing required environment", func(t *testing.T) {
		params := struct{ Server string }{}
		spec := ClientSpec{Params: &params, Items: map[string]Item{"server": {Origins: OriginEnv, EnvName: "MYAPP_TASK_SERVER", Required: true}}}
		check(t, nil, []string{"task", "submit"}, true, spec, &struct{ Server string }{}, ErrMissingRequired,
			KeyError{Path: "server", Expected: "string"}, fmt.Sprintf(missingRequiredText, "server"))
	})

	t.Run("positional conversion", func(t *testing.T) {
		params := struct{ Count int }{}
		spec := ClientSpec{Params: &params, Args: []Arg{{Path: "count", Name: "COUNT"}}}
		for _, c := range []struct {
			name   string
			nested bool
			args   []string
		}{
			{name: "nested under a group", nested: true, args: []string{"task", "submit", "many"}},
			{name: "client command root", args: []string{"many"}},
		} {
			t.Run(c.name, func(t *testing.T) {
				check(t, nil, c.args, c.nested, spec, &struct{ Count int }{}, ErrTypeMismatch,
					KeyError{Path: "count", Layer: LayerCommandLine, Expected: "int", Value: "many"}, conversionText)
			})
		}
	})

	t.Run("flag conversion", func(t *testing.T) {
		params := struct{ Count int }{}
		spec := ClientSpec{Params: &params, Items: map[string]Item{"count": {Origins: OriginFlag, FlagName: "count"}}}
		for _, c := range []struct {
			name   string
			nested bool
			args   []string
		}{
			{name: "nested under a group", nested: true, args: []string{"task", "submit", "--count=many"}},
			{name: "client command root", args: []string{"--count=many"}},
		} {
			t.Run(c.name, func(t *testing.T) {
				check(t, nil, c.args, c.nested, spec, &struct{ Count int }{}, ErrTypeMismatch,
					KeyError{Path: "count", Layer: LayerCommandLine, Expected: "int", Value: "many"}, conversionText)
			})
		}
	})

	t.Run("environment conversion", func(t *testing.T) {
		params := struct{ Count int }{}
		spec := ClientSpec{Params: &params, Items: map[string]Item{"count": {Origins: OriginEnv, EnvName: "MYAPP_TASK_COUNT"}}}
		check(t, map[string]string{"MYAPP_TASK_COUNT": "many"}, []string{"task", "submit"}, true,
			spec, &struct{ Count int }{}, ErrTypeMismatch,
			KeyError{Path: "count", Layer: LayerEnvironment, Expected: "int", Value: "many"}, conversionText)
	})

	t.Run("sensitive environment conversion", func(t *testing.T) {
		params := struct{ Count int }{}
		spec := ClientSpec{Params: &params, Items: map[string]Item{"count": {
			Origins: OriginEnv, EnvName: "MYAPP_TASK_COUNT", Sensitive: true, Description: "a secret count",
		}}}
		err := check(t, map[string]string{"MYAPP_TASK_COUNT": "maybe-secret"}, []string{"task", "submit"}, true,
			spec, &struct{ Count int }{}, ErrTypeMismatch,
			KeyError{Path: "count", Layer: LayerEnvironment, Expected: "int", Redacted: true},
			`config: value does not convert to the type of the field: "count" takes int, and the value given does not convert to it. The value is not repeated here, since the item is sensitive`)
		if strings.Contains(err.Error(), "maybe-secret") {
			t.Errorf("the error repeats the sensitive value: %v", err)
		}
	})

	t.Run("environment container", func(t *testing.T) {
		params := struct{ Labels map[string]string }{}
		spec := ClientSpec{Params: &params, Items: map[string]Item{"labels": {Origins: OriginEnv, EnvName: "MYAPP_TASK_LABELS"}}}
		check(t, map[string]string{"MYAPP_TASK_LABELS": "{oops"}, []string{"task", "submit"}, true,
			spec, &struct{ Labels map[string]string }{}, ErrTypeMismatch,
			KeyError{Path: "labels", Layer: LayerEnvironment, Expected: "map[string]string", Value: "{oops"},
			`environment variable MYAPP_TASK_LABELS gives the value of "labels": config: value does not convert to the type of the field: the value is not a JSON container: invalid character 'o' looking for beginning of value`)
	})

	t.Run("sensitive environment container", func(t *testing.T) {
		params := struct{ Labels map[string]string }{}
		spec := ClientSpec{Params: &params, Items: map[string]Item{"labels": {
			Origins: OriginEnv, EnvName: "MYAPP_TASK_LABELS", Sensitive: true, Description: "secret labels",
		}}}
		err := check(t, map[string]string{"MYAPP_TASK_LABELS": "{maybe-secret"}, []string{"task", "submit"}, true,
			spec, &struct{ Labels map[string]string }{}, ErrTypeMismatch,
			KeyError{Path: "labels", Layer: LayerEnvironment, Expected: "map[string]string", Redacted: true},
			`config: value does not convert to the type of the field: environment variable MYAPP_TASK_LABELS gives the value of "labels", and it does not decode to map[string]string. The value is not repeated here, since the item is sensitive`)
		if strings.Contains(err.Error(), "maybe-secret") {
			t.Errorf("the error repeats the sensitive value: %v", err)
		}
	})
}

// TestClientInvocationDecodeContainerGivenNonTextCarriesKeyError checks the leaf's container-not-text failure.
func TestClientInvocationDecodeContainerGivenNonTextCarriesKeyError(t *testing.T) {
	plan := &clientPlan{
		byPath: map[string]*manifestItem{
			"labels": {path: "labels", kind: kindContainer, typ: reflect.TypeFor[map[string]string]()},
		},
		argAt: map[string]int{"labels": 0},
		spec:  ClientSpec{Args: []Arg{{Path: "labels", Name: "LABELS", Variadic: true}}},
	}
	in := &invocation{plan: plan, args: []string{"a", "b"}}
	err := in.Decode(&struct{ Labels map[string]string }{})
	if !errors.Is(err, ErrTypeMismatch) {
		t.Fatalf("Decode returned %v, want ErrTypeMismatch", err)
	}
	requireClientKeyError(t, err, KeyError{Path: "labels", Layer: LayerCommandLine, Expected: "map[string]string"})
	const want = `config: value does not convert to the type of the field: "labels" takes a container, and only an environment variable can give it a value`
	if err.Error() != want {
		t.Fatalf("Decode returned %q, want %q", err, want)
	}
}

// TestAClientCommandReadsAContainerLeafFromTheEnvironment checks that a container leaf takes the environment's JSON value.
func TestAClientCommandReadsAContainerLeafFromTheEnvironment(t *testing.T) {
	reg := treeRegistry(t, &treeRun{}, nil)
	t.Setenv("MYAPP_TASK_LABELS", `{"team":"core"}`)
	params := struct{ Labels map[string]string }{}
	var got struct{ Labels map[string]string }
	a, _, _ := treeApp(reg, "task", "submit")
	a.Root().Sub("task").Sub("submit").Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"labels": {Origins: OriginEnv, EnvName: "MYAPP_TASK_LABELS"}},
	}, func(_ context.Context, in Invocation) error {
		return in.Decode(&got)
	})

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the client run failed: %v", err)
	}
	if got.Labels["team"] != "core" {
		t.Errorf("the container reads %v, want the environment's JSON value", got.Labels)
	}
}
