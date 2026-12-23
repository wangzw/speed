package mcp

import (
	"context"
	"encoding/json"
	nethttp "net/http"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/mcp/manifest"
	"github.com/vislake/speed/pkg/tenant"
)

const jsonMediaType = "application/json"

// tool is one tool a server offers, built once from an exported operation and
// read-only after Init.
type tool struct {
	def              *mcpsdk.Tool
	target           target
	successMediaType string
	tenanted         bool
	catalog          tenant.Catalog
	call             func(call) (*mcpsdk.CallToolResult, error)
}

// target is the operation a tool replays: the endpoint and absolute path
// template its Spec gives, and the parameters the tool's arguments fill.
type target struct {
	module     string
	endpoint   string
	method     string
	path       string
	pathParams []string
	remainder  string
	query      []string
	body       bool
}

// call is one tool call: the MCP HTTP request it arrived on and the arguments
// the client sent.
type call struct {
	request *nethttp.Request
	args    json.RawMessage
}

// runtimeTool wraps a manifest tool into the runtime tool used by the server.
func runtimeTool(built manifest.Tool) *tool {
	return &tool{
		def: built.Definition,
		target: target{
			module:     built.Module,
			endpoint:   built.Endpoint,
			method:     built.Method,
			path:       built.Path,
			pathParams: built.PathParams,
			remainder:  built.PathRemainder,
			query:      built.Query,
			body:       built.Body,
		},
		successMediaType: built.SuccessMediaType,
		tenanted:         built.Tenanted,
	}
}

// handlerFor binds the tool to the MCP request it is called under. While call
// is nil, every call answers the placeholder error result.
func (t *tool) handlerFor(r *nethttp.Request) mcpsdk.ToolHandler {
	return func(_ context.Context, request *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		if t.call == nil {
			return &mcpsdk.CallToolResult{
				IsError: true,
				Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "the tool is not available"}},
			}, nil
		}
		c := call{request: r}
		if request.Params != nil {
			c.args = request.Params.Arguments
		}
		return t.call(c)
	}
}
