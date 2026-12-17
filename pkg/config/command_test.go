package config

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
)

func panicsWith(t *testing.T, what string, fn func()) string {
	t.Helper()
	panicked := false
	message := ""
	func() {
		defer func() {
			if raised := recover(); raised != nil {
				panicked = true
				message = fmt.Sprint(raised)
			}
		}()
		fn()
	}()
	if !panicked {
		t.Fatalf("%s returned, want a panic", what)
	}
	return message
}

func declaredTree() *Command { return &Command{use: "app"} }

// TestSubBuildsThePathTheCommandLineReads checks that sub builds the path the command line reads.
func TestSubBuildsThePathTheCommandLineReads(t *testing.T) {
	root := declaredTree()
	deep := root.Sub("cluster").Sub("member").Sub("add")
	if got := deep.path(); got != "app cluster member add" {
		t.Fatalf("the command renders as %q, want the words a run writes to reach it", got)
	}
	if got := root.path(); got != "app" {
		t.Fatalf("the root renders as %q", got)
	}
}

// TestSubRejectsANameThatSelectsNothing checks that sub rejects a name that selects nothing.
func TestSubRejectsANameThatSelectsNothing(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		root := declaredTree()
		message := panicsWith(t, `Sub("")`, func() { root.Sub("") })
		if !strings.Contains(message, "app") {
			t.Fatalf("the message reads %q, which does not name the command it is about", message)
		}
	})
	t.Run("carries a space", func(t *testing.T) {
		root := declaredTree()
		message := panicsWith(t, `Sub("member add")`, func() { root.Sub("member add") })
		if !strings.Contains(message, "member add") {
			t.Fatalf("the message reads %q, which does not quote the name", message)
		}
	})
	t.Run("begins with a dash", func(t *testing.T) {
		root := declaredTree()
		message := panicsWith(t, `Sub("-x")`, func() { root.Sub("-x") })
		if !strings.Contains(message, "-x") {
			t.Fatalf("the message reads %q, which does not quote the name", message)
		}
	})
	t.Run("already taken by a sibling", func(t *testing.T) {
		root := declaredTree()
		root.Sub("serve")
		message := panicsWith(t, `a second Sub("serve")`, func() { root.Sub("serve") })
		if !strings.Contains(message, "serve") {
			t.Fatalf("the message reads %q, which does not quote the name", message)
		}
	})
}

// TestIncludeTakesAModuleInOnce checks that include takes a module in once.
func TestIncludeTakesAModuleInOnce(t *testing.T) {
	root := declaredTree()
	root.Include("cache", "cache")
	root.Include("cache", "logging")
	if !slices.Equal(root.include, []string{"cache", "logging"}) {
		t.Fatalf("the level takes in %v, want each module once and in declaration order", root.include)
	}
}

// TestIncludeRejectsAnEmptyName checks that include rejects an empty name.
func TestIncludeRejectsAnEmptyName(t *testing.T) {
	root := declaredTree()
	message := panicsWith(t, `Include("")`, func() { root.Include("") })
	if !strings.Contains(message, "app") {
		t.Fatalf("the message reads %q, which does not name the command it is about", message)
	}
}

// TestDoTwiceIsAProgrammingError checks that do twice is a programming error.
func TestDoTwiceIsAProgrammingError(t *testing.T) {
	serve := declaredTree().Sub("serve")
	serve.Do(core.StageServe, nil)
	message := panicsWith(t, "a second Do", func() {
		serve.Do(core.StagePrepare, func(context.Context, *core.Registry) error { return nil })
	})
	if !strings.Contains(message, "app serve") {
		t.Fatalf("the message reads %q, which does not name the command", message)
	}
}

// TestDoRejectsADepthThatIsNotAStage checks that do rejects a depth that is not a stage.
func TestDoRejectsADepthThatIsNotAStage(t *testing.T) {
	serve := declaredTree().Sub("serve")
	message := panicsWith(t, "Do past the deepest stage", func() {
		serve.Do(core.StageServe+1, nil)
	})
	if !strings.Contains(message, "app serve") {
		t.Fatalf("the message reads %q, which does not name the command", message)
	}
}

// TestDoAtTheZeroDepthIsADeclaration checks that do at the zero depth is a declaration.
func TestDoAtTheZeroDepthIsADeclaration(t *testing.T) {
	serve := declaredTree().Sub("serve")
	if serve.hasDo {
		t.Fatal("a command that has not declared Do reports that it has")
	}
	serve.Do(core.StagePrepare, nil)
	if !serve.hasDo {
		t.Fatal("Do at the zero depth left the command indistinguishable from one without it")
	}
}

func client(use string) *Command {
	root := &Command{use: use}
	root.Client(ClientSpec{}, func(context.Context, Invocation) error { return nil })
	return root
}

// TestClientMakesALeafOnTheRoot checks that a client command may be the root node.
func TestClientMakesALeafOnTheRoot(t *testing.T) {
	root := client("app")
	if root.client == nil {
		t.Fatal("Client left the node without a client specification")
	}
}

