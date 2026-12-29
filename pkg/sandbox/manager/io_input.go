package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// WriteInput copies r to the standard input of command commandID, one
// acknowledged frame at a time, and closes the input afterwards when
// closeAfter is set. It returns the number of bytes the supervisor confirmed;
// on an error the command may have received at most one more frame. An error
// from r or an ended ctx stops the copy without closing the input. r is read
// by the call's Send in another goroutine, a blocked Read is not interrupted,
// and WriteInput waits for Send to return, so r must honour ctx itself. A nil
// r with closeAfter false does nothing.
func (m *manager) WriteInput(ctx context.Context, commandID string, r io.Reader, closeAfter bool) (written int64, err error) {
	defer func() { m.recordOperation(ctx, "WriteInput", err) }()
	if r == nil && !closeAfter {
		return 0, nil
	}
	cmd, sb, err := m.ioCommandTarget(ctx, commandID)
	if err != nil {
		return 0, err
	}
	if cmd.TTY != nil && closeAfter {
		return 0, fmt.Errorf("%w: the input of a terminal command cannot be closed", sandbox.ErrInvalidRequest)
	}
	if cmd.State == rowCommandFinished || (!cmd.Stdin && cmd.TTY == nil) {
		return 0, fmt.Errorf("%w: command %s takes no input", sandbox.ErrStateConflict, commandID)
	}

	in := &ioInputCall{m: m, ctx: ctx, sandboxID: sb.ID, r: r, closeAfter: closeAfter, notify: make(chan struct{}, 1)}
	callErr := m.caller.call(ctx, sb, supervisorCall{
		Sub:       string(wire.SubInput),
		CommandID: commandID,
		Streaming: true,
		Send:      in.send,
		Recv:      in.recv,
	})
	return in.result(callErr)
}

// ioInputCall is the state of one WriteInput. send and recv run concurrently
// within one attempt; attempts run one after the other, and each send call
// starts a new attempt.
type ioInputCall struct {
	m          *manager
	ctx        context.Context
	sandboxID  string
	r          io.Reader
	closeAfter bool

	// Kept across attempts. Only send touches them while the call runs.
	buf         []byte
	pending     []byte // read from r and not yet acknowledged
	pendingBase int64  // bytes sent in the attempt before pending was written
	prior       int64  // bytes acknowledged in the earlier attempts

	// Set by send, read after the call returned.
	sendDone bool
	readErr  error
	ctxErr   error

	notify chan struct{} // wakes send; capacity one

	mu       sync.Mutex
	sent     int64 // bytes of data frames handed to the writer, the frame in flight included
	acked    int64
	answered bool
	response wire.InputResponse
	sawEnd   bool
	recvErr  error
}

// begin starts an attempt: what the previous one acknowledged moves into
// prior and trims pending, and the per-attempt state starts over.
func (in *ioInputCall) begin() {
	in.mu.Lock()
	defer in.mu.Unlock()
	if len(in.pending) > 0 {
		in.pending = in.pending[min(max(in.acked-in.pendingBase, 0), int64(len(in.pending))):]
	}
	in.prior += in.acked
	in.sent, in.acked = 0, 0
	in.answered, in.sawEnd, in.recvErr = false, false, nil
	in.response = wire.InputResponse{}
	in.sendDone = false
	select {
	case <-in.notify:
	default:
	}
}

func (in *ioInputCall) wake() {
	select {
	case in.notify <- struct{}{}:
	default:
	}
}

// send writes the request. A failed write after the header, or the end of
// the attempt, is not the result of the call: the supervisor may have answered
// and exited, so the response decides and send returns nil.
func (in *ioInputCall) send(attempt context.Context, w io.Writer) error {
	in.begin()
	header, err := wire.EncodeMessage(wire.InputRequest{Close: in.closeAfter})
	if err != nil {
		return err
	}
	if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: header}); err != nil {
		return err
	}
	if len(in.pending) > 0 {
		if proceed, err := in.sendPending(attempt, w); !proceed {
			return err
		}
	}
	for {
		if err := in.ctx.Err(); err != nil {
			in.ctxErr = fmt.Errorf("sandbox.manager: writing input: %w", err)
			return in.ctxErr
		}
		if in.stopped() || attempt.Err() != nil {
			return nil
		}
		n, readErr := in.read()
		if n > 0 {
			in.pending = in.buf[:n]
			if proceed, err := in.sendPending(attempt, w); !proceed {
				return err
			}
		}
		switch {
		case errors.Is(readErr, io.EOF):
			if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd}); err == nil {
				in.sendDone = true
			}
			return nil
		case readErr != nil:
			in.readErr = readErr
			return readErr
		}
	}
}

