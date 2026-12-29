//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// inputTestTiming is the retry budget of the calls under test, scaled for a loaded host.
func inputTestTiming() lostTiming {
	return lostTiming{Total: coretest.Scale(30 * time.Second), Interval: coretest.Scale(5 * time.Millisecond)}
}

func inputTestInput(ctx context.Context, inv invocation) int {
	return inputRun(ctx, inv, inputTestTiming())
}

func inputTestResize(ctx context.Context, inv invocation) int {
	return resizeRun(ctx, inv, inputTestTiming())
}

// inputCall is one running input or resize call whose standard streams the test holds.
type inputCall struct {
	t      *testing.T
	stdin  *io.PipeWriter
	stdout *io.PipeReader
	stderr *bytes.Buffer
	exit   chan int
}

// inputStart runs h on record r with pipes for standard input and output.
func inputStart(t *testing.T, h handler, r *queryRecord) *inputCall {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &inputCall{t: t, stdin: inW, stdout: outR, stderr: &bytes.Buffer{}, exit: make(chan int, 1)}
	inv := invocation{Root: r.Root, CommandID: r.ID, Stdin: inR, Stdout: outW, Stderr: c.stderr}
	go func() {
		code := h(context.Background(), inv)
		_ = outW.Close()
		c.exit <- code
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outR.Close()
		_ = inR.Close()
	})
	return c
}

func (c *inputCall) send(k wire.Kind, payload []byte) {
	c.t.Helper()
	if err := wire.WriteFrame(c.stdin, wire.Frame{Kind: k, Payload: payload}); err != nil {
		c.t.Fatalf("writing a frame to standard input: %v", err)
	}
}

func (c *inputCall) sendHeader(m wire.Message) {
	c.t.Helper()
	p, err := wire.EncodeMessage(m)
	if err != nil {
		c.t.Fatal(err)
	}
	c.send(wire.KindHeader, p)
}

func (c *inputCall) read() (wire.Frame, error) {
	return wire.ReadFrame(c.stdout, wire.MaxDataPayload)
}

func (c *inputCall) mustRead(kind wire.Kind) wire.Frame {
	c.t.Helper()
	f, err := c.read()
	if err != nil {
		c.t.Fatalf("reading a frame from standard output: %v", err)
	}
	if f.Kind != kind {
		c.t.Fatalf("frame kind = %q, want %q", byte(f.Kind), byte(kind))
	}
	return f
}

// finish reads the answer header and the end frame, then waits for the exit code.
func (c *inputCall) finishInput() (wire.InputResponse, int) {
	c.t.Helper()
	var resp wire.InputResponse
	if err := wire.DecodeMessage(c.mustRead(wire.KindHeader).Payload, &resp); err != nil {
		c.t.Fatal(err)
	}
	c.mustRead(wire.KindEnd)
	return resp, c.wait()
}

func (c *inputCall) finishSimple() (wire.SimpleResponse, int) {
	c.t.Helper()
	var resp wire.SimpleResponse
	if err := wire.DecodeMessage(c.mustRead(wire.KindHeader).Payload, &resp); err != nil {
		c.t.Fatal(err)
	}
	c.mustRead(wire.KindEnd)
	return resp, c.wait()
}

func (c *inputCall) wait() int {
	c.t.Helper()
	select {
	case code := <-c.exit:
		return code
	case <-time.After(coretest.Scale(10 * time.Second)):
		c.t.Fatal("the call did not exit")
		return -1
	}
}

// failed waits for the call to exit and checks that it ended without an end frame, with one line
// of standard error and exit code 1.
func (c *inputCall) failed() {
	c.t.Helper()
	rest := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(c.stdout)
		rest <- b
	}()
	code := c.wait()
	if code != inputFailed {
		c.t.Errorf("exit code = %d, want %d", code, inputFailed)
	}
	for _, f := range inputParse(c.t, <-rest) {
		if f.Kind == wire.KindEnd || f.Kind == wire.KindHeader {
			c.t.Errorf("a failed call wrote a %q frame", byte(f.Kind))
		}
	}
	if n := strings.Count(c.stderr.String(), "\n"); n != 1 {
		c.t.Errorf("standard error = %q, want one line", c.stderr.String())
	}
}

