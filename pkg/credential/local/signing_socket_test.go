package local

import (
	"bytes"
	"context"
	"crypto/ed25519"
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
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

const (
	signingTenant     = "ten-one"
	signingEnvID      = "env-1"
	signingHelperPath = "/home/dev/bin/ssh-helper"

	// signingGoldenName is the name of the socket of signingTenant,
	// signingEnvID and signingHelperPath. It must not change, or the sockets of
	// running environments could no longer be found after an upgrade.
	signingGoldenName = "611203718c3902d0e5a20300"
)

var (
	signingNamePattern = regexp.MustCompile(`^[0-9a-f]{24}$`)
	signingTempPattern = regexp.MustCompile(`^\.[0-9a-f]{24}\.[0-9a-f]{6}$`)
)

// signingFixture is a carrier with a socket-dir and one open environment.
type signingFixture struct {
	*testCarrier
	ctx     context.Context
	dir     string
	helper  delivery.HelperTarget
	address string
}

// newSigningFixture builds a carrier with a fresh socket directory and holds
// the environment signingEnvID of tenant signingTenant open in it.
func newSigningFixture(t *testing.T, e engine) *signingFixture {
	t.Helper()
	dir := shortSocketDir(t)
	tc := newTestCarrier(t, e, testCarrierOptions{socketDir: dir})
	return signingFixtureOn(t, tc, dir, tc.database.enter(t, signingTenant))
}

// signingFixtureOn holds the environment in tc, which was built on dir, and
// works out its signing socket address.
func signingFixtureOn(t *testing.T, tc *testCarrier, dir string, ctx context.Context) *signingFixture {
	t.Helper()
	hold(t, tc.carrier, ctx, signingEnvID, t.TempDir(), false)
	helper := delivery.HelperTarget{Path: signingHelperPath, Protocol: "ssh-agent", Socket: "/view/agent.sock"}
	address, err := tc.SocketAddress(ctx, signingEnvID, helper)
	if err != nil {
		t.Fatalf("SocketAddress: %v", err)
	}
	return &signingFixture{testCarrier: tc, ctx: ctx, dir: dir, helper: helper, address: address}
}

func (f *signingFixture) place(t *testing.T) {
	t.Helper()
	if err := f.PlaceSocket(f.ctx, signingEnvID, f.helper); err != nil {
		t.Fatalf("PlaceSocket: %v", err)
	}
}

func (f *signingFixture) entries(t *testing.T) []string {
	t.Helper()
	dirEntries, err := os.ReadDir(f.dir)
	if err != nil {
		t.Fatalf("listing the socket directory: %v", err)
	}
	names := make([]string, 0, len(dirEntries))
	for _, entry := range dirEntries {
		names = append(names, entry.Name())
	}
	return names
}

// signingListenerCount is the number of signing listeners c holds.
func signingListenerCount(c *carrier) int {
	c.shutdown.mu.Lock()
	defer c.shutdown.mu.Unlock()
	n := 0
	for entry := range c.shutdown.listeners {
		if _, ok := entry.ln.(*signingListener); ok {
			n++
		}
	}
	return n
}

// signingDial connects to address and closes the connection when the case ends.
func signingDial(t *testing.T, address string) net.Conn {
	t.Helper()
	conn, err := net.Dial("unix", address)
	if err != nil {
		t.Fatalf("connecting to the signing socket: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// signingExchange writes one agent message and reads the answer.
func signingExchange(conn net.Conn, msg []byte) ([]byte, error) {
	if err := conn.SetDeadline(time.Now().Add(coretest.Scale(10 * time.Second))); err != nil {
		return nil, err
	}
	if err := helperwire.WriteAgentMessage(conn, msg); err != nil {
		return nil, err
	}
	return helperwire.ReadAgentMessage(conn, helperwire.MaxAgentMessage)
}

func signingAsk(t *testing.T, conn net.Conn, msg []byte) []byte {
	t.Helper()
	reply, err := signingExchange(conn, msg)
	if err != nil {
		t.Fatalf("exchanging an agent message of type %d: %v", msg[0], err)
	}
	return reply
}

func signingAppendString(dst, s []byte) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(s)))
	return append(dst, s...)
}

// signingSessionBind is a session-bind@openssh.com extension message.
func signingSessionBind(hostKey []byte) []byte {
	msg := signingAppendString([]byte{helperwire.AgentExtension}, []byte("session-bind@openssh.com"))
	msg = signingAppendString(msg, hostKey)
	msg = signingAppendString(msg, []byte("session identifier"))
	msg = signingAppendString(msg, []byte("signature"))
	return append(msg, 0)
}

// signingSignRequest is an SSH_AGENT_SIGN_REQUEST message.
func signingSignRequest(key, data []byte) []byte {
	msg := signingAppendString([]byte{helperwire.AgentSignRequest}, key)
	msg = signingAppendString(msg, data)
	return binary.BigEndian.AppendUint32(msg, 0)
}

// signingReply is a helper answer with the given stdout.
func signingReply(stdout []byte) delivery.HelperReply { return delivery.HelperReply{Stdout: stdout} }

// signingAnswerSuccess makes the stand-in answer every request with success.
func signingAnswerSuccess(f *signingFixture) {
	f.helpers.AnswerFunc = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
		return signingReply(helperwire.Success()), nil
	}
}

