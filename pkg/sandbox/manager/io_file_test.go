package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// ioFileCaller closes the request pipe with the error of Send, as the real
// call closes standard input when it aborts, and delegates to the peer.
type ioFileCaller struct{ peer *ioPeer }

func (c ioFileCaller) call(ctx context.Context, sb sandboxRow, sc supervisorCall) error {
	send := sc.Send
	sc.Send = func(ctx context.Context, w io.Writer) error {
		err := send(ctx, w)
		if err != nil {
			_ = w.(*io.PipeWriter).CloseWithError(err)
		}
		return err
	}
	return c.peer.call(ctx, sb, sc)
}

type ioFileEnv struct {
	m        *manager
	ctx      context.Context
	other    context.Context
	peer     *ioPeer
	logs     *bytes.Buffer
	database sandboxDatabase
	reader   *sdkmetric.ManualReader
}

// ioNewFileEnv builds a manager over a running sandbox "sbx-run" and a
// suspended one "sbx-sus" of the test tenant.
func ioNewFileEnv(t *testing.T, e engine, fileLimit int64, caller func(*ioPeer) supervisorCaller, script ioPeerScript) *ioFileEnv {
	t.Helper()
	database := openSandboxDatabase(t, e)
	tun := newFakeTunables()
	tun.FileLimit = fileLimit
	reader, meter := readerFor(t)
	m, err := newManager(deps{
		DB: database.DB(), Dialect: database.Dialect(), Runtime: &fakeRuntime{}, Tunables: tun, Meter: meter,
	})
	if err != nil {
		t.Fatalf("building the manager: %v", err)
	}
	logs := &bytes.Buffer{}
	m.logger = slog.New(slog.NewJSONHandler(logs, nil))
	for _, id := range []string{"sbx-run", "sbx-sus"} {
		row := tablesSandboxRow(t, id, tablesDeclaration())
		row.IdempotencyKey = nil
		if id == "sbx-sus" {
			row.State = rowStateSuspended
		}
		if err := tablesCreate(t, database, &row); err != nil {
			t.Fatalf("seeding sandbox %s: %v", id, err)
		}
	}
	peer := &ioPeer{script: script}
	if caller == nil {
		caller = func(p *ioPeer) supervisorCaller { return ioFileCaller{peer: p} }
	}
	m.caller = caller(peer)
	return &ioFileEnv{
		m: m, peer: peer, logs: logs, database: database, reader: reader,
		ctx:   database.enter(t, string(tablesTestTenant)),
		other: database.enter(t, "other"),
	}
}

func ioFileContent(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('a' + (i*7+i/251)%26)
	}
	return b
}

// ioPeerWriteFile reads a write-file request and answers code after the end
// frame.
func ioPeerWriteFile(code wire.Code) ioPeerScript {
	return func(c *ioPeerConn) error {
		var req wire.WriteFileRequest
		if err := c.readHeader(&req); err != nil {
			return err
		}
		for {
			f, err := c.read()
			if err != nil {
				return err
			}
			if f.Kind == wire.KindEnd {
				if err := c.replyHeader(wire.WriteFileResponse{Code: code}); err != nil {
					return err
				}
				return c.replyEnd()
			}
		}
	}
}

// ioPeerWriteFileEarly answers code right after the header and hangs up
// without reading the content.
func ioPeerWriteFileEarly(code wire.Code) ioPeerScript {
	return func(c *ioPeerConn) error {
		var req wire.WriteFileRequest
		if err := c.readHeader(&req); err != nil {
			return err
		}
		if err := c.replyHeader(wire.WriteFileResponse{Code: code}); err != nil {
			return err
		}
		if err := c.replyEnd(); err != nil {
			return err
		}
		c.hangUp()
		return nil
	}
}

// ioPeerWriteFileAfterContent reads the whole content, then answers code and
// hangs up before the end frame.
func ioPeerWriteFileAfterContent(code wire.Code) ioPeerScript {
	return func(c *ioPeerConn) error {
		var req wire.WriteFileRequest
		if err := c.readHeader(&req); err != nil {
			return err
		}
		for got := int64(0); got < req.Size; {
			f, err := c.read()
			if err != nil {
				return err
			}
			got += int64(len(f.Payload))
		}
		if err := c.replyHeader(wire.WriteFileResponse{Code: code}); err != nil {
			return err
		}
		if err := c.replyEnd(); err != nil {
			return err
		}
		c.hangUp()
		return nil
	}
}

// ioFileRequest splits what a write-file peer received.
func ioFileRequest(t *testing.T, peer *ioPeer) (req wire.WriteFileRequest, data []byte, kinds string) {
	t.Helper()
	frames, _ := peer.snapshot()
	for i, f := range frames {
		kinds += string(rune(f.Kind))
		switch f.Kind {
		case wire.KindHeader:
			if i != 0 {
				t.Errorf("frame %d is a second header", i)
			}
			if err := wire.DecodeMessage(f.Payload, &req); err != nil {
				t.Fatalf("decoding the request header: %v", err)
			}
		case wire.KindData:
			if len(f.Payload) > wire.MaxDataPayload {
				t.Errorf("data frame %d has %d bytes, over %d", i, len(f.Payload), wire.MaxDataPayload)
			}
			data = append(data, f.Payload...)
		}
	}
	return req, data, kinds
}

func ioFileSubs(peer *ioPeer) []string {
	peer.mu.Lock()
	defer peer.mu.Unlock()
	return append([]string(nil), peer.subs...)
}

// TestWriteFileFramesAndEnd checks that WriteFile sends a header carrying
// the path, size and limit, the content in frames no larger than the data
// limit, and an end frame, for both a large and an empty file.
func TestWriteFileFramesAndEnd(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, size := range []int{3*wire.MaxDataPayload + 100, 0} {
			env := ioNewFileEnv(t, e, 1<<20, nil, ioPeerWriteFile(wire.CodeOK))
			content := ioFileContent(size)
			if err := env.m.WriteFile(env.ctx, "sbx-run", "/work/out.bin", bytes.NewReader(content), int64(size), sandbox.WriteOptions{}); err != nil {
				t.Fatalf("size %d: WriteFile: %v", size, err)
			}
			req, data, kinds := ioFileRequest(t, env.peer)
			if req.Path != "/work/out.bin" || req.Size != int64(size) || req.Limit != 1<<20 {
				t.Errorf("size %d: header = %+v", size, req)
			}
			if !bytes.Equal(data, content) {
				t.Errorf("size %d: the peer received %d bytes that differ from the content", size, len(data))
			}
			wantKinds := "H" + strings.Repeat("D", (size+wire.MaxDataPayload-1)/wire.MaxDataPayload) + "E"
			if kinds != wantKinds {
				t.Errorf("size %d: request kinds = %q, want %q", size, kinds, wantKinds)
			}
			if subs := ioFileSubs(env.peer); len(subs) != 1 || subs[0] != "write-file" {
				t.Errorf("subcommands = %v", subs)
			}
		}
	})
}

