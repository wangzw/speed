package http

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// Tool declares that an operation is offered as an MCP tool to one or more MCP
// servers. A hint left nil takes the default for the operation's method; see
// Extension.
type Tool struct {
	// Servers names the MCP servers that offer the tool. At least one is
	// required, and each must match ^[a-z][a-z0-9-]*$.
	Servers []string
	// Description explains the tool to a model. Empty falls back to the
	// operation's own description.
	Description string
	// ReadOnly reports that the tool does not change state. Nil is true for GET
	// and false for every other method.
	ReadOnly *bool
	// Destructive reports that the tool may delete or overwrite existing data.
	// Nil is true for DELETE and false for every other method.
	Destructive *bool
	// Idempotent reports that repeating the call has no additional effect. Nil
	// is true for GET, PUT and DELETE and false for every other method.
	Idempotent *bool
	// OpenWorld reports that the tool interacts with entities outside this
	// system. Nil leaves the hint undeclared.
	OpenWorld *bool
}

// ExportTool marks the operation as an MCP tool offered to the servers t names.
// It stores a copy of t when it is called, so mutating t afterwards does not
// change the declaration, and each application stores a fresh copy, so
// operations built from one option do not share a tool.
func ExportTool(t Tool) OperationOption {
	clone := cloneToolPtr(&t)
	return func(o *operationOptions) { o.tool = cloneToolPtr(clone) }
}

// ToolExtensionKey is the OpenAPI operation extension an exported tool is written under.
const ToolExtensionKey = "x-speed-mcp"

// ToolExtension is the JSON shape of the x-speed-mcp extension: a Tool with its
// hints resolved against the operation's method.
type ToolExtension struct {
	// Servers names the MCP servers that offer the tool.
	Servers []string `json:"servers"`
	// Description explains the tool to a model; empty lets the reader fall back
	// to the operation's own description.
	Description string `json:"description,omitempty"`
	// ReadOnly reports that the tool does not change state.
	ReadOnly bool `json:"read_only"`
	// Destructive reports that the tool may delete or overwrite existing data.
	Destructive bool `json:"destructive"`
	// Idempotent reports that repeating the call has no additional effect.
	Idempotent bool `json:"idempotent"`
	// OpenWorld reports that the tool interacts with entities outside this
	// system; nil leaves the hint undeclared.
	OpenWorld *bool `json:"open_world,omitempty"`
}

// Extension resolves t's hints for an operation of the given HTTP method, which
// is matched case-insensitively. An explicit hint wins over the method default;
// OpenWorld stays nil when it is unset.
func (t Tool) Extension(method string) ToolExtension {
	method = strings.ToUpper(method)
	readOnly := method == http.MethodGet
	if t.ReadOnly != nil {
		readOnly = *t.ReadOnly
	}
	destructive := method == http.MethodDelete
	if t.Destructive != nil {
		destructive = *t.Destructive
	}
	idempotent := method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete
	if t.Idempotent != nil {
		idempotent = *t.Idempotent
	}
	return ToolExtension{
		Servers:     slices.Clone(t.Servers),
		Description: t.Description,
		ReadOnly:    readOnly,
		Destructive: destructive,
		Idempotent:  idempotent,
		OpenWorld:   cloneBool(t.OpenWorld),
	}
}

var toolServerName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// validateTool panics when Servers is empty or a server name does not match
// ^[a-z][a-z0-9-]*$.
func validateTool(tool *Tool) {
	if tool == nil {
		return
	}
	if len(tool.Servers) == 0 {
		panic("http: the operation exports a tool with no servers; declare at least one")
	}
	for _, server := range tool.Servers {
		if !toolServerName.MatchString(server) {
			panic(fmt.Sprintf("http: the operation exports a tool to the server %q, "+
				"which is not a lowercase letter followed by lowercase letters, digits or hyphens", server))
		}
	}
}

func cloneToolPtr(t *Tool) *Tool {
	if t == nil {
		return nil
	}
	clone := *t
	clone.Servers = slices.Clone(t.Servers)
	clone.ReadOnly = cloneBool(t.ReadOnly)
	clone.Destructive = cloneBool(t.Destructive)
	clone.Idempotent = cloneBool(t.Idempotent)
	clone.OpenWorld = cloneBool(t.OpenWorld)
	return &clone
}

func cloneBool(value *bool) *bool {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}
