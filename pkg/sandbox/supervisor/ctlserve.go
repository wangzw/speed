//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

const (
	// ctlServeRetryMin and ctlServeRetryMax bound the delay before retrying a failed accept.
	ctlServeRetryMin = 5 * time.Millisecond
	ctlServeRetryMax = time.Second
)

// ctlServeControl is what the command side offers the ctl server. Every method answers with
// the Code the caller of that operation sees, taken from the table of wire.CtlOp: the server
// does not know whether the command declared Stdin or a TTY, whether standard input is closed,
// or whether the first process has exited.
type ctlServeControl interface {
	// Input writes p to the command's standard input and returns how many bytes it wrote. It
	// answers CodeOK, CodeNoInput (no Stdin or TTY declared, or standard input closed) or
	// CodeFinished (the first process has exited). A call with an empty p writes nothing and
	// only reports the code. When ctx ends before p is written, Input returns the bytes already
	// written and gives up on the rest.
	Input(ctx context.Context, p []byte) (written int, code wire.Code)
	// CloseInput closes standard input: CodeOK, CodeNoInput, CodeInvalid (a TTY was declared)
	// or CodeFinished.
	CloseInput() wire.Code
	// Resize sets the terminal size, which the server has already checked is not zero:
	// CodeOK, CodeNoTTY or CodeFinished.
	Resize(size wire.TTYSize) wire.Code
	// Cancel starts the two-stage termination. It always succeeds and repeating it is harmless.
	Cancel()
	// Discard deletes the recorded output. It always succeeds and is idempotent.
	Discard()
}

// ctlServe is the listening side of a command's ctl socket. ctlServeListen binds the socket,
// serve starts answering and close removes the socket.
type ctlServe struct {
	dir *os.File
	ln  *net.UnixListener
	// nextConn takes the next connection off the listener; tests replace it to inject errors.
	nextConn func() (net.Conn, error)

	mu       sync.Mutex
	closed   bool
	serving  bool
	conns    map[net.Conn]struct{}
	handlers sync.WaitGroup
	cancel   context.CancelFunc
	ctx      context.Context
}

// ctlServeListen creates the ctl socket in commandDir. The bind goes through the open
// directory descriptor, /proc/self/fd/<n>/ctl, so a record root longer than the socket path
// limit still works. Connections made before serve are queued and answered once it starts.
// It fails when an entry named ctl already exists.
func ctlServeListen(commandDir string) (*ctlServe, error) {
	dir, err := os.OpenFile(commandDir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0) //nolint:gosec // G304: the caller names the command directory; the last component is guarded by O_NOFOLLOW.
	if err != nil {
		return nil, fmt.Errorf("ctl: open command directory: %w", err)
	}
	path := fmt.Sprintf("/proc/self/fd/%d/%s", dir.Fd(), wire.CtlSocket)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("ctl: listen: %w", err)
	}
	ln.SetUnlinkOnClose(false)
	ctx, cancel := context.WithCancel(context.Background())
	return &ctlServe{
		dir:      dir,
		ln:       ln,
		nextConn: ln.Accept,
		conns:    make(map[net.Conn]struct{}),
		ctx:      ctx,
		cancel:   cancel,
	}, nil
}

// serve starts answering requests with ctl. It returns at once and does nothing after close.
func (s *ctlServe) serve(ctl ctlServeControl) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.serving {
		return
	}
	s.serving = true
	s.handlers.Go(func() {
		s.accept(ctl)
	})
}

// close removes the socket file, ends every connection and waits for the handlers. Connections
// still queued when serve never ran are closed unanswered. It is safe to call more than once.
func (s *ctlServe) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()

	_ = unix.Unlinkat(int(s.dir.Fd()), wire.CtlSocket, 0)
	_ = s.ln.Close()
	s.cancel()
	s.handlers.Wait()
	_ = s.dir.Close()
}

// accept answers connections until close. Any other accept error, such as running out of
// descriptors or memory, is retried after a delay that doubles up to ctlServeRetryMax: giving
// up would leave the socket in place with nobody answering it.
func (s *ctlServe) accept(ctl ctlServeControl) {
	delay := ctlServeRetryMin
	for {
		conn, err := s.nextConn()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || s.ctx.Err() != nil {
				return
			}
			timer := time.NewTimer(delay)
			select {
			case <-s.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			delay = min(2*delay, ctlServeRetryMax)
			continue
		}
		delay = ctlServeRetryMin
		if !s.track(conn) {
			_ = conn.Close()
			return
		}
		go func() {
			defer s.handlers.Done()
			defer s.untrack(conn)
			s.handle(conn, ctl)
		}()
	}
}

func (s *ctlServe) track(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conns[conn] = struct{}{}
	s.handlers.Add(1)
	return true
}

