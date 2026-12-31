package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

const (
	callerAmd64 = "digest-amd64"
	callerArm64 = "digest-arm64"
)

// callerEnv is a manager with the real caller over a scripted supervisor.
type callerEnv struct {
	tm     *testManager
	sup    *fakeSupervisor
	logs   *bytes.Buffer
	reader *metric.ManualReader
	sb     sandboxRow
}

func newCallerEnv(t *testing.T, e engine, present ...string) *callerEnv {
	t.Helper()
	reader, meter := readerFor(t)
	sup := newFakeSupervisor(present...)
	rt := &fakeRuntime{execFn: sup.exec}
	tm := newTestManager(t, e, withRealSeam("caller"), withRuntime(rt), withMeter(meter), withConfig(config{
		Supervisors:       map[string][]byte{"amd64": []byte("amd64-program"), "arm64": []byte("arm64-program")},
		SupervisorDigests: map[string]string{"amd64": callerAmd64, "arm64": callerArm64},
	}))
	logs := &bytes.Buffer{}
	tm.m.logger = slog.New(slog.NewJSONHandler(&lockedWriter{w: logs}, nil))
	sb := seedSandbox(t, tm, "sbx-call")
	stripped := sb
	stripped.Env = ""
	return &callerEnv{tm: tm, sup: sup, logs: logs, reader: reader, sb: stripped}
}

// lockedWriter serialises writes from the goroutines a call starts.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// collector is a Recv that keeps the frames it gets.
type collector struct {
	mu     sync.Mutex
	frames []frame
	fn     func(frame) error
}

func (c *collector) recv(f frame) error {
	c.mu.Lock()
	c.frames = append(c.frames, f)
	c.mu.Unlock()
	if c.fn != nil {
		return c.fn(f)
	}
	return nil
}

func (c *collector) got() []frame {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]frame(nil), c.frames...)
}

// cancelCall is a call whose request is the header of a cancel.
func cancelCall(c *collector) supervisorCall {
	return supervisorCall{
		Sub: string(wire.SubCancel), CommandID: "cmd-1",
		Send: headerOnlySend(wire.CancelRequest{}), Recv: c.recv,
	}
}

// callWithin runs the call and fails the case when it does not return in time.
func (env *callerEnv) callWithin(t *testing.T, ctx context.Context, sc supervisorCall) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- env.tm.m.caller.call(ctx, env.sb, sc) }()
	select {
	case err := <-done:
		return err
	case <-time.After(coretest.Scale(20 * time.Second)):
		t.Fatalf("the supervisor call did not return")
		return nil
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(20 * time.Second))
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// warnLines decodes the log lines.
func (env *callerEnv) warnLines(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(env.logs.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decoding log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

func wantFields(t *testing.T, rec map[string]any, allowed ...string) {
	t.Helper()
	ok := map[string]bool{"time": true, "level": true, "msg": true}
	for _, k := range allowed {
		ok[k] = true
	}
	for k := range rec {
		if !ok[k] {
			t.Errorf("unexpected log field %q in %v", k, rec)
		}
	}
	if rec["level"] != "WARN" {
		t.Errorf("log level = %v, want WARN", rec["level"])
	}
}

// TestSupervisorCallFramesRequestAndReply checks that a call runs the
// supervisor program for the sandbox's architecture, writes the request to
// its standard input as wire frames and hands the reply frames to Recv.
func TestSupervisorCallFramesRequestAndReply(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerAmd64, callerArm64)
		c := &collector{}
		if err := env.callWithin(t, t.Context(), cancelCall(c)); err != nil {
			t.Fatalf("call: %v", err)
		}
		wantArgv := append([]string{sandbox.SupervisorPath(callerAmd64)}, wire.Args(wire.SubCancel, "cmd-1")...)
		if got := env.sup.argvOf(0); !reflect.DeepEqual(got, wantArgv) {
			t.Errorf("argv = %q, want %q", got, wantArgv)
		}
		req := env.sup.requestsSeen()
		if len(req) != 1 || len(req[0]) != 2 || req[0][0].Kind != wire.KindHeader || req[0][1].Kind != wire.KindEnd {
			t.Fatalf("request frames = %v, want a header and an end frame", req)
		}
		var cancel wire.CancelRequest
		if err := wire.DecodeMessage(req[0][0].Payload, &cancel); err != nil {
			t.Errorf("request header does not decode: %v", err)
		}
		frames := c.got()
		if len(frames) != 2 || frames[0].Kind != byte(wire.KindHeader) || frames[1].Kind != byte(wire.KindEnd) {
			t.Fatalf("reply frames = %v, want a header and the end frame", frames)
		}
		var reply wire.SimpleResponse
		if err := wire.DecodeMessage(frames[0].Payload, &reply); err != nil || reply.Code != wire.CodeOK {
			t.Errorf("reply = %+v, %v, want ok", reply, err)
		}
	})
}

