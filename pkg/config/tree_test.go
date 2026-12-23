package config

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/vislake/speed/pkg/core"
)

type treeSink interface{ drain() }

type treeProduct struct{ name string }

func (treeProduct) drain() {}

type treeAddr struct{ Addr string }

type treeRun struct{ steps []string }

func (r *treeRun) note(step string) { r.steps = append(r.steps, step) }

func (r *treeRun) at(stage string) []string {
	names := []string{}
	for _, step := range r.steps {
		if name, ok := strings.CutSuffix(step, ":"+stage); ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func treeModule(run *treeRun, name string, shape core.Module) core.Module {
	defaults := &treeAddr{Addr: name + ":default"}
	m := shape
	m.Name = name
	m.Resources = append(m.Resources, Schema{
		Namespace: name,
		Mounts:    []Mount{{Value: defaults}},
		Items: map[string]Item{
			"addr": {Origins: OriginPrimary | OriginEnv | OriginFlag, FlagName: name + "-addr"},
		},
	})
	m.Prepare = func(context.Context, *core.Registry) (core.Enablement, error) {
		run.note(name + ":prepare")
		return core.Enablement{State: core.StateEnabled}, nil
	}
	m.New = func(context.Context, *core.Registry) (any, error) {
		run.note(name + ":new")
		return treeProduct{name: name}, nil
	}
	return m
}

func treeRegistry(t *testing.T, run *treeRun, content map[string]any) *core.Registry {
	t.Helper()
	reg := core.New()
	reg.Register(Module())
	reg.Register(identifying("host", HostIdentity{Prefix: "MYAPP"}))
	reg.Register(providing("source", fakeSource{scheme: "file", data: []byte("x"), format: "yaml"}))
	reg.Register(providing("format", fakeFormat{name: "yaml", content: content}))
	reg.Register(treeModule(run, "logging", core.Module{
		Provides: []core.Provision{{Token: (*treeSink)(nil)}},
	}))
	reg.Register(treeModule(run, "greeter", core.Module{
		Requires: []core.Requirement{{Token: (*treeSink)(nil)}},
	}))
	reg.Register(treeModule(run, "cache", core.Module{}))
	return reg
}

func treeApp(reg *core.Registry, args ...string) (*App, *strings.Builder, *strings.Builder) {
	stdout, stderr := &strings.Builder{}, &strings.Builder{}
	a := NewApp(reg).WithArgs(args...).WithStreams(stdout, stderr)
	a.root.use = "app"
	return a, stdout, stderr
}

func (p *plan) selected(args []string) *planNode {
	found, _, _ := p.root.cmd.Find(args)
	if node, ok := p.byCommand[found]; ok {
		return node
	}
	return p.root
}

func planOf(t *testing.T, a *App) *plan {
	t.Helper()
	l, err := newLoader(a.reg, a.stderr)
	if err != nil {
		t.Fatalf("collecting the declarations failed: %v", err)
	}
	p, err := a.compile(l)
	if err != nil {
		t.Fatalf("assembling the tree failed: %v", err)
	}
	return p
}

func compileFails(t *testing.T, a *App) error {
	t.Helper()
	l, err := newLoader(a.reg, a.stderr)
	if err != nil {
		t.Fatalf("collecting the declarations failed: %v", err)
	}
	p, err := a.compile(l)
	if err == nil {
		t.Fatalf("assembling the tree produced %d commands, want a refusal", len(p.byCommand))
	}
	return err
}

// TestParticipantsAccumulateDownThePath checks that participants accumulate down the path.
func TestParticipantsAccumulateDownThePath(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil))
	a.Root().Include("cache")
	serve := a.Root().Sub("serve")
	serve.Include("logging")
	serve.Do(core.StagePrepare, nil)

	p := planOf(t, a)
	if got := p.root.participants; !slices.Equal(got, []string{"cache"}) {
		t.Fatalf("the root assembles %v, want what the root takes in", got)
	}
	if got := p.selected([]string{"serve"}).participants; !slices.Equal(got, []string{"cache", "logging"}) {
		t.Fatalf("serve assembles %v, want both levels of its path", got)
	}
}

// TestParticipantsExpandTheDependencyClosure checks that participants expand the dependency closure.
func TestParticipantsExpandTheDependencyClosure(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil))
	greet := a.Root().Sub("greet")
	greet.Include("greeter")
	greet.Do(core.StageNew, nil)

	got := planOf(t, a).selected([]string{"greet"}).participants
	if !slices.Equal(got, []string{"greeter", "logging"}) {
		t.Fatalf("greet assembles %v, want the provider of what greeter requires as well", got)
	}
}

// TestIncludeAllTakesInEveryAvailableModule checks that include all takes in every available module.
func TestIncludeAllTakesInEveryAvailableModule(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil))
	all := a.Root().Sub("all")
	all.IncludeAll()
	all.Do(core.StagePrepare, nil)

	got := planOf(t, a).selected([]string{"all"}).participants
	want := []string{"cache", "config", "format", "greeter", "host", "logging", "source"}
	if !slices.Equal(got, want) {
		t.Fatalf("the command assembles %v, want every registered module %v", got, want)
	}
}

// TestModuleTakenInByTwoLevelsAppearsOnce checks that module taken in by two levels appears once.
func TestModuleTakenInByTwoLevelsAppearsOnce(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil))
	a.Root().Include("cache")
	serve := a.Root().Sub("serve")
	serve.Include("cache")
	serve.Do(core.StagePrepare, nil)

	if got := planOf(t, a).selected([]string{"serve"}).participants; !slices.Equal(got, []string{"cache"}) {
		t.Fatalf("serve assembles %v, want the module once", got)
	}
}

// TestCommandTakingNothingInHasAnEmptyParticipatingSet checks that command taking nothing in has an empty participating set.
func TestCommandTakingNothingInHasAnEmptyParticipatingSet(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil))
	version := a.Root().Sub("version")
	version.Do(core.StagePrepare, nil)

	got := planOf(t, a).selected([]string{"version"}).participants
	if got == nil {
		t.Fatal("the command assembles nil, which a drive reads as every module")
	}
	if len(got) != 0 {
		t.Fatalf("the command assembles %v, want nothing", got)
	}
}

