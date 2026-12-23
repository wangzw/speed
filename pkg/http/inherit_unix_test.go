//go:build unix

package http

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	nethttp "net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/log"
)

type inheritedSocket struct {
	listener *net.TCPListener
	file     *os.File
	fd       int
	addr     string
}

func openInheritedSocket(t *testing.T) inheritedSocket {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("binding the socket the listener will inherit: %v", err)
	}
	tcp, ok := ln.(*net.TCPListener)
	if !ok {
		_ = ln.Close()
		t.Fatalf("net.Listen returned %T, not a TCP listener", ln)
	}
	file, err := tcp.File()
	if err != nil {
		_ = tcp.Close()
		t.Fatalf("taking a descriptor for the bound listener: %v", err)
	}
	s := inheritedSocket{
		listener: tcp,
		file:     file,
		fd:       int(file.Fd()),
		addr:     tcp.Addr().String(),
	}
	t.Cleanup(func() {
		_ = file.Close()
		_ = tcp.Close()
	})
	return s
}

func (s inheritedSocket) address() string { return fmt.Sprintf("fd:%d", s.fd) }

// unixSocketPathInShortDir returns a socket path at most 103 bytes so it fits sun_path (108 on
// Linux, 104 on macOS), in t.TempDir() when it fits and otherwise in a per-test directory under
// /tmp.
func unixSocketPathInShortDir(t *testing.T) string {
	t.Helper()
	if path := filepath.Join(t.TempDir(), "inherited.sock"); len(path) <= 103 {
		return path
	}
	dir, err := os.MkdirTemp("/tmp", "speed-sock-")
	if err != nil {
		t.Fatalf("creating a short directory for a unix-domain socket: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "inherited.sock")
	if len(path) > 103 {
		t.Fatalf("unix-domain socket path %q is %d bytes, want at most 103 so it fits sun_path", path, len(path))
	}
	return path
}

func inheritedConfig(address string) moduleConfig {
	return moduleConfig{
		Listeners: map[string]listenerConfig{"public": {Address: address}},
		Endpoints: map[string]endpointConfig{"public": {Listener: "public"}},
	}
}

func serveInherited(t *testing.T, cfg moduleConfig, register func(Endpoint)) (*assembly, ListenerAddresses, *recordingHandler) {
	t.Helper()
	logger, records := newRecordingLogger()
	captured := make(chan ListenerAddresses, 1)
	served := make(chan struct{})
	modules := []core.Module{
		Module(),
		(&stageProbe{
			name:     "probe.delivers-the-logger",
			provides: []core.Provision{{Token: (*log.Logger)(nil)}},
			product:  stubLogger{logger: logger},
		}).module(),
		(&stageProbe{
			name:     "probe.registers-routes-and-reports-addresses",
			requires: requiresRouter(),
			onInit: func(reg *core.Registry) error {
				e, err := endpointFrom(reg, "public")
				if err != nil {
					return err
				}
				if register != nil {
					register(e)
				}
				return nil
			},
			onServe: func(reg *core.Registry) error {
				delivered, err := core.Resolve[Router](reg)
				if err != nil {
					return err
				}
				addresses, ok := delivered.(ListenerAddresses)
				if !ok {
					return fmt.Errorf("the delivered Router %T does not implement ListenerAddresses", delivered)
				}
				captured <- addresses
				close(served)
				return nil
			},
		}).module(),
	}
	a := startAssembly(t, cfg, modules...)
	a.waitForOrEnd(t, served, "the inherited listener to be served")
	return a, recvWithin(t, captured, "the delivered ListenerAddresses"), records
}

// noDescriptorTarget tells runFailedInheritedStartup that the address names a descriptor that was
// never open, so there is no file whose descriptors could be duplicated.
const noDescriptorTarget = -1

func runFailedInheritedStartup(t *testing.T, address string, target int, certFile, keyFile string) error {
	t.Helper()
	cfg := inheritedConfig(address)
	if certFile != "" || keyFile != "" {
		l := cfg.Listeners["public"]
		l.TLSCertFile, l.TLSKeyFile = certFile, keyFile
		cfg.Listeners["public"] = l
	}
	captured := make(chan Router, 1)
	unrelated := openUnrelatedDescriptor(t)
	probe := &stageProbe{
		name:     "probe.captures-the-router",
		requires: requiresRouter(),
		onInit: func(reg *core.Registry) error {
			_ = unrelated.Close()
			delivered, err := core.Resolve[Router](reg)
			if err != nil {
				return err
			}
			captured <- delivered
			return nil
		},
	}
	var before []int
	if target != noDescriptorTarget {
		before = descriptorsSharingFile(t, target)
	}
	a := startAssembly(t, cfg, Module(), probe.module())
	runErr := a.stop(t)
	if runErr == nil {
		t.Fatalf("startup with address %q succeeded, want ErrListen", address)
	}
	delivered := recvWithin(t, captured, "the Router capability in Init")
	addresses, ok := delivered.(ListenerAddresses)
	if !ok {
		t.Fatalf("the delivered Router %T does not implement ListenerAddresses", delivered)
	}
	if got, addrErr := addresses.ListenAddr("public"); addrErr == nil {
		t.Errorf("after the failed startup ListenAddr(public) returned %q, want an error after rollback", got)
	} else if !errors.Is(addrErr, ErrNotAccepting) {
		t.Errorf("after the failed startup ListenAddr(public) returned %v, want ErrNotAccepting", addrErr)
	}
	if target != noDescriptorTarget {
		requireNoDuplicateLeft(t, target, before, "after the failed startup and its rollback")
	}
	return runErr
}

func openUnrelatedDescriptor(t *testing.T) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "unrelated"))
	if err != nil {
		t.Fatalf("opening an unrelated descriptor: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

type lateClosingConn struct {
	net.Conn
	release <-chan struct{}
}

func (c lateClosingConn) Close() error {
	<-c.release
	return c.Conn.Close()
}

// getStatusClosingLate issues one GET whose client connection is closed only when the test ends,
// as net/http's read loop may close it after the response has been read.
func getStatusClosingLate(t *testing.T, addr, path string) (int, error) {
	t.Helper()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var dialer net.Dialer
	client := &nethttp.Client{
		Timeout: waitDeadline(),
		Transport: &nethttp.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := dialer.DialContext(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return lateClosingConn{Conn: conn, release: release}, nil
			},
		},
	}
	req, err := nethttp.NewRequestWithContext(context.Background(), nethttp.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

func requireOpenDescriptor(t *testing.T, fd int, when string) {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		t.Fatalf("%s: descriptor %d is no longer open: %v", when, fd, err)
	}
}

func requireListeningDescriptor(t *testing.T, fd int, when string) {
	t.Helper()
	requireOpenDescriptor(t, fd, when)
	accepting, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_ACCEPTCONN)
	if err != nil {
		t.Fatalf("%s: reading SO_ACCEPTCONN of descriptor %d: %v", when, fd, err)
	}
	if accepting == 0 {
		t.Fatalf("%s: descriptor %d is no longer listening", when, fd)
	}
}

// descriptorsSharingFile returns, in ascending order, the descriptors of this process that refer to
// the same file as fd, judged by device and inode. When fstat reports inode 0, the identity cannot
// be told, so the test skips naming the platform.
func descriptorsSharingFile(t *testing.T, fd int) []int {
	t.Helper()
	var target syscall.Stat_t
	if err := syscall.Fstat(fd, &target); err != nil {
		t.Fatalf("reading the identity of descriptor %d: %v", fd, err)
	}
	if target.Ino == 0 {
		t.Skipf("descriptor %d reports inode 0 on %s, so the descriptors sharing its file cannot be told apart", fd, runtime.GOOS)
	}
	for _, dir := range []string{"/proc/self/fd", "/dev/fd"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var sharing []int
		for _, entry := range entries {
			n, err := strconv.Atoi(entry.Name())
			if err != nil {
				continue
			}
			var st syscall.Stat_t
			if syscall.Fstat(n, &st) != nil {
				continue
			}
			if st.Dev == target.Dev && st.Ino == target.Ino {
				sharing = append(sharing, n)
			}
		}
		slices.Sort(sharing)
		return sharing
	}
	t.Fatal("cannot list open descriptors: neither /proc/self/fd nor /dev/fd is readable")
	return nil
}

func requireNoDuplicateLeft(t *testing.T, fd int, before []int, when string) {
	t.Helper()
	after := descriptorsSharingFile(t, fd)
	if !slices.Equal(after, before) {
		t.Fatalf("%s: descriptors %v refer to the file of descriptor %d, want the %v that did before",
			when, after, fd, before)
	}
}

// TestInheritedDuplicateIsCloseOnExec checks that the copy the module makes of the host's
// descriptor has FD_CLOEXEC set, so a child started by another goroutine does not inherit it.
func TestInheritedDuplicateIsCloseOnExec(t *testing.T) {
	sock := openInheritedSocket(t)
	dup, err := duplicateForListener(sock.fd)
	if err != nil {
		t.Fatalf("duplicating the listening socket's descriptor: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Close(dup) })
	if dup == sock.fd {
		t.Fatalf("duplicating descriptor %d returned the same number, want a new descriptor", sock.fd)
	}
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(dup), syscall.F_GETFD, 0)
	if errno != 0 {
		t.Fatalf("reading F_GETFD of the duplicated descriptor %d: %v", dup, errno)
	}
	if flags&syscall.FD_CLOEXEC == 0 {
		t.Errorf("the duplicated descriptor %d has F_GETFD flags %#x, want FD_CLOEXEC set", dup, flags)
	}
	requireListeningDescriptor(t, dup, "the duplicated descriptor")
	requireOpenDescriptor(t, sock.fd, "after duplicating")
}

// TestInheritedDuplicateWaitsForForkLock checks that duplicating the host's descriptor waits
// while syscall.ForkLock is write-locked, so no child started by another goroutine inherits a
// descriptor between Dup and CloseOnExec.
func TestInheritedDuplicateWaitsForForkLock(t *testing.T) {
	sock := openInheritedSocket(t)
	type duplicated struct {
		dup int
		err error
	}
	returned := make(chan duplicated, 1)
	started := make(chan struct{})

	syscall.ForkLock.Lock()
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			syscall.ForkLock.Unlock()
		}
	}
	defer unlock()

	go func() {
		close(started)
		dup, err := duplicateForListener(sock.fd)
		returned <- duplicated{dup: dup, err: err}
	}()
	<-started

	// A wrong implementation without the lock returns immediately, while the right one waits
	// for the test to release the lock; the bound only waits for a return and scales with the run.
	bound := coretest.Scale(200 * time.Millisecond)
	select {
	case got := <-returned:
		if got.err == nil {
			_ = syscall.Close(got.dup)
		}
		t.Fatalf("duplicateForListener returned while syscall.ForkLock was write-locked, want it to wait for the lock")
	case <-time.After(bound):
	}

	unlock()
	// A wrong implementation that never returns after the lock is released would need an hour.
	limit := coretest.DeclaredAgainst(t, 0, coretest.Scale(5*time.Second), time.Hour)
	var got duplicated
	select {
	case got = <-returned:
	case <-time.After(limit):
		t.Fatal("duplicateForListener did not return after syscall.ForkLock was unlocked")
	}
	if got.err != nil {
		t.Fatalf("duplicating the listening socket's descriptor: %v", got.err)
	}
	_ = syscall.Close(got.dup)
	if got.dup == sock.fd {
		t.Fatalf("duplicating descriptor %d returned the same number, want a new descriptor", sock.fd)
	}
}

