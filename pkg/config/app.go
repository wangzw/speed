package config

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vislake/speed/pkg/core"
)

// App is one program's command tree. The host writes the tree on Root, then
// Execute runs it.
type App struct {
	reg               *core.Registry
	root              *Command
	args              []string
	stdout            io.Writer
	stderr            io.Writer
	executed          bool
	withoutCompletion bool
}

// NewApp starts a command tree over a registry. The tree is empty: the host
// writes it on Root, and the root command is named after the program.
//
// The registry has to hold the config module, which Execute supplies the reader
// to; NewApp panics when it is not there.
func NewApp(reg *core.Registry) *App {
	if reg == nil {
		panic("config: NewApp was given no registry. The tree assembles the modules of a " +
			"registry, which for a program is core.ProcessRegistry")
	}
	if _, registered := reg.Lookup(ModuleName); !registered {
		panic(fmt.Sprintf("config: NewApp was given a registry with no module named %q. Execute "+
			"supplies the reader it loads to that module, so the module is registered first: "+
			"reg.Register(config.Module()). core.ProcessRegistry has it from this package's "+
			"init, and a registry made with core.New does not inherit that", ModuleName))
	}
	return &App{
		reg:    reg,
		root:   &Command{use: programName()},
		args:   processArgs(),
		stdout: os.Stdout,
		stderr: os.Stderr,
	}
}

// Root is the command a run selects when it names no subcommand. What it
// takes in, every command under it takes in too, so its arguments are the
// program's global ones.
func (a *App) Root() *Command { return a.root }

// Execute runs the tree: it assembles the commands, reads the command line,
// loads the configuration of the selected server command, runs the preludes on
// that command's path from the root down, supplies the reader to the config
// module and drives the lifecycle as that command asked; after Drive returns it
// calls the preludes' releases in reverse order. A selected client command
// instead runs its action against its own parsed arguments, loading no
// configuration, running no prelude and driving nothing, and returns the
// action's error as is.
//
// Help, and a command line, primary source, validation or prelude failure, end
// the run before the drive begins and return nil or the error; a help request
// naming no command of the tree is an ErrUnknownCommand failure, not help; a
// prelude's error names the command that declared it and wraps the prelude's
// error. The
// lifecycle is driven once, so a tree is run once.
func (a *App) Execute(ctx context.Context) error {
	if a.executed {
		panic("config: Execute was called twice on one App. A run has one command line and " +
			"drives its registry once; a second command needs a second registry")
	}
	a.executed = true

	l, err := newLoader(a.reg, a.stderr)
	if err != nil {
		return a.reportEarly(err)
	}
	p, err := a.compile(l)
	if err != nil {
		return a.reportEarly(err)
	}

	root := p.root.cmd
	root.SetArgs(a.args)
	root.SetOut(a.stdout)
	root.SetErr(a.stderr)
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		if node, declared := p.byCommand[cmd]; declared && node.decl.client != nil {
			return clientCommandLineError(node, err)
		}
		return l.ClassifyParseError(err, p.collectedAt(cmd))
	})

	// Register every command's arguments before locating any: an unregistered boolean layer swallows the subcommand name as its value.
	for _, node := range p.allNodes() {
		if err := l.BindLayer(node.cmd.PersistentFlags(), node.added(), node.participants); err != nil {
			return a.reportEarly(err)
		}
	}
	p.shadowInheritedFlags()
	if a.withoutCompletion {
		root.CompletionOptions.DisableDefaultCmd = true
		if args, replaced := withoutCompletionArgs(root, a.args); replaced {
			root.SetArgs(args)
		}
	}
	helpCmd := rejectUnknownHelpTopics(root)
	var helpErr error
	interceptUnknownWordWithHelp(p, root, helpCmd, a.stderr, &helpErr)
	if err := root.ExecuteContext(ctx); err != nil {
		return err
	}
	return helpErr
}

// rejectUnknownHelpTopics makes the command-line library's help command reject
// a topic whose words do not name a command path of the tree.
func rejectUnknownHelpTopics(root *cobra.Command) *cobra.Command {
	before := slices.Clone(root.Commands())
	root.InitDefaultHelpCmd()
	var helpCmd *cobra.Command
	for _, cmd := range root.Commands() {
		if cmd.Name() == "help" && !slices.Contains(before, cmd) {
			helpCmd = cmd
			break
		}
	}
	if helpCmd == nil {
		return nil
	}
	helpCmd.Args = func(_ *cobra.Command, args []string) error {
		return unknownHelpTopicError(root, args)
	}
	return helpCmd
}

