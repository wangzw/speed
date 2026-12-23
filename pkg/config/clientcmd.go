package config

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// ClientSpec is what a client command accepts: a carrier struct with its
// defaults, the sources and metadata of its leaves, and its positional
// arguments. A client command takes no modules and loads no configuration.
type ClientSpec struct {
	// Short is the one-line description in the parent command's help output, and
	// the command's own help text when Long is empty.
	Short string
	// Long is the body of this command's own help.
	Long string
	// Params is the carrier struct, or a pointer to one. The current value of
	// each field is that field's default, as it is for a Mount.
	Params any
	// Items carries the origins and metadata of the leaves, keyed by path, the
	// way Schema.Items does. A client command has no primary config source, so
	// its items take the command line and the environment only.
	Items map[string]Item
	// Args are the positional arguments, in the order they appear.
	Args []Arg
}

// Arg is one positional argument of a client command.
type Arg struct {
	// Path is the leaf of Params that receives it, relative to the carrier
	// struct.
	Path string
	// Name is the placeholder the help output prints.
	Name string
	// Required makes Decode fail when no positional, flag or environment
	// variable gave the leaf a value.
	Required bool
	// Variadic collects the remaining positionals. Only the last argument may
	// be variadic, and its leaf has to be a list of strings.
	Variadic bool
}

// ClientAction is what a client command does once its command line is parsed.
type ClientAction func(ctx context.Context, in Invocation) error

// Invocation holds the values one run of a client command carries.
type Invocation interface {
	// Decode writes the values of this run into target, which is a non-nil
	// pointer to a struct whose paths are a subset of the command's Params.
	//
	// Like Reader.Decode, it checks every leaf and returns one errors.Join of
	// *KeyError failures in field order, even when there is only one, nil when
	// there is none: ErrMissingRequired when a required leaf took no value from
	// the command line, a positional or the environment, ErrTypeMismatch when a
	// value does not convert to its field, and ErrConstraintViolated when a value
	// violates the constraint its item declares. A sensitive item's value never
	// appears in a failure. When Decode returns an error the content of target is
	// unspecified. A target that is not a non-nil pointer to a struct panics, as
	// Reader.Decode does.
	Decode(target any) error
}

// InvocationLayer reports which layer gave the client command leaf at path its
// value: LayerCommandLine for a positional argument or flag, LayerEnvironment
// for the environment snapshot, and otherwise LayerDefault, the field value in
// Params. It never reports LayerPrimary. It returns only the layer, so a
// Sensitive leaf may be asked about, and it is safe for concurrent use during
// or after the action. path is relative to the carrier struct, like an Items
// key or an Arg.Path. in must be the Invocation this package handed to the
// action and path must be a leaf of that command; a nil or foreign in, or any
// other path, returns layer 0 and an error.
func InvocationLayer(in Invocation, path string) (Layer, error) {
	inv, ok := in.(*invocation)
	if !ok || inv == nil {
		return 0, fmt.Errorf("config: InvocationLayer was given %T, which this package did not "+
			"produce. Pass the Invocation the action received", in)
	}
	item, declared := inv.plan.byPath[path]
	if !declared {
		return 0, fmt.Errorf("config: InvocationLayer was given path %q, which is not a leaf of "+
			"client command %q, so it has no layer to report", path, inv.plan.flags.Name())
	}
	layer, _, _ := inv.source(item)
	return layer, nil
}

type clientCommand struct {
	spec   ClientSpec
	action ClientAction
}

