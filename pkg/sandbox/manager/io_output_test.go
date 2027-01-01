package manager

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// ioOutputFixture is a manager with one running sandbox "sbx-1" and one
// command "cmd-1" in it, answering Output calls through peer.
type ioOutputFixture struct {
	tm   *testManager
	peer *ioPeer
	ctx  context.Context
}

func ioNewOutputFixture(t *testing.T, e engine, script ioPeerScript, opts ...testOption) *ioOutputFixture {
	t.Helper()
	tm := newTestManager(t, e, opts...)
	seedSandbox(t, tm, "sbx-1")
	row := tablesCommandRow(t, "cmd-1", "sbx-1", sandbox.CommandSpec{Argv: []string{"true"}})
	if err := tm.seeded(t).Create(&row).Error; err != nil {
		t.Fatalf("seeding the command: %v", err)
	}
	peer := &ioPeer{script: script}
	tm.m.caller = peer
	return &ioOutputFixture{tm: tm, peer: peer, ctx: enteredContext(t, string(tablesTestTenant))}
}

func (f *ioOutputFixture) finishCommand(t *testing.T) {
	t.Helper()
	err := f.tm.seeded(t).Model(&commandRow{}).Where("id = ?", "cmd-1").Update("state", rowCommandFinished).Error
	if err != nil {
		t.Fatalf("finishing the command: %v", err)
	}
}

func ioEventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(5 * time.Second))
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		runtime.Gosched()
	}
}

func ioReadAll(t *testing.T, r io.Reader) (string, error) {
	t.Helper()
	b, err := io.ReadAll(r)
	return string(b), err
}

// ioOutputChunks replies each chunk at its offset, then the end frame.
func ioOutputChunks(chunks ...ioOutputChunk) ioPeerScript {
	return func(c *ioPeerConn) error {
		var req wire.OutputRequest
		if err := c.readHeader(&req); err != nil {
			return err
		}
		for _, ch := range chunks {
			if err := c.replyOutput(ch.offset, []byte(ch.data)); err != nil {
				return err
			}
		}
		return c.replyEnd()
	}
}

type ioOutputChunk struct {
	offset int64
	data   string
}

// TestOutputHeaderAndEOF checks that Output sends the stream, offset and
// follow flag, following only a running command, and that the reader starts
// at the requested offset, tracks it while reading and ends with io.EOF.
func TestOutputHeaderAndEOF(t *testing.T) {
	for _, tc := range []struct {
		name       string
		finished   bool
		wantFollow bool
	}{
		{"running command follows", false, true},
		{"finished command does not follow", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				var (
					mu  sync.Mutex
					req wire.OutputRequest
				)
				gate := make(chan struct{})
				f := ioNewOutputFixture(t, e, func(c *ioPeerConn) error {
					mu.Lock()
					err := c.readHeader(&req)
					mu.Unlock()
					if err != nil {
						return err
					}
					if err := c.hold(gate); err != nil {
						return err
					}
					if err := c.replyOutput(5, []byte("he")); err != nil {
						return err
					}
					if err := c.replyOutput(7, []byte("llo")); err != nil {
						return err
					}
					return c.replyEnd()
				})
				if tc.finished {
					f.finishCommand(t)
				}
				r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stderr, Offset: 5, Follow: true})
				if err != nil {
					t.Fatalf("Output: %v", err)
				}
				defer r.Close()
				if got := r.Offset(); got != 5 {
					t.Errorf("initial Offset = %d, want the requested 5", got)
				}
				close(gate)

				var got []byte
				one := make([]byte, 1)
				for want := int64(6); ; want++ {
					n, err := r.Read(one)
					got = append(got, one[:n]...)
					if err != nil {
						if !errors.Is(err, io.EOF) {
							t.Fatalf("Read: %v", err)
						}
						break
					}
					if off := r.Offset(); off != want {
						t.Errorf("Offset after %d bytes = %d, want %d", len(got), off, want)
					}
				}
				if string(got) != "hello" || r.Offset() != 10 {
					t.Errorf("read %q ending at %d, want hello ending at 10", got, r.Offset())
				}
				if _, err := r.Read(one); !errors.Is(err, io.EOF) {
					t.Errorf("Read after EOF = %v, want io.EOF", err)
				}
				mu.Lock()
				defer mu.Unlock()
				want := wire.OutputRequest{Stream: wire.StderrDir, Offset: 5, Follow: tc.wantFollow}
				if req != want {
					t.Errorf("request header = %+v, want %+v", req, want)
				}
			})
		})
	}
}

