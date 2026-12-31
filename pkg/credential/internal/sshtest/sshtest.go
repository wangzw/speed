// Package sshtest provides an SSH server that serves git over SSH from bare
// repositories on the host, for tests that clone and push with the host's git
// and ssh.
package sshtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

const defaultAddr = "127.0.0.1:0"

// Options configures a Server.
type Options struct {
	// Addr is the TCP address to listen on; empty means 127.0.0.1:0.
	Addr string
	// Authorized lists the public keys, in SSH wire format, the server
	// accepts for public key authentication under any user name.
	Authorized [][]byte
}

// Server is a running SSH server whose sessions run the host's
// git-upload-pack and git-receive-pack on its own bare repositories.
type Server struct {
	// Addr is the address the server listens on.
	Addr string
	// HostKey is the server's ed25519 host public key in SSH wire format.
	HostKey []byte

	root     string
	env      []string
	config   *ssh.ServerConfig
	listener net.Listener
	ctx      context.Context
	cancel   context.CancelFunc

	execOnce sync.Once
	execPath string
	execErr  error

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
	wg     sync.WaitGroup
}

// New starts a server on o.Addr and stops it when the test ends, closing its
// connections, ending the git processes it started and waiting for every
// session. Its repositories live under a directory from t.TempDir. Setup
// failures fail the test.
func New(t testing.TB, o Options) *Server {
	t.Helper()
	root := t.TempDir()
	home := t.TempDir()
	globalConfig := filepath.Join(home, "gitconfig")
	if err := os.WriteFile(globalConfig, nil, 0o600); err != nil {
		t.Fatalf("sshtest: write the git global configuration: %v", err)
	}

	_, hostPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("sshtest: generate the host key: %v", err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPrivate)
	if err != nil {
		t.Fatalf("sshtest: use the host key: %v", err)
	}
	authorized := make([][]byte, len(o.Authorized))
	for i, k := range o.Authorized {
		authorized[i] = slices.Clone(k)
	}
	config := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			blob := key.Marshal()
			for _, k := range authorized {
				if bytes.Equal(k, blob) {
					return &ssh.Permissions{}, nil
				}
			}
			return nil, errors.New("sshtest: public key not authorized")
		},
	}
	config.AddHostKey(hostSigner)

	addr := o.Addr
	if addr == "" {
		addr = defaultAddr
	}
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("sshtest: listen on %s: %v", addr, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		Addr:     listener.Addr().String(),
		HostKey:  hostSigner.PublicKey().Marshal(),
		root:     root,
		env:      gitEnv(home, globalConfig),
		config:   config,
		listener: listener,
		ctx:      ctx,
		cancel:   cancel,
		conns:    map[net.Conn]struct{}{},
	}
	s.wg.Add(1)
	go s.accept()
	t.Cleanup(s.stop)
	return s
}

// InitRepo creates the bare repository <name>.git holding one commit on
// branch main and returns its ssh:// clone URL. name must be a single path
// element. Failures, a missing git included, fail the test.
func (s *Server) InitRepo(t testing.TB, name string) string {
	t.Helper()
	repo := s.repoPath(t, name)
	s.git(t, nil, "init", "--quiet", "--bare", "--initial-branch=main", repo)
	blob := s.git(t, strings.NewReader("sshtest\n"), "--git-dir="+repo, "hash-object", "-w", "--stdin")
	tree := s.git(t, strings.NewReader("100644 blob "+blob+"\tREADME\n"), "--git-dir="+repo, "mktree")
	commit := s.git(t, nil, "--git-dir="+repo, "-c", "user.name=sshtest", "-c", "user.email=sshtest@example.invalid",
		"commit-tree", tree, "-m", "initial commit")
	s.git(t, nil, "--git-dir="+repo, "update-ref", "refs/heads/main", commit)
	return "ssh://git@" + s.Addr + filepath.ToSlash(repo)
}

// Head returns the commit ID branch main of repository name points at.
// Failures fail the test.
func (s *Server) Head(t testing.TB, name string) string {
	t.Helper()
	return s.git(t, nil, "--git-dir="+s.repoPath(t, name), "rev-parse", "--verify", "refs/heads/main")
}

func (s *Server) repoPath(t testing.TB, name string) string {
	t.Helper()
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		t.Fatalf("sshtest: repository name %q is not a single path element", name)
	}
	return filepath.Join(s.root, name+".git")
}

// git runs the host's git under the server's environment and returns its
// standard output without the trailing newline.
func (s *Server) git(t testing.TB, stdin io.Reader, args ...string) string {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("sshtest: the host has no git on PATH: %v", err)
	}
	cmd := s.command(t.Context(), path, args...)
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("sshtest: git %s: %v\n%s", args[0], err, stderr.String())
	}
	return strings.TrimSuffix(stdout.String(), "\n")
}

// command builds a process of the host's git that runs in the server's root
// under the server's environment and does not search for a repository above
// that directory.
func (s *Server) command(ctx context.Context, program string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // G204: runs the host's git programs with arguments this package builds.
	cmd.Dir = s.root
	cmd.Env = append(slices.Clone(s.env), "GIT_CEILING_DIRECTORIES="+filepath.Dir(s.root))
	return cmd
}

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		if !s.track(conn) {
			_ = conn.Close()
			return
		}
		go s.serveConn(conn)
	}
}

// track registers conn and one goroutine with the wait group, and reports
// false once the server is stopping.
func (s *Server) track(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conns[conn] = struct{}{}
	s.wg.Add(1)
	return true
}