// TestWriteFileSizeMismatch checks that WriteFile fails as an invalid
// request when the reader delivers fewer or more bytes than the declared
// size, and does not send the end frame.
func TestWriteFileSizeMismatch(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cases := []struct {
			name string
			have int
			size int64
		}{
			{"shorter", 5, 10},
			{"shorter by whole frames", wire.MaxDataPayload, 2*int64(wire.MaxDataPayload) + 1},
			{"longer", 10, 5},
			{"longer by a byte at a frame boundary", wire.MaxDataPayload + 1, int64(wire.MaxDataPayload)},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				env := ioNewFileEnv(t, e, 1<<20, nil, ioPeerWriteFile(wire.CodeOK))
				err := env.m.WriteFile(env.ctx, "sbx-run", "/f", bytes.NewReader(ioFileContent(c.have)), c.size, sandbox.WriteOptions{})
				if !errors.Is(err, sandbox.ErrInvalidRequest) {
					t.Fatalf("WriteFile = %v, want ErrInvalidRequest", err)
				}
				if _, _, kinds := ioFileRequest(t, env.peer); strings.Contains(kinds, "E") {
					t.Errorf("request kinds = %q, an end frame was written", kinds)
				}
			})
		}
	})
}

// ioCancelReader cancels the context on its first Read.
type ioCancelReader struct {
	cancel context.CancelFunc
	r      io.Reader
}

func (c *ioCancelReader) Read(p []byte) (int, error) {
	c.cancel()
	return c.r.Read(p)
}

// TestWriteFileReaderError checks that WriteFile returns the error of a
// failing reader, or the cancellation when the context ends, without sending
// the end frame.
func TestWriteFileReaderError(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("source fails", func(t *testing.T) {
			env := ioNewFileEnv(t, e, 1<<20, nil, ioPeerWriteFile(wire.CodeOK))
			boom := errors.New("source failed")
			r := io.MultiReader(bytes.NewReader(ioFileContent(100)), iotest.ErrReader(boom))
			err := env.m.WriteFile(env.ctx, "sbx-run", "/f", r, 200, sandbox.WriteOptions{})
			if !errors.Is(err, boom) {
				t.Fatalf("WriteFile = %v, want the error of the source", err)
			}
			if _, _, kinds := ioFileRequest(t, env.peer); strings.Contains(kinds, "E") {
				t.Errorf("request kinds = %q, an end frame was written", kinds)
			}
		})
		t.Run("context ends", func(t *testing.T) {
			env := ioNewFileEnv(t, e, 1<<20, nil, ioPeerWriteFile(wire.CodeOK))
			ctx, cancel := context.WithCancel(env.ctx)
			defer cancel()
			r := &ioCancelReader{cancel: cancel, r: bytes.NewReader(ioFileContent(3 * wire.MaxDataPayload))}
			err := env.m.WriteFile(ctx, "sbx-run", "/f", r, 3*int64(wire.MaxDataPayload), sandbox.WriteOptions{})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("WriteFile = %v, want an error wrapping context.Canceled", err)
			}
			if _, _, kinds := ioFileRequest(t, env.peer); strings.Contains(kinds, "E") {
				t.Errorf("request kinds = %q, an end frame was written", kinds)
			}
		})
	})
}

// TestWriteFileCodes checks that WriteFile maps each response code of the
// supervisor to its error, and treats a missing header, a missing end frame
// or a data frame as a malformed answer.
func TestWriteFileCodes(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		want := map[wire.Code]error{
			wire.CodeOK:              nil,
			wire.CodeNotFound:        sandbox.ErrFileNotFound,
			wire.CodeNotRegular:      sandbox.ErrRuntimeUnavailable,
			wire.CodeIsDirectory:     sandbox.ErrInvalidRequest,
			wire.CodePermission:      sandbox.ErrInvalidRequest,
			wire.CodeTooLarge:        sandbox.ErrInvalidRequest,
			wire.CodeMountTarget:     sandbox.ErrInvalidRequest,
			wire.CodeNotDirectory:    sandbox.ErrInvalidRequest,
			wire.CodeInvalid:         sandbox.ErrInvalidRequest,
			wire.CodeStaleGeneration: sandbox.ErrRuntimeUnavailable,
			wire.CodeFinished:        sandbox.ErrRuntimeUnavailable,
		}
		for code, sentinel := range want {
			t.Run(string(code), func(t *testing.T) {
				env := ioNewFileEnv(t, e, 1<<20, nil, ioPeerWriteFile(code))
				err := env.m.WriteFile(env.ctx, "sbx-run", "/f", strings.NewReader("hello"), 5, sandbox.WriteOptions{})
				if sentinel == nil && err != nil || sentinel != nil && !errors.Is(err, sentinel) {
					t.Fatalf("WriteFile = %v, want %v", err, sentinel)
				}
			})
		}

		t.Run("no response header", func(t *testing.T) {
			env := ioNewFileEnv(t, e, 1<<20, nil, func(c *ioPeerConn) error {
				for {
					f, err := c.read()
					if err != nil {
						return err
					}
					if f.Kind == wire.KindEnd {
						return nil
					}
				}
			})
			err := env.m.WriteFile(env.ctx, "sbx-run", "/f", strings.NewReader("hello"), 5, sandbox.WriteOptions{})
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("WriteFile = %v, want ErrRuntimeUnavailable", err)
			}
		})

		t.Run("header without an end frame", func(t *testing.T) {
			env := ioNewFileEnv(t, e, 1<<20, nil, func(c *ioPeerConn) error {
				for {
					f, err := c.read()
					if err != nil {
						return err
					}
					if f.Kind == wire.KindEnd {
						return c.replyHeader(wire.WriteFileResponse{Code: wire.CodeOK})
					}
				}
			})
			err := env.m.WriteFile(env.ctx, "sbx-run", "/f", strings.NewReader("hello"), 5, sandbox.WriteOptions{})
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("WriteFile = %v, want ErrRuntimeUnavailable", err)
			}
		})

		t.Run("a data frame answers", func(t *testing.T) {
			env := ioNewFileEnv(t, e, 1<<20, nil, func(c *ioPeerConn) error {
				if _, err := c.read(); err != nil {
					return err
				}
				return c.replyOutput(0, []byte("x"))
			})
			err := env.m.WriteFile(env.ctx, "sbx-run", "/f", strings.NewReader("hello"), 5, sandbox.WriteOptions{})
			if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("WriteFile = %v, want ErrRuntimeUnavailable", err)
			}
			ioExpectMalformedWarn(t, env.logs)
		})
	})
}