// TestIncludeOfAnUnregisteredModuleNamesTheCommand checks that include of an unregistered module names the command.
func TestIncludeOfAnUnregisteredModuleNamesTheCommand(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil))
	serve := a.Root().Sub("serve")
	serve.Include("telemetry")
	serve.Do(core.StagePrepare, nil)

	err := compileFails(t, a)
	if !errors.Is(err, core.ErrUnknownParticipant) {
		t.Fatalf("a module nothing registered returned %v, want ErrUnknownParticipant", err)
	}
	if !strings.Contains(err.Error(), "app serve") {
		t.Fatalf("the failure reads %q, which does not name the command that wrote it", err)
	}
	if !strings.Contains(err.Error(), "telemetry") {
		t.Fatalf("the failure reads %q, which does not name the module", err)
	}
}

// TestLeafWithoutDoIsRefused checks that leaf without do is refused.
func TestLeafWithoutDoIsRefused(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil))
	a.Root().Sub("serve").Include("cache")

	err := compileFails(t, a)
	if !strings.Contains(err.Error(), "app serve") {
		t.Fatalf("the failure reads %q, which does not name the command missing its Do", err)
	}
}

// TestCommandWithSubcommandsNeedsNoDo checks that command with subcommands needs no do.
func TestCommandWithSubcommandsNeedsNoDo(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil))
	cluster := a.Root().Sub("cluster")
	cluster.Sub("add").Do(core.StagePrepare, nil)

	if got := planOf(t, a).selected([]string{"cluster"}).decl.path(); got != "app cluster" {
		t.Fatalf("the grouping command assembled as %q", got)
	}
}

// TestAllNodesWalksEveryCommandShallowestFirst checks that all nodes walks every command shallowest first.
func TestAllNodesWalksEveryCommandShallowestFirst(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil))
	a.Root().Sub("cluster").Sub("add").Do(core.StagePrepare, nil)
	a.Root().Sub("serve").Do(core.StagePrepare, nil)
	p := planOf(t, a)

	var walk []string
	for _, node := range p.allNodes() {
		walk = append(walk, node.decl.path())
	}
	want := []string{"app", "app cluster", "app serve", "app cluster add"}
	if !slices.Equal(walk, want) {
		t.Fatalf("the commands are walked as %v, want %v", walk, want)
	}
}

// TestALevelRegistersWhatTheLevelsAboveItDoNot checks that a level registers what the levels above it do not.
func TestALevelRegistersWhatTheLevelsAboveItDoNot(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil))
	a.Root().Include("cache")
	cluster := a.Root().Sub("cluster")
	cluster.Include("greeter")
	cluster.Sub("add").Do(core.StagePrepare, nil)
	p := planOf(t, a)

	by := map[string][]string{}
	for _, node := range p.allNodes() {
		by[node.decl.path()] = node.added()
	}
	if got := by["app"]; !slices.Equal(got, []string{"cache"}) {
		t.Errorf("the root registers %v, want the module it takes in", got)
	}
	if got := by["app cluster"]; !slices.Equal(got, []string{"greeter", "logging"}) {
		t.Errorf("cluster registers %v, want what it adds to the root", got)
	}
	if got := by["app cluster add"]; len(got) != 0 {
		t.Errorf("add registers %v, want nothing: it adds no module of its own", got)
	}
}

// TestTheLocatorVariableIsReadFromTheProcessEnvironment checks that the locator variable is read from the process environment.
func TestTheLocatorVariableIsReadFromTheProcessEnvironment(t *testing.T) {
	t.Setenv("MYAPP_CONFIG", "file:///app.yaml")
	content := map[string]any{"cache": map[string]any{"addr": "from-file:1"}}
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, content), "serve")
	serve := a.Root().Sub("serve")
	serve.Include("cache")
	serve.Do(core.StagePrepare, func(_ context.Context, reg *core.Registry) error {
		if got := decodeAddr(t, readerFrom(t, reg), "cache"); got != "from-file:1" {
			t.Errorf("cache.addr reads %q, want the file the variable pointed at", got)
		}
		return nil
	})

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("the run failed: %v", err)
	}
}

// TestAClientNodeTakesNoModuleAndStaysOutOfTheLayers checks that a client command holds no participant and is not walked for flag binding.
func TestAClientNodeTakesNoModuleAndStaysOutOfTheLayers(t *testing.T) {
	a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil))
	a.Root().Include("cache")
	params := struct{ Project string }{}
	submit := a.Root().Sub("task").Sub("submit")
	submit.Client(ClientSpec{
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
	}, nil)

	p := planOf(t, a)
	node := p.selected([]string{"task", "submit"})
	if node.decl.client == nil {
		t.Fatalf("the selected node is %q rather than the client command", node.decl.path())
	}
	if got := node.participants; len(got) != 0 {
		t.Errorf("the client node assembles %v, want no module at all", got)
	}
	if got := node.added(); len(got) != 0 {
		t.Errorf("the client node registers %v, want no module at all", got)
	}
	if got := node.flagModules(); len(got) != 0 {
		t.Errorf("the client node carries the flags of %v, want only its own", got)
	}
	for _, walked := range p.allNodes() {
		if walked.decl == submit {
			t.Errorf("allNodes returned the client command %q", submit.path())
		}
	}
}

// TestTheReservedArgumentCarriesItsOwnPlaceholder checks that the reserved argument carries its own placeholder.
func TestTheReservedArgumentCarriesItsOwnPlaceholder(t *testing.T) {
	a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "--help")
	a.Root().Sub("serve").Do(core.StagePrepare, nil)

	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("asking for help returned %v", err)
	}
	if !strings.Contains(stdout.String(), "--config LOCATOR") {
		t.Fatalf("the help reads %q, which does not give the reserved argument a placeholder "+
			"of its own", stdout)
	}
}

