//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// TestCtlCallRoundTrip checks that a ctl call sends one request per connection, returns the
// server's reply and closes the connection after the reply.
func TestCtlCallRoundTrip(t *testing.T) {
	r := queryNewRecord(t, "c1")
	dir := r.Dir()
	reads := make(chan error, 3)
	srv := queryListenCtl(t, dir, func(conn net.Conn) {
		queryReplyHeader(t, conn, wire.CodeOK)
		// One connection carries one request: the client closes after the reply.
		_, err := conn.Read(make([]byte, 1))
		reads <- err
	})
	ctx := context.Background()
	for _, op := range []wire.CtlOp{wire.CtlCancel, wire.CtlDiscard} {
		resp, err := ctlCall(ctx, dir, wire.CtlRequest{Op: op})
		if err != nil || resp.Code != wire.CodeOK {
			t.Fatalf("ctlCall(%s) = %+v, %v", op, resp, err)
		}
	}
	resp, err := ctlCall(ctx, dir, wire.CtlRequest{Op: wire.CtlResize, TTY: wire.TTYSize{Rows: 24, Cols: 80}})
	if err != nil || resp.Code != wire.CodeOK {
		t.Fatalf("resize = %+v, %v", resp, err)
	}
	if got := srv.Accepted(); got != 3 {
		t.Fatalf("connections accepted = %d, want 3", got)
	}
	for range 3 {
		select {
		case err := <-reads:
			if !errors.Is(err, io.EOF) {
				t.Fatalf("read after the reply = %v, want EOF", err)
			}
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Fatal("a ctl handler never finished reading after the reply")
		}
	}
}

// TestCtlCallBrokenConnection checks that a peer that hangs up in the middle of a request is
// reported as a broken call and not as an unreachable one.
func TestCtlCallBrokenConnection(t *testing.T) {
	r := queryNewRecord(t, "c1")
	dir := r.Dir()
	queryListenCtl(t, dir, func(conn net.Conn) {
		if _, err := wire.ReadFrame(conn, wire.MaxHeaderPayload); err != nil {
			t.Errorf("fake ctl: %v", err)
		}
	})
	_, err := ctlCall(context.Background(), dir, wire.CtlRequest{Op: wire.CtlCancel})
	if !errors.Is(err, errCtlCallBroken) {
		t.Fatalf("a peer that hangs up mid-request: err = %v, want errCtlCallBroken", err)
	}
	if errors.Is(err, errCtlCallUnreachable) {
		t.Fatalf("err = %v must not be unreachable", err)
	}
}

// TestCtlProbe checks that probing a ctl socket reports false without an error when the socket is
// missing or nobody listens, true when a listener accepts it without receiving any bytes, and an
// error other than unreachable when the context is cancelled.
func TestCtlProbe(t *testing.T) {
	ctx := context.Background()
	r := queryNewRecord(t, "c1")
	dir := r.Dir()

	if ok, err := ctlCallProbe(ctx, dir); ok || err != nil {
		t.Fatalf("no socket: probe = %v, %v, want false, nil", ok, err)
	}
	if _, err := ctlCallDial(ctx, dir); !errors.Is(err, errCtlCallUnreachable) {
		t.Fatalf("no socket: dial err = %v, want unreachable", err)
	}

	queryRefusedSocket(t, dir)
	if ok, err := ctlCallProbe(ctx, dir); ok || err != nil {
		t.Fatalf("nobody listening: probe = %v, %v, want false, nil", ok, err)
	}
	if err := os.Remove(r.Path(wire.CtlSocket)); err != nil {
		t.Fatal(err)
	}

	got := make(chan error, 1)
	srv := queryListenCtl(t, dir, func(conn net.Conn) {
		_, err := conn.Read(make([]byte, 1))
		got <- err
	})
	if ok, err := ctlCallProbe(ctx, dir); !ok || err != nil {
		t.Fatalf("listening: probe = %v, %v, want true, nil", ok, err)
	}
	select {
	case err := <-got:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("the listener read %v from a probe, want EOF with no bytes", err)
		}
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("the listener never saw the probe")
	}
	if srv.Accepted() != 1 {
		t.Fatalf("accepted = %d, want 1", srv.Accepted())
	}

	done, cancel := context.WithCancel(ctx)
	cancel()
	if ok, err := ctlCallProbe(done, dir); ok || err == nil || errors.Is(err, errCtlCallUnreachable) {
		t.Fatalf("cancelled context: probe = %v, %v, want an error that is not unreachable", ok, err)
	}
}

// TestCtlCallLongRecordPath checks that a ctl call reaches a socket whose path is longer than the
// Unix socket path limit.
func TestCtlCallLongRecordPath(t *testing.T) {
	root := queryDeepRoot(t)
	r := queryNewRecordAt(t, root, "c1")
	dir := r.Dir()
	if full := r.Path(wire.CtlSocket); len(full) <= 108 {
		t.Fatalf("socket path is %d bytes, the test needs more than 108", len(full))
	}
	queryListenCtl(t, dir, func(conn net.Conn) { queryReplyHeader(t, conn, wire.CodeOK) })
	resp, err := ctlCall(context.Background(), dir, wire.CtlRequest{Op: wire.CtlCancel})
	if err != nil || resp.Code != wire.CodeOK {
		t.Fatalf("ctlCall under a deep root = %+v, %v", resp, err)
	}
}

// TestCtlCallRejectsUnexpectedCode checks that a ctl reply carrying a code that is not valid for
// the operation fails with a plain protocol error and not as a broken or unreachable call.
func TestCtlCallRejectsUnexpectedCode(t *testing.T) {
	for name, code := range map[string]wire.Code{
		"not a code":           "bogus",
		"a code of another op": wire.CodeFinished,
		"empty":                "",
	} {
		t.Run(name, func(t *testing.T) {
			r := queryNewRecord(t, "c1")
			dir := r.Dir()
			queryListenCtl(t, dir, func(conn net.Conn) {
				q := queryFrames{conn}
				q.read(t)
				q.read(t)
				q.write(t, wire.KindHeader, []byte(`{"code":"`+string(code)+`","written":0}`))
				// The client drops the connection on the header, so the end frame may meet a closed peer.
				_ = wire.WriteFrame(conn, wire.Frame{Kind: wire.KindEnd})
			})
			_, err := ctlCall(context.Background(), dir, wire.CtlRequest{Op: wire.CtlCancel})
			if err == nil {
				t.Fatalf("code %q was accepted for cancel", code)
			}
			if errors.Is(err, errCtlCallBroken) || errors.Is(err, errCtlCallUnreachable) {
				t.Fatalf("err = %v, want a plain protocol error", err)
			}
		})
	}
}