// TestInheritedAddressMalformedFormsFailPrepare checks that Prepare refuses every malformed fd:
// address with ErrInvalidConfig naming the listener, the key path and the value as written.
func TestInheritedAddressMalformedFormsFailPrepare(t *testing.T) {
	for _, address := range []string{
		"fd:",
		"fd:-1",
		"fd:+3",
		"fd: 3",
		"fd:3x",
		"fd:2147483648",
		"fd:4294967303",
		"fd:99999999999999999999",
	} {
		t.Run(address, func(t *testing.T) {
			cfg := moduleConfig{Listeners: map[string]listenerConfig{"public": {Address: address}}}
			_, err := prepare(&stubReader{cfg: cfg}, nil)
			if err == nil {
				t.Fatalf("Prepare accepted the malformed inherited address %q", address)
			}
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("Prepare returned %v for %q, want ErrInvalidConfig", err, address)
			}
			mustContain(t, err.Error(), `"public"`, "the listener whose address is malformed")
			mustContain(t, err.Error(), "http.listeners.public.address", "the key path of the address")
			mustContain(t, err.Error(), address, "the value as written")
			mustContain(t, err.Error(), "fd:", "the address form")
			mustContain(t, err.Error(), "descriptor number", "the form an inherited address takes")
		})
	}
}

