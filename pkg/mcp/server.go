package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	nethttp "net/http"
	"runtime/debug"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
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

// baseMediaType returns the lower-case base type of a media type, so parameters
// and case do not take part in a comparison.
func baseMediaType(value string) string {
	if parsed, _, err := mime.ParseMediaType(value); err == nil {
		return strings.ToLower(parsed)
	}
	return strings.ToLower(strings.TrimSpace(value))
}

// mount returns the gin handler for this server's route: a batch body is
// refused with a problem document, an event stream request is answered here,
// and every other request goes to the SDK. A push tool call is answered with an
// SSE stream; every other request keeps the JSON answer.
func (s *server) mount() gin.HandlerFunc {
	return func(c *gin.Context) {
		body, ok := s.readBody(c)
		if !ok {
			return
		}
		message := eventStreamRequest(body)
		modern := isModern(c.Request, message)
		if message != nil && message.Method == eventsStreamMethod && message.IsCall() &&
			modern && len(s.events) > 0 {
			s.serveEventsStream(c.Writer, c.Request, message)
			return
		}
		s.serve(c.Writer, c.Request, s.pushCall(body), modern)
	}
}

func eventStreamRequest(body []byte) *jsonrpc.Request {
	if len(body) == 0 {
		return nil
	}
	decoded, err := jsonrpc.DecodeMessage(body)
	if err != nil {
		return nil
	}
	message, _ := decoded.(*jsonrpc.Request)
	return message
}

// readBody reads the request body, refuses a batch with a problem document, and
// puts the bytes back so the SDK receives the same message. It reports whether
// the request may go on.
func (s *server) readBody(c *gin.Context) ([]byte, bool) {
	if c.Request.Body == nil {
		return nil, true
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
			return nil, false
		}
		http.Fail(c, http.Problem{
			Status: nethttp.StatusBadRequest,
			Detail: "the request body could not be read",
			Cause:  err,
		})
		return nil, false
	}
	_ = c.Request.Body.Close()
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	if firstNonBlank(body) == '[' {
		http.Fail(c, http.Problem{
			Status: nethttp.StatusBadRequest,
			Detail: "this MCP endpoint accepts one JSON-RPC message per request; a JSON array " +
				"of messages is not accepted",
		})
		return nil, false
	}
	return body, true
}

// pushCall reports whether body is a tools/call of one of this server's push
// tools. It reads only the method and the tool name.
func (s *server) pushCall(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	var message struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if json.Unmarshal(body, &message) != nil || message.Method != "tools/call" {
		return false
	}
	for _, t := range s.tools {
		if t.def.Name == message.Params.Name {
			return t.target.stream
		}
	}
	return false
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

// serve builds an SDK server for one MCP request and serves it. The answer is a
// JSON body unless push reports a push tool call, whose answer is an SSE stream
// carrying the call's progress notifications. A modern request to a server that
// offers event types is told of the events extension and can list them.
func (s *server) serve(w nethttp.ResponseWriter, r *nethttp.Request, push bool, modern bool) {
	logger := slog.New(debugBelowWarn{log.FromContext(r.Context()).Handler()})
	capabilities := &mcpsdk.ServerCapabilities{Tools: &mcpsdk.ToolCapabilities{}}
	offerEvents := modern && len(s.events) > 0
	if offerEvents {
		capabilities.AddExtension(eventsExtensionID, map[string]any{})
	}
	sdkServer := mcpsdk.NewServer(
		&mcpsdk.Implementation{Name: s.name, Version: implementationVersion()},
		&mcpsdk.ServerOptions{
			Instructions: s.instructions,
			Capabilities: capabilities,
			Logger:       logger,
		},
	)
	if offerEvents {
		if err := mcpsdk.AddReceivingCustomMethod(sdkServer, eventsListMethod, s.listEvents); err != nil {
			logger.Error("mcp: registering events/list failed", "error", err)
		}
	}
	for _, t := range s.tools {
		sdkServer.AddTool(t.def, t.handlerFor(r))
	}
	handler := mcpsdk.NewStreamableHTTPHandler(
		func(*nethttp.Request) *mcpsdk.Server { return sdkServer },
		&mcpsdk.StreamableHTTPOptions{
			Stateless:                    true,
			JSONResponse:                 !push,
			PropagateRequestCancellation: push,
			Logger:                       logger,
			DisableLocalhostProtection:   true,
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
