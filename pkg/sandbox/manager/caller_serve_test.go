package manager

import (
	"context"
	"errors"
	"io"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// serveCallLimit is the call limit the serve calls below announce.
const serveCallLimit = 1 << 20

// serveCall is a long-lived serve-calls call: Send writes the head frame and
// then waits for the attempt to end, as the background task does.
func serveCall(c *collector, frameLimit int) supervisorCall {
	return supervisorCall{
		Sub:        string(wire.SubServeCalls),
		Streaming:  true,
		Serve:      true,
		FrameLimit: frameLimit,
		Send: func(ctx context.Context, w io.Writer) error {
			payload, err := wire.EncodeMessage(wire.ServeCallsRequest{CallLimit: serveCallLimit})
			if err != nil {
				return err
			}
			if err = wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		},
		Recv: c.recv,
	}
}

// readServeHead reads the head frame of a serve-calls call.
func readServeHead(s *supervisorSession) error {
	f, err := wire.ReadFrame(s.In, wire.MaxHeaderPayload)
	if err != nil {
		return err
	}
	var head wire.ServeCallsRequest
	if f.Kind != wire.KindHeader {
		return errors.New("fake supervisor: the first frame is not a head frame")
	}
	return wire.DecodeMessage(f.Payload, &head)
}

// serveStream answers a serve-calls call with the given frames and then ends
// its output, as a supervisor does when its connection is closed.
func serveStream(frames ...wire.Frame) func(context.Context, *supervisorSession) error {
	return func(_ context.Context, s *supervisorSession) error {
		if err := readServeHead(s); err != nil {
			return err
		}
		for _, f := range frames {
			if err := wire.WriteFrame(s.Out, f); err != nil {
				return err
			}
		}
		return nil
	}
}

// callFrame is a KindCall frame with a body of bodyLen bytes.
func callFrame(t *testing.T, bodyLen int) wire.Frame {
	t.Helper()
	payload, err := wire.EncodeCallRequest(wire.CallRequest{ID: 1, Service: "svc", Body: make([]byte, bodyLen)})
	if err != nil {
		t.Fatalf("encoding the call request: %v", err)
	}
	return wire.Frame{Kind: wire.KindCall, Payload: payload}
}

// runtimeRecords counts the sandbox.runtime.duration records by operation and
// outcome.
func runtimeRecords(t *testing.T, env *callerEnv) map[string]uint64 {
	t.Helper()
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
	return counts
}

// TestServeCallReadsFramesAboveHeaderLimit checks that FrameLimit replaces the
// fixed read limit: a call frame past it is delivered, a frame past the new
// limit fails as oversize, and with no FrameLimit the old limit stands.
func TestServeCallReadsFramesAboveHeaderLimit(t *testing.T) {
	limit := wire.CallFrameLimit(serveCallLimit)
	if limit <= wire.MaxHeaderPayload {
		t.Fatalf("the call frame limit %d is not above the header limit %d", limit, wire.MaxHeaderPayload)
	}
	big := callFrame(t, wire.MaxHeaderPayload)
	if len(big.Payload) <= wire.MaxHeaderPayload || len(big.Payload) > limit {
		t.Fatalf("test frame of %d bytes is not between the limits %d and %d", len(big.Payload), wire.MaxHeaderPayload, limit)
	}
	tooBig := wire.Frame{Kind: wire.KindCall, Payload: make([]byte, limit+1)}
	keepalive := wire.Frame{Kind: wire.KindKeepalive}

	cases := map[string]struct {
		frameLimit int
		frame      wire.Frame
		wantErr    bool
		wantFrames int
	}{
		"within FrameLimit":    {frameLimit: limit, frame: big, wantFrames: 2},
		"past FrameLimit":      {frameLimit: limit, frame: tooBig, wantErr: true},
		"no FrameLimit":        {frameLimit: 0, frame: big, wantErr: true},
		"small, no FrameLimit": {frameLimit: 0, frame: callFrame(t, 1<<10), wantFrames: 2},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				env := newCallerEnv(t, e, callerAmd64)
				env.sup.handle = serveStream(tc.frame, keepalive)
				c := &collector{}
				err := env.callWithin(t, t.Context(), serveCall(c, tc.frameLimit))
				lines := env.warnLines(t)
				if !tc.wantErr {
					if err != nil {
						t.Fatalf("call = %v, want nil", err)
					}
					if len(lines) != 0 {
						t.Errorf("logged %v", lines)
					}
					got := c.got()
					if len(got) != tc.wantFrames || got[0].Kind != byte(wire.KindCall) ||
						len(got[0].Payload) != len(tc.frame.Payload) {
						t.Errorf("Recv got %d frames, want the call frame of %d bytes and a keepalive",
							len(got), len(tc.frame.Payload))
					}
					return
				}
				if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || !errors.Is(err, wire.ErrOversize) {
					t.Fatalf("call = %v, want ErrRuntimeUnavailable wrapping ErrOversize", err)
				}
				if n := len(c.got()); n != 0 {
					t.Errorf("Recv got %d frames of a reply that failed first", n)
				}
				if len(lines) != 1 {
					t.Fatalf("%d log lines, want one: %s", len(lines), env.logs.String())
				}
				wantFields(t, lines[0], "sandbox_id", "subcommand", "cause")
				if lines[0]["cause"] != "oversize" {
					t.Errorf("cause = %v, want oversize", lines[0]["cause"])
				}
			})
		}
	})
}