// TestInheritedAddressBeyondInt32FailsPrepare checks that a descriptor number beyond the range of
// a 32-bit C int fails Prepare rather than truncating to another descriptor and colliding with a
// listener that already named it.
func TestInheritedAddressBeyondInt32FailsPrepare(t *testing.T) {
	cfg := moduleConfig{Listeners: map[string]listenerConfig{
		"alpha": {Address: "fd:3"},
		"beta":  {Address: "fd:4294967299"},
	}}
	_, err := prepare(&stubReader{cfg: cfg}, nil)
	if err == nil {
		t.Fatal("Prepare accepted fd:4294967299, which a 32-bit descriptor number truncates to 3")
	}
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Prepare returned %v, want ErrInvalidConfig", err)
	}
	mustContain(t, err.Error(), `"beta"`, "the listener whose descriptor number is out of range")
	mustContain(t, err.Error(), "http.listeners.beta.address", "the key path of the out-of-range address")
	mustContain(t, err.Error(), "fd:4294967299", "the value as written")
	mustContain(t, err.Error(), "descriptor number", "the form an inherited address takes")
}

// TestInheritedAddressMaxInt32IsAcceptedAtPrepare checks the inclusive upper bound of a 32-bit
// signed descriptor number reaches Serve instead of being refused while parsing.
func TestInheritedAddressMaxInt32IsAcceptedAtPrepare(t *testing.T) {
	cfg := moduleConfig{Listeners: map[string]listenerConfig{"public": {Address: "fd:2147483647"}}}
	if _, err := prepare(&stubReader{cfg: cfg}, nil); err != nil {
		t.Fatalf("Prepare refused fd:2147483647, the largest 32-bit signed descriptor number: %v", err)
	}
}

