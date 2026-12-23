package config

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
)

func newUnknownCommandApp(t *testing.T, args ...string) (*App, *strings.Builder, *strings.Builder, *bool) {
	t.Helper()
	reg := treeRegistry(t, &treeRun{}, nil)
	ran := new(bool)
	a, stdout, stderr := treeApp(reg, args...)
	serve := a.Root().Sub("serve")
	serve.Include("cache")
	serve.Do(core.StagePrepare, func(context.Context, *core.Registry) error {
		*ran = true
		return nil
	})
	group := a.Root().Sub("group")
	group.Sub("sub").Do(core.StagePrepare, func(context.Context, *core.Registry) error {
		*ran = true
		return nil
	})
	params := struct {
		Project string
		Text    string
	}{}
	a.Root().Sub("greet").Client(ClientSpec{
		Short:  "greet a project",
		Params: &params,
		Items:  map[string]Item{"project": {Origins: OriginFlag, FlagName: "project"}},
		Args:   []Arg{{Path: "text", Name: "TEXT"}},
	}, func(context.Context, Invocation) error {
		*ran = true
		return nil
	})
	return a, stdout, stderr, ran
}

// TestUnknownSubcommandWrapsErrUnknownCommand checks that a word in a server command position fails as ErrUnknownCommand and drives nothing.
func TestUnknownSubcommandWrapsErrUnknownCommand(t *testing.T) {
	for _, c := range []struct {
		name   string
		args   []string
		word   string
		path   string
		rootDo bool
	}{
		{"a word on the server root", []string{"nosuch"}, "nosuch", "app", false},
		{"a word under a grouping command", []string{"group", "nosuch"}, "nosuch", "app group", false},
		{"a word after a leaf server command", []string{"serve", "extra"}, "extra", "app serve", false},
		{"a word on a root with Do and no children", []string{"extra"}, "extra", "app", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var a *App
			var stdout, stderr *strings.Builder
			var ran *bool
			if c.rootDo {
				ran = new(bool)
				stdout, stderr = &strings.Builder{}, &strings.Builder{}
				a = NewApp(treeRegistry(t, &treeRun{}, nil)).WithArgs(c.args...).WithStreams(stdout, stderr)
				a.root.use = "app"
				a.Root().Do(core.StagePrepare, func(context.Context, *core.Registry) error {
					*ran = true
					return nil
				})
			} else {
				a, stdout, stderr, ran = newUnknownCommandApp(t, c.args...)
			}
			err := executesWithoutPanicking(t, a)
			if !errors.Is(err, ErrUnknownCommand) {
				t.Fatalf("the unknown word returned %v, want ErrUnknownCommand", err)
			}
			wantText := fmt.Sprintf("unknown command %q for %q", c.word, c.path)
			if !strings.Contains(err.Error(), wantText) {
				t.Errorf("the failure reads %q, which does not carry cobra's %q", err, wantText)
			}
			if !strings.Contains(stderr.String(), "Error:") {
				t.Errorf("the diagnostics read %q, which carry no Error: report", stderr)
			}
			if stdout.Len() != 0 {
				t.Errorf("the failed run wrote %q to stdout", stdout)
			}
			if *ran {
				t.Error("the registry was driven although the command word names no command")
			}
		})
	}
}

// TestUnknownHelpTopicFailsAsUnknownCommand checks that a help topic naming no command path fails as ErrUnknownCommand without writing help.
func TestUnknownHelpTopicFailsAsUnknownCommand(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
	}{
		{"no such command", []string{"help", "nosuch"}},
		{"no such command with --help", []string{"help", "nosuch", "--help"}},
		{"no such command with -h before it", []string{"help", "-h", "nosuch"}},
		{"an extra word after a server command", []string{"help", "serve", "extra"}},
		{"an extra word after a server command with -h", []string{"help", "serve", "extra", "-h"}},
		{"no such command under a group", []string{"help", "group", "nosuch"}},
		{"an extra word after a client command", []string{"help", "greet", "extra"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, stdout, _, ran := newUnknownCommandApp(t, c.args...)
			err := executesWithoutPanicking(t, a)
			if !errors.Is(err, ErrUnknownCommand) {
				t.Fatalf("the help topic returned %v, want ErrUnknownCommand", err)
			}
			if stdout.Len() != 0 {
				t.Errorf("the unknown help topic wrote %q to stdout", stdout)
			}
			for _, word := range c.args[1:] {
				if strings.HasPrefix(word, "-") {
					continue
				}
				if !strings.Contains(err.Error(), word) {
					t.Errorf("the failure reads %q, which does not name %q", err, word)
				}
			}
			if !strings.Contains(err.Error(), "app") {
				t.Errorf("the failure reads %q, which does not name the root command", err)
			}
			if *ran {
				t.Error("the registry was driven although the help topic names no command")
			}
		})
	}
}