// inputParse splits bytes into frames; a short tail is ignored.
func inputParse(t *testing.T, b []byte) []wire.Frame {
	t.Helper()
	var out []wire.Frame
	r := bytes.NewReader(b)
	for {
		f, err := wire.ReadFrame(r, wire.MaxDataPayload)
		if err != nil {
			return out
		}
		out = append(out, f)
	}
}

// inputCtlRequest reads the CtlRequest header of a connection.
func inputCtlRequest(t *testing.T, q queryFrames) wire.CtlRequest {
	t.Helper()
	var req wire.CtlRequest
	f := q.read(t)
	if f.Kind != wire.KindHeader {
		t.Errorf("fake ctl: first frame is %q", byte(f.Kind))
	}
	if err := wire.DecodeHeader(f.Payload, &req); err != nil {
		t.Errorf("fake ctl: %v", err)
	}
	return req
}

func inputCtlRespond(t *testing.T, q queryFrames, op wire.CtlOp, resp wire.CtlResponse) {
	t.Helper()
	p, err := wire.EncodeCtlResponse(op, resp)
	if err != nil {
		t.Error(err)
	}
	q.write(t, wire.KindHeader, p)
	q.write(t, wire.KindEnd, nil)
}

// inputCtlAcker serves an input connection the way the supervisor process does: each data frame
// is acked with the running total times mult, then the end frame is answered with code. It returns
// the data it received.
func inputCtlAcker(t *testing.T, conn net.Conn, code wire.Code, mult int64) []byte {
	t.Helper()
	q := queryFrames{conn}
	if req := inputCtlRequest(t, q); req.Op != wire.CtlInput {
		t.Errorf("fake ctl: op = %q", req.Op)
	}
	var got []byte
	var total int64
	for {
		f := q.read(t)
		switch f.Kind {
		case wire.KindData:
			got = append(got, f.Payload...)
			total += int64(len(f.Payload))
			q.write(t, wire.KindAck, wire.EncodeAck(total*mult))
		case wire.KindEnd:
			inputCtlRespond(t, q, wire.CtlInput, wire.CtlResponse{Code: code, Written: total * mult})
			return got
		default:
			t.Errorf("fake ctl: frame %q", byte(f.Kind))
			return got
		}
	}
}

func inputDecodeAck(t *testing.T, f wire.Frame) int64 {
	t.Helper()
	n, err := wire.DecodeAck(f.Payload)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestInputForwardsFramesWithAcks checks that an input call forwards each data frame to the
// command's ctl socket, acknowledges it to the caller with the running byte total, and answers with
// the total written after the end frame.
func TestInputForwardsFramesWithAcks(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	// The handler answers before it hands the data over, so the call can return first.
	received := make(chan []byte, 1)
	queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		got := inputCtlAcker(t, conn, wire.CodeOK, 1)
		select {
		case received <- got:
		default:
			t.Errorf("fake ctl: another connection received %q", got)
		}
	})
	c := inputStart(t, inputTestInput, r)
	c.sendHeader(wire.InputRequest{})
	for i, chunk := range []string{"abc", "defgh", "i"} {
		c.send(wire.KindData, []byte(chunk))
		want := int64(len("abcdefghi"[:[]int{3, 8, 9}[i]]))
		if got := inputDecodeAck(t, c.mustRead(wire.KindAck)); got != want {
			t.Fatalf("ack %d = %d, want %d", i, got, want)
		}
	}
	c.send(wire.KindEnd, nil)
	resp, code := c.finishInput()
	if code != 0 || resp.Code != wire.CodeOK || resp.Written != 9 {
		t.Fatalf("answer = %+v, exit %d", resp, code)
	}
	select {
	case got := <-received:
		if string(got) != "abcdefghi" {
			t.Fatalf("ctl received %q", got)
		}
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("the fake ctl never handed over what it received")
	}
}

