//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"sync/atomic"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// inputFailed is the exit code of an input or resize call that failed as a call: an unreadable
// request, a standard input that ended before the end frame, a ctl peer that broke the protocol or
// went away while the command's state could not be confirmed.
const inputFailed = 1

var (
	// errInputStdinGone means standard input ended or broke before the end frame.
	errInputStdinGone = errors.New("input: standard input ended before the end frame")
	// errInputProtocol means a frame arrived that the protocol does not allow at that point.
	errInputProtocol = errors.New("input: unexpected frame")
	// errInputUnsettled means ctl could not be reached and the command's state could not be
	// confirmed before the retry budget ran out.
	errInputUnsettled = errors.New("input: the command's state could not be confirmed")
)

func init() { register(wire.SubInput, inputHandler) }

// inputHandler answers an input call: the request header, then data frames each answered with an
// ack frame before the next is read, then an end frame; the answer is the ack frames, an
// InputResponse and an end frame. Data frames are relayed to the command's ctl socket one at a
// time and the acks come back unchanged, so the counts they carry are the ones ctl keeps for this
// call. Written is the count ctl reports.
//
// When Close is set and the input was accepted, a second connection sends close and its Code is
// the answer's. A command without a ctl socket answers finished when it has a status or is judged
// lost, and no-input when it was never started. A ctl connection that breaks after the request
// went out answers finished when the command has a status by then, with Written taken from the
// last ack. Standard input ending before the end frame closes the ctl connection and fails the
// call without an answer, and so does standard input ending after the end frame and before the
// answer is written. The call may answer a refusal without reading the data frames behind it.
func inputHandler(ctx context.Context, inv invocation) int {
	return inputRun(ctx, inv, lostDefaultTiming)
}

// inputRun is inputHandler with the retry budget's timing given, so a test can scale it.
func inputRun(ctx context.Context, inv invocation, timing lostTiming) int {
	var req wire.InputRequest
	if !inputReadHeader(inv.Stdin, &req) {
		complain(inv.Stderr, "supervisor: input: unreadable request\n")
		return inputFailed
	}
	dir, err := lostOpenDir(inv.Root, inv.CommandID)
	if errors.Is(err, fs.ErrNotExist) {
		return inputAnswer(inv, wire.CodeNoInput, 0)
	}
	if err != nil {
		complain(inv.Stderr, "supervisor: input: cannot open the command's record\n")
		return inputFailed
	}
	defer func() { _ = dir.Close() }()
	ctx, stdin, stop := inputWatchStdin(ctx, inv.Stdin)
	defer stop()
	budget := lostNewBudget(ctx, timing)
	defer budget.Close()

	conn, code, err := inputDial(ctx, budget, dir, inv, wire.CtlRequest{Op: wire.CtlInput}, wire.CodeNoInput)
	var written int64
	if conn != nil {
		defer func() { _ = conn.Close() }()
		var resp wire.CtlResponse
		resp, written, err = inputRelay(stdin, inv, conn)
		code = resp.Code
		if err == nil {
			written = resp.Written
		}
	}
	if errors.Is(err, errCtlCallBroken) && ctx.Err() == nil && inputEnded(dir) {
		code, err = wire.CodeFinished, nil
	}
	if err != nil {
		complain(inv.Stderr, "supervisor: input: the call failed\n")
		return inputFailed
	}
	if req.Close && code == wire.CodeOK {
		code, err = inputOneShot(ctx, budget, dir, inv, wire.CtlRequest{Op: wire.CtlClose}, wire.CodeNoInput, false)
		if err != nil {
			complain(inv.Stderr, "supervisor: input: closing standard input failed\n")
			return inputFailed
		}
	}
	return inputAnswer(inv, code, written)
}

// inputFrame is what the goroutine reading standard input hands over.
type inputFrame struct {
	f   wire.Frame
	err error
}

// inputStdin is the data frames of an input call, read from standard input in the background.
type inputStdin struct {
	frames chan inputFrame
	done   chan struct{}
	// hung is set once standard input ended or broke before the call was over.
	hung atomic.Bool
}

// inputWatchStdin starts reading the call's data frames from r, one frame ahead of the relay. The
// returned context ends when r ends or breaks, before or after the end frame, so every wait of the
// call stops once the caller is gone. Stop ends the watch; it cannot unblock a read in progress,
// which the program's exit ends.
func inputWatchStdin(ctx context.Context, r io.Reader) (context.Context, *inputStdin, func()) {
	ctx, cancel := context.WithCancel(ctx)
	s := &inputStdin{frames: make(chan inputFrame, 1), done: make(chan struct{})}
	go func() {
		for {
			f, err := wire.ReadFrame(r, wire.MaxDataPayload)
			if err != nil {
				s.hung.Store(true)
				cancel()
			}
			select {
			case s.frames <- inputFrame{f, err}:
			case <-s.done:
				return
			}
			if err != nil {
				return
			}
			if f.Kind == wire.KindEnd {
				_, _ = io.Copy(io.Discard, r)
				s.hung.Store(true)
				cancel()
				return
			}
		}
	}()
	return ctx, s, func() {
		close(s.done)
		cancel()
	}
}