// TestUnknownHelpTopicWithHelpFlagFailsLikeTheRunWithoutIt checks that a help request naming an unknown topic fails the same way with a help flag as without it, printing no help.
func TestUnknownHelpTopicWithHelpFlagFailsLikeTheRunWithoutIt(t *testing.T) {
	for _, c := range []struct {
		name     string
		without  []string
		withHelp []string
	}{
		{"long help after the topic", []string{"help", "nosuch"}, []string{"help", "nosuch", "--help"}},
		{"short help before the topic", []string{"help", "nosuch"}, []string{"help", "-h", "nosuch"}},
		{"short help after an extra word", []string{"help", "serve", "extra"}, []string{"help", "serve", "extra", "-h"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			plain, plainOut, plainErr, _ := newUnknownCommandApp(t, c.without...)
			errPlain := executesWithoutPanicking(t, plain)
			help, helpOut, helpErr, _ := newUnknownCommandApp(t, c.withHelp...)
			errHelp := executesWithoutPanicking(t, help)
			if errPlain == nil || errHelp == nil {
				t.Fatalf("without help returned %v and with help returned %v, want both to fail", errPlain, errHelp)
			}
			if !errors.Is(errHelp, ErrUnknownCommand) {
				t.Errorf("with help the failure %v is not ErrUnknownCommand", errHelp)
			}
			if errHelp.Error() != errPlain.Error() {
				t.Errorf("with help the failure reads %q, want %q", errHelp, errPlain)
			}
			if helpOut.String() != plainOut.String() || helpOut.Len() != 0 {
				t.Errorf("with help stdout reads %q, want nothing like %q", helpOut, plainOut)
			}
			if helpErr.String() != plainErr.String() {
				t.Errorf("with help stderr reads %q, want %q", helpErr, plainErr)
			}
		})
	}
}

// TestKnownHelpTopicWithHelpFlagKeepsItsOutput checks that a known help topic given with --help keeps the output it had before unknown help topics were classified.
func TestKnownHelpTopicWithHelpFlagKeepsItsOutput(t *testing.T) {
	const want = "Help provides help for any command in the application.\n" +
		"Simply type app help [path to command] for full details.\n\n" +
		"Usage:\n  app help [command] [flags]\n\n" +
		"Flags:\n  -h, --help[=true|false]   help for help\n\n" +
		"Global Flags:\n      --config LOCATOR   the LOCATOR of the primary config source, written as a URI\n"
	for _, c := range []struct {
		name string
		args []string
	}{
		{"the help command itself", []string{"help", "--help"}},
		{"a server command", []string{"help", "serve", "--help"}},
		{"a client command", []string{"help", "greet", "--help"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, stdout, _, ran := newUnknownCommandApp(t, c.args...)
			if err := executesWithoutPanicking(t, a); err != nil {
				t.Fatalf("asking for help returned %v", err)
			}
			if stdout.String() != want {
				t.Errorf("the help reads %q, want %q", stdout, want)
			}
			if *ran {
				t.Error("the registry was driven although the run only asked for help")
			}
		})
	}
}

// TestHelpTopicCompletionStillWorks checks that the help command's argument completion still offers the tree's commands.
func TestHelpTopicCompletionStillWorks(t *testing.T) {
	a, stdout, stderr, _ := newUnknownCommandApp(t, "__complete", "help", "")
	if err := executesWithoutPanicking(t, a); err != nil {
		t.Fatalf("completion returned %v", err)
	}
	const want = "completion\tGenerate the autocompletion script for the specified shell\n" +
		"greet\tgreet a project\n" +
		"group\n" +
		"help\tHelp about any command\n" +
		"serve\n" +
		":4\n"
	if stdout.String() != want {
		t.Errorf("help topic completion reads %q, want %q", stdout, want)
	}
	const wantStderr = "Completion ended with directive: ShellCompDirectiveNoFileComp\n"
	if stderr.String() != wantStderr {
		t.Errorf("help topic completion diagnostics read %q, want %q", stderr, wantStderr)
	}
}