// signingLog collects what a logger writes, safe for the goroutines that log.
type signingLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *signingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *signingLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// signingRefuses reports whether a connection to address is refused or finds no socket.
func signingRefuses(address string) bool {
	conn, err := net.Dial("unix", address)
	if err == nil {
		_ = conn.Close()
		return false
	}
	return true
}

// TestSocketAddressDigestName checks the name of a signing socket: 24
// hexadecimal characters of the SHA-256 of the length-prefixed tenant,
// environment and helper path, in socket-dir, the same in a second carrier and
// different when any of the three differs.
func TestSocketAddressDigestName(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		name := filepath.Base(f.address)
		if filepath.Dir(f.address) != f.dir {
			t.Errorf("address %q is not in the socket directory %q", f.address, f.dir)
		}
		if !signingNamePattern.MatchString(name) {
			t.Errorf("name %q is not 24 hexadecimal characters", name)
		}

		var framed bytes.Buffer
		for _, field := range []string{signingTenant, signingEnvID, signingHelperPath} {
			if err := binary.Write(&framed, binary.BigEndian, uint32(len(field))); err != nil {
				t.Fatal(err)
			}
			framed.WriteString(field)
		}
		sum := sha256.Sum256(framed.Bytes())
		if want := hex.EncodeToString(sum[:12]); name != want {
			t.Errorf("name = %s, want the first 12 bytes of the SHA-256 of the framed fields, %s", name, want)
		}
		if name != signingGoldenName {
			t.Errorf("name = %s, want the fixed name %s", name, signingGoldenName)
		}

		restarted := newTestCarrierOn(t, f.database, testCarrierOptions{socketDir: f.dir})
		again, err := restarted.SocketAddress(f.ctx, signingEnvID, f.helper)
		if err != nil || again != f.address {
			t.Errorf("a second carrier computes %q, %v, want %q", again, err, f.address)
		}
		other := f.helper
		other.Socket = "/elsewhere/agent.sock"
		other.Protocol = "something-else"
		if got, err := f.SocketAddress(f.ctx, signingEnvID, other); err != nil || got != f.address {
			t.Errorf("a different Socket and Protocol give %q, %v, want %q", got, err, f.address)
		}

		seen := map[string]string{f.address: "the base item"}
		check := func(what string, ctx context.Context, id string, helper delivery.HelperTarget) {
			got, err := f.SocketAddress(ctx, id, helper)
			if err != nil {
				t.Errorf("SocketAddress with %s: %v", what, err)
				return
			}
			if prior, dup := seen[got]; dup {
				t.Errorf("%s gives the same address as %s", what, prior)
			}
			seen[got] = what
		}
		check("another tenant", f.database.enter(t, "ten-two"), signingEnvID, f.helper)
		check("another environment", f.ctx, "env-2", f.helper)
		check("another helper path", f.ctx, signingEnvID, delivery.HelperTarget{Path: signingHelperPath + "2"})
	})

	t.Run("fields do not run together", func(t *testing.T) {
		pairs := [][2][3]string{
			{{"ab", "c", "d"}, {"a", "bc", "d"}},
			{{"a", "bc", "d"}, {"a", "b", "cd"}},
			{{"", "abc", "d"}, {"abc", "", "d"}},
		}
		for _, pair := range pairs {
			a := signingDigestName(pair[0][0], pair[0][1], pair[0][2])
			b := signingDigestName(pair[1][0], pair[1][1], pair[1][2])
			if a == b {
				t.Errorf("%q and %q name the same socket", pair[0], pair[1])
			}
		}
	})

	t.Run("temporary name", func(t *testing.T) {
		final := signingDigestName(signingTenant, signingEnvID, signingHelperPath)
		first, err := signingTempName(final)
		if err != nil {
			t.Fatal(err)
		}
		second, err := signingTempName(final)
		if err != nil {
			t.Fatal(err)
		}
		if !signingTempPattern.MatchString(first) || len(first) != socketNameLen {
			t.Errorf("temporary name %q is not %d characters of the form .<name>.<6 hex>", first, socketNameLen)
		}
		if first[1:25] != final {
			t.Errorf("temporary name %q does not carry the final name %q", first, final)
		}
		if first == second {
			t.Errorf("two temporary names are both %q", first)
		}
	})
}

// TestSocketAddressUnsupportedWithoutSocketDir checks that a carrier with no
// socket-dir answers ErrUnsupported to SocketAddress and PlaceSocket and has
// nothing to remove.
func TestSocketAddressUnsupportedWithoutSocketDir(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tc := newTestCarrier(t, e, testCarrierOptions{})
		ctx := tc.database.enter(t, signingTenant)
		hold(t, tc.carrier, ctx, signingEnvID, t.TempDir(), false)
		helper := delivery.HelperTarget{Path: signingHelperPath, Protocol: "ssh-agent"}
		if address, err := tc.SocketAddress(ctx, signingEnvID, helper); !errors.Is(err, delivery.ErrUnsupported) || address != "" {
			t.Errorf("SocketAddress = %q, %v, want ErrUnsupported", address, err)
		}
		if err := tc.PlaceSocket(ctx, signingEnvID, helper); !errors.Is(err, delivery.ErrUnsupported) {
			t.Errorf("PlaceSocket = %v, want ErrUnsupported", err)
		}
		if err := tc.RemoveSocket(ctx, signingEnvID, helper); err != nil {
			t.Errorf("RemoveSocket = %v, want nil", err)
		}
	})
}

