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
	query      []string
	body       bool
	// stream reports that the operation's success response is
	// text/event-stream, so a call is a push tool call.
	stream bool
}

// call is one tool call: the MCP HTTP request it arrived on, the arguments, the
// SDK handler context the progress notifications must use, the session they
// route through, and the caller's progress token.
type call struct {
	request       *nethttp.Request
	args          json.RawMessage
	ctx           context.Context
	session       *mcpsdk.ServerSession
	progressToken any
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
			query:      built.Query,
			body:       built.Body,
			stream:     built.Stream,
		},
		successMediaType: built.SuccessMediaType,
		tenanted:         built.Tenanted,
	}
}

// handlerFor binds the tool to the MCP request it is called under. While call
// is nil, every call answers the placeholder error result. A push tool call is
// checked for its protocol version and progress token before any replay.
func (t *tool) handlerFor(r *nethttp.Request) mcpsdk.ToolHandler {
	return func(ctx context.Context, request *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		if t.call == nil {
			return &mcpsdk.CallToolResult{
				IsError: true,
				Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "the tool is not available"}},
			}, nil
		}
		c := call{request: r, ctx: ctx, session: request.Session}
		if request.Params != nil {
			c.args = request.Params.Arguments
			c.progressToken = request.Params.GetProgressToken()
		}
		if t.target.stream {
			if refusal := pushCallRefusal(request.ProtocolVersion(), c.progressToken); refusal != "" {
				return errorResult(refusal), nil
			}
		}
		return t.call(c)
	}
}
