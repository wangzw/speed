package mcp

import "errors"

// The sentinel errors this module produces. A caller tells the classes apart
// with errors.Is, and the text locates the cause and states the fixing action.
var (
	// ErrInvalidConfig reports a value error read out of configuration: a server
	// name that is not in the domain, a missing endpoint or path, a path gin
	// would rewrite, that carries a dynamic or percent-encoded segment or a
	// character no literal route path admits, a non-positive result cap, a key
	// inside a server entry that names none of the entry's fields, or a path
	// another module already declares that Init would open over.
	ErrInvalidConfig = errors.New("mcp: invalid configuration value")

	// ErrInvalidInstructions reports an Instructions declaration that cannot be
	// used: a Server that is not a server name, or a Text with nothing in it. The
	// text names the declaring module and the fault.
	ErrInvalidInstructions = errors.New("mcp: instructions are not usable")
)