// TestTheConfigArgumentStaysOffATreeOfClientCommands checks that a root and a grouping command with only client commands beneath them neither list the reserved argument nor accept it.
func TestTheConfigArgumentStaysOffATreeOfClientCommands(t *testing.T) {
	build := func(t *testing.T, args ...string) (*App, *strings.Builder, *bool) {
		t.Helper()
		reg := treeRegistry(t, &treeRun{}, nil)
		a, stdout, _ := treeApp(reg, args...)
		ran := new(bool)
		params := struct{ Project string }{}
		action := func(context.Context, Invocation) error {
			*ran = true
			return nil
		}
		a.Root().Sub("direct").Client(ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
		}, action)
		group := a.Root().Sub("group")
		group.Sub("nested").Client(ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
		}, action)
		group.Sub("inner").Sub("leaf").Client(ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
		}, action)
		return a, stdout, ran
	}

	for _, c := range []struct {
		name string
		args []string
	}{
		{"the root help", []string{"--help"}},
		{"the grouping command help", []string{"group", "--help"}},
		{"the nested grouping command help", []string{"group", "inner", "--help"}},
	} {
		t.Run(c.name+" does not list the argument", func(t *testing.T) {
			a, stdout, _ := build(t, c.args...)
			if err := executesWithoutPanicking(t, a); err != nil {
				t.Fatalf("asking for help returned %v", err)
			}
			if help := stdout.String(); strings.Contains(help, "--config") {
				t.Errorf("the help reads\n%s\nand lists --config, which selects nothing under "+
					"this command", help)
			}
		})
	}

	for _, c := range []struct {
		name string
		args []string
	}{
		{"on the root", []string{"--config=x"}},
		{"on the grouping command", []string{"group", "--config=x"}},
		{"on the nested grouping command", []string{"group", "inner", "--config=x"}},
		{"before a client command under the root", []string{"--config=x", "direct"}},
		{"before a client command under the grouping command", []string{"--config=x", "group", "nested"}},
		{"before a client command under the nested grouping command", []string{"--config=x", "group", "inner", "leaf"}},
	} {
		t.Run(c.name+" is an unknown key", func(t *testing.T) {
			a, _, ran := build(t, c.args...)
			err := executesWithoutPanicking(t, a)
			if !errors.Is(err, ErrUnknownKey) {
				t.Fatalf("giving --config returned %v (action ran: %v), want ErrUnknownKey",
					err, *ran)
			}
			requireCommandLineKeyError(t, err, KeyError{Layer: LayerCommandLine})
			if *ran {
				t.Error("the client action ran although the command line carried an argument " +
					"it does not accept")
			}
		})
	}
}

// TestTheConfigArgumentStaysOnLoadingCommandsInAMixedTree checks that a root and a loading command keep the reserved argument while a grouping command holding only client commands does not have it.
func TestTheConfigArgumentStaysOnLoadingCommandsInAMixedTree(t *testing.T) {
	type mixedTree struct {
		app        *App
		stdout     *strings.Builder
		clientRan  *bool
		loadingRan *bool
	}
	content := map[string]any{"cache": map[string]any{"addr": "from-file:1"}}
	build := func(t *testing.T, args ...string) *mixedTree {
		t.Helper()
		reg := treeRegistry(t, &treeRun{}, content)
		a, stdout, _ := treeApp(reg, args...)
		loadingRan := new(bool)
		serve := a.Root().Sub("serve")
		serve.Include("cache")
		serve.Do(core.StagePrepare, func(_ context.Context, reg *core.Registry) error {
			*loadingRan = true
			if got := decodeAddr(t, readerFrom(t, reg), "cache"); got != "from-file:1" {
				t.Errorf("cache.addr reads %q, want the file the argument selected", got)
			}
			return nil
		})
		clientRan := new(bool)
		params := struct{ Project string }{}
		clientAction := func(context.Context, Invocation) error {
			*clientRan = true
			return nil
		}
		group := a.Root().Sub("group")
		group.Sub("submit").Client(ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
		}, clientAction)
		group.Sub("inner").Sub("leaf").Client(ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
		}, clientAction)
		outer := a.Root().Sub("outer")
		run := outer.Sub("run")
		run.Include("cache")
		run.Do(core.StagePrepare, func(_ context.Context, reg *core.Registry) error {
			*loadingRan = true
			if got := decodeAddr(t, readerFrom(t, reg), "cache"); got != "from-file:1" {
				t.Errorf("cache.addr reads %q, want the file the argument selected", got)
			}
			return nil
		})
		outer.Sub("inner").Sub("leaf").Client(ClientSpec{
			Params: &params,
			Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
		}, clientAction)
		return &mixedTree{app: a, stdout: stdout, clientRan: clientRan, loadingRan: loadingRan}
	}

	for _, c := range []struct {
		name string
		args []string
		want bool
	}{
		{"the root help", []string{"--help"}, true},
		{"the loading command help", []string{"help", "serve"}, true},
		{"the grouping command help", []string{"group", "--help"}, false},
		{"the nested grouping command help in a client-only group", []string{"group", "inner", "--help"}, false},
		{"the grouping command help above a loading command", []string{"outer", "--help"}, true},
		{"the nested client-only group help", []string{"outer", "inner", "--help"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			tree := build(t, c.args...)
			if err := executesWithoutPanicking(t, tree.app); err != nil {
				t.Fatalf("asking for help returned %v", err)
			}
			help := tree.stdout.String()
			if got := strings.Contains(help, "--config"); got != c.want {
				t.Errorf("the help lists --config %v, want %v\n%s", got, c.want, help)
			}
		})
	}

	for _, args := range [][]string{
		{"--config=file:///app.yaml", "serve"},
		{"serve", "--config=file:///app.yaml"},
		{"--config=file:///app.yaml", "outer", "run"},
		{"outer", "run", "--config=file:///app.yaml"},
	} {
		t.Run("the loading command reads "+strings.Join(args, " "), func(t *testing.T) {
			tree := build(t, args...)
			if err := executesWithoutPanicking(t, tree.app); err != nil {
				t.Fatalf("the run failed: %v", err)
			}
			if !*tree.loadingRan {
				t.Error("the loading command's action did not run")
			}
		})
	}

	for _, c := range []struct {
		name string
		args []string
	}{
		{"on the grouping command", []string{"group", "--config=x"}},
		{"before the grouping command's name", []string{"--config=x", "group"}},
		{"with a separate value on the grouping command", []string{"group", "--config", "x"}},
		{"before a client command under the grouping command", []string{"group", "--config=x", "submit"}},
		{"before a client command with the argument first", []string{"--config=x", "group", "submit"}},
		{"on the grouping command inside a client-only group", []string{"group", "inner", "--config=x"}},
		{"before the grouping command inside a client-only group", []string{"--config=x", "group", "inner"}},
		{"on the client-only group inside a loading group", []string{"outer", "inner", "--config=x"}},
		{"before the client-only group inside a loading group", []string{"--config=x", "outer", "inner"}},
	} {
		t.Run("the grouping command does not accept the argument "+c.name, func(t *testing.T) {
			tree := build(t, c.args...)
			err := executesWithoutPanicking(t, tree.app)
			if !errors.Is(err, ErrUnknownKey) {
				t.Fatalf("giving --config returned %v (client action ran: %v), want ErrUnknownKey",
					err, *tree.clientRan)
			}
			requireCommandLineKeyError(t, err, KeyError{Layer: LayerCommandLine})
			if *tree.clientRan {
				t.Error("the client action ran although the grouping command does not take --config")
			}
		})
	}

	t.Run("completion on the grouping command does not offer the argument", func(t *testing.T) {
		tree := build(t, "__complete", "group", "--")
		if err := executesWithoutPanicking(t, tree.app); err != nil {
			t.Fatalf("completion returned %v", err)
		}
		offered := completionNames(tree.stdout.String())
		if !slices.Contains(offered, "--help") {
			t.Errorf("completion offered %v, want it to offer --help", offered)
		}
		if slices.Contains(offered, "--config") {
			t.Errorf("completion offered %v, want it to leave out --config, which the grouping "+
				"command rejects", offered)
		}
	})

	t.Run("completion on the root offers the argument", func(t *testing.T) {
		tree := build(t, "__complete", "--")
		if err := executesWithoutPanicking(t, tree.app); err != nil {
			t.Fatalf("completion returned %v", err)
		}
		offered := completionNames(tree.stdout.String())
		if !slices.Contains(offered, "--config") {
			t.Errorf("completion offered %v, want it to offer --config, which the root accepts", offered)
		}
	})

	t.Run("completion on the client command offers only its own flags", func(t *testing.T) {
		tree := build(t, "__complete", "group", "submit", "--")
		if err := executesWithoutPanicking(t, tree.app); err != nil {
			t.Fatalf("completion returned %v", err)
		}
		offered := completionNames(tree.stdout.String())
		for _, want := range []string{"--project", "--help"} {
			if !slices.Contains(offered, want) {
				t.Errorf("completion offered %v, want it to offer %s", offered, want)
			}
		}
		if slices.Contains(offered, "--config") {
			t.Errorf("completion offered %v, want it to leave out --config, which the client "+
				"command rejects", offered)
		}
	})
}

