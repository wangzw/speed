package mcp

import (
	"errors"

	"github.com/vislake/speed/pkg/mcp/manifest"
)

// The sentinel errors this module produces. A caller tells the classes apart
// with errors.Is, and the text locates the cause and states the fixing action.
var (
	// ErrInvalidConfig reports a value error read out of configuration: a server
	// name that is not in the domain, a missing endpoint or path, a path gin
	// would rewrite, that carries a dynamic or percent-encoded segment or a
	// character no literal route path admits, a non-positive result cap or event
	// cap, a key inside a server entry that names none of the entry's fields, or
	// a path another module already declares that Init would open over.
	ErrInvalidConfig = errors.New("mcp: invalid configuration value")

	// ErrInvalidInstructions reports an Instructions declaration that cannot be
	// used: a Server that is not a server name, or a Text with nothing in it. The
	// text names the declaring module and the fault.
	ErrInvalidInstructions = errors.New("mcp: instructions are not usable")

	// ErrInvalidEventType reports an event type declaration that cannot be used:
	// an empty or duplicate name, an empty description, Arguments or Payload
	// that is not a usable JSON Schema of type object, an x-mcp-header
	// annotation in Arguments, an empty or unknown guard or one that cannot be
	// replayed or is not a GET with a JSON answer or whose required parameter
	// Arguments lacks, a declared type without a source, or a source registered
	// when it is nil, undeclared, repeated, before Init or from Start on. The
	// text names the module and the event type.
	ErrInvalidEventType = errors.New("mcp: an event type is not usable")

	// ErrUnsupportedOperation reports an exported operation that cannot be
	// built as a tool: a parameter read from a header or cookie or from an
	// unknown location, a non-JSON request body or success response, a success
	// response missing or carrying a non-JSON body other than the one
	// text/event-stream response that builds a push tool, a query parameter
	// that is not a scalar or an array of scalars, a parameter named "body" or a
	// name shared by a path and a query parameter, an operation identifier that
	// is not a tool name, an operation identifier declared more than once, a
	// tenant-addressed operation that lets the caller name the tenant, a path
	// item or a $ref the reader does not resolve, a schema that carries its own
	// $defs or a $ref outside the component schemas, path parameters that do not
	// match the path template, a schema the SDK refuses at registration, or a
	// malformed x-speed-mcp extension. The text names the module, the operation
	// identifier and the fault.
	ErrUnsupportedOperation = manifest.ErrUnsupportedOperation

	// ErrToolConflict reports two tools of the same name on one server, whether
	// from two modules or from one operation exported twice. The text names the
	// server, the tool and the two declaring modules.
	ErrToolConflict = manifest.ErrToolConflict
)