// Client makes this node a client command: a leaf that takes no modules, loads
// no configuration and drives no lifecycle, with arguments and positional
// arguments of its own.
//
// A node that already has subcommands, includes, a drive depth, a prelude or a
// Describe cannot become a client command, and a client command cannot take any
// of them afterwards. These, and declaring Client twice on one node, panic:
// they are programming errors at the call site, like a duplicate subcommand
// name.
func (c *Command) Client(spec ClientSpec, action ClientAction) {
	switch {
	case c.client != nil:
		panic(fmt.Sprintf("config: %s declares Client twice. A command is a client command or a "+
			"server command, and it is declared once", c.path()))
	case len(c.children) > 0:
		panic(fmt.Sprintf("config: %s already has subcommands, and Client makes the node a leaf. "+
			"Declare the client command on a node that has none", c.path()))
	case c.takesInSomething():
		panic(fmt.Sprintf("config: %s already includes modules, and a client command takes none "+
			"in. Declare the client command on a node that includes nothing", c.path()))
	case c.hasDo:
		panic(fmt.Sprintf("config: %s already declares Do, and a client command drives nothing. "+
			"Declare the client command on a node without a drive depth", c.path()))
	case c.prelude != nil:
		panic(fmt.Sprintf("config: %s already declares Before, and a client command takes no "+
			"prelude. Declare the client command on a node without a prelude", c.path()))
	case c.described:
		panic(fmt.Sprintf("config: %s already declares Describe, and a client command takes its "+
			"texts from ClientSpec. Declare the client command on a node that has not been "+
			"described", c.path()))
	}
	c.client = &clientCommand{spec: spec, action: action}
}

// validateClients checks every client command's specification against the full
// manifest and records the environment variable names the commands claim.
func validateClients(m *manifest, c *Command) error {
	var claimed []*manifestItem
	if err := validateClientNodes(m, c, &claimed); err != nil {
		return err
	}
	for _, leaf := range claimed {
		if leaf.envName != "" && leaf.item.Origins.has(OriginEnv) {
			m.clientEnv[leaf.envName] = leaf
		}
	}
	return nil
}

func validateClientNodes(m *manifest, c *Command, claimed *[]*manifestItem) error {
	if c.client != nil {
		leaves, err := validateClient(m, c)
		if err != nil {
			return err
		}
		*claimed = append(*claimed, leaves...)
		return nil
	}
	for _, child := range c.children {
		if err := validateClientNodes(m, child, claimed); err != nil {
			return err
		}
	}
	return nil
}

// validateClient returns the leaves of the command that take their value from
// the command line or the environment.
func validateClient(m *manifest, c *Command) ([]*manifestItem, error) {
	spec := c.client.spec
	label := c.path()
	leaves, err := expandSchema(label, Schema{
		Mounts: []Mount{{Value: spec.Params}},
		Items:  spec.Items,
	}, "")
	if err != nil {
		return nil, err
	}
	bound, err := validateClientArgs(label, leaves, spec.Args)
	if err != nil {
		return nil, err
	}
	declared := make([]*manifestItem, 0, len(leaves))
	for _, leaf := range leaves {
		_, inItems := spec.Items[leaf.path]
		if _, inArg := bound[leaf.path]; inArg {
			if inItems {
				return nil, fmt.Errorf("%w: client command %q declares %q in Items and also binds it "+
					"to a positional argument. A leaf takes its value from one of the two, not "+
					"both", ErrInvalidSchema, label, leaf.path)
			}
			continue
		}
		if !inItems {
			return nil, fmt.Errorf("%w: client command %q gives the leaf %q no source. Every leaf is "+
				"either an Items entry or the target of a positional argument",
				ErrInvalidSchema, label, leaf.path)
		}
		if err := validateClientLeaf(label, leaf); err != nil {
			return nil, err
		}
		declared = append(declared, leaf)
	}
	if err := validateClientFlags(label, declared); err != nil {
		return nil, err
	}
	return declared, validateClientEnvNames(m, label, declared)
}

