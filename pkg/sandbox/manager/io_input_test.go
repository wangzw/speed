package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// ioInputFixture is a manager over a real database with commands in every
// state WriteInput distinguishes, and a caller the case sets.
type ioInputFixture struct {
	m     *manager
	acme  context.Context
	other context.Context
	logs  *ioLogBuffer
}

type ioLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *ioLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *ioLogBuffer) records(t *testing.T) []map[string]any {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	dec := json.NewDecoder(bytes.NewReader(b.buf.Bytes()))
	for dec.More() {
		var rec map[string]any
		if err := dec.Decode(&rec); err != nil {
			t.Fatalf("decoding a log line: %v", err)
		}
		out = append(out, rec)
	}
	return out
}

func ioNewInputFixture(t *testing.T, e engine) *ioInputFixture {
	t.Helper()
	database := openSandboxDatabase(t, e)
	logs := &ioLogBuffer{}
	m, err := newManager(deps{
		DB: database.DB(), Dialect: database.Dialect(), Runtime: &fakeRuntime{}, Tunables: newFakeTunables(),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)),
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	for id, state := range map[string]string{"sbx-run": rowStateRunning, "sbx-sus": rowStateSuspended, "sbx-dead": rowStateDestroyed} {
		row := tablesSandboxRow(t, id, tablesDeclaration())
		row.IdempotencyKey = nil
		row.State = state
		if err := tablesCreate(t, database, &row); err != nil {
			t.Fatalf("seeding sandbox %s: %v", id, err)
		}
	}
	tty := &sandbox.TerminalSize{Rows: 24, Cols: 80}
	for _, c := range []struct {
		id, sandboxID string
		spec          sandbox.CommandSpec
		finished      bool
	}{
		{"cmd-stdin", "sbx-run", sandbox.CommandSpec{Argv: []string{"cat"}, Stdin: true}, false},
		{"cmd-tty", "sbx-run", sandbox.CommandSpec{Argv: []string{"sh"}, TTY: tty}, false},
		{"cmd-none", "sbx-run", sandbox.CommandSpec{Argv: []string{"true"}}, false},
		{"cmd-done", "sbx-run", sandbox.CommandSpec{Argv: []string{"cat"}, Stdin: true}, true},
		{"cmd-sus", "sbx-sus", sandbox.CommandSpec{Argv: []string{"cat"}, Stdin: true}, false},
		{"cmd-dead", "sbx-dead", sandbox.CommandSpec{Argv: []string{"cat"}, Stdin: true}, false},
	} {
		row := tablesCommandRow(t, c.id, c.sandboxID, c.spec)
		if c.finished {
			row.State = rowCommandFinished
		}
		if err := tablesCreate(t, database, &row); err != nil {
			t.Fatalf("seeding command %s: %v", c.id, err)
		}
	}
	return &ioInputFixture{
		m:     m,
		acme:  database.enter(t, string(tablesTestTenant)),
		other: database.enter(t, "other"),
		logs:  logs,
	}
}

// ioInputCaller runs a peer the way call does: an error of Send aborts the
// attempt and is the error of the call.
type ioInputCaller struct{ peer *ioPeer }

func (c ioInputCaller) call(ctx context.Context, sb sandboxRow, sc supervisorCall) error {
	attempt, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu      sync.Mutex
		sendErr error
	)
	send := sc.Send
	sc.Send = func(ctx context.Context, w io.Writer) error {
		err := send(ctx, w)
		if err != nil {
			mu.Lock()
			sendErr = err
			mu.Unlock()
			cancel()
		}
		return err
	}
	err := c.peer.call(attempt, sb, sc)
	mu.Lock()
	defer mu.Unlock()
	if sendErr != nil {
		return sendErr
	}
	return err
}

// ioFuncCaller is a supervisorCaller written as a function.
type ioFuncCaller func(ctx context.Context, sb sandboxRow, c supervisorCall) error