// TestAClientCommandsOwnConfigArgument checks that a client command that declares its own --config keeps it.
func TestAClientCommandsOwnConfigArgument(t *testing.T) {
	t.Run("nested", func(t *testing.T) {
		params := struct{ Config string }{}
		got := struct{ Config string }{}
		a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "task", "submit", "--config=own")
		a.Root().Sub("task").Sub("submit").Client(ClientSpec{
			Params: &params,
			Items:  map[string]Item{"config": {Origins: OriginFlag, FlagName: "config"}},
		}, func(_ context.Context, in Invocation) error { return in.Decode(&got) })

		if err := executesWithoutPanicking(t, a); err != nil {
			t.Fatalf("the client run failed: %v", err)
		}
		if got.Config != "own" {
			t.Errorf("the client command read config %q, want its own argument's value", got.Config)
		}
	})

	t.Run("root", func(t *testing.T) {
		params := struct{ Config string }{}
		got := struct{ Config string }{}
		a, _, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "--config=own")
		a.Root().Client(ClientSpec{
			Params: &params,
			Items:  map[string]Item{"config": {Origins: OriginFlag, FlagName: "config"}},
		}, func(_ context.Context, in Invocation) error { return in.Decode(&got) })

		if err := executesWithoutPanicking(t, a); err != nil {
			t.Fatalf("the root client run failed: %v", err)
		}
		if got.Config != "own" {
			t.Errorf("the root client command read config %q, want its own argument's value", got.Config)
		}
	})
}

// commandListEntry returns the line in a help output that lists the named command, or "" when it does not list it.
func commandListEntry(help, name string) string {
	inList := false
	for _, line := range strings.Split(help, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Available Commands:") || strings.HasPrefix(trimmed, "Additional Commands:") {
			inList = true
			continue
		}
		if !inList {
			continue
		}
		if trimmed == "" {
			return ""
		}
		fields := strings.Fields(trimmed)
		if len(fields) > 0 && fields[0] == name {
			return line
		}
	}
	return ""
}

// TestDescribeSetsTheParentListLineAndOwnHelpBody checks that Describe supplies the parent list line and the body of the command's own help.
func TestDescribeSetsTheParentListLineAndOwnHelpBody(t *testing.T) {
	t.Run("the root", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "--help")
		a.Root().Describe("the demo program", "The demo program serves requests.")
		a.Root().Sub("serve").Do(core.StagePrepare, nil)
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		if !strings.HasPrefix(stdout.String(), "The demo program serves requests.\n\nUsage:") {
			t.Fatalf("the root help reads\n%s\nwhich does not begin with the long text and the usage line", stdout)
		}
	})

	t.Run("a grouping command in its parent's list", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "--help")
		cluster := a.Root().Sub("cluster")
		cluster.Describe("manage a cluster", "Cluster groups the cluster commands.")
		cluster.Sub("add").Do(core.StagePrepare, nil)
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		line := commandListEntry(stdout.String(), "cluster")
		if got := strings.Join(strings.Fields(line), " "); got != "cluster manage a cluster" {
			t.Fatalf("the root's list reads %q, which does not carry the grouping command's short text alone", line)
		}
	})

	t.Run("a grouping command's own help", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "cluster", "--help")
		cluster := a.Root().Sub("cluster")
		cluster.Describe("manage a cluster", "Cluster groups the cluster commands.")
		cluster.Sub("add").Do(core.StagePrepare, nil)
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		if !strings.HasPrefix(stdout.String(), "Cluster groups the cluster commands.\n\nUsage:") {
			t.Fatalf("the grouping command's help reads\n%s\nwhich does not begin with the long text and the usage line", stdout)
		}
	})

	t.Run("a command with Do in its parent's list", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "--help")
		serve := a.Root().Sub("serve")
		serve.Describe("run the service", "Serve runs the service.")
		serve.Do(core.StagePrepare, nil)
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		line := commandListEntry(stdout.String(), "serve")
		if got := strings.Join(strings.Fields(line), " "); got != "serve run the service" {
			t.Fatalf("the root's list reads %q, which does not carry the command's short text alone", line)
		}
	})

	t.Run("a command with Do's own help", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "serve", "--help")
		serve := a.Root().Sub("serve")
		serve.Describe("run the service", "Serve runs the service.")
		serve.Do(core.StagePrepare, nil)
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		if !strings.HasPrefix(stdout.String(), "Serve runs the service.\n\nUsage:") {
			t.Fatalf("the command's help reads\n%s\nwhich does not begin with the long text and the usage line", stdout)
		}
	})
}