// TestInheritedAddressDuplicateDescriptorFailsPrepare checks that Prepare refuses two listeners
// naming the same descriptor with ErrInvalidConfig naming both listeners in name order and the descriptor.
func TestInheritedAddressDuplicateDescriptorFailsPrepare(t *testing.T) {
	cases := []struct {
		name      string
		listeners map[string]listenerConfig
		first     string
		second    string
	}{
		{"the same spelling", map[string]listenerConfig{
			"alpha": {Address: "fd:3"},
			"beta":  {Address: "fd:3"},
		}, "alpha", "beta"},
		{"leading zeros", map[string]listenerConfig{
			"alpha": {Address: "fd:3"},
			"beta":  {Address: "fd:03"},
		}, "alpha", "beta"},
		{"name order", map[string]listenerConfig{
			"zebra": {Address: "fd:3"},
			"alpha": {Address: "fd:03"},
		}, "alpha", "zebra"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := prepare(&stubReader{cfg: moduleConfig{Listeners: tc.listeners}}, nil)
			if err == nil {
				t.Fatal("Prepare accepted two listeners naming the same descriptor")
			}
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("Prepare returned %v, want ErrInvalidConfig", err)
			}
			msg := err.Error()
			mustContain(t, msg, strconv.Quote(tc.first), "the first listener in name order")
			mustContain(t, msg, strconv.Quote(tc.second), "the second listener in name order")
			mustContain(t, msg, "descriptor 3", "the shared descriptor")
			if strings.Index(msg, strconv.Quote(tc.first)) > strings.Index(msg, strconv.Quote(tc.second)) {
				t.Errorf("the duplicate-listeners error names %q after %q, want name order:\n%s", tc.first, tc.second, msg)
			}
		})
	}
}