// TestOutputReadStartsAtOffsetMinusN checks that the n bytes a Read returns
// start at Offset() - n even when the frame after a gap has already arrived,
// and that Offset never decreases, following or not.
func TestOutputReadStartsAtOffsetMinusN(t *testing.T) {
	type read struct {
		data  string // empty for the Read that returns io.EOF
		start int64  // Offset() - len(data) after the Read
	}
	gapped := []ioOutputChunk{{0, "ab"}, {10, "cd"}}
	tests := []struct {
		name   string
		offset int64
		chunks []ioOutputChunk
		size   int // the buffer each Read is given
		reads  []read
	}{
		{
			name:   "earliest output removed",
			offset: 3,
			chunks: []ioOutputChunk{{7, "xy"}, {20, "w"}},
			size:   64,
			reads:  []read{{"xy", 7}, {"w", 20}, {"", 21}},
		},
		{
			name:   "new bytes dropped while reading",
			chunks: gapped,
			size:   64,
			reads:  []read{{"ab", 0}, {"cd", 10}, {"", 12}},
		},
		{
			name:   "new bytes dropped, read a byte at a time",
			chunks: gapped,
			size:   1,
			reads:  []read{{"a", 0}, {"b", 1}, {"c", 10}, {"d", 11}, {"", 12}},
		},
		{
			name:   "tail of the stream removed",
			chunks: []ioOutputChunk{{0, "abc"}, {10, ""}},
			size:   64,
			reads:  []read{{"abc", 0}, {"", 10}},
		},
	}
	for _, tc := range tests {
		for _, mode := range []struct {
			name   string
			follow bool
		}{{"without follow", false}, {"following", true}} {
			t.Run(tc.name+"/"+mode.name, func(t *testing.T) {
				forEachEngine(t, func(t *testing.T, e engine) {
					f := ioNewOutputFixture(t, e, ioOutputChunks(tc.chunks...))
					synctest.Test(t, func(t *testing.T) {
						ctx, cancel := context.WithCancel(f.ctx)
						defer cancel()
						q := sandbox.OutputQuery{Stream: sandbox.Stdout, Offset: tc.offset, Follow: mode.follow}
						r, err := f.tm.m.Output(ctx, "cmd-1", q)
						if err != nil {
							t.Fatalf("Output: %v", err)
						}
						defer r.Close()

						// Wait lets the next frame reach Recv before each Offset,
						// so an Offset that reads ahead is caught every time.
						synctest.Wait()
						last := r.Offset()
						if last != tc.offset {
							t.Errorf("Offset before the first Read = %d, want the requested %d", last, tc.offset)
						}
						buf := make([]byte, tc.size)
						for i, want := range tc.reads {
							n, err := r.Read(buf)
							synctest.Wait()
							off := r.Offset()
							if off < last {
								t.Errorf("Offset = %d after read %d, after it returned %d", off, i, last)
							}
							last = off
							if want.data == "" {
								if n != 0 || !errors.Is(err, io.EOF) {
									t.Fatalf("read %d = %q, %v; want io.EOF", i, buf[:n], err)
								}
							} else if err != nil || string(buf[:n]) != want.data {
								t.Fatalf("read %d = %q, %v; want %q", i, buf[:n], err, want.data)
							}
							if got := off - int64(n); got != want.start {
								t.Errorf("read %d returned %q with Offset %d: it starts at %d by Offset() - n, want %d",
									i, buf[:n], off, got, want.start)
							}
						}
					})
				})
			})
		}
	}
}