// TestDescribeFallsBackToShortForTheOwnHelpBody checks that an empty long uses the short text as the command's own help body.
func TestDescribeFallsBackToShortForTheOwnHelpBody(t *testing.T) {
	t.Run("the root", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "--help")
		a.Root().Describe("the demo program", "")
		a.Root().Sub("serve").Do(core.StagePrepare, nil)
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		if !strings.HasPrefix(stdout.String(), "the demo program\n\nUsage:") {
			t.Fatalf("the root help reads\n%s\nwhich does not begin with the short text and the usage line", stdout)
		}
	})

	t.Run("a command with Do in its parent's list", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "--help")
		serve := a.Root().Sub("serve")
		serve.Describe("run the service", "")
		serve.Do(core.StagePrepare, nil)
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		line := commandListEntry(stdout.String(), "serve")
		if got := strings.Join(strings.Fields(line), " "); got != "serve run the service" {
			t.Fatalf("the root's list reads %q, which does not carry the command's short text alone", line)
		}
	})

	t.Run("a command with Do", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "serve", "--help")
		serve := a.Root().Sub("serve")
		serve.Describe("run the service", "")
		serve.Do(core.StagePrepare, nil)
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		if !strings.HasPrefix(stdout.String(), "run the service\n\nUsage:") {
			t.Fatalf("the command's help reads\n%s\nwhich does not begin with the short text and the usage line", stdout)
		}
	})

	t.Run("a grouping command's own help", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "cluster", "--help")
		cluster := a.Root().Sub("cluster")
		cluster.Describe("manage a cluster", "")
		cluster.Sub("add").Do(core.StagePrepare, nil)
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		if !strings.HasPrefix(stdout.String(), "manage a cluster\n\nUsage:") {
			t.Fatalf("the grouping command's help reads\n%s\nwhich does not begin with the short text and the usage line", stdout)
		}
	})
}

// TestWithoutCompletionLeavesOutTheCompletionCommand checks that WithoutCompletion leaves out the library's completion command and the default keeps it.
func TestWithoutCompletionLeavesOutTheCompletionCommand(t *testing.T) {
	t.Run("the default keeps the command", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "--help")
		a.Root().Sub("serve").Do(core.StagePrepare, nil)
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		line := commandListEntry(stdout.String(), "completion")
		if !strings.Contains(line, "Generate the autocompletion script") {
			t.Fatalf("the root's list reads %q, which does not offer the default completion command", line)
		}
	})

	t.Run("the default completes", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "completion", "--help")
		a.Root().Sub("serve").Do(core.StagePrepare, nil)
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking the completion command for help returned %v", err)
		}
		if !strings.Contains(stdout.String(), "Generate the autocompletion script") {
			t.Fatalf("the completion help reads %q, which is not the library's completion command", stdout)
		}
	})

	t.Run("the option leaves it out", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "--help")
		a.Root().Sub("serve").Do(core.StagePrepare, nil)
		if got := a.WithoutCompletion(); got != a {
			t.Fatal("WithoutCompletion did not return the App it was called on")
		}
		if err := a.Execute(t.Context()); err != nil {
			t.Fatalf("asking for help returned %v", err)
		}
		if line := commandListEntry(stdout.String(), "completion"); line != "" {
			t.Fatalf("the root's list reads %q, which still offers the completion command", line)
		}
		if strings.Contains(stdout.String(), "Generate the autocompletion script") {
			t.Fatalf("the help reads\n%s\nwhich still carries the completion command", stdout)
		}
		if line := commandListEntry(stdout.String(), "help"); line == "" {
			t.Fatalf("the help reads\n%s\nwhich leaves out the help command as well", stdout)
		}
	})

	t.Run("the option makes running it an unknown command", func(t *testing.T) {
		a, _, stderr := treeApp(treeRegistry(t, &treeRun{}, nil), "completion")
		a.Root().Sub("serve").Do(core.StagePrepare, nil)
		a.WithoutCompletion()
		err := a.Execute(t.Context())
		if err == nil {
			t.Fatal("running completion succeeded although WithoutCompletion left it out")
		}
		if !strings.Contains(err.Error(), "unknown command") || !strings.Contains(err.Error(), "completion") {
			t.Fatalf("running completion returned %v, which is not an unknown command naming it", err)
		}
		if !strings.Contains(stderr.String(), "completion") {
			t.Fatalf("the diagnostics read %q, which do not name the unknown command", stderr)
		}
	})
}