// TestInputWrittenFromCtl checks that the byte counts an input call acknowledges and answers come
// from the ctl socket's replies, counted per connection, and not from the data frames it forwarded.
func TestInputWrittenFromCtl(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	// Each connection counts from 0, and this stand-in reports ten times the bytes it got, a
	// number the program could not have computed from the data frames.
	queryListenCtl(t, r.Dir(), func(conn net.Conn) { inputCtlAcker(t, conn, wire.CodeOK, 10) })
	for i, data := range []string{"abcd", "xy"} {
		c := inputStart(t, inputTestInput, r)
		c.sendHeader(wire.InputRequest{})
		c.send(wire.KindData, []byte(data))
		want := int64(len(data) * 10)
		if got := inputDecodeAck(t, c.mustRead(wire.KindAck)); got != want {
			t.Fatalf("call %d: ack = %d, want %d", i, got, want)
		}
		c.send(wire.KindEnd, nil)
		resp, code := c.finishInput()
		if code != 0 || resp.Code != wire.CodeOK || resp.Written != want {
			t.Fatalf("call %d: answer = %+v, exit %d, want written %d", i, resp, code, want)
		}
	}
}

// TestInputClosesOnSecondConnection checks that an input call asked to close the input sends the
// close on a second ctl connection after the data, relays that reply's code with the bytes written,
// and closes even when no data was sent but not after a refused input.
func TestInputClosesOnSecondConnection(t *testing.T) {
	for _, closeCode := range []wire.Code{wire.CodeOK, wire.CodeNoInput, wire.CodeInvalid, wire.CodeFinished} {
		t.Run(string(closeCode), func(t *testing.T) {
			r := queryNewRecord(t, "c1")
			r.Claim()
			var mu sync.Mutex
			var ops []wire.CtlOp
			queryListenCtl(t, r.Dir(), func(conn net.Conn) {
				q := queryFrames{conn}
				req := inputCtlRequest(t, q)
				mu.Lock()
				ops = append(ops, req.Op)
				mu.Unlock()
				switch req.Op {
				case wire.CtlInput:
					for f := q.read(t); f.Kind == wire.KindData; f = q.read(t) {
						q.write(t, wire.KindAck, wire.EncodeAck(int64(len(f.Payload))))
					}
					inputCtlRespond(t, q, wire.CtlInput, wire.CtlResponse{Code: wire.CodeOK, Written: 4})
				case wire.CtlClose:
					q.read(t)
					inputCtlRespond(t, q, wire.CtlClose, wire.CtlResponse{Code: closeCode})
				default:
					t.Errorf("fake ctl: op %q", req.Op)
				}
			})
			c := inputStart(t, inputTestInput, r)
			c.sendHeader(wire.InputRequest{Close: true})
			c.send(wire.KindData, []byte("data"))
			c.mustRead(wire.KindAck)
			c.send(wire.KindEnd, nil)
			resp, code := c.finishInput()
			if code != 0 || resp.Code != closeCode || resp.Written != 4 {
				t.Fatalf("answer = %+v, exit %d", resp, code)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(ops) != 2 || ops[0] != wire.CtlInput || ops[1] != wire.CtlClose {
				t.Fatalf("ctl operations = %v, want input then close", ops)
			}
		})
	}

	t.Run("an empty input still closes", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		var mu sync.Mutex
		var ops []wire.CtlOp
		queryListenCtl(t, r.Dir(), func(conn net.Conn) {
			q := queryFrames{conn}
			req := inputCtlRequest(t, q)
			mu.Lock()
			ops = append(ops, req.Op)
			mu.Unlock()
			q.read(t)
			inputCtlRespond(t, q, req.Op, wire.CtlResponse{Code: wire.CodeOK})
		})
		c := inputStart(t, inputTestInput, r)
		c.sendHeader(wire.InputRequest{Close: true})
		c.send(wire.KindEnd, nil)
		resp, code := c.finishInput()
		if code != 0 || resp.Code != wire.CodeOK || resp.Written != 0 {
			t.Fatalf("answer = %+v, exit %d", resp, code)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(ops) != 2 || ops[1] != wire.CtlClose {
			t.Fatalf("ctl operations = %v", ops)
		}
	})

	t.Run("a refused input does not close", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Claim()
		srv := queryListenCtl(t, r.Dir(), func(conn net.Conn) {
			q := queryFrames{conn}
			inputCtlRequest(t, q)
			q.read(t)
			inputCtlRespond(t, q, wire.CtlInput, wire.CtlResponse{Code: wire.CodeNoInput})
		})
		c := inputStart(t, inputTestInput, r)
		c.sendHeader(wire.InputRequest{Close: true})
		c.send(wire.KindEnd, nil)
		resp, code := c.finishInput()
		if code != 0 || resp.Code != wire.CodeNoInput {
			t.Fatalf("answer = %+v, exit %d", resp, code)
		}
		if n := srv.Accepted(); n != 1 {
			t.Fatalf("connections = %d, want 1", n)
		}
	})
}