// TestOutputEmptyFrameMovesOffset checks that a data frame without bytes moves
// the position to its offset once the stream is read to its end.
func TestOutputEmptyFrameMovesOffset(t *testing.T) {
	tests := []struct {
		name       string
		offset     int64
		chunks     []ioOutputChunk
		wantBytes  string
		wantOffset int64
	}{
		{
			name:       "after delivered bytes",
			chunks:     []ioOutputChunk{{0, "abc"}, {10, ""}},
			wantBytes:  "abc",
			wantOffset: 10,
		},
		{
			name:       "before any byte",
			offset:     5,
			chunks:     []ioOutputChunk{{10, ""}},
			wantBytes:  "",
			wantOffset: 10,
		},
		{
			name:       "at the current position",
			chunks:     []ioOutputChunk{{0, "abc"}, {3, ""}},
			wantBytes:  "abc",
			wantOffset: 3,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := ioNewOutputFixture(t, e, ioOutputChunks(tc.chunks...))
				r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout, Offset: tc.offset})
				if err != nil {
					t.Fatalf("Output: %v", err)
				}
				defer r.Close()
				got, err := ioReadAll(t, r)
				if err != nil || got != tc.wantBytes {
					t.Fatalf("read = %q, %v; want %q and io.EOF", got, err, tc.wantBytes)
				}
				if off := r.Offset(); off != tc.wantOffset {
					t.Errorf("Offset after the end = %d, want %d", off, tc.wantOffset)
				}
			})
		})
	}
}

// TestOutputOffsetNeverDecreases checks that Offset moves only in Read, not for
// a frame that arrives ahead of it, stays at the end of the delivered bytes
// after Close, and never decreases.
func TestOutputOffsetNeverDecreases(t *testing.T) {
	tests := []struct {
		name   string
		chunks []ioOutputChunk
		hold   bool // the peer keeps the call open after the chunks
	}{
		{"empty frame then end", []ioOutputChunk{{0, "abc"}, {10, ""}}, false},
		{"empty frame then close", []ioOutputChunk{{0, "abc"}, {10, ""}}, true},
		{"frame with bytes then close", []ioOutputChunk{{0, "abc"}, {10, "cd"}}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				script := ioOutputChunks(tc.chunks...)
				if tc.hold {
					script = func(c *ioPeerConn) error {
						var req wire.OutputRequest
						if err := c.readHeader(&req); err != nil {
							return err
						}
						for _, ch := range tc.chunks {
							if err := c.replyOutput(ch.offset, []byte(ch.data)); err != nil {
								return err
							}
						}
						return c.hold(nil)
					}
				}
				f := ioNewOutputFixture(t, e, script)
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithCancel(f.ctx)
					defer cancel()
					r, err := f.tm.m.Output(ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout})
					if err != nil {
						t.Fatalf("Output: %v", err)
					}
					defer r.Close()
					var last int64
					offset := func() int64 {
						t.Helper()
						off := r.Offset()
						if off < last {
							t.Fatalf("Offset = %d after it returned %d", off, last)
						}
						last = off
						return off
					}
					buf := make([]byte, 64)
					offset()
					if n, err := r.Read(buf); err != nil || string(buf[:n]) != "abc" {
						t.Fatalf("Read = %q, %v; want abc", buf[:n], err)
					}
					synctest.Wait()
					if off := offset(); off != 3 {
						t.Errorf("Offset with the next frame waiting in Recv = %d, want 3, the end of the bytes read", off)
					}
					want := int64(3)
					if tc.hold {
						if err := r.Close(); err != nil {
							t.Fatalf("Close: %v", err)
						}
					} else {
						if _, err := r.Read(buf); !errors.Is(err, io.EOF) {
							t.Fatalf("final Read = %v, want io.EOF", err)
						}
						want = 10
					}
					if off := offset(); off != want {
						t.Errorf("Offset at the end = %d, want %d", off, want)
					}
				})
			})
		})
	}
}

