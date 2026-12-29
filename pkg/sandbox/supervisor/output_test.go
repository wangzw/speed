//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// outputBuf is a buffer a handler writes while the test reads it.
type outputBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *outputBuf) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *outputBuf) snapshot() []byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]byte(nil), o.b.Bytes()...)
}

type outputChunk struct {
	off  int64
	data []byte
}

// outputAnswer is the frames an output call wrote so far.
type outputAnswer struct {
	chunks []outputChunk
	ended  bool
}

func (a outputAnswer) bytes() []byte {
	var b []byte
	for _, c := range a.chunks {
		b = append(b, c.data...)
	}
	return b
}

func outputParse(t *testing.T, p []byte) outputAnswer {
	t.Helper()
	var a outputAnswer
	r := bytes.NewReader(p)
	for {
		f, err := wire.ReadFrame(r, wire.MaxDataPayload)
		if err != nil {
			return a
		}
		switch f.Kind {
		case wire.KindData:
			off, data, derr := wire.DecodeOutputChunk(f.Payload)
			if derr != nil {
				t.Fatalf("decode a data frame: %v", derr)
			}
			a.chunks = append(a.chunks, outputChunk{off, data})
		case wire.KindEnd:
			a.ended = true
		default:
			t.Fatalf("unexpected frame kind %q", f.Kind)
		}
	}
}

// outputRunning is an output call in progress.
type outputRunning struct {
	t      *testing.T
	out    *outputBuf
	stderr *outputBuf
	stdin  *io.PipeWriter
	done   chan int
}

func outputStart(t *testing.T, r *queryRecord, req wire.OutputRequest) *outputRunning {
	t.Helper()
	o := &outputRunning{t: t, out: &outputBuf{}}
	return o.start(context.Background(), r, req, o.out)
}

func (o *outputRunning) start(ctx context.Context, r *queryRecord, req wire.OutputRequest, stdout io.Writer) *outputRunning {
	t := o.t
	payload, err := wire.EncodeMessage(req)
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	o.stdin = pw
	o.stderr = &outputBuf{}
	o.done = make(chan int, 1)
	t.Cleanup(func() { _ = pw.Close() })
	go func() {
		for _, f := range []wire.Frame{{Kind: wire.KindHeader, Payload: payload}, {Kind: wire.KindEnd}} {
			if wire.WriteFrame(pw, f) != nil {
				return
			}
		}
	}()
	go func() {
		o.done <- outputHandler(ctx, invocation{Root: r.Root, CommandID: r.ID, Stdin: pr, Stdout: stdout, Stderr: o.stderr})
	}()
	return o
}

func (o *outputRunning) answer() outputAnswer { return outputParse(o.t, o.out.snapshot()) }

func (o *outputRunning) wait() int {
	o.t.Helper()
	select {
	case code := <-o.done:
		o.done <- code
		return code
	case <-time.After(coretest.Scale(15 * time.Second)):
		o.t.Fatal("the output call did not exit")
		return -1
	}
}

func (o *outputRunning) exited() bool {
	select {
	case code := <-o.done:
		o.done <- code
		return true
	default:
		return false
	}
}

func (o *outputRunning) hangup() { _ = o.stdin.Close() }

func outputWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(15 * time.Second))
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// outputReadAll runs a call that is expected to end by itself and returns its answer.
func outputReadAll(t *testing.T, r *queryRecord, req wire.OutputRequest) outputAnswer {
	t.Helper()
	o := outputStart(t, r, req)
	if code := o.wait(); code != 0 {
		t.Fatalf("exit = %d, stderr %q", code, o.stderr.snapshot())
	}
	a := o.answer()
	if !a.ended {
		t.Fatal("no end frame")
	}
	return a
}

func outputExists(r *queryRecord, stream string, offset int64) bool {
	_, err := os.Lstat(r.Path(stream, wire.SegmentName(offset)))
	return err == nil
}