// TestSupervisorCallRunsSendAndRecvConcurrently checks that Recv receives
// reply frames while Send is still writing the request.
func TestSupervisorCallRunsSendAndRecvConcurrently(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerAmd64)
		env.sup.handle = func(_ context.Context, s *supervisorSession) error {
			if _, err := wire.ReadFrame(s.In, wire.MaxHeaderPayload); err != nil {
				return err
			}
			payload, err := wire.EncodeMessage(wire.SimpleResponse{Code: wire.CodeOK})
			if err != nil {
				return err
			}
			// The reply starts while Send still has its end frame to write.
			if err = wire.WriteFrame(s.Out, wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
				return err
			}
			if _, err = wire.ReadFrame(s.In, wire.MaxHeaderPayload); err != nil {
				return err
			}
			if err = wire.WriteFrame(s.Out, wire.Frame{Kind: wire.KindEnd}); err != nil {
				return err
			}
			_, err = io.Copy(io.Discard, s.In)
			return err
		}
		replied := make(chan struct{})
		var once sync.Once
		c := &collector{fn: func(frame) error { once.Do(func() { close(replied) }); return nil }}
		sc := supervisorCall{
			Sub: string(wire.SubCancel), CommandID: "cmd-1", Recv: c.recv,
			Send: func(_ context.Context, w io.Writer) error {
				payload, err := wire.EncodeMessage(wire.CancelRequest{})
				if err != nil {
					return err
				}
				if err = wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
					return err
				}
				select {
				case <-replied:
				case <-time.After(coretest.Scale(15 * time.Second)):
					return errors.New("no reply frame arrived while Send was still running")
				}
				return wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd})
			},
		}
		if err := env.callWithin(t, t.Context(), sc); err != nil {
			t.Fatalf("call: %v", err)
		}
		if n := len(c.got()); n != 2 {
			t.Errorf("Recv got %d frames, want 2", n)
		}
	})
}

// TestSupervisorCallReturnsSendAndRecvErrorsUnwrapped checks that a call
// returns the error Send or Recv failed with as it is, and returns only
// after the supervisor has ended.
func TestSupervisorCallReturnsSendAndRecvErrorsUnwrapped(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		errSend := errors.New("send failed")
		errRecv := errors.New("recv failed")

		t.Run("send", func(t *testing.T) {
			env := newCallerEnv(t, e, callerAmd64)
			handlerDone := make(chan struct{})
			env.sup.handle = func(_ context.Context, s *supervisorSession) error {
				defer close(handlerDone)
				// The reply comes only once the request stream has ended, which
				// is after the call stopped delivering frames.
				if _, err := io.Copy(io.Discard, s.In); err != nil {
					return err
				}
				return writeSimpleReply(s.Out, wire.CodeOK)
			}
			c := &collector{}
			sc := cancelCall(c)
			sc.Send = func(ctx context.Context, w io.Writer) error {
				if err := headerOnlySend(wire.CancelRequest{})(ctx, w); err != nil {
					return err
				}
				return errSend
			}
			if err := env.callWithin(t, t.Context(), sc); err != errSend { //nolint:errorlint // identity is the point
				t.Fatalf("call = %v, want the Send error itself", err)
			}
			select {
			case <-handlerDone:
			default:
				t.Error("the call returned with the supervisor still reading standard input")
			}
			if n := len(c.got()); n != 0 {
				t.Errorf("Recv called %d times after Send failed, want 0", n)
			}
		})

		t.Run("recv", func(t *testing.T) {
			env := newCallerEnv(t, e, callerAmd64)
			handlerDone := make(chan struct{})
			inner := env.sup.answerOK
			env.sup.handle = func(ctx context.Context, s *supervisorSession) error {
				defer close(handlerDone)
				return inner(ctx, s)
			}
			c := &collector{fn: func(frame) error { return errRecv }}
			if err := env.callWithin(t, t.Context(), cancelCall(c)); err != errRecv { //nolint:errorlint // identity is the point
				t.Fatalf("call = %v, want the Recv error itself", err)
			}
			if n := len(c.got()); n != 1 {
				t.Errorf("Recv called %d times, want exactly once", n)
			}
			select {
			case <-handlerDone:
			default:
				t.Error("the call returned before the supervisor ended")
			}
		})
	})
}

// TestSupervisorCallKeepsStdinOpenUntilReplyEnds checks that the
// supervisor's standard input stays open after Send returns and reaches end
// of file only once the reply's end frame has arrived.
func TestSupervisorCallKeepsStdinOpenUntilReplyEnds(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerAmd64)
		sent := make(chan struct{})
		var eofBeforeEnd atomic.Bool
		var eofAfterEnd atomic.Bool
		env.sup.handle = func(_ context.Context, s *supervisorSession) error {
			if _, err := readRequest(s); err != nil {
				return err
			}
			<-sent
			eof := make(chan struct{})
			go func() {
				_, _ = io.Copy(io.Discard, s.In)
				close(eof)
			}()
			select {
			case <-eof:
				eofBeforeEnd.Store(true)
			case <-time.After(coretest.Scale(100 * time.Millisecond)):
			}
			payload, err := wire.EncodeMessage(wire.SimpleResponse{Code: wire.CodeOK})
			if err != nil {
				return err
			}
			if err = wire.WriteFrame(s.Out, wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
				return err
			}
			if err = wire.WriteFrame(s.Out, wire.Frame{Kind: wire.KindEnd}); err != nil {
				return err
			}
			select {
			case <-eof:
				eofAfterEnd.Store(true)
			case <-time.After(coretest.Scale(15 * time.Second)):
			}
			return nil
		}
		c := &collector{}
		sc := cancelCall(c)
		send := sc.Send
		sc.Send = func(ctx context.Context, w io.Writer) error {
			defer close(sent)
			return send(ctx, w)
		}
		if err := env.callWithin(t, t.Context(), sc); err != nil {
			t.Fatalf("call: %v", err)
		}
		if eofBeforeEnd.Load() {
			t.Error("standard input reached end of file after Send returned and before the end frame")
		}
		if !eofAfterEnd.Load() {
			t.Error("standard input stayed open after the end frame")
		}
	})
}