func (f ioFuncCaller) call(ctx context.Context, sb sandboxRow, c supervisorCall) error {
	return f(ctx, sb, c)
}

type ioWriteInputResult struct {
	n   int64
	err error
}

// ioWriteInput runs WriteInput and fails the case when it does not return.
func ioWriteInput(t *testing.T, ctx context.Context, m *manager, id string, r io.Reader, closeAfter bool) (int64, error) {
	t.Helper()
	done := make(chan ioWriteInputResult, 1)
	go func() {
		n, err := m.WriteInput(ctx, id, r, closeAfter)
		done <- ioWriteInputResult{n, err}
	}()
	select {
	case res := <-done:
		return res.n, res.err
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("WriteInput did not return")
		return 0, nil
	}
}

func ioFrameKinds(frames []wire.Frame) string {
	kinds := make([]byte, len(frames))
	for i, f := range frames {
		kinds[i] = byte(f.Kind)
	}
	return string(kinds)
}

func ioPayloads(frames []wire.Frame) []byte {
	var out []byte
	for _, f := range frames {
		if f.Kind == wire.KindData {
			out = append(out, f.Payload...)
		}
	}
	return out
}

func ioInputRequestOf(t *testing.T, f wire.Frame) wire.InputRequest {
	t.Helper()
	var req wire.InputRequest
	if f.Kind != wire.KindHeader {
		t.Fatalf("the first request frame is %c, want a header", f.Kind)
	}
	if err := wire.DecodeMessage(f.Payload, &req); err != nil {
		t.Fatalf("decoding the request header: %v", err)
	}
	return req
}

func ioPattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

// TestWriteInputFramesAreAckGated checks that WriteInput sends a header,
// then data frames within the data limit one at a time, each acknowledged
// before the next, and the supervisor receives exactly the reader's bytes.
func TestWriteInputFramesAreAckGated(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, closeAfter := range []bool{false, true} {
			f := ioNewInputFixture(t, e)
			peer := &ioPeer{script: ioPeerAckEach(wire.CodeOK)}
			f.m.caller = ioInputCaller{peer}
			content := ioPattern(2*wire.MaxDataPayload + 1234)

			n, err := ioWriteInput(t, f.acme, f.m, "cmd-stdin", bytes.NewReader(content), closeAfter)
			if err != nil || n != int64(len(content)) {
				t.Fatalf("closeAfter %v: WriteInput = %d, %v; want %d, nil", closeAfter, n, err, len(content))
			}
			frames, maxInFlight := peer.snapshot()
			if maxInFlight != 1 {
				t.Errorf("most data frames in flight = %d, want 1", maxInFlight)
			}
			if got := ioFrameKinds(frames); got != "HDDDE" {
				t.Fatalf("request kinds = %q, want %q", got, "HDDDE")
			}
			if got := ioInputRequestOf(t, frames[0]).Close; got != closeAfter {
				t.Errorf("header Close = %v, want %v", got, closeAfter)
			}
			for i, fr := range frames[1:4] {
				if len(fr.Payload) > wire.MaxDataPayload {
					t.Errorf("data frame %d carries %d bytes, over %d", i, len(fr.Payload), wire.MaxDataPayload)
				}
			}
			if !bytes.Equal(ioPayloads(frames), content) {
				t.Error("the supervisor received other bytes than r held")
			}
			if len(peer.subs) != 1 || peer.subs[0] != string(wire.SubInput) {
				t.Errorf("subcommands = %v, want one input", peer.subs)
			}
		}
	})
}

// ioStartedWriter counts the bytes whose write has started, finished or not.
type ioStartedWriter struct {
	w       io.Writer
	started atomic.Int64
}

func (s *ioStartedWriter) Write(p []byte) (int, error) {
	s.started.Add(int64(len(p)))
	return s.w.Write(p)
}

