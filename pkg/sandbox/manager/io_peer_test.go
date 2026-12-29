package manager

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// ioPeerScript is the supervisor's side of one call.
type ioPeerScript func(c *ioPeerConn) error

// ioPeer is a supervisorCaller that answers as the supervisor program does.
// Send writes into a pipe the script reads with the wire codecs, and the
// script's replies reach Recv. The call returns after the script and Send
// have, with the first error either of them raised; when the script ends the
// request pipe is closed, as Exec closes standard input at exit, and the
// attempt's ctx ends before the call waits for Send.
type ioPeer struct {
	script ioPeerScript

	mu          sync.Mutex
	subs        []string
	received    []wire.Frame
	inFlight    int
	maxInFlight int
	sendErrs    []error // what each Send returned
}

var _ supervisorCaller = (*ioPeer)(nil)

// ioPeerConn is what a script reads and writes.
type ioPeerConn struct {
	peer *ioPeer
	ctx  context.Context
	req  *io.PipeReader
	recv func(frame) error
	fail func(error)
}

func (p *ioPeer) call(ctx context.Context, _ sandboxRow, c supervisorCall) error {
	p.mu.Lock()
	p.subs = append(p.subs, c.Sub)
	p.mu.Unlock()

	pr, pw := io.Pipe()
	stop := context.AfterFunc(ctx, func() { _ = pr.CloseWithError(ctx.Err()) })
	defer stop()

	var (
		firstMu sync.Mutex
		first   error
	)
	fail := func(err error) {
		firstMu.Lock()
		defer firstMu.Unlock()
		if first == nil {
			first = err
		}
	}
	conn := &ioPeerConn{peer: p, ctx: ctx, req: pr, recv: c.Recv, fail: fail}

	attempt, endAttempt := context.WithCancel(ctx)
	defer endAttempt()
	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		err := c.Send(attempt, pw)
		p.mu.Lock()
		p.sendErrs = append(p.sendErrs, err)
		p.mu.Unlock()
		if err != nil {
			fail(err)
		}
	}()
	if err := p.script(conn); err != nil {
		fail(err)
	}
	_ = pr.CloseWithError(io.ErrClosedPipe)
	endAttempt()
	<-sendDone
	_ = pw.Close()

	firstMu.Lock()
	defer firstMu.Unlock()
	return first
}

// expectSendReturnedNil fails the case when a Send returned an error. A
// request the supervisor stops reading is not the result of the call, so Send
// has to leave the verdict to the response.
func (p *ioPeer) expectSendReturnedNil(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.sendErrs) == 0 {
		t.Error("Send was never called")
	}
	for i, err := range p.sendErrs {
		if err != nil {
			t.Errorf("Send call %d returned %v, want nil after the supervisor stopped reading", i, err)
		}
	}
}

func (p *ioPeer) snapshot() (frames []wire.Frame, maxInFlight int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]wire.Frame(nil), p.received...), p.maxInFlight
}

// read returns the next request frame and records it. A data frame counts as
// in flight until the script acknowledges it.
func (c *ioPeerConn) read() (wire.Frame, error) {
	f, err := wire.ReadFrame(c.req, wire.MaxDataPayload)
	if err != nil {
		return wire.Frame{}, err
	}
	c.peer.mu.Lock()
	defer c.peer.mu.Unlock()
	c.peer.received = append(c.peer.received, f)
	if f.Kind == wire.KindData {
		c.peer.inFlight++
		c.peer.maxInFlight = max(c.peer.maxInFlight, c.peer.inFlight)
	}
	return f, nil
}

// readHeader reads the request header into m.
func (c *ioPeerConn) readHeader(m wire.Message) error {
	f, err := c.read()
	if err != nil {
		return err
	}
	if f.Kind != wire.KindHeader {
		return errors.New("io peer: the first request frame is not a header")
	}
	return wire.DecodeMessage(f.Payload, m)
}

// reply sends one response frame to Recv.
func (c *ioPeerConn) reply(k wire.Kind, payload []byte) error {
	if err := c.recv(frame{Kind: byte(k), Payload: payload}); err != nil {
		c.fail(err)
		return err
	}
	return nil
}

