package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/tenant"
)

// Causes the sandbox sees. None repeats anything the request carried.
const (
	causeNoHandler     = "no handler takes this service"
	causeRequestOver   = "the request is over the call limit"
	causeReplyOver     = "the answer is over the call limit"
	causeTenantUnknown = "the sandbox's tenant is not registered"
	causeCallTimeout   = "the handler timed out"
)

var (
	// errCallTimeout is the cause of the context a handler runs under once
	// call-timeout has passed.
	errCallTimeout = errors.New("sandbox.manager: call handler timed out")
	// errCallPanic stands for a handler that panicked; it carries no panic value.
	errCallPanic = errors.New("sandbox.manager: call handler panicked")
)

// dispatchCall answers one request that serve-calls forwarded from the sandbox
// ref, as the payload of a reply frame carrying req.ID. callLimit is the limit
// the connection was opened with. The answer is always a reply: an unknown
// service is code 68, and a request or answer over the limits, an unregistered
// tenant, a timeout, a panic and an error from the handler are code 1 with a
// cause. The handler runs under the sandbox's tenant, whatever its status, and
// under ctx's cancellation only. The error is non-nil only when the reply
// cannot be encoded, which the replies built here rule out.
func (m *manager) dispatchCall(ctx context.Context, ref sandboxRef, callLimit int64,
	req wire.CallRequest,
) ([]byte, error) {
	return wire.EncodeCallReply(m.answerCall(ctx, ref, callLimit, req))
}

func (m *manager) answerCall(ctx context.Context, ref sandboxRef, callLimit int64,
	req wire.CallRequest,
) wire.CallReply {
	handler, ok := m.callHandlers[req.Service]
	if !ok {
		return wire.CallReply{ID: req.ID, Code: wire.CallCodeNoHandler, Cause: causeNoHandler}
	}
	if int64(len(req.Body)) > min(callLimit, m.tunables.callLimit(ctx)) {
		return failedCall(req.ID, causeRequestOver)
	}
	tenantCtx, err := m.catalog.EnterRegistered(ctx, tenant.ID(ref.TenantID))
	if err != nil {
		level := slog.LevelError
		if errors.Is(ctx.Err(), context.Canceled) {
			level = slog.LevelDebug
		}
		m.logger.Log(ctx, level, "sandbox call tenant not entered", "sandbox_id", ref.ID, "cause", err.Error())
		return failedCall(req.ID, causeTenantUnknown)
	}
	handlerCtx, cancel := clock.WithTimeoutCause(tenantCtx, m.clock, m.tunables.callTimeout(ctx), errCallTimeout)
	defer cancel()
	body, err := m.runCallHandler(handlerCtx, handler, ref.ID, req)
	switch {
	case errors.Is(context.Cause(handlerCtx), errCallTimeout) && err != nil:
		return failedCall(req.ID, causeCallTimeout)
	case err != nil:
		return failedCall(req.ID, err.Error())
	case int64(len(body)) > callLimit:
		return failedCall(req.ID, causeReplyOver)
	}
	return wire.CallReply{ID: req.ID, Code: wire.CallCodeOK, Body: body}
}

// runCallHandler calls the handler and turns a panic into errCallPanic, logging
// the panic value but not the request.
func (m *manager) runCallHandler(ctx context.Context, handler sandbox.CallHandler, sandboxID string,
	req wire.CallRequest,
) (body []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			m.logger.ErrorContext(ctx, "sandbox call handler panicked",
				"sandbox_id", sandboxID, "service", req.Service, "panic", fmt.Sprint(r))
			body, err = nil, errCallPanic
		}
	}()
	return handler.HandleCall(ctx, sandboxID, req.Body)
}

// failedCall is a code 1 reply whose cause is cut to what a reply frame holds,
// at a character boundary.
func failedCall(id uint64, cause string) wire.CallReply {
	return wire.CallReply{ID: id, Code: wire.CallCodeFailed, Cause: truncateCause(cause)}
}

func truncateCause(cause string) string {
	cause = strings.ToValidUTF8(cause, string(utf8.RuneError))
	if len(cause) <= wire.MaxCallCause {
		return cause
	}
	n := wire.MaxCallCause
	for n > 0 && !utf8.RuneStart(cause[n]) {
		n--
	}
	return cause[:n]
}