func ioExpectMalformedWarn(t *testing.T, logs *bytes.Buffer) {
	t.Helper()
	var rec map[string]any
	if err := json.NewDecoder(logs).Decode(&rec); err != nil {
		t.Fatalf("no log record: %v", err)
	}
	if rec["level"] != "WARN" || rec["cause"] != "malformed" || rec["sandbox_id"] != "sbx-run" {
		t.Errorf("log record = %v, want a malformed warning of sbx-run", rec)
	}
	if _, leaked := rec["path"]; leaked {
		t.Errorf("log record carries the path: %v", rec)
	}
}

// TestWriteFilePeerAnswersEarly checks that WriteFile reports the
// supervisor's answer, not the broken pipe, when the supervisor replies and
// hangs up before or after it has read the content.
func TestWriteFilePeerAnswersEarly(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		want := map[wire.Code]error{
			wire.CodeNotFound:    sandbox.ErrFileNotFound,
			wire.CodeIsDirectory: sandbox.ErrInvalidRequest,
			wire.CodePermission:  sandbox.ErrInvalidRequest,
			wire.CodeTooLarge:    sandbox.ErrInvalidRequest,
			wire.CodeMountTarget: sandbox.ErrInvalidRequest,
			wire.CodeInvalid:     sandbox.ErrInvalidRequest,
			wire.CodeOK:          sandbox.ErrRuntimeUnavailable,
		}
		content := ioFileContent(4 * wire.MaxDataPayload)
		scripts := []struct {
			name   string
			script func(wire.Code) ioPeerScript
		}{
			{"before the content", ioPeerWriteFileEarly},
			{"after the content", ioPeerWriteFileAfterContent},
		}
		for _, sc := range scripts {
			for code, sentinel := range want {
				t.Run(sc.name+"/"+string(code), func(t *testing.T) {
					env := ioNewFileEnv(t, e, 1<<20, nil, sc.script(code))
					err := env.m.WriteFile(env.ctx, "sbx-run", "/f", bytes.NewReader(content), int64(len(content)), sandbox.WriteOptions{})
					if !errors.Is(err, sentinel) {
						t.Fatalf("WriteFile = %v, want %v", err, sentinel)
					}
					if errors.Is(err, io.ErrClosedPipe) {
						t.Errorf("WriteFile = %v, the write error leaked", err)
					}
					env.peer.expectSendReturnedNil(t)
				})
			}
		}
	})
}

// ioFileReinvoke makes the first attempt swallow the header and the first
// data frame and then fail, and calls Send a second time.
type ioFileReinvoke struct {
	t      *testing.T
	second [][]byte
}

func (c *ioFileReinvoke) call(ctx context.Context, _ sandboxRow, sc supervisorCall) error {
	pr, pw := io.Pipe()
	swallowed := make(chan []wire.Frame, 1)
	go func() {
		var got []wire.Frame
		for range 2 {
			f, err := wire.ReadFrame(pr, wire.MaxDataPayload)
			if err != nil {
				break
			}
			got = append(got, f)
		}
		_ = pr.CloseWithError(io.ErrClosedPipe)
		swallowed <- got
	}()
	if err := sc.Send(ctx, pw); err != nil {
		c.t.Errorf("the first attempt: Send = %v, want nil after the peer hung up", err)
	}
	if got := <-swallowed; len(got) != 2 {
		c.t.Errorf("the first attempt delivered %d frames, want header and one data frame", len(got))
	}

	pr2, pw2 := io.Pipe()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for {
			f, err := wire.ReadFrame(pr2, wire.MaxDataPayload)
			if err != nil {
				return
			}
			c.second = append(c.second, []byte{byte(f.Kind)})
		}
	}()
	err := sc.Send(ctx, pw2)
	_ = pw2.Close()
	<-drained
	return err
}

// TestWriteFileReinvokedAfterConsumingContentFails checks that when the call
// is attempted again after the first attempt has consumed the content,
// WriteFile fails as runtime unavailable and sends no end frame.
func TestWriteFileReinvokedAfterConsumingContentFails(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		re := &ioFileReinvoke{t: t}
		env := ioNewFileEnv(t, e, 1<<20, func(*ioPeer) supervisorCaller { return re }, nil)
		content := ioFileContent(3 * wire.MaxDataPayload)
		err := env.m.WriteFile(env.ctx, "sbx-run", "/f", bytes.NewReader(content), int64(len(content)), sandbox.WriteOptions{})
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("WriteFile = %v, want ErrRuntimeUnavailable", err)
		}
		if len(re.second) != 0 {
			t.Errorf("the second attempt wrote %d frames, want none, in particular no end frame", len(re.second))
		}
	})
}

// ioFileHeaderFailsOnce fails the header write of the first attempt, then
// runs the peer.
type ioFileHeaderFailsOnce struct{ peer *ioPeer }

func (c ioFileHeaderFailsOnce) call(ctx context.Context, sb sandboxRow, sc supervisorCall) error {
	pr, pw := io.Pipe()
	_ = pr.CloseWithError(io.ErrClosedPipe)
	if err := sc.Send(ctx, pw); err == nil {
		return errors.New("Send hid a failed header write")
	}
	return ioFileCaller(c).call(ctx, sb, sc)
}

// TestWriteFileReinvokedAfterFailedHeaderSucceeds checks that a second
// attempt after the first failed to write the header delivers the whole
// file.
func TestWriteFileReinvokedAfterFailedHeaderSucceeds(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 1<<20, func(p *ioPeer) supervisorCaller { return ioFileHeaderFailsOnce{peer: p} },
			ioPeerWriteFile(wire.CodeOK))
		content := ioFileContent(1000)
		if err := env.m.WriteFile(env.ctx, "sbx-run", "/f", bytes.NewReader(content), 1000, sandbox.WriteOptions{}); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if _, data, kinds := ioFileRequest(t, env.peer); !bytes.Equal(data, content) || kinds != "HDE" {
			t.Errorf("the retry delivered %d bytes in %q", len(data), kinds)
		}
	})
}

// ioFileHeaderSwallowedOnce makes the first attempt take the header and then
// fail, as a backend that reports no supervisor after reading it, and runs
// the peer on the second.
type ioFileHeaderSwallowedOnce struct {
	t    *testing.T
	peer *ioPeer
}

func (c ioFileHeaderSwallowedOnce) call(ctx context.Context, sb sandboxRow, sc supervisorCall) error {
	pr, pw := io.Pipe()
	attempt, endAttempt := context.WithCancel(ctx)
	sent := make(chan error, 1)
	go func() { sent <- sc.Send(attempt, pw) }()
	if _, err := wire.ReadFrame(pr, wire.MaxDataPayload); err != nil {
		c.t.Errorf("reading the header: %v", err)
	}
	_ = pr.CloseWithError(io.ErrClosedPipe)
	endAttempt()
	if err := <-sent; err != nil {
		c.t.Errorf("the first attempt: Send = %v, want nil after the peer hung up", err)
	}
	return ioFileCaller{peer: c.peer}.call(ctx, sb, sc)
}