// TestInputRelaysRefusalCodes checks that a no-input or finished refusal from the ctl socket is
// relayed as the call's answer, whether it comes at the end frame or in place of an ack.
func TestInputRelaysRefusalCodes(t *testing.T) {
	for _, code := range []wire.Code{wire.CodeNoInput, wire.CodeFinished} {
		t.Run("at the end frame "+string(code), func(t *testing.T) {
			r := queryNewRecord(t, "c1")
			r.Claim()
			queryListenCtl(t, r.Dir(), func(conn net.Conn) {
				q := queryFrames{conn}
				inputCtlRequest(t, q)
				q.read(t)
				inputCtlRespond(t, q, wire.CtlInput, wire.CtlResponse{Code: code})
			})
			c := inputStart(t, inputTestInput, r)
			c.sendHeader(wire.InputRequest{})
			c.send(wire.KindEnd, nil)
			resp, exit := c.finishInput()
			if exit != 0 || resp.Code != code || resp.Written != 0 {
				t.Fatalf("answer = %+v, exit %d", resp, exit)
			}
		})
		t.Run("in place of an ack "+string(code), func(t *testing.T) {
			r := queryNewRecord(t, "c1")
			r.Claim()
			queryListenCtl(t, r.Dir(), func(conn net.Conn) {
				q := queryFrames{conn}
				inputCtlRequest(t, q)
				q.read(t)
				inputCtlRespond(t, q, wire.CtlInput, wire.CtlResponse{Code: code})
			})
			c := inputStart(t, inputTestInput, r)
			c.sendHeader(wire.InputRequest{})
			c.send(wire.KindData, []byte("x"))
			resp, exit := c.finishInput()
			if exit != 0 || resp.Code != code {
				t.Fatalf("answer = %+v, exit %d", resp, exit)
			}
		})
	}
}