// validateClientArgs checks the positional arguments and returns the leaf each
// one binds.
func validateClientArgs(label string, leaves []*manifestItem, args []Arg) (map[string]*manifestItem, error) {
	byPath := make(map[string]*manifestItem, len(leaves))
	for _, leaf := range leaves {
		byPath[leaf.path] = leaf
	}
	bound := make(map[string]*manifestItem, len(args))
	sawOptional := false
	for i, arg := range args {
		if arg.Name == "" {
			return nil, fmt.Errorf("%w: client command %q binds the positional argument for %q "+
				"with no Name. The name is the placeholder the help output prints",
				ErrInvalidSchema, label, arg.Path)
		}
		if _, twice := bound[arg.Path]; twice {
			return nil, fmt.Errorf("%w: client command %q binds the leaf %q to two positional "+
				"arguments. Each leaf takes at most one", ErrInvalidSchema, label, arg.Path)
		}
		leaf, matched := byPath[arg.Path]
		if !matched {
			return nil, fmt.Errorf("%w: client command %q binds a positional argument to %q, "+
				"which is no leaf of Params. The path is relative to the carrier struct, as an "+
				"Items key is to the namespace", ErrInvalidSchema, label, arg.Path)
		}
		bound[arg.Path] = leaf
		if arg.Required && sawOptional {
			return nil, fmt.Errorf("%w: client command %q puts the required positional %q after "+
				"an optional one. The command line fills positionals in order, so the required "+
				"one could never be told apart from an optional value",
				ErrInvalidSchema, label, arg.Name)
		}
		if !arg.Required {
			sawOptional = true
		}
		if arg.Variadic {
			if i != len(args)-1 {
				return nil, fmt.Errorf("%w: client command %q makes the positional %q variadic "+
					"and does not put it last. A variadic argument collects everything left, so "+
					"nothing can follow it", ErrInvalidSchema, label, arg.Name)
			}
			if leaf.kind != kindStringList {
				return nil, fmt.Errorf("%w: client command %q makes the positional %q variadic, "+
					"and its leaf %q is %s. A variadic argument collects a list of strings",
					ErrInvalidSchema, label, arg.Name, leaf.path, typeName(leaf.typ))
			}
			continue
		}
		if leaf.kind != kindScalar {
			return nil, fmt.Errorf("%w: client command %q binds the positional %q to the leaf "+
				"%q, which is %s rather than a scalar. A positional argument carries one value, "+
				"and a container has no form on the command line",
				ErrInvalidSchema, label, arg.Name, leaf.path, typeName(leaf.typ))
		}
	}
	return bound, nil
}

func validateClientLeaf(label string, leaf *manifestItem) error {
	origins := leaf.item.Origins
	if origins == 0 {
		return fmt.Errorf("%w: client command %q gives %q no Origins. A client command has only "+
			"the command line and the environment, so the item states which of the two it takes",
			ErrInvalidSchema, label, leaf.path)
	}
	if origins&^(OriginFlag|OriginEnv) != 0 {
		return fmt.Errorf("%w: client command %q gives %q the origins %s. A client command takes "+
			"no primary config source, so its items take the command line, the environment, or "+
			"both", ErrInvalidSchema, label, leaf.path, originNames(origins))
	}
	if origins.has(OriginEnv) && leaf.item.EnvName == "" {
		return fmt.Errorf("%w: client command %q takes %q from the environment but pins no "+
			"EnvName. A client command derives no environment variable name",
			ErrInvalidSchema, label, leaf.path)
	}
	return nil
}

func validateClientFlags(label string, leaves []*manifestItem) error {
	long := make(map[string]string, len(leaves))
	short := make(map[string]string, len(leaves))
	for _, leaf := range leaves {
		if !leaf.item.Origins.has(OriginFlag) {
			continue
		}
		name := leaf.item.FlagName
		if name == helpFlag {
			return fmt.Errorf("%w: client command %q gives %q the command-line name %q, and the "+
				"command-line library provides it on every command. Choose another name",
				ErrInvalidSchema, label, leaf.path, name)
		}
		if other, taken := long[name]; taken {
			return fmt.Errorf("%w: client command %q declares the command-line name %q twice, "+
				"for %q and %q. Names need only be unique on this command, but they have to be "+
				"unique there", ErrInvalidSchema, label, name, other, leaf.path)
		}
		long[name] = leaf.path
		if leaf.item.FlagShort == "" {
			continue
		}
		if leaf.item.FlagShort == helpShort {
			return fmt.Errorf("%w: client command %q gives %q the command-line short name %q, "+
				"and the command-line library provides it on every command as the short name of "+
				"--%s. Choose another short name", ErrInvalidSchema, label, leaf.path, leaf.item.FlagShort, helpFlag)
		}
		if other, taken := short[leaf.item.FlagShort]; taken {
			return fmt.Errorf("%w: client command %q declares the command-line short name %q "+
				"twice, for %q and %q. Short names need only be unique on this command, but they "+
				"have to be unique there", ErrInvalidSchema, label, leaf.item.FlagShort, other, leaf.path)
		}
		short[leaf.item.FlagShort] = leaf.path
	}
	return nil
}