// TestWriteFileEmptyRetriedAfterSwallowedHeader checks that an empty file is
// delivered in full by the second attempt when the first took only the
// header and failed.
func TestWriteFileEmptyRetriedAfterSwallowedHeader(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 1<<20, func(p *ioPeer) supervisorCaller { return ioFileHeaderSwallowedOnce{t: t, peer: p} },
			ioPeerWriteFile(wire.CodeOK))
		if err := env.m.WriteFile(env.ctx, "sbx-run", "/f", bytes.NewReader(nil), 0, sandbox.WriteOptions{}); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		if req, data, kinds := ioFileRequest(t, env.peer); req.Size != 0 || len(data) != 0 || kinds != "HE" {
			t.Errorf("the retry delivered %+v with %d bytes in %q, want size 0 in %q", req, len(data), kinds, "HE")
		}
	})
}

func ioRejectCases(env *ioFileEnv, call func(ctx context.Context, id string) error) []struct {
	name string
	got  error
	want error
} {
	return []struct {
		name string
		got  error
		want error
	}{
		{"missing sandbox", call(env.ctx, "sbx-none"), sandbox.ErrSandboxNotFound},
		{"suspended sandbox", call(env.ctx, "sbx-sus"), sandbox.ErrStateConflict},
		{"other tenant", call(env.other, "sbx-run"), sandbox.ErrSandboxNotFound},
	}
}

// ioOversizePaths returns paths whose encoded request header is over
// wire.MaxHeaderPayload: one by its byte count, one only after JSON escapes
// each of its bytes into several.
func ioOversizePaths() []struct{ name, path string } {
	return []struct{ name, path string }{
		{"path over the header capacity", "/" + strings.Repeat("a", wire.MaxHeaderPayload)},
		{"path that escapes past the header capacity", "/" + strings.Repeat("<", wire.MaxHeaderPayload/2)},
	}
}

// TestWriteFileRejects checks that WriteFile rejects a bad path or size as
// invalid and a missing, suspended or other tenant's sandbox with the
// matching error, without calling the supervisor.
func TestWriteFileRejects(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 100, nil, ioPeerWriteFile(wire.CodeOK))
		invalid := []struct {
			name string
			path string
			size int64
		}{
			{"relative path", "rel/file", 1},
			{"empty path", "", 1},
			{"path with NUL", "/a\x00b", 1},
			{"negative size", "/f", -1},
			{"size over the limit", "/f", 101},
		}
		for _, c := range invalid {
			err := env.m.WriteFile(env.ctx, "sbx-run", c.path, strings.NewReader("x"), c.size, sandbox.WriteOptions{})
			if !errors.Is(err, sandbox.ErrInvalidRequest) {
				t.Errorf("%s: WriteFile = %v, want ErrInvalidRequest", c.name, err)
			}
		}
		for _, c := range ioOversizePaths() {
			for _, id := range []string{"sbx-run", "sbx-none"} {
				err := env.m.WriteFile(env.ctx, id, c.path, strings.NewReader("x"), 1, sandbox.WriteOptions{})
				if !errors.Is(err, sandbox.ErrInvalidRequest) {
					t.Errorf("%s on %s: WriteFile = %v, want ErrInvalidRequest", c.name, id, err)
				}
			}
		}
		for _, c := range ioRejectCases(env, func(ctx context.Context, id string) error {
			return env.m.WriteFile(ctx, id, "/f", strings.NewReader("x"), 1, sandbox.WriteOptions{})
		}) {
			if !errors.Is(c.got, c.want) {
				t.Errorf("%s: WriteFile = %v, want %v", c.name, c.got, c.want)
			}
		}
		if subs := ioFileSubs(env.peer); len(subs) != 0 {
			t.Errorf("rejected requests called the supervisor: %v", subs)
		}
	})
}

// TestWriteFileNilReader checks that WriteFile with a nil reader fails as an
// invalid request before it looks the sandbox up or calls the supervisor.
func TestWriteFileNilReader(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 100, nil, ioPeerWriteFile(wire.CodeOK))
		for _, id := range []string{"sbx-none", "sbx-run"} {
			for _, size := range []int64{0, 5} {
				err := env.m.WriteFile(env.ctx, id, "/f", nil, size, sandbox.WriteOptions{})
				if !errors.Is(err, sandbox.ErrInvalidRequest) {
					t.Errorf("sandbox %s, size %d: WriteFile = %v, want ErrInvalidRequest before any lookup", id, size, err)
				}
			}
		}
		if subs := ioFileSubs(env.peer); len(subs) != 0 {
			t.Errorf("a nil reader called the supervisor: %v", subs)
		}
	})
}

// ioPeerReadFile reads a read-file request and answers with code, size and
// the data in frames of chunk bytes. It ends the response unless hold is
// set, in which case it blocks until the call is cancelled and reports that
// on cancelled.
func ioPeerReadFile(code wire.Code, size int64, data []byte, chunk int, hold bool, cancelled chan<- struct{}) ioPeerScript {
	return func(c *ioPeerConn) error {
		if hold {
			defer func() {
				if c.ctx.Err() != nil {
					close(cancelled)
				}
			}()
		}
		var req wire.ReadFileRequest
		if err := c.readHeader(&req); err != nil {
			return err
		}
		if _, err := c.read(); err != nil {
			return err
		}
		if err := c.replyHeader(wire.ReadFileResponse{Code: code, Size: size}); err != nil {
			return err
		}
		for len(data) > 0 {
			n := min(chunk, len(data))
			if err := c.reply(wire.KindData, data[:n]); err != nil {
				return err
			}
			data = data[n:]
		}
		if hold {
			<-c.ctx.Done()
			return c.ctx.Err()
		}
		return c.replyEnd()
	}
}

// TestReadFileStreamsBytes checks that ReadFile sends a read request for the
// path and streams the supervisor's data frames to the reader unchanged.
func TestReadFileStreamsBytes(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		content := ioFileContent(3*wire.MaxDataPayload + 17)
		env := ioNewFileEnv(t, e, 1<<20, nil, ioPeerReadFile(wire.CodeOK, int64(len(content)), content, wire.MaxDataPayload, false, nil))
		rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/work/in.bin")
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		got, err := io.ReadAll(rc)
		if err != nil {
			t.Fatalf("reading: %v", err)
		}
		if !bytes.Equal(got, content) {
			t.Errorf("read %d bytes that differ from the %d the supervisor sent", len(got), len(content))
		}
		if err := rc.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		frames, _ := env.peer.snapshot()
		var req wire.ReadFileRequest
		if len(frames) != 2 || frames[1].Kind != wire.KindEnd || wire.DecodeMessage(frames[0].Payload, &req) != nil {
			t.Fatalf("request frames = %+v", frames)
		}
		if req.Path != "/work/in.bin" || req.Limit != 1<<20 {
			t.Errorf("request header = %+v", req)
		}
	})
}