func outputAppend(t *testing.T, r *queryRecord, stream string, offset int64, data string) {
	t.Helper()
	f, err := os.OpenFile(r.Path(stream, wire.SegmentName(offset)), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(data); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// outputLive makes the command look alive to the lost judgement: a claim and an accepting ctl.
func outputLive(t *testing.T, r *queryRecord) {
	t.Helper()
	r.Claim()
	queryListenCtl(t, r.Dir(), func(net.Conn) {})
}

// TestOutputReadsFromOffset checks that a read starts at the requested offset and deletes the
// sealed segments it has delivered or skipped but keeps the unsealed last one.
func TestOutputReadsFromOffset(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Segment(wire.StdoutDir, 0, []byte("aaaa"))
	r.Segment(wire.StdoutDir, 4, []byte("bbbb"))
	r.Segment(wire.StdoutDir, 8, []byte("cc"))
	a := outputReadAll(t, r, wire.OutputRequest{Stream: wire.StdoutDir, Offset: 4})
	if len(a.chunks) != 2 || a.chunks[0].off != 4 || string(a.chunks[0].data) != "bbbb" || a.chunks[1].off != 8 || string(a.chunks[1].data) != "cc" {
		t.Fatalf("chunks = %+v", a.chunks)
	}
	if outputExists(r, wire.StdoutDir, 0) || outputExists(r, wire.StdoutDir, 4) {
		t.Fatal("a sealed segment before the end of the read is still there")
	}
	if !outputExists(r, wire.StdoutDir, 8) {
		t.Fatal("the unsealed last segment was deleted")
	}
}

// TestOutputKeepsUnsealedSegment checks that reading a stream repeatedly returns the same bytes and
// never deletes the unsealed last segment while the command may still write to it.
func TestOutputKeepsUnsealedSegment(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Segment(wire.StdoutDir, 0, []byte("abc"))
	for range 2 {
		a := outputReadAll(t, r, wire.OutputRequest{Stream: wire.StdoutDir})
		if string(a.bytes()) != "abc" {
			t.Fatalf("read %q, want abc", a.bytes())
		}
		if !outputExists(r, wire.StdoutDir, 0) {
			t.Fatal("the unsealed segment was deleted")
		}
	}
}

// TestOutputDeletesSealedSegmentsOnly checks that a read splits a full segment into frames that
// stay within the payload limit and are contiguous in offset, deletes the sealed segment
// afterwards, and deletes the last segment only once the status marks the stream complete.
func TestOutputDeletesSealedSegmentsOnly(t *testing.T) {
	r := queryNewRecord(t, "c1")
	full := bytes.Repeat([]byte("0123456789abcdef"), wire.SegmentSize/16)
	r.Segment(wire.StdoutDir, 0, full)
	r.Segment(wire.StdoutDir, wire.SegmentSize, []byte("xy"))
	a := outputReadAll(t, r, wire.OutputRequest{Stream: wire.StdoutDir})
	if !bytes.Equal(a.bytes(), append(append([]byte(nil), full...), "xy"...)) {
		t.Fatalf("read %d bytes, want %d", len(a.bytes()), len(full)+2)
	}
	if len(a.chunks) < 2 {
		t.Fatalf("the full segment came in %d frames", len(a.chunks))
	}
	var next int64
	for _, c := range a.chunks {
		if c.off != next {
			t.Fatalf("frame offset %d, want %d", c.off, next)
		}
		if len(c.data)+8 > wire.MaxDataPayload {
			t.Fatalf("frame payload %d exceeds the limit", len(c.data)+8)
		}
		next += int64(len(c.data))
	}
	if outputExists(r, wire.StdoutDir, 0) {
		t.Fatal("the full segment was kept")
	}
	if !outputExists(r, wire.StdoutDir, wire.SegmentSize) {
		t.Fatal("the unsealed last segment was deleted")
	}

	r.Status(wire.Status{Reason: "exited", FinishedAt: outputFinished, StdoutLength: wire.SegmentSize + 2})
	outputReadAll(t, r, wire.OutputRequest{Stream: wire.StdoutDir, Offset: wire.SegmentSize + 2})
	if outputExists(r, wire.StdoutDir, wire.SegmentSize) {
		t.Fatal("the last segment survived the status")
	}
}

// TestOutputFollowsToStatusLength checks that a following read delivers bytes as they are appended
// and ends only when the command's status appears and the stream's recorded length has been
// delivered.
func TestOutputFollowsToStatusLength(t *testing.T) {
	r := queryNewRecord(t, "c1")
	outputLive(t, r)
	r.Segment(wire.StdoutDir, 0, []byte("abc"))
	o := outputStart(t, r, wire.OutputRequest{Stream: wire.StdoutDir, Follow: true})
	outputWaitFor(t, "the first bytes", func() bool { return string(o.answer().bytes()) == "abc" })
	outputAppend(t, r, wire.StdoutDir, 0, "def")
	outputWaitFor(t, "the appended bytes", func() bool { return string(o.answer().bytes()) == "abcdef" })
	if o.exited() {
		t.Fatal("the call ended before the status")
	}
	r.Status(wire.Status{Reason: "exited", FinishedAt: outputFinished, StdoutLength: 6})
	if code := o.wait(); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	a := o.answer()
	if !a.ended || len(a.chunks) != 2 || a.chunks[1].off != 3 {
		t.Fatalf("answer = %+v", a)
	}
	if outputExists(r, wire.StdoutDir, 0) {
		t.Fatal("the last segment survived the status")
	}
}

// TestOutputGapJumpsToLength checks that an answer whose stream lost its tail ends with an empty
// data frame at the total length of that stream, directly before the end frame.
func TestOutputGapJumpsToLength(t *testing.T) {
	encode := func(chunks []outputChunk) []byte {
		var b bytes.Buffer
		for _, c := range chunks {
			payload := wire.EncodeOutputChunk(c.off, c.data)
			if err := wire.WriteFrame(&b, wire.Frame{Kind: wire.KindData, Payload: payload}); err != nil {
				t.Fatal(err)
			}
		}
		if err := wire.WriteFrame(&b, wire.Frame{Kind: wire.KindEnd}); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	const stdoutLen, stderrLen = 10, 9
	cases := []struct {
		name   string
		stream string
		offset int64
		want   []outputChunk
	}{
		{"stdout from 0", wire.StdoutDir, 0, []outputChunk{{0, []byte("abc")}, {stdoutLen, nil}}},
		{"stdout from 5", wire.StdoutDir, 5, []outputChunk{{stdoutLen, nil}}},
		{"stdout from 10", wire.StdoutDir, 10, nil},
		{"stdout from 12", wire.StdoutDir, 12, nil},
		{"stderr from 0", wire.StderrDir, 0, []outputChunk{{0, []byte("wxyz")}, {stderrLen, nil}}},
		{"stderr from 6", wire.StderrDir, 6, []outputChunk{{stderrLen, nil}}},
		{"stderr from 9", wire.StderrDir, 9, nil},
	}
	for _, follow := range []bool{false, true} {
		for _, tc := range cases {
			r := queryNewRecord(t, "c1")
			r.Claim()
			r.Segment(wire.StdoutDir, 0, []byte("abc"))
			r.Segment(wire.StderrDir, 0, []byte("wxyz"))
			r.Status(wire.Status{Reason: "exited", FinishedAt: outputFinished, StdoutLength: stdoutLen, StderrLength: stderrLen})
			o := outputStart(t, r, wire.OutputRequest{Stream: tc.stream, Offset: tc.offset, Follow: follow})
			if code := o.wait(); code != 0 {
				t.Fatalf("%s, follow %v: exit = %d", tc.name, follow, code)
			}
			if got, want := o.out.snapshot(), encode(tc.want); !bytes.Equal(got, want) {
				t.Fatalf("%s, follow %v: answer = % x, want % x", tc.name, follow, got, want)
			}
		}
	}
}

// TestOutputStderrGapLeavesStdoutAlone checks that a stream that lost nothing gets no empty frame
// while the other stream of the same command did.
func TestOutputStderrGapLeavesStdoutAlone(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.Segment(wire.StdoutDir, 0, []byte("abc"))
	r.Segment(wire.StderrDir, 0, []byte("wxyz"))
	r.Status(wire.Status{Reason: "exited", FinishedAt: outputFinished, StdoutLength: 3, StderrLength: 9})
	a := outputReadAll(t, r, wire.OutputRequest{Stream: wire.StdoutDir})
	if len(a.chunks) != 1 || a.chunks[0].off != 0 || string(a.chunks[0].data) != "abc" {
		t.Fatalf("stdout chunks = %+v", a.chunks)
	}
	a = outputReadAll(t, r, wire.OutputRequest{Stream: wire.StderrDir})
	if len(a.chunks) != 2 || a.chunks[1].off != 9 || len(a.chunks[1].data) != 0 {
		t.Fatalf("stderr chunks = %+v", a.chunks)
	}
}

// TestOutputOffsetJumps checks that a read jumps forward when the next segment starts past the end
// of what it has delivered, both for an offset that is already deleted and while following when
// the segments in front are removed.
func TestOutputOffsetJumps(t *testing.T) {
	t.Run("oldest byte is after the offset", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Segment(wire.StdoutDir, 10, []byte("xyz"))
		a := outputReadAll(t, r, wire.OutputRequest{Stream: wire.StdoutDir})
		if len(a.chunks) != 1 || a.chunks[0].off != 10 || string(a.chunks[0].data) != "xyz" {
			t.Fatalf("chunks = %+v", a.chunks)
		}
	})
	t.Run("segments in front are removed while reading", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		outputLive(t, r)
		r.Segment(wire.StdoutDir, 0, []byte("abc"))
		o := outputStart(t, r, wire.OutputRequest{Stream: wire.StdoutDir, Follow: true})
		outputWaitFor(t, "the first bytes", func() bool { return string(o.answer().bytes()) == "abc" })
		r.Segment(wire.StdoutDir, 10, []byte("zz"))
		outputWaitFor(t, "the bytes after the jump", func() bool { return len(o.answer().chunks) == 2 })
		c := o.answer().chunks[1]
		if c.off != 10 || string(c.data) != "zz" {
			t.Fatalf("chunk = %+v", c)
		}
		if outputExists(r, wire.StdoutDir, 0) {
			t.Fatal("the delivered sealed segment is still there")
		}
	})
}

// outputCancelWriter cancels a context when the first frame arrives and reports success, as a
// caller that disconnects just after the frame was written.
type outputCancelWriter struct {
	out    *outputBuf
	cancel context.CancelFunc
	once   sync.Once
}

func (w *outputCancelWriter) Write(p []byte) (int, error) {
	n, err := w.out.Write(p)
	w.once.Do(w.cancel)
	return n, err
}

// TestOutputStopsOnStdinDisconnect checks that a read whose caller disconnects stops with a failure
// and no end frame, and neither deletes nor delivers segments afterwards, including between a
// sealed segment's last frame and its deletion.
func TestOutputStopsOnStdinDisconnect(t *testing.T) {
	t.Run("while following", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		outputLive(t, r)
		r.Segment(wire.StdoutDir, 0, []byte("aa"))
		r.Segment(wire.StdoutDir, 2, []byte("bb"))
		o := outputStart(t, r, wire.OutputRequest{Stream: wire.StdoutDir, Follow: true})
		outputWaitFor(t, "the bytes", func() bool { return string(o.answer().bytes()) == "aabb" })
		r.Segment(wire.StdoutDir, 4, []byte("cc"))
		r.Segment(wire.StdoutDir, 6, []byte("dd"))
		o.hangup()
		if code := o.wait(); code != 1 {
			t.Fatalf("exit = %d, want 1", code)
		}
		if o.answer().ended {
			t.Fatal("an end frame was written after the disconnect")
		}
		if !outputExists(r, wire.StdoutDir, 6) {
			t.Fatal("the last segment is gone")
		}
	})
	t.Run("between a sealed segment's last frame and its deletion", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		outputLive(t, r)
		r.Segment(wire.StdoutDir, 0, []byte("aa"))
		r.Segment(wire.StdoutDir, 2, []byte("bb"))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		o := &outputRunning{t: t, out: &outputBuf{}}
		o.start(ctx, r, wire.OutputRequest{Stream: wire.StdoutDir, Follow: true}, &outputCancelWriter{out: o.out, cancel: cancel})
		if code := o.wait(); code != 1 {
			t.Fatalf("exit = %d, want 1", code)
		}
		if o.answer().ended {
			t.Fatal("an end frame was written after the disconnect")
		}
		if !outputExists(r, wire.StdoutDir, 0) {
			t.Fatal("the sealed segment was deleted after the caller was gone")
		}
	})
}

