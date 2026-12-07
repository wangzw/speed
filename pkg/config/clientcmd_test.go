package config

import (
	"errors"
	"strings"
	"testing"
)

func validateClientSpec(t *testing.T, m *manifest, spec ClientSpec) error {
	t.Helper()
	c := &Command{use: "app"}
	c.Client(spec, nil)
	return validateClient(m, c)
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