// TestReadFileFirstFrameErrors checks that ReadFile maps an error code in
// the first reply to its error and fails an oversized file or a malformed
// first frame without a reader, and a second header fails the read.
func TestReadFileFirstFrameErrors(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		want := map[wire.Code]error{
			wire.CodeNotFound:    sandbox.ErrFileNotFound,
			wire.CodeNotRegular:  sandbox.ErrInvalidRequest,
			wire.CodeIsDirectory: sandbox.ErrInvalidRequest,
			wire.CodePermission:  sandbox.ErrInvalidRequest,
			wire.CodeTooLarge:    sandbox.ErrInvalidRequest,
			wire.CodeInvalid:     sandbox.ErrInvalidRequest,
			wire.CodeMountTarget: sandbox.ErrRuntimeUnavailable,
		}
		for code, sentinel := range want {
			t.Run(string(code), func(t *testing.T) {
				env := ioNewFileEnv(t, e, 1<<20, nil, ioPeerReadFile(code, 0, nil, 1, false, nil))
				rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/f")
				if rc != nil || !errors.Is(err, sentinel) {
					t.Fatalf("ReadFile = %v, %v, want no reader and %v", rc, err, sentinel)
				}
			})
		}

		t.Run("size over the limit", func(t *testing.T) {
			env := ioNewFileEnv(t, e, 100, nil, ioPeerReadFile(wire.CodeOK, 101, nil, 1, false, nil))
			rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/f")
			if rc != nil || !errors.Is(err, sandbox.ErrInvalidRequest) {
				t.Fatalf("ReadFile = %v, %v, want no reader and ErrInvalidRequest", rc, err)
			}
		})

		t.Run("no response", func(t *testing.T) {
			env := ioNewFileEnv(t, e, 1<<20, nil, func(*ioPeerConn) error { return nil })
			rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/f")
			if rc != nil || !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("ReadFile = %v, %v, want no reader and ErrRuntimeUnavailable", rc, err)
			}
		})

		t.Run("end frame first", func(t *testing.T) {
			env := ioNewFileEnv(t, e, 1<<20, nil, func(c *ioPeerConn) error { return c.replyEnd() })
			rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/f")
			if rc != nil || !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("ReadFile = %v, %v, want no reader and ErrRuntimeUnavailable", rc, err)
			}
			ioExpectMalformedWarn(t, env.logs)
		})

		t.Run("first frame is not a header", func(t *testing.T) {
			env := ioNewFileEnv(t, e, 1<<20, nil, func(c *ioPeerConn) error { return c.reply(wire.KindData, []byte("x")) })
			rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/f")
			if rc != nil || !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("ReadFile = %v, %v, want no reader and ErrRuntimeUnavailable", rc, err)
			}
			ioExpectMalformedWarn(t, env.logs)
		})

		t.Run("header twice", func(t *testing.T) {
			env := ioNewFileEnv(t, e, 1<<20, nil, func(c *ioPeerConn) error {
				for range 2 {
					if err := c.replyHeader(wire.ReadFileResponse{Code: wire.CodeOK, Size: 1}); err != nil {
						return err
					}
				}
				return c.replyEnd()
			})
			rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/f")
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			defer rc.Close()
			if _, err := io.ReadAll(rc); !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Fatalf("Read = %v, want ErrRuntimeUnavailable", err)
			}
			ioExpectMalformedWarn(t, env.logs)
		})
	})
}

// TestReadFilePeerAnswersEarly checks that ReadFile reports the supervisor's
// answer, not the broken pipe, when the supervisor replies and hangs up
// before it has read the request to the end.
func TestReadFilePeerAnswersEarly(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		early := func(code wire.Code, data []byte) ioPeerScript {
			return func(c *ioPeerConn) error {
				var req wire.ReadFileRequest
				if err := c.readHeader(&req); err != nil {
					return err
				}
				c.hangUp()
				if err := c.replyHeader(wire.ReadFileResponse{Code: code, Size: int64(len(data))}); err != nil {
					return err
				}
				if len(data) > 0 {
					if err := c.reply(wire.KindData, data); err != nil {
						return err
					}
				}
				return c.replyEnd()
			}
		}
		want := map[wire.Code]error{
			wire.CodeNotFound:    sandbox.ErrFileNotFound,
			wire.CodeNotRegular:  sandbox.ErrInvalidRequest,
			wire.CodeIsDirectory: sandbox.ErrInvalidRequest,
			wire.CodePermission:  sandbox.ErrInvalidRequest,
			wire.CodeTooLarge:    sandbox.ErrInvalidRequest,
			wire.CodeInvalid:     sandbox.ErrInvalidRequest,
		}
		for code, sentinel := range want {
			t.Run(string(code), func(t *testing.T) {
				env := ioNewFileEnv(t, e, 1<<20, nil, early(code, nil))
				rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/f")
				if rc != nil || !errors.Is(err, sentinel) || errors.Is(err, io.ErrClosedPipe) {
					t.Fatalf("ReadFile = %v, %v, want no reader and %v", rc, err, sentinel)
				}
				env.peer.expectSendReturnedNil(t)
			})
		}
		t.Run("ok", func(t *testing.T) {
			env := ioNewFileEnv(t, e, 1<<20, nil, early(wire.CodeOK, []byte("early bytes")))
			rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/f")
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			got, err := io.ReadAll(rc)
			if err != nil || string(got) != "early bytes" {
				t.Fatalf("read %q, %v", got, err)
			}
			_ = rc.Close()
			env.peer.expectSendReturnedNil(t)
		})
	})
}

// TestReadFileLimitOnActualBytes checks that ReadFile enforces the size
// limit on the bytes actually received, not on the size the supervisor
// announced, and cancels the call.
func TestReadFileLimitOnActualBytes(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cancelled := make(chan struct{})
		content := ioFileContent(150)
		env := ioNewFileEnv(t, e, 100, nil, ioPeerReadFile(wire.CodeOK, 50, content, 50, true, cancelled))
		rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/f")
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		defer rc.Close()
		got, err := io.ReadAll(rc)
		if !errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Fatalf("Read = %v, want ErrInvalidRequest", err)
		}
		if len(got) > 100 {
			t.Errorf("read %d bytes, over the limit 100", len(got))
		}
		select {
		case <-cancelled:
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatal("the call was not cancelled")
		}
		if _, err := rc.Read(make([]byte, 1)); !errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Errorf("Read after the failure = %v, want the same error", err)
		}
	})
}

// TestReadFileTruncated checks that a reader whose reply ends before the
// announced size delivers the bytes that arrived and then fails as runtime
// unavailable.
func TestReadFileTruncated(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 1<<20, nil, func(c *ioPeerConn) error {
			if err := c.replyHeader(wire.ReadFileResponse{Code: wire.CodeOK, Size: 10}); err != nil {
				return err
			}
			return c.reply(wire.KindData, []byte("abcd"))
		})
		rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/f")
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		defer rc.Close()
		got, err := io.ReadAll(rc)
		if string(got) != "abcd" || !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
			t.Fatalf("read %q, %v, want the delivered bytes and ErrRuntimeUnavailable", got, err)
		}
	})
}