// TestSocketAddressNoSideEffects checks that SocketAddress creates nothing,
// does not need the environment to be open or even to exist, and fails
// without a tenant in a way that is no delivery sentinel.
func TestSocketAddressNoSideEffects(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		for _, id := range []string{signingEnvID, "unknown-environment"} {
			if _, err := f.SocketAddress(f.ctx, id, f.helper); err != nil {
				t.Errorf("SocketAddress(%s): %v", id, err)
			}
		}
		if names := f.entries(t); len(names) != 0 {
			t.Errorf("SocketAddress left %v in the socket directory", names)
		}
		if n := signingListenerCount(f.carrier); n != 0 {
			t.Errorf("SocketAddress registered %d listeners", n)
		}
		_, err := f.SocketAddress(context.Background(), signingEnvID, f.helper)
		if !errors.Is(err, errNoTenant) {
			t.Errorf("SocketAddress without a tenant = %v, want errNoTenant", err)
		}
		for _, sentinel := range deliverySentinels {
			if errors.Is(err, sentinel) {
				t.Errorf("SocketAddress without a tenant wraps %v", sentinel)
			}
		}
	})
}

// TestPlaceSocketListensThenRenames checks that PlaceSocket listens under a
// temporary name in socket-dir and renames the socket to its final name, that
// the final name is connectable with no temporary name left, and that Stop
// leaves the final file for the next placement or removal.
func TestPlaceSocketListensThenRenames(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		signingAnswerSuccess(f)
		f.place(t)

		if names := f.entries(t); len(names) != 1 || names[0] != filepath.Base(f.address) {
			t.Errorf("the socket directory holds %v, want only %s", names, filepath.Base(f.address))
		}
		info, err := os.Lstat(f.address)
		if err != nil || info.Mode()&fs.ModeSocket == 0 {
			t.Errorf("the final name is %v, %v, want a socket", info, err)
		}
		held := f.signingListenerAt(f.address)
		if held == nil {
			t.Fatal("the listener is not registered with the stop framework")
		}
		bound := held.Addr().String()
		if filepath.Dir(bound) != f.dir || !signingTempPattern.MatchString(filepath.Base(bound)) ||
			len(filepath.Base(bound)) != socketNameLen {
			t.Errorf("the listener is bound to %q, want a %d-character temporary name in %q", bound, socketNameLen, f.dir)
		}
		if filepath.Base(bound)[1:25] != filepath.Base(f.address) {
			t.Errorf("the temporary name %q does not carry the final name", filepath.Base(bound))
		}
		if reply := signingAsk(t, signingDial(t, f.address), []byte{helperwire.AgentRequestIdentities}); !bytes.Equal(reply, helperwire.Success()) {
			t.Errorf("the final name answers %v", reply)
		}

		ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(10*time.Second))
		defer cancel()
		if err = f.stop(ctx); err != nil {
			t.Fatalf("stop: %v", err)
		}
		if _, err = os.Lstat(f.address); err != nil {
			t.Errorf("the final name after Stop: %v, want it left in place", err)
		}
		if !signingRefuses(f.address) {
			t.Error("the socket is connectable after Stop")
		}
		if _, err = os.Lstat(bound); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the temporary name after Stop: %v, want it absent", err)
		}
	})
}