// TestOutputMalformedFrames checks that an offset before the requested or
// current position, a short or negative offset prefix, or an acknowledgement
// or header frame fails the read as runtime unavailable.
func TestOutputMalformedFrames(t *testing.T) {
	negative := make([]byte, 8)
	binary.BigEndian.PutUint64(negative, ^uint64(0))
	tests := []struct {
		name   string
		offset int64
		send   func(c *ioPeerConn) error
	}{
		{"offset before the requested one", 10, func(c *ioPeerConn) error { return c.replyOutput(5, []byte("x")) }},
		{"offset moves backwards", 0, func(c *ioPeerConn) error {
			if err := c.replyOutput(0, []byte("abcd")); err != nil {
				return err
			}
			return c.replyOutput(2, []byte("x"))
		}},
		{"empty frame behind the position", 0, func(c *ioPeerConn) error {
			if err := c.replyOutput(0, []byte("abcd")); err != nil {
				return err
			}
			return c.replyOutput(2, nil)
		}},
		{"payload under 8 bytes", 0, func(c *ioPeerConn) error { return c.reply(wire.KindData, []byte("short")) }},
		{"negative offset", 0, func(c *ioPeerConn) error { return c.reply(wire.KindData, append(negative, 'x')) }},
		{"acknowledgement frame", 0, func(c *ioPeerConn) error { return c.reply(wire.KindAck, wire.EncodeAck(1)) }},
		{"header frame", 0, func(c *ioPeerConn) error { return c.reply(wire.KindHeader, []byte("{}")) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := ioNewOutputFixture(t, e, func(c *ioPeerConn) error {
					var req wire.OutputRequest
					if err := c.readHeader(&req); err != nil {
						return err
					}
					if err := tc.send(c); err != nil {
						return err
					}
					return c.replyEnd()
				})
				var logged bytes.Buffer
				f.tm.m.logger = slog.New(slog.NewJSONHandler(&logged, nil))
				r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout, Offset: tc.offset})
				if err != nil {
					t.Fatalf("Output: %v", err)
				}
				defer r.Close()
				_, err = ioReadAll(t, r)
				if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
					t.Fatalf("read error = %v, want ErrRuntimeUnavailable", err)
				}
				if log := logged.String(); !strings.Contains(log, `"cause":"malformed"`) || !strings.Contains(log, `"subcommand":"output"`) {
					t.Errorf("log = %q, want a malformed warning for output", log)
				}
			})
		})
	}
}

// TestOutputMidStreamDisconnect checks that a supervisor that goes away
// mid-stream makes the reader deliver the bytes received and then fail as
// runtime unavailable, with the offset at the next undelivered byte.
func TestOutputMidStreamDisconnect(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewOutputFixture(t, e, func(c *ioPeerConn) error {
			var req wire.OutputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			if err := c.replyOutput(0, []byte("ab")); err != nil {
				return err
			}
			return c.replyOutput(2, []byte("cd"))
		})
		r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout})
		if err != nil {
			t.Fatalf("Output: %v", err)
		}
		defer r.Close()
		got, err := ioReadAll(t, r)
		if got != "abcd" {
			t.Errorf("bytes before the failure = %q, want abcd", got)
		}
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Errorf("error = %v, want ErrRuntimeUnavailable", err)
		}
		if r.Offset() != 4 {
			t.Errorf("Offset = %d, want 4, the next undelivered byte", r.Offset())
		}
	})
}

// TestOutputContextEnded checks that when the context ends the next read
// fails with an error wrapping only the context error, and the offset stays
// at the last byte delivered.
func TestOutputContextEnded(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewOutputFixture(t, e, func(c *ioPeerConn) error {
			var req wire.OutputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			if err := c.replyOutput(0, []byte("ab")); err != nil {
				return err
			}
			return c.hold(nil)
		})
		ctx, cancel := context.WithCancel(f.ctx)
		defer cancel()
		r, err := f.tm.m.Output(ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout, Follow: true})
		if err != nil {
			t.Fatalf("Output: %v", err)
		}
		defer r.Close()
		buf := make([]byte, 8)
		if n, readErr := r.Read(buf); readErr != nil || string(buf[:n]) != "ab" {
			t.Fatalf("Read = %q, %v; want ab", buf[:n], readErr)
		}
		cancel()
		_, err = r.Read(buf)
		if !errors.Is(err, context.Canceled) || errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Errorf("Read after cancel = %v, want an error wrapping context.Canceled only", err)
		}
		if r.Offset() != 2 {
			t.Errorf("Offset = %d, want 2", r.Offset())
		}
	})
}

