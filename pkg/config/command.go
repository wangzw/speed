package config

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/vislake/speed/pkg/core"
)

// Action is what a command does once the drive has reached its depth. It runs
// before shutdown begins, and its failure is the failure of the run.
type Action func(ctx context.Context, reg *core.Registry) error

// Prelude is a host step a server command runs between loading and the drive.
// It receives Execute's context and the reader the run is about to supply.
//
// Returning an error ends the run before the drive with that error, wrapped to
// name the declaring command; a release returned together with the error is not
// called. The release returned with a nil error is called once, in reverse
// order of collection, after Drive returns, whatever the drive's outcome, and
// also while a panic from a prelude, from Supply or from the drive unwinds; a
// release that panics does not stop the others, each still called once, and the
// panic then propagates. A nil release has nothing to release.
type Prelude func(ctx context.Context, r Reader) (release func(), err error)

// Command is one command of the tree: which modules this level takes in, which
// commands sit under it, and how far the run drives once it is selected.
//
// The declarations are recorded as written and looked up when Execute assembles
// the tree.
type Command struct {
	use          string
	parent       *Command
	children     []*Command
	include      []string
	includeAll   bool
	declIncludes []declarationInclusion
	depth        core.Stage
	action       Action
	hasDo        bool
	prelude      Prelude
	short        string
	long         string
	described    bool
	client       *clientCommand
}

// mustNotBeClient refuses a declaration on a node Client already made a leaf.
func (c *Command) mustNotBeClient(what string) {
	if c.client == nil {
		return
	}
	panic(fmt.Sprintf("config: %s is a client command, and a client command %s. It is a leaf: "+
		"it takes no subcommands, no modules, no drive depth and no prelude", c.path(), what))
}

func (c *Command) takesInSomething() bool {
	return len(c.include) > 0 || c.includeAll || len(c.declIncludes) > 0
}

// Sub adds a command under this one and returns it. use is the single word that
// selects the command; Sub panics on a word that cannot select one or that a
// sibling already uses.
func (c *Command) Sub(use string) *Command {
	c.mustNotBeClient("cannot take a subcommand")
	if use == "" {
		panic("config: a subcommand of " + c.path() + " was declared with an empty name. The " +
			"name is the word that selects the command on the command line")
	}
	if strings.ContainsFunc(use, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' }) {
		panic(fmt.Sprintf("config: subcommand %q of %s has a space in its name. One command is "+
			"selected by one word; a command under another is written with Sub on it",
			use, c.path()))
	}
	if strings.HasPrefix(use, "-") {
		panic(fmt.Sprintf("config: subcommand %q of %s begins with a dash. A word beginning with "+
			"one is read as an argument and never as a command, so nothing a run could write "+
			"would select this command",
			use, c.path()))
	}
	for _, existing := range c.children {
		if existing.use == use {
			panic(fmt.Sprintf("config: %s declares two subcommands named %q. The name is what "+
				"selects the command, so the second one could never be reached",
				c.path(), use))
		}
	}
	child := &Command{use: use, parent: c}
	c.children = append(c.children, child)
	return child
}

// Describe sets what the help says about this command: short is the line in
// the parent's list of commands, long the body of the command's own help,
// which falls back to short when long is empty.
//
// It panics on a client command, which takes its texts from ClientSpec, on a
// second Describe of the same command, and on an empty short with a non-empty
// long.
func (c *Command) Describe(short, long string) {
	c.mustNotBeClient("takes its texts from ClientSpec")
	if c.described {
		panic(fmt.Sprintf("config: %s declares Describe twice. A command has one line in the "+
			"parent's list and one help body", c.path()))
	}
	if short == "" && long != "" {
		panic(fmt.Sprintf("config: %s declares Describe with an empty short and a non-empty long. "+
			"The parent's list would show a blank for this command", c.path()))
	}
	c.short = short
	c.long = long
	c.described = true
}

// Include takes the named modules into this command, and with them the
// providers of what they require to be constructed. A provider that declares an
// exclusive delivery is not among them. What a level takes in holds for every
// command under it. Naming a module twice takes it in once.
func (c *Command) Include(names ...string) {
	c.mustNotBeClient("cannot take a module in")
	for _, name := range names {
		if name == "" {
			panic("config: " + c.path() + " includes a module under an empty name. A module " +
				"is taken in by the name it registered, which the package that registers " +
				"it exports as a constant")
		}
		if !slices.Contains(c.include, name) {
			c.include = append(c.include, name)
		}
	}
}