// TestPlaceSocketReplacesLeftover checks that a file a previous process left
// at the final name is replaced.
func TestPlaceSocketReplacesLeftover(t *testing.T) {
	leftovers := map[string]func(t *testing.T, address string){
		"dead socket": func(t *testing.T, address string) {
			ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
			if err != nil {
				t.Fatalf("listening: %v", err)
			}
			ln.SetUnlinkOnClose(false)
			if err = ln.Close(); err != nil {
				t.Fatal(err)
			}
		},
		"regular file": func(t *testing.T, address string) {
			if err := os.WriteFile(address, []byte("left behind"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, leave := range leftovers {
		t.Run(name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				f := newSigningFixture(t, e)
				signingAnswerSuccess(f)
				leave(t, f.address)
				before, err := os.Lstat(f.address)
				if err != nil {
					t.Fatal(err)
				}
				if !signingRefuses(f.address) {
					t.Fatal("the leftover is connectable")
				}
				f.place(t)
				after, err := os.Lstat(f.address)
				if err != nil || os.SameFile(before, after) {
					t.Errorf("the leftover was not replaced: %v, %v", after, err)
				}
				if reply := signingAsk(t, signingDial(t, f.address), []byte{helperwire.AgentRequestIdentities}); !bytes.Equal(reply, helperwire.Success()) {
					t.Errorf("the placed socket answers %v", reply)
				}
				if names := f.entries(t); len(names) != 1 {
					t.Errorf("the socket directory holds %v, want only the final name", names)
				}
			})
		})
	}
}

// TestPlaceSocketRepeatable checks that placing again keeps the listener it
// holds while its file is still its own, makes a new one when the file was
// removed or taken by another process, and holds one listener under
// concurrent placement.
func TestPlaceSocketRepeatable(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("same listener", func(t *testing.T) {
			f := newSigningFixture(t, e)
			signingAnswerSuccess(f)
			f.place(t)
			first := f.signingListenerAt(f.address)
			conn := signingDial(t, f.address)
			f.place(t)
			if second := f.signingListenerAt(f.address); second != first {
				t.Error("placing again replaced the listener")
			}
			if n := signingListenerCount(f.carrier); n != 1 {
				t.Errorf("%d listeners are registered, want 1", n)
			}
			if reply := signingAsk(t, conn, []byte{helperwire.AgentRequestIdentities}); !bytes.Equal(reply, helperwire.Success()) {
				t.Errorf("a connection made before the second placement answers %v", reply)
			}
			if names := f.entries(t); len(names) != 1 {
				t.Errorf("the socket directory holds %v", names)
			}
		})

		t.Run("concurrent", func(t *testing.T) {
			f := newSigningFixture(t, e)
			var wg sync.WaitGroup
			errs := make(chan error, 8)
			for range 8 {
				wg.Go(func() { errs <- f.PlaceSocket(f.ctx, signingEnvID, f.helper) })
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Errorf("PlaceSocket: %v", err)
				}
			}
			if n := signingListenerCount(f.carrier); n != 1 {
				t.Errorf("%d listeners are registered, want 1", n)
			}
			if names := f.entries(t); len(names) != 1 {
				t.Errorf("the socket directory holds %v", names)
			}
		})

		t.Run("file removed", func(t *testing.T) {
			f := newSigningFixture(t, e)
			signingAnswerSuccess(f)
			f.place(t)
			first := f.signingListenerAt(f.address)
			if err := os.Remove(f.address); err != nil {
				t.Fatal(err)
			}
			f.place(t)
			if second := f.signingListenerAt(f.address); second == first || second == nil {
				t.Errorf("listener after the file was removed = %p, want a new one (was %p)", second, first)
			}
			if n := signingListenerCount(f.carrier); n != 1 {
				t.Errorf("%d listeners are registered, want 1", n)
			}
			if reply := signingAsk(t, signingDial(t, f.address), []byte{helperwire.AgentRequestIdentities}); !bytes.Equal(reply, helperwire.Success()) {
				t.Errorf("the new socket answers %v", reply)
			}
		})

		t.Run("address taken by another process", func(t *testing.T) {
			f := newSigningFixture(t, e)
			signingAnswerSuccess(f)
			other := signingFixtureOn(t, newTestCarrierOn(t, f.database, testCarrierOptions{socketDir: f.dir}), f.dir, f.ctx)
			signingAnswerSuccess(other)

			f.place(t)
			first := f.signingListenerAt(f.address)
			other.place(t)
			signingAsk(t, signingDial(t, f.address), []byte{helperwire.AgentRequestIdentities})
			if n := len(f.helpers.Calls()); n != 0 {
				t.Errorf("the replaced socket was still served by the first carrier (%d calls)", n)
			}
			if n := len(other.helpers.Calls()); n != 1 {
				t.Errorf("the second carrier answered %d requests, want 1", n)
			}

			f.place(t)
			if second := f.signingListenerAt(f.address); second == first || second == nil {
				t.Errorf("listener after another process took the address = %p, want a new one (was %p)", second, first)
			}
			signingAsk(t, signingDial(t, f.address), []byte{helperwire.AgentRequestIdentities})
			if n := len(f.helpers.Calls()); n != 1 {
				t.Errorf("the first carrier answered %d requests after placing again, want 1", n)
			}
			if n := signingListenerCount(f.carrier); n != 1 {
				t.Errorf("%d listeners are registered, want 1", n)
			}
		})
	})
}

// TestPlaceSocketNotRunning checks the answers for an environment this
// process does not hold: ErrNotRunning when it has a record, ErrGone when it
// has none, and an error that is no delivery sentinel without a tenant. None
// of them creates anything.
func TestPlaceSocketNotRunning(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		f.database.insertEnvironment(t, environmentRow{
			TenantID: signingTenant, ID: "idle", Root: "/recorded/idle", Host: testHost, OpenedAt: 1,
		})
		if err := f.PlaceSocket(f.ctx, "idle", f.helper); !errors.Is(err, delivery.ErrNotRunning) {
			t.Errorf("PlaceSocket(idle) = %v, want ErrNotRunning", err)
		}
		if err := f.PlaceSocket(f.ctx, "absent", f.helper); !errors.Is(err, delivery.ErrGone) {
			t.Errorf("PlaceSocket(absent) = %v, want ErrGone", err)
		}
		err := f.PlaceSocket(context.Background(), signingEnvID, f.helper)
		if !errors.Is(err, errNoTenant) {
			t.Errorf("PlaceSocket without a tenant = %v, want errNoTenant", err)
		}
		for _, sentinel := range deliverySentinels {
			if errors.Is(err, sentinel) {
				t.Errorf("PlaceSocket without a tenant wraps %v", sentinel)
			}
		}
		if names := f.entries(t); len(names) != 0 {
			t.Errorf("the failed placements left %v", names)
		}
		if n := signingListenerCount(f.carrier); n != 0 {
			t.Errorf("the failed placements registered %d listeners", n)
		}
	})
}

