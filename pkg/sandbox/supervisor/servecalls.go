//go:build linux

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func init() { register(wire.SubServeCalls, serveCallsHandler) }

const (
	// serveCallsRetryMin and serveCallsRetryMax bound the delay before retrying a failed accept.
	serveCallsRetryMin = 5 * time.Millisecond
	serveCallsRetryMax = time.Second
)

// errServeCallsStdinClosed is the cause of a run that ends because standard input ended.
var errServeCallsStdinClosed = errors.New("standard input closed")

// serveCallsHandler is serve-calls: serveCalls on the sandbox's record directory. It stays for
// the sandbox's life and its threads count against the process limit, so it keeps one Go
// processor, as idle does. It ignores SIGPIPE, so a broken standard output ends it with 1.
func serveCallsHandler(ctx context.Context, inv invocation) int {
	signal.Ignore(syscall.SIGPIPE)
	runtime.GOMAXPROCS(1)
	return serveCalls(ctx, inv, serveCallsOptions{})
}

// serveCallsRun is what a serveCallsPeer works with while serve-calls runs.
type serveCallsRun struct {
	// ctx ends when serve-calls starts to exit.
	ctx       context.Context
	callLimit int64
	cancel    context.CancelCauseFunc

	wmu    sync.Mutex
	stdout io.Writer
}

// fail makes serve-calls exit with code 1 and err on standard error, unless it is exiting
// already.
func (r *serveCallsRun) fail(err error) { r.cancel(err) }

// send writes f to standard output, one frame at a time. A failed write fails the run and is
// returned; after the run has ended send writes nothing.
func (r *serveCallsRun) send(f wire.Frame) error {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if err := wire.WriteFrame(r.stdout, f); err != nil {
		err = fmt.Errorf("writing standard output: %w", err)
		r.fail(err)
		return err
	}
	return nil
}

// serveCallsPeer is what serve-calls does with the traffic once its socket and its initial frame
// are in place.
type serveCallsPeer interface {
	// serve answers the one request conn carries and returns when it is done. ctx ends, and conn
	// is closed, when serve-calls exits; serve-calls also closes conn after serve returns.
	serve(ctx context.Context, conn net.Conn)
	// reply takes a reply frame read from standard input. It must not block, and it is never
	// called after close.
	reply(r wire.CallReply)
	// close is called once on the way out, after every serve has returned.
	close()
}

// serveCallsOptions are the seams of serveCalls; the zero value is the production behaviour.
type serveCallsOptions struct {
	// NewPeer makes the peer; nil uses serveCallsNewPeer.
	NewPeer func(*serveCallsRun) serveCallsPeer
	// Accept takes the next connection off ln; nil uses ln.Accept.
	Accept func(ln net.Listener) (net.Conn, error)
	// TempName returns the name the socket is bound under before it is renamed to
	// wire.CallsSocket; nil picks a random one.
	TempName func() string
}

// serveCalls reads the initial frame from inv.Stdin, puts the socket wire.CallsSocket in the
// record directory inv.Root and serves it until standard input ends, ctx ends, or something fails.
// It returns 0 for the first two, including an end of input before the initial frame, and for
// the rest 1 after one line on inv.Stderr. Frames of the round trip go through the peer.
func serveCalls(ctx context.Context, inv invocation, opts serveCallsOptions) int {
	callLimit, err := serveCallsReadInit(inv.Stdin)
	if errors.Is(err, io.EOF) {
		return 0
	}
	if err != nil {
		complain(inv.Stderr, "serve-calls: %v\n", err)
		return 1
	}
	tempName := opts.TempName
	if tempName == nil {
		tempName = func() string { return wire.CallsSocket + ".tmp-" + rand.Text() }
	}
	sock, err := serveCallsBind(inv.Root, tempName())
	if err != nil {
		complain(inv.Stderr, "serve-calls: %v\n", err)
		return 1
	}

	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	run := &serveCallsRun{ctx: runCtx, callLimit: callLimit, cancel: cancel, stdout: inv.Stdout}
	newPeer := opts.NewPeer
	if newPeer == nil {
		newPeer = serveCallsNewPeer
	}
	s := &serveCallsServer{run: run, sock: sock, peer: newPeer(run), conns: make(map[net.Conn]struct{})}
	s.nextConn = opts.Accept
	if s.nextConn == nil {
		s.nextConn = func(ln net.Listener) (net.Conn, error) { return ln.Accept() }
	}
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		s.accept()
	}()
	go s.readReplies(inv.Stdin)

	<-runCtx.Done()
	s.shutdown(acceptDone)

	if ctx.Err() != nil {
		return 0
	}
	if cause := context.Cause(runCtx); !errors.Is(cause, errServeCallsStdinClosed) {
		complain(inv.Stderr, "serve-calls: %v\n", cause)
		return 1
	}
	return 0
}

