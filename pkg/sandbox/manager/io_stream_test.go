package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func ioDataFrame(s string) frame { return frame{Kind: byte(wire.KindData), Payload: []byte(s)} }

func ioEndFrame() frame { return frame{Kind: byte(wire.KindEnd)} }

func ioOpenFor(ctx context.Context, fn func(ctx context.Context, c supervisorCall) error) *ioStream {
	caller := &fakeCaller{callFn: func(ctx context.Context, _ sandboxRow, c supervisorCall) error {
		return fn(ctx, c)
	}}
	return ioOpenStream(ctx, caller, sandboxRow{}, supervisorCall{})
}

// TestOutputStreamDeliversFramesInOrderWithBackpressure checks that the
// stream hands the call's reply frames to the reader in order, one at a time
// as they are read, and answers io.EOF after the end frame.
func TestOutputStreamDeliversFramesInOrderWithBackpressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var returned atomic.Int32
		s := ioOpenFor(t.Context(), func(_ context.Context, c supervisorCall) error {
			for _, f := range []frame{ioDataFrame("a"), ioDataFrame("b"), ioDataFrame("c"), ioEndFrame()} {
				if err := c.Recv(f); err != nil {
					return err
				}
				returned.Add(1)
			}
			return nil
		})
		defer s.Close()

		synctest.Wait()
		if got := returned.Load(); got != 0 {
			t.Fatalf("Recv returned %d times with nothing read", got)
		}
		for i, want := range []string{"a", "b", "c"} {
			f, err := s.next()
			if err != nil || string(f.Payload) != want {
				t.Fatalf("frame %d = %q, %v; want %q", i, f.Payload, err, want)
			}
			synctest.Wait()
			want := i + 1
			if want == 3 {
				want++ // the end frame is consumed by the stream itself
			}
			if got := returned.Load(); int(got) != want {
				t.Fatalf("after reading frame %d Recv returned %d times, want %d", i, got, want)
			}
		}
		if _, err := s.next(); !errors.Is(err, io.EOF) {
			t.Fatalf("after the end frame: %v, want io.EOF", err)
		}
		if _, err := s.next(); !errors.Is(err, io.EOF) {
			t.Fatalf("a second read after the end frame: %v, want io.EOF", err)
		}
	})
}

// TestOutputStreamCallEndsBeforeTheEndFrame checks that a call ending
// without the end frame leaves the stream returning the delivered frames,
// then a persistent runtime unavailable, busy or no-supervisor error.
func TestOutputStreamCallEndsBeforeTheEndFrame(t *testing.T) {
	for name, tc := range map[string]struct{ callErr, want error }{
		"plain error":   {errors.New("exec failed"), sandbox.ErrRuntimeUnavailable},
		"no error":      {nil, sandbox.ErrRuntimeUnavailable},
		"busy":          {sandbox.ErrSandboxBusy, sandbox.ErrSandboxBusy},
		"no supervisor": {sandbox.ErrSupervisorUnavailable, sandbox.ErrSupervisorUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			s := ioOpenFor(t.Context(), func(_ context.Context, c supervisorCall) error {
				for _, f := range []frame{ioDataFrame("a"), ioDataFrame("b")} {
					if err := c.Recv(f); err != nil {
						return err
					}
				}
				return tc.callErr
			})
			defer s.Close()
			for _, want := range []string{"a", "b"} {
				f, err := s.next()
				if err != nil || string(f.Payload) != want {
					t.Fatalf("frame = %q, %v; want %q first", f.Payload, err, want)
				}
			}
			_, err := s.next()
			if errors.Is(err, io.EOF) || !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want it to wrap %v", err, tc.want)
			}
			if _, again := s.next(); again == nil || again.Error() != err.Error() {
				t.Errorf("a second read gave %v, want %v", again, err)
			}
		})
	}
}

// TestOutputStreamEndedContextWrapsTheContextError checks that when the
// caller's context ends, the stream's error wraps the context error and does
// not read as runtime unavailable.
func TestOutputStreamEndedContextWrapsTheContextError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := ioOpenFor(ctx, func(callCtx context.Context, _ supervisorCall) error {
		<-callCtx.Done()
		return callCtx.Err()
	})
	defer s.Close()
	cancel()
	_, err := s.next()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want it to wrap context.Canceled", err)
	}
	if errors.Is(err, sandbox.ErrRuntimeUnavailable) {
		t.Fatalf("error = %v, an ended ctx must not read as ErrRuntimeUnavailable", err)
	}
}