// TestSupervisorCallTriesEachArchitecture checks that a call tries the
// architectures in turn until one supervisor program is present, remembers
// the one that worked, and forgets it when it goes missing.
func TestSupervisorCallTriesEachArchitecture(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerArm64)
		var sends atomic.Int32
		call := func() error {
			c := &collector{}
			sc := cancelCall(c)
			send := sc.Send
			sc.Send = func(ctx context.Context, w io.Writer) error { sends.Add(1); return send(ctx, w) }
			return env.callWithin(t, t.Context(), sc)
		}
		if err := call(); err != nil {
			t.Fatalf("first call: %v", err)
		}
		if got, want := env.sup.tried(), []string{callerAmd64, callerArm64}; !reflect.DeepEqual(got, want) {
			t.Fatalf("first call tried %v, want %v", got, want)
		}
		if n := sends.Load(); n != 2 {
			t.Errorf("Send called %d times for two attempts", n)
		}
		if err := call(); err != nil {
			t.Fatalf("second call: %v", err)
		}
		if got, want := env.sup.tried()[2:], []string{callerArm64}; !reflect.DeepEqual(got, want) {
			t.Errorf("second call tried %v, want only the remembered %v", got, want)
		}
		env.sup.setPresent(callerArm64, false)
		env.sup.setPresent(callerAmd64, true)
		if err := call(); err != nil {
			t.Fatalf("third call: %v", err)
		}
		if got, want := env.sup.tried()[3:], []string{callerArm64, callerAmd64}; !reflect.DeepEqual(got, want) {
			t.Errorf("third call tried %v, want the remembered one forgotten and the other used: %v", got, want)
		}
		if err := call(); err != nil {
			t.Fatalf("fourth call: %v", err)
		}
		if got, want := env.sup.tried()[5:], []string{callerAmd64}; !reflect.DeepEqual(got, want) {
			t.Errorf("fourth call tried %v, want %v", got, want)
		}
		if lines := env.warnLines(t); len(lines) != 0 {
			t.Errorf("absent supervisors logged %v", lines)
		}
	})
}

// TestSupervisorCallConsumesNoRequestBytesOnFailedAttempt checks that
// attempts failing because the supervisor program is missing read nothing
// from the request body, so the attempt that succeeds delivers all of it.
func TestSupervisorCallConsumesNoRequestBytesOnFailedAttempt(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e)
		env.tm.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			env.sup.setPresent(callerArm64, true)
			return sandbox.EnsureResult{}, nil
		}
		body := []byte("0123456789abcdefghij-request-body")
		var sends, consumed atomic.Int64
		reader := countingReader{r: bytes.NewReader(body), n: &consumed}
		var delivered bytes.Buffer
		var mu sync.Mutex
		env.sup.handle = func(_ context.Context, s *supervisorSession) error {
			frames, err := readRequest(s)
			if err != nil {
				return err
			}
			mu.Lock()
			for _, f := range frames {
				if f.Kind == wire.KindData {
					delivered.Write(f.Payload)
				}
			}
			mu.Unlock()
			if err = writeSimpleReply(s.Out, wire.CodeOK); err != nil {
				return err
			}
			_, err = io.Copy(io.Discard, s.In)
			return err
		}
		c := &collector{}
		sc := supervisorCall{
			Sub: string(wire.SubWriteFile), Recv: c.recv,
			Send: func(_ context.Context, w io.Writer) error {
				sends.Add(1)
				if err := headerOnlySendNoEnd(w); err != nil {
					return err
				}
				buf := make([]byte, 8)
				for {
					n, err := reader.Read(buf)
					if n > 0 {
						if werr := wire.WriteFrame(w, wire.Frame{Kind: wire.KindData, Payload: buf[:n]}); werr != nil {
							return werr
						}
					}
					if errors.Is(err, io.EOF) {
						return wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd})
					}
					if err != nil {
						return err
					}
				}
			},
		}
		if err := env.callWithin(t, t.Context(), sc); err != nil {
			t.Fatalf("call: %v", err)
		}
		if got := sends.Load(); got != 4 {
			t.Errorf("Send called %d times, want 4 (two architectures, then two again after placing)", got)
		}
		if got := consumed.Load(); got != int64(len(body)) {
			t.Errorf("read %d request bytes, want exactly %d", got, len(body))
		}
		mu.Lock()
		defer mu.Unlock()
		if delivered.String() != string(body) {
			t.Errorf("the supervisor received %q, want %q", delivered.String(), body)
		}
	})
}

type countingReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// headerOnlySendNoEnd writes a header frame and no end frame, which a request
// that streams data after its header needs.
func headerOnlySendNoEnd(w io.Writer) error {
	payload, err := wire.EncodeMessage(wire.CancelRequest{})
	if err != nil {
		return err
	}
	return wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: payload})
}