func validateClientEnvNames(m *manifest, label string, leaves []*manifestItem) error {
	for _, leaf := range leaves {
		name := leaf.item.EnvName
		if name == "" || !leaf.item.Origins.has(OriginEnv) {
			continue
		}
		if m.host.Prefix != "" && name == locatorEnvName(m.host.Prefix) {
			return fmt.Errorf("%w: client command %q reads %s for %q, the name this module "+
				"reserves for the config locator. Rename the item or read another name with "+
				"EnvName", ErrConfigConflict, label, name, leaf.path)
		}
		if other, taken := m.byEnv[name]; taken {
			return fmt.Errorf("%w: client command %q reads the environment variable %s for %q, "+
				"and module %q already reads it for %q. Environment variable names declared by "+
				"server commands are global", ErrConfigConflict, label, name, leaf.path, other.module, other.path)
		}
	}
	return nil
}

// clientPlan is what one client command needs at run time: the leaves of its
// carrier struct, the leaf each positional argument binds, the declaration, and
// its own argument set, which no ancestor contributes to.
type clientPlan struct {
	spec   ClientSpec
	byPath map[string]*manifestItem
	argAt  map[string]int
	// flags are the command's own arguments and the help argument. They are the
	// program's own set when the client command is the root, and are parsed by
	// runClient otherwise.
	flags     *pflag.FlagSet
	flagUsage string
	// manual reports whether the command sits under another, so runClient parses its argument set.
	manual bool
}

func clientUse(decl *Command, spec ClientSpec) string {
	use := decl.use
	for _, arg := range spec.Args {
		switch {
		case arg.Variadic:
			use += " " + arg.Name + "..."
		case arg.Required:
			use += " " + arg.Name
		default:
			use += " [" + arg.Name + "]"
		}
	}
	return use
}

// clientArgs rejects only positionals the declaration does not name. A missing
// one is not a command-line defect: Decode reports it when the action reads the
// value.
func clientArgs(decl *Command, spec ClientSpec) cobra.PositionalArgs {
	if variadic(spec) {
		return cobra.ArbitraryArgs
	}
	return func(_ *cobra.Command, args []string) error {
		return clientPositionals(decl, spec, args)
	}
}

func clientPositionals(decl *Command, spec ClientSpec, args []string) error {
	if variadic(spec) || len(args) <= len(spec.Args) {
		return nil
	}
	return fmt.Errorf("%w: client command %q takes %d positional argument(s), and the "+
		"command line gave %d. The arguments it accepts are the ones its declaration names",
		ErrMalformedCommandLine, decl.path(), len(spec.Args), len(args))
}

func variadic(spec ClientSpec) bool {
	return len(spec.Args) > 0 && spec.Args[len(spec.Args)-1].Variadic
}