// ioEncodedLen is the number of bytes frames take on the wire.
func ioEncodedLen(t *testing.T, frames []wire.Frame) int64 {
	t.Helper()
	var b bytes.Buffer
	for _, f := range frames {
		if err := wire.WriteFrame(&b, f); err != nil {
			t.Fatalf("encoding a frame: %v", err)
		}
	}
	return int64(b.Len())
}

// TestWriteInputWaitsForAckBeforeNextFrame checks that WriteInput hands the
// next data frame to the pipe only after the supervisor has acknowledged the
// previous one.
func TestWriteInputWaitsForAckBeforeNextFrame(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewInputFixture(t, e)
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(f.acme)
			defer cancel()
			gate := make(chan struct{})
			peer := &ioPeer{script: func(c *ioPeerConn) error {
				var req wire.InputRequest
				if err := c.readHeader(&req); err != nil {
					return err
				}
				first, err := c.read()
				if err != nil {
					return err
				}
				if err := c.hold(gate); err != nil {
					return err
				}
				if err := c.ack(int64(len(first.Payload))); err != nil {
					return err
				}
				return c.ackRest(wire.CodeOK, int64(len(first.Payload)))
			}}
			started := &ioStartedWriter{}
			f.m.caller = ioFuncCaller(func(ctx context.Context, sb sandboxRow, c supervisorCall) error {
				send := c.Send
				c.Send = func(attempt context.Context, w io.Writer) error {
					started.w = w
					return send(attempt, started)
				}
				return ioInputCaller{peer}.call(ctx, sb, c)
			})
			content := ioPattern(2*wire.MaxDataPayload + 10)
			done := make(chan ioWriteInputResult, 1)
			go func() {
				n, err := f.m.WriteInput(ctx, "cmd-stdin", bytes.NewReader(content), true)
				done <- ioWriteInputResult{n, err}
			}()

			// The first data frame is read and not acknowledged: nothing else
			// may have started to go out.
			synctest.Wait()
			frames, _ := peer.snapshot()
			if got := ioFrameKinds(frames); got != "HD" {
				t.Fatalf("the supervisor has read frames %q, want the header and one data frame", got)
			}
			if got, want := started.started.Load(), ioEncodedLen(t, frames); got != want {
				t.Errorf("%d bytes of request frames were handed to the writer, %d of them read: the next frame went out before the first was acknowledged", got, want)
			}

			close(gate)
			res := <-done
			if res.err != nil || res.n != int64(len(content)) {
				t.Fatalf("WriteInput = %d, %v; want %d, nil", res.n, res.err, len(content))
			}
			frames, maxInFlight := peer.snapshot()
			if got := ioFrameKinds(frames); got != "HDDDE" || !bytes.Equal(ioPayloads(frames), content) {
				t.Errorf("request kinds = %q, the bytes differ from r: %v", got, !bytes.Equal(ioPayloads(frames), content))
			}
			if maxInFlight != 1 {
				t.Errorf("most data frames in flight = %d, want 1", maxInFlight)
			}
		})
	})
}

// TestWriteInputNilReader checks that WriteInput with a nil reader writes
// nothing and does not call the supervisor, and with closeAfter sends only
// the header and the end frame that close the input.
func TestWriteInputNilReader(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewInputFixture(t, e)
		peer := &ioPeer{script: ioPeerAckEach(wire.CodeOK)}
		f.m.caller = ioInputCaller{peer}

		n, err := ioWriteInput(t, f.acme, f.m, "cmd-unknown", nil, false)
		if n != 0 || err != nil {
			t.Fatalf("a nil reader without closeAfter = %d, %v; want 0, nil even for an unknown command", n, err)
		}
		if frames, _ := peer.snapshot(); len(frames) != 0 || len(peer.subs) != 0 {
			t.Fatalf("the supervisor was called: %d frames, %v", len(frames), peer.subs)
		}

		n, err = ioWriteInput(t, f.acme, f.m, "cmd-stdin", nil, true)
		if n != 0 || err != nil {
			t.Fatalf("a nil reader with closeAfter = %d, %v; want 0, nil", n, err)
		}
		frames, _ := peer.snapshot()
		if got := ioFrameKinds(frames); got != "HE" || !ioInputRequestOf(t, frames[0]).Close {
			t.Fatalf("request kinds = %q, want a header with Close and an end frame", got)
		}
	})
}