// TestServeCallEndsWithoutEndFrame checks that a serve call whose reply stream
// ends with no end frame is a normal end, and that the same stream still fails
// a call that is not a serve call.
func TestServeCallEndsWithoutEndFrame(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("serve", func(t *testing.T) {
			env := newCallerEnv(t, e, callerAmd64)
			env.sup.handle = serveStream(wire.Frame{Kind: wire.KindKeepalive}, callFrame(t, 8))
			c := &collector{}
			if err := env.callWithin(t, t.Context(), serveCall(c, wire.CallFrameLimit(serveCallLimit))); err != nil {
				t.Fatalf("call = %v, want nil", err)
			}
			if n := len(c.got()); n != 2 {
				t.Errorf("Recv got %d frames, want 2", n)
			}
			if env.logs.Len() != 0 {
				t.Errorf("a serve call that ended logged %s", env.logs.String())
			}
		})
		t.Run("not serve", func(t *testing.T) {
			env := newCallerEnv(t, e, callerAmd64)
			env.sup.handle = serveStream(wire.Frame{Kind: wire.KindKeepalive})
			sc := serveCall(&collector{}, wire.CallFrameLimit(serveCallLimit))
			sc.Serve = false
			err := env.callWithin(t, t.Context(), sc)
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("call = %v, want ErrRuntimeUnavailable", err)
			}
			lines := env.warnLines(t)
			if len(lines) != 1 || lines[0]["cause"] != "truncated" {
				t.Errorf("log lines = %v, want one with cause truncated", lines)
			}
		})
	})
}

// TestServeCallNotRecordedInRuntimeDuration checks that no exec record is
// made for a serve call, failed attempts included, while a call that is not a
// serve call is recorded.
func TestServeCallNotRecordedInRuntimeDuration(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerArm64)
		env.sup.handle = serveStream(wire.Frame{Kind: wire.KindKeepalive})
		if err := env.callWithin(t, t.Context(), serveCall(&collector{}, 0)); err != nil {
			t.Fatalf("serve call: %v", err)
		}
		if got := env.sup.tried(); !reflect.DeepEqual(got, []string{callerAmd64, callerArm64}) {
			t.Fatalf("serve call tried %v, want the absent amd64 then arm64", got)
		}
		if got := runtimeRecords(t, env); len(got) != 0 {
			t.Fatalf("a serve call made runtime records %v", got)
		}
		env.sup.handle = nil
		if err := env.callWithin(t, t.Context(), cancelCall(&collector{})); err != nil {
			t.Fatalf("call: %v", err)
		}
		if got, want := runtimeRecords(t, env), map[string]uint64{"exec/ok": 1}; !reflect.DeepEqual(got, want) {
			t.Errorf("runtime records = %v, want %v", got, want)
		}
	})
}