// TestOutputClose checks that closing the reader cancels the call, waits for
// it to end and stops the state timer, that closing again is harmless, and
// that reading after Close fails.
func TestOutputClose(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		var (
			scriptCtx atomic.Pointer[context.Context]
			exited    = make(chan struct{})
		)
		f := ioNewOutputFixture(t, e, func(c *ioPeerConn) error {
			defer close(exited)
			scriptCtx.Store(&c.ctx)
			var req wire.OutputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			if err := c.replyOutput(0, []byte("ab")); err != nil {
				return err
			}
			return c.hold(nil)
		})
		r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout, Follow: true})
		if err != nil {
			t.Fatalf("Output: %v", err)
		}
		buf := make([]byte, 1)
		if n, err := r.Read(buf); err != nil || n != 1 {
			t.Fatalf("Read = %d, %v", n, err)
		}
		if err := r.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		select {
		case <-exited:
		default:
			t.Error("Close returned before the call ended")
		}
		if ctx := scriptCtx.Load(); ctx == nil || (*ctx).Err() == nil {
			t.Error("the context of the call was not cancelled")
		}
		if err := r.Close(); err != nil {
			t.Errorf("second Close: %v", err)
		}
		if _, err := r.Read(buf); err == nil || errors.Is(err, io.EOF) {
			t.Errorf("Read after Close = %v, want an error", err)
		}
		if f.tm.manual.Waiters() != 0 {
			t.Errorf("the state timer is still armed after Close")
		}
	})
}

// TestOutputBackpressure checks that the reader takes frames from the
// supervisor only as fast as the caller reads, so the supervisor is not run
// ahead of the reads.
func TestOutputBackpressure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		var attempted, returned atomic.Int32
		f := ioNewOutputFixture(t, e, func(c *ioPeerConn) error {
			var req wire.OutputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			for i := range 4 {
				attempted.Add(1)
				if err := c.replyOutput(int64(i), []byte{'a' + byte(i)}); err != nil {
					return err
				}
				returned.Add(1)
			}
			return c.replyEnd()
		})
		r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout})
		if err != nil {
			t.Fatalf("Output: %v", err)
		}
		defer r.Close()
		buf := make([]byte, 1)
		for k := int32(1); k <= 3; k++ {
			if n, err := r.Read(buf); err != nil || n != 1 {
				t.Fatalf("Read %d = %d, %v", k, n, err)
			}
			ioEventually(t, "the next frame to be offered", func() bool { return attempted.Load() >= k+1 })
			for range 1000 {
				runtime.Gosched()
			}
			if got := returned.Load(); got > k {
				t.Fatalf("after %d reads %d frames were taken from the supervisor, want at most %d", k, got, k)
			}
		}
	})
}