// TestSigningForwardsWithHostKey checks what reaches Answer: the environment,
// tenant and helper path of the socket, the message without its length
// prefix, and the host key the connection last reported by session-bind, not
// another connection's. The answer goes back with a length prefix.
func TestSigningForwardsWithHostKey(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		signingAnswerSuccess(f)
		f.place(t)

		hostOne, hostTwo := []byte("host key one"), []byte("host key two")
		list := []byte{helperwire.AgentRequestIdentities}
		sign := signingSignRequest([]byte("key blob"), []byte("data to sign"))
		bindOne, bindTwo := signingSessionBind(hostOne), signingSessionBind(hostTwo)

		bound, other := signingDial(t, f.address), signingDial(t, f.address)
		steps := []struct {
			conn    net.Conn
			msg     []byte
			hostKey []byte
		}{
			{bound, list, nil},
			{bound, bindOne, hostOne},
			{bound, sign, hostOne},
			{other, sign, nil},
			{bound, bindTwo, hostTwo},
			{bound, sign, hostTwo},
			{other, list, nil},
			{signingDial(t, f.address), sign, nil},
		}
		for _, step := range steps {
			if reply := signingAsk(t, step.conn, step.msg); !bytes.Equal(reply, helperwire.Success()) {
				t.Fatalf("the reply to message %d is %v, want success", step.msg[0], reply)
			}
		}
		calls := f.helpers.Calls()
		if len(calls) != len(steps) {
			t.Fatalf("Answer was called %d times, want %d", len(calls), len(steps))
		}
		for i, step := range steps {
			call := calls[i]
			if call.Env != (delivery.Environment{Kind: Kind, ID: signingEnvID}) || call.Tenant != signingTenant {
				t.Errorf("call %d: environment %+v of tenant %q", i, call.Env, call.Tenant)
			}
			if call.Request.Path != signingHelperPath || len(call.Request.Args) != 0 {
				t.Errorf("call %d: path %q and arguments %q", i, call.Request.Path, call.Request.Args)
			}
			if !bytes.Equal(call.Request.Stdin, step.msg) {
				t.Errorf("call %d: stdin %v, want the message %v without a length prefix", i, call.Request.Stdin, step.msg)
			}
			if !bytes.Equal(call.Request.HostKey, step.hostKey) || (step.hostKey == nil) != (call.Request.HostKey == nil) {
				t.Errorf("call %d: host key %q, want %q", i, call.Request.HostKey, step.hostKey)
			}
		}
	})
}

// TestSigningInteropWithAgentClient checks the socket against the agent
// client of golang.org/x/crypto/ssh: it lists the key and gets a signature
// that verifies, and a key the stand-in does not hold is refused.
func TestSigningInteropWithAgentClient(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(private)
		if err != nil {
			t.Fatal(err)
		}
		blob := signer.PublicKey().Marshal()

		f := newSigningFixture(t, e)
		f.helpers.AnswerFunc = func(_ context.Context, _ delivery.Environment, r delivery.HelperRequest) (delivery.HelperReply, error) {
			switch r.Stdin[0] {
			case helperwire.AgentRequestIdentities:
				return signingReply(helperwire.IdentitiesAnswer([]helperwire.AgentIdentity{{Blob: blob, Comment: "test key"}})), nil
			case helperwire.AgentSignRequest:
				req, parseErr := helperwire.ParseSignRequest(r.Stdin)
				if parseErr != nil {
					return delivery.HelperReply{}, parseErr
				}
				if !bytes.Equal(req.Key, blob) {
					return signingReply(helperwire.Failure()), nil
				}
				sig, signErr := signer.Sign(rand.Reader, req.Data)
				if signErr != nil {
					return delivery.HelperReply{}, signErr
				}
				return signingReply(helperwire.SignResponse(ssh.Marshal(sig))), nil
			}
			return signingReply(helperwire.Failure()), nil
		}
		f.place(t)

		client := agent.NewClient(signingDial(t, f.address))
		keys, err := client.List()
		if err != nil || len(keys) != 1 || !bytes.Equal(keys[0].Blob, blob) || keys[0].Comment != "test key" {
			t.Fatalf("List = %v, %v, want the one key", keys, err)
		}
		data := []byte("the data a client asks to sign")
		sig, err := client.Sign(signer.PublicKey(), data)
		if err != nil {
			t.Fatalf("Sign: %v", err)
		}
		if err = signer.PublicKey().Verify(data, sig); err != nil {
			t.Errorf("the signature does not verify: %v", err)
		}
		_, otherPrivate, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		stranger, err := ssh.NewSignerFromKey(otherPrivate)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = client.Sign(stranger.PublicKey(), data); err == nil {
			t.Error("a key the stand-in does not hold was signed with")
		}
		if keys, err = client.List(); err != nil || len(keys) != 1 {
			t.Errorf("List after a refused signature = %v, %v, want the connection still usable", keys, err)
		}
	})
}