// TestWriteInputReaderError checks that WriteInput returns the error of a
// failing reader as it is, together with the bytes already acknowledged, and
// sends no end frame.
func TestWriteInputReaderError(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewInputFixture(t, e)
		peer := &ioPeer{script: ioPeerAckEach(wire.CodeOK)}
		f.m.caller = ioInputCaller{peer}
		boom := errors.New("reader failed")
		r := io.MultiReader(bytes.NewReader([]byte("abc")), ioErrReader{boom})

		n, err := ioWriteInput(t, f.acme, f.m, "cmd-stdin", r, true)
		if !errors.Is(err, boom) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("error = %v, want the error of r without a sentinel", err)
		}
		if n != 3 {
			t.Errorf("written = %d, want the 3 acknowledged bytes", n)
		}
		frames, _ := peer.snapshot()
		if got := ioFrameKinds(frames); got != "HD" {
			t.Errorf("request kinds = %q, want %q: no end frame after a failed read", got, "HD")
		}
	})
}

type ioErrReader struct{ err error }

func (r ioErrReader) Read([]byte) (int, error) { return 0, r.err }

// TestWriteInputContextEnded checks that WriteInput whose context ends
// returns an error wrapping the context error only, with no bytes written
// and no end frame sent.
func TestWriteInputContextEnded(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewInputFixture(t, e)
		got := make(chan struct{})
		peer := &ioPeer{script: func(c *ioPeerConn) error {
			var req wire.InputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			if _, err := c.read(); err != nil {
				return err
			}
			close(got)
			return c.hold(nil)
		}}
		f.m.caller = ioInputCaller{peer}
		ctx, cancel := context.WithCancel(f.acme)
		defer cancel()
		go func() {
			select {
			case <-got:
				cancel()
			case <-time.After(coretest.Scale(10 * time.Second)):
			}
		}()

		n, err := ioWriteInput(t, ctx, f.m, "cmd-stdin", bytes.NewReader([]byte("abc")), true)
		if !errors.Is(err, context.Canceled) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("error = %v, want one wrapping the context error only", err)
		}
		if n != 0 {
			t.Errorf("written = %d, want 0: nothing was acknowledged", n)
		}
		frames, _ := peer.snapshot()
		if got := ioFrameKinds(frames); got != "HD" {
			t.Errorf("request kinds = %q, want %q: no end frame after the context ended", got, "HD")
		}
	})
}

