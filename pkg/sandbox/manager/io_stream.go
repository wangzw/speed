package manager

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"sync/atomic"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// ioStreamClosedError is what next answers after Close.
type ioStreamClosedError struct{}

func (ioStreamClosedError) Error() string { return "sandbox.manager: read from a closed stream" }

// ioStream turns the push model of supervisorCaller.call into pulls. The call
// runs in its own goroutine and hands each response frame over without
// buffering, so Recv does not return while the reader is not reading. It does
// not interpret frames; the end frame is the only exception and ends the
// stream with io.EOF.
type ioStream struct {
	parent context.Context
	cancel context.CancelFunc
	frames chan frame
	done   chan struct{}

	sawEnd  atomic.Bool
	closed  atomic.Bool
	callErr error // written before frames is closed
}

// ioOpenStream starts call against sb under a context derived from ctx and
// fills in call.Recv.
func ioOpenStream(ctx context.Context, caller supervisorCaller, sb sandboxRow, call supervisorCall) *ioStream {
	callCtx, cancel := context.WithCancel(ctx)
	s := &ioStream{
		parent: ctx,
		cancel: cancel,
		frames: make(chan frame),
		done:   make(chan struct{}),
	}
	call.Recv = func(f frame) error {
		if f.Kind == byte(wire.KindEnd) {
			s.sawEnd.Store(true)
			return nil
		}
		f.Payload = bytes.Clone(f.Payload)
		select {
		case s.frames <- f:
			return nil
		case <-callCtx.Done():
			return callCtx.Err()
		}
	}
	go func() {
		defer close(s.done)
		s.callErr = caller.call(callCtx, sb, call)
		close(s.frames)
	}()
	return s
}

// next returns the next response frame in order. After the call has returned
// it first delivers the frames already received; it then answers io.EOF when
// the end frame arrived and otherwise the call's error classified by
// runtimeErr, ErrRuntimeUnavailable when the call returned without one.
func (s *ioStream) next() (frame, error) {
	if s.closed.Load() {
		return frame{}, ioStreamClosedError{}
	}
	if f, ok := <-s.frames; ok {
		return f, nil
	}
	<-s.done
	switch {
	case s.closed.Load():
		return frame{}, ioStreamClosedError{}
	case s.sawEnd.Load():
		return frame{}, io.EOF
	case s.callErr == nil:
		return frame{}, fmt.Errorf("%w: the response ended without an end frame", sandbox.ErrRuntimeUnavailable)
	}
	return frame{}, runtimeErr(s.parent, s.callErr)
}

// Close cancels the call and waits for its goroutine to exit. It is safe to
// call more than once.
func (s *ioStream) Close() error {
	s.closed.Store(true)
	s.cancel()
	<-s.done
	return nil
}

// ioMalformed logs a response the supervisor sent in a form the protocol does
// not allow and returns the error that fails the call.
func (m *manager) ioMalformed(ctx context.Context, sandboxID string, sub wire.Subcommand) error {
	m.logger.WarnContext(ctx, "supervisor response is malformed",
		"sandbox_id", sandboxID, "subcommand", string(sub), "cause", "malformed")
	return fmt.Errorf("%w: malformed %s response", sandbox.ErrRuntimeUnavailable, sub)
}

// ioAnswerCodes lists the codes each subcommand answers in its response header.
var ioAnswerCodes = map[wire.Subcommand][]wire.Code{
	wire.SubInput: {wire.CodeOK, wire.CodeNoInput, wire.CodeFinished, wire.CodeInvalid},
	wire.SubReadFile: {
		wire.CodeOK, wire.CodeNotFound, wire.CodeNotRegular, wire.CodeIsDirectory, wire.CodePermission,
		wire.CodeTooLarge, wire.CodeInvalid,
	},
	wire.SubWriteFile: {
		wire.CodeOK, wire.CodeNotFound, wire.CodeIsDirectory, wire.CodePermission, wire.CodeTooLarge,
		wire.CodeMountTarget, wire.CodeNotDirectory, wire.CodeInvalid,
	},
	wire.SubRemoveFile: {
		wire.CodeOK, wire.CodeIsDirectory, wire.CodePermission, wire.CodeMountTarget, wire.CodeInvalid,
	},
}

// ioCodeErr maps the code a supervisor answered to the sentinel the caller
// sees; ok answers nil. A code the subcommand never answers, stale-generation
// included, counts as a malformed response.
func (m *manager) ioCodeErr(ctx context.Context, sandboxID string, sub wire.Subcommand, code wire.Code) error {
	var sentinel error
	switch {
	case !ioCodeAnswered(sub, code):
		return m.ioMalformed(ctx, sandboxID, sub)
	case code == wire.CodeOK:
		return nil
	case code == wire.CodeNotFound:
		sentinel = sandbox.ErrFileNotFound
	case code == wire.CodeNoInput, code == wire.CodeNoTTY, code == wire.CodeFinished:
		sentinel = sandbox.ErrStateConflict
	default:
		sentinel = sandbox.ErrInvalidRequest
	}
	return fmt.Errorf("%w: the supervisor answered %s", sentinel, code)
}

func ioCodeAnswered(sub wire.Subcommand, code wire.Code) bool {
	return slices.Contains(ioAnswerCodes[sub], code)
}
