package sshtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/vislake/speed/pkg/core/coretest"
)

const sshtestRefused = "sshtest: refused command"

// sshtestUserKey generates an ed25519 user key and returns its signer and its
// public key in SSH wire format.
func sshtestUserKey(t *testing.T) (ssh.Signer, []byte) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate a user key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatalf("use the user key: %v", err)
	}
	return signer, signer.PublicKey().Marshal()
}

// sshtestDial connects to addr, checks the host key against s.HostKey and
// authenticates with signer. A successful client is closed when the test ends.
func sshtestDial(t *testing.T, s *Server, addr string, signer ssh.Signer) (*ssh.Client, error) {
	t.Helper()
	hostKey, err := ssh.ParsePublicKey(s.HostKey)
	if err != nil {
		t.Fatalf("parse the host key: %v", err)
	}
	limit := coretest.Scale(10 * time.Second)
	conn, err := (&net.Dialer{Timeout: limit}).DialContext(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	if err = conn.SetDeadline(time.Now().Add(limit)); err != nil {
		t.Fatalf("set the connection deadline: %v", err)
	}
	config := &ssh.ClientConfig{
		User:            "git",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.FixedHostKey(hostKey),
	}
	sconn, chans, reqs, err := ssh.NewClientConn(conn, addr, config)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	client := ssh.NewClient(sconn, chans, reqs)
	t.Cleanup(func() { _ = client.Close() })
	return client, nil
}

// sshtestServer starts a server that authorizes one fresh key and returns a
// client authenticated with it.
func sshtestServer(t *testing.T, o Options) (*Server, *ssh.Client) {
	t.Helper()
	signer, public := sshtestUserKey(t)
	o.Authorized = append(o.Authorized, public)
	s := New(t, o)
	client, err := sshtestDial(t, s, s.Addr, signer)
	if err != nil {
		t.Fatalf("authenticate with an authorized key: %v", err)
	}
	return s, client
}

// TestNewRejectsUnauthorizedKey checks that only a key listed in
// Options.Authorized completes the handshake.
func TestNewRejectsUnauthorizedKey(t *testing.T) {
	authorized, authorizedPublic := sshtestUserKey(t)
	other, _ := sshtestUserKey(t)
	s := New(t, Options{Authorized: [][]byte{authorizedPublic}})

	if _, err := sshtestDial(t, s, s.Addr, other); err == nil {
		t.Fatalf("a key outside Authorized completed the handshake")
	}
	if _, err := sshtestDial(t, s, s.Addr, authorized); err != nil {
		t.Fatalf("the authorized key did not complete the handshake: %v", err)
	}
}

// TestNewRejectsOtherCommands checks that commands other than git-upload-pack
// or git-receive-pack on a quoted path inside the server's repositories end
// with a non-zero exit status before the channel closes, without running git.
func TestNewRejectsOtherCommands(t *testing.T) {
	s, client := sshtestServer(t, Options{})
	inside := filepath.ToSlash(filepath.Join(s.root, "repo.git"))
	commands := []string{
		"ls",
		"git-upload-pack",
		"git-upload-archive '" + inside + "'",
		"git-upload-pack " + inside,
		"git-receive-pack \"" + inside + "\"",
		"git-upload-pack '" + inside + "' extra",
		"git-upload-pack '" + filepath.ToSlash(filepath.Dir(s.root)) + "'",
		"git-receive-pack '" + filepath.ToSlash(s.root) + "/../repo.git'",
		"git-upload-pack '" + filepath.ToSlash(s.root) + "'",
		"git-upload-pack 'repo.git'",
	}
	for _, command := range commands {
		session, err := client.NewSession()
		if err != nil {
			t.Fatalf("open a session: %v", err)
		}
		var stdout, stderr bytes.Buffer
		session.Stdout = &stdout
		session.Stderr = &stderr
		err = session.Run(command)
		_ = session.Close()
		var exitErr *ssh.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitStatus() == 0 {
			t.Errorf("command %q: got %v, want a non-zero exit status", command, err)
			continue
		}
		if !strings.Contains(stderr.String(), sshtestRefused) {
			t.Errorf("command %q: standard error %q does not report the refusal", command, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("command %q: wrote %d bytes to standard output", command, stdout.Len())
		}
	}
}

// TestNewEnvRequest checks that an env request is accepted for GIT_PROTOCOL
// and refused for any other variable.
func TestNewEnvRequest(t *testing.T) {
	_, client := sshtestServer(t, Options{})
	session, err := client.NewSession()
	if err != nil {
		t.Fatalf("open a session: %v", err)
	}
	defer func() { _ = session.Close() }()

	if err := session.Setenv("GIT_PROTOCOL", "version=2"); err != nil {
		t.Errorf("setting GIT_PROTOCOL was refused: %v", err)
	}
	for _, name := range []string{"LANG", "GIT_DIR", "PATH"} {
		if err := session.Setenv(name, "x"); err == nil {
			t.Errorf("setting %s was accepted", name)
		}
	}
}

// TestNewListensOnAddr checks that the server listens on loopback by default
// and on Options.Addr when it is given, and reports the address in Addr.
func TestNewListensOnAddr(t *testing.T) {
	s, _ := sshtestServer(t, Options{})
	host, port, err := net.SplitHostPort(s.Addr)
	if err != nil {
		t.Fatalf("split %q: %v", s.Addr, err)
	}
	if host != "127.0.0.1" || port == "0" {
		t.Errorf("default Addr = %q, want 127.0.0.1 with an assigned port", s.Addr)
	}

	probe, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	want := probe.Addr().String()
	if err := probe.Close(); err != nil {
		t.Fatalf("release the free port: %v", err)
	}
	signer, public := sshtestUserKey(t)
	given := New(t, Options{Addr: want, Authorized: [][]byte{public}})
	if given.Addr != want {
		t.Fatalf("Addr = %q, want %q", given.Addr, want)
	}
	if _, err := sshtestDial(t, given, want, signer); err != nil {
		t.Fatalf("authenticate on the given address: %v", err)
	}
}