// TestSupervisorCallPlacesSupervisorAgain checks that a call placing the
// supervisor again takes the exclusive lease, publishes the new addresses
// and generation, and answers unavailable if the supervisor stays missing.
func TestSupervisorCallPlacesSupervisorAgain(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e)
		ports := []sandbox.PublishedPort{{Port: 8080, Protocol: sandbox.TCP, Host: "127.0.0.1", HostPort: 31000}}
		env.tm.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			env.sup.setPresent(callerAmd64, true)
			return sandbox.EnsureResult{Ports: ports}, nil
		}
		c := &collector{}
		if err := env.callWithin(t, t.Context(), cancelCall(c)); err != nil {
			t.Fatalf("call: %v", err)
		}
		acquires := env.tm.leaser.acquireCalls.all()
		if len(acquires) != 1 || acquires[0].Mode != leaseExclusive || acquires[0].Op != "place-supervisor" ||
			acquires[0].Ref != (sandboxRef{TenantID: string(tablesTestTenant), ID: "sbx-call"}) {
			t.Fatalf("acquire calls = %+v, want one exclusive place-supervisor on the sandbox", acquires)
		}
		ensures := env.tm.runtime.ensureCalls.all()
		if len(ensures) != 1 {
			t.Fatalf("Ensure called %d times, want 1", len(ensures))
		}
		inst := ensures[0]
		if inst.Generation != 5 || inst.SandboxID != "sbx-call" {
			t.Errorf("Ensure got generation %d for %q, want 5 for sbx-call", inst.Generation, inst.SandboxID)
		}
		if inst.Env["TOKEN"] != "hunter2-tables-secret" {
			t.Errorf("Ensure got environment %v, want the decrypted one", inst.Env)
		}
		if !reflect.DeepEqual(inst.Supervisor, env.tm.m.cfg.Supervisors) {
			t.Errorf("Ensure got supervisors %v, want all programs", inst.Supervisor)
		}
		stored, err := storedSandbox(t, env.tm, "sbx-call")
		if err != nil {
			t.Fatalf("reading the row: %v", err)
		}
		if stored.Published == nil {
			t.Fatalf("the published addresses were not written back")
		}
		var got []sandbox.PublishedPort
		if err = json.Unmarshal([]byte(*stored.Published), &got); err != nil || !reflect.DeepEqual(got, ports) {
			t.Errorf("published = %s (%v), want %v", *stored.Published, err, ports)
		}
		if stored.Generation != 6 {
			t.Errorf("generation = %d, want 6 after the lease was handed back", stored.Generation)
		}
		if n := len(env.tm.leaser.leases()[0].releaseCalls.all()); n != 1 {
			t.Errorf("lease released %d times, want 1", n)
		}

		// A supervisor that is still missing after placing answers unavailable.
		env.sup.setPresent(callerAmd64, false)
		env.tm.runtime.ensureFn = nil
		err = env.callWithin(t, t.Context(), cancelCall(&collector{}))
		if !errors.Is(err, sandbox.ErrSupervisorUnavailable) {
			t.Errorf("call after a placement that did not help = %v, want ErrSupervisorUnavailable", err)
		}
	})
}

// TestPlaceSupervisorWritesArch checks that placing the supervisor stores the
// architecture its Ensure reports on a row that has none, and keeps one that
// is there.
func TestPlaceSupervisorWritesArch(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e)
		reported := "arm64"
		env.tm.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			env.sup.setPresent(callerAmd64, true)
			return sandbox.EnsureResult{Arch: reported}, nil
		}
		if err := env.callWithin(t, t.Context(), cancelCall(&collector{})); err != nil {
			t.Fatalf("call: %v", err)
		}
		stored, err := storedSandbox(t, env.tm, "sbx-call")
		if err != nil || stored.Arch != "arm64" {
			t.Fatalf("stored arch = %q (%v), want arm64", stored.Arch, err)
		}

		env.sup.setPresent(callerAmd64, false)
		reported = "amd64"
		if err = env.callWithin(t, t.Context(), cancelCall(&collector{})); err != nil {
			t.Fatalf("second call: %v", err)
		}
		if n := len(env.tm.runtime.ensureCalls.all()); n != 2 {
			t.Fatalf("Ensure called %d times, want 2, or the case proves nothing", n)
		}
		if stored, err = storedSandbox(t, env.tm, "sbx-call"); err != nil || stored.Arch != "arm64" {
			t.Errorf("stored arch = %q (%v) after another Ensure, want arm64 kept", stored.Arch, err)
		}
	})
}

// TestPlaceSupervisorCompletesPendingResume checks that an Ensure that places
// the supervisor on a row with a pending resume stages the resumed event and
// clears the mark, and that a row without the mark gets no event.
func TestPlaceSupervisorCompletesPendingResume(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, pending := range []bool{true, false} {
			name := "pending"
			if !pending {
				name = "not pending"
			}
			t.Run(name, func(t *testing.T) {
				env := newCallerEnv(t, e)
				env.tm.outbox = newFakeTxOutbox(t, env.tm.m.db)
				env.tm.m.outbox = env.tm.outbox
				err := env.tm.seeded(t).Exec(`UPDATE `+sandboxesTable+` SET resume_pending = ? WHERE tenant_id = ? AND id = ?`,
					pending, string(tablesTestTenant), "sbx-call").Error
				if err != nil {
					t.Fatalf("marking the row: %v", err)
				}
				env.tm.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
					env.sup.setPresent(callerAmd64, true)
					return sandbox.EnsureResult{}, nil
				}

				if err = env.callWithin(t, t.Context(), cancelCall(&collector{})); err != nil {
					t.Fatalf("call: %v", err)
				}
				var want []string
				if pending {
					want = []string{"sbx-call"}
				}
				wantResumedEvents(t, env.tm.outbox, string(tablesTestTenant), want...)
				if stored, readErr := storedSandbox(t, env.tm, "sbx-call"); readErr != nil || stored.ResumePending {
					t.Errorf("row after the call: pending %v (%v), want cleared", stored.ResumePending, readErr)
				}
			})
		}
	})
}

