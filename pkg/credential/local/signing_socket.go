package local

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	// signingDigestBytes is how many bytes of the SHA-256 digest name a
	// signing socket; the name is their hexadecimal form.
	signingDigestBytes = 12
	// signingSuffixBytes is how many random bytes make a temporary name unique;
	// the name carries their hexadecimal form.
	signingSuffixBytes = 3
	// signingWriteTimeout bounds the write of one answer to a client that does
	// not read it.
	signingWriteTimeout = 30 * time.Second
	// signingAcceptBackoff is the pause after a failed accept on a socket that
	// is still open.
	signingAcceptBackoff = 50 * time.Millisecond
)

// signingDigestName names the signing socket of a helper item: the hex of the
// first signingDigestBytes bytes of the SHA-256 of the tenant, the environment
// id and the helper path, each preceded by its length as four bytes.
func signingDigestName(tenantID, envID, helperPath string) string {
	var framed []byte
	for _, field := range []string{tenantID, envID, helperPath} {
		framed = binary.BigEndian.AppendUint32(framed, uint32(len(field))) //nolint:gosec // G115: a field over MaxUint32 bytes cannot be an identifier or a path.
		framed = append(framed, field...)
	}
	digest := sha256.Sum256(framed)
	return hex.EncodeToString(digest[:signingDigestBytes])
}

// signingTempName is the name a socket listens under before it is renamed to
// final: a dot, final, a dot and signingSuffixBytes random bytes in hex.
func signingTempName(final string) (string, error) {
	var suffix [signingSuffixBytes]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("%s: drawing a temporary socket name: %w", ModuleName, err)
	}
	return "." + final + "." + hex.EncodeToString(suffix[:]), nil
}

// signingAddress is the address of the signing socket of a helper item.
func (c *carrier) signingAddress(key envKey, helperPath string) string {
	return filepath.Join(c.cfg.socketDir, signingDigestName(key.tenant, key.id, helperPath))
}

// SocketAddress returns where the signing socket of helper lies in socket-dir.
// It touches nothing and does not need the environment to be open.
func (c *carrier) SocketAddress(ctx context.Context, id string, helper delivery.HelperTarget) (string, error) {
	if c.cfg.socketDir == "" {
		return "", delivery.ErrUnsupported
	}
	key, err := keyOf(ctx, id)
	if err != nil {
		return "", err
	}
	return c.signingAddress(key, helper.Path), nil
}

// PlaceSocket makes the signing socket of helper connectable. It listens under
// a temporary name and renames the socket into place, so a leftover of an
// earlier process is replaced and a client never meets a half-made socket.
// Placing a socket this process still holds at its address does nothing.
func (c *carrier) PlaceSocket(ctx context.Context, id string, helper delivery.HelperTarget) error {
	if _, err := c.writableRoot(ctx, id); err != nil {
		return err
	}
	if c.cfg.socketDir == "" {
		return fmt.Errorf("%w: %s is not configured, so no signing socket can be placed", delivery.ErrUnsupported, socketDirKey)
	}
	key, err := keyOf(ctx, id)
	if err != nil {
		return err
	}
	address := c.signingAddress(key, helper.Path)

	c.signingPlace.Lock()
	defer c.signingPlace.Unlock()
	if c.shutdown.stopping() {
		return fmt.Errorf("%s: placing the signing entry of environment %s: %w", ModuleName, key.id, errStopped)
	}
	if held := c.signingListenerAt(address); held != nil {
		if held.stillBound() {
			return nil
		}
		c.retireSigning(held)
	}
	return c.signingListen(key, helper.Path, address)
}

// signingListen listens under a temporary name next to address, registers the
// listener with the stop framework and renames the socket to address.
func (c *carrier) signingListen(key envKey, helperPath, address string) error {
	temporary, err := signingTempName(filepath.Base(address))
	if err != nil {
		return err
	}
	temporary = filepath.Join(filepath.Dir(address), temporary)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: temporary, Net: "unix"})
	if err != nil {
		return fmt.Errorf("%s: listening for the signing entry of environment %s: %w", ModuleName, key.id, err)
	}
	sl := &signingListener{
		UnixListener: ln,
		owner:        c,
		key:          key,
		helperPath:   helperPath,
		address:      address,
		conns:        map[net.Conn]struct{}{},
	}
	if sl.release, err = c.shutdown.addListener(sl, ""); err != nil {
		_ = ln.Close()
		return fmt.Errorf("%s: placing the signing entry of environment %s: %w", ModuleName, key.id, err)
	}
	if err = os.Rename(temporary, address); err != nil {
		sl.release()
		_ = ln.Close()
		return fmt.Errorf("%s: moving the signing entry of environment %s into place: %w", ModuleName, key.id, err)
	}
	// The listener's own name is the temporary one, which no longer exists;
	// closing it must not remove whatever may come to hold that name.
	ln.SetUnlinkOnClose(false)
	if sl.info, err = os.Lstat(address); err != nil {
		sl.release()
		_ = ln.Close()
		_ = os.Remove(address)
		return fmt.Errorf("%s: inspecting the signing entry of environment %s: %w", ModuleName, key.id, err)
	}
	c.signingMu.Lock()
	c.signingAt[address] = sl
	c.signingMu.Unlock()
	go sl.accept()
	return nil
}