func (in *ioInputCall) read() (int, error) {
	if in.r == nil {
		return 0, io.EOF
	}
	if in.buf == nil {
		in.buf = make([]byte, wire.MaxDataPayload)
	}
	return in.r.Read(in.buf)
}

// stopped reports whether the response arrived or Recv failed, so that no
// more data is worth sending.
func (in *ioInputCall) stopped() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.answered || in.recvErr != nil
}

// sendPending writes pending as one data frame and waits for its
// acknowledgement until the attempt ends. proceed is false when send has to
// return err now.
func (in *ioInputCall) sendPending(attempt context.Context, w io.Writer) (proceed bool, err error) {
	in.mu.Lock()
	in.pendingBase = in.sent
	in.sent += int64(len(in.pending))
	in.mu.Unlock()
	if werr := wire.WriteFrame(w, wire.Frame{Kind: wire.KindData, Payload: in.pending}); werr != nil {
		return false, nil
	}
	for {
		in.mu.Lock()
		confirmed := in.acked >= in.sent
		stop := in.answered || in.recvErr != nil
		in.mu.Unlock()
		switch {
		case confirmed:
			in.pending = nil
			return true, nil
		case stop:
			return false, nil
		}
		select {
		case <-in.notify:
			continue
		case <-in.ctx.Done():
		case <-attempt.Done():
		}
		if err := in.ctx.Err(); err != nil {
			in.ctxErr = fmt.Errorf("sandbox.manager: waiting for an input acknowledgement: %w", err)
			return false, in.ctxErr
		}
		return false, nil
	}
}

// recv checks the response frames: acknowledgements, then one header, then
// the end frame.
func (in *ioInputCall) recv(f frame) error {
	in.mu.Lock()
	err := in.accept(f)
	if err != nil {
		in.recvErr = err
	}
	in.mu.Unlock()
	in.wake()
	return err
}

func (in *ioInputCall) accept(f frame) error {
	malformed := func() error { return in.m.ioMalformed(in.ctx, in.sandboxID, wire.SubInput) }
	if in.sawEnd {
		return malformed()
	}
	switch wire.Kind(f.Kind) {
	case wire.KindAck:
		written, err := wire.DecodeAck(f.Payload)
		if in.answered || err != nil || written < in.acked || written > in.sent {
			return malformed()
		}
		in.acked = written
	case wire.KindHeader:
		var resp wire.InputResponse
		if in.answered || wire.DecodeMessage(f.Payload, &resp) != nil {
			return malformed()
		}
		in.answered, in.response = true, resp
	case wire.KindEnd:
		if !in.answered {
			return malformed()
		}
		in.sawEnd = true
	default:
		return malformed()
	}
	return nil
}

// result turns the state the call left behind, and then its own error, into
// the outcome. The response decides when there is one.
func (in *ioInputCall) result(callErr error) (int64, error) {
	confirmed := in.prior + in.acked
	switch {
	case in.recvErr != nil:
		return confirmed, in.recvErr
	case in.sawEnd:
		written := in.prior + in.response.Written
		if err := in.m.ioCodeErr(in.ctx, in.sandboxID, wire.SubInput, in.response.Code); err != nil {
			return written, err
		}
		if !in.sendDone {
			return written, in.m.ioMalformed(in.ctx, in.sandboxID, wire.SubInput)
		}
		return written, nil
	case in.readErr != nil:
		return confirmed, in.readErr
	case in.ctxErr != nil:
		return confirmed, in.ctxErr
	case callErr == nil:
		return confirmed, fmt.Errorf("%w: the response ended without an end frame", sandbox.ErrRuntimeUnavailable)
	}
	return confirmed, runtimeErr(in.ctx, callErr)
}