// TestInheritedAddressOnUnsupportedPlatformFailsPrepare checks that Prepare refuses fd:<n> when
// the platform does not offer inheritance, naming the listener, the value and the platform, while
// a host:port listener keeps resolving.
func TestInheritedAddressOnUnsupportedPlatformFailsPrepare(t *testing.T) {
	previous := inheritSupported
	inheritSupported = false
	t.Cleanup(func() { inheritSupported = previous })

	t.Run("fd address among host:port", func(t *testing.T) {
		cfg := moduleConfig{Listeners: map[string]listenerConfig{
			"inherited": {Address: "fd:3"},
			"bound":     {Address: "127.0.0.1:0"},
		}}
		_, err := prepare(&stubReader{cfg: cfg}, nil)
		if err == nil {
			t.Fatal("Prepare accepted an fd:<n> address on a platform without inheritance")
		}
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("Prepare returned %v, want ErrInvalidConfig", err)
		}
		mustContain(t, err.Error(), `"inherited"`, "the listener whose address uses inheritance")
		mustContain(t, err.Error(), "fd:3", "the value as written")
		mustContain(t, err.Error(), runtime.GOOS, "the platform")
		mustContain(t, err.Error(), "Unix only", "where inheritance is offered")
		if strings.Contains(err.Error(), `"bound"`) {
			t.Errorf("the refusal names the host:port listener %q:\n%s", "bound", err)
		}
	})

	t.Run("host:port listener", func(t *testing.T) {
		cfg := moduleConfig{Listeners: map[string]listenerConfig{
			"bound": {Address: "127.0.0.1:0"},
		}}
		if _, err := prepare(&stubReader{cfg: cfg}, nil); err != nil {
			t.Fatalf("Prepare refused a host:port listener on an unsupported platform: %v", err)
		}
	})
}

// TestInheritedAddressDescriptorsZeroToTwoAreNotRefusedAtPrepare checks that Prepare leaves low
// descriptor numbers to Serve, where a descriptor that is not a listening TCP socket fails.
func TestInheritedAddressDescriptorsZeroToTwoAreNotRefusedAtPrepare(t *testing.T) {
	for _, address := range []string{"fd:0", "fd:1", "fd:2"} {
		cfg := moduleConfig{Listeners: map[string]listenerConfig{"public": {Address: address}}}
		if _, err := prepare(&stubReader{cfg: cfg}, nil); err != nil {
			t.Errorf("Prepare refused %q: %v", address, err)
		}
	}
}

// TestInheritedAddressResolvesAndServes checks that a listener configured with fd:<n> resolves and
// serves on the descriptor the test owns.
func TestInheritedAddressResolvesAndServes(t *testing.T) {
	sock := openInheritedSocket(t)
	listeners, _, err := moduleConfig{Listeners: map[string]listenerConfig{
		"public": {Address: sock.address()},
	}}.resolve()
	if err != nil {
		t.Fatalf("resolving fd:<n> with an open descriptor: %v", err)
	}
	if len(listeners) != 1 {
		t.Fatalf("resolved %d listeners, want 1", len(listeners))
	}
	logger, _ := newRecordingLogger()
	_, addr := startTestEndpoint(t, listeners[0], nethttp.HandlerFunc(func(w nethttp.ResponseWriter, _ *nethttp.Request) {
		w.WriteHeader(nethttp.StatusNoContent)
	}), logger)
	if addr != sock.addr {
		t.Errorf("the inherited listener reports address %q, want %q", addr, sock.addr)
	}
	status, err := getStatus(context.Background(), addr, "/")
	if err != nil {
		t.Fatalf("request to the inherited listener: %v", err)
	}
	if status != nethttp.StatusNoContent {
		t.Errorf("inherited listener answered %d, want %d", status, nethttp.StatusNoContent)
	}
}