// TestWriteInputPeerAnswersEarly checks that a response the peer sends before
// the input is complete ends WriteInput with the error matching its code (an
// early ok is a runtime fault), even while the write awaits an acknowledgement.
func TestWriteInputPeerAnswersEarly(t *testing.T) {
	endless := func() io.Reader { return bytes.NewReader(ioPattern(4 * wire.MaxDataPayload)) }
	answer := func(c *ioPeerConn, code wire.Code) error {
		if err := c.replyHeader(wire.InputResponse{Code: code}); err != nil {
			return err
		}
		return c.replyEnd()
	}
	// afterHeader answers as soon as the header has arrived.
	afterHeader := func(code wire.Code, _, _ <-chan struct{}) ioPeerScript {
		return func(c *ioPeerConn) error {
			var req wire.InputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			if err := answer(c, code); err != nil {
				return err
			}
			c.hangUp()
			return nil
		}
	}
	// afterFirstFrame answers once Send waits for the acknowledgement of the
	// first data frame, and stays alive until release so that only the answer
	// can wake Send.
	afterFirstFrame := func(code wire.Code, gate, release <-chan struct{}) ioPeerScript {
		return func(c *ioPeerConn) error {
			var req wire.InputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			if _, err := c.read(); err != nil {
				return err
			}
			if err := c.hold(gate); err != nil {
				return err
			}
			if err := answer(c, code); err != nil {
				return err
			}
			if err := c.hold(release); err != nil {
				return err
			}
			c.hangUp()
			return nil
		}
	}
	cases := []struct {
		name   string
		script func(code wire.Code, gate, release <-chan struct{}) ioPeerScript
		code   wire.Code
		want   error
		// wakes: Send has to return because of the answer, while the
		// supervisor is still there and acknowledges nothing.
		wakes bool
	}{
		{"finished after the header", afterHeader, wire.CodeFinished, sandbox.ErrStateConflict, false},
		{"no-input after the header", afterHeader, wire.CodeNoInput, sandbox.ErrStateConflict, false},
		{"invalid after the header", afterHeader, wire.CodeInvalid, sandbox.ErrInvalidRequest, false},
		{"finished while Send waits for the acknowledgement", afterFirstFrame, wire.CodeFinished, sandbox.ErrStateConflict, true},
		{"ok although Send has not finished", afterFirstFrame, wire.CodeOK, sandbox.ErrRuntimeUnavailable, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := ioNewInputFixture(t, e)
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithCancel(f.acme)
					defer cancel()
					gate, release := make(chan struct{}), make(chan struct{})
					peer := &ioPeer{script: tc.script(tc.code, gate, release)}
					sendReturned := make(chan struct{})
					f.m.caller = ioFuncCaller(func(ctx context.Context, sb sandboxRow, c supervisorCall) error {
						send := c.Send
						c.Send = func(attempt context.Context, w io.Writer) error {
							defer close(sendReturned)
							return send(attempt, w)
						}
						return ioInputCaller{peer}.call(ctx, sb, c)
					})
					done := make(chan ioWriteInputResult, 1)
					go func() {
						n, err := f.m.WriteInput(ctx, "cmd-stdin", endless(), true)
						done <- ioWriteInputResult{n, err}
					}()

					// Send is blocked on the acknowledgement of a frame the
					// supervisor holds back.
					synctest.Wait()
					close(gate)
					synctest.Wait()
					if tc.wakes {
						select {
						case <-sendReturned:
						default:
							t.Error("Send still waits for an acknowledgement although the response has arrived")
						}
					}
					close(release)
					res := <-done

					if !errors.Is(res.err, tc.want) {
						t.Fatalf("error = %v, want %v", res.err, tc.want)
					}
					malformed := errors.Is(tc.want, sandbox.ErrRuntimeUnavailable)
					if !malformed && errors.Is(res.err, sandbox.ErrRuntimeUnavailable) {
						t.Fatalf("error = %v: the failed write of Send leaked into the result", res.err)
					}
					warned := false
					for _, rec := range f.logs.records(t) {
						warned = warned || rec["cause"] == "malformed"
					}
					if warned != malformed {
						t.Errorf("malformed Warn logged = %v for %v", warned, tc.want)
					}
					peer.expectSendReturnedNil(t)
				})
			})
		})
	}
}

// TestWriteInputPeerExitsWithoutReply checks that WriteInput fails as
// runtime unavailable, reporting the bytes acknowledged so far, when the
// supervisor exits without a response or with a header and no end frame.
func TestWriteInputPeerExitsWithoutReply(t *testing.T) {
	cases := map[string]ioPeerScript{
		"no response at all": func(c *ioPeerConn) error {
			var req wire.InputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			f, err := c.read()
			if err != nil {
				return err
			}
			return c.ack(int64(len(f.Payload)))
		},
		"a header without the end frame": func(c *ioPeerConn) error {
			var req wire.InputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			f, err := c.read()
			if err != nil {
				return err
			}
			if err := c.ack(int64(len(f.Payload))); err != nil {
				return err
			}
			return c.replyHeader(wire.InputResponse{Code: wire.CodeOK, Written: 3})
		},
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := ioNewInputFixture(t, e)
				f.m.caller = ioInputCaller{&ioPeer{script: script}}
				r := io.MultiReader(bytes.NewReader([]byte("abc")), bytes.NewReader([]byte("def")))

				n, err := ioWriteInput(t, f.acme, f.m, "cmd-stdin", r, false)
				if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
					t.Fatalf("error = %v, want one wrapping ErrRuntimeUnavailable", err)
				}
				if n != 3 {
					t.Errorf("written = %d, want the last acknowledgement, 3", n)
				}
			})
		})
	}
}