// TestInputWithoutCtl checks that when the command's ctl socket cannot be reached an input call
// answers from the record: finished for a command with a status or a vanished supervisor, which it
// also settles as lost, and no input for one that was never claimed or never existed.
func TestInputWithoutCtl(t *testing.T) {
	exited := wire.Status{Reason: "exited", FinishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	for name, tc := range map[string]struct {
		setup func(*testing.T, *queryRecord)
		want  wire.Code
		lost  bool
	}{
		"status exists":         {func(_ *testing.T, r *queryRecord) { r.Claim(); r.Status(exited) }, wire.CodeFinished, false},
		"supervisor gone":       {func(_ *testing.T, r *queryRecord) { r.Claim(); r.Proc(lostGoneProc) }, wire.CodeFinished, true},
		"never claimed":         {func(*testing.T, *queryRecord) {}, wire.CodeNoInput, false},
		"no command directory":  {nil, wire.CodeNoInput, false},
		"refused socket, ended": {func(t *testing.T, r *queryRecord) { r.Claim(); r.Status(exited); queryRefusedSocket(t, r.Dir()) }, wire.CodeFinished, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := queryNewRecord(t, "c1")
			if tc.setup == nil {
				r = &queryRecord{t: t, Root: t.TempDir(), ID: "c1"}
			} else {
				tc.setup(t, r)
			}
			c := inputStart(t, inputTestInput, r)
			c.sendHeader(wire.InputRequest{})
			// The call answers without reading the frames behind the request.
			resp, exit := c.finishInput()
			if exit != 0 || resp.Code != tc.want || resp.Written != 0 {
				t.Fatalf("answer = %+v, exit %d, want %q", resp, exit, tc.want)
			}
			if tc.lost {
				if _, ok, err := lostReadStatus(r.Dir()); err != nil || !ok {
					t.Fatalf("the lost status was not written: %v", err)
				}
			}
		})
	}
}

// TestInputAbandonsOnStdinDisconnect checks that an input call whose caller disappears before the
// end frame closes the ctl connection without sending an end frame and fails.
func TestInputAbandonsOnStdinDisconnect(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	closed := make(chan struct{})
	queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		q := queryFrames{conn}
		inputCtlRequest(t, q)
		f := q.read(t)
		q.write(t, wire.KindAck, wire.EncodeAck(int64(len(f.Payload))))
		// The caller goes away before the end frame: the connection must be closed, with no end
		// frame sent first.
		next, err := wire.ReadFrame(conn, wire.MaxHeaderPayload)
		if err == nil {
			t.Errorf("fake ctl: got a %q frame after the caller left", byte(next.Kind))
		}
		close(closed)
	})
	c := inputStart(t, inputTestInput, r)
	c.sendHeader(wire.InputRequest{})
	c.send(wire.KindData, []byte("abc"))
	c.mustRead(wire.KindAck)
	_ = c.stdin.Close()
	inputWaitClosed(t, closed)
	c.failed()
}

// TestInputClosesCtlWhenAckWithheld checks that an input call waiting for an ack that never comes
// closes the ctl connection and fails when its caller disconnects.
func TestInputClosesCtlWhenAckWithheld(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	got := make(chan struct{})
	closed := make(chan struct{})
	queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		q := queryFrames{conn}
		inputCtlRequest(t, q)
		q.read(t)
		close(got)
		if _, err := wire.ReadFrame(conn, wire.MaxHeaderPayload); err == nil {
			t.Errorf("fake ctl: a frame arrived while the ack was withheld")
		}
		close(closed)
	})
	c := inputStart(t, inputTestInput, r)
	c.sendHeader(wire.InputRequest{})
	c.send(wire.KindData, []byte("abc"))
	inputWaitClosed(t, got)
	_ = c.stdin.Close()
	inputWaitClosed(t, closed)
	c.failed()
}

func inputWaitClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("timed out waiting for the fake ctl")
	}
}

// TestInputCtlDropsFinished checks that when the ctl connection drops because the command ended,
// the input call answers finished with the bytes acknowledged so far.
func TestInputCtlDropsFinished(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	n := 0
	queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		q := queryFrames{conn}
		inputCtlRequest(t, q)
		for {
			f := q.read(t)
			n++
			if n == 2 {
				// The command ends: its status appears and the connection drops.
				r.Status(wire.Status{Reason: "exited", FinishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)})
				return
			}
			q.write(t, wire.KindAck, wire.EncodeAck(int64(len(f.Payload))))
		}
	})
	c := inputStart(t, inputTestInput, r)
	c.sendHeader(wire.InputRequest{})
	c.send(wire.KindData, []byte("abc"))
	c.mustRead(wire.KindAck)
	c.send(wire.KindData, []byte("de"))
	resp, code := c.finishInput()
	if code != 0 || resp.Code != wire.CodeFinished || resp.Written != 3 {
		t.Fatalf("answer = %+v, exit %d, want finished with 3 written", resp, code)
	}
}