// TestInheritedAddressDoesNotMisreadHostPort checks that an address without the fd: prefix keeps
// binding as host:port.
func TestInheritedAddressDoesNotMisreadHostPort(t *testing.T) {
	logger, _ := newRecordingLogger()
	listeners, _, err := moduleConfig{Listeners: map[string]listenerConfig{
		"public": {Address: "127.0.0.1:0"},
	}}.resolve()
	if err != nil {
		t.Fatalf("resolving host:port: %v", err)
	}
	_, addr := startTestEndpoint(t, listeners[0], nethttp.NotFoundHandler(), logger)
	if addr == "" || strings.HasPrefix(addr, "fd:") {
		t.Errorf("a host:port listener reports address %q", addr)
	}
}

// TestInheritedListenerServesRequestAndReportsAddress checks that a listener with an fd:<n>
// address serves a real request over loopback and reports the inherited socket's address while
// its configured attribute keeps fd:<n>.
func TestInheritedListenerServesRequestAndReportsAddress(t *testing.T) {
	sock := openInheritedSocket(t)
	a, addresses, records := serveInherited(t, inheritedConfig(sock.address()), func(e Endpoint) {
		e.Route(nethttp.MethodGet, "/ping", filler)
	})

	got, err := addresses.ListenAddr("public")
	if err != nil {
		t.Fatalf("ListenAddr(public): %v", err)
	}
	if got != sock.addr {
		t.Errorf("ListenAddr(public) returned %q, want the inherited socket's address %q", got, sock.addr)
	}
	attrs := listeningAttrs(t, records, "public")
	if attrs["address"] != sock.addr {
		t.Errorf("the listening record reports address %q, want %q", attrs["address"], sock.addr)
	}
	if attrs["configured"] != sock.address() {
		t.Errorf("the listening record reports configured %q, want %q", attrs["configured"], sock.address())
	}
	status, err := getStatus(context.Background(), sock.addr, "/ping")
	if err != nil {
		t.Fatalf("request to the inherited listener at %q: %v", sock.addr, err)
	}
	if status != nethttp.StatusNoContent {
		t.Errorf("inherited listener answered %d, want %d", status, nethttp.StatusNoContent)
	}
	if err := a.stop(t); err != nil {
		t.Fatalf("stopping the assembly: %v", err)
	}
}

// TestInheritedListenerServesTLS checks that a TLS listener on an inherited socket serves an
// HTTPS request.
func TestInheritedListenerServesTLS(t *testing.T) {
	sock := openInheritedSocket(t)
	certFile, keyFile, roots := writeSelfSignedCertificate(t, t.TempDir())
	cfg := inheritedConfig(sock.address())
	listener := cfg.Listeners["public"]
	listener.TLSCertFile, listener.TLSKeyFile = certFile, keyFile
	cfg.Listeners["public"] = listener

	a, addresses, _ := serveInherited(t, cfg, func(e Endpoint) {
		e.Route(nethttp.MethodGet, "/", filler)
	})
	got, err := addresses.ListenAddr("public")
	if err != nil {
		t.Fatalf("ListenAddr(public): %v", err)
	}
	transport := &nethttp.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12},
	}
	t.Cleanup(transport.CloseIdleConnections)
	client := &nethttp.Client{Transport: transport, Timeout: waitDeadline()}
	resp, err := getOverTLS(client, got)
	if err != nil {
		t.Fatalf("HTTPS request to the inherited listener: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != nethttp.StatusNoContent {
		t.Errorf("inherited TLS listener answered %d, want %d", resp.StatusCode, nethttp.StatusNoContent)
	}
	if resp.TLS == nil {
		t.Error("the response to the inherited TLS listener was not over TLS")
	}
	if err := a.stop(t); err != nil {
		t.Fatalf("stopping the assembly: %v", err)
	}
}