// TestServeCallTriesNextArchitecture checks that a serve call goes through the
// architectures and the placement of the supervisor as any other call does.
func TestServeCallTriesNextArchitecture(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("next architecture", func(t *testing.T) {
			env := newCallerEnv(t, e, callerArm64)
			env.sup.handle = serveStream(wire.Frame{Kind: wire.KindKeepalive})
			var sends atomic.Int32
			c := &collector{}
			sc := serveCall(c, 0)
			send := sc.Send
			sc.Send = func(ctx context.Context, w io.Writer) error { sends.Add(1); return send(ctx, w) }
			if err := env.callWithin(t, t.Context(), sc); err != nil {
				t.Fatalf("call = %v", err)
			}
			if got := env.sup.tried(); !reflect.DeepEqual(got, []string{callerAmd64, callerArm64}) {
				t.Errorf("tried %v, want amd64 then arm64", got)
			}
			if n := sends.Load(); n != 2 {
				t.Errorf("Send ran %d times, want once per attempt", n)
			}
			if n := len(c.got()); n != 1 {
				t.Errorf("Recv got %d frames, want only the working attempt's 1", n)
			}
			if env.logs.Len() != 0 {
				t.Errorf("absent supervisors logged %s", env.logs.String())
			}
		})
		t.Run("placing the supervisor", func(t *testing.T) {
			env := newCallerEnv(t, e)
			env.sup.handle = serveStream(wire.Frame{Kind: wire.KindKeepalive})
			var ensures atomic.Int32
			env.tm.runtime.ensureFn = func(context.Context, sandbox.Instance) (sandbox.EnsureResult, error) {
				ensures.Add(1)
				env.sup.setPresent(callerArm64, true)
				return sandbox.EnsureResult{}, nil
			}
			c := &collector{}
			if err := env.callWithin(t, t.Context(), serveCall(c, 0)); err != nil {
				t.Fatalf("call = %v", err)
			}
			if n := ensures.Load(); n != 1 {
				t.Errorf("Ensure ran %d times, want 1", n)
			}
			want := []string{callerAmd64, callerArm64, callerAmd64, callerArm64}
			if got := env.sup.tried(); !reflect.DeepEqual(got, want) {
				t.Errorf("tried %v, want %v", got, want)
			}
			if n := len(c.got()); n != 1 {
				t.Errorf("Recv got %d frames, want 1", n)
			}
		})
		t.Run("still absent after placing", func(t *testing.T) {
			env := newCallerEnv(t, e)
			err := env.callWithin(t, t.Context(), serveCall(&collector{}, 0))
			if !errors.Is(err, sandbox.ErrSupervisorUnavailable) {
				t.Errorf("call = %v, want ErrSupervisorUnavailable", err)
			}
		})
	})
}

// TestServeCallCancelEndsEverything checks that ending the caller's context
// ends Send, Exec's context and the call, with the frames received before it
// delivered and nothing left running once call has returned.
func TestServeCallCancelEndsEverything(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerAmd64)
		started := make(chan struct{})
		var execEnded, sendEnded atomic.Bool
		var execCtxErr atomic.Pointer[error]
		env.sup.handle = func(ctx context.Context, s *supervisorSession) error {
			defer execEnded.Store(true)
			if err := readServeHead(s); err != nil {
				return err
			}
			if err := wire.WriteFrame(s.Out, wire.Frame{Kind: wire.KindKeepalive}); err != nil {
				return err
			}
			close(started)
			<-ctx.Done()
			err := ctx.Err()
			execCtxErr.Store(&err)
			return err
		}
		c := &collector{}
		sc := serveCall(c, 0)
		send := sc.Send
		sc.Send = func(ctx context.Context, w io.Writer) error {
			defer sendEnded.Store(true)
			return send(ctx, w)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- env.tm.m.caller.call(ctx, env.sb, sc) }()
		select {
		case <-started:
		case <-time.After(coretest.Scale(20 * time.Second)):
			t.Fatal("the serve call did not start")
		}
		waitUntil(t, "the keepalive frame", func() bool { return len(c.got()) == 1 })
		if sendEnded.Load() || execEnded.Load() {
			t.Fatal("the call ended before its context did")
		}
		cancel()
		var err error
		select {
		case err = <-done:
		case <-time.After(coretest.Scale(20 * time.Second)):
			t.Fatal("the serve call did not return after its context ended")
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("call = %v, want an error wrapping context.Canceled", err)
		}
		if !sendEnded.Load() {
			t.Error("call returned before Send did")
		}
		if !execEnded.Load() {
			t.Error("call returned before Exec did")
		}
		if p := execCtxErr.Load(); p == nil || !errors.Is(*p, context.Canceled) {
			t.Errorf("Exec's context error = %v, want it canceled", p)
		}
		if env.logs.Len() != 0 {
			t.Errorf("a canceled serve call logged %s", env.logs.String())
		}
	})
}

// TestServeCallExecFailure checks that an Exec that fails before any frame
// arrives, for a reason other than a missing supervisor, fails the call as
// runtime unavailable without trying another architecture.
func TestServeCallExecFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := newCallerEnv(t, e, callerAmd64, callerArm64)
		cause := errors.New("the daemon refused the exec")
		env.sup.handle = func(context.Context, *supervisorSession) error { return cause }
		c := &collector{}
		err := env.callWithin(t, t.Context(), serveCall(c, 0))
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || !errors.Is(err, cause) {
			t.Fatalf("call = %v, want ErrRuntimeUnavailable wrapping the Exec error", err)
		}
		if got := env.sup.tried(); !reflect.DeepEqual(got, []string{callerAmd64}) {
			t.Errorf("tried %v, want only amd64", got)
		}
		if n := len(c.got()); n != 0 {
			t.Errorf("Recv got %d frames", n)
		}
		if env.logs.Len() != 0 {
			t.Errorf("logged %s", env.logs.String())
		}
	})
}