// unknownHelpTopicError reports words that do not name a command path of the
// tree as ErrUnknownCommand, and nil for words that do.
func unknownHelpTopicError(root *cobra.Command, words []string) error {
	_, rest, err := root.Find(words)
	if err == nil && len(rest) == 0 {
		return nil
	}
	return fmt.Errorf("%w: help topic %q names no command of %q",
		ErrUnknownCommand, strings.Join(words, " "), root.CommandPath())
}

// interceptUnknownWordWithHelp turns a help request on a server or grouping
// command, or on the help command itself, that carries an unknown word into
// the unknown-command failure the same line returns without the help flag,
// instead of printing help.
func interceptUnknownWordWithHelp(p *plan, root, helpCmd *cobra.Command, stderr io.Writer, intercepted *error) {
	if p.root.decl.client != nil {
		return
	}
	help := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if helpCmd != nil && cmd == helpCmd && helpRequested(cmd) {
			if words := cmd.Flags().Args(); len(words) > 0 {
				if err := unknownHelpTopicError(root, words); err != nil {
					//nolint:errcheck // stderr is where a failure is reported; a failed
					// write of the report has nowhere left to be reported to, and the
					// error is returned to the host either way.
					fmt.Fprintln(stderr, cmd.ErrPrefix(), err.Error())
					*intercepted = err
					return
				}
			}
		}
		node, declared := p.byCommand[cmd]
		if declared && node.decl.client == nil && len(args) > 0 && helpRequested(cmd) {
			if words := cmd.Flags().Args(); len(words) > 0 {
				err := cmd.ValidateArgs(slices.Clone(words))
				//nolint:errcheck // stderr is where a failure is reported; a failed
				// write of the report has nowhere left to be reported to, and the
				// error is returned to the host either way.
				fmt.Fprintln(stderr, cmd.ErrPrefix(), err.Error())
				*intercepted = err
				return
			}
		}
		help(cmd, args)
	})
}

func helpRequested(cmd *cobra.Command) bool {
	requested, err := cmd.Flags().GetBool(helpFlag)
	return err == nil && requested
}

func (a *App) reportEarly(err error) error {
	//nolint:errcheck // a.stderr is where a failure is reported; a failed
	// write of the report has nowhere left to be reported to, and the error
	// itself is returned to the host either way.
	fmt.Fprintln(a.stderr, "Error:", err)
	return err
}

func (a *App) run(ctx context.Context, l *loader, p *plan, node *planNode) error {
	locator := locate(l.Manifest(), l.env, p.locator.Value.String(), p.locator.Changed)
	if err := l.ReadPrimary(ctx, locator); err != nil {
		return err
	}
	l.ReportUnclaimed()
	l.ReportSensitive()

	reader := l.ReaderFor(node.participants)
	for _, at := range node.path() {
		if at.decl.prelude == nil {
			continue
		}
		release, err := at.decl.prelude(ctx, reader)
		if err != nil {
			return fmt.Errorf("config: the prelude of %q refused the run: %w", at.decl.path(), err)
		}
		if release != nil {
			// A deferred call per release keeps a panicking release from
			// skipping the ones collected before it.
			defer release()
		}
	}

	a.reg.Supply(reader, ModuleName)

	return a.reg.Drive(ctx, core.Drive{
		Depth:         node.decl.depth,
		Participants:  node.participants,
		DeclaringOnly: node.declarationsForTheDrive(),
		Action:        node.decl.action,
	})
}

// WithArgs sets the command line Execute parses. args is the command line after
// the program name: no program name is included. No arguments and a nil slice
// both mean an empty argument list. It must be called before Execute.
//
// The environment is read once, when Execute begins; a second way in would let
// one layer and another read different environments.
func (a *App) WithArgs(args ...string) *App {
	if args == nil {
		args = []string{}
	}
	a.args = args
	return a
}

// WithStreams sets the writers that receive command output, help and errors.
// Both writers must be non-nil; NewApp defaults them to os.Stdout and
// os.Stderr. It must be called before Execute.
func (a *App) WithStreams(stdout, stderr io.Writer) *App {
	a.stdout = stdout
	a.stderr = stderr
	return a
}

// WithoutCompletion leaves out the completion command and the hidden completion
// request commands the command-line library adds to the tree, so those words are
// handled as any word the root does not declare. It must be called before
// Execute.
// Arguments given through WithArgs must not contain a NUL byte, as an
// operating system's command line never does; such an argument may reach the
// command as the completion request word.
func (a *App) WithoutCompletion() *App {
	a.withoutCompletion = true
	return a
}

func programName() string {
	if len(os.Args) == 0 || os.Args[0] == "" {
		return "app"
	}
	return filepath.Base(os.Args[0])
}

func processArgs() []string {
	if len(os.Args) < 2 {
		return []string{}
	}
	return os.Args[1:]
}