// TestInheritedListenerKeepsDescriptorAcrossRestart checks that Stop and Close end the module's
// accept loop while leaving the host's descriptor open and listening across garbage collection,
// and that a second assembly on the same fd:<n> serves on the same port.
func TestInheritedListenerKeepsDescriptorAcrossRestart(t *testing.T) {
	sock := openInheritedSocket(t)
	cfg := inheritedConfig(sock.address())
	before := descriptorsSharingFile(t, sock.fd)

	first, firstAddresses, records := serveInherited(t, cfg, func(e Endpoint) {
		e.Route(nethttp.MethodGet, "/ping", filler)
	})
	if got, err := firstAddresses.ListenAddr("public"); err != nil || got != sock.addr {
		t.Fatalf("first assembly ListenAddr(public) = (%q, %v), want (%q, nil)", got, err, sock.addr)
	}
	if status, err := getStatusClosingLate(t, sock.addr, "/ping"); err != nil || status != nethttp.StatusNoContent {
		t.Fatalf("request to the first assembly: status %d, error %v", status, err)
	}
	product, err := routerFrom(first.reg)
	if err != nil {
		t.Fatal(err)
	}
	l := product.listeners["public"]
	l.mu.Lock()
	acceptDone := l.acceptDone
	l.mu.Unlock()
	if acceptDone == nil {
		t.Fatal("the inherited listener has no accept-done channel after Serve returned")
	}
	if err := first.stop(t); err != nil {
		t.Fatalf("stopping the first assembly: %v", err)
	}
	waitFor(t, acceptDone, "the first assembly's accept loop to return")
	if written := records.at(slog.LevelError); len(written) > 0 {
		t.Errorf("stopping the inherited listener wrote error records: %s", strings.Join(written, "\n"))
	}
	requireNoDuplicateLeft(t, sock.fd, before, "after Stop and Close of the inherited listener")
	requireListeningDescriptor(t, sock.fd, "after Stop and Close")
	runtime.GC()
	runtime.Gosched()
	requireListeningDescriptor(t, sock.fd, "after garbage collection")

	second, secondAddresses, _ := serveInherited(t, cfg, func(e Endpoint) {
		e.Route(nethttp.MethodGet, "/ping", filler)
	})
	if got, err := secondAddresses.ListenAddr("public"); err != nil || got != sock.addr {
		t.Fatalf("second assembly ListenAddr(public) = (%q, %v), want (%q, nil)", got, err, sock.addr)
	}
	if status, err := getStatus(context.Background(), sock.addr, "/ping"); err != nil || status != nethttp.StatusNoContent {
		t.Fatalf("request to the second assembly on the same descriptor: status %d, error %v", status, err)
	}
	if err := second.stop(t); err != nil {
		t.Fatalf("stopping the second assembly: %v", err)
	}
	requireNoDuplicateLeft(t, sock.fd, before, "after Stop and Close of the second assembly")
	requireListeningDescriptor(t, sock.fd, "after the second Stop and Close")
}