// TestWithoutCompletionLeavesOutTheCompletionRequestCommands checks that WithoutCompletion keeps the hidden completion request commands off the tree and the default still answers them.
func TestWithoutCompletionLeavesOutTheCompletionRequestCommands(t *testing.T) {
	const undeclared = "nosuch"
	serverTree := func(t *testing.T, args ...string) (*App, *strings.Builder, *strings.Builder, *treeRun) {
		t.Helper()
		run := &treeRun{}
		a, stdout, stderr := treeApp(treeRegistry(t, run, nil), args...)
		serve := a.Root().Sub("serve")
		serve.Include("logging")
		serve.Do(core.StagePrepare, nil)
		return a, stdout, stderr, run
	}
	compareWithUndeclared := func(t *testing.T, word string, request, other *App,
		requestOut, requestErr, otherOut, otherErr *strings.Builder, requestRun, otherRun *treeRun,
	) {
		t.Helper()
		err := executesWithoutPanicking(t, request)
		if err == nil {
			t.Fatalf("%s returned nil, want an unknown command error", word)
		}
		if !strings.Contains(err.Error(), "unknown command") || !strings.Contains(err.Error(), word) {
			t.Fatalf("%s returned %v, want an unknown command naming the word", word, err)
		}
		if requestOut.Len() != 0 {
			t.Fatalf("%s wrote %q to stdout, want no completion output", word, requestOut)
		}
		if len(requestRun.steps) != 0 {
			t.Fatalf("%s drove the registry: %v", word, requestRun.steps)
		}
		otherErrValue := executesWithoutPanicking(t, other)
		if otherErrValue == nil {
			t.Fatal("the undeclared word returned nil, want an unknown command error")
		}
		if len(otherRun.steps) != 0 {
			t.Fatalf("the undeclared word drove the registry: %v", otherRun.steps)
		}
		substitute := func(s string) string { return strings.ReplaceAll(s, undeclared, word) }
		if got, want := err.Error(), substitute(otherErrValue.Error()); got != want {
			t.Errorf("%s returned error %q, want the undeclared word's error with the word substituted, %q", word, got, want)
		}
		if got, want := requestOut.String(), substitute(otherOut.String()); got != want {
			t.Errorf("%s wrote stdout %q, want %q", word, got, want)
		}
		if got, want := requestErr.String(), substitute(otherErr.String()); got != want {
			t.Errorf("%s wrote stderr %q, want %q", word, got, want)
		}
	}

	t.Run("a request word is an unknown command on a server tree", func(t *testing.T) {
		for _, word := range []string{"__complete", "__completeNoDesc"} {
			t.Run(word, func(t *testing.T) {
				request, requestOut, requestErr, requestRun := serverTree(t, word, "")
				request.WithoutCompletion()
				other, otherOut, otherErr, otherRun := serverTree(t, undeclared, "")
				other.WithoutCompletion()
				compareWithUndeclared(t, word, request, other, requestOut, requestErr, otherOut, otherErr, requestRun, otherRun)
			})
		}
	})

	t.Run("a request word after root flags is an unknown command", func(t *testing.T) {
		for _, word := range []string{"__complete", "__completeNoDesc"} {
			t.Run(word, func(t *testing.T) {
				request, requestOut, requestErr, requestRun := serverTree(t, "--config", "file:///nowhere.yaml", word, "")
				request.WithoutCompletion()
				other, otherOut, otherErr, otherRun := serverTree(t, "--config", "file:///nowhere.yaml", undeclared, "")
				other.WithoutCompletion()
				compareWithUndeclared(t, word, request, other, requestOut, requestErr, otherOut, otherErr, requestRun, otherRun)
			})
		}
	})

	t.Run("a request word is a positional on a client-command root", func(t *testing.T) {
		for _, word := range []string{"__complete", "__completeNoDesc"} {
			t.Run(word, func(t *testing.T) {
				params := struct{ Project string }{}
				got := struct{ Project string }{}
				ran := false
				a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), word)
				a.WithoutCompletion()
				a.Root().Client(ClientSpec{
					Params: &params,
					Args:   []Arg{{Path: "project", Name: "PROJECT"}},
				}, func(_ context.Context, in Invocation) error {
					ran = true
					return in.Decode(&got)
				})
				if err := executesWithoutPanicking(t, a); err != nil {
					t.Fatalf("%s on a client-command root returned %v", word, err)
				}
				if !ran {
					t.Fatalf("%s did not run the client action", word)
				}
				if got.Project != word {
					t.Fatalf("%s reached the positional leaf as %q, want %q", word, got.Project, word)
				}
				if stdout.Len() != 0 {
					t.Errorf("%s wrote %q to stdout, want nothing", word, stdout)
				}
			})
		}
	})

	t.Run("the default still answers a request word", func(t *testing.T) {
		a, stdout, _ := treeApp(treeRegistry(t, &treeRun{}, nil), "__completeNoDesc", "")
		a.Root().Sub("serve").Do(core.StagePrepare, nil)
		if err := executesWithoutPanicking(t, a); err != nil {
			t.Fatalf("__completeNoDesc returned %v, want nil", err)
		}
		out := stdout.String()
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		last := lines[len(lines)-1]
		directive, found := strings.CutPrefix(last, ":")
		if !found || directive == "" || strings.IndexFunc(directive, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			t.Fatalf("__completeNoDesc wrote\n%s\nwhich does not end with a :<n> directive line", out)
		}
	})
}

type completionProbeOptions struct {
	Verbose bool
	Server  string
}

type completionClientParams struct {
	Verbose bool
	Server  string
	Tags    []string
}

type completionOutcome struct {
	err     string
	stdout  string
	stderr  string
	decoded string
	server  string
	steps   []string
}

type completionCapture struct {
	decoded string
	server  string
}

func completionRegistry(t *testing.T, run *treeRun) *core.Registry {
	t.Helper()
	reg := treeRegistry(t, run, nil)
	defaults := completionProbeOptions{Server: "probe-default"}
	reg.Register(declaring("probe", Schema{
		Namespace: "probe",
		Mounts:    []Mount{{Value: &defaults}},
		Items: map[string]Item{
			"verbose": {Origins: OriginFlag, FlagName: "verbose", FlagShort: "v"},
			"server":  {Origins: OriginFlag, FlagName: "server", FlagShort: "s"},
		},
	}))
	return reg
}

func completionClientSpec() ClientSpec {
	defaults := completionClientParams{Server: "client-default"}
	return ClientSpec{
		Params: &defaults,
		Items: map[string]Item{
			"verbose": {Origins: OriginFlag, FlagName: "verbose", FlagShort: "v"},
			"server":  {Origins: OriginFlag, FlagName: "server", FlagShort: "s"},
		},
		Args: []Arg{{Path: "tags", Name: "TAG", Variadic: true}},
	}
}

func (c *completionCapture) serverAction(_ context.Context, reg *core.Registry) error {
	r, err := core.Resolve[Reader](reg)
	if err != nil {
		c.decoded = "resolve: " + err.Error()
		return nil
	}
	var got completionProbeOptions
	if err := r.Decode("probe", &got); err != nil {
		c.decoded = "decode: " + err.Error()
		return nil
	}
	c.server = got.Server
	c.decoded = fmt.Sprintf("%#v", got)
	return nil
}

