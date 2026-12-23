package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/vislake/speed/pkg/core"
)

// locatorUsage is what the reserved argument says about itself; its back-quoted word is the placeholder the command-line library prints.
const locatorUsage = "the `LOCATOR` of the primary config source, written as a URI"

type planNode struct {
	decl   *Command
	cmd    *cobra.Command
	parent *planNode
	// participants is the drive's set, deduplicated and in name order; an empty set is an empty slice, never nil.
	participants  []string
	declaringOnly []collectedModule
	// clientPlan is set on a client node and nil on a server command.
	clientPlan *clientPlan
}

type plan struct {
	root      *planNode
	byCommand map[*cobra.Command]*planNode
	locator   *pflag.Flag
}

func (a *App) compile(l *loader) (*plan, error) {
	if err := validateClients(l.Manifest(), a.root); err != nil {
		return nil, err
	}
	mods := a.reg.Modules()
	p := &plan{byCommand: make(map[*cobra.Command]*planNode)}

	root, err := a.assemble(l, p, a.root, nil, mods)
	if err != nil {
		return nil, err
	}
	p.root = root

	if root.decl.client == nil && hasLoadingCommand(root.decl) {
		root.cmd.PersistentFlags().String(locatorFlag, "", locatorUsage)
		p.locator = root.cmd.PersistentFlags().Lookup(locatorFlag)
		p.withholdLocatorFromClientOnlyGroups()
	}
	return p, nil
}

func hasLoadingCommand(decl *Command) bool {
	if decl.hasDo {
		return true
	}
	for _, child := range decl.children {
		if hasLoadingCommand(child) {
			return true
		}
	}
	return false
}

// withholdLocatorFromClientOnlyGroups shadows the inherited persistent --config
// on a grouping command whose subtree holds no loading command, so help and
// completion leave it out and RunE refuses it as an unknown key.
func (p *plan) withholdLocatorFromClientOnlyGroups() {
	for _, node := range p.allNodes() {
		if hasLoadingCommand(node.decl) {
			continue
		}
		path := node.decl.path()
		node.cmd.Flags().String(locatorFlag, "", "")
		_ = node.cmd.Flags().MarkHidden(locatorFlag)
		node.cmd.RunE = func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed(locatorFlag) {
				return &KeyError{
					Layer: LayerCommandLine,
					Err: fmt.Errorf("%w: %s has no argument --%s. Neither it nor any command under it "+
						"loads configuration", ErrUnknownKey, path, locatorFlag),
				}
			}
			return cmd.Help()
		}
	}
}

func (a *App) assemble(l *loader, p *plan, decl *Command, parent *planNode, mods []core.Module) (*planNode, error) {
	if decl.client != nil {
		return a.assembleClient(l, p, decl, parent)
	}
	if decl.prelude != nil && !hasLoadingCommand(decl) {
		return nil, fmt.Errorf("config: command %q declares Before, but its subtree holds no server "+
			"command. A prelude runs before the drive of a server command selected under its "+
			"node; one with no server command under it could never run", decl.path())
	}
	participants, declaringOnly, err := a.setsOf(decl, parent, mods)
	if err != nil {
		return nil, err
	}
	node := &planNode{
		decl:          decl,
		parent:        parent,
		participants:  participants,
		declaringOnly: declaringOnly,
	}
	node.cmd = &cobra.Command{
		Use:          decl.use,
		Short:        decl.short,
		Long:         decl.long,
		Args:         noCommandArgs,
		SilenceUsage: true,
	}
	switch {
	case decl.hasDo:
		node.cmd.RunE = func(cmd *cobra.Command, _ []string) error {
			return a.run(cmd.Context(), l, p, node)
		}
	case len(decl.children) > 0:
		node.cmd.RunE = func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		}
	default:
		return nil, fmt.Errorf("config: command %q says nothing about what it does. A command "+
			"with no subcommands under it is one a run can select, so it states how far it "+
			"drives and what it does on arrival, with Do", decl.path())
	}
	p.byCommand[node.cmd] = node

	for _, child := range decl.children {
		childNode, err := a.assemble(l, p, child, node, mods)
		if err != nil {
			return nil, err
		}
		node.cmd.AddCommand(childNode.cmd)
	}
	return node, nil
}