// TestInheritedListenerRefusesUnusableDescriptors checks that Serve fails with ErrListen naming
// the listener and fd:<n> for a descriptor that is never open, not a socket, a UDP socket, a
// unix-domain listener or a TCP socket that is not listening, completes rollback and leaves the
// test's own descriptor open.
func TestInheritedListenerRefusesUnusableDescriptors(t *testing.T) {
	checkFailure := func(t *testing.T, runErr error, configured string, wants ...string) {
		t.Helper()
		if !errors.Is(runErr, ErrListen) {
			t.Fatalf("startup with %s returned %v, want ErrListen", configured, runErr)
		}
		mustContain(t, runErr.Error(), `"public"`, "the listener")
		mustContain(t, runErr.Error(), configured, "the configured address")
		for _, want := range wants {
			mustContain(t, runErr.Error(), want, "the cause")
		}
	}

	t.Run("never open", func(t *testing.T) {
		var limit syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
			t.Fatalf("reading RLIMIT_NOFILE: %v", err)
		}
		fd := int(limit.Cur)
		if limit.Cur < 4 || fd < 4 || uint64(fd) != uint64(limit.Cur) {
			t.Fatalf("soft RLIMIT_NOFILE is %d, which cannot give a never-open descriptor", limit.Cur)
		}
		configured := fmt.Sprintf("fd:%d", fd)
		runErr := runFailedInheritedStartup(t, configured, noDescriptorTarget, "", "")
		checkFailure(t, runErr, configured, "descriptor")
		if !errors.Is(runErr, syscall.EBADF) {
			t.Errorf("startup with a never-open descriptor returned %v, which does not keep EBADF in its chain", runErr)
		}
	})

	t.Run("regular file", func(t *testing.T) {
		file, err := os.Create(filepath.Join(t.TempDir(), "not-a-socket"))
		if err != nil {
			t.Fatalf("creating the file: %v", err)
		}
		t.Cleanup(func() { _ = file.Close() })
		fd := int(file.Fd())
		configured := fmt.Sprintf("fd:%d", fd)
		runErr := runFailedInheritedStartup(t, configured, fd, "", "")
		checkFailure(t, runErr, configured, "not a socket")
		if !errors.Is(runErr, syscall.ENOTSOCK) {
			t.Errorf("startup with a regular file returned %v, which does not keep ENOTSOCK in its chain", runErr)
		}
		requireOpenDescriptor(t, fd, "after the failed startup")
	})

	t.Run("UDP socket", func(t *testing.T) {
		udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatalf("binding the UDP socket: %v", err)
		}
		t.Cleanup(func() { _ = udp.Close() })
		file, err := udp.File()
		if err != nil {
			t.Fatalf("taking a descriptor for the UDP socket: %v", err)
		}
		t.Cleanup(func() { _ = file.Close() })
		fd := int(file.Fd())
		configured := fmt.Sprintf("fd:%d", fd)
		runErr := runFailedInheritedStartup(t, configured, fd, "", "")
		checkFailure(t, runErr, configured, "not a stream socket")
		requireOpenDescriptor(t, fd, "after the failed startup")
	})

	t.Run("unix-domain listener", func(t *testing.T) {
		unixListener, err := net.Listen("unix", unixSocketPathInShortDir(t))
		if err != nil {
			t.Fatalf("binding the unix-domain listener: %v", err)
		}
		t.Cleanup(func() { _ = unixListener.Close() })
		file, err := unixListener.(*net.UnixListener).File()
		if err != nil {
			t.Fatalf("taking a descriptor for the unix-domain listener: %v", err)
		}
		t.Cleanup(func() { _ = file.Close() })
		fd := int(file.Fd())
		configured := fmt.Sprintf("fd:%d", fd)
		runErr := runFailedInheritedStartup(t, configured, fd, "", "")
		checkFailure(t, runErr, configured, "not a TCP listener")
		requireOpenDescriptor(t, fd, "after the failed startup")
	})

	t.Run("TCP socket that is not listening", func(t *testing.T) {
		server, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("binding the server side: %v", err)
		}
		t.Cleanup(func() { _ = server.Close() })
		conn, err := net.Dial("tcp", server.Addr().String())
		if err != nil {
			t.Fatalf("opening the client connection: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		file, err := conn.(*net.TCPConn).File()
		if err != nil {
			t.Fatalf("taking a descriptor for the client connection: %v", err)
		}
		t.Cleanup(func() { _ = file.Close() })
		fd := int(file.Fd())
		configured := fmt.Sprintf("fd:%d", fd)
		runErr := runFailedInheritedStartup(t, configured, fd, "", "")
		checkFailure(t, runErr, configured, "not listening")
		requireOpenDescriptor(t, fd, "after the failed startup")
	})

	t.Run("certificate that fails to load", func(t *testing.T) {
		sock := openInheritedSocket(t)
		dir := t.TempDir()
		certFile := filepath.Join(dir, "absent.pem")
		keyFile := filepath.Join(dir, "absent-key.pem")
		runErr := runFailedInheritedStartup(t, sock.address(), sock.fd, certFile, keyFile)
		if !errors.Is(runErr, ErrListen) {
			t.Fatalf("startup with an unloadable certificate returned %v, want ErrListen", runErr)
		}
		mustContain(t, runErr.Error(), `"public"`, "the listener")
		mustContain(t, runErr.Error(), certFile, "the certificate path that could not be loaded")
		requireListeningDescriptor(t, sock.fd, "after the certificate failure")
		runtime.GC()
		runtime.Gosched()
		requireListeningDescriptor(t, sock.fd, "after garbage collection")
	})
}