// TestKnownHelpTopicsPrintHelp checks that help for the root and for a command path of the tree prints that command's help and returns nil.
func TestKnownHelpTopicsPrintHelp(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"the root", []string{"help"}, "serve"},
		{"a server command", []string{"help", "serve"}, "serve"},
		{"a command under a group", []string{"help", "group", "sub"}, "sub"},
		{"a client command", []string{"help", "greet"}, "greet a project"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, stdout, _, ran := newUnknownCommandApp(t, c.args...)
			if err := executesWithoutPanicking(t, a); err != nil {
				t.Fatalf("asking for help returned %v", err)
			}
			if !strings.Contains(stdout.String(), c.want) {
				t.Errorf("the help reads %q, which does not mention %q", stdout, c.want)
			}
			if *ran {
				t.Error("the registry was driven although the run only asked for help")
			}
		})
	}
}

// TestUnknownWordWithHelpFailsLikeTheRunWithoutIt checks that an unknown word given with a help flag on a server or grouping command fails with the same error and streams as the command without the help flag.
func TestUnknownWordWithHelpFailsLikeTheRunWithoutIt(t *testing.T) {
	for _, c := range []struct {
		name     string
		without  []string
		withHelp []string
	}{
		{"long help on the root", []string{"nosuch"}, []string{"nosuch", "--help"}},
		{"short help on the root", []string{"nosuch"}, []string{"nosuch", "-h"}},
		{"help after a group's unknown word", []string{"group", "nosuch"}, []string{"group", "nosuch", "--help"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			plain, plainOut, plainErr, _ := newUnknownCommandApp(t, c.without...)
			errPlain := executesWithoutPanicking(t, plain)
			help, helpOut, helpErr, _ := newUnknownCommandApp(t, c.withHelp...)
			errHelp := executesWithoutPanicking(t, help)
			if errPlain == nil || errHelp == nil {
				t.Fatalf("without help returned %v and with help returned %v, want both to fail", errPlain, errHelp)
			}
			if errHelp.Error() != errPlain.Error() {
				t.Errorf("with help the failure reads %q, want %q", errHelp, errPlain)
			}
			if helpOut.String() != plainOut.String() {
				t.Errorf("with help stdout reads %q, want %q", helpOut, plainOut)
			}
			if helpErr.String() != plainErr.String() {
				t.Errorf("with help stderr reads %q, want %q", helpErr, plainErr)
			}
			if !errors.Is(errHelp, ErrUnknownCommand) {
				t.Errorf("with help the failure %v is not ErrUnknownCommand", errHelp)
			}
		})
	}
}

// TestCompletionCommandUnderWithoutCompletionIsUnknown checks that WithoutCompletion makes the completion command an unknown command with and without --help, while the default keeps completion help.
func TestCompletionCommandUnderWithoutCompletionIsUnknown(t *testing.T) {
	t.Run("completion without --help", func(t *testing.T) {
		a, _, _, _ := newUnknownCommandApp(t, "completion")
		a.WithoutCompletion()
		err := executesWithoutPanicking(t, a)
		if !errors.Is(err, ErrUnknownCommand) {
			t.Fatalf("completion returned %v, want ErrUnknownCommand", err)
		}
	})
	t.Run("completion with --help", func(t *testing.T) {
		a, stdout, _, _ := newUnknownCommandApp(t, "completion", "--help")
		a.WithoutCompletion()
		err := executesWithoutPanicking(t, a)
		if !errors.Is(err, ErrUnknownCommand) {
			t.Fatalf("completion --help returned %v, want ErrUnknownCommand", err)
		}
		if stdout.Len() != 0 {
			t.Errorf("completion --help wrote %q to stdout, want nothing", stdout)
		}
	})
	t.Run("the default keeps completion help", func(t *testing.T) {
		a, stdout, _, _ := newUnknownCommandApp(t, "completion", "--help")
		if err := executesWithoutPanicking(t, a); err != nil {
			t.Fatalf("asking the completion command for help returned %v", err)
		}
		if !strings.Contains(stdout.String(), "Generate the autocompletion script") {
			t.Errorf("the completion help reads %q", stdout)
		}
	})
}