// noCommandArgs classifies a positional word as ErrUnknownCommand while keeping
// the command-line library's word and command path in the error text.
func noCommandArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrUnknownCommand, cobra.NoArgs(cmd, args))
}

// assembleClient builds the leaf of a client command: its own argument set, its
// positional arguments and the action that replaces the loading and the drive.
func (a *App) assembleClient(l *loader, p *plan, decl *Command, parent *planNode) (*planNode, error) {
	spec := decl.client.spec
	leaves, err := expandSchema(decl.path(), Schema{
		Mounts: []Mount{{Value: spec.Params}},
		Items:  spec.Items,
	}, "")
	if err != nil {
		return nil, err
	}
	client := &clientPlan{
		spec:   spec,
		byPath: make(map[string]*manifestItem, len(leaves)),
		argAt:  make(map[string]int, len(spec.Args)),
		manual: parent != nil,
	}
	for _, leaf := range leaves {
		client.byPath[leaf.path] = leaf
	}
	for at, arg := range spec.Args {
		client.argAt[arg.Path] = at
	}
	client.flags = newClientFlags(decl, leaves)
	client.flagUsage = client.flags.FlagUsages()

	node := &planNode{
		decl:         decl,
		parent:       parent,
		participants: []string{},
		clientPlan:   client,
	}
	node.cmd = &cobra.Command{
		Use:                   clientUse(decl, spec),
		Short:                 spec.Short,
		Long:                  spec.Long,
		SilenceUsage:          true,
		DisableFlagsInUseLine: true,
	}
	node.cmd.Flags().AddFlagSet(client.flags)
	if client.manual {
		// cobra merges an ancestor's persistent flags into a command before
		// parsing it, so this command parses its own argument set in runClient.
		node.cmd.DisableFlagParsing = true
		node.cmd.Args = cobra.ArbitraryArgs
	} else {
		node.cmd.Args = clientArgs(decl, spec)
	}
	node.cmd.SetHelpFunc(clientHelp(node))
	node.cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return a.runClient(cmd.Context(), l, node, args)
	}
	p.byCommand[node.cmd] = node
	return node, nil
}

// shadowInheritedFlags gives a nested client command a hidden flag for every
// persistent flag an ancestor declares. The command never parses these, and
// they only keep the completion machinery from offering an ancestor's flag
// that the client command rejects.
func (p *plan) shadowInheritedFlags() {
	for _, node := range p.byCommand {
		if node.clientPlan == nil || !node.clientPlan.manual {
			continue
		}
		for parent := node.cmd.Parent(); parent != nil; parent = parent.Parent() {
			parent.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
				if node.cmd.Flags().Lookup(flag.Name) != nil {
					return
				}
				node.cmd.Flags().Bool(flag.Name, false, "")
				_ = node.cmd.Flags().MarkHidden(flag.Name)
			})
		}
	}
}

func (a *App) setsOf(decl *Command, parent *planNode, mods []core.Module) (
	participants []string, declaringOnly []collectedModule, err error,
) {
	var runSeeds []string
	if parent != nil {
		runSeeds = slices.Clone(parent.participants)
	}
	runSeeds = append(runSeeds, includedAt(decl, mods)...)

	participants, err = a.reg.Closure(runSeeds)
	if err != nil {
		if errors.Is(err, core.ErrUnknownParticipant) {
			return nil, nil, fmt.Errorf("config: command %q includes a module that is "+
				"not registered: %w", decl.path(), err)
		}
		return nil, nil, err
	}

	mine := declarationsAt(decl, mods)
	for _, d := range mine {
		if _, registered := a.reg.Lookup(d.name); !registered {
			return nil, nil, fmt.Errorf("config: command %q includes a module that is "+
				"not registered: %w: %q", decl.path(), core.ErrUnknownParticipant, d.name)
		}
	}

	running := make(map[string]bool, len(participants))
	for _, name := range participants {
		running[name] = true
	}

	if len(mine) == 0 && parent != nil {
		declaringOnly = withoutRunning(parent.declaringOnly, running)
	} else {
		var seeds []collectedModule
		if parent != nil {
			seeds = slices.Clone(parent.declaringOnly)
		}
		declaringOnly = withoutRunning(append(seeds, mine...), running)
	}

	return participants, declaringOnly, nil
}

