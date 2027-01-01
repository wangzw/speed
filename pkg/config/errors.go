package config

import (
	"errors"
	"fmt"
)

// The sentinel errors configuration loading returns during startup. Callers
// tell them apart with errors.Is.
var (
	// ErrMalformedLocator reports a config locator that is not a legal URI, or a
	// shape the selected transport does not serve.
	ErrMalformedLocator = errors.New("config: config locator is malformed")
	// ErrUnknownScheme reports a locator scheme no registered Source answers for.
	ErrUnknownScheme = errors.New("config: no source registered for the locator scheme")
	// ErrUndeterminedFormat reports that the format of the data could not be
	// determined.
	ErrUndeterminedFormat = errors.New("config: format of the primary source could not be determined")
	// ErrUnknownFormat reports a determined format name no registered Format
	// answers for.
	ErrUnknownFormat = errors.New("config: no format registered for the format name")
	// ErrSourceUnavailable reports a Fetch failure.
	ErrSourceUnavailable = errors.New("config: primary source could not be read")
	// ErrMalformedConfig reports data the selected format could not parse, and
	// data that parses but gives one path twice. The path given twice is
	// returned inside a *KeyError; a parse failure is not. The primary source
	// and the host defaults document report every path given twice in one go,
	// together with their other key problems, each in a *KeyError of its own.
	ErrMalformedConfig = errors.New("config: primary source could not be parsed")
	// ErrConfigConflict reports a conflict between two declarations, found while
	// the manifest was collected.
	ErrConfigConflict = errors.New("config: input item declarations conflict")
	// ErrInvalidSchema reports a single declaration that is defective in itself.
	ErrInvalidSchema = errors.New("config: input item declaration is invalid")
	// ErrMalformedCommandLine reports a syntax error the command-line library
	// reported while reading an argument, including a client command's surplus
	// positional. An unknown subcommand is ErrUnknownCommand.
	ErrMalformedCommandLine = errors.New("config: command line is malformed")
	// ErrUnknownCommand reports a command word that names no command of the
	// tree: an unknown subcommand in a command position of a server or grouping
	// command, whose library error carrying the command path stays in the
	// chain; a help topic naming no command; or an unknown word given with
	// --help or -h on a server or grouping command. The completion commands
	// belong to the command-line library and are not classified. A client
	// command has no subcommands, so a surplus positional stays
	// ErrMalformedCommandLine. It carries no KeyError: the command path and the
	// word are in the text.
	ErrUnknownCommand = errors.New("config: unknown command")
	// ErrUnknownKey reports a key the primary source or the command line is not
	// allowed to give. The environment layer does not raise it. This package
	// returns it inside a *KeyError. The primary source and the host defaults
	// document report every such key in one go, each in a *KeyError of its own.
	ErrUnknownKey = errors.New("config: source gave a key it does not accept")
	// ErrTypeMismatch reports a value that cannot be converted to the type of the
	// target field. This package returns it inside a *KeyError.
	ErrTypeMismatch = errors.New("config: value does not convert to the type of the field")
	// ErrMissingRequired reports a required item no source gave a value for.
	// This package returns it inside a *KeyError.
	ErrMissingRequired = errors.New("config: required input item has no value")
	// ErrConstraintViolated reports a leaf value that does not satisfy a value
	// constraint its input item declares. This package returns it inside a
	// *KeyError.
	ErrConstraintViolated = errors.New("config: value does not satisfy a constraint of the input item")
)

// KeyError reports a failure tied to one key, carrying as fields the facts
// that locate it. A failure that names no key, such as a parse failure, carries
// none. Err is the whole error the failure site returns without it, so the
// error text and the errors.Is results are Err's. Decode returns an errors.Join
// of one *KeyError per failing leaf in field order; errors.As finds the first
// one, and a caller that wants every failure walks Unwrap() []error. Validating
// the primary source or the host defaults document reports every key-level
// problem of the document the same way, except that a single problem is
// returned as its *KeyError without a join.
type KeyError struct {
	// Path is the path of the key: the full path a reader's Decode uses, or
	// for a client command the leaf path relative to the carrier struct, on
	// the same basis as an Items key or an Arg.Path. It is empty when the
	// failure names no input item, such as a flag no item declares or --config
	// on a command with only client commands under it.
	Path string
	// Layer is the layer that gave the key or the value: LayerPrimary for the
	// primary source, LayerDefault for the host defaults document or a
	// prototype default, LayerEnvironment for an environment variable
	// (including a container JSON variable), and LayerCommandLine for a flag or
	// a client command's positional. It is 0 for ErrMissingRequired and
	// wherever no layer applies, such as an undeclared path's leaf.
	Layer Layer
	// Expected is the type name of the target field for ErrTypeMismatch and
	// ErrMissingRequired, the type name of the item's type for a flag's refused
	// value, and the requirement text of the violated constraint for
	// ErrConstraintViolated. It is empty for every other failure.
	Expected string
	// Value is the value the source gave, set only for ErrTypeMismatch on an
	// item that is not Sensitive, and for ErrConstraintViolated on an item that
	// is not Sensitive: the converted value for a constraint violation,
	// formatted the way the help output formats a default; for ErrTypeMismatch
	// the text an environment variable, a flag or a positional gave, as given,
	// or a scalar a document gave, formatted with fmt.Sprint. It is empty for a
	// list, map or struct value a document gave, for a variable-length
	// positional argument whose conversion fails, for a Sensitive item, and for
	// every other failure.
	Value string
	// Redacted is true when the failure's input item is known and Sensitive,
	// in which case Value is empty. It is false when no item is known.
	Redacted bool
	// Spelled holds the two spellings of a path a document gives twice, each
	// as a slice of key segments, the earlier one first. It is nil otherwise.
	Spelled [][]string
	// Err is the error the failure site would return without the KeyError. It
	// carries the text and wraps the sentinel and any underlying cause.
	Err error
}

// Error returns Err's text, or a non-empty text naming Path when Err is nil.
func (e *KeyError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("config: key %q has no underlying error", e.Path)
	}
	return e.Err.Error()
}

// Unwrap returns Err, keeping the sentinel and any underlying cause reachable
// through the chain. It returns nil when Err is nil.
func (e *KeyError) Unwrap() error {
	return e.Err
}