func (c *completionCapture) clientAction(_ context.Context, in Invocation) error {
	var got completionClientParams
	err := in.Decode(&got)
	c.server = got.Server
	c.decoded = fmt.Sprintf("%#v", got)
	return err
}

func runCompletionCase(t *testing.T, kind string, args []string) completionOutcome {
	t.Helper()
	run := &treeRun{}
	a, stdout, stderr := treeApp(completionRegistry(t, run), args...)
	a.WithoutCompletion()
	capture := &completionCapture{}
	switch kind {
	case "server":
		a.Root().Include("probe", "logging")
		a.Root().Do(core.StagePrepare, capture.serverAction)
	case "grouping":
		a.Root().Include("probe", "logging")
		a.Root().Sub("serve").Do(core.StagePrepare, nil)
	case "client":
		a.Root().Client(completionClientSpec(), capture.clientAction)
	case "nested client":
		a.Root().Include("probe", "logging")
		a.Root().Sub("serve").Do(core.StagePrepare, nil)
		a.Root().Sub("task").Client(completionClientSpec(), capture.clientAction)
	default:
		t.Fatalf("unknown root kind %q", kind)
	}
	err := executesWithoutPanicking(t, a)
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	return completionOutcome{
		err:     errText,
		stdout:  stdout.String(),
		stderr:  stderr.String(),
		decoded: capture.decoded,
		server:  capture.server,
		steps:   run.steps,
	}
}

// TestWithoutCompletionHandlesRequestWordLikeAnUndeclaredWord checks that on each root kind the request word matches the same command line with an undeclared word substituted, no placeholder reaches output or decoded values, and a declared subcommand sharing the request word's name still runs.
func TestWithoutCompletionHandlesRequestWordLikeAnUndeclaredWord(t *testing.T) {
	const marker = "REQUESTWORD"
	kinds := []struct {
		name   string
		kind   string
		prefix []string
	}{
		{name: "server root", kind: "server"},
		{name: "grouping root", kind: "grouping"},
		{name: "client root", kind: "client"},
		{name: "nested client root", kind: "nested client"},
		{name: "nested client under task", kind: "nested client", prefix: []string{"task"}},
	}
	lines := []struct {
		name string
		args []string
	}{
		{name: "first position", args: []string{marker}},
		{name: "first position with completion argument", args: []string{marker, ""}},
		{name: "after --config", args: []string{"--config", "file:///nowhere.yaml", marker, ""}},
		{name: "after bool flag", args: []string{"--verbose", marker}},
		{name: "after bool short flag", args: []string{"-v", marker}},
		{name: "after value-taking short flag", args: []string{"-s", "v", marker}},
		{name: "after value-taking long flag", args: []string{"--server", "v", marker}},
		{name: "combined short options with the word as the value", args: []string{"-vs", marker}},
		{name: "combined short options consuming an empty word", args: []string{"-vs", "", marker}},
		{name: "combined short options consuming a flag-like word", args: []string{"-vs", "--config", "loc", marker}},
		{name: "combined short options and trailing positional", args: []string{"-vs", marker, "x"}},
		{name: "after a test short flag cluster and empty positional", args: []string{"-test.v", "", marker}},
		{name: "after a test short flag cluster and dash positional", args: []string{"-test.v", "-", marker}},
		{name: "after a test short flag cluster and trailing positional", args: []string{"-test.v", "", marker, "x"}},
		{name: "after combined short options with an attached value", args: []string{"", "-sx", "", marker}},
		{name: "after an inline long flag value", args: []string{"", "--server=v", "", marker}},
		{name: "after an empty positional", args: []string{"", marker, "x"}},
		{name: "after a dash positional", args: []string{"-", marker, "x"}},
		{name: "after double dash", args: []string{"--", "x", marker}},
		{name: "after double dash immediately", args: []string{"--", marker, "x"}},
		{name: "after double dash and flag-like word", args: []string{"--", "--verbose", marker}},
		{name: "after double dash and flag-like value", args: []string{"--", "--config", "x", marker, "y"}},
	}
	substitute := func(args []string, word string) []string {
		out := slices.Clone(args)
		for i, arg := range out {
			if arg == marker {
				out[i] = word
			}
		}
		return out
	}
	for _, root := range kinds {
		for _, line := range lines {
			for _, word := range []string{"__complete", "__completeNoDesc"} {
				t.Run(root.name+"/"+line.name+"/"+word, func(t *testing.T) {
					requestArgs := append(slices.Clone(root.prefix), substitute(line.args, word)...)
					otherArgs := append(slices.Clone(root.prefix), substitute(line.args, "nosuch")...)
					got := runCompletionCase(t, root.kind, requestArgs)
					other := runCompletionCase(t, root.kind, otherArgs)
					replace := func(s string) string { return strings.ReplaceAll(s, "nosuch", word) }
					if want := replace(other.err); got.err != want {
						t.Errorf("error %q, want %q", got.err, want)
					}
					if want := replace(other.stdout); got.stdout != want {
						t.Errorf("stdout %q, want %q", got.stdout, want)
					}
					if want := replace(other.stderr); got.stderr != want {
						t.Errorf("stderr %q, want %q", got.stderr, want)
					}
					if want := replace(other.decoded); got.decoded != want {
						t.Errorf("decoded %q, want %q", got.decoded, want)
					}
					if wanted := replace(other.server); got.server != wanted {
						t.Errorf("server value %q, want %q", got.server, wanted)
					}
					if !slices.Equal(got.steps, other.steps) {
						t.Errorf("driver steps %v, want %v", got.steps, other.steps)
					}
					for _, text := range []string{got.err, got.stdout, got.stderr, got.decoded, got.server} {
						if strings.Contains(text, completionRequestPlaceholder) || strings.ContainsRune(text, '\x00') {
							t.Errorf("placeholder leaked into %q", text)
						}
					}
				})
			}
		}
	}
	for _, kind := range []string{"server", "grouping", "nested client"} {
		for _, word := range []string{"__complete", "__completeNoDesc"} {
			t.Run("declared subcommand/"+kind+"/"+word, func(t *testing.T) {
				run := &treeRun{}
				a, stdout, stderr := treeApp(completionRegistry(t, run), word)
				a.WithoutCompletion()
				if kind == "grouping" || kind == "nested client" {
					a.Root().Sub("serve").Do(core.StagePrepare, nil)
				}
				if kind == "nested client" {
					capture := &completionCapture{}
					a.Root().Sub("task").Client(completionClientSpec(), capture.clientAction)
				}
				declared := a.Root().Sub(word)
				declared.Include("logging")
				declared.Do(core.StagePrepare, nil)
				if err := executesWithoutPanicking(t, a); err != nil {
					t.Fatalf("running the declared %q subcommand returned %v", word, err)
				}
				if !slices.Contains(run.steps, "logging:prepare") {
					t.Errorf("the declared %q subcommand did not drive the registry: steps %v", word, run.steps)
				}
				if stdout.Len() != 0 {
					t.Errorf("running the declared %q subcommand wrote %q to stdout", word, stdout)
				}
				if stderr.Len() != 0 {
					t.Errorf("running the declared %q subcommand wrote %q to stderr", word, stderr)
				}
			})
		}
	}
}

