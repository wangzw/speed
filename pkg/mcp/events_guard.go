package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	nethttp "net/http"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/vislake/speed/pkg/clock"
	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/mcp/eventsclient"
	"github.com/vislake/speed/pkg/tenant"
)

type guardCheck struct {
	event string
}

type guardCheckKey struct{}

// GuardCheckOf reports whether ctx descends from a guard replay's request
// context, returning the event type's name and true when it does and "", false
// otherwise. A layer or handler may use it only to leave the run out of its
// own accounting and metering, never to change the answer.
func GuardCheckOf(ctx context.Context) (event string, ok bool) {
	mark, ok := ctx.Value(guardCheckKey{}).(guardCheck)
	if !ok {
		return "", false
	}
	return mark.event, true
}

// verdict is the outcome of one guard replay.
type verdict struct {
	refusal         *jsonrpc.Error // nil lets the caller in
	unauthenticated bool           // the refusal is a 401
	reason          string         // the qualifying problem document's type
	reasonCause     string         // "unreadable" when such a document gave none
}

func (t *tool) makeGuard(eventName string, dispatcher speedhttp.Dispatcher,
	addresser tenant.Addresser, names tenant.NameResolver,
) func(ctx context.Context, r *nethttp.Request,
	arguments json.RawMessage) (verdict, error) {
	return func(ctx context.Context, r *nethttp.Request,
		arguments json.RawMessage,
	) (verdict, error) {
		if err := ctx.Err(); err != nil {
			return verdict{}, err
		}
		guardCtx, release := guardReplayContext(r.Context(), ctx)
		defer release()
		req := r.WithContext(guardCtx)
		filtered, err := guardArgumentObject(t, arguments)
		if err != nil {
			return verdict{refusal: guardJSONError(eventsclient.CodeInvalidParams,
				"the subscription's arguments are not a JSON object")}, nil
		}
		values, err := t.argumentValues(filtered)
		if err != nil {
			return verdict{refusal: guardJSONError(eventsclient.CodeInvalidParams, err.Error())}, nil
		}
		tenantName, err := t.tenantName(req, names)
		if err != nil {
			var unavailable *tenantLookupFailure
			if errors.As(err, &unavailable) {
				return verdict{}, err
			}
			return verdict{refusal: guardJSONError(eventsclient.CodeForbidden, err.Error())}, nil
		}
		replay, cancel, err := t.buildReplay(r, values, tenantName)
		if err != nil {
			return verdict{}, err
		}
		defer cancel()
		replayCtx, releaseReplay := guardReplayContext(replay.Context(), ctx)
		defer releaseReplay()
		replay = replay.WithContext(context.WithValue(replayCtx, guardCheckKey{},
			guardCheck{event: eventName}))
		if err := t.addressReplay(addresser, replay, tenantName); err != nil {
			return verdict{}, err
		}
		recorder := newGuardRecorder()
		if err := dispatcher.Dispatch(req.Context(), t.target.endpoint, recorder, replay); err != nil {
			return verdict{}, err
		}
		if err := ctx.Err(); err != nil {
			return verdict{}, err
		}
		if err := replay.Context().Err(); err != nil {
			return verdict{}, err
		}
		ruling, rulingErr := guardStatusVerdict(recorder.status)
		if rulingErr != nil || ruling.refusal == nil {
			return ruling, rulingErr
		}
		ruling.reason, ruling.reasonCause = recorder.problemReason()
		return ruling, nil
	}
}

func guardArgumentObject(t *tool, arguments json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(arguments)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, err
	}
	properties := t.inputProperties()
	selected := make(map[string]json.RawMessage, len(raw))
	for name, value := range raw {
		if _, declared := properties[name]; declared {
			selected[name] = value
		}
	}
	return json.Marshal(selected)
}

func guardReplayContext(parent, ctx context.Context) (context.Context, context.CancelFunc) {
	followed, stop := endWith(parent, parent, ctx)
	var combined context.Context
	var cancel context.CancelFunc
	if deadline, c, ok := supervisedDeadlineFromContext(ctx); ok {
		combined, cancel = clock.WithDeadline(followed, c, deadline)
	} else {
		combined, cancel = context.WithCancel(followed)
	}
	return combined, func() {
		cancel()
		stop()
	}
}

func guardJSONError(code int64, message string) *jsonrpc.Error {
	return &jsonrpc.Error{Code: code, Message: message}
}

func guardStatusVerdict(status int) (verdict, error) {
	switch {
	case status >= 200 && status <= 299:
		return verdict{}, nil
	case status == nethttp.StatusUnauthorized:
		return verdict{
			refusal: guardJSONError(eventsclient.CodeForbidden,
				"the guard endpoint did not authenticate the caller"),
			unauthenticated: true,
		}, nil
	case status == nethttp.StatusForbidden || status == nethttp.StatusNotFound ||
		status == nethttp.StatusGone:
		return verdict{refusal: guardJSONError(eventsclient.CodeForbidden,
			"the guard endpoint refused the subscription")}, nil
	case status == nethttp.StatusBadRequest ||
		status == nethttp.StatusUnprocessableEntity:
		return verdict{refusal: guardJSONError(eventsclient.CodeInvalidParams,
			"the guard endpoint rejected the subscription's arguments")}, nil
	default:
		if text := nethttp.StatusText(status); text != "" {
			return verdict{}, fmt.Errorf("the guard endpoint answered %d %s", status, text)
		}
		return verdict{}, fmt.Errorf("the guard endpoint answered %d", status)
	}
}

const guardProblemBodyLimit = 64 << 10

type guardRecorder struct {
	header nethttp.Header
	status int
	wrote  bool

	problem  bool
	body     []byte
	overflow bool
}

func newGuardRecorder() *guardRecorder {
	return &guardRecorder{header: make(nethttp.Header)}
}

func (w *guardRecorder) Header() nethttp.Header { return w.header }

func (w *guardRecorder) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	w.status = status
	w.problem = guardProblemAnswer(status, w.header.Get("Content-Type"))
}

func (w *guardRecorder) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(nethttp.StatusOK)
	}
	if w.problem && !w.overflow {
		if len(w.body)+len(p) > guardProblemBodyLimit {
			w.overflow = true
			w.body = nil
		} else {
			w.body = append(w.body, p...)
		}
	}
	return len(p), nil
}

func guardProblemAnswer(status int, contentType string) bool {
	switch status {
	case nethttp.StatusBadRequest, nethttp.StatusUnauthorized, nethttp.StatusForbidden,
		nethttp.StatusNotFound, nethttp.StatusGone, nethttp.StatusUnprocessableEntity:
	default:
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && mediaType == "application/problem+json"
}

// problemReason returns the recorded document's type and drops the body, or
// the cause "unreadable" when the document could not be read.
func (w *guardRecorder) problemReason() (reason, cause string) {
	if !w.problem {
		return "", ""
	}
	body := w.body
	overflow := w.overflow
	w.body = nil
	if overflow {
		return "", "unreadable"
	}
	return guardProblemType(body)
}

func guardProblemType(body []byte) (reason, cause string) {
	if !utf8.Valid(body) {
		return "", "unreadable"
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", "unreadable"
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &document); err != nil {
		return "", "unreadable"
	}
	raw, present := document["type"]
	if !present {
		return "", ""
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '"' {
		return "", "unreadable"
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", "unreadable"
	}
	if value == "" || value == "about:blank" {
		return "", ""
	}
	return value, ""
}