func withoutRunning(declared []collectedModule, running map[string]bool) []collectedModule {
	out := make([]collectedModule, 0, len(declared))
	for _, d := range declared {
		if !running[d.name] {
			out = append(out, d)
		}
	}
	return out
}

func declarationsAt(c *Command, mods []core.Module) []collectedModule {
	var out []collectedModule
	for _, inc := range c.declIncludes {
		names := inc.names
		if inc.all {
			names = make([]string, len(mods))
			for i, m := range mods {
				names[i] = m.Name
			}
		}
		for _, name := range names {
			out = append(out, collectedModule{
				name:         name,
				withFlags:    inc.withFlags,
				allResources: inc.allResources,
			})
		}
	}
	return out
}

func includedAt(c *Command, mods []core.Module) []string {
	if !c.includeAll {
		return slices.Clone(c.include)
	}
	names := make([]string, len(mods))
	for i, m := range mods {
		names[i] = m.Name
	}
	return names
}

func (p *plan) allNodes() []*planNode {
	var out []*planNode
	if p.root.decl.client == nil {
		out = append(out, p.root)
	}
	for at := 0; at < len(out); at++ {
		for _, child := range out[at].cmd.Commands() {
			if node, declared := p.byCommand[child]; declared && node.decl.client == nil {
				out = append(out, node)
			}
		}
	}
	return out
}

func (n *planNode) path() []*planNode {
	var out []*planNode
	for at := n; at != nil; at = at.parent {
		out = append(out, at)
	}
	slices.Reverse(out)
	return out
}

func (n *planNode) added() []string {
	if n.decl.client != nil {
		return nil
	}
	if n.parent == nil {
		return n.flagModules()
	}
	above := make(map[string]bool)
	aboveRuns := make(map[string]bool, len(n.parent.participants))
	for _, name := range n.parent.participants {
		aboveRuns[name] = true
	}
	runs := make(map[string]bool, len(n.participants))
	for _, name := range n.participants {
		runs[name] = true
	}
	for _, name := range n.parent.flagModules() {
		if aboveRuns[name] || !runs[name] {
			above[name] = true
		}
	}
	out := make([]string, 0, len(n.flagModules()))
	for _, name := range n.flagModules() {
		if !above[name] {
			out = append(out, name)
		}
	}
	return out
}

func (n *planNode) declarationsForTheDrive() []core.Declaration {
	out := make([]core.Declaration, 0, len(n.declaringOnly))
	for _, d := range n.declaringOnly {
		out = append(out, core.Declaration{Name: d.name, AllResources: d.allResources})
	}
	return out
}

// completionRequestPlaceholder stands in for a completion request word while the command-line library selects a command.
// Its leading NUL keeps it from matching a declared command name, and parsing restores it by value because an OS command line cannot contain NUL.
const completionRequestPlaceholder = "\x00without-completion"

