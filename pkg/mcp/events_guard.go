package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	speedhttp "github.com/vislake/speed/pkg/http"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	guardForbiddenCode     int64 = -32024
	guardInvalidParamsCode int64 = -32602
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
			return verdict{refusal: guardJSONError(guardInvalidParamsCode,
				"the subscription's arguments are not a JSON object")}, nil
		}
		values, err := t.argumentValues(filtered)
		if err != nil {
			return verdict{refusal: guardJSONError(guardInvalidParamsCode, err.Error())}, nil
		}
		tenantName, err := t.tenantName(req, names)
		if err != nil {
			var unavailable *tenantLookupFailure
			if errors.As(err, &unavailable) {
				return verdict{}, err
			}
			return verdict{refusal: guardJSONError(guardForbiddenCode, err.Error())}, nil
		}
		replay, cancel, err := t.buildReplay(req, values, tenantName)
		if err != nil {
			return verdict{}, err
		}
		defer cancel()
		replay = replay.WithContext(context.WithValue(replay.Context(), guardCheckKey{},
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
		return guardStatusVerdict(recorder.status)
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
	var combined context.Context
	var cancel context.CancelFunc
	if deadline, ok := ctx.Deadline(); ok {
		combined, cancel = context.WithDeadline(parent, deadline)
	} else {
		combined, cancel = context.WithCancel(parent)
	}
	stop := context.AfterFunc(ctx, cancel)
	return combined, func() {
		stop()
		cancel()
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
			refusal: guardJSONError(guardForbiddenCode,
				"the guard endpoint did not authenticate the caller"),
			unauthenticated: true,
		}, nil
	case status == nethttp.StatusForbidden || status == nethttp.StatusNotFound ||
		status == nethttp.StatusGone:
		return verdict{refusal: guardJSONError(guardForbiddenCode,
			"the guard endpoint refused the subscription")}, nil
	case status == nethttp.StatusBadRequest ||
		status == nethttp.StatusUnprocessableEntity:
		return verdict{refusal: guardJSONError(guardInvalidParamsCode,
			"the guard endpoint rejected the subscription's arguments")}, nil
	default:
		if text := nethttp.StatusText(status); text != "" {
			return verdict{}, fmt.Errorf("the guard endpoint answered %d %s", status, text)
		}
		return verdict{}, fmt.Errorf("the guard endpoint answered %d", status)
	}
}

type guardRecorder struct {
	header nethttp.Header
	status int
	wrote  bool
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
}

func (w *guardRecorder) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(nethttp.StatusOK)
	}
	return len(p), nil
}
