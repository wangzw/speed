//go:build integration

package sshtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/vislake/speed/pkg/core/coretest"
)

// sshtestClient is the host's git and ssh set up to reach one server with a
// private key file and a known_hosts file in the test's own directory.
type sshtestClient struct {
	dir string
	env []string
}

// sshtestNewClient starts a server that authorizes a fresh ed25519 key and
// prepares the host's git to reach it. It fails the test when the host has no
// git or ssh.
func sshtestNewClient(t *testing.T) (*Server, *sshtestClient) {
	t.Helper()
	for _, tool := range []string{"git", "ssh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("the host has no %s on PATH, which this test runs: %v", tool, err)
		}
	}
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate a user key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatalf("use the user key: %v", err)
	}
	s := New(t, Options{Authorized: [][]byte{signer.PublicKey().Marshal()}})

	dir := t.TempDir()
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		t.Fatalf("encode the user key: %v", err)
	}
	keyFile := filepath.Join(dir, "id_ed25519")
	sshtestWrite(t, keyFile, pem.EncodeToMemory(block))

	hostKey, err := ssh.ParsePublicKey(s.HostKey)
	if err != nil {
		t.Fatalf("parse the host key: %v", err)
	}
	host, _, err := net.SplitHostPort(s.Addr)
	if err != nil {
		t.Fatalf("split %q: %v", s.Addr, err)
	}
	knownHosts := filepath.Join(dir, "known_hosts")
	sshtestWrite(t, knownHosts, []byte(knownhosts.Line([]string{s.Addr, host}, hostKey)+"\n"))
	globalConfig := filepath.Join(dir, "gitconfig")
	sshtestWrite(t, globalConfig, nil)

	command := "ssh -F none -o BatchMode=yes -o UserKnownHostsFile='" + knownHosts +
		"' -o StrictHostKeyChecking=yes -i '" + keyFile + "' -o IdentitiesOnly=yes"
	env := append(gitEnv(dir, globalConfig),
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(dir),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_SSH_COMMAND="+command,
		"GIT_AUTHOR_NAME=sshtest",
		"GIT_AUTHOR_EMAIL=sshtest@example.invalid",
		"GIT_COMMITTER_NAME=sshtest",
		"GIT_COMMITTER_EMAIL=sshtest@example.invalid",
	)
	return s, &sshtestClient{dir: dir, env: env}
}

func sshtestWrite(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// git runs the host's git in the client's directory with the client's
// environment plus extra and returns its standard output without the trailing
// newline and its standard error.
func (c *sshtestClient) git(t *testing.T, extra []string, args ...string) (string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = c.dir
	cmd.Env = append(append([]string(nil), c.env...), extra...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSuffix(stdout.String(), "\n"), stderr.String()
}

// TestCloneOverSSH checks that the host's git clones a repository from the
// server over the host's ssh with protocol version 2 and gets its head commit.
func TestCloneOverSSH(t *testing.T) {
	s, c := sshtestNewClient(t)
	url := s.InitRepo(t, "repo")
	clone := filepath.Join(c.dir, "clone")

	_, trace := c.git(t, []string{"GIT_TRACE_PACKET=1"}, "-c", "protocol.version=2", "clone", "--quiet", url, clone)
	if !strings.Contains(trace, "< version 2") {
		t.Errorf("the server did not answer with protocol version 2; packet trace:\n%s", trace)
	}
	got, _ := c.git(t, nil, "-C", clone, "rev-parse", "HEAD")
	if want := s.Head(t, "repo"); got != want {
		t.Fatalf("cloned HEAD = %s, want %s", got, want)
	}
}

// TestPushOverSSH checks that a commit carrying a file over 1 MiB pushed with
// the host's git over the host's ssh becomes the server's head.
func TestPushOverSSH(t *testing.T) {
	s, c := sshtestNewClient(t)
	url := s.InitRepo(t, "repo")
	before := s.Head(t, "repo")
	clone := filepath.Join(c.dir, "clone")
	c.git(t, nil, "clone", "--quiet", url, clone)

	large := make([]byte, 2<<20)
	if _, err := rand.Read(large); err != nil {
		t.Fatalf("fill the large file: %v", err)
	}
	sshtestWrite(t, filepath.Join(clone, "large.bin"), large)
	c.git(t, nil, "-C", clone, "add", "large.bin")
	c.git(t, nil, "-C", clone, "commit", "--quiet", "-m", "add a large file")
	c.git(t, nil, "-C", clone, "push", "--quiet", "origin", "main")

	pushed, _ := c.git(t, nil, "-C", clone, "rev-parse", "HEAD")
	if pushed == before {
		t.Fatalf("the local commit did not change HEAD")
	}
	if got := s.Head(t, "repo"); got != pushed {
		t.Fatalf("server head = %s, want the pushed commit %s", got, pushed)
	}
}

// TestNewGitIgnoresEnclosingRepository checks that the git processes the
// server starts do not discover a repository around the directory they run in:
// with the test's temporary directory and the test process's working directory
// both inside a repository whose configuration carries a marker key, git reads
// no such key.
func TestNewGitIgnoresEnclosingRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("the host has no git on PATH, which this test runs: %v", err)
	}
	outer, err := os.MkdirTemp("", "outer")
	if err != nil {
		t.Fatalf("create the enclosing directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(outer) })
	setup := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Env = gitEnv(outer, os.DevNull)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	setup("init", "--quiet", outer)
	setup("-C", outer, "config", "sshtest.marker", "enclosing")
	inner := filepath.Join(outer, "tmp")
	if err := os.Mkdir(inner, 0o700); err != nil {
		t.Fatalf("create the temporary directory inside the repository: %v", err)
	}
	t.Setenv("TMPDIR", inner)
	t.Setenv("GOTMPDIR", inner)
	t.Chdir(outer)

	s := New(t, Options{})
	if !strings.HasPrefix(s.root, inner+string(filepath.Separator)) {
		t.Fatalf("server root %q is not inside %q; the scenario does not hold", s.root, inner)
	}
	origins := s.git(t, nil, "config", "--list", "--show-origin")
	if strings.Contains(origins, "sshtest.marker") {
		t.Errorf("git read the enclosing repository's configuration:\n%s", origins)
	}
	s.InitRepo(t, "repo")
	if s.Head(t, "repo") == "" {
		t.Errorf("Head of the new repository is empty")
	}
}