func (c *ioPeerConn) replyHeader(m wire.Message) error {
	p, err := wire.EncodeMessage(m)
	if err != nil {
		return err
	}
	return c.reply(wire.KindHeader, p)
}

func (c *ioPeerConn) replyEnd() error { return c.reply(wire.KindEnd, nil) }

// ack confirms one data frame with the running total of an input call.
func (c *ioPeerConn) ack(written int64) error {
	c.peer.mu.Lock()
	c.peer.inFlight--
	c.peer.mu.Unlock()
	return c.reply(wire.KindAck, wire.EncodeAck(written))
}

func (c *ioPeerConn) replyOutput(offset int64, data []byte) error {
	return c.reply(wire.KindData, wire.EncodeOutputChunk(offset, data))
}

// hold blocks until gate closes or the call's ctx ends.
func (c *ioPeerConn) hold(gate <-chan struct{}) error {
	select {
	case <-gate:
		return nil
	case <-c.ctx.Done():
		return c.ctx.Err()
	}
}

// hangUp closes the request pipe now, so the next write of Send fails.
func (c *ioPeerConn) hangUp() { _ = c.req.CloseWithError(io.ErrClosedPipe) }

// ioPeerAckEach reads an input request, acknowledges every data frame, and
// answers with code and the total once the end frame arrives.
func ioPeerAckEach(code wire.Code) ioPeerScript {
	return func(c *ioPeerConn) error {
		var req wire.InputRequest
		if err := c.readHeader(&req); err != nil {
			return err
		}
		return c.ackRest(code, 0)
	}
}

// ackRest acknowledges every further data frame, counting on from total, and
// answers with code once the end frame arrives.
func (c *ioPeerConn) ackRest(code wire.Code, total int64) error {
	for {
		f, err := c.read()
		if err != nil {
			return err
		}
		switch f.Kind {
		case wire.KindData:
			total += int64(len(f.Payload))
			if err := c.ack(total); err != nil {
				return err
			}
		case wire.KindEnd:
			if err := c.replyHeader(wire.InputResponse{Code: code, Written: total}); err != nil {
				return err
			}
			return c.replyEnd()
		}
	}
}

// ioPeerReplies collects what Recv saw.
type ioPeerReplies struct {
	mu     sync.Mutex
	frames []frame
	acked  chan struct{}
}

func ioNewPeerReplies() *ioPeerReplies { return &ioPeerReplies{acked: make(chan struct{}, 16)} }

func (r *ioPeerReplies) recv(f frame) error {
	r.mu.Lock()
	r.frames = append(r.frames, f)
	r.mu.Unlock()
	if f.Kind == byte(wire.KindAck) {
		r.acked <- struct{}{}
	}
	return nil
}

func (r *ioPeerReplies) kinds() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	kinds := make([]byte, len(r.frames))
	for i, f := range r.frames {
		kinds[i] = f.Kind
	}
	return kinds
}

// ioPeerHeader writes the request header from the goroutine of Send, so it
// reports with Errorf and returns the error instead of stopping the case.
func ioPeerHeader(t *testing.T, w io.Writer, m wire.Message) error {
	t.Helper()
	p, err := wire.EncodeMessage(m)
	if err != nil {
		t.Errorf("encoding the request header: %v", err)
		return err
	}
	if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: p}); err != nil {
		t.Errorf("writing the request header: %v", err)
		return err
	}
	return nil
}