// TestOutputSecondReaderWaits checks that a second reader of the same stream waits until the first
// reader has finished and then reads the bytes that are still there.
func TestOutputSecondReaderWaits(t *testing.T) {
	r := queryNewRecord(t, "c1")
	outputLive(t, r)
	r.Segment(wire.StdoutDir, 0, []byte("abc"))
	first := outputStart(t, r, wire.OutputRequest{Stream: wire.StdoutDir, Follow: true})
	outputWaitFor(t, "the first reader's bytes", func() bool { return string(first.answer().bytes()) == "abc" })

	second := outputStart(t, r, wire.OutputRequest{Stream: wire.StdoutDir})
	time.Sleep(coretest.Scale(300 * time.Millisecond))
	if second.exited() || len(second.out.snapshot()) != 0 {
		t.Fatalf("the second reader answered while the first was reading: %q", second.out.snapshot())
	}
	first.hangup()
	first.wait()
	if code := second.wait(); code != 0 {
		t.Fatalf("second exit = %d", code)
	}
	if a := second.answer(); !a.ended || string(a.bytes()) != "abc" {
		t.Fatalf("second answer = %+v", a)
	}
}

// TestOutputUnstartedCommand checks that reading a command that has not started returns nothing
// when not following, and waits without ending or writing a status when following, until the
// command appears and finishes.
func TestOutputUnstartedCommand(t *testing.T) {
	t.Run("no command directory without follow", func(t *testing.T) {
		r := &queryRecord{t: t, Root: t.TempDir(), ID: "c1"}
		a := outputReadAll(t, r, wire.OutputRequest{Stream: wire.StdoutDir})
		if len(a.chunks) != 0 {
			t.Fatalf("chunks = %+v", a.chunks)
		}
	})
	t.Run("no command directory with follow waits for it", func(t *testing.T) {
		root := t.TempDir()
		o := outputStart(t, &queryRecord{t: t, Root: root, ID: "c1"}, wire.OutputRequest{Stream: wire.StdoutDir, Follow: true})
		time.Sleep(coretest.Scale(150 * time.Millisecond))
		if o.exited() {
			t.Fatal("the call ended with no command directory")
		}
		r := queryNewRecordAt(t, root, "c1")
		r.Claim()
		r.Segment(wire.StdoutDir, 0, []byte("late"))
		r.Status(wire.Status{Reason: "exited", FinishedAt: outputFinished, StdoutLength: 4})
		if code := o.wait(); code != 0 {
			t.Fatalf("exit = %d", code)
		}
		if a := o.answer(); !a.ended || string(a.bytes()) != "late" {
			t.Fatalf("answer = %+v", a)
		}
	})
	t.Run("no claim only waits", func(t *testing.T) {
		r := queryNewRecord(t, "c1")
		r.Proc(lostGoneProc)
		o := outputStart(t, r, wire.OutputRequest{Stream: wire.StdoutDir, Follow: true})
		time.Sleep(coretest.Scale(2 * outputLivenessInterval))
		if o.exited() {
			t.Fatal("the call ended without a claim")
		}
		if lostStatusFileExists(r) {
			t.Fatal("a status was written for a command that never started")
		}
		o.hangup()
		o.wait()
	})
}