// TestWithoutCompletionKeepsTheRequestWordAsAFlagValue checks that when the command line uses the request word as an option value, the value stays that word.
func TestWithoutCompletionKeepsTheRequestWordAsAFlagValue(t *testing.T) {
	lines := []struct {
		name string
		args []string
	}{
		{name: "after combined short options", args: []string{"-vs", "WORD"}},
		{name: "as a short option value", args: []string{"-s", "WORD"}},
		{name: "as a long option value", args: []string{"--server", "WORD"}},
	}
	cases := []struct {
		name   string
		kind   string
		prefix []string
	}{
		{name: "server root", kind: "server"},
		{name: "client root", kind: "client"},
		{name: "nested client under task", kind: "nested client", prefix: []string{"task"}},
	}
	for _, c := range cases {
		for _, line := range lines {
			for _, word := range []string{"__complete", "__completeNoDesc"} {
				t.Run(c.name+"/"+line.name+"/"+word, func(t *testing.T) {
					args := slices.Clone(c.prefix)
					for _, arg := range line.args {
						if arg == "WORD" {
							arg = word
						}
						args = append(args, arg)
					}
					got := runCompletionCase(t, c.kind, args)
					if got.err != "" {
						t.Fatalf("run returned %q, want nil", got.err)
					}
					if got.server != word {
						t.Errorf("option value %q, want %q", got.server, word)
					}
					if strings.Contains(got.decoded, completionRequestPlaceholder) || strings.ContainsRune(got.decoded, '\x00') {
						t.Errorf("decoded value %q carries the placeholder", got.decoded)
					}
				})
			}
		}
	}
}

// TestWithoutCompletionRejectsGloballyMatchedRequestWords checks that prefix and case-insensitive command matching do not let a partial or differently cased request word answer completion.
func TestWithoutCompletionRejectsGloballyMatchedRequestWords(t *testing.T) {
	cases := []struct {
		name     string
		prefix   bool
		caseFold bool
		words    []string
	}{
		{name: "prefix matching", prefix: true, words: []string{"__compl", "__completeNo"}},
		{name: "case-insensitive matching", caseFold: true, words: []string{"__COMPLETE", "__completenodesc"}},
	}
	for _, root := range []string{"server", "grouping", "client", "nested client"} {
		for _, c := range cases {
			for _, word := range c.words {
				t.Run(root+"/"+c.name+"/"+word, func(t *testing.T) {
					previousPrefix, previousCase := cobra.EnablePrefixMatching, cobra.EnableCaseInsensitive
					t.Cleanup(func() {
						cobra.EnablePrefixMatching = previousPrefix
						cobra.EnableCaseInsensitive = previousCase
					})
					cobra.EnablePrefixMatching = c.prefix
					cobra.EnableCaseInsensitive = c.caseFold

					got := runCompletionCase(t, root, []string{word})
					other := runCompletionCase(t, root, []string{"nosuch"})
					replace := func(s string) string { return strings.ReplaceAll(s, "nosuch", word) }
					if want := replace(other.err); got.err != want {
						t.Errorf("error %q, want %q", got.err, want)
					}
					if want := replace(other.stdout); got.stdout != want {
						t.Errorf("stdout %q, want %q", got.stdout, want)
					}
					if want := replace(other.stderr); got.stderr != want {
						t.Errorf("stderr %q, want %q", got.stderr, want)
					}
					if want := replace(other.decoded); got.decoded != want {
						t.Errorf("decoded %q, want %q", got.decoded, want)
					}
					for _, text := range []string{got.err, got.stdout, got.stderr, got.decoded} {
						if strings.Contains(text, completionRequestPlaceholder) || strings.ContainsRune(text, '\x00') {
							t.Errorf("placeholder leaked into %q", text)
						}
					}
				})
			}
		}
	}
}

// TestATreeThatUsesNeitherKeepsItsHelp checks that a tree calling neither Describe nor WithoutCompletion renders the default help byte for byte.
func TestATreeThatUsesNeitherKeepsItsHelp(t *testing.T) {
	a, stdout, stderr := treeApp(treeRegistry(t, &treeRun{}, nil), "--help")
	a.Root().Sub("serve").Do(core.StagePrepare, nil)
	if err := a.Execute(t.Context()); err != nil {
		t.Fatalf("asking for help returned %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("asking for help wrote %q to stderr", stderr)
	}
	const want = "Usage:\n" +
		"  app [flags]\n" +
		"  app [command]\n" +
		"\n" +
		"Available Commands:\n" +
		"  completion  Generate the autocompletion script for the specified shell\n" +
		"  help        Help about any command\n" +
		"  serve       \n" +
		"\n" +
		"Flags:\n" +
		"      --config LOCATOR      the LOCATOR of the primary config source, written as a URI\n" +
		"  -h, --help[=true|false]   help for app\n" +
		"\n" +
		"Use \"app [command] --help\" for more information about a command.\n"
	if got := stdout.String(); got != want {
		t.Fatalf("the help reads %q, want %q", got, want)
	}
}