// TestReadFileClose checks that closing the reader of ReadFile cancels the
// call, that closing again is harmless, and that reading after Close fails.
func TestReadFileClose(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cancelled := make(chan struct{})
		env := ioNewFileEnv(t, e, 1<<20, nil, ioPeerReadFile(wire.CodeOK, 1, []byte("x"), 1, true, cancelled))
		rc, err := env.m.ReadFile(env.ctx, "sbx-run", "/f")
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		if err := rc.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		select {
		case <-cancelled:
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatal("Close returned before the call saw its cancellation")
		}
		if err := rc.Close(); err != nil {
			t.Errorf("second Close: %v", err)
		}
		if _, err := rc.Read(make([]byte, 1)); err == nil {
			t.Error("Read after Close succeeded")
		}
	})
}

// TestReadFileRejects checks that ReadFile rejects a bad path as invalid,
// and a missing, suspended or other tenant's sandbox with the matching
// error, all without calling the supervisor.
func TestReadFileRejects(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 1<<20, nil, ioPeerReadFile(wire.CodeOK, 0, nil, 1, false, nil))
		for _, p := range []string{"rel/file", "", "/a\x00b"} {
			if rc, err := env.m.ReadFile(env.ctx, "sbx-run", p); rc != nil || !errors.Is(err, sandbox.ErrInvalidRequest) {
				t.Errorf("ReadFile(%q) = %v, %v, want ErrInvalidRequest", p, rc, err)
			}
		}
		for _, c := range ioOversizePaths() {
			for _, id := range []string{"sbx-run", "sbx-none"} {
				if rc, err := env.m.ReadFile(env.ctx, id, c.path); rc != nil || !errors.Is(err, sandbox.ErrInvalidRequest) {
					t.Errorf("%s on %s: ReadFile = %v, %v, want ErrInvalidRequest", c.name, id, rc, err)
				}
			}
		}
		for _, c := range ioRejectCases(env, func(ctx context.Context, id string) error {
			rc, err := env.m.ReadFile(ctx, id, "/f")
			if rc != nil {
				_ = rc.Close()
			}
			return err
		}) {
			if !errors.Is(c.got, c.want) {
				t.Errorf("%s: ReadFile = %v, want %v", c.name, c.got, c.want)
			}
		}
		if subs := ioFileSubs(env.peer); len(subs) != 0 {
			t.Errorf("rejected requests called the supervisor: %v", subs)
		}
	})
}

// TestWriteFileModeAndParents checks that the options reach the request
// header, and that no options leave the header as it was before they existed.
func TestWriteFileModeAndParents(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cases := []struct {
			name string
			opts sandbox.WriteOptions
		}{
			{"mode and parents", sandbox.WriteOptions{Mode: 0o600, Parents: true}},
			{"widest mode without parents", sandbox.WriteOptions{Mode: 0o777}},
			{"parents only", sandbox.WriteOptions{Parents: true}},
			{"zero options", sandbox.WriteOptions{}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				env := ioNewFileEnv(t, e, 1<<20, nil, ioPeerWriteFile(wire.CodeOK))
				if err := env.m.WriteFile(env.ctx, "sbx-run", "/a/b", strings.NewReader("hello"), 5, c.opts); err != nil {
					t.Fatalf("WriteFile: %v", err)
				}
				req, _, _ := ioFileRequest(t, env.peer)
				if req.Mode != uint32(c.opts.Mode) || req.Parents != c.opts.Parents {
					t.Errorf("header mode %#o, parents %v, want %#o, %v", req.Mode, req.Parents, uint32(c.opts.Mode), c.opts.Parents)
				}
				if c.opts != (sandbox.WriteOptions{}) {
					return
				}
				want, err := wire.EncodeMessage(wire.WriteFileRequest{Path: "/a/b", Size: 5, Limit: 1 << 20})
				if err != nil {
					t.Fatalf("encoding the request: %v", err)
				}
				frames, _ := env.peer.snapshot()
				if len(frames) == 0 {
					t.Fatal("the peer received no frame")
				}
				if !bytes.Equal(frames[0].Payload, want) {
					t.Errorf("zero options changed the header bytes: %q, want %q", frames[0].Payload, want)
				}
			})
		}
	})
}

// TestWriteFileModeOutsidePermissionBits checks that a mode with any bit
// beyond the permission bits is invalid whatever the sandbox's state, and
// that the supervisor is not called.
func TestWriteFileModeOutsidePermissionBits(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 100, nil, ioPeerWriteFile(wire.CodeOK))
		modes := []struct {
			name string
			mode fs.FileMode
		}{
			{"directory", fs.ModeDir | 0o644},
			{"setuid", fs.ModeSetuid | 0o755},
			{"sticky", fs.ModeSticky | 0o700},
			{"symlink", fs.ModeSymlink},
		}
		for _, c := range modes {
			for _, id := range []string{"sbx-run", "sbx-sus", "sbx-none"} {
				err := env.m.WriteFile(env.ctx, id, "/f", strings.NewReader("x"), 1, sandbox.WriteOptions{Mode: c.mode, Parents: true})
				if !errors.Is(err, sandbox.ErrInvalidRequest) {
					t.Errorf("%s on %s: WriteFile = %v, want ErrInvalidRequest", c.name, id, err)
				}
			}
		}
		if subs := ioFileSubs(env.peer); len(subs) != 0 {
			t.Errorf("rejected modes called the supervisor: %v", subs)
		}
	})
}

// ioFileCallInfo is what ioFileCalls keeps of a supervisorCall.
type ioFileCallInfo struct {
	sub       string
	commandID string
	streaming bool
}

// ioFileCalls records each supervisorCall and delegates to the peer.
type ioFileCalls struct {
	peer  *ioPeer
	calls []ioFileCallInfo
}

func (c *ioFileCalls) call(ctx context.Context, sb sandboxRow, sc supervisorCall) error {
	c.calls = append(c.calls, ioFileCallInfo{sub: sc.Sub, commandID: sc.CommandID, streaming: sc.Streaming})
	return ioFileCaller{peer: c.peer}.call(ctx, sb, sc)
}

// ioPeerRemoveFile reads a remove-file request, header and end frame, then
// runs reply.
func ioPeerRemoveFile(reply func(c *ioPeerConn) error) ioPeerScript {
	return func(c *ioPeerConn) error {
		var req wire.RemoveFileRequest
		if err := c.readHeader(&req); err != nil {
			return err
		}
		f, err := c.read()
		if err != nil {
			return err
		}
		if f.Kind != wire.KindEnd {
			return errors.New("io peer: the remove-file request has a frame after the header that is not the end")
		}
		return reply(c)
	}
}

