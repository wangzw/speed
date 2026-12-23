// Package manifest builds MCP tool definitions from exported operations in
// http.Spec fragments and filters them by the tools an assembly can offer. It
// is pure: it reads no registry or capability, touches no lifecycle, registers
// no module and mutates no package-level state.
package manifest

import (
	"errors"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tool is one MCP tool built from an exported operation together with the
// facts its caller needs to replay it and to decide whether to offer it. A
// caller treats Definition and the returned Tool as read-only.
type Tool struct {
	// Definition is the freshly built MCP tool definition; never nil.
	Definition *mcpsdk.Tool
	// Module is the name of the module that declared the operation's Spec.
	Module string
	// Endpoint is the Spec's target endpoint.
	Endpoint string
	// Method is the operation's upper-case HTTP method.
	Method string
	// Path is the absolute path template from Spec.ResolvePath.
	Path string
	// PathParams are the path parameter names in template order.
	PathParams []string
	// PathRemainder is the name of the path parameter that may contain "/",
	// which the fragment marks with x-speed-path-remainder, or "" when no
	// parameter is marked.
	PathRemainder string
	// Query are the query parameter names in fragment declaration order.
	Query []string
	// Body reports that the operation takes a JSON request body.
	Body bool
	// SuccessMediaType is the lower-case base media type of the success
	// response: "application/json" when at least one 2xx response declares a
	// body, and "" when every 2xx response is bodiless.
	SuccessMediaType string
	// Tenanted reports that the tool is tenant-addressed.
	Tenanted bool
}

// Server is one configured MCP server with the tools built for it.
type Server struct {
	// Name is the configured server name.
	Name string
	// Tools are the tools the server receives, in encounter order.
	Tools []Tool
}

// Options carries the assembly facts Build needs.
type Options struct {
	// DeclaredEndpoints are the endpoint names the assembly declares.
	DeclaredEndpoints []string
	// TenantResolvingEndpoints are the endpoint names that resolve a tenant; a
	// tool whose Spec targets one is tenant-addressed.
	TenantResolvingEndpoints []string
	// Servers are the configured server names. Every distinct name yields a
	// Server in the result.
	Servers []string
	// CheckEndpoint, when non-nil, decides whether a Spec may target its
	// endpoint. A non-nil error fails Build wrapped in the unknown-endpoint
	// outer text. When nil, Build checks membership in DeclaredEndpoints.
	CheckEndpoint func(endpoint string) error
	// OnUnknownServer is called once for each server an exported extension
	// names that Servers does not configure. It may be nil.
	OnUnknownServer func(module, operation, server string)
}

// Offering describes the tenant capability an assembly can provide.
type Offering struct {
	// TenantedReason, when non-empty, withholds every tenant-addressed tool
	// under this reason and leaves PathReason unused.
	TenantedReason string
	// PathReason decides one tenant-addressed tool: a non-empty answer
	// withholds the tool under that reason, and an empty answer keeps it. A
	// nil PathReason keeps every tenant-addressed tool.
	PathReason func(method, path string, pathParams []string) string
}

// Dropped is a group of tools withheld by FilterForOffering under one reason.
type Dropped struct {
	// Reason is why the tools were withheld.
	Reason string
	// Tools are the withheld tool names in ascending order; a name dropped on
	// two servers appears twice.
	Tools []string
}

// The sentinel errors this package produces. A caller tells the classes apart
// with errors.Is, and the text locates the cause and states the fixing action.
var (
	// ErrUnsupportedOperation reports an exported operation that cannot be
	// built as a tool: a parameter read from a header or cookie or from an
	// unknown location, a non-JSON request body or success response, a success
	// response that is missing, carries a non-JSON body or answers
	// text/event-stream, a query parameter that is not a scalar or an array of
	// scalars, a parameter named "body" or a name shared by a path and a query
	// parameter, an operation identifier that is not a tool name, an operation
	// identifier declared more than once, a
	// tenant-addressed operation that lets the caller name the tenant, a path
	// item or a $ref the reader does not resolve, a schema that carries its own
	// $defs or a $ref outside the component schemas, path parameters that do not
	// match the path template, a schema the SDK refuses at registration, a
	// malformed x-speed-mcp extension or a malformed x-speed-path-remainder
	// marker. The text names the module, the operation identifier and the fault.
	ErrUnsupportedOperation = errors.New("mcp: an exported operation cannot be a tool")

	// ErrToolConflict reports two tools of the same name on one server, whether
	// from two modules or from one operation exported twice. The text names the
	// server, the tool and the two declaring modules.
	ErrToolConflict = errors.New("mcp: two tools on one server share a name")

	// ErrUnknownOperation reports that no operation in the handed fragments has
	// the identifier BuildOperation was given.
	ErrUnknownOperation = errors.New("mcp: no operation has this identifier")
)