// serveCallsReadInit reads the initial frame and returns its call limit. A standard input that
// ends before the frame is io.EOF itself.
func serveCallsReadInit(r io.Reader) (int64, error) {
	f, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if errors.Is(err, io.EOF) {
		return 0, io.EOF
	}
	if err != nil {
		return 0, fmt.Errorf("reading the initial frame: %w", err)
	}
	if f.Kind != wire.KindHeader {
		return 0, fmt.Errorf("the first frame is a %q frame, want a header frame", byte(f.Kind))
	}
	var req wire.ServeCallsRequest
	if err := wire.DecodeMessage(f.Payload, &req); err != nil {
		return 0, fmt.Errorf("decoding the initial frame: %w", err)
	}
	return req.CallLimit, nil
}

// serveCallsSocket is the listening socket and the identity of the file it was bound as.
type serveCallsSocket struct {
	dir *os.File
	ln  *net.UnixListener
	dev uint64
	ino uint64
}

// serveCallsBind listens under the name tmp in the record directory root, then renames it to
// wire.CallsSocket, replacing whatever is there that a rename can replace. The paths go through
// the open directory descriptor, so a root longer than the socket path limit still works. A
// failure after listening removes the new socket unless it cannot be examined; a file that was
// already at tmp is not touched.
func serveCallsBind(root, tmp string) (*serveCallsSocket, error) {
	dir, err := os.OpenFile(root, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0) //nolint:gosec // G304: the caller names the record directory; the last component is guarded by O_NOFOLLOW.
	if err != nil {
		return nil, fmt.Errorf("opening the record directory: %w", err)
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: lostPath(dir, tmp), Net: "unix"})
	if err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("listening: %w", err)
	}
	ln.SetUnlinkOnClose(false)
	s := &serveCallsSocket{dir: dir, ln: ln}
	fd := int(dir.Fd())
	var st unix.Stat_t
	if err := unix.Fstatat(fd, tmp, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		_ = ln.Close()
		_ = dir.Close()
		return nil, fmt.Errorf("examining the new socket: %w", err)
	}
	s.dev, s.ino = uint64(st.Dev), uint64(st.Ino) //nolint:unconvert // the field types differ across architectures.
	if err := unix.Renameat(fd, tmp, fd, wire.CallsSocket); err != nil {
		s.unlinkIfOurs(tmp)
		_ = ln.Close()
		_ = dir.Close()
		return nil, fmt.Errorf("renaming the socket to %s: %w", wire.CallsSocket, err)
	}
	return s, nil
}

// unlinkIfOurs removes name when it is still the socket this process bound.
func (s *serveCallsSocket) unlinkIfOurs(name string) {
	fd := int(s.dir.Fd())
	var st unix.Stat_t
	if unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
		return
	}
	if uint64(st.Dev) != s.dev || uint64(st.Ino) != s.ino || st.Mode&unix.S_IFMT != unix.S_IFSOCK { //nolint:unconvert // the field types differ across architectures.
		return
	}
	_ = unix.Unlinkat(fd, name, 0)
}