// ioRemoveFileAnswers replies with a header carrying code and an end frame.
func ioRemoveFileAnswers(code wire.Code) ioPeerScript {
	return ioPeerRemoveFile(func(c *ioPeerConn) error {
		if err := c.replyHeader(wire.RemoveFileResponse{Code: code}); err != nil {
			return err
		}
		return c.replyEnd()
	})
}

// ioRemovePaths returns the paths of the remove-file headers the peer got.
func ioRemovePaths(t *testing.T, peer *ioPeer) (paths []string, kinds string) {
	t.Helper()
	frames, _ := peer.snapshot()
	for _, f := range frames {
		kinds += string(rune(f.Kind))
		if f.Kind != wire.KindHeader {
			continue
		}
		var req wire.RemoveFileRequest
		if err := wire.DecodeMessage(f.Payload, &req); err != nil {
			t.Fatalf("decoding the request header: %v", err)
		}
		paths = append(paths, req.Path)
	}
	return paths, kinds
}

// ioOperationCount reads how often sandbox.operations counted operation with
// outcome.
func ioOperationCount(t *testing.T, reader *sdkmetric.ManualReader, operation, outcome string) int64 {
	t.Helper()
	sum, ok := collected(t, reader, "sandbox.operations").Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatal("sandbox.operations is not an int64 sum")
	}
	var n int64
	for _, p := range sum.DataPoints {
		op, _ := p.Attributes.Value("operation")
		oc, _ := p.Attributes.Value("outcome")
		if op.AsString() == operation && oc.AsString() == outcome {
			n += p.Value
		}
	}
	return n
}

// TestRemoveFile checks the frames RemoveFile sends, the mapping of the five
// codes the supervisor answers and the operation it counts.
func TestRemoveFile(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		want := map[wire.Code]error{
			wire.CodeOK:          nil,
			wire.CodeIsDirectory: sandbox.ErrInvalidRequest,
			wire.CodePermission:  sandbox.ErrInvalidRequest,
			wire.CodeMountTarget: sandbox.ErrInvalidRequest,
			wire.CodeInvalid:     sandbox.ErrInvalidRequest,
		}
		for code, sentinel := range want {
			t.Run(string(code), func(t *testing.T) {
				var calls *ioFileCalls
				env := ioNewFileEnv(t, e, 1<<20, func(p *ioPeer) supervisorCaller {
					calls = &ioFileCalls{peer: p}
					return calls
				}, ioRemoveFileAnswers(code))
				err := env.m.RemoveFile(env.ctx, "sbx-run", "/work/out.txt")
				if sentinel == nil && err != nil || sentinel != nil && !errors.Is(err, sentinel) {
					t.Fatalf("RemoveFile = %v, want %v", err, sentinel)
				}
				if paths, kinds := ioRemovePaths(t, env.peer); len(paths) != 1 || paths[0] != "/work/out.txt" || kinds != "HE" {
					t.Errorf("request paths %q in frames %q, want one header for /work/out.txt then the end frame", paths, kinds)
				}
				wantCall := ioFileCallInfo{sub: "remove-file", streaming: false}
				if len(calls.calls) != 1 || calls.calls[0] != wantCall {
					t.Errorf("calls = %+v, want [%+v]", calls.calls, wantCall)
				}
				if n := ioOperationCount(t, env.reader, "RemoveFile", outcomeOf(sentinel)); n != 1 {
					t.Errorf("RemoveFile counted %d times with outcome %s, want once", n, outcomeOf(sentinel))
				}
			})
		}
	})
}

// TestRemoveFileExecTimeout checks that a RemoveFile the supervisor never
// answers ends at exec-timeout as runtime unavailable, while its context is
// still valid.
func TestRemoveFileExecTimeout(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openSandboxDatabase(t, e)
		manual := clocktest.New(testEpoch)
		tun := newFakeTunables()
		sup := newFakeSupervisor(callerAmd64)
		started := make(chan struct{})
		sup.handle = hang(started)
		m, err := newManager(deps{
			DB: database.DB(), Dialect: database.Dialect(), Runtime: &fakeRuntime{execFn: sup.exec},
			Tunables: tun, Clock: manual,
			Config: config{
				Supervisors:       map[string][]byte{"amd64": []byte("amd64-program")},
				SupervisorDigests: map[string]string{"amd64": callerAmd64},
			},
		})
		if err != nil {
			t.Fatalf("building the manager: %v", err)
		}
		m.logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
		row := tablesSandboxRow(t, "sbx-run", tablesDeclaration())
		row.IdempotencyKey = nil
		if err = tablesCreate(t, database, &row); err != nil {
			t.Fatalf("seeding sandbox sbx-run: %v", err)
		}
		ctx := database.enter(t, string(tablesTestTenant))

		done := make(chan error, 1)
		go func() { done <- m.RemoveFile(ctx, "sbx-run", "/work/out.txt") }()
		<-started
		if manual.Waiters() == 0 {
			t.Fatal("RemoveFile armed no exec-timeout deadline")
		}
		manual.Advance(tun.ExecTimeout)
		select {
		case err = <-done:
		case <-time.After(coretest.Scale(20 * time.Second)):
			t.Fatal("RemoveFile did not end at exec-timeout")
		}
		if !errors.Is(err, sandbox.ErrRuntimeUnavailable) || errors.Is(err, context.Canceled) {
			t.Fatalf("RemoveFile = %v, want ErrRuntimeUnavailable and no cancellation", err)
		}
		if ctx.Err() != nil {
			t.Fatalf("the caller's context ended: %v", ctx.Err())
		}
	})
}

// ioSeedMountTargets adds the running sandbox "sbx-file" to env. It mounts a
// single file at /data/config.txt and a directory at /work.
func ioSeedMountTargets(t *testing.T, env *ioFileEnv) {
	t.Helper()
	decl := tablesDeclaration()
	decl.Mounts = []sandbox.Mount{
		{Source: "cfg", SubPath: "config.txt", Target: "/data/config.txt"},
		{Source: "work", Target: "/work"},
	}
	row := tablesSandboxRow(t, "sbx-file", decl)
	row.IdempotencyKey = nil
	if err := tablesCreate(t, env.database, &row); err != nil {
		t.Fatalf("seeding sandbox sbx-file: %v", err)
	}
}

// TestRemoveFileOnMountTarget checks that RemoveFile refuses a path that
// cleans to a declared mount target without calling the supervisor, and
// calls it for a path inside a target, above one or elsewhere.
func TestRemoveFileOnMountTarget(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 1<<20, nil, ioRemoveFileAnswers(wire.CodeOK))
		ioSeedMountTargets(t, env)

		for _, p := range []string{
			"/data/config.txt", "/data//config.txt", "/data/./config.txt", "/data/x/../config.txt",
			"/work", "/work/", "//work", "/work/.",
		} {
			if err := env.m.RemoveFile(env.ctx, "sbx-file", p); !errors.Is(err, sandbox.ErrInvalidRequest) {
				t.Errorf("RemoveFile(%q) = %v, want ErrInvalidRequest", p, err)
			}
		}
		if subs := ioFileSubs(env.peer); len(subs) != 0 {
			t.Fatalf("a mount target reached the supervisor: %v", subs)
		}

		allowed := []string{"/data/config.txt/inner", "/data", "/", "/other", "/work/file", "/workspace"}
		for _, p := range allowed {
			if err := env.m.RemoveFile(env.ctx, "sbx-file", p); err != nil {
				t.Errorf("RemoveFile(%q) = %v, want nil", p, err)
			}
		}
		paths, _ := ioRemovePaths(t, env.peer)
		if !slices.Equal(paths, allowed) {
			t.Errorf("the supervisor got %q, want %q", paths, allowed)
		}
	})
}

