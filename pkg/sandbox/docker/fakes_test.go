package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"iter"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/jsonstream"
	"github.com/moby/moby/client"
)

// fakeCall is one call a fakeDaemon received: the client method, the context it was made with and
// its other arguments in the order of the method's signature.
type fakeCall struct {
	Method string
	Ctx    context.Context
	Args   []any
}

// fakeHandler answers one call of a fakeDaemon method. The result is of the type the method
// returns; a nil result answers with the zero value.
type fakeHandler func(call fakeCall) (any, error)

// fakeDaemon implements daemon without a daemon. Every method records its call and answers as
// scripted: on sets a handler per method, fail makes a method return an error, answerStatus makes
// the method's calls pass an HTTP response of that status through recordStatus the way the client
// would. A method nothing is scripted for answers with a zero value, except that ExecAttach
// answers with a connection that ends at once, ExecInspect with an exited process that started,
// ImagePull with a finished stream and CopyFromContainer with an empty archive.
type fakeDaemon struct {
	mu       sync.Mutex
	calls    []fakeCall
	handlers map[string]fakeHandler
	statuses map[string]int
}

var _ daemon = (*fakeDaemon)(nil)

func newFakeDaemon() *fakeDaemon {
	return &fakeDaemon{handlers: map[string]fakeHandler{}, statuses: map[string]int{}}
}

// on scripts the answer of a method.
func (f *fakeDaemon) on(method string, h fakeHandler) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[method] = h
}

// fail scripts a method to return err.
func (f *fakeDaemon) fail(method string, err error) {
	f.on(method, func(fakeCall) (any, error) { return nil, err })
}

// answerStatus scripts the HTTP status the client's response hook sees for a method.
func (f *fakeDaemon) answerStatus(method string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses[method] = status
}

// received returns the calls of one method, in order.
func (f *fakeDaemon) received(method string) []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeCall
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

// total is the number of calls received.
func (f *fakeDaemon) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeDaemon) do(ctx context.Context, method string, args ...any) (any, error) {
	f.mu.Lock()
	c := fakeCall{Method: method, Ctx: ctx, Args: args}
	f.calls = append(f.calls, c)
	h := f.handlers[method]
	status := f.statuses[method]
	f.mu.Unlock()
	if status != 0 {
		reportStatus(ctx, status)
	}
	if h == nil {
		return nil, nil
	}
	return h(c)
}

// reportStatus passes an HTTP response of the given status through recordStatus, from a request
// made with ctx, the way the client's response hook is called.
func reportStatus(ctx context.Context, status int) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://daemon/", nil)
	if err != nil {
		panic(err)
	}
	recordStatus(&http.Response{StatusCode: status, Request: req})
}

func result[T any](res any, err error) (T, error) {
	var zero T
	if err != nil {
		return zero, err
	}
	if res == nil {
		return zero, nil
	}
	return res.(T), nil
}

func (f *fakeDaemon) ImagePull(ctx context.Context, ref string, o client.ImagePullOptions) (client.ImagePullResponse, error) {
	res, err := f.do(ctx, "ImagePull", ref, o)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return &fakePull{}, nil
	}
	return res.(client.ImagePullResponse), nil
}

func (f *fakeDaemon) ImageInspect(ctx context.Context, id string, _ ...client.ImageInspectOption) (client.ImageInspectResult, error) {
	return result[client.ImageInspectResult](f.do(ctx, "ImageInspect", id))
}

func (f *fakeDaemon) ContainerInspect(ctx context.Context, id string, o client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	return result[client.ContainerInspectResult](f.do(ctx, "ContainerInspect", id, o))
}

func (f *fakeDaemon) ContainerCreate(ctx context.Context, o client.ContainerCreateOptions) (client.ContainerCreateResult, error) {
	return result[client.ContainerCreateResult](f.do(ctx, "ContainerCreate", o))
}

func (f *fakeDaemon) ContainerStart(ctx context.Context, id string, o client.ContainerStartOptions) (client.ContainerStartResult, error) {
	return result[client.ContainerStartResult](f.do(ctx, "ContainerStart", id, o))
}

func (f *fakeDaemon) ContainerStop(ctx context.Context, id string, o client.ContainerStopOptions) (client.ContainerStopResult, error) {
	return result[client.ContainerStopResult](f.do(ctx, "ContainerStop", id, o))
}