// TestInputCtlDropsMidRequest checks that an input call fails when the ctl connection drops right
// after the header, before the first ack or before the reply, while the command has no status.
func TestInputCtlDropsMidRequest(t *testing.T) {
	for name, drop := range map[string]func(*testing.T, queryFrames){
		"before the first ack":   func(t *testing.T, q queryFrames) { q.read(t) },
		"before the reply":       func(t *testing.T, q queryFrames) { q.read(t); q.write(t, wire.KindAck, wire.EncodeAck(1)); q.read(t) },
		"right after the header": func(*testing.T, queryFrames) {},
	} {
		t.Run(name, func(t *testing.T) {
			r := queryNewRecord(t, "c1")
			r.Claim()
			queryListenCtl(t, r.Dir(), func(conn net.Conn) {
				q := queryFrames{conn}
				inputCtlRequest(t, q)
				drop(t, q)
			})
			c := inputStart(t, inputTestInput, r)
			c.sendHeader(wire.InputRequest{})
			go func() {
				// The answers never come; the writes end when the call has failed.
				_ = wire.WriteFrame(c.stdin, wire.Frame{Kind: wire.KindData, Payload: []byte("a")})
				_ = wire.WriteFrame(c.stdin, wire.Frame{Kind: wire.KindEnd})
			}()
			c.failed()
		})
	}
}

// inputUnsettledRecord is a claimed command whose supervisor process cannot be judged: its proc
// file does not parse, so no judgement is ever confirmed and only the retry budget ends a call.
func inputUnsettledRecord(t *testing.T) *queryRecord {
	t.Helper()
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.write(wire.ProcFile, []byte("session=0\n"))
	return r
}

// TestInputUnsettledFailsWithinInjectedBudget checks that an input call for a command whose state
// never settles fails once the injected time budget is used up, not after the default one.
func TestInputUnsettledFailsWithinInjectedBudget(t *testing.T) {
	r := inputUnsettledRecord(t)
	timing := lostTiming{Total: coretest.Scale(50 * time.Millisecond), Interval: coretest.Scale(5 * time.Millisecond)}
	started := time.Now()
	c := inputStart(t, func(ctx context.Context, inv invocation) int { return inputRun(ctx, inv, timing) }, r)
	c.sendHeader(wire.InputRequest{})
	c.failed()
	if took, limit := time.Since(started), coretest.DeclaredAgainst(t, 0, 2*time.Second, lostDefaultTiming.Total); took > limit {
		t.Errorf("the call took %v, want it to end with the injected budget within %v", took, limit)
	}
}

// inputExpectEOF reads from conn once the call's standard input has closed and reports what the
// read returned: io.EOF when the call closed the connection, a deadline error when it did not.
func inputExpectEOF(conn net.Conn, res chan<- error) {
	_, err := wire.ReadFrame(conn, wire.MaxHeaderPayload)
	res <- err
}

func inputWantEOF(t *testing.T, res <-chan error) {
	t.Helper()
	select {
	case err := <-res:
		if !errors.Is(err, io.EOF) {
			t.Errorf("fake ctl read: %v, want io.EOF, the call closing the connection", err)
		}
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("timed out waiting for the fake ctl")
	}
}