func (s *ctlServe) untrack(conn net.Conn) {
	_ = conn.Close()
	s.mu.Lock()
	delete(s.conns, conn)
	s.mu.Unlock()
}

// handle answers the one request a connection carries. A connection that closes before a
// complete request, such as the probe the status call makes, is dropped without a word.
func (s *ctlServe) handle(conn net.Conn, ctl ctlServeControl) {
	f, err := wire.ReadFrame(conn, wire.MaxHeaderPayload)
	if err != nil {
		if ctlServeIsBadFrame(err) {
			ctlServeReplyInvalid(conn)
		}
		return
	}
	var req wire.CtlRequest
	if f.Kind != wire.KindHeader || wire.DecodeMessage(f.Payload, &req) != nil {
		ctlServeReplyInvalid(conn)
		return
	}
	if req.Op == wire.CtlInput {
		s.handleInput(conn, ctl)
		return
	}
	switch end, err := wire.ReadFrame(conn, wire.MaxDataPayload); {
	case err != nil:
		if ctlServeIsBadFrame(err) {
			ctlServeReplyInvalid(conn)
		}
		return
	case end.Kind != wire.KindEnd:
		ctlServeReplyInvalid(conn)
		return
	}
	code := wire.CodeOK
	switch req.Op {
	case wire.CtlClose:
		code = ctl.CloseInput()
	case wire.CtlResize:
		code = ctl.Resize(req.TTY)
	case wire.CtlCancel:
		ctl.Cancel()
	case wire.CtlDiscard:
		ctl.Discard()
	}
	ctlServeReply(conn, req.Op, wire.CtlResponse{Code: code})
}

// handleInput writes each data frame to standard input and acknowledges it before reading the
// next. Both counts start at 0 on this connection.
func (s *ctlServe) handleInput(conn net.Conn, ctl ctlServeControl) {
	var written int64
	wrote := false
	for {
		f, err := wire.ReadFrame(conn, wire.MaxDataPayload)
		if err != nil {
			if ctlServeIsBadFrame(err) {
				ctlServeReplyInvalid(conn)
			}
			return
		}
		switch f.Kind {
		case wire.KindData:
			wrote = true
			n, code, alive := ctlServeWrite(s.ctx, conn, ctl, f.Payload)
			written += int64(n)
			if !alive {
				return
			}
			if code != wire.CodeOK {
				ctlServeReply(conn, wire.CtlInput, wire.CtlResponse{Code: code, Written: written})
				return
			}
			if err := wire.WriteFrame(conn, wire.Frame{Kind: wire.KindAck, Payload: wire.EncodeAck(written)}); err != nil {
				return
			}
		case wire.KindEnd:
			code := wire.CodeOK
			if !wrote {
				var alive bool
				_, code, alive = ctlServeWrite(s.ctx, conn, ctl, nil)
				if !alive {
					return
				}
			}
			ctlServeReply(conn, wire.CtlInput, wire.CtlResponse{Code: code, Written: written})
			return
		default:
			ctlServeReplyInvalid(conn)
			return
		}
	}
}

// ctlServeWrite hands p to ctl while watching conn. The peer sends nothing while a frame is
// being written, so a read that returns means it hung up or broke the protocol, and the write
// is then abandoned and alive is false.
func ctlServeWrite(ctx context.Context, conn net.Conn, ctl ctlServeControl, p []byte) (n int, code wire.Code, alive bool) {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var gone atomic.Bool
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		var b [1]byte
		if k, err := conn.Read(b[:]); k > 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
			gone.Store(true)
			cancel()
		}
	}()
	n, code = ctl.Input(wctx, p)
	_ = conn.SetReadDeadline(time.Unix(1, 0))
	<-watched
	_ = conn.SetReadDeadline(time.Time{})
	return n, code, !gone.Load() && ctx.Err() == nil
}

func ctlServeIsBadFrame(err error) bool {
	return errors.Is(err, wire.ErrOversize) || errors.Is(err, wire.ErrMalformed)
}

func ctlServeReplyInvalid(conn net.Conn) {
	p, err := wire.EncodeHeader(wire.CtlResponse{Code: wire.CodeInvalid})
	if err != nil {
		return
	}
	ctlServeSend(conn, p)
}

// ctlServeReply answers op with resp, or with invalid when the control gave a code op may not
// answer.
func ctlServeReply(conn net.Conn, op wire.CtlOp, resp wire.CtlResponse) {
	p, err := wire.EncodeCtlResponse(op, resp)
	if err != nil {
		ctlServeReplyInvalid(conn)
		return
	}
	ctlServeSend(conn, p)
}

func ctlServeSend(conn net.Conn, header []byte) {
	if wire.WriteFrame(conn, wire.Frame{Kind: wire.KindHeader, Payload: header}) != nil {
		return
	}
	_ = wire.WriteFrame(conn, wire.Frame{Kind: wire.KindEnd})
}