// TestWriteInputPeerAcksEachFrameBeforeTheNext checks that the scripted
// input peer acknowledges each data frame with the running byte total before
// reading the next, and ends with a response header carrying the total.
func TestWriteInputPeerAcksEachFrameBeforeTheNext(t *testing.T) {
	chunks := [][]byte{[]byte("abc"), []byte("de"), []byte("fghi")}
	peer := &ioPeer{script: ioPeerAckEach(wire.CodeOK)}
	replies := ioNewPeerReplies()
	send := func(_ context.Context, w io.Writer) error {
		if err := ioPeerHeader(t, w, wire.InputRequest{}); err != nil {
			return err
		}
		for _, ch := range chunks {
			if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindData, Payload: ch}); err != nil {
				return err
			}
			select {
			case <-replies.acked:
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Error("no acknowledgement arrived")
				return context.DeadlineExceeded
			}
		}
		return wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd})
	}
	err := peer.call(t.Context(), sandboxRow{}, supervisorCall{Sub: string(wire.SubInput), Send: send, Recv: replies.recv})
	if err != nil {
		t.Fatalf("call: %v", err)
	}

	frames, maxInFlight := peer.snapshot()
	if maxInFlight != 1 {
		t.Errorf("most data frames in flight = %d, want 1", maxInFlight)
	}
	if len(frames) != 1+len(chunks)+1 {
		t.Fatalf("the peer received %d frames, want %d", len(frames), 1+len(chunks)+1)
	}
	for i, ch := range chunks {
		if got := frames[1+i]; got.Kind != wire.KindData || string(got.Payload) != string(ch) {
			t.Errorf("request frame %d = %c %q, want data %q", 1+i, got.Kind, got.Payload, ch)
		}
	}
	wantKinds := []byte{'A', 'A', 'A', 'H', 'E'}
	if got := replies.kinds(); string(got) != string(wantKinds) {
		t.Errorf("response kinds = %q, want %q", got, wantKinds)
	}
	var written []int64
	for _, f := range replies.frames[:3] {
		n, err := wire.DecodeAck(f.Payload)
		if err != nil {
			t.Fatalf("decoding an acknowledgement: %v", err)
		}
		written = append(written, n)
	}
	if written[0] != 3 || written[1] != 5 || written[2] != 9 {
		t.Errorf("acknowledged totals = %v, want [3 5 9]", written)
	}
	var resp wire.InputResponse
	if err := wire.DecodeMessage(replies.frames[3].Payload, &resp); err != nil || resp.Written != 9 {
		t.Errorf("response header = %+v (%v), want Written 9", resp, err)
	}
}

// TestWriteInputPeerAnswersEarlyAndSendFails checks that when the scripted
// peer replies and hangs up while Send is still writing, the call returns
// Send's write error and Recv has received the whole reply.
func TestWriteInputPeerAnswersEarlyAndSendFails(t *testing.T) {
	peer := &ioPeer{script: func(c *ioPeerConn) error {
		var req wire.InputRequest
		if err := c.readHeader(&req); err != nil {
			return err
		}
		if err := c.replyHeader(wire.InputResponse{Code: wire.CodeNoInput}); err != nil {
			return err
		}
		if err := c.replyEnd(); err != nil {
			return err
		}
		c.hangUp()
		return nil
	}}
	replies := ioNewPeerReplies()
	send := func(_ context.Context, w io.Writer) error {
		if err := ioPeerHeader(t, w, wire.InputRequest{}); err != nil {
			return err
		}
		for {
			if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindData, Payload: []byte("x")}); err != nil {
				return err
			}
		}
	}
	err := peer.call(t.Context(), sandboxRow{}, supervisorCall{Sub: string(wire.SubInput), Send: send, Recv: replies.recv})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("call = %v, want the write error of Send", err)
	}
	if got := replies.kinds(); string(got) != "HE" {
		t.Errorf("response kinds = %q, want %q", got, "HE")
	}
}

// TestWriteInputPeerEndsWithoutAnEndFrame checks that a scripted peer that
// ends after a header, with no end frame, delivers only the header to Recv
// and lets the call return without an error.
func TestWriteInputPeerEndsWithoutAnEndFrame(t *testing.T) {
	peer := &ioPeer{script: func(c *ioPeerConn) error {
		var req wire.InputRequest
		if err := c.readHeader(&req); err != nil {
			return err
		}
		if _, err := c.read(); err != nil {
			return err
		}
		return c.replyHeader(wire.InputResponse{Code: wire.CodeOK})
	}}
	replies := ioNewPeerReplies()
	send := func(_ context.Context, w io.Writer) error {
		if err := ioPeerHeader(t, w, wire.InputRequest{}); err != nil {
			return err
		}
		return wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd})
	}
	if err := peer.call(t.Context(), sandboxRow{}, supervisorCall{Send: send, Recv: replies.recv}); err != nil {
		t.Fatalf("call = %v, want nil", err)
	}
	if got := replies.kinds(); string(got) != "H" {
		t.Errorf("response kinds = %q, want %q", got, "H")
	}
}