// close stops listening and removes wire.CallsSocket if it is still this process's socket, so the
// socket of a serve-calls that replaced this one stays.
func (s *serveCallsSocket) close() {
	s.unlinkIfOurs(wire.CallsSocket)
	_ = s.ln.Close()
	_ = s.dir.Close()
}

// serveCallsServer is the part of a run that takes connections and replies.
type serveCallsServer struct {
	run      *serveCallsRun
	sock     *serveCallsSocket
	peer     serveCallsPeer
	nextConn func(ln net.Listener) (net.Conn, error)

	mu       sync.Mutex
	conns    map[net.Conn]struct{}
	handlers sync.WaitGroup

	dmu     sync.Mutex
	stopped bool
}

// accept hands each connection to the peer until the run ends. An error that retrying may cure,
// such as running out of descriptors, is retried after a delay that doubles up to
// serveCallsRetryMax; any other error fails the run.
func (s *serveCallsServer) accept() {
	delay := serveCallsRetryMin
	for {
		conn, err := s.nextConn(s.sock.ln)
		if err != nil {
			if s.run.ctx.Err() != nil {
				return
			}
			if !serveCallsRetryable(err) {
				s.run.fail(fmt.Errorf("accepting connections: %w", err))
				return
			}
			timer := time.NewTimer(delay)
			select {
			case <-s.run.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			delay = min(2*delay, serveCallsRetryMax)
			continue
		}
		delay = serveCallsRetryMin
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		s.handlers.Go(func() {
			defer s.untrack(conn)
			s.peer.serve(s.run.ctx, conn)
		})
	}
}

func (s *serveCallsServer) untrack(conn net.Conn) {
	_ = conn.Close()
	s.mu.Lock()
	delete(s.conns, conn)
	s.mu.Unlock()
}

// serveCallsRetryable reports whether an accept error may go away by itself.
func serveCallsRetryable(err error) bool {
	for _, errno := range []error{syscall.EMFILE, syscall.ENFILE, syscall.ENOBUFS, syscall.ENOMEM, syscall.ECONNABORTED, syscall.EINTR, syscall.EAGAIN} {
		if errors.Is(err, errno) {
			return true
		}
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// readReplies passes each reply frame on standard input to the peer. The end of input at a frame
// boundary ends the run; any other end, any frame that is not a reply and any reply that does
// not decode fails it. It may stay blocked in a read after the run has ended.
func (s *serveCallsServer) readReplies(stdin io.Reader) {
	limit := wire.CallFrameLimit(s.run.callLimit)
	for s.run.ctx.Err() == nil {
		f, err := wire.ReadFrame(stdin, limit)
		if errors.Is(err, io.EOF) {
			s.run.cancel(errServeCallsStdinClosed)
			return
		}
		if err != nil {
			s.run.fail(fmt.Errorf("reading standard input: %w", err))
			return
		}
		if f.Kind != wire.KindReply {
			s.run.fail(fmt.Errorf("standard input carries a %q frame, want reply frames only", byte(f.Kind)))
			return
		}
		r, err := wire.DecodeCallReply(f.Payload)
		if err != nil {
			s.run.fail(fmt.Errorf("decoding a reply frame: %w", err))
			return
		}
		s.dmu.Lock()
		if !s.stopped {
			s.peer.reply(r)
		}
		s.dmu.Unlock()
	}
}

// shutdown ends what the run started: the socket, the connections, the peer. acceptDone is
// closed when accept has returned.
func (s *serveCallsServer) shutdown(acceptDone <-chan struct{}) {
	s.dmu.Lock()
	s.stopped = true
	s.dmu.Unlock()

	s.sock.close()
	<-acceptDone
	s.mu.Lock()
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	s.handlers.Wait()
	s.peer.close()
}
