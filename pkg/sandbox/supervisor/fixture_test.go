//go:build linux

package main

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// queryRecord is a record directory laid out in the wire format under a temporary root.
type queryRecord struct {
	t    *testing.T
	Root string
	ID   string
}

// queryNewRecord makes a record directory with the command directory and both stream directories.
func queryNewRecord(t *testing.T, id string) *queryRecord {
	t.Helper()
	return queryNewRecordAt(t, t.TempDir(), id)
}

// queryNewRecordAt is queryNewRecord under a given root.
func queryNewRecordAt(t *testing.T, root, id string) *queryRecord {
	t.Helper()
	r := &queryRecord{t: t, Root: root, ID: id}
	for _, d := range []string{"", wire.StdoutDir, wire.StderrDir} {
		if err := os.MkdirAll(filepath.Join(wire.CommandDir(root, id), d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// Path returns a path under the command directory.
func (r *queryRecord) Path(parts ...string) string {
	return filepath.Join(append([]string{wire.CommandDir(r.Root, r.ID)}, parts...)...)
}

func (r *queryRecord) write(name string, data []byte) {
	r.t.Helper()
	if err := os.WriteFile(r.Path(name), data, 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// Claim writes the claim file.
func (r *queryRecord) Claim() { r.t.Helper(); r.write(wire.ClaimFile, nil) }

// Status writes the status file.
func (r *queryRecord) Status(st wire.Status) {
	r.t.Helper()
	r.write(wire.StatusFile, wire.EncodeStatus(st))
}

// Proc writes the proc file.
func (r *queryRecord) Proc(p wire.Proc) { r.t.Helper(); r.write(wire.ProcFile, wire.EncodeProc(p)) }

// Segment writes a segment of a stream starting at offset.
func (r *queryRecord) Segment(stream string, offset int64, data []byte) {
	r.t.Helper()
	r.write(filepath.Join(stream, wire.SegmentName(offset)), data)
}

// Dir opens the command directory; it is closed when the test ends.
func (r *queryRecord) Dir() *os.File {
	r.t.Helper()
	dir, err := lostOpenDir(r.Root, r.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = dir.Close() })
	return dir
}

// queryCtl is a stand-in for the supervisor process's ctl listener.
type queryCtl struct {
	ln       *net.UnixListener
	wg       sync.WaitGroup
	mu       sync.Mutex
	accepted int
	conns    []net.Conn
}

// queryListenCtl listens on the ctl socket of dir, bound through the descriptor path like the
// client, and calls serve for every connection. serve runs under a deadline.
func queryListenCtl(t *testing.T, dir *os.File, serve func(net.Conn)) *queryCtl {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: lostPath(dir, wire.CtlSocket), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	c := &queryCtl{ln: ln}
	c.wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			c.mu.Lock()
			c.accepted++
			c.conns = append(c.conns, conn)
			c.mu.Unlock()
			c.wg.Go(func() {
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(coretest.Scale(10 * time.Second)))
				serve(conn)
			})
		}
	})
	t.Cleanup(func() {
		_ = ln.Close()
		c.mu.Lock()
		for _, conn := range c.conns {
			_ = conn.Close()
		}
		c.mu.Unlock()
		c.wg.Wait()
	})
	return c
}

// Accepted returns how many connections have been accepted.
func (c *queryCtl) Accepted() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.accepted
}

// queryRefusedSocket leaves a socket file with nobody listening on it, so a connect is refused.
func queryRefusedSocket(t *testing.T, dir *os.File) {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: lostPath(dir, wire.CtlSocket), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	_ = ln.Close()
}

// queryFrames is a connection read and written a frame at a time.
type queryFrames struct{ net.Conn }

func (q queryFrames) read(t *testing.T) wire.Frame {
	t.Helper()
	f, err := wire.ReadFrame(q.Conn, wire.MaxHeaderPayload)
	if err != nil {
		t.Errorf("fake ctl: reading a frame: %v", err)
	}
	return f
}

func (q queryFrames) write(t *testing.T, k wire.Kind, payload []byte) {
	t.Helper()
	if err := wire.WriteFrame(q.Conn, wire.Frame{Kind: k, Payload: payload}); err != nil {
		t.Errorf("fake ctl: writing a frame: %v", err)
	}
}

// queryReplyHeader reads one request (header and end frame) and answers with code.
func queryReplyHeader(t *testing.T, conn net.Conn, code wire.Code) wire.CtlRequest {
	t.Helper()
	req := queryReadRequest(t, conn)
	queryAnswer(t, conn, code)
	return req
}

// queryReadRequest reads one request (header and end frame) without answering it.
func queryReadRequest(t *testing.T, conn net.Conn) wire.CtlRequest {
	t.Helper()
	q := queryFrames{conn}
	var req wire.CtlRequest
	if h := q.read(t); h.Kind != wire.KindHeader {
		t.Errorf("fake ctl: first frame is %q", byte(h.Kind))
	} else if err := wire.DecodeHeader(h.Payload, &req); err != nil {
		t.Errorf("fake ctl: %v", err)
	}
	if e := q.read(t); e.Kind != wire.KindEnd {
		t.Errorf("fake ctl: second frame is %q", byte(e.Kind))
	}
	return req
}

// queryAnswer writes a response with code and the end frame.
func queryAnswer(t *testing.T, conn net.Conn, code wire.Code) {
	t.Helper()
	q := queryFrames{conn}
	p, err := wire.EncodeHeader(wire.CtlResponse{Code: code})
	if err != nil {
		t.Error(err)
	}
	q.write(t, wire.KindHeader, p)
	q.write(t, wire.KindEnd, nil)
}

// queryDeepRoot makes a root whose command's ctl socket path would exceed the 108 bytes a Unix
// socket address holds.
func queryDeepRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for len(filepath.Join(wire.CommandDir(root, "c1"), wire.CtlSocket)) <= 120 {
		root = filepath.Join(root, "deeper-directory-"+strconv.Itoa(len(root)))
	}
	return root
}
