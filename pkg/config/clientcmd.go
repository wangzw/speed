package config

import (
	"context"
	"fmt"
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
	// It returns ErrMissingRequired when a required leaf took no value from the
	// command line, a positional or the environment, and ErrTypeMismatch when a
	// value does not convert to its field. A target that is not a non-nil
	// pointer to a struct panics, as Reader.Decode does.
	Decode(target any) error
}

type clientCommand struct {
	spec   ClientSpec
	action ClientAction
}

// Client makes this node a client command: a leaf that takes no modules, loads
// no configuration and drives no lifecycle, with arguments and positional
// arguments of its own.
//
// A node that already has subcommands, includes or a drive depth cannot become
// a client command, and a client command cannot take any of them afterwards.
// These, and declaring Client twice on one node, panic: they are programming
// errors at the call site, like a duplicate subcommand name.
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
	}
	c.client = &clientCommand{spec: spec, action: action}
}

// validateClients checks every client command's specification against the full
// manifest. It runs from Execute, in the phase of the other schema checks,
// because a client environment variable name is judged against the whole
// manifest and that manifest is complete only there.
func validateClients(m *manifest, c *Command) error {
	if c.client != nil {
		return validateClient(m, c)
	}
	for _, child := range c.children {
		if err := validateClients(m, child); err != nil {
			return err
		}
	}
	return nil
}

func validateClient(m *manifest, c *Command) error {
	spec := c.client.spec
	label := c.path()
	leaves, err := expandSchema(label, Schema{
		Mounts: []Mount{{Value: spec.Params}},
		Items:  spec.Items,
	}, "")
	if err != nil {
		return err
	}
	bound, err := validateClientArgs(label, leaves, spec.Args)
	if err != nil {
		return err
	}
	declared := make([]*manifestItem, 0, len(leaves))
	for _, leaf := range leaves {
		_, inItems := spec.Items[leaf.path]
		if _, inArg := bound[leaf.path]; inArg {
			if inItems {
				return fmt.Errorf("%w: client command %q declares %q in Items and also binds it "+
					"to a positional argument. A leaf takes its value from one of the two, not "+
					"both", ErrInvalidSchema, label, leaf.path)
			}
			continue
		}
		if !inItems {
			return fmt.Errorf("%w: client command %q gives the leaf %q no source. Every leaf is "+
				"either an Items entry or the target of a positional argument",
				ErrInvalidSchema, label, leaf.path)
		}
		if err := validateClientLeaf(label, leaf); err != nil {
			return err
		}
		declared = append(declared, leaf)
	}
	if err := validateClientFlags(label, declared); err != nil {
		return err
	}
	return validateClientEnvNames(m, label, declared)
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