// TestOutputAsksStateOnceAfterGrace checks that a following read with no
// frame yet asks the supervisor for the command state once after the longer
// of the start grace and exec timeout, and arms no timer otherwise.
func TestOutputAsksStateOnceAfterGrace(t *testing.T) {
	setup := func(t *testing.T, e engine, startGrace, execTimeout time.Duration, refreshErr error) (*ioOutputFixture, chan struct{}, chan struct{}) {
		tun := newFakeTunables()
		tun.StartGrace, tun.ExecTimeout = startGrace, execTimeout
		gate := make(chan struct{})
		f := ioNewOutputFixture(t, e, func(c *ioPeerConn) error {
			var req wire.OutputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			if err := c.hold(gate); err != nil {
				return err
			}
			if err := c.replyOutput(0, []byte("late")); err != nil {
				return err
			}
			return c.replyEnd()
		}, withTunables(tun))
		asked := make(chan struct{}, 8)
		f.tm.refresher.refreshFn = func(context.Context, sandboxRow, []commandRow) ([]commandRow, error) {
			asked <- struct{}{}
			return nil, refreshErr
		}
		return f, asked, gate
	}
	for _, tc := range []struct {
		name        string
		start, exec time.Duration
		want        time.Duration
	}{
		{"exec-timeout is larger", 10 * time.Second, 30 * time.Second, 30 * time.Second},
		{"start-grace is larger", 40 * time.Second, 5 * time.Second, 40 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f, asked, gate := setup(t, e, tc.start, tc.exec, errors.New("status unavailable"))
				r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout, Follow: true})
				if err != nil {
					t.Fatalf("Output: %v", err)
				}
				defer r.Close()
				manual := f.tm.manual
				if manual.Waiters() != 1 {
					t.Fatalf("armed timers = %d, want 1", manual.Waiters())
				}
				manual.Advance(tc.want - time.Nanosecond)
				if manual.Waiters() != 1 || len(f.tm.refresher.refreshCalls.all()) != 0 {
					t.Fatalf("the state was asked before the grace ended")
				}
				manual.Advance(time.Nanosecond)
				<-asked
				manual.Advance(time.Hour)
				close(gate)
				got, err := ioReadAll(t, r)
				if got != "late" || err != nil {
					t.Fatalf("read after a failed refresh = %q, %v; want late, nil", got, err)
				}
				calls := f.tm.refresher.refreshCalls.all()
				if len(calls) != 1 || calls[0].Sandbox.ID != "sbx-1" || len(calls[0].Running) != 1 || calls[0].Running[0].ID != "cmd-1" {
					t.Errorf("refresh calls = %+v, want one for sbx-1 and cmd-1", calls)
				}
			})
		})
	}

	t.Run("closed before the grace", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			f, _, _ := setup(t, e, 10*time.Second, 30*time.Second, nil)
			r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout, Follow: true})
			if err != nil {
				t.Fatalf("Output: %v", err)
			}
			if err := r.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if f.tm.manual.Waiters() != 0 {
				t.Error("the timer is still armed after Close")
			}
			f.tm.manual.Advance(time.Hour)
			if n := len(f.tm.refresher.refreshCalls.all()); n != 0 {
				t.Errorf("refresh called %d times after Close, want 0", n)
			}
		})
	})

	t.Run("no timer without follow or for a finished command", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			f, _, _ := setup(t, e, 10*time.Second, 30*time.Second, nil)
			r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout})
			if err != nil {
				t.Fatalf("Output: %v", err)
			}
			if n := f.tm.manual.Waiters(); n != 0 {
				t.Errorf("timers armed without Follow = %d, want 0", n)
			}
			_ = r.Close()
			f.finishCommand(t)
			r, err = f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout, Follow: true})
			if err != nil {
				t.Fatalf("Output: %v", err)
			}
			defer r.Close()
			if n := f.tm.manual.Waiters(); n != 0 {
				t.Errorf("timers armed for a finished command = %d, want 0", n)
			}
		})
	})
}

// TestOutputPeerAnswersEarly checks that the reader still returns the output
// of a supervisor that stopped reading the request before answering, and
// fails as runtime unavailable if the header cannot be written.
func TestOutputPeerAnswersEarly(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		exited := make(chan struct{})
		f := ioNewOutputFixture(t, e, func(c *ioPeerConn) error {
			defer close(exited)
			var req wire.OutputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			c.hangUp()
			if err := c.replyOutput(0, []byte("early")); err != nil {
				return err
			}
			return c.replyEnd()
		})
		r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout})
		if err != nil {
			t.Fatalf("Output: %v", err)
		}
		got, err := ioReadAll(t, r)
		if got != "early" || err != nil {
			t.Fatalf("read = %q, %v; want early, nil", got, err)
		}
		if err := r.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		<-exited
		f.peer.expectSendReturnedNil(t)
	})

	t.Run("the header cannot be written", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			f := ioNewOutputFixture(t, e, nil)
			var sendErr error
			sent := make(chan struct{})
			f.tm.m.caller = &fakeCaller{callFn: func(ctx context.Context, _ sandboxRow, c supervisorCall) error {
				sendErr = c.Send(ctx, ioFailingWriter{})
				close(sent)
				return sendErr
			}}
			r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout})
			if err != nil {
				t.Fatalf("Output: %v", err)
			}
			defer r.Close()
			<-sent
			if !errors.Is(sendErr, io.ErrClosedPipe) {
				t.Errorf("Send = %v, want the write error", sendErr)
			}
			if _, err := r.Read(make([]byte, 1)); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Errorf("Read = %v, want ErrRuntimeUnavailable", err)
			}
		})
	})
}