// TestSigningAnswerNotFoundKeepsConnection checks that an Answer that reports
// no helper item in the plan, as it does once a plan without the agent has been
// applied, is written back as SSH_AGENT_FAILURE with the connection kept.
func TestSigningAnswerNotFoundKeepsConnection(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		f.logger = slog.New(slog.NewTextHandler(&signingLog{}, nil))
		f.helpers.AnswerFunc = func(context.Context, delivery.Environment, delivery.HelperRequest) (delivery.HelperReply, error) {
			return delivery.HelperReply{}, fmt.Errorf("the plan has no such helper: %w", delivery.ErrNotFound)
		}
		f.place(t)

		conn := signingDial(t, f.address)
		for i := range 2 {
			if reply := signingAsk(t, conn, []byte{1}); !bytes.Equal(reply, helperwire.Failure()) {
				t.Errorf("reply %d is %v, want SSH_AGENT_FAILURE", i, reply)
			}
		}
	})
}

// TestSigningFailureKeepsConnection checks that an Answer error and an empty
// answer are written back as SSH_AGENT_FAILURE with the connection kept, and
// that a message that cannot be read closes the connection without Answer
// being called.
func TestSigningFailureKeepsConnection(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		var logged signingLog
		f.logger = slog.New(slog.NewTextHandler(&logged, nil))
		f.helpers.AnswerFunc = func(_ context.Context, _ delivery.Environment, r delivery.HelperRequest) (delivery.HelperReply, error) {
			switch r.Stdin[0] {
			case 1:
				return delivery.HelperReply{}, errors.New("the stand-in cannot answer")
			case 2:
				return delivery.HelperReply{}, nil
			}
			return signingReply(helperwire.Success()), nil
		}
		f.place(t)

		t.Run("failures", func(t *testing.T) {
			conn := signingDial(t, f.address)
			for _, c := range []struct {
				msg  byte
				want []byte
			}{
				{1, helperwire.Failure()},
				{2, helperwire.Failure()},
				{3, helperwire.Success()},
				{1, helperwire.Failure()},
				{3, helperwire.Success()},
			} {
				if reply := signingAsk(t, conn, []byte{c.msg}); !bytes.Equal(reply, c.want) {
					t.Errorf("the reply to message %d is %v, want %v", c.msg, reply, c.want)
				}
			}
			lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
			if len(lines) != 2 {
				t.Fatalf("the two failed answers logged %d lines: %q", len(lines), lines)
			}
			for _, line := range lines {
				if !strings.Contains(line, "level=WARN") || !strings.Contains(line, "environment_id=env-1") ||
					!strings.Contains(line, "the stand-in cannot answer") {
					t.Errorf("log line %q is not a warning naming the environment and the cause", line)
				}
			}
		})

		unreadable := map[string]func(t *testing.T, conn *net.UnixConn){
			"over the limit": func(t *testing.T, conn *net.UnixConn) {
				prefix := binary.BigEndian.AppendUint32(nil, helperwire.MaxAgentMessage+1)
				if _, err := conn.Write(prefix); err != nil {
					t.Fatal(err)
				}
			},
			"empty": func(t *testing.T, conn *net.UnixConn) {
				if _, err := conn.Write(binary.BigEndian.AppendUint32(nil, 0)); err != nil {
					t.Fatal(err)
				}
			},
			"cut short": func(t *testing.T, conn *net.UnixConn) {
				if _, err := conn.Write(append(binary.BigEndian.AppendUint32(nil, 10), 3, 3, 3)); err != nil {
					t.Fatal(err)
				}
				if err := conn.CloseWrite(); err != nil {
					t.Fatal(err)
				}
			},
		}
		for name, send := range unreadable {
			t.Run(name, func(t *testing.T) {
				before := len(f.helpers.Calls())
				conn, ok := signingDial(t, f.address).(*net.UnixConn)
				if !ok {
					t.Fatal("the connection is not a unix connection")
				}
				send(t, conn)
				if err := conn.SetReadDeadline(time.Now().Add(coretest.Scale(10 * time.Second))); err != nil {
					t.Fatal(err)
				}
				if msg, err := helperwire.ReadAgentMessage(conn, helperwire.MaxAgentMessage); err == nil {
					t.Errorf("read %v, want the connection closed", msg)
				} else if errors.Is(err, os.ErrDeadlineExceeded) {
					t.Errorf("the connection was not closed: %v", err)
				}
				if after := len(f.helpers.Calls()); after != before {
					t.Errorf("Answer was called %d times for an unreadable message", after-before)
				}
			})
		}
	})
}