// TestInputCloseStopsOnStdinDisconnect checks that an input call waiting for the reply to its close
// request stops, closing the ctl connection, and fails when its caller disconnects.
func TestInputCloseStopsOnStdinDisconnect(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	got := make(chan struct{})
	res := make(chan error, 1)
	queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		q := queryFrames{conn}
		switch req := inputCtlRequest(t, q); req.Op {
		case wire.CtlInput:
			for f := q.read(t); f.Kind == wire.KindData; f = q.read(t) {
				q.write(t, wire.KindAck, wire.EncodeAck(int64(len(f.Payload))))
			}
			inputCtlRespond(t, q, wire.CtlInput, wire.CtlResponse{Code: wire.CodeOK, Written: 3})
		case wire.CtlClose:
			q.read(t)
			close(got)
			inputExpectEOF(conn, res)
		}
	})
	c := inputStart(t, inputTestInput, r)
	c.sendHeader(wire.InputRequest{Close: true})
	c.send(wire.KindData, []byte("abc"))
	c.mustRead(wire.KindAck)
	c.send(wire.KindEnd, nil)
	inputWaitClosed(t, got)
	_ = c.stdin.Close()
	c.failed()
	inputWantEOF(t, res)
}

// TestInputReplyWaitStopsOnStdinDisconnect checks that an input call waiting for the reply to the
// end frame stops, closing the ctl connection, and fails when its caller disconnects.
func TestInputReplyWaitStopsOnStdinDisconnect(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	got := make(chan struct{})
	res := make(chan error, 1)
	queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		q := queryFrames{conn}
		inputCtlRequest(t, q)
		q.read(t)
		close(got)
		inputExpectEOF(conn, res)
	})
	c := inputStart(t, inputTestInput, r)
	c.sendHeader(wire.InputRequest{})
	c.send(wire.KindEnd, nil)
	inputWaitClosed(t, got)
	_ = c.stdin.Close()
	c.failed()
	inputWantEOF(t, res)
}

// TestInputDialStopsOnStdinDisconnect checks that an input call still waiting to reach the
// command's ctl socket stops and fails when its caller disconnects.
func TestInputDialStopsOnStdinDisconnect(t *testing.T) {
	r := inputUnsettledRecord(t)
	c := inputStart(t, inputTestInput, r)
	c.sendHeader(wire.InputRequest{})
	_ = c.stdin.Close()
	c.failed()
}

// inputPeeked is a connection whose first bytes were read ahead and are read again.
type inputPeeked struct {
	net.Conn
	r io.Reader
}

func (p inputPeeked) Read(b []byte) (int, error) { return p.r.Read(b) }

// TestInputRelaysFrameSentDuringDial checks that a data frame the caller sends while the call is
// still trying to reach the ctl socket is kept and forwarded once the socket comes up.
func TestInputRelaysFrameSentDuringDial(t *testing.T) {
	r := inputUnsettledRecord(t)
	c := inputStart(t, inputTestInput, r)
	c.sendHeader(wire.InputRequest{})
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_ = wire.WriteFrame(c.stdin, wire.Frame{Kind: wire.KindData, Payload: []byte("abc")})
	}()
	inputWaitClosed(t, sent)
	// The command's ctl comes up only now, while the call is still judging the command.
	queryListenCtl(t, r.Dir(), func(conn net.Conn) {
		// The call's own probes connect and leave without a byte.
		var first [1]byte
		if _, err := io.ReadFull(conn, first[:]); err != nil {
			return
		}
		inputCtlAcker(t, inputPeeked{Conn: conn, r: io.MultiReader(bytes.NewReader(first[:]), conn)}, wire.CodeOK, 1)
	})
	if got := inputDecodeAck(t, c.mustRead(wire.KindAck)); got != 3 {
		t.Fatalf("ack = %d, want 3", got)
	}
	c.send(wire.KindEnd, nil)
	if resp, code := c.finishInput(); code != 0 || resp.Code != wire.CodeOK || resp.Written != 3 {
		t.Fatalf("answer = %+v, exit %d", resp, code)
	}
}

// TestInputRejectsBadRequest checks that an input call whose first frame is not a request header
// fails.
func TestInputRejectsBadRequest(t *testing.T) {
	r := queryNewRecord(t, "c1")
	c := inputStart(t, inputTestInput, r)
	c.send(wire.KindData, []byte("x"))
	c.failed()
}