// TestOutputMonitorGoneWritesLost checks that a following read of a command whose supervisor is
// gone settles it as lost, delivers the bytes that remain, ends normally and deletes the last
// segment.
func TestOutputMonitorGoneWritesLost(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.Proc(lostGoneProc)
	r.Segment(wire.StdoutDir, 0, []byte("abc"))
	o := outputStart(t, r, wire.OutputRequest{Stream: wire.StdoutDir, Follow: true})
	if code := o.wait(); code != 0 {
		t.Fatalf("exit = %d, stderr %q", code, o.stderr.snapshot())
	}
	if a := o.answer(); !a.ended || string(a.bytes()) != "abc" {
		t.Fatalf("answer = %+v", a)
	}
	p, err := os.ReadFile(r.Path(wire.StatusFile))
	if err != nil {
		t.Fatal(err)
	}
	st, err := wire.DecodeStatus(p)
	if err != nil || st.Reason != lostReason || st.StdoutLength != 3 {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if outputExists(r, wire.StdoutDir, 0) {
		t.Fatal("the last segment survived the status")
	}
}

// TestOutputIgnoresHostileEntries checks that a read delivers only the genuine segment files of a
// stream and skips symbolic links, named pipes, directories and oddly named entries.
func TestOutputIgnoresHostileEntries(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Segment(wire.StdoutDir, 0, []byte("abc"))
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, r.Path(wire.StdoutDir, wire.SegmentName(3))); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(r.Path(wire.StdoutDir, wire.SegmentName(6)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.Path(wire.StdoutDir, wire.SegmentName(9)), 0o755); err != nil {
		t.Fatal(err)
	}
	r.write(filepath.Join(wire.StdoutDir, "0.bak"), []byte("junk"))
	r.write(filepath.Join(wire.StdoutDir, "junk"), []byte("junk"))
	a := outputReadAll(t, r, wire.OutputRequest{Stream: wire.StdoutDir})
	if string(a.bytes()) != "abc" {
		t.Fatalf("read %q, want abc", a.bytes())
	}
}

// outputFailingWriter fails every write, as a closed pipe does.
type outputFailingWriter struct{}

func (outputFailingWriter) Write([]byte) (int, error) { return 0, syscall.EPIPE }

// TestOutputStopsWhenPeerGone checks that when the output cannot be written to the caller the read
// fails, deletes no segment it did not deliver and does not name the record in its diagnostic.
func TestOutputStopsWhenPeerGone(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Segment(wire.StdoutDir, 0, []byte("aa"))
	r.Segment(wire.StdoutDir, 2, []byte("bb"))
	o := &outputRunning{t: t}
	o.start(context.Background(), r, wire.OutputRequest{Stream: wire.StdoutDir}, outputFailingWriter{})
	if code := o.wait(); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !outputExists(r, wire.StdoutDir, 0) || !outputExists(r, wire.StdoutDir, 2) {
		t.Fatal("a segment that was not written out was deleted")
	}
	if bytes.Contains(o.stderr.snapshot(), []byte(r.Root)) {
		t.Fatalf("diagnostic names the record: %q", o.stderr.snapshot())
	}
}

// TestOutputStreamsIndependent checks that reading stderr while stdout is being followed deletes
// nothing of either stream and does not disturb the follower.
func TestOutputStreamsIndependent(t *testing.T) {
	r := queryNewRecord(t, "c1")
	outputLive(t, r)
	r.Segment(wire.StdoutDir, 0, []byte("out"))
	r.Segment(wire.StderrDir, 0, []byte("err"))
	follower := outputStart(t, r, wire.OutputRequest{Stream: wire.StdoutDir, Follow: true})
	outputWaitFor(t, "stdout", func() bool { return string(follower.answer().bytes()) == "out" })
	a := outputReadAll(t, r, wire.OutputRequest{Stream: wire.StderrDir})
	if string(a.bytes()) != "err" {
		t.Fatalf("stderr read %q", a.bytes())
	}
	if !outputExists(r, wire.StdoutDir, 0) || !outputExists(r, wire.StderrDir, 0) {
		t.Fatal("an unsealed segment was deleted")
	}
	follower.hangup()
	follower.wait()
}

var outputFinished = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// outputSampleBytes decodes a recorded answer: hexadecimal text, one frame per line.
func outputSampleBytes(t *testing.T, path string) []byte {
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

// TestOutputMatchesTailDroppedSample checks that the answer for a stream whose tail is gone is
// byte for byte the recorded sample the manager side replays.
func TestOutputMatchesTailDroppedSample(t *testing.T) {
	r := queryNewRecord(t, "c1")
	r.Claim()
	r.Segment(wire.StdoutDir, 0, []byte("abc"))
	r.Status(wire.Status{Reason: "exited", FinishedAt: outputFinished, StdoutLength: 10})
	o := outputStart(t, r, wire.OutputRequest{Stream: wire.StdoutDir})
	if code := o.wait(); code != 0 {
		t.Fatalf("exit = %d, stderr %q", code, o.stderr.snapshot())
	}
	want := outputSampleBytes(t, filepath.Join("testdata", "output-tail-dropped.hex"))
	if got := o.out.snapshot(); !bytes.Equal(got, want) {
		t.Fatalf("answer = % x, want the sample % x", got, want)
	}
}
