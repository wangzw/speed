package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	nethttp "net/http"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vislake/speed/pkg/authn"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/mcp/events"
)

const (
	eventsExtensionID  = "io.modelcontextprotocol/events"
	eventsListMethod   = "events/list"
	eventsStreamMethod = "events/stream"
)

type listEventsParams struct {
	mcpsdk.ParamsBase
	Cursor json.RawMessage `json:"cursor,omitempty"`
}

type eventTypeDescription struct {
	Name          string          `json:"name"`
	Title         string          `json:"title,omitempty"`
	Description   string          `json:"description"`
	Delivery      []string        `json:"delivery"`
	InputSchema   json.RawMessage `json:"inputSchema"`
	PayloadSchema json.RawMessage `json:"payloadSchema"`
}

type listEventsResult struct {
	mcpsdk.ResultBase
	Events     []eventTypeDescription `json:"events"`
	ResultType string                 `json:"resultType"`
}

func (s *server) listEvents(_ context.Context, _ *mcpsdk.ServerSession,
	params *listEventsParams,
) (*listEventsResult, error) {
	if params != nil {
		cursor := bytes.TrimSpace(params.Cursor)
		if len(cursor) > 0 && !bytes.Equal(cursor, []byte("null")) {
			value, isString := streamJSONString(cursor)
			if !isString || value != "" {
				return nil, &jsonrpc.Error{
					Code:    jsonrpc.CodeInvalidParams,
					Message: "events/list does not take a page cursor: every event type fits in one page",
				}
			}
		}
	}
	kinds := slices.Clone(s.events)
	slices.SortFunc(kinds, func(a, b *eventType) int {
		return strings.Compare(a.declared.Name, b.declared.Name)
	})
	descriptions := make([]eventTypeDescription, 0, len(kinds))
	for _, kind := range kinds {
		descriptions = append(descriptions, eventTypeDescription{
			Name:          kind.declared.Name,
			Title:         kind.declared.Title,
			Description:   kind.declared.Description,
			Delivery:      []string{"push"},
			InputSchema:   kind.declared.Arguments,
			PayloadSchema: kind.declared.Payload,
		})
	}
	return &listEventsResult{Events: descriptions, ResultType: "complete"}, nil
}

func (s *server) serveEventsStream(w nethttp.ResponseWriter, r *nethttp.Request,
	message *jsonrpc.Request,
) {
	logger := log.FromContext(r.Context()).With("server", s.name)
	request, refused := checkStreamRequest(r, message, s.eventArguments)
	if request.name != "" {
		logger = logger.With("event", request.name)
	}
	if refused != nil {
		writeEventRefusal(w, logger, refused, message.ID, nil)
		return
	}
	kind := s.eventByName(request.name)
	guard := func(ctx context.Context) (verdict, error) {
		return kind.check(ctx, r, request.arguments)
	}
	var caller events.Caller
	if identity, ok := authn.FromContext(r.Context()); ok {
		caller.Account = string(identity.Account())
		caller.Tenant, _ = identity.BoundTenant()
	}

	draining := speedhttp.Draining(r.Context())
	frames := newStreamFrames(w, request.id, request.heartbeat, draining)
	defer frames.close()
	sub := &subscription{
		request:       request,
		calls:         newSourceCalls(kind.source, logger),
		caller:        caller,
		guard:         guard,
		guardName:     kind.declared.Guard,
		guardEvery:    s.guardEvery,
		frames:        frames,
		draining:      draining,
		maxEventBytes: s.maxEventBytes,
		logger:        logger,
	}
	defer sub.release()
	refusedError, cause := sub.run(r.Context())
	if refusedError != nil {
		_ = frames.beginWrite()
		writeEventRefusal(w, logger, refusalFor(refusedError), request.id, cause)
	}
}

func (s *server) eventArguments(name string) (*jsonschema.Resolved, bool) {
	kind := s.eventByName(name)
	if kind == nil {
		return nil, false
	}
	return kind.arguments, true
}

func (s *server) eventByName(name string) *eventType {
	for _, kind := range s.events {
		if kind.declared.Name == name {
			return kind
		}
	}
	return nil
}

func writeEventRefusal(w nethttp.ResponseWriter, logger *slog.Logger, refused *refusal,
	id jsonrpc.ID, cause error,
) {
	refused.write(w, id)
	if refused.err == nil {
		logger.Info("mcp: an event subscription is refused", "status", refused.status)
		return
	}
	if refused.err.Code == jsonrpc.CodeInternalError {
		attrs := []any{"code", refused.err.Code}
		if cause != nil {
			attrs = append(attrs, "error", cause)
		}
		logger.Warn("mcp: an event subscription is refused", attrs...)
		return
	}
	logger.Info("mcp: an event subscription is refused", "code", refused.err.Code)
}