// withoutCompletionArgs replaces a completion request word in the root's command
// position with completionRequestPlaceholder and wraps root.Args and the root's
// flag values to restore the word before validation, so the command-line library
// adds no request command the run can select and the root handles the word as
// undeclared.
func withoutCompletionArgs(root *cobra.Command, args []string) ([]string, bool) {
	if root.Args == nil {
		return nil, false
	}
	// Merge the root's persistent flags so the scan sees the same flag set cobra's command search does.
	_ = root.LocalFlags()
	flags := root.Flags()

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return nil, false
		case strings.HasPrefix(arg, "--") && !strings.Contains(arg, "=") && !flagHasOptionalValue(flags, arg[2:], false):
			if len(args)-i-1 <= 1 {
				return nil, false
			}
			i++
		case strings.HasPrefix(arg, "-") && !strings.Contains(arg, "=") && len(arg) == 2 && !flagHasOptionalValue(flags, arg[1:], true):
			if len(args)-i-1 <= 1 {
				return nil, false
			}
			i++
		case arg != "" && !strings.HasPrefix(arg, "-"):
			if !selectsCompletionRequest(root, arg) {
				return nil, false
			}
			word := arg
			out := slices.Clone(args)
			out[i] = completionRequestPlaceholder
			restore := root.Args
			root.Args = func(cmd *cobra.Command, got []string) error {
				for at, positional := range got {
					if positional == completionRequestPlaceholder {
						got[at] = word
					}
				}
				return restore(cmd, got)
			}
			protectFlagValues(root, word)
			return out, true
		}
	}
	return nil, false
}

// selectsCompletionRequest reports whether the command-line library would select
// its hidden completion request command for word under the current matching globals.
func selectsCompletionRequest(root *cobra.Command, word string) bool {
	prefixMatches := 0
	for _, child := range root.Commands() {
		if commandNameMatches(child.Name(), word) || child.HasAlias(word) {
			return false
		}
		if cobra.EnablePrefixMatching && commandHasNameOrAliasPrefix(child, word) {
			prefixMatches++
		}
	}
	if commandNameMatches(cobra.ShellCompRequestCmd, word) ||
		commandNameMatches(cobra.ShellCompNoDescRequestCmd, word) {
		return true
	}
	requestPrefixMatch := false
	if cobra.EnablePrefixMatching &&
		(strings.HasPrefix(cobra.ShellCompRequestCmd, word) ||
			strings.HasPrefix(cobra.ShellCompNoDescRequestCmd, word)) {
		prefixMatches++
		requestPrefixMatch = true
	}
	return requestPrefixMatch && prefixMatches == 1
}

func commandNameMatches(name, word string) bool {
	if cobra.EnableCaseInsensitive {
		return strings.EqualFold(name, word)
	}
	return name == word
}

func commandHasNameOrAliasPrefix(cmd *cobra.Command, prefix string) bool {
	if strings.HasPrefix(cmd.Name(), prefix) {
		return true
	}
	for _, alias := range cmd.Aliases {
		if strings.HasPrefix(alias, prefix) {
			return true
		}
	}
	return false
}

// protectFlagValues translates completionRequestPlaceholder to word for every
// root flag, because pflag's short-option clusters may consume the substituted
// token as an option value.
func protectFlagValues(root *cobra.Command, word string) {
	root.Flags().VisitAll(func(flag *pflag.Flag) {
		flag.Value = protectedFlagValue{inner: flag.Value, word: word}
	})
}

type protectedFlagValue struct {
	inner pflag.Value
	word  string
}

func (v protectedFlagValue) String() string { return v.inner.String() }
func (v protectedFlagValue) Type() string   { return v.inner.Type() }

func (v protectedFlagValue) Set(s string) error {
	if s == completionRequestPlaceholder {
		s = v.word
	}
	return v.inner.Set(s)
}

func flagHasOptionalValue(flags *pflag.FlagSet, name string, shorthand bool) bool {
	var flag *pflag.Flag
	if shorthand {
		flag = flags.ShorthandLookup(name[:1])
	} else {
		flag = flags.Lookup(name)
	}
	return flag != nil && flag.NoOptDefVal != ""
}

func (p *plan) collectedAt(cmd *cobra.Command) []string {
	node, declared := p.byCommand[cmd]
	if !declared {
		return nil
	}
	out := make([]string, 0, len(node.declaringOnly))
	for _, d := range node.declaringOnly {
		out = append(out, d.name)
	}
	return out
}

func (n *planNode) flagModules() []string {
	if n.decl.client != nil {
		return nil
	}
	out := slices.Clone(n.participants)
	for _, d := range n.declaringOnly {
		if d.withFlags {
			out = append(out, d.name)
		}
	}
	slices.Sort(out)
	return out
}
