package manager

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// Output opens one stream of a command's output from q.Offset on.
//
// It returns the reader as soon as the call is sent, without waiting for the
// first frame. The call runs under a context derived from ctx, so ctx must
// stay valid until the reader is closed or ends. Read and Offset are not safe
// for concurrent use; Close may be called from any goroutine. Only one reader
// should read a stream at a time: the supervisor serves a later reader once
// the earlier one has gone.
//
// With q.Follow on a running command the reader asks the command's state once
// after max(start-grace, exec-timeout), so that a command that never started
// ends the stream.
func (m *manager) Output(ctx context.Context, commandID string, q sandbox.OutputQuery) (r sandbox.OutputReader, err error) {
	defer func() { m.recordOperation(ctx, "Output", err) }()
	var dir string
	switch q.Stream {
	case sandbox.Stdout:
		dir = wire.StdoutDir
	case sandbox.Stderr:
		dir = wire.StderrDir
	default:
		return nil, fmt.Errorf("%w: stream %q is neither stdout nor stderr", sandbox.ErrInvalidRequest, q.Stream)
	}
	if q.Offset < 0 {
		return nil, fmt.Errorf("%w: offset %d is negative", sandbox.ErrInvalidRequest, q.Offset)
	}
	cmd, sb, err := m.ioCommandTarget(ctx, commandID)
	if err != nil {
		return nil, err
	}
	follow := q.Follow && cmd.State != string(sandbox.CommandFinished)

	send := func(_ context.Context, w io.Writer) error {
		payload, err := wire.EncodeMessage(wire.OutputRequest{Stream: dir, Offset: q.Offset, Follow: follow})
		if err != nil {
			return err
		}
		if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
			return err
		}
		// The supervisor may have answered and exited already; what it sent
		// decides the outcome, so a failed end frame is not an error here.
		_ = wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd})
		return nil
	}
	reader := &ioOutputReader{
		m:      m,
		sb:     sb,
		pos:    q.Offset,
		follow: follow,
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
	if follow && cmd.State == string(sandbox.CommandRunning) {
		grace := max(m.tunables.startGrace(ctx), m.tunables.execTimeout(ctx))
		timer := m.clock.NewTimer(grace)
		go reader.askStateAfterGrace(ctx, timer, cmd)
	} else {
		close(reader.done)
	}
	reader.stream = ioOpenStream(ctx, m.caller, sb, supervisorCall{
		Sub:       string(wire.SubOutput),
		CommandID: commandID,
		Streaming: true,
		Send:      send,
	})
	return reader, nil
}

// ioOutputReader reads one output stream. pos is the offset of the next byte
// Read delivers, which is the first byte of buf while buf is not empty.
type ioOutputReader struct {
	m      *manager
	sb     sandboxRow
	stream *ioStream
	follow bool

	buf     []byte
	pos     int64
	pending *frame // received by Offset, not yet processed by Read
	err     error  // the sticky end of the stream

	closed   atomic.Bool
	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{} // closed when the state-asking goroutine has exited
}

var _ sandbox.OutputReader = (*ioOutputReader)(nil)

// Read delivers bytes of one data frame at most; it never joins the bytes on
// both sides of a gap.
func (r *ioOutputReader) Read(p []byte) (int, error) {
	if r.closed.Load() {
		return 0, ioStreamClosedError{}
	}
	for len(r.buf) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		if len(p) == 0 {
			return 0, nil
		}
		f, err := r.pull()
		if err != nil {
			r.finish(err)
			return 0, err
		}
		if err := r.accept(f); err != nil {
			r.finish(err)
			return 0, err
		}
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	r.pos += int64(n)
	return n, nil
}

func (r *ioOutputReader) pull() (frame, error) {
	if f := r.pending; f != nil {
		r.pending = nil
		return *f, nil
	}
	return r.stream.next()
}

// accept validates a response frame and makes its bytes the buffer. A frame
// without bytes only moves the position to its offset.
func (r *ioOutputReader) accept(f frame) error {
	if f.Kind != byte(wire.KindData) {
		return r.m.ioMalformed(r.stream.parent, r.sb.ID, wire.SubOutput)
	}
	offset, data, err := wire.DecodeOutputChunk(f.Payload)
	if err != nil || offset < r.pos {
		return r.m.ioMalformed(r.stream.parent, r.sb.ID, wire.SubOutput)
	}
	r.pos = offset
	if len(data) > 0 {
		r.buf = data
	}
	return nil
}

// Offset returns the stream offset of the next byte Read delivers. It does not
// block: a gap in front of a frame that has not arrived yet shows only after
// the bytes before it are read. A data frame received ahead of Read moves the
// position to its offset, so the value never decreases.
func (r *ioOutputReader) Offset() int64 {
	if len(r.buf) > 0 || r.err != nil || r.closed.Load() {
		return r.pos
	}
	if r.pending == nil {
		select {
		case f, ok := <-r.stream.frames:
			if !ok {
				return r.pos
			}
			r.pending = &f
		default:
			return r.pos
		}
	}
	if r.pending.Kind == byte(wire.KindData) {
		if offset, data, err := wire.DecodeOutputChunk(r.pending.Payload); err == nil && offset >= r.pos {
			r.pos = offset
			if len(data) == 0 {
				r.pending = nil
			}
		}
	}
	return r.pos
}

// Close cancels the call, stops the state timer and waits for both to end. It
// is safe to call more than once. Bytes already delivered stay delivered.
func (r *ioOutputReader) Close() error {
	r.closed.Store(true)
	r.stopTimer()
	return r.stream.Close()
}

// finish ends the stream with err: the call is cancelled and the timer stops.
func (r *ioOutputReader) finish(err error) {
	r.err = err
	r.stopTimer()
	_ = r.stream.Close()
}

func (r *ioOutputReader) stopTimer() {
	r.stopOnce.Do(func() { close(r.stop) })
	<-r.done
}

// askStateAfterGrace asks for the command's state once when timer fires,
// unless the reader has stopped first. What the answer says is for refresh to
// record; the stream ends by the supervisor's end frame.
func (r *ioOutputReader) askStateAfterGrace(ctx context.Context, timer clock.Timer, cmd commandRow) {
	defer close(r.done)
	defer timer.Stop()
	select {
	case <-r.stop:
		return
	case <-timer.C():
	}
	select {
	case <-r.stop:
		return
	default:
	}
	askCtx, release := r.m.cleanupContext(ctx)
	defer release()
	_, _ = r.m.refresher.refresh(askCtx, r.sb, []commandRow{cmd})
}