// RemoveSocket closes this process's listener at the address of helper and the
// connections on it, and removes the file at that address. A listener's Close
// removes only the name it was bound under, so the file is removed here.
func (c *carrier) RemoveSocket(ctx context.Context, id string, helper delivery.HelperTarget) error {
	if c.cfg.socketDir == "" {
		return nil
	}
	key, err := keyOf(ctx, id)
	if err != nil {
		return err
	}
	address := c.signingAddress(key, helper.Path)

	c.signingPlace.Lock()
	defer c.signingPlace.Unlock()
	if held := c.signingListenerAt(address); held != nil {
		c.retireSigning(held)
	}
	if err = os.Remove(address); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: removing the signing entry of environment %s: %w", ModuleName, id, err)
	}
	return nil
}

// signingListenerAt returns the signing listener this carrier holds at
// address, nil when there is none.
func (c *carrier) signingListenerAt(address string) *signingListener {
	c.signingMu.Lock()
	defer c.signingMu.Unlock()
	return c.signingAt[address]
}

// retireSigning retires sl and forgets it. The caller holds signingPlace.
func (c *carrier) retireSigning(sl *signingListener) {
	sl.retire()
	c.signingMu.Lock()
	if c.signingAt[sl.address] == sl {
		delete(c.signingAt, sl.address)
	}
	c.signingMu.Unlock()
}

// signingListener is the listener of one signing socket. It is registered with
// the stop framework, which closes it through the Close it inherits from the
// unix listener. info and release are written and read only under
// signingPlace, and retired and conns under mu.
type signingListener struct {
	*net.UnixListener
	owner      *carrier
	key        envKey
	helperPath string
	address    string
	// info describes the socket file at address as the rename left it.
	info fs.FileInfo
	// release drops the registration with the stop framework.
	release func()

	mu      sync.Mutex
	retired bool
	conns   map[net.Conn]struct{}
}

// stillBound reports whether the file at the listener's address is the socket
// it was renamed into place as.
func (s *signingListener) stillBound() bool {
	s.mu.Lock()
	retired := s.retired
	s.mu.Unlock()
	if retired {
		return false
	}
	current, err := os.Lstat(s.address)
	return err == nil && os.SameFile(current, s.info)
}

// retire closes the listener and every connection on it and drops its
// registration. The file at the address is left to the caller.
func (s *signingListener) retire() {
	s.release()
	_ = s.Close()
	s.mu.Lock()
	s.retired = true
	conns := make([]net.Conn, 0, len(s.conns))
	for conn := range s.conns {
		conns = append(conns, conn)
	}
	s.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

// addConn records conn; it reports false once the listener is retired.
func (s *signingListener) addConn(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retired {
		return false
	}
	s.conns[conn] = struct{}{}
	return true
}

func (s *signingListener) dropConn(conn net.Conn) {
	s.mu.Lock()
	delete(s.conns, conn)
	s.mu.Unlock()
	_ = conn.Close()
}

// accept serves each connection on its own goroutine until the listener is
// closed.
func (s *signingListener) accept() {
	for {
		conn, err := s.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			s.owner.logger.Warn("accepting a signing connection failed",
				"environment_id", s.key.id, "error", err)
			time.Sleep(signingAcceptBackoff)
			continue
		}
		go s.serve(conn)
	}
}

// serve answers the messages of one connection in turn. A connection counts as
// being served with the stop framework only while a message is being answered,
// so an idle connection does not hold up Stop; when Stop is over it closes the
// connections that remain.
func (s *signingListener) serve(conn net.Conn) {
	if !s.addConn(conn) {
		_ = conn.Close()
		return
	}
	defer s.dropConn(conn)
	shutdown := s.owner.shutdown
	defer context.AfterFunc(shutdown.answerContext(), func() { _ = conn.Close() })()

	var hostKey []byte
	for {
		msg, err := helperwire.ReadAgentMessage(conn, helperwire.MaxAgentMessage)
		if err != nil {
			return
		}
		if key, ok := helperwire.ParseSessionBind(msg); ok {
			hostKey = key
		}
		done := shutdown.track(conn)
		reply := s.answer(msg, hostKey)
		err = conn.SetWriteDeadline(time.Now().Add(signingWriteTimeout))
		if err == nil {
			err = helperwire.WriteAgentMessage(conn, reply)
		}
		done()
		if err != nil {
			return
		}
	}
}

// answer returns the reply to one agent message, SSH_AGENT_FAILURE when the
// carrier is stopping or the answer cannot be had.
func (s *signingListener) answer(msg, hostKey []byte) []byte {
	c := s.owner
	if c.shutdown.stopping() {
		return helperwire.Failure()
	}
	answerCtx := c.shutdown.answerContext()
	ctx, err := c.catalog.EnterRegistered(answerCtx, tenant.ID(s.key.tenant))
	if err != nil {
		c.logger.Log(answerCtx, stopLevel(answerCtx, slog.LevelWarn), "entering the tenant of a signing connection failed",
			"environment_id", s.key.id, "error", err)
		return helperwire.Failure()
	}
	reply, err := c.helpers.Answer(ctx, delivery.Environment{Kind: Kind, ID: s.key.id}, delivery.HelperRequest{
		Path:    s.helperPath,
		Stdin:   msg,
		HostKey: hostKey,
	})
	if err != nil {
		if !c.shutdown.stopping() {
			c.logger.Warn("answering a signing request failed", "environment_id", s.key.id, "error", err)
		}
		return helperwire.Failure()
	}
	if len(reply.Stdout) == 0 {
		return helperwire.Failure()
	}
	return reply.Stdout
}
