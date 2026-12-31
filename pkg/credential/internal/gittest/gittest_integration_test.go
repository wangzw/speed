//go:build integration

package gittest

import (
	"context"
	"crypto/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core/coretest"
)

// largerThanPostBuffer exceeds git's default http.postBuffer of 1 MiB, past
// which git sends the pack as a chunked request body.
const largerThanPostBuffer = 3 << 20

// gittestClient runs the host's git as a client of a Server, with an
// environment that keeps the host's git configuration, credential helpers
// and proxies out.
type gittestClient struct {
	git string
	env []string
}

func newGittestClient(t *testing.T) *gittestClient {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git is not on PATH, and the cases run the host's git as the client: %v", err)
	}
	home := t.TempDir()
	global := filepath.Join(home, ".gitconfig")
	if err := os.WriteFile(global, nil, 0o600); err != nil {
		t.Fatalf("create %s: %v", global, err)
	}
	env := append(withoutHostGit(os.Environ()),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+global, "HOME="+home, "GIT_TERMINAL_PROMPT=0")
	return &gittestClient{git: git, env: env}
}

func (c *gittestClient) run(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(gitTimeout))
	defer cancel()
	cmd := exec.CommandContext(ctx, c.git, args...)
	cmd.Env = c.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", args[0], err, out)
	}
	return string(out)
}

func (c *gittestClient) commit(t *testing.T, work, message string) string {
	t.Helper()
	c.run(t, "-C", work, "add", "--all")
	c.run(t, "-C", work, "-c", "user.name=client", "-c", "user.email=client@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "--quiet", "-m", message)
	return strings.TrimSpace(c.run(t, "-C", work, "rev-parse", "--verify", "HEAD"))
}

// withCredentials returns cloneURL carrying user and password as its user
// information.
func withCredentials(t *testing.T, cloneURL, user, password string) string {
	t.Helper()
	u, err := url.Parse(cloneURL)
	if err != nil {
		t.Fatalf("parse the clone URL %q: %v", cloneURL, err)
	}
	u.User = url.UserPassword(user, password)
	return u.String()
}

// gittestAccept returns a Check accepting only user and password.
func gittestAccept(user, password string) func(string, string) bool {
	return func(u, p string) bool { return u == user && p == password }
}

func cloneWithAccess(t *testing.T, c *gittestClient, cloneURL string) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "work")
	c.run(t, "clone", "--quiet", withCredentials(t, cloneURL, "alice", "s3cret"), work)
	return work
}

// TestCloneWithBasicAuth checks that git clones a repository with credentials
// Check accepts, and that Check receives the user name and password unchanged.
func TestCloneWithBasicAuth(t *testing.T) {
	t.Parallel()
	rec := &gittestRecorder{want: gittestCredentials{user: "alice", password: "p:a@ss w%rd/é"}}
	s := New(t, Options{Check: rec.check})
	cloneURL := s.InitRepo(t, "project")
	c := newGittestClient(t)
	work := filepath.Join(t.TempDir(), "work")

	c.run(t, "clone", "--quiet", withCredentials(t, cloneURL, rec.want.user, rec.want.password), work)

	if _, err := os.Stat(filepath.Join(work, "README")); err != nil {
		t.Fatalf("the clone lacks the initial commit's README: %v", err)
	}
	calls := rec.calls()
	if len(calls) == 0 {
		t.Fatal("Check was never called during the clone")
	}
	for _, got := range calls {
		if got != rec.want {
			t.Fatal("Check received credentials other than those in the clone URL")
		}
	}
}

// TestPushLargerThanPostBuffer checks that a push of incompressible content
// larger than git's default http.postBuffer succeeds and moves Head.
func TestPushLargerThanPostBuffer(t *testing.T) {
	t.Parallel()
	s := New(t, Options{Check: gittestAccept("alice", "s3cret")})
	cloneURL := s.InitRepo(t, "large")
	before := s.Head(t, "large")
	c := newGittestClient(t)
	work := cloneWithAccess(t, c, cloneURL)
	blob := make([]byte, largerThanPostBuffer)
	if _, err := rand.Read(blob); err != nil {
		t.Fatalf("generate the blob: %v", err)
	}
	if err := os.WriteFile(filepath.Join(work, "blob.bin"), blob, 0o600); err != nil {
		t.Fatalf("write the blob: %v", err)
	}
	pushed := c.commit(t, work, "Add a large blob")

	c.run(t, "-C", work, "push", "--quiet", "origin", branch)

	if got := s.Head(t, "large"); got != pushed || got == before {
		t.Fatalf("Head = %s after pushing %s (it was %s before)", got, pushed, before)
	}
}