// TestWithoutCompletionHelpRequestsFailLikeTheRunWithoutHelp checks that a help request on an undeclared completion word or the completion command fails as ErrUnknownCommand with the same streams and text as the same line without the help flag, and never leaks the completion request placeholder.
func TestWithoutCompletionHelpRequestsFailLikeTheRunWithoutHelp(t *testing.T) {
	for _, c := range []struct {
		name     string
		without  []string
		withHelp []string
	}{
		{"long help after a completion request", []string{"__complete"}, []string{"__complete", "--help"}},
		{"short help after a completion request", []string{"__complete"}, []string{"__complete", "-h"}},
		{"long help after a no-description request", []string{"__completeNoDesc"}, []string{"__completeNoDesc", "--help"}},
		{"short help before a completion request", []string{"__complete"}, []string{"-h", "__complete"}},
		{"long help after the completion command", []string{"completion", "bash"}, []string{"completion", "bash", "--help"}},
		{"short help before the completion command", []string{"completion"}, []string{"-h", "completion"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			plain, plainOut, plainErr, _ := newUnknownCommandApp(t, c.without...)
			plain.WithoutCompletion()
			errPlain := executesWithoutPanicking(t, plain)
			help, helpOut, helpErr, _ := newUnknownCommandApp(t, c.withHelp...)
			help.WithoutCompletion()
			errHelp := executesWithoutPanicking(t, help)
			if errPlain == nil || errHelp == nil {
				t.Fatalf("without help returned %v and with help returned %v, want both to fail", errPlain, errHelp)
			}
			if !errors.Is(errHelp, ErrUnknownCommand) {
				t.Errorf("with help the failure %v is not ErrUnknownCommand", errHelp)
			}
			if strings.ContainsRune(errHelp.Error(), '\x00') || strings.Contains(errHelp.Error(), completionRequestPlaceholder) {
				t.Errorf("with help the failure reads %q, carrying the completion request placeholder", errHelp)
			}
			if errHelp.Error() != errPlain.Error() {
				t.Errorf("with help the failure reads %q, want %q", errHelp, errPlain)
			}
			if helpOut.String() != plainOut.String() || helpOut.Len() != 0 {
				t.Errorf("with help stdout reads %q, want nothing like %q", helpOut, plainOut)
			}
			if helpErr.String() != plainErr.String() {
				t.Errorf("with help stderr reads %q, want %q", helpErr, plainErr)
			}
		})
	}
}

// TestClientCommandsStayOutsideUnknownCommandClassification checks that a client command's surplus positional stays ErrMalformedCommandLine, a client-command root takes a word as a positional, and a client command prints help.
func TestClientCommandsStayOutsideUnknownCommandClassification(t *testing.T) {
	t.Run("a surplus positional stays ErrMalformedCommandLine", func(t *testing.T) {
		a, _, _, _ := newUnknownCommandApp(t, "greet", "one", "two")
		err := executesWithoutPanicking(t, a)
		if !errors.Is(err, ErrMalformedCommandLine) {
			t.Fatalf("the surplus positional returned %v, want ErrMalformedCommandLine", err)
		}
		if errors.Is(err, ErrUnknownCommand) {
			t.Fatalf("the surplus positional returned %v, which also matches ErrUnknownCommand", err)
		}
	})
	t.Run("a client-command root takes a word as a positional", func(t *testing.T) {
		reg := treeRegistry(t, &treeRun{}, nil)
		params := struct{ Text string }{}
		var got struct{ Text string }
		a, _, _ := treeApp(reg, "nosuch")
		a.Root().Client(ClientSpec{
			Params: &params,
			Args:   []Arg{{Path: "text", Name: "TEXT", Required: true}},
		}, func(_ context.Context, in Invocation) error { return in.Decode(&got) })
		if err := executesWithoutPanicking(t, a); err != nil {
			t.Fatalf("the client root run failed: %v", err)
		}
		if got.Text != "nosuch" {
			t.Errorf("the client root read %q, want the word it was given", got.Text)
		}
	})
	t.Run("a client command prints its help", func(t *testing.T) {
		a, stdout, _, ran := newUnknownCommandApp(t, "greet", "--help")
		if err := executesWithoutPanicking(t, a); err != nil {
			t.Fatalf("asking a client command for help returned %v", err)
		}
		if !strings.Contains(stdout.String(), "greet a project") {
			t.Errorf("the help reads %q, which does not carry the command's description", stdout)
		}
		if *ran {
			t.Error("the client action ran although the run only asked for help")
		}
	})
}