// TestSupervisorCallPlacementFailures checks that a call answers busy, state
// conflict or runtime unavailable when placing the supervisor cannot
// proceed, and that a failed Ensure leaves the sandbox row untouched.
func TestSupervisorCallPlacementFailures(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("busy", func(t *testing.T) {
			env := newCallerEnv(t, e)
			env.tm.leaser.acquireFn = func(context.Context, sandboxRef, leaseMode, string,
				func(*gorm.DB, *sandboxRow) error,
			) (heldLease, error) {
				return nil, sandbox.ErrSandboxBusy
			}
			err := env.callWithin(t, t.Context(), cancelCall(&collector{}))
			if !errors.Is(err, sandbox.ErrSandboxBusy) {
				t.Errorf("call = %v, want ErrSandboxBusy", err)
			}
			if n := len(env.tm.runtime.ensureCalls.all()); n != 0 {
				t.Errorf("Ensure called %d times while the lease was held", n)
			}
		})
		t.Run("not running", func(t *testing.T) {
			env := newCallerEnv(t, e)
			if err := env.tm.seeded(t).Table(sandboxesTable).Where("id = ?", "sbx-call").
				Update("state", rowStateSuspended).Error; err != nil {
				t.Fatalf("suspending the row: %v", err)
			}
			err := env.callWithin(t, t.Context(), cancelCall(&collector{}))
			if !errors.Is(err, sandbox.ErrStateConflict) {
				t.Errorf("call = %v, want ErrStateConflict", err)
			}
			if n := len(env.tm.runtime.ensureCalls.all()); n != 0 {
				t.Errorf("Ensure called %d times for a sandbox that is not running", n)
			}
		})
		t.Run("ensure fails", func(t *testing.T) {
			env := newCallerEnv(t, e)
			env.tm.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
				return sandbox.EnsureResult{}, errors.New("backend down")
			}
			err := env.callWithin(t, t.Context(), cancelCall(&collector{}))
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Errorf("call = %v, want ErrRuntimeUnavailable", err)
			}
			if n := len(env.tm.leaser.releaseCalls.all()); n != 1 {
				t.Errorf("lease released %d times after a failed Ensure, want 1", n)
			}
			stored, readErr := storedSandbox(t, env.tm, "sbx-call")
			if readErr != nil || stored.Published != nil {
				t.Errorf("row after a failed Ensure: published %v, error %v; want untouched", stored.Published, readErr)
			}
		})
	})
}

// TestSupervisorCallRejectsBadReplies checks that a malformed, oversized or
// truncated reply fails the call as runtime unavailable, with one log line
// that names the cause and carries no request or reply content.
func TestSupervisorCallRejectsBadReplies(t *testing.T) {
	const marker = "MARKER-REPLY-CONTENT"
	cases := map[string]struct {
		write func(w io.Writer) error
		cause string
	}{
		"oversize header": {cause: "oversize", write: func(w io.Writer) error {
			_, err := w.Write(rawFrame('H', wire.MaxHeaderPayload+1, nil))
			return err
		}},
		"oversize data": {cause: "oversize", write: func(w io.Writer) error {
			return wire.WriteFrame(w, wire.Frame{Kind: wire.KindData, Payload: bytes.Repeat([]byte(marker), wire.MaxDataPayload/len(marker)+1)})
		}},
		"unknown kind": {cause: "malformed", write: func(w io.Writer) error {
			_, err := w.Write(rawFrame('X', 3, []byte(marker[:3])))
			return err
		}},
		"end with payload": {cause: "malformed", write: func(w io.Writer) error {
			_, err := w.Write(rawFrame('E', 3, []byte(marker[:3])))
			return err
		}},
		"no end frame": {cause: "truncated", write: func(w io.Writer) error {
			return wire.WriteFrame(w, wire.Frame{Kind: wire.KindData, Payload: []byte(marker)})
		}},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				env := newCallerEnv(t, e, callerAmd64)
				env.sup.handle = func(_ context.Context, s *supervisorSession) error {
					if _, err := readRequest(s); err != nil {
						return err
					}
					if err := tc.write(s.Out); err != nil {
						return err
					}
					_, err := io.Copy(io.Discard, s.In)
					return err
				}
				c := &collector{}
				sc := cancelCall(c)
				sc.Send = func(_ context.Context, w io.Writer) error {
					payload, err := wire.EncodeMessage(wire.CancelRequest{})
					if err != nil {
						return err
					}
					if err = wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
						return err
					}
					if err = wire.WriteFrame(w, wire.Frame{Kind: wire.KindData, Payload: []byte("MARKER-REQUEST")}); err != nil {
						return err
					}
					return wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd})
				}
				// A reply that is only truncated ends when the supervisor does.
				if tc.cause == "truncated" {
					env.sup.handle = func(_ context.Context, s *supervisorSession) error {
						if _, err := readRequest(s); err != nil {
							return err
						}
						return tc.write(s.Out)
					}
				}
				err := env.callWithin(t, t.Context(), sc)
				if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
					t.Fatalf("call = %v, want ErrRuntimeUnavailable", err)
				}
				lines := env.warnLines(t)
				if len(lines) != 1 {
					t.Fatalf("%d log lines, want one: %s", len(lines), env.logs.String())
				}
				wantFields(t, lines[0], "sandbox_id", "subcommand", "cause")
				if lines[0]["cause"] != tc.cause || lines[0]["sandbox_id"] != "sbx-call" || lines[0]["subcommand"] != "cancel" {
					t.Errorf("log = %v, want cause %s for sbx-call, cancel", lines[0], tc.cause)
				}
				if strings.Contains(env.logs.String(), "MARKER") {
					t.Errorf("the log carries request or reply content: %s", env.logs.String())
				}
			})
		}
	})
}