// TestOutputStreamCloseStopsTheCallAndIsIdempotent checks that closing the
// stream ends the call's context and waits for the call to return, that
// closing again is harmless, and that reading after Close fails.
func TestOutputStreamCloseStopsTheCallAndIsIdempotent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ctxEnded, returned atomic.Bool
		s := ioOpenFor(t.Context(), func(callCtx context.Context, c supervisorCall) error {
			defer returned.Store(true)
			err := c.Recv(ioDataFrame("a"))
			ctxEnded.Store(callCtx.Err() != nil)
			return err
		})
		synctest.Wait()
		if returned.Load() {
			t.Fatal("the call returned before Close")
		}
		if err := s.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if !returned.Load() || !ctxEnded.Load() {
			t.Fatalf("after Close: call returned = %v, its ctx ended = %v", returned.Load(), ctxEnded.Load())
		}
		if err := s.Close(); err != nil {
			t.Fatalf("second Close: %v", err)
		}
		if _, err := s.next(); !errors.Is(err, ioStreamClosedError{}) {
			t.Fatalf("read after Close = %v, want ioStreamClosedError", err)
		}
	})
}

// TestOutputStreamCloseWakesABlockedRead checks that closing the stream
// wakes a read that is blocked waiting for a frame, with the closed-stream
// error.
func TestOutputStreamCloseWakesABlockedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := ioOpenFor(t.Context(), func(callCtx context.Context, _ supervisorCall) error {
			<-callCtx.Done()
			return callCtx.Err()
		})
		result := make(chan error, 1)
		go func() {
			_, err := s.next()
			result <- err
		}()
		synctest.Wait()
		_ = s.Close()
		synctest.Wait()
		if err := <-result; !errors.Is(err, ioStreamClosedError{}) {
			t.Fatalf("blocked read = %v, want ioStreamClosedError", err)
		}
	})
}

// TestOutputCodeErrMapsEveryCode checks that for the input, read-file,
// write-file and output subcommands each response code maps to success, its
// sentinel error, or runtime unavailable with a warning.
func TestOutputCodeErrMapsEveryCode(t *testing.T) {
	type outcome struct {
		sentinel  error
		malformed bool
	}
	ok := outcome{}
	malformed := outcome{malformed: true}
	notFound := outcome{sentinel: sandbox.ErrFileNotFound}
	invalid := outcome{sentinel: sandbox.ErrInvalidRequest}
	conflict := outcome{sentinel: sandbox.ErrStateConflict}

	table := map[wire.Subcommand]map[wire.Code]outcome{
		wire.SubInput: {
			wire.CodeOK: ok, wire.CodeNoInput: conflict, wire.CodeFinished: conflict, wire.CodeInvalid: invalid,
			wire.CodeNotFound: malformed, wire.CodeNotRegular: malformed, wire.CodeIsDirectory: malformed,
			wire.CodePermission: malformed, wire.CodeTooLarge: malformed, wire.CodeMountTarget: malformed,
			wire.CodeStaleGeneration: malformed, wire.CodeNoTTY: malformed,
		},
		wire.SubReadFile: {
			wire.CodeOK: ok, wire.CodeNotFound: notFound, wire.CodeNotRegular: invalid,
			wire.CodeIsDirectory: invalid, wire.CodePermission: invalid, wire.CodeTooLarge: invalid,
			wire.CodeInvalid: invalid, wire.CodeMountTarget: malformed, wire.CodeStaleGeneration: malformed,
			wire.CodeNoInput: malformed, wire.CodeNoTTY: malformed, wire.CodeFinished: malformed,
		},
		wire.SubWriteFile: {
			wire.CodeOK: ok, wire.CodeNotFound: notFound, wire.CodeIsDirectory: invalid,
			wire.CodePermission: invalid, wire.CodeTooLarge: invalid, wire.CodeMountTarget: invalid,
			wire.CodeInvalid: invalid, wire.CodeNotRegular: malformed, wire.CodeStaleGeneration: malformed,
			wire.CodeNoInput: malformed, wire.CodeNoTTY: malformed, wire.CodeFinished: malformed,
		},
		wire.SubOutput: {wire.CodeOK: malformed, wire.CodeNotFound: malformed, wire.CodeStaleGeneration: malformed},
	}
	for sub, codes := range table {
		for code, want := range codes {
			t.Run(string(sub)+"/"+string(code), func(t *testing.T) {
				var logged bytes.Buffer
				m := &manager{logger: slog.New(slog.NewJSONHandler(&logged, nil))}
				err := m.ioCodeErr(t.Context(), "sbx-1", sub, code)
				switch {
				case want.malformed:
					if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
						t.Fatalf("error = %v, want it to wrap ErrRuntimeUnavailable", err)
					}
					var rec map[string]any
					if jerr := json.Unmarshal(logged.Bytes(), &rec); jerr != nil {
						t.Fatalf("the Warn line = %q: %v", logged.String(), jerr)
					}
					if rec["level"] != "WARN" || rec["sandbox_id"] != "sbx-1" || rec["subcommand"] != string(sub) ||
						rec["cause"] != "malformed" || len(rec) != 6 {
						t.Fatalf("Warn line = %v, want level, msg, time, sandbox_id, subcommand and cause only", rec)
					}
				case want.sentinel != nil:
					if !errors.Is(err, want.sentinel) {
						t.Fatalf("error = %v, want %v", err, want.sentinel)
					}
					if errors.Is(err, sandbox.ErrRuntimeUnavailable) {
						t.Fatalf("error = %v must not wrap ErrRuntimeUnavailable", err)
					}
				default:
					if err != nil {
						t.Fatalf("error = %v, want nil", err)
					}
				}
				if !want.malformed && strings.TrimSpace(logged.String()) != "" {
					t.Fatalf("logged %q for a code the subcommand answers", logged.String())
				}
			})
		}
	}
}