// newClientFlags builds a client command's own argument set: the flags its items
// declare and the help flag. No flag of a command above it is added.
func newClientFlags(decl *Command, leaves []*manifestItem) *pflag.FlagSet {
	flags := pflag.NewFlagSet(decl.path(), pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	for _, leaf := range leaves {
		if !leaf.item.Origins.has(OriginFlag) {
			continue
		}
		value, noOptDefVal := newFlagValue(leaf)
		flags.AddFlag(&pflag.Flag{
			Name:        leaf.item.FlagName,
			Shorthand:   leaf.item.FlagShort,
			Usage:       flagUsage(leaf, true),
			Value:       value,
			DefValue:    value.String(),
			NoOptDefVal: noOptDefVal,
		})
	}
	flags.BoolP(helpFlag, helpShort, false, "help for "+decl.path())
	return flags
}

// clientHelp renders a client command's own help: its description, its usage
// line with the positional placeholders and its own flags only.
func clientHelp(node *planNode) func(*cobra.Command, []string) {
	return func(cmd *cobra.Command, _ []string) {
		plan := node.clientPlan
		var help strings.Builder
		description := plan.spec.Long
		if description == "" {
			description = plan.spec.Short
		}
		if description != "" {
			help.WriteString(description)
			help.WriteString("\n\n")
		}
		help.WriteString("Usage:\n  ")
		help.WriteString(cmd.UseLine())
		help.WriteString("\n")
		if plan.flagUsage != "" {
			help.WriteString("\nFlags:\n")
			help.WriteString(plan.flagUsage)
		}
		//nolint:errcheck // help goes to the command's output; a failed write
		// has nowhere left to be reported to.
		fmt.Fprint(cmd.OutOrStdout(), help.String())
	}
}

func (a *App) runClient(ctx context.Context, l *loader, node *planNode, args []string) error {
	plan := node.clientPlan
	positionals := args
	if plan.manual {
		if err := plan.flags.Parse(args); err != nil {
			return clientCommandLineError(node, err)
		}
		if help, _ := plan.flags.GetBool(helpFlag); help {
			return node.cmd.Help()
		}
		positionals = plan.flags.Args()
		if err := clientPositionals(node.decl, plan.spec, positionals); err != nil {
			return err
		}
	}
	action := node.decl.client.action
	if action == nil {
		return nil
	}
	return action(ctx, &invocation{plan: plan, l: l, args: positionals})
}

// invocation is one run's values: the parsed argument set, the positional
// arguments and the environment snapshot Execute took.
type invocation struct {
	plan *clientPlan
	l    *loader
	args []string
}

var _ Invocation = (*invocation)(nil)

func (in *invocation) Decode(target any) error {
	v := reflect.ValueOf(target)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		panic(fmt.Sprintf("config: Decode was given %T, and it writes into a non-nil pointer to "+
			"a struct. Pass the address of a carrier struct shaped like the command's Params", target))
	}
	v = v.Elem()
	if v.Kind() != reflect.Struct {
		panic(fmt.Sprintf("config: Decode was given %T, which points at %s, and it writes into "+
			"a struct. Pass the address of a carrier struct shaped like the command's Params",
			target, v.Kind()))
	}
	return errors.Join(walkStruct(&clientResolver{in: in}, v, "", []reflect.Type{v.Type()})...)
}

type clientResolver struct{ in *invocation }

// leaf resolves one field: the command line or a positional first, then the
// environment, then the value the field already holds.
func (r *clientResolver) leaf(path string, fv reflect.Value) error {
	item, declared := r.in.plan.byPath[path]
	if !declared {
		return nil
	}
	layer, raw, given := r.in.source(item)
	if !given {
		if r.in.required(item) {
			err := fmt.Errorf("%w: %q is required and the command line, the positional arguments "+
				"and the environment gave it no value. The field value in the carrier struct does "+
				"not count", ErrMissingRequired, path)
			return &KeyError{
				Path:     path,
				Expected: typeName(fv.Type()),
				Redacted: item.item.Sensitive,
				Err:      err,
			}
		}
		if meansUnset(reflect.ValueOf(item.def)) {
			return nil
		}
		raw = item.def
	}
	if !fv.CanSet() {
		return nil
	}
	if item.kind == kindContainer {
		if !given {
			if err := convert(item, path, raw, fv); err != nil {
				return clientConversionError(item, path, layer, fv.Type(), raw, err)
			}
			return checkConstraints(item, path, fv, layer, layerOrigin(item, layer))
		}
		text, isText := raw.(string)
		if !isText {
			err := fmt.Errorf("%w: %q takes a container, and only an environment variable can "+
				"give it a value", ErrTypeMismatch, path)
			return clientConversionError(item, path, layer, fv.Type(), raw, err)
		}
		if err := envContainer(item, text, fv); err != nil {
			return clientConversionError(item, path, layer, fv.Type(), raw, err)
		}
		return checkConstraints(item, path, fv, layer, layerOrigin(item, layer))
	}
	if err := convert(item, path, raw, fv); err != nil {
		return clientConversionError(item, path, layer, fv.Type(), raw, err)
	}
	return checkConstraints(item, path, fv, layer, layerOrigin(item, layer))
}