// TestWriteInputBadAck checks that a decreasing acknowledgement, one beyond
// the bytes sent or one of the wrong length fails WriteInput as runtime
// unavailable with a malformed-reply warning.
func TestWriteInputBadAck(t *testing.T) {
	badAck := func(second func(c *ioPeerConn) error) ioPeerScript {
		return func(c *ioPeerConn) error {
			var req wire.InputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			if _, err := c.read(); err != nil {
				return err
			}
			if err := c.ack(3); err != nil {
				return err
			}
			if _, err := c.read(); err != nil {
				return err
			}
			return second(c)
		}
	}
	cases := map[string]ioPeerScript{
		"decreasing":       badAck(func(c *ioPeerConn) error { return c.ack(1) }),
		"over what's sent": badAck(func(c *ioPeerConn) error { return c.ack(100) }),
		"wrong length": badAck(func(c *ioPeerConn) error {
			return c.reply(wire.KindAck, []byte{1, 2, 3})
		}),
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := ioNewInputFixture(t, e)
				f.m.caller = ioInputCaller{&ioPeer{script: script}}
				r := io.MultiReader(bytes.NewReader([]byte("abc")), bytes.NewReader([]byte("def")))

				n, err := ioWriteInput(t, f.acme, f.m, "cmd-stdin", r, true)
				if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
					t.Fatalf("error = %v, want one wrapping ErrRuntimeUnavailable", err)
				}
				if n != 3 {
					t.Errorf("written = %d, want 3", n)
				}
				var found bool
				for _, rec := range f.logs.records(t) {
					if rec["level"] == "WARN" && rec["cause"] == "malformed" && rec["subcommand"] == "input" && rec["sandbox_id"] == "sbx-run" {
						found = true
					}
				}
				if !found {
					t.Errorf("no malformed Warn was logged: %v", f.logs.records(t))
				}
			})
		})
	}
}

type ioCountingReader struct {
	r     io.Reader
	reads atomic.Int64
}

func (c *ioCountingReader) Read(p []byte) (int, error) {
	c.reads.Add(1)
	return c.r.Read(p)
}

// ioInputFailingWriter fails every write, as the standard input of an Exec that did
// not start.
type ioInputFailingWriter struct{}

func (ioInputFailingWriter) Write([]byte) (int, error) { return 0, errors.New("no process") }

// TestWriteInputRetryAfterFailedAttempt checks that when the header of the
// first attempt cannot be written, WriteInput reads nothing from the reader
// and the next attempt delivers all of it.
func TestWriteInputRetryAfterFailedAttempt(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewInputFixture(t, e)
		peer := &ioPeer{script: ioPeerAckEach(wire.CodeOK)}
		r := &ioCountingReader{r: io.MultiReader(bytes.NewReader([]byte("abc")), bytes.NewReader([]byte("def")))}
		var attempts int
		f.m.caller = ioFuncCaller(func(ctx context.Context, sb sandboxRow, c supervisorCall) error {
			attempts++
			if err := c.Send(ctx, ioInputFailingWriter{}); err == nil {
				t.Error("Send reported success although the header could not be written")
			}
			if got := r.reads.Load(); got != 0 {
				t.Errorf("r was read %d times before the header was written", got)
			}
			attempts++
			return ioInputCaller{peer}.call(ctx, sb, c)
		})

		n, err := ioWriteInput(t, f.acme, f.m, "cmd-stdin", r, true)
		if err != nil || n != 6 {
			t.Fatalf("WriteInput = %d, %v; want 6, nil", n, err)
		}
		if attempts != 2 {
			t.Errorf("attempts = %d, want 2", attempts)
		}
		frames, _ := peer.snapshot()
		if got := ioFrameKinds(frames); got != "HDDE" || string(ioPayloads(frames)) != "abcdef" {
			t.Errorf("the retry sent kinds %q with %q", got, ioPayloads(frames))
		}
	})
}