// TestOutputTargetReadsRunningRowsOfTheCallersTenant checks that resolving
// the sandbox or command of an I/O call returns the caller's tenant's rows
// without sealed columns, and fails with the matching error otherwise.
func TestOutputTargetReadsRunningRowsOfTheCallersTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openSandboxDatabase(t, e)
		m, err := newManager(deps{
			DB: database.DB(), Dialect: database.Dialect(), Runtime: &fakeRuntime{}, Tunables: newFakeTunables(),
		})
		if err != nil {
			t.Fatalf("building the manager: %v", err)
		}
		acme := database.enter(t, string(tablesTestTenant))
		other := database.enter(t, "other")

		for _, id := range []string{"sbx-run", "sbx-sus", "sbx-dead"} {
			row := tablesSandboxRow(t, id, tablesDeclaration())
			row.IdempotencyKey = nil
			switch id {
			case "sbx-sus":
				row.State = rowStateSuspended
			case "sbx-dead":
				row.State = rowStateDestroyed
			}
			if err := tablesCreate(t, database, &row); err != nil {
				t.Fatalf("seeding sandbox %s: %v", id, err)
			}
		}
		spec := sandbox.CommandSpec{Argv: []string{"sh", "-c", "secret-argv"}, Dir: "/secret-dir"}
		for cmd, sb := range map[string]string{"cmd-run": "sbx-run", "cmd-sus": "sbx-sus", "cmd-dead": "sbx-dead", "cmd-orphan": "sbx-gone"} {
			row := tablesCommandRow(t, cmd, sb, spec)
			if err := tablesCreate(t, database, &row); err != nil {
				t.Fatalf("seeding command %s: %v", cmd, err)
			}
		}

		sandboxCases := []struct {
			name string
			ctx  context.Context
			id   string
			want error
		}{
			{"running", acme, "sbx-run", nil},
			{"suspended", acme, "sbx-sus", sandbox.ErrStateConflict},
			{"tombstone", acme, "sbx-dead", sandbox.ErrSandboxNotFound},
			{"missing", acme, "sbx-none", sandbox.ErrSandboxNotFound},
			{"other tenant", other, "sbx-run", sandbox.ErrSandboxNotFound},
		}
		for _, c := range sandboxCases {
			t.Run("sandbox "+c.name, func(t *testing.T) {
				sb, err := m.ioSandboxTarget(c.ctx, c.id)
				if c.want != nil {
					if !errors.Is(err, c.want) {
						t.Fatalf("error = %v, want %v", err, c.want)
					}
					return
				}
				if err != nil || sb.ID != c.id || sb.Env != "" {
					t.Fatalf("row = %+v, %v; want the row without its sealed column", sb, err)
				}
			})
		}

		commandCases := []struct {
			name string
			ctx  context.Context
			id   string
			want error
		}{
			{"running", acme, "cmd-run", nil},
			{"suspended sandbox", acme, "cmd-sus", sandbox.ErrStateConflict},
			{"tombstone sandbox", acme, "cmd-dead", sandbox.ErrCommandNotFound},
			{"missing sandbox", acme, "cmd-orphan", sandbox.ErrCommandNotFound},
			{"missing", acme, "cmd-none", sandbox.ErrCommandNotFound},
			{"other tenant", other, "cmd-run", sandbox.ErrCommandNotFound},
		}
		for _, c := range commandCases {
			t.Run("command "+c.name, func(t *testing.T) {
				cmd, sb, err := m.ioCommandTarget(c.ctx, c.id)
				if c.want != nil {
					if !errors.Is(err, c.want) {
						t.Fatalf("error = %v, want %v", err, c.want)
					}
					return
				}
				if err != nil || cmd.ID != c.id || sb.ID != "sbx-run" || cmd.Argv != "" || cmd.Dir != "" || sb.Env != "" {
					t.Fatalf("rows = %+v, %+v, %v; want the pair without sealed columns", cmd, sb, err)
				}
			})
		}

		if _, err := m.ioSandboxTarget(t.Context(), "sbx-run"); err == nil || errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Errorf("a context without a tenant gave %v, want the internal error of tenantOf", err)
		}
	})
}