// TestClientRefusesASubcommand checks that a client command takes no subcommand.
func TestClientRefusesASubcommand(t *testing.T) {
	root := declaredTree().Sub("task")
	root.Client(ClientSpec{}, nil)
	message := panicsWith(t, `Sub on a client command`, func() { root.Sub("submit") })
	if !strings.Contains(message, "app task") {
		t.Fatalf("the message reads %q, which does not name the command", message)
	}
}

// TestClientRefusesAnInclusion checks that a client command takes no module in.
func TestClientRefusesAnInclusion(t *testing.T) {
	cases := map[string]func(*Command){
		"Include":                func(c *Command) { c.Include("cache") },
		"IncludeAll":             func(c *Command) { c.IncludeAll() },
		"IncludeDeclarations":    func(c *Command) { c.IncludeDeclarations("cache") },
		"IncludeAllDeclarations": func(c *Command) { c.IncludeAllDeclarations() },
	}
	for name, declare := range cases {
		t.Run(name, func(t *testing.T) {
			command := client("app")
			message := panicsWith(t, name+" on a client command", func() { declare(command) })
			if !strings.Contains(message, "app") {
				t.Fatalf("the message reads %q, which does not name the command", message)
			}
		})
	}
}

// TestClientRefusesADriveDepth checks that a client command drives nothing.
func TestClientRefusesADriveDepth(t *testing.T) {
	command := client("app")
	message := panicsWith(t, "Do on a client command", func() { command.Do(core.StagePrepare, nil) })
	if !strings.Contains(message, "app") {
		t.Fatalf("the message reads %q, which does not name the command", message)
	}
}

// TestClientRefusesANodeThatIsNoLongerALeaf checks that a node with a subcommand, an inclusion or a drive depth cannot become a client command.
func TestClientRefusesANodeThatIsNoLongerALeaf(t *testing.T) {
	cases := map[string]func(*Command){
		"a subcommand":              func(c *Command) { c.Sub("serve") },
		"an inclusion":              func(c *Command) { c.Include("cache") },
		"an IncludeAll":             func(c *Command) { c.IncludeAll() },
		"an IncludeDeclarations":    func(c *Command) { c.IncludeDeclarations("cache") },
		"an IncludeAllDeclarations": func(c *Command) { c.IncludeAllDeclarations() },
		"a drive depth": func(c *Command) {
			c.Do(core.StagePrepare, func(context.Context, *core.Registry) error { return nil })
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			root := declaredTree()
			prepare(root)
			message := panicsWith(t, "Client on a node with "+name, func() { root.Client(ClientSpec{}, nil) })
			if !strings.Contains(message, "app") {
				t.Fatalf("the message reads %q, which does not name the command", message)
			}
		})
	}
}

// TestClientTwiceIsAProgrammingError checks that a second Client on one node panics.
func TestClientTwiceIsAProgrammingError(t *testing.T) {
	root := client("app")
	message := panicsWith(t, "a second Client", func() { root.Client(ClientSpec{}, nil) })
	if !strings.Contains(message, "app") {
		t.Fatalf("the message reads %q, which does not name the command", message)
	}
}

// TestDescribeRefusesAClientCommand checks that a client command takes its texts from ClientSpec.
func TestDescribeRefusesAClientCommand(t *testing.T) {
	command := client("app")
	message := panicsWith(t, "Describe on a client command", func() { command.Describe("short", "long") })
	if !strings.Contains(message, "app") {
		t.Fatalf("the message reads %q, which does not name the command", message)
	}
}

// TestDescribeTwiceIsAProgrammingError checks that a second Describe on one node panics.
func TestDescribeTwiceIsAProgrammingError(t *testing.T) {
	root := declaredTree()
	root.Describe("the app", "The app runs the program.")
	message := panicsWith(t, "a second Describe", func() { root.Describe("again", "") })
	if !strings.Contains(message, "app") {
		t.Fatalf("the message reads %q, which does not name the command", message)
	}
}

// TestDescribeRejectsAnEmptyShortWithALong checks that Describe refuses an empty short with a non-empty long.
func TestDescribeRejectsAnEmptyShortWithALong(t *testing.T) {
	serve := declaredTree().Sub("serve")
	message := panicsWith(t, `Describe("", "long")`, func() { serve.Describe("", "Serve runs the service.") })
	if !strings.Contains(message, "app serve") {
		t.Fatalf("the message reads %q, which does not name the command", message)
	}
}

// TestClientRefusesADescribedNode checks that a node already described cannot become a client command.
func TestClientRefusesADescribedNode(t *testing.T) {
	root := declaredTree()
	root.Describe("the app", "")
	message := panicsWith(t, "Client on a described node", func() { root.Client(ClientSpec{}, nil) })
	if !strings.Contains(message, "app") {
		t.Fatalf("the message reads %q, which does not name the command", message)
	}
}