// TestSigningFailsWhileStopping checks that once Stop has begun, a message on
// an open connection is answered SSH_AGENT_FAILURE without reaching Answer and
// the connection stays usable, Stop waits for the message being answered, the
// connections that remain are closed when it ends, and PlaceSocket afterwards
// answers errStopped without listening.
func TestSigningFailsWhileStopping(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		entered, release := make(chan struct{}), make(chan struct{})
		f.helpers.AnswerFunc = func(_ context.Context, _ delivery.Environment, r delivery.HelperRequest) (delivery.HelperReply, error) {
			if r.Stdin[0] == 99 {
				close(entered)
				select {
				case <-release:
				case <-time.After(coretest.Scale(10 * time.Second)):
					return delivery.HelperReply{}, errors.New("the stand-in was never released")
				}
			}
			return signingReply(helperwire.Success()), nil
		}
		f.place(t)

		busy, idle := signingDial(t, f.address), signingDial(t, f.address)
		if reply := signingAsk(t, idle, []byte{1}); !bytes.Equal(reply, helperwire.Success()) {
			t.Fatalf("the reply before Stop is %v", reply)
		}
		type result struct {
			reply []byte
			err   error
		}
		answered := make(chan result, 1)
		go func() {
			reply, err := signingExchange(busy, []byte{99})
			answered <- result{reply, err}
		}()
		select {
		case <-entered:
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Fatal("the request never reached Answer")
		}

		stopped := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(10*time.Second))
			defer cancel()
			stopped <- f.stop(ctx)
		}()
		waitUntil(t, "Stop has begun", f.shutdown.stopping)

		for i := range 2 {
			if reply := signingAsk(t, idle, []byte{byte(2 + i)}); !bytes.Equal(reply, helperwire.Failure()) {
				t.Errorf("the reply during Stop is %v, want failure", reply)
			}
		}
		if n := len(f.helpers.Calls()); n != 2 {
			t.Errorf("Answer was called %d times, want 2 (the first request and the one in flight)", n)
		}
		select {
		case err := <-stopped:
			t.Fatalf("Stop returned %v while a message was being answered", err)
		default:
		}

		close(release)
		select {
		case got := <-answered:
			if got.err != nil || !bytes.Equal(got.reply, helperwire.Success()) {
				t.Errorf("the message in flight was answered %v, %v, want success", got.reply, got.err)
			}
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Fatal("the message in flight was never answered")
		}
		select {
		case err := <-stopped:
			if err != nil {
				t.Errorf("Stop = %v, want nil", err)
			}
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Fatal("Stop did not return after the message was answered")
		}
		waitUntil(t, "the idle connection is closed after Stop", func() bool {
			_, err := signingExchange(idle, []byte{4})
			return err != nil
		})
		waitUntil(t, "the socket refuses connections after Stop", func() bool { return signingRefuses(f.address) })
		if err := f.PlaceSocket(f.ctx, signingEnvID, f.helper); !errors.Is(err, errStopped) {
			t.Errorf("PlaceSocket after Stop = %v, want errStopped", err)
		}
		if !signingRefuses(f.address) {
			t.Error("the socket is connectable after a PlaceSocket that followed Stop")
		}
	})
}

// TestSigningTenantEntryAStopCancelsIsLoggedAtDebug checks that a tenant that
// cannot be entered because Stop cancelled the answer context, after the
// answer passed the stop check, is answered SSH_AGENT_FAILURE with a Debug
// line, while a passed deadline, a failing roster and a cancellation error
// under a live context are still logged as a Warn.
func TestSigningTenantEntryAStopCancelsIsLoggedAtDebug(t *testing.T) {
	check := func(name, level string, enter func(t *testing.T, c *carrier) func(ctx context.Context) error) {
		t.Run(name, func(t *testing.T) {
			var logged signingLog
			roster := &enterCatalog{}
			c := newCarrier(deps{
				Catalog: roster,
				Helpers: &fakeHelpers{},
				Logger:  slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})),
			})
			roster.enter = enter(t, c)
			s := &signingListener{owner: c, key: envKey{tenant: signingTenant, id: signingEnvID}, helperPath: signingHelperPath}
			if reply := s.answer([]byte{1}, nil); !bytes.Equal(reply, helperwire.Failure()) {
				t.Errorf("the reply is %v, want failure", reply)
			}
			lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
			if len(lines) != 1 || !strings.Contains(lines[0], "level="+level) ||
				!strings.Contains(lines[0], "entering the tenant of a signing connection failed") {
				t.Errorf("the log is %q, want one %s line saying the tenant was not entered", lines, level)
			}
		})
	}
	check("a stop that cancels the answer context", "DEBUG", func(t *testing.T, c *carrier) func(context.Context) error {
		return func(ctx context.Context) error {
			if err := c.shutdown.stop(context.Background()); err != nil {
				t.Errorf("stop = %v", err)
			}
			return ctx.Err()
		}
	})
	check("a passed deadline", "WARN", func(t *testing.T, c *carrier) func(context.Context) error {
		expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
		t.Cleanup(stop)
		c.shutdown.answerCtx = expired
		return func(ctx context.Context) error { return ctx.Err() }
	})
	check("a failing roster", "WARN", func(*testing.T, *carrier) func(context.Context) error {
		return func(context.Context) error { return errors.New("the roster is down") }
	})
	check("a cancellation error under a live context", "WARN", func(*testing.T, *carrier) func(context.Context) error {
		return func(context.Context) error { return fmt.Errorf("a roster read: %w", context.Canceled) }
	})
}