// TestWriteInputResendsUnacknowledgedBytes checks that when the supervisor
// process disappears mid-frame, the next attempt resends the bytes that were
// not acknowledged, so none are lost or repeated.
func TestWriteInputResendsUnacknowledgedBytes(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewInputFixture(t, e)
		peer := &ioPeer{script: ioPeerAckEach(wire.CodeOK)}
		var attempts int
		f.m.caller = ioFuncCaller(func(ctx context.Context, sb sandboxRow, c supervisorCall) error {
			attempts++
			// The first attempt takes the header and the start of the first
			// data frame, then the process is gone without a word.
			pr, pw := io.Pipe()
			sent := make(chan error, 1)
			go func() { sent <- c.Send(ctx, pw) }()
			if _, err := wire.ReadFrame(pr, wire.MaxDataPayload); err != nil {
				t.Errorf("reading the header: %v", err)
			}
			if _, err := io.ReadFull(pr, make([]byte, 1)); err != nil {
				t.Errorf("reading the start of the data frame: %v", err)
			}
			_ = pr.CloseWithError(io.ErrClosedPipe)
			if err := <-sent; err != nil {
				t.Errorf("Send = %v, want nil after the process went away", err)
			}
			attempts++
			return ioInputCaller{peer}.call(ctx, sb, c)
		})
		content := ioPattern(wire.MaxDataPayload + 100)

		n, err := ioWriteInput(t, f.acme, f.m, "cmd-stdin", bytes.NewReader(content), true)
		if err != nil || n != int64(len(content)) {
			t.Fatalf("WriteInput = %d, %v; want %d, nil", n, err, len(content))
		}
		if attempts != 2 {
			t.Fatalf("attempts = %d, want 2", attempts)
		}
		frames, _ := peer.snapshot()
		if got := ioFrameKinds(frames); got != "HDDE" {
			t.Errorf("request kinds = %q, want %q", got, "HDDE")
		}
		if !bytes.Equal(ioPayloads(frames), content) {
			t.Error("the bytes the supervisor received differ from r: lost or repeated")
		}
	})
}

// TestWriteInputPeerExitsBeforeAcknowledging checks that WriteInput fails as
// runtime unavailable with nothing written when the supervisor exits before
// acknowledging the first data frame.
func TestWriteInputPeerExitsBeforeAcknowledging(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewInputFixture(t, e)
		f.m.caller = ioInputCaller{&ioPeer{script: func(c *ioPeerConn) error {
			var req wire.InputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			_, err := c.read()
			return err
		}}}

		n, err := ioWriteInput(t, f.acme, f.m, "cmd-stdin", bytes.NewReader([]byte("abcdef")), true)
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("error = %v, want one wrapping ErrRuntimeUnavailable", err)
		}
		if n != 0 {
			t.Errorf("written = %d, want 0", n)
		}
	})
}