type ioFailingWriter struct{}

func (ioFailingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// TestOutputRejects checks that Output rejects an unknown stream, a negative
// offset, an unknown command, another tenant's command and a suspended
// sandbox with the matching error, without calling the supervisor.
func TestOutputRejects(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewOutputFixture(t, e, ioOutputChunks())
		other := enteredContext(t, "other")

		tests := []struct {
			name string
			ctx  context.Context
			id   string
			q    sandbox.OutputQuery
			want error
		}{
			{"unknown stream", f.ctx, "cmd-1", sandbox.OutputQuery{Stream: "stdin"}, sandbox.ErrInvalidRequest},
			{"no stream", f.ctx, "cmd-1", sandbox.OutputQuery{}, sandbox.ErrInvalidRequest},
			{"negative offset", f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout, Offset: -1}, sandbox.ErrInvalidRequest},
			{"bad query on a missing command", f.ctx, "cmd-none", sandbox.OutputQuery{Stream: "x"}, sandbox.ErrInvalidRequest},
			{"unknown command", f.ctx, "cmd-none", sandbox.OutputQuery{Stream: sandbox.Stdout}, sandbox.ErrCommandNotFound},
			{"other tenant", other, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout}, sandbox.ErrCommandNotFound},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				r, err := f.tm.m.Output(tc.ctx, tc.id, tc.q)
				if r != nil {
					_ = r.Close()
				}
				if !errors.Is(err, tc.want) {
					t.Errorf("Output = %v, want %v", err, tc.want)
				}
			})
		}
		if len(f.peer.subs) != 0 {
			t.Errorf("the supervisor was called %d times for rejected requests", len(f.peer.subs))
		}

		if err := f.tm.seeded(t).Model(&sandboxRow{}).Where("id = ?", "sbx-1").Update("state", rowStateSuspended).Error; err != nil {
			t.Fatalf("suspending the sandbox: %v", err)
		}
		if _, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout}); !errors.Is(err, sandbox.ErrStateConflict) {
			t.Errorf("Output on a suspended sandbox = %v, want ErrStateConflict", err)
		}
		if len(f.peer.subs) != 0 {
			t.Errorf("the supervisor was called for a suspended sandbox")
		}
	})
}

// ioOutputSampleBytes decodes a recorded answer: hexadecimal text, one frame per line.
func ioOutputSampleBytes(t *testing.T, path string) []byte {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := hex.DecodeString(strings.Join(strings.Fields(string(text)), ""))
	if err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return b
}

// TestOutputReplaysTailDroppedSample checks that the answer the supervisor recorded for a stream
// whose tail is gone reads to the end with the position at the total length.
func TestOutputReplaysTailDroppedSample(t *testing.T) {
	sample := ioOutputSampleBytes(t, filepath.Join("..", "supervisor", "testdata", "output-tail-dropped.hex"))
	forEachEngine(t, func(t *testing.T, e engine) {
		f := ioNewOutputFixture(t, e, func(c *ioPeerConn) error {
			var req wire.OutputRequest
			if err := c.readHeader(&req); err != nil {
				return err
			}
			r := bytes.NewReader(sample)
			for r.Len() > 0 {
				fr, err := wire.ReadFrame(r, wire.MaxDataPayload)
				if err != nil {
					return err
				}
				if err := c.reply(fr.Kind, fr.Payload); err != nil {
					return err
				}
			}
			return nil
		})
		r, err := f.tm.m.Output(f.ctx, "cmd-1", sandbox.OutputQuery{Stream: sandbox.Stdout})
		if err != nil {
			t.Fatalf("Output: %v", err)
		}
		defer r.Close()
		if got, err := ioReadAll(t, r); err != nil || got != "abc" {
			t.Fatalf("read = %q, %v; want \"abc\" and io.EOF", got, err)
		}
		if off := r.Offset(); off != 10 {
			t.Errorf("Offset after the end = %d, want 10", off)
		}
	})
}