// inputRelay moves data frames from standard input to the ctl connection and the acks back, one
// frame in flight, until the end frame is relayed and ctl replies. It returns the last ack's count
// along with the error, so a broken connection can still report it. A standard input that ends
// meanwhile closes the connection, so ctl sees the caller go.
func inputRelay(stdin *inputStdin, inv invocation, c *ctlCallConn) (wire.CtlResponse, int64, error) {
	fail := func(err error) error {
		if stdin.hung.Load() {
			return errInputStdinGone
		}
		return err
	}

	var written int64
	for {
		in := <-stdin.frames
		if in.err != nil {
			return wire.CtlResponse{}, written, errInputStdinGone
		}
		switch in.f.Kind {
		case wire.KindEnd:
			if err := c.send(in.f); err != nil {
				return wire.CtlResponse{}, written, fail(err)
			}
			resp, err := c.response(wire.CtlInput)
			return resp, written, fail(err)
		case wire.KindData:
			if err := c.send(in.f); err != nil {
				return wire.CtlResponse{}, written, fail(err)
			}
			ack, err := c.recv(wire.MaxHeaderPayload)
			if err != nil {
				return wire.CtlResponse{}, written, fail(err)
			}
			switch ack.Kind {
			case wire.KindAck:
				n, err := wire.DecodeAck(ack.Payload)
				if err != nil {
					return wire.CtlResponse{}, written, err
				}
				written = n
				if err := wire.WriteFrame(inv.Stdout, ack); err != nil {
					return wire.CtlResponse{}, written, err
				}
			case wire.KindHeader:
				resp, err := inputEarlyResponse(c, ack)
				return resp, written, fail(err)
			default:
				return wire.CtlResponse{}, written, errInputProtocol
			}
		default:
			return wire.CtlResponse{}, written, errInputProtocol
		}
	}
}

// inputEarlyResponse finishes a reply that ctl started in place of an ack: head is its header
// frame and an end frame follows.
func inputEarlyResponse(c *ctlCallConn, head wire.Frame) (wire.CtlResponse, error) {
	resp, err := wire.DecodeCtlResponse(head.Payload, wire.CtlInput)
	if err != nil {
		return wire.CtlResponse{}, err
	}
	end, err := c.recv(wire.MaxHeaderPayload)
	if err != nil {
		return wire.CtlResponse{}, err
	}
	if end.Kind != wire.KindEnd {
		return wire.CtlResponse{}, errInputProtocol
	}
	return resp, nil
}

// inputDial connects to the command's ctl socket with req. A command nobody serves answers by
// its record instead: a Code and no connection, finished when it has a status or is judged lost,
// noStart when it was never claimed. A state that cannot be confirmed is retried while the budget
// lasts, then fails.
func inputDial(ctx context.Context, b *lostBudget, dir *os.File, inv invocation, req wire.CtlRequest, noStart wire.Code) (*ctlCallConn, wire.Code, error) {
	for {
		c, err := ctlCallOpen(ctx, dir, req)
		if err == nil {
			return c, "", nil
		}
		if !errors.Is(err, errCtlCallUnreachable) {
			return nil, "", err
		}
		switch lostDecide(ctx, b, inv.Root, inv.CommandID).Outcome {
		case lostEnded:
			return nil, wire.CodeFinished, nil
		case lostNotStarted:
			return nil, noStart, nil
		}
		if !b.wait() {
			return nil, "", errInputUnsettled
		}
	}
}

// inputOneShot sends a request that has no data frames and returns the Code of the reply. A
// connection that breaks after the request went out answers finished when the command has a
// status by then; otherwise the request is sent again while the budget lasts if retry is set, and
// fails if not. Nothing is sent or answered once ctx has ended.
func inputOneShot(ctx context.Context, b *lostBudget, dir *os.File, inv invocation, req wire.CtlRequest, noStart wire.Code, retry bool) (wire.Code, error) {
	for {
		code, err := inputExchange(ctx, b, dir, inv, req, noStart)
		if err == nil {
			return code, nil
		}
		if !errors.Is(err, errCtlCallBroken) || ctx.Err() != nil {
			return "", err
		}
		if inputEnded(dir) {
			return wire.CodeFinished, nil
		}
		if !retry || !b.wait() {
			return "", err
		}
	}
}

// inputExchange makes one attempt of inputOneShot.
func inputExchange(ctx context.Context, b *lostBudget, dir *os.File, inv invocation, req wire.CtlRequest, noStart wire.Code) (wire.Code, error) {
	c, code, err := inputDial(ctx, b, dir, inv, req, noStart)
	if err != nil || c == nil {
		return code, err
	}
	defer func() { _ = c.Close() }()
	if err = c.send(wire.Frame{Kind: wire.KindEnd}); err != nil {
		return "", err
	}
	resp, err := c.response(req.Op)
	return resp.Code, err
}

// inputEnded reports whether the command has a readable status.
func inputEnded(dir *os.File) bool {
	_, ok, err := lostReadStatus(dir)
	return err == nil && ok
}

// inputReadHeader reads the request's header frame into m.
func inputReadHeader(r io.Reader, m wire.Message) bool {
	head, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	return err == nil && head.Kind == wire.KindHeader && wire.DecodeMessage(head.Payload, m) == nil
}

// inputAnswer writes the InputResponse and the end frame.
func inputAnswer(inv invocation, code wire.Code, written int64) int {
	return inputWriteAnswer(inv, wire.InputResponse{Code: code, Written: written})
}

// inputWriteAnswer writes m as a header frame followed by an end frame.
func inputWriteAnswer(inv invocation, m wire.Message) int {
	payload, err := wire.EncodeMessage(m)
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindHeader, Payload: payload})
	}
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindEnd})
	}
	if err != nil {
		complain(inv.Stderr, "supervisor: input: cannot write the answer\n")
		return inputFailed
	}
	return 0
}