func (f *fakeDaemon) ContainerRemove(ctx context.Context, id string, o client.ContainerRemoveOptions) (client.ContainerRemoveResult, error) {
	return result[client.ContainerRemoveResult](f.do(ctx, "ContainerRemove", id, o))
}

func (f *fakeDaemon) ContainerList(ctx context.Context, o client.ContainerListOptions) (client.ContainerListResult, error) {
	return result[client.ContainerListResult](f.do(ctx, "ContainerList", o))
}

func (f *fakeDaemon) ContainerDiff(ctx context.Context, id string, o client.ContainerDiffOptions) (client.ContainerDiffResult, error) {
	return result[client.ContainerDiffResult](f.do(ctx, "ContainerDiff", id, o))
}

func (f *fakeDaemon) CopyToContainer(ctx context.Context, id string, o client.CopyToContainerOptions) (client.CopyToContainerResult, error) {
	return result[client.CopyToContainerResult](f.do(ctx, "CopyToContainer", id, o))
}

func (f *fakeDaemon) CopyFromContainer(ctx context.Context, id string, o client.CopyFromContainerOptions) (client.CopyFromContainerResult, error) {
	res, err := f.do(ctx, "CopyFromContainer", id, o)
	if err != nil {
		return client.CopyFromContainerResult{}, err
	}
	if res == nil {
		return client.CopyFromContainerResult{Content: io.NopCloser(bytes.NewReader(nil))}, nil
	}
	return res.(client.CopyFromContainerResult), nil
}

func (f *fakeDaemon) ContainerStatPath(ctx context.Context, id string, o client.ContainerStatPathOptions) (client.ContainerStatPathResult, error) {
	return result[client.ContainerStatPathResult](f.do(ctx, "ContainerStatPath", id, o))
}

func (f *fakeDaemon) NetworkInspect(ctx context.Context, id string, o client.NetworkInspectOptions) (client.NetworkInspectResult, error) {
	return result[client.NetworkInspectResult](f.do(ctx, "NetworkInspect", id, o))
}

func (f *fakeDaemon) NetworkCreate(ctx context.Context, name string, o client.NetworkCreateOptions) (client.NetworkCreateResult, error) {
	return result[client.NetworkCreateResult](f.do(ctx, "NetworkCreate", name, o))
}

func (f *fakeDaemon) VolumeInspect(ctx context.Context, id string, o client.VolumeInspectOptions) (client.VolumeInspectResult, error) {
	return result[client.VolumeInspectResult](f.do(ctx, "VolumeInspect", id, o))
}

func (f *fakeDaemon) VolumeCreate(ctx context.Context, o client.VolumeCreateOptions) (client.VolumeCreateResult, error) {
	return result[client.VolumeCreateResult](f.do(ctx, "VolumeCreate", o))
}

func (f *fakeDaemon) VolumeRemove(ctx context.Context, id string, o client.VolumeRemoveOptions) (client.VolumeRemoveResult, error) {
	return result[client.VolumeRemoveResult](f.do(ctx, "VolumeRemove", id, o))
}

func (f *fakeDaemon) VolumeList(ctx context.Context, o client.VolumeListOptions) (client.VolumeListResult, error) {
	return result[client.VolumeListResult](f.do(ctx, "VolumeList", o))
}

func (f *fakeDaemon) ExecCreate(ctx context.Context, id string, o client.ExecCreateOptions) (client.ExecCreateResult, error) {
	res, err := f.do(ctx, "ExecCreate", id, o)
	if err != nil {
		return client.ExecCreateResult{}, err
	}
	if res == nil {
		return client.ExecCreateResult{ID: "exec-1"}, nil
	}
	return res.(client.ExecCreateResult), nil
}

func (f *fakeDaemon) ExecAttach(ctx context.Context, id string, o client.ExecAttachOptions) (client.ExecAttachResult, error) {
	res, err := f.do(ctx, "ExecAttach", id, o)
	if err != nil {
		return client.ExecAttachResult{}, err
	}
	if res == nil {
		res = newFakeConn(nil)
	}
	return client.ExecAttachResult{
		HijackedResponse: client.NewHijackedResponse(res.(*fakeConn), "application/vnd.docker.multiplexed-stream"),
	}, nil
}

func (f *fakeDaemon) ExecInspect(ctx context.Context, id string, o client.ExecInspectOptions) (client.ExecInspectResult, error) {
	res, err := f.do(ctx, "ExecInspect", id, o)
	if err != nil {
		return client.ExecInspectResult{}, err
	}
	if res == nil {
		return client.ExecInspectResult{ID: id, PID: 4242}, nil
	}
	return res.(client.ExecInspectResult), nil
}