// TestRemoveFileStateConflict checks that RemoveFile answers a suspended
// sandbox with ErrStateConflict and a missing or foreign one with
// ErrSandboxNotFound, calling nothing.
func TestRemoveFileStateConflict(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 100, nil, ioRemoveFileAnswers(wire.CodeOK))
		for _, c := range ioRejectCases(env, func(ctx context.Context, id string) error {
			return env.m.RemoveFile(ctx, id, "/f")
		}) {
			if !errors.Is(c.got, c.want) {
				t.Errorf("%s: RemoveFile = %v, want %v", c.name, c.got, c.want)
			}
		}
		if subs := ioFileSubs(env.peer); len(subs) != 0 {
			t.Errorf("rejected requests called the supervisor: %v", subs)
		}
	})
}

// TestRemoveFileRejects checks that RemoveFile rejects a path that is not
// absolute, is empty, holds a NUL byte or does not fit a request header, calling
// nothing and looking nothing up.
func TestRemoveFileRejects(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 100, nil, ioRemoveFileAnswers(wire.CodeOK))
		paths := []struct {
			name string
			path string
		}{
			{"relative path", "rel/file"},
			{"empty path", ""},
			{"path with NUL", "/a\x00b"},
			{"path over the header capacity", "/" + strings.Repeat("a", wire.MaxHeaderPayload)},
		}
		for _, c := range paths {
			for _, id := range []string{"sbx-run", "sbx-none"} {
				if err := env.m.RemoveFile(env.ctx, id, c.path); !errors.Is(err, sandbox.ErrInvalidRequest) {
					t.Errorf("%s on %s: RemoveFile = %v, want ErrInvalidRequest", c.name, id, err)
				}
			}
		}
		if subs := ioFileSubs(env.peer); len(subs) != 0 {
			t.Errorf("rejected requests called the supervisor: %v", subs)
		}
	})
}

// TestRemoveFileMalformedAnswer checks that an answer that breaks the frame
// order, or carries a code remove-file never answers, fails as runtime
// unavailable with one warning, and that a peer that drops the connection is
// classified by runtimeErr.
func TestRemoveFileMalformedAnswer(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		header := func(c *ioPeerConn, code wire.Code) error { return c.replyHeader(wire.RemoveFileResponse{Code: code}) }
		malformed := []struct {
			name  string
			reply func(c *ioPeerConn) error
		}{
			{"no header", func(c *ioPeerConn) error { return c.replyEnd() }},
			{"nothing at all", func(*ioPeerConn) error { return nil }},
			{"header without an end frame", func(c *ioPeerConn) error { return header(c, wire.CodeOK) }},
			{"two headers", func(c *ioPeerConn) error {
				if err := header(c, wire.CodeOK); err != nil {
					return err
				}
				return header(c, wire.CodeOK)
			}},
			{"a data frame", func(c *ioPeerConn) error { return c.replyOutput(0, []byte("x")) }},
			{"not-found", func(c *ioPeerConn) error {
				if err := header(c, wire.CodeNotFound); err != nil {
					return err
				}
				return c.replyEnd()
			}},
			{"a code of another subcommand", func(c *ioPeerConn) error {
				if err := header(c, wire.CodeStaleGeneration); err != nil {
					return err
				}
				return c.replyEnd()
			}},
			{"an unknown code", func(c *ioPeerConn) error {
				if err := c.reply(wire.KindHeader, []byte(`{"code":"nonsense"}`)); err != nil {
					return err
				}
				return c.replyEnd()
			}},
		}
		for _, c := range malformed {
			t.Run(c.name, func(t *testing.T) {
				env := ioNewFileEnv(t, e, 100, nil, ioPeerRemoveFile(c.reply))
				err := env.m.RemoveFile(env.ctx, "sbx-run", "/f")
				if !errors.Is(err, sandbox.ErrRuntimeUnavailable) {
					t.Fatalf("RemoveFile = %v, want ErrRuntimeUnavailable", err)
				}
				if n := strings.Count(env.logs.String(), "\n"); n != 1 {
					t.Errorf("%d log lines, want one: %s", n, env.logs)
				}
				ioExpectMalformedWarn(t, env.logs)
			})
		}

		lost := errors.New("connection lost")
		for _, c := range []struct {
			name  string
			reply func(c *ioPeerConn) error
			want  error
		}{
			{"before any answer", func(*ioPeerConn) error { return lost }, sandbox.ErrRuntimeUnavailable},
			{"after the header", func(c *ioPeerConn) error {
				if err := c.replyHeader(wire.RemoveFileResponse{Code: wire.CodeOK}); err != nil {
					return err
				}
				return lost
			}, sandbox.ErrRuntimeUnavailable},
			{"with a classified error", func(*ioPeerConn) error {
				return fmt.Errorf("%w: busy", sandbox.ErrStateConflict)
			}, sandbox.ErrStateConflict},
		} {
			t.Run("dropped "+c.name, func(t *testing.T) {
				env := ioNewFileEnv(t, e, 100, nil, ioPeerRemoveFile(c.reply))
				if err := env.m.RemoveFile(env.ctx, "sbx-run", "/f"); !errors.Is(err, c.want) {
					t.Fatalf("RemoveFile = %v, want %v", err, c.want)
				}
				if env.logs.Len() != 0 {
					t.Errorf("a dropped connection logged: %s", env.logs)
				}
			})
		}
	})
}

// TestRemoveFileReinvoked checks that a second attempt after a failed header
// write still succeeds, and that the supervisor handles one removal.
func TestRemoveFileReinvoked(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 100, func(p *ioPeer) supervisorCaller { return ioFileHeaderFailsOnce{peer: p} },
			ioRemoveFileAnswers(wire.CodeOK))
		if err := env.m.RemoveFile(env.ctx, "sbx-run", "/f"); err != nil {
			t.Fatalf("RemoveFile: %v", err)
		}
		if paths, kinds := ioRemovePaths(t, env.peer); len(paths) != 1 || kinds != "HE" {
			t.Errorf("the supervisor got paths %q in frames %q, want one removal", paths, kinds)
		}
		if subs := ioFileSubs(env.peer); len(subs) != 1 {
			t.Errorf("the supervisor was called %d times, want once", len(subs))
		}
	})
}