// TestSupervisorCallAcceptsReplyFramesAtTheirLimits checks that reply frames
// of exactly the largest size allowed for their kind are delivered without a
// failure or a log line.
func TestSupervisorCallAcceptsReplyFramesAtTheirLimits(t *testing.T) {
	cases := map[string]struct {
		kind wire.Kind
		size int
	}{
		"header just over the data limit": {kind: wire.KindHeader, size: wire.MaxDataPayload + 1},
		"header at the header limit":      {kind: wire.KindHeader, size: wire.MaxHeaderPayload},
		"data at the data limit":          {kind: wire.KindData, size: wire.MaxDataPayload},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				env := newCallerEnv(t, e, callerAmd64)
				env.sup.handle = func(_ context.Context, s *supervisorSession) error {
					if _, err := readRequest(s); err != nil {
						return err
					}
					if err := wire.WriteFrame(s.Out, wire.Frame{Kind: tc.kind, Payload: make([]byte, tc.size)}); err != nil {
						return err
					}
					if err := wire.WriteFrame(s.Out, wire.Frame{Kind: wire.KindEnd}); err != nil {
						return err
					}
					_, err := io.Copy(io.Discard, s.In)
					return err
				}
				c := &collector{}
				if err := env.callWithin(t, t.Context(), cancelCall(c)); err != nil {
					t.Fatalf("call: %v", err)
				}
				frames := c.got()
				if len(frames) != 2 || frames[0].Kind != byte(tc.kind) || len(frames[0].Payload) != tc.size ||
					frames[1].Kind != byte(wire.KindEnd) {
					t.Errorf("Recv got %d frames, want a %q frame of %d bytes and the end frame", len(frames), byte(tc.kind), tc.size)
				}
				if env.logs.Len() != 0 {
					t.Errorf("a reply within the limits logged %s", env.logs.String())
				}
			})
		}
	})
}

// TestSupervisorCallIgnoresGarbageOfUnstartedExec checks that bytes an exec
// wrote before the supervisor started do not fail the call or reach Recv,
// and are not logged.
func TestSupervisorCallIgnoresGarbageOfUnstartedExec(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerArm64)
		// Begins like an end frame with an absurd length, as a bad frame would.
		env.sup.garbage = "Exec failed: no such file or directory\n"
		c := &collector{}
		if err := env.callWithin(t, t.Context(), cancelCall(c)); err != nil {
			t.Fatalf("call: %v", err)
		}
		if got, want := env.sup.tried(), []string{callerAmd64, callerArm64}; !reflect.DeepEqual(got, want) {
			t.Errorf("tried %v, want %v", got, want)
		}
		if env.logs.Len() != 0 {
			t.Errorf("the garbage of an unstarted Exec was logged: %s", env.logs.String())
		}
		if n := len(c.got()); n != 2 {
			t.Errorf("Recv got %d frames, want only the real reply's 2", n)
		}
	})
}

// TestSupervisorCallTakesTextOfFailedExecAsUnavailable checks that the text a
// backend writes to the reply stream of an Exec that fails, as the daemon does
// while the instance stops, fails the call as runtime unavailable without a
// log line, while the same bytes from a supervisor that ran are malformed.
func TestSupervisorCallTakesTextOfFailedExecAsUnavailable(t *testing.T) {
	const stopped = "OCI runtime exec failed: exec failed: cannot exec in a stopped container\r\n"
	cases := map[string]struct {
		text      string
		execErr   error
		malformed bool
	}{
		"process did not start": {text: stopped, execErr: errors.New("exec: the process did not start, exit code 128")},
		"exec instance gone": {
			text:    "container 4d8d218a329d is not running\r\n",
			execErr: fmt.Errorf("%w: exec: no such exec instance", sandbox.ErrRuntimeUnavailable),
		},
		// Begins with the kind of a call frame, so it reads as an oversize frame.
		"text read as an oversize frame": {
			text:    "Container 4d8d218a329d is not running\r\n",
			execErr: errors.New("exec: the process did not start, exit code 128"),
		},
		"supervisor ran": {text: stopped, malformed: true},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				env := newCallerEnv(t, e, callerAmd64)
				env.sup.handle = func(_ context.Context, s *supervisorSession) error {
					if _, err := io.WriteString(s.Out, tc.text); err != nil {
						return err
					}
					return tc.execErr
				}
				err := env.callWithin(t, t.Context(), cancelCall(&collector{}))
				if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, wire.ErrMalformed) != tc.malformed ||
					errors.Is(err, wire.ErrOversize) {
					t.Errorf("call = %v, want ErrRuntimeUnavailable, not oversize, with malformed %v", err, tc.malformed)
				}
				lines := env.warnLines(t)
				if !tc.malformed {
					if len(lines) != 0 {
						t.Errorf("the text of a failed Exec was logged: %s", env.logs.String())
					}
					return
				}
				if len(lines) != 1 || lines[0]["cause"] != "malformed" {
					t.Errorf("logs = %s, want one line with cause malformed", env.logs.String())
				}
			})
		}
	})
}