// TestRemoveSocketDeletesFinalName checks that RemoveSocket closes the
// listener and its connections and deletes the file at the final name, which
// closing the listener leaves behind, and that placing works again after it.
func TestRemoveSocketDeletesFinalName(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		signingAnswerSuccess(f)
		f.place(t)
		held := f.signingListenerAt(f.address)
		conn := signingDial(t, f.address)
		signingAsk(t, conn, []byte{1})

		if err := held.Close(); err != nil {
			t.Fatalf("closing the listener: %v", err)
		}
		if _, err := os.Lstat(f.address); err != nil {
			t.Fatalf("closing the listener left the final name as %v, want it present", err)
		}
		if !signingRefuses(f.address) {
			t.Fatal("the closed listener is connectable")
		}

		onlyPath := delivery.HelperTarget{Path: signingHelperPath}
		if err := f.RemoveSocket(f.ctx, signingEnvID, onlyPath); err != nil {
			t.Fatalf("RemoveSocket: %v", err)
		}
		if _, err := os.Lstat(f.address); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the final name after RemoveSocket: %v, want it absent", err)
		}
		if f.signingListenerAt(f.address) != nil || signingListenerCount(f.carrier) != 0 {
			t.Error("the listener is still registered after RemoveSocket")
		}
		if _, err := signingExchange(conn, []byte{1}); err == nil {
			t.Error("a connection made before RemoveSocket is still open")
		}
		if err := f.RemoveSocket(f.ctx, signingEnvID, onlyPath); err != nil {
			t.Errorf("RemoveSocket again = %v, want nil", err)
		}

		f.place(t)
		if reply := signingAsk(t, signingDial(t, f.address), []byte{1}); !bytes.Equal(reply, helperwire.Success()) {
			t.Errorf("the socket placed again answers %v", reply)
		}
		if err := f.RemoveSocket(f.ctx, signingEnvID, onlyPath); err != nil {
			t.Fatalf("RemoveSocket: %v", err)
		}
		if !signingRefuses(f.address) {
			t.Error("the socket is connectable after RemoveSocket")
		}
		if names := f.entries(t); len(names) != 0 {
			t.Errorf("the socket directory holds %v after RemoveSocket", names)
		}
	})
}

// TestRemoveSocketWithoutListener checks that RemoveSocket succeeds when there
// is nothing to remove, deletes a leftover final name even when the
// environment is not open, leaves other files alone and does not read the
// environment table.
func TestRemoveSocketWithoutListener(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		if err := f.RemoveSocket(f.ctx, signingEnvID, f.helper); err != nil {
			t.Errorf("RemoveSocket with nothing placed = %v, want nil", err)
		}

		bystander := filepath.Join(f.dir, "bystander")
		if err := os.WriteFile(bystander, []byte("not ours"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"idle", "absent"} {
			if id == "idle" {
				f.database.insertEnvironment(t, environmentRow{
					TenantID: signingTenant, ID: id, Root: "/recorded/idle", Host: testHost, OpenedAt: 1,
				})
			}
			address, err := f.SocketAddress(f.ctx, id, f.helper)
			if err != nil {
				t.Fatal(err)
			}
			ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			ln.SetUnlinkOnClose(false)
			if err = ln.Close(); err != nil {
				t.Fatal(err)
			}
			if err = f.RemoveSocket(f.ctx, id, f.helper); err != nil {
				t.Errorf("RemoveSocket(%s) = %v, want nil", id, err)
			}
			if _, err = os.Lstat(address); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the leftover of %s after RemoveSocket: %v, want it absent", id, err)
			}
		}
		if _, err := os.Lstat(bystander); err != nil {
			t.Errorf("RemoveSocket touched another file: %v", err)
		}
		if err := f.RemoveSocket(context.Background(), signingEnvID, f.helper); !errors.Is(err, errNoTenant) {
			t.Errorf("RemoveSocket without a tenant = %v, want errNoTenant", err)
		}
	})
}

// TestSigningConcurrentConnections checks that many connections served at once
// each keep their own host key.
func TestSigningConcurrentConnections(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newSigningFixture(t, e)
		f.helpers.AnswerFunc = func(_ context.Context, _ delivery.Environment, r delivery.HelperRequest) (delivery.HelperReply, error) {
			return signingReply(append([]byte{helperwire.AgentSuccess}, r.HostKey...)), nil
		}
		f.place(t)

		const connections, rounds = 16, 20
		var wg sync.WaitGroup
		for i := range connections {
			wg.Go(func() {
				conn, err := net.Dial("unix", f.address)
				if err != nil {
					t.Errorf("connection %d: %v", i, err)
					return
				}
				defer conn.Close()
				var hostKey []byte
				if i%4 != 0 {
					hostKey = fmt.Appendf(nil, "host key of connection %02d", i)
					if _, err = signingExchange(conn, signingSessionBind(hostKey)); err != nil {
						t.Errorf("connection %d: session-bind: %v", i, err)
						return
					}
				}
				want := append([]byte{helperwire.AgentSuccess}, hostKey...)
				for round := range rounds {
					reply, exchangeErr := signingExchange(conn, signingSignRequest([]byte("key"), fmt.Appendf(nil, "data %d", round)))
					if exchangeErr != nil {
						t.Errorf("connection %d round %d: %v", i, round, exchangeErr)
						return
					}
					if !bytes.Equal(reply, want) {
						t.Errorf("connection %d round %d: reply %q, want %q", i, round, reply, want)
						return
					}
				}
			})
		}
		wg.Wait()
	})
}