func clientConversionError(item *manifestItem, path string, layer Layer, typ reflect.Type, raw any, err error) error {
	ke := &KeyError{
		Path:     path,
		Layer:    layer,
		Expected: typeName(typ),
		Err:      err,
	}
	if item.item.Sensitive {
		ke.Redacted = true
		return ke
	}
	if errors.Is(err, ErrTypeMismatch) {
		ke.Value = scalarText(raw)
	}
	return ke
}

// source resolves one leaf in priority order: a positional argument, its flag,
// the environment snapshot, then the Params field value. It returns that layer
// and the raw value; given is false when the value is the field value in Params.
func (in *invocation) source(item *manifestItem) (Layer, any, bool) {
	if at, bound := in.plan.argAt[item.path]; bound {
		if in.plan.spec.Args[at].Variadic {
			if len(in.args) > at {
				return LayerCommandLine, slices.Clone(in.args[at:]), true
			}
			return LayerDefault, nil, false
		}
		if at < len(in.args) {
			return LayerCommandLine, in.args[at], true
		}
		return LayerDefault, nil, false
	}
	if item.item.Origins.has(OriginFlag) {
		if flag := in.plan.flags.Lookup(item.item.FlagName); flag != nil && flag.Changed {
			return LayerCommandLine, flag.Value.String(), true
		}
	}
	if item.item.Origins.has(OriginEnv) && item.envName != "" {
		if text, set := in.l.env[item.envName]; set {
			return LayerEnvironment, text, true
		}
	}
	return LayerDefault, nil, false
}

func (in *invocation) required(item *manifestItem) bool {
	if at, bound := in.plan.argAt[item.path]; bound {
		return in.plan.spec.Args[at].Required
	}
	return item.item.Required
}

// clientCommandLineError classifies a parse failure of a client command's own
// argument set.
func clientCommandLineError(node *planNode, err error) error {
	var unknown *pflag.NotExistError
	if errors.As(err, &unknown) {
		written := "--" + unknown.GetSpecifiedName()
		if unknown.GetSpecifiedShortnames() != "" {
			written = "-" + unknown.GetSpecifiedName()
		}
		return &KeyError{
			Layer: LayerCommandLine,
			Err: fmt.Errorf("%w: client command %q has no argument %s. It runs no module and loads "+
				"no configuration, so it accepts only the arguments it declares, and none from a "+
				"command above it", ErrUnknownKey, node.decl.path(), written),
		}
	}
	var missing *pflag.ValueRequiredError
	if errors.As(err, &missing) {
		return fmt.Errorf("%w: %w", ErrMalformedCommandLine, err)
	}
	var syntax *pflag.InvalidSyntaxError
	if errors.As(err, &syntax) {
		return fmt.Errorf("%w: %w", ErrMalformedCommandLine, err)
	}
	var bad *pflag.InvalidValueError
	if errors.As(err, &bad) {
		item := clientFlagItem(node, bad.GetFlag().Name)
		if item != nil && item.item.Sensitive {
			return &KeyError{
				Path:     item.path,
				Layer:    LayerCommandLine,
				Expected: typeName(item.typ),
				Redacted: true,
				Err: fmt.Errorf("%w: client command %q gives --%s a value it does not take, for %q. "+
					"The value is not repeated here, since the item is sensitive",
					ErrTypeMismatch, node.decl.path(), item.item.FlagName, item.path),
			}
		}
		ke := &KeyError{
			Layer: LayerCommandLine,
			Value: bad.GetValue(),
			Err:   fmt.Errorf("%w: %w", ErrTypeMismatch, err),
		}
		if item != nil {
			ke.Path = item.path
			ke.Expected = typeName(item.typ)
		}
		return ke
	}
	return err
}

func clientFlagItem(node *planNode, name string) *manifestItem {
	if node.clientPlan == nil || name == "" {
		return nil
	}
	for _, item := range node.clientPlan.byPath {
		if item.item.FlagName == name {
			return item
		}
	}
	return nil
}