func (f *fakeDaemon) Ping(ctx context.Context, o client.PingOptions) (client.PingResult, error) {
	return result[client.PingResult](f.do(ctx, "Ping", o))
}

// fakePull is the answer stream of an image pull; Wait returns err.
type fakePull struct{ err error }

func (p *fakePull) Read([]byte) (int, error) { return 0, io.EOF }
func (p *fakePull) Close() error             { return nil }
func (p *fakePull) Wait(context.Context) error {
	return p.err
}

func (p *fakePull) JSONMessages(context.Context) iter.Seq2[jsonstream.Message, error] {
	return func(yield func(jsonstream.Message, error) bool) {
		if p.err != nil {
			yield(jsonstream.Message{}, p.err)
		}
	}
}

// fakeConn is the hijacked connection of an attached exec: reading yields the scripted stream
// and then the end of the stream, writing keeps what was written, and the closes are recorded.
// The stream is a multiplexed one; muxFrame builds its frames.
type fakeConn struct {
	net.Conn
	mu          sync.Mutex
	out         io.Reader
	in          bytes.Buffer
	writeClosed chan struct{}
	closed      chan struct{}
	closeWrite  sync.Once
	closeAll    sync.Once
}

func newFakeConn(stream []byte) *fakeConn {
	return &fakeConn{
		out:         bytes.NewReader(stream),
		writeClosed: make(chan struct{}),
		closed:      make(chan struct{}),
	}
}

func (c *fakeConn) Read(p []byte) (int, error) { return c.out.Read(p) }

func (c *fakeConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.in.Write(p)
}

func (c *fakeConn) CloseWrite() error {
	c.closeWrite.Do(func() { close(c.writeClosed) })
	return nil
}

func (c *fakeConn) Close() error {
	c.closeAll.Do(func() { close(c.closed) })
	return nil
}

// written is what has been written to the connection, which is the exec's standard input.
func (c *fakeConn) written() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.in.String()
}

// muxFrame is one frame of a multiplexed stream; stream is 1 for standard output, 2 for standard
// error.
func muxFrame(stream byte, data string) []byte {
	frame := make([]byte, 8, 8+len(data))
	frame[0] = stream
	binary.BigEndian.PutUint32(frame[4:], uint32(len(data)))
	return append(frame, data...)
}

// tarEntry is one header of a fake archive. Type, when set, is the header's type flag in place of
// the one Dir and Linkname imply.
type tarEntry struct {
	Name     string
	Mode     int64
	UID, GID int
	Linkname string
	Dir      bool
	Type     byte
	Body     string
}

// tarArchive is the content stream of an archive that holds the entries.
func tarArchive(t testing.TB, entries ...tarEntry) io.ReadCloser {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, e := range entries {
		h := &tar.Header{Name: e.Name, Mode: e.Mode, Uid: e.UID, Gid: e.GID, Linkname: e.Linkname, Typeflag: tar.TypeReg, Size: int64(len(e.Body))}
		switch {
		case e.Dir:
			h.Typeflag, h.Size = tar.TypeDir, 0
		case e.Linkname != "":
			h.Typeflag, h.Size = tar.TypeSymlink, 0
		}
		if e.Type != 0 {
			h.Typeflag, h.Size = e.Type, 0
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := w.Write([]byte(e.Body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return io.NopCloser(&buf)
}

// archiveAnswer is the result of CopyFromContainer for a path with the given stat and entries.
func archiveAnswer(t testing.TB, stat container.PathStat, entries ...tarEntry) client.CopyFromContainerResult {
	return client.CopyFromContainerResult{Content: tarArchive(t, entries...), Stat: stat}
}

// logCapture is a logger that keeps what it is given as decoded JSON records.
type logCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func newLogCapture() (*slog.Logger, *logCapture) {
	c := &logCapture{}
	return slog.New(slog.NewJSONHandler(c, &slog.HandlerOptions{Level: slog.LevelDebug})), c
}

func (c *logCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

// text is everything written, as it was written.
func (c *logCapture) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

// records are the records written, decoded.
func (c *logCapture) records(t testing.TB) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(c.text()), "\n") {
		if line == "" {
			continue
		}
		rec := map[string]any{}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("a log line is not JSON: %v\n%s", err, line)
		}
		out = append(out, rec)
	}
	return out
}

// eventually fails the test when cond is not true within d.
func eventually(t testing.TB, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}
