// Package agenttest provides an SSH agent served on a unix socket, for tests
// that need a host agent to connect to.
package agenttest

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

const (
	// maxSocketPath keeps the socket path under the shortest sun_path limit
	// among the supported platforms.
	maxSocketPath = 100
	socketName    = "agent.sock"
)

// SignCall is one signing request an Agent received: the public key in SSH
// wire format and the agent protocol's signature flags.
type SignCall struct {
	Key   []byte
	Flags uint32
}

// Agent is a running in-memory SSH agent. All methods are safe for concurrent
// use.
//
// When a signing request fails, the underlying keyring writes a line to the
// standard library logger's output; a test that makes signing fail on purpose
// should redirect that output into its own log.
type Agent struct {
	// Socket is the path of the unix socket the agent listens on.
	Socket string

	keyring  agent.ExtendedAgent
	listener net.Listener

	mu     sync.Mutex
	calls  []SignCall
	conns  map[net.Conn]struct{}
	closed bool
	wg     sync.WaitGroup
}

// New starts an agent listening on a unix socket in dir, which must exist, and
// stops it, closing its connections and removing the socket, when the test
// ends. It fails the test when the socket path would be longer than 100 bytes.
func New(t testing.TB, dir string) *Agent {
	t.Helper()
	path := filepath.Join(dir, socketName)
	if len(path) > maxSocketPath {
		t.Fatalf("agenttest: socket path %q is %d bytes, over the %d byte limit (decision 25): "+
			"create the directory with os.MkdirTemp(\"\", \"ag\") and point TMPDIR at a shorter "+
			"directory; TMPDIR is now %d bytes", path, len(path), maxSocketPath, len(os.TempDir()))
	}
	keyring, ok := agent.NewKeyring().(agent.ExtendedAgent)
	if !ok {
		t.Fatalf("agenttest: the keyring does not implement agent.ExtendedAgent")
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("agenttest: listen on %s: %v", path, err)
	}
	a := &Agent{
		Socket:   path,
		listener: listener,
		conns:    map[net.Conn]struct{}{},
	}
	a.keyring = &agenttestRecorder{ExtendedAgent: keyring, owner: a}
	a.wg.Add(1)
	go a.accept()
	t.Cleanup(a.stop)
	return a
}

// Add loads a private key, which must be an ed25519.PrivateKey, an
// *rsa.PrivateKey or an *ecdsa.PrivateKey, and returns its public key in SSH
// wire format.
func (a *Agent) Add(t testing.TB, key any) []byte {
	t.Helper()
	switch key.(type) {
	case ed25519.PrivateKey, *rsa.PrivateKey, *ecdsa.PrivateKey:
	default:
		t.Fatalf("agenttest: unsupported private key type %T", key)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatalf("agenttest: use the private key: %v", err)
	}
	if err := a.keyring.Add(agent.AddedKey{PrivateKey: key}); err != nil {
		t.Fatalf("agenttest: add the private key: %v", err)
	}
	return signer.PublicKey().Marshal()
}

// Requests returns the signing requests received since the agent started, in
// arrival order. Requests that failed are included; requests to list keys are
// not.
func (a *Agent) Requests() []SignCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]SignCall, len(a.calls))
	for i, c := range a.calls {
		out[i] = SignCall{Key: slices.Clone(c.Key), Flags: c.Flags}
	}
	return out
}

func (a *Agent) record(key ssh.PublicKey, flags uint32) {
	call := SignCall{Key: slices.Clone(key.Marshal()), Flags: flags}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, call)
}

func (a *Agent) accept() {
	defer a.wg.Done()
	for {
		conn, err := a.listener.Accept()
		if err != nil {
			return
		}
		if !a.track(conn) {
			_ = conn.Close()
			return
		}
		go a.serve(conn)
	}
}

// track registers conn and its serving goroutine with the wait group, and
// reports false once the agent is stopping.
func (a *Agent) track(conn net.Conn) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return false
	}
	a.conns[conn] = struct{}{}
	a.wg.Add(1)
	return true
}

func (a *Agent) serve(conn net.Conn) {
	defer a.wg.Done()
	defer func() {
		a.mu.Lock()
		delete(a.conns, conn)
		a.mu.Unlock()
		_ = conn.Close()
	}()
	_ = agent.ServeAgent(a.keyring, conn)
}

func (a *Agent) stop() {
	a.mu.Lock()
	a.closed = true
	open := make([]net.Conn, 0, len(a.conns))
	for c := range a.conns {
		open = append(open, c)
	}
	a.mu.Unlock()

	_ = a.listener.Close()
	for _, c := range open {
		_ = c.Close()
	}
	a.wg.Wait()
	_ = os.Remove(a.Socket)
}

// agenttestRecorder records each signing request before the keyring handles it.
type agenttestRecorder struct {
	agent.ExtendedAgent
	owner *Agent
}

func (r *agenttestRecorder) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	r.owner.record(key, 0)
	return r.ExtendedAgent.Sign(key, data)
}

func (r *agenttestRecorder) SignWithFlags(key ssh.PublicKey, data []byte, flags agent.SignatureFlags) (*ssh.Signature, error) {
	r.owner.record(key, uint32(flags))
	return r.ExtendedAgent.SignWithFlags(key, data, flags)
}