// hang reads the request and then waits for the context to end.
func hang(started chan<- struct{}) func(context.Context, *supervisorSession) error {
	return func(ctx context.Context, s *supervisorSession) error {
		if _, err := readRequest(s); err != nil {
			return err
		}
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
}

// TestSupervisorCallExecTimeout checks that a short call ends at the exec
// timeout as runtime unavailable with one log line, and that a streaming
// call is not subject to that timeout.
func TestSupervisorCallExecTimeout(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("short call", func(t *testing.T) {
			env := newCallerEnv(t, e, callerAmd64)
			started := make(chan struct{})
			env.sup.handle = hang(started)
			done := make(chan error, 1)
			go func() { done <- env.tm.m.caller.call(t.Context(), env.sb, cancelCall(&collector{})) }()
			<-started
			waitUntil(t, "the exec-timeout deadline", func() bool { return env.tm.manual.Waiters() > 0 })
			env.tm.manual.Advance(env.tm.tunables.ExecTimeout)
			var err error
			select {
			case err = <-done:
			case <-time.After(coretest.Scale(20 * time.Second)):
				t.Fatal("the call did not end at exec-timeout")
			}
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, context.Canceled) ||
				errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("call = %v, want ErrRuntimeUnavailable and neither a cancellation nor a deadline", err)
			}
			lines := env.warnLines(t)
			if len(lines) != 1 {
				t.Fatalf("%d log lines, want one: %s", len(lines), env.logs.String())
			}
			wantFields(t, lines[0], "sandbox_id", "subcommand", "duration_ms")
			if lines[0]["duration_ms"] != float64(env.tm.tunables.ExecTimeout.Milliseconds()) {
				t.Errorf("duration_ms = %v, want %d", lines[0]["duration_ms"], env.tm.tunables.ExecTimeout.Milliseconds())
			}
		})
		t.Run("streaming call", func(t *testing.T) {
			env := newCallerEnv(t, e, callerAmd64)
			started := make(chan struct{})
			env.sup.handle = hang(started)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			sc := cancelCall(&collector{})
			sc.Streaming = true
			done := make(chan error, 1)
			go func() { done <- env.tm.m.caller.call(ctx, env.sb, sc) }()
			<-started
			if w := env.tm.manual.Waiters(); w != 0 {
				t.Errorf("a streaming call armed %d clock waiters, want none", w)
			}
			env.tm.manual.Advance(10 * env.tm.tunables.ExecTimeout)
			cancel()
			err := <-done
			if !errors.Is(err, context.Canceled) {
				t.Errorf("call = %v, want the cancellation", err)
			}
			if env.logs.Len() != 0 {
				t.Errorf("a streaming call logged %s", env.logs.String())
			}
		})
	})
}

// TestSupervisorCallContextEnds checks that a call whose context ends
// returns an error wrapping the context's error and logs nothing.
func TestSupervisorCallContextEnds(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerAmd64)
		started := make(chan struct{})
		env.sup.handle = hang(started)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- env.tm.m.caller.call(ctx, env.sb, cancelCall(&collector{})) }()
		<-started
		cancel()
		err := <-done
		if !errors.Is(err, context.Canceled) {
			t.Errorf("call = %v, want an error wrapping context.Canceled", err)
		}
		if env.logs.Len() != 0 {
			t.Errorf("a canceled call logged %s", env.logs.String())
		}
	})
}

// TestSupervisorCallEndsSendContextWithAttempt checks that the context Send
// receives ends with the attempt, and that the call returns only after Send
// has returned.
func TestSupervisorCallEndsSendContextWithAttempt(t *testing.T) {
	cases := map[string]struct {
		// handle is the supervisor; Send writes nothing, so there is no request
		// to read.
		handle func(context.Context, *supervisorSession) error
		want   error
	}{
		"no reply": {
			handle: func(context.Context, *supervisorSession) error { return nil },
			want:   sandbox.ErrRuntimeUnavailable,
		},
		"reply": {
			handle: func(_ context.Context, s *supervisorSession) error { return writeSimpleReply(s.Out, wire.CodeOK) },
		},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				env := newCallerEnv(t, e, callerAmd64)
				env.sup.handle = tc.handle
				var sendCtx context.Context
				sendEnded := make(chan error, 1)
				sc := cancelCall(&collector{})
				sc.Send = func(ctx context.Context, _ io.Writer) error {
					sendCtx = ctx
					<-ctx.Done()
					sendEnded <- ctx.Err()
					return ctx.Err()
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- env.tm.m.caller.call(ctx, env.sb, sc) }()
				var err error
				select {
				case err = <-done:
				case <-time.After(coretest.Scale(5 * time.Second)):
					cancel()
					<-done
					t.Fatal("the call did not return while Send waited on its context")
				}
				if !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
					t.Errorf("call = %v, want %v", err, tc.want)
				}
				if ctx.Err() != nil {
					t.Fatal("the caller's context ended")
				}
				select {
				case sendErr := <-sendEnded:
					if sendErr == nil || sendCtx.Err() == nil {
						t.Errorf("Send's context error = %v, want it ended", sendErr)
					}
				default:
					t.Error("the call returned before Send did")
				}
			})
		}
	})
}