// IncludeAll takes every available module into this command. The available set
// is what the host's imports reach, including modules an indirect dependency
// registers. Every name it expands to joins at run level and has to start; a
// command that wants the declarations alone uses IncludeAllDeclarations.
func (c *Command) IncludeAll() {
	c.mustNotBeClient("cannot take a module in")
	c.includeAll = true
}

type declarationInclusion struct {
	names        []string
	all          bool
	withFlags    bool
	allResources bool
}

type collectedModule struct {
	name         string
	withFlags    bool
	allResources bool
}

// Inclusion is what a declaration-level inclusion returns, so that a host can
// adjust it where it was written.
type Inclusion struct {
	cmd *Command
	at  int
}

// IncludeDeclarations takes the named modules into this command for their
// declarations alone.
//
// Such a module is not constructed and its requirements are not expanded. Its
// input items do not reach the command line unless WithFlags says so, and its
// required items are never checked. A name no module registered is
// core.ErrUnknownParticipant.
func (c *Command) IncludeDeclarations(names ...string) *Inclusion {
	c.mustNotBeClient("cannot take a module in")
	for _, name := range names {
		if name == "" {
			panic("config: " + c.path() + " includes a module under an empty name. A module " +
				"is taken in by the name it registered, which the package that registers " +
				"it exports as a constant")
		}
	}
	c.declIncludes = append(c.declIncludes, declarationInclusion{names: slices.Clone(names)})
	return &Inclusion{cmd: c, at: len(c.declIncludes) - 1}
}

// IncludeAllDeclarations takes every available module into this command for its
// declarations alone. It adds nothing to the command line or to a run's
// obligations.
func (c *Command) IncludeAllDeclarations() *Inclusion {
	c.mustNotBeClient("cannot take a module in")
	c.declIncludes = append(c.declIncludes, declarationInclusion{all: true})
	return &Inclusion{cmd: c, at: len(c.declIncludes) - 1}
}

// WithFlags lets the modules of this inclusion reach the command line of the
// command that took them in, and of every command beneath it. It does not make
// them required.
func (i *Inclusion) WithFlags() *Inclusion {
	i.cmd.declIncludes[i.at].withFlags = true
	return i
}

// AllResources puts every declaration the modules of this inclusion make in
// force, overriding the set the consumption point would otherwise read.
func (i *Inclusion) AllResources() *Inclusion {
	i.cmd.declIncludes[i.at].allResources = true
	return i
}

// Do states how far this command drives and what it does on arrival. depth is
// where the lifecycle stops. A second call panics, as does a depth that is not
// one of the stages.
func (c *Command) Do(depth core.Stage, action Action) {
	c.mustNotBeClient("does not drive a lifecycle")
	if c.hasDo {
		panic("config: " + c.path() + " declares Do twice. A command drives to one depth and " +
			"does one thing on arrival")
	}
	if depth > core.StageServe {
		panic(fmt.Sprintf("config: %s drives to stage %d, which is not one of them. The depth "+
			"is a core.Stage constant, StagePrepare through StageServe",
			c.path(), uint8(depth)))
	}
	c.hasDo = true
	c.depth = depth
	c.action = action
}

// Before declares the host step this command runs after the primary source is
// read and before the reader is supplied and the drive starts. A node has at
// most one prelude and must have a server command under it; a second Before, a
// nil prelude and Before on a client command panic.
func (c *Command) Before(p Prelude) {
	c.mustNotBeClient("has no prelude")
	if p == nil {
		panic("config: " + c.path() + " declares Before with a nil prelude. A prelude is a " +
			"function the run calls between loading and the drive, and nil could never run")
	}
	if c.prelude != nil {
		panic("config: " + c.path() + " declares Before twice. A node has one prelude, which " +
			"runs before the drive and hands back one release")
	}
	c.prelude = p
}

func (c *Command) path() string {
	words := []string{c.use}
	for at := c.parent; at != nil; at = at.parent {
		words = append(words, at.use)
	}
	slices.Reverse(words)
	return strings.Join(words, " ")
}