// TestWriteInputResendsWholeUnacknowledgedFrame checks that when the first
// attempt ends after a whole data frame was sent but not acknowledged, the
// next attempt sends that frame again and the bytes arrive once.
func TestWriteInputResendsWholeUnacknowledgedFrame(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewInputFixture(t, e)
		peer := &ioPeer{script: ioPeerAckEach(wire.CodeOK)}
		var attempts int
		f.m.caller = ioFuncCaller(func(ctx context.Context, sb sandboxRow, c supervisorCall) error {
			attempts++
			// The first attempt takes the header and a whole data frame, then
			// the backend reports that there is no supervisor.
			pr, pw := io.Pipe()
			attempt, endAttempt := context.WithCancel(ctx)
			sent := make(chan error, 1)
			go func() { sent <- c.Send(attempt, pw) }()
			for _, what := range []string{"the header", "the data frame"} {
				if _, err := wire.ReadFrame(pr, wire.MaxDataPayload); err != nil {
					t.Errorf("reading %s: %v", what, err)
				}
			}
			_ = pr.CloseWithError(io.ErrClosedPipe)
			endAttempt()
			if err := <-sent; err != nil {
				t.Errorf("Send = %v, want nil once the attempt ended", err)
			}
			attempts++
			return ioInputCaller{peer}.call(ctx, sb, c)
		})
		content := ioPattern(wire.MaxDataPayload + 100)

		n, err := ioWriteInput(t, f.acme, f.m, "cmd-stdin", bytes.NewReader(content), true)
		if err != nil || n != int64(len(content)) {
			t.Fatalf("WriteInput = %d, %v; want %d, nil", n, err, len(content))
		}
		if attempts != 2 {
			t.Fatalf("attempts = %d, want 2", attempts)
		}
		frames, _ := peer.snapshot()
		if got := ioFrameKinds(frames); got != "HDDE" {
			t.Errorf("request kinds = %q, want %q", got, "HDDE")
		}
		if !bytes.Equal(ioPayloads(frames), content) {
			t.Error("the bytes the supervisor received differ from r: lost or repeated")
		}
	})
}

// TestWriteInputRejects checks that WriteInput fails with the matching error
// and no supervisor call for an unknown, finished or input-less command, a
// suspended or destroyed sandbox, another tenant, or closing a terminal.
func TestWriteInputRejects(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewInputFixture(t, e)
		peer := &ioPeer{script: ioPeerAckEach(wire.CodeOK)}
		f.m.caller = ioInputCaller{peer}
		calls := func() int {
			peer.mu.Lock()
			defer peer.mu.Unlock()
			return len(peer.subs)
		}

		rejected := []struct {
			name       string
			ctx        context.Context
			id         string
			closeAfter bool
			want       error
		}{
			{"unknown command", f.acme, "cmd-none-such", false, sandbox.ErrCommandNotFound},
			{"suspended sandbox", f.acme, "cmd-sus", false, sandbox.ErrStateConflict},
			{"destroyed sandbox", f.acme, "cmd-dead", false, sandbox.ErrCommandNotFound},
			{"another tenant", f.other, "cmd-stdin", false, sandbox.ErrCommandNotFound},
			{"finished command", f.acme, "cmd-done", false, sandbox.ErrStateConflict},
			{"no stdin and no terminal", f.acme, "cmd-none", false, sandbox.ErrStateConflict},
			{"close a terminal", f.acme, "cmd-tty", true, sandbox.ErrInvalidRequest},
		}
		for _, c := range rejected {
			t.Run(c.name, func(t *testing.T) {
				n, err := ioWriteInput(t, c.ctx, f.m, c.id, bytes.NewReader([]byte("abc")), c.closeAfter)
				if !errors.Is(err, c.want) || n != 0 {
					t.Fatalf("WriteInput = %d, %v; want 0, %v", n, err, c.want)
				}
				if got := calls(); got != 0 {
					t.Fatalf("the supervisor was called %d times", got)
				}
			})
		}

		n, err := ioWriteInput(t, f.acme, f.m, "cmd-tty", bytes.NewReader([]byte("abc")), false)
		if err != nil || n != 3 {
			t.Fatalf("writing to a terminal command = %d, %v; want 3, nil", n, err)
		}
	})
}
