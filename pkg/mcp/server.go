package mcp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	nethttp "net/http"
	"runtime/debug"

	"github.com/gin-gonic/gin"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/log"
)

// implementationVersion reports the version this module gives the MCP server in
// the initialize answer: the host binary's main module version as the Go
// toolchain records it, or "(devel)" for an unversioned build and when no build
// information is available.
func implementationVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" {
		return "(devel)"
	}
	return info.Main.Version
}

// tool is one tool a server offers.
type tool struct {
	// def is the tool as tools/list reports it.
	def *mcpsdk.Tool
}

// handlerFor binds the tool to the request it is called under.
func (t *tool) handlerFor(*nethttp.Request) mcpsdk.ToolHandler {
	return func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		return &mcpsdk.CallToolResult{
			IsError: true,
			Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "the tool is not available"}},
		}, nil
	}
}

// mount returns the gin handler for this server's route: a batch body is
// refused with a problem document, and every other request goes to the SDK.
func (s *server) mount() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.refuseBatch(c) {
			return
		}
		s.serve(c.Writer, c.Request)
	}
}

// refuseBatch answers a request whose body is a JSON array, and reports whether
// it did. The body is read and put back, so the SDK receives the same bytes.
func (s *server) refuseBatch(c *gin.Context) bool {
	if c.Request.Body == nil {
		return false
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooLarge *nethttp.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Fail(c, http.Problem{
				Status: nethttp.StatusRequestEntityTooLarge,
				Detail: "the request body exceeds the endpoint's limit",
				Cause:  err,
			})
			return true
		}
		http.Fail(c, http.Problem{
			Status: nethttp.StatusBadRequest,
			Detail: "the request body could not be read",
			Cause:  err,
		})
		return true
	}
	_ = c.Request.Body.Close()
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	if firstNonBlank(body) != '[' {
		return false
	}
	http.Fail(c, http.Problem{
		Status: nethttp.StatusBadRequest,
		Detail: "this MCP endpoint accepts one JSON-RPC message per request; a JSON array " +
			"of messages is not accepted",
	})
	return true
}

func firstNonBlank(body []byte) byte {
	for _, b := range body {
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		}
		return b
	}
	return 0
}

// serve builds an SDK server for one MCP request, stateless and answering JSON,
// registers this server's tools on it, and serves the request.
func (s *server) serve(w nethttp.ResponseWriter, r *nethttp.Request) {
	logger := slog.New(debugBelowWarn{log.FromContext(r.Context()).Handler()})
	sdkServer := mcpsdk.NewServer(
		&mcpsdk.Implementation{Name: s.name, Version: implementationVersion()},
		&mcpsdk.ServerOptions{
			Instructions: s.instructions,
			Capabilities: &mcpsdk.ServerCapabilities{Tools: &mcpsdk.ToolCapabilities{}},
			Logger:       logger,
		},
	)
	for _, t := range s.tools {
		sdkServer.AddTool(t.def, t.handlerFor(r))
	}
	handler := mcpsdk.NewStreamableHTTPHandler(
		func(*nethttp.Request) *mcpsdk.Server { return sdkServer },
		&mcpsdk.StreamableHTTPOptions{
			Stateless:                  true,
			JSONResponse:               true,
			Logger:                     logger,
			DisableLocalhostProtection: true,
		},
	)
	handler.ServeHTTP(w, r)
}

// debugBelowWarn lowers every record below Warn to Debug, so the SDK's
// per-request session bookkeeping stays out of Info; Warn and Error keep their
// level.
type debugBelowWarn struct{ slog.Handler }

func (h debugBelowWarn) Handle(ctx context.Context, r slog.Record) error {
	if r.Level < slog.LevelWarn {
		r.Level = slog.LevelDebug
		if !h.Enabled(ctx, r.Level) {
			return nil
		}
	}
	return h.Handler.Handle(ctx, r)
}

func (h debugBelowWarn) WithAttrs(attrs []slog.Attr) slog.Handler {
	return debugBelowWarn{h.Handler.WithAttrs(attrs)}
}

func (h debugBelowWarn) WithGroup(name string) slog.Handler {
	return debugBelowWarn{h.Handler.WithGroup(name)}
}