// TestWriteInputPeerRepliesWhatIsScripted checks that the scripted peer
// delivers the output frames, malformed header frame and end frame its
// script writes, in order, with offsets and bytes intact.
func TestWriteInputPeerRepliesWhatIsScripted(t *testing.T) {
	peer := &ioPeer{script: func(c *ioPeerConn) error {
		if err := c.replyOutput(0, []byte("ab")); err != nil {
			return err
		}
		if err := c.replyOutput(10, []byte("cd")); err != nil {
			return err
		}
		if err := c.reply(wire.KindHeader, []byte("not json")); err != nil {
			return err
		}
		return c.replyEnd()
	}}
	replies := ioNewPeerReplies()
	send := func(context.Context, io.Writer) error { return nil }
	if err := peer.call(t.Context(), sandboxRow{}, supervisorCall{Send: send, Recv: replies.recv}); err != nil {
		t.Fatalf("call: %v", err)
	}
	if got := replies.kinds(); string(got) != "DDHE" {
		t.Fatalf("response kinds = %q, want %q", got, "DDHE")
	}
	for i, want := range []struct {
		offset int64
		data   string
	}{{0, "ab"}, {10, "cd"}} {
		offset, data, err := wire.DecodeOutputChunk(replies.frames[i].Payload)
		if err != nil || offset != want.offset || string(data) != want.data {
			t.Errorf("chunk %d = %d %q (%v), want %d %q", i, offset, data, err, want.offset, want.data)
		}
	}
	var resp wire.InputResponse
	if err := wire.DecodeMessage(replies.frames[2].Payload, &resp); err == nil {
		t.Error("the malformed header frame decoded")
	}
}

// TestWriteInputPeerRecvErrorAbortsTheCall checks that an error of Recv
// aborts the scripted call and is the error it returns, not the write error
// that the abort causes in Send.
func TestWriteInputPeerRecvErrorAbortsTheCall(t *testing.T) {
	boom := errors.New("recv failed")
	peer := &ioPeer{script: func(c *ioPeerConn) error {
		var req wire.InputRequest
		if err := c.readHeader(&req); err != nil {
			return err
		}
		return c.replyEnd()
	}}
	send := func(_ context.Context, w io.Writer) error {
		if err := ioPeerHeader(t, w, wire.InputRequest{}); err != nil {
			return err
		}
		for {
			if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindData, Payload: []byte("x")}); err != nil {
				return err
			}
		}
	}
	err := peer.call(t.Context(), sandboxRow{}, supervisorCall{Send: send, Recv: func(frame) error { return boom }})
	if !errors.Is(err, boom) {
		t.Fatalf("call = %v, want the error of Recv, not the write error it caused in Send", err)
	}
}

// TestWriteInputPeerHoldsUntilReleased checks that a scripted peer that
// holds does not answer until it is released, and then finishes the call.
func TestWriteInputPeerHoldsUntilReleased(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		peer := &ioPeer{script: func(c *ioPeerConn) error {
			if err := c.hold(gate); err != nil {
				return err
			}
			return c.replyEnd()
		}}
		replies := ioNewPeerReplies()
		done := make(chan error, 1)
		go func() {
			done <- peer.call(t.Context(), sandboxRow{}, supervisorCall{
				Send: func(context.Context, io.Writer) error { return nil }, Recv: replies.recv,
			})
		}()
		synctest.Wait()
		if got := replies.kinds(); len(got) != 0 {
			t.Fatalf("the peer answered %q before it was released", got)
		}
		close(gate)
		synctest.Wait()
		if err := <-done; err != nil {
			t.Fatalf("call: %v", err)
		}
		if got := replies.kinds(); string(got) != "E" {
			t.Errorf("response kinds = %q, want %q", got, "E")
		}
	})
}