// TestHeadFollowsPush checks that Head reports the commit a push moved the
// current branch to.
func TestHeadFollowsPush(t *testing.T) {
	t.Parallel()
	s := New(t, Options{Check: gittestAccept("alice", "s3cret")})
	cloneURL := s.InitRepo(t, "follow")
	c := newGittestClient(t)
	work := cloneWithAccess(t, c, cloneURL)
	before := s.Head(t, "follow")
	if local := strings.TrimSpace(c.run(t, "-C", work, "rev-parse", "--verify", "HEAD")); local != before {
		t.Fatalf("Head = %s before any push, but the clone is at %s", before, local)
	}
	if err := os.WriteFile(filepath.Join(work, "change.txt"), []byte("change\n"), 0o600); err != nil {
		t.Fatalf("write the change: %v", err)
	}
	pushed := c.commit(t, work, "Change")

	c.run(t, "-C", work, "push", "--quiet", "origin", branch)

	if got := s.Head(t, "follow"); got != pushed {
		t.Fatalf("Head = %s after pushing %s", got, pushed)
	}
}

// TestListensOnGivenAddr checks that the server listens on the address in
// Options.Addr, that URL names it, and that git requests are served there.
func TestListensOnGivenAddr(t *testing.T) {
	t.Parallel()
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	addr := probe.Addr().String()
	if err = probe.Close(); err != nil {
		t.Fatalf("release the free port: %v", err)
	}

	s := New(t, Options{Addr: addr, Check: gittestAccept("alice", "s3cret")})

	if want := "http://" + addr; s.URL != want {
		t.Fatalf("URL = %q, want %q", s.URL, want)
	}
	cloneURL := s.InitRepo(t, "addr")
	if !strings.HasPrefix(cloneURL, s.URL+"/") {
		t.Fatalf("clone URL %q does not start with %q", cloneURL, s.URL+"/")
	}
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(requestTimeout))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/addr.git/info/refs?service=git-upload-pack", nil)
	if err != nil {
		t.Fatalf("build the request: %v", err)
	}
	req.SetBasicAuth("alice", "s3cret")
	transport := &http.Transport{}
	t.Cleanup(transport.CloseIdleConnections)
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		t.Fatalf("request the advertisement from %s: %v", addr, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 from git http-backend on %s", resp.StatusCode, addr)
	}
}

// enclosingKey is a configuration key only the enclosing repository of
// TestServerGitIgnoresEnclosingRepository sets.
const enclosingKey = "gittest.enclosing"

// gittestInside is a test whose temporary directory is made inside a fixed
// directory, the way TMPDIR inside a checkout places it.
type gittestInside struct {
	testing.TB
	parent string
}

func (g gittestInside) TempDir() string {
	dir, err := os.MkdirTemp(g.parent, "work")
	if err != nil {
		g.Fatalf("create a temporary directory in %s: %v", g.parent, err)
	}
	return dir
}

// TestServerGitIgnoresEnclosingRepository checks that the git commands the
// server runs do not discover a repository enclosing the directory they work
// in, and so never read its configuration. The test process itself runs inside
// that repository, so a command that inherits its working directory finds it
// too.
func TestServerGitIgnoresEnclosingRepository(t *testing.T) {
	c := newGittestClient(t)
	outer := filepath.Join(t.TempDir(), "outer")
	c.run(t, "init", "--quiet", "--initial-branch="+branch, outer)
	c.run(t, "-C", outer, "config", enclosingKey, "set")
	t.Chdir(outer)
	if got := strings.TrimSpace(c.run(t, "config", "--get", enclosingKey)); got != "set" {
		t.Fatalf("a client started in the enclosing repository reads %s = %q, want %q", enclosingKey, got, "set")
	}
	s := New(gittestInside{TB: t, parent: outer}, Options{})

	listed := s.run(t, "config", "--list", "--show-origin")

	if strings.Contains(listed, enclosingKey) {
		t.Fatalf("a git command of the server read the enclosing repository's configuration:\n%s", listed)
	}
}

// TestInitRepoHasOneCommit checks that InitRepo returns <URL>/<name>.git for a
// bare repository holding exactly one commit, which Head reports.
func TestInitRepoHasOneCommit(t *testing.T) {
	t.Parallel()
	s := New(t, Options{Check: gittestAccept("alice", "s3cret")})

	cloneURL := s.InitRepo(t, "single")

	if want := s.URL + "/single.git"; cloneURL != want {
		t.Fatalf("InitRepo = %q, want %q", cloneURL, want)
	}
	c := newGittestClient(t)
	gitDir := "--git-dir=" + s.bare("single")
	if count := strings.TrimSpace(c.run(t, gitDir, "rev-list", "--count", "--all")); count != "1" {
		t.Fatalf("the repository holds %s commits, want 1", count)
	}
	if bare := strings.TrimSpace(c.run(t, gitDir, "rev-parse", "--is-bare-repository")); bare != "true" {
		t.Fatalf("the repository is not bare: rev-parse --is-bare-repository = %s", bare)
	}
	head := strings.TrimSpace(c.run(t, gitDir, "rev-parse", "--verify", "HEAD"))
	if got := s.Head(t, "single"); got != head {
		t.Fatalf("Head = %s, want %s", got, head)
	}
	work := cloneWithAccess(t, c, cloneURL)
	if local := strings.TrimSpace(c.run(t, "-C", work, "rev-parse", "--verify", "HEAD")); local != head {
		t.Fatalf("the clone is at %s, want %s", local, head)
	}
}