// TestSupervisorCallToleratesEarlyReply checks that a supervisor that
// replies before reading the whole request does not fail the call, even when
// Send's write is refused.
func TestSupervisorCallToleratesEarlyReply(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerAmd64)
		env.sup.handle = func(_ context.Context, s *supervisorSession) error {
			if _, err := wire.ReadFrame(s.In, wire.MaxHeaderPayload); err != nil {
				return err
			}
			return writeSimpleReply(s.Out, wire.CodeOK)
		}
		c := &collector{}
		sc := cancelCall(c)
		sc.Send = func(_ context.Context, w io.Writer) error {
			if err := headerOnlySendNoEnd(w); err != nil {
				return err
			}
			for range 100000 {
				if err := wire.WriteFrame(w, wire.Frame{Kind: wire.KindData, Payload: make([]byte, 1024)}); err != nil {
					return fmt.Errorf("sending data: %w", err)
				}
			}
			return nil
		}
		if err := env.callWithin(t, t.Context(), sc); err != nil {
			t.Fatalf("call = %v, want success on the reply that arrived", err)
		}
		if n := len(c.got()); n != 2 {
			t.Errorf("Recv got %d frames, want 2", n)
		}
	})
}

// TestSupervisorCallRecordsRuntime checks that the runtime duration metric
// records each exec attempt and each placement with its outcome, and records
// nothing for streaming calls.
func TestSupervisorCallRecordsRuntime(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerArm64)
		if err := env.callWithin(t, t.Context(), cancelCall(&collector{})); err != nil {
			t.Fatalf("call: %v", err)
		}
		for _, sub := range []wire.Subcommand{wire.SubInput, wire.SubOutput} {
			sc := cancelCall(&collector{})
			sc.Sub, sc.Streaming = string(sub), true
			if err := env.callWithin(t, t.Context(), sc); err != nil {
				t.Fatalf("%s call: %v", sub, err)
			}
		}
		env.sup.setPresent(callerArm64, false)
		env.tm.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
			env.sup.setPresent(callerAmd64, true)
			return sandbox.EnsureResult{}, nil
		}
		if err := env.callWithin(t, t.Context(), cancelCall(&collector{})); err != nil {
			t.Fatalf("call with placement: %v", err)
		}

		var rm metricdata.ResourceMetrics
		if err := env.reader.Collect(t.Context(), &rm); err != nil {
			t.Fatalf("collecting: %v", err)
		}
		counts := map[string]uint64{}
		for _, scope := range rm.ScopeMetrics {
			for _, m := range scope.Metrics {
				if m.Name != "sandbox.runtime.duration" {
					continue
				}
				for _, p := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					op, _ := p.Attributes.Value("operation")
					out, _ := p.Attributes.Value("outcome")
					counts[op.AsString()+"/"+out.AsString()] += p.Count
				}
			}
		}
		// First call: amd64 absent, arm64 ok. Streaming calls: nothing. Last
		// call: arm64 (remembered) and amd64 absent or voided, placement, then
		// amd64 present and ok.
		want := map[string]uint64{
			"exec/ok":                       2,
			"exec/ErrSupervisorUnavailable": 3,
			"ensure/ok":                     1,
		}
		if !reflect.DeepEqual(counts, want) {
			t.Errorf("runtime records = %v, want %v", counts, want)
		}
	})
}

// TestSupervisorCallRejectsMisshapenCall checks that a call with an unknown
// subcommand or an inconsistent command ID fails as an internal error
// without running Exec.
func TestSupervisorCallRejectsMisshapenCall(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerAmd64)
		cases := map[string]supervisorCall{
			"unknown subcommand":    {Sub: "bogus"},
			"idle":                  {Sub: string(wire.SubIdle)},
			"status with a command": {Sub: string(wire.SubStatus), CommandID: "cmd-1"},
			"run without a command": {Sub: string(wire.SubRun)},
			"command not a name":    {Sub: string(wire.SubRun), CommandID: "a/b"},
		}
		for name, sc := range cases {
			sc.Send = headerOnlySend(wire.CancelRequest{})
			sc.Recv = func(frame) error { return nil }
			err := env.callWithin(t, t.Context(), sc)
			if err == nil || outcomeOf(err) != outcomeInternal {
				t.Errorf("%s: call = %v, want an error that wraps no sentinel", name, err)
			}
		}
		if n := len(env.tm.runtime.execCalls.all()); n != 0 {
			t.Errorf("Exec ran %d times for misshapen calls", n)
		}
	})
}