// spawn runs f on a goroutine the wait group tracks, unless the server is
// stopping.
func (s *Server) spawn(f func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.wg.Go(f)
	return true
}

func (s *Server) serveConn(conn net.Conn) {
	defer s.wg.Done()
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		_ = conn.Close()
	}()
	sconn, chans, reqs, err := ssh.NewServerConn(conn, s.config)
	if err != nil {
		return
	}
	defer func() { _ = sconn.Close() }()
	if !s.spawn(func() { ssh.DiscardRequests(reqs) }) {
		return
	}
	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "only session channels are served")
			continue
		}
		channel, requests, err := newChannel.Accept()
		if err != nil {
			continue
		}
		if !s.spawn(func() { s.serveSession(channel, requests) }) {
			_ = channel.Close()
		}
	}
}

func (s *Server) serveSession(channel ssh.Channel, requests <-chan *ssh.Request) {
	defer func() { _ = channel.Close() }()
	var protocol string
	for req := range requests {
		switch req.Type {
		case "env":
			var kv struct{ Name, Value string }
			ok := ssh.Unmarshal(req.Payload, &kv) == nil && kv.Name == "GIT_PROTOCOL"
			if ok {
				protocol = kv.Value
			}
			_ = req.Reply(ok, nil)
		case "exec":
			var command struct{ Command string }
			if err := ssh.Unmarshal(req.Payload, &command); err != nil {
				_ = req.Reply(false, nil)
				continue
			}
			_ = req.Reply(true, nil)
			code := s.exec(channel, command.Command, protocol)
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{code}))
			return
		default:
			_ = req.Reply(false, nil)
		}
	}
}

// exec runs an accepted git command on channel and returns its exit status;
// a refused or failed command returns 1 after a line on the channel's
// standard error.
func (s *Server) exec(channel ssh.Channel, command, protocol string) uint32 {
	program, repo, err := s.parseCommand(command)
	if err != nil {
		_, _ = fmt.Fprintf(channel.Stderr(), "sshtest: refused command: %v\n", err)
		return 1
	}
	execPath, err := s.gitExecPath()
	if err != nil {
		_, _ = fmt.Fprintf(channel.Stderr(), "sshtest: locate git's programs: %v\n", err)
		return 1
	}
	cmd := s.command(s.ctx, filepath.Join(execPath, program), repo)
	if protocol != "" {
		cmd.Env = append(cmd.Env, "GIT_PROTOCOL="+protocol)
	}
	cmd.Stdout = channel
	cmd.Stderr = channel.Stderr()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_, _ = fmt.Fprintf(channel.Stderr(), "sshtest: %s: %v\n", program, err)
		return 1
	}
	if err := cmd.Start(); err != nil {
		_, _ = fmt.Fprintf(channel.Stderr(), "sshtest: start %s: %v\n", program, err)
		return 1
	}
	// The client may keep its side open until it sees the exit status, so
	// Wait must not wait for this copy; it ends when the channel closes.
	s.spawn(func() {
		_, _ = io.Copy(stdin, channel)
		_ = stdin.Close()
	})
	if err := cmd.Wait(); err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			if code := exitErr.ExitCode(); code > 0 && code < 256 {
				return uint32(code)
			}
		}
		return 1
	}
	return 0
}

// parseCommand accepts git-upload-pack '<path>' and git-receive-pack '<path>'
// where the cleaned absolute path lies strictly inside the server's root.
func (s *Server) parseCommand(command string) (program, repo string, err error) {
	program, quoted, found := strings.Cut(command, " ")
	if !found || (program != "git-upload-pack" && program != "git-receive-pack") {
		return "", "", errors.New("only git-upload-pack and git-receive-pack are served")
	}
	if len(quoted) < 2 || quoted[0] != '\'' || quoted[len(quoted)-1] != '\'' || strings.Contains(quoted[1:len(quoted)-1], "'") {
		return "", "", errors.New("the repository path must be in single quotes")
	}
	repo = filepath.Clean(filepath.FromSlash(quoted[1 : len(quoted)-1]))
	rel, err := filepath.Rel(s.root, repo)
	if !filepath.IsAbs(repo) || err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", errors.New("the repository path is outside the server's repositories")
	}
	return program, repo, nil
}

func (s *Server) gitExecPath() (string, error) {
	s.execOnce.Do(func() {
		out, err := s.command(s.ctx, "git", "--exec-path").Output()
		if err != nil {
			s.execErr = err
			return
		}
		s.execPath = strings.TrimSpace(string(out))
	})
	return s.execPath, s.execErr
}

func (s *Server) stop() {
	s.mu.Lock()
	s.closed = true
	open := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		open = append(open, c)
	}
	s.mu.Unlock()

	s.cancel()
	_ = s.listener.Close()
	for _, c := range open {
		_ = c.Close()
	}
	s.wg.Wait()
}

// gitEnv is the process environment without the variables that would let the
// host's git or ssh configuration, proxies or agent reach a test, plus a home
// directory and an empty global git configuration of the test's own.
func gitEnv(home, globalConfig string) []string {
	env := make([]string, 0, len(os.Environ())+3)
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if dropped(name) {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+globalConfig, "HOME="+home)
}

func dropped(name string) bool {
	switch {
	case strings.HasPrefix(name, "GIT_"), strings.HasPrefix(name, "SSL_CERT"):
		return true
	case strings.HasSuffix(name, "_proxy"), strings.HasSuffix(name, "_PROXY"):
		return true
	case name == "HOME", name == "SSH_AUTH_SOCK", name == "SSH_AGENT_PID":
		return true
	}
	return false
}
