// Package gittest provides a git hosting service over plain HTTP, served by
// the host's git http-backend behind basic authentication, for tests that
// clone from it and push to it.
package gittest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cgi" //nolint:gosec // G504: httpoxy was fixed in Go 1.6.3, and the CGI only runs git http-backend for tests.
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	defaultAddr = "127.0.0.1:0"
	realm       = "gittest"
	branch      = "main"

	// maxRequestBody bounds the request body read into memory before the
	// request is handed to the CGI.
	maxRequestBody = 64 << 20

	// The three limits below only keep a hung peer or git process from holding
	// a test forever; they are generous upper bounds, and no case's outcome
	// depends on reaching one.
	headerTimeout   = 30 * time.Second
	shutdownTimeout = 30 * time.Second
	gitTimeout      = 2 * time.Minute
)

var repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Options configures a Server.
type Options struct {
	// Addr is the TCP address to listen on; empty means 127.0.0.1:0.
	Addr string
	// Check reports whether a basic-auth user name and password are accepted.
	// It is called once per request, possibly concurrently. A nil Check
	// rejects every request.
	Check func(user, password string) bool
}

// Server is a running git hosting service. Its methods are safe for
// concurrent use.
type Server struct {
	// URL is http://<host>:<port> of the listener, without a trailing slash.
	URL string

	git    string
	dir    string
	root   string
	env    []string
	cgiEnv []string
	check  func(user, password string) bool
	logs   *gittestLog
}

// New starts a server on o.Addr and stops it when the test ends. Repositories
// live under a directory of t.TempDir(). Every request must carry basic
// authentication that o.Check accepts, or it is answered 401 with a
// WWW-Authenticate challenge; an accepted request body larger than 64 MiB is
// answered 413. The accepted user name reaches git http-backend as
// REMOTE_USER, which enables pushing. git http-backend and every git command
// the server runs see only the environment the server gives them, never the
// host's git configuration. It fails the test when git is not on PATH or the
// address cannot be listened on.
func New(t testing.TB, o Options) *Server {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("gittest: git is not on PATH, and the server runs the host's git http-backend: %v", err)
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "repos")
	home := filepath.Join(dir, "home")
	for _, d := range []string{root, home} {
		if err = os.Mkdir(d, 0o700); err != nil {
			t.Fatalf("gittest: create %s: %v", d, err)
		}
	}
	global := filepath.Join(home, ".gitconfig")
	if err = os.WriteFile(global, nil, 0o600); err != nil {
		t.Fatalf("gittest: create %s: %v", global, err)
	}
	// git must not climb out of dir into a repository enclosing it, as it
	// would when TMPDIR lies inside a checkout: it would read that
	// repository's configuration. The ceiling is the parent of dir, and git
	// compares it with the resolved working directory.
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("gittest: resolve %s: %v", dir, err)
	}
	isolation := []string{
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + global, "HOME=" + home,
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(resolved),
	}

	addr := o.Addr
	if addr == "" {
		addr = defaultAddr
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("gittest: listen on %s: %v", addr, err)
	}

	s := &Server{
		URL:    "http://" + listener.Addr().String(),
		git:    git,
		dir:    resolved,
		root:   root,
		env:    append(withoutHostGit(os.Environ()), isolation...),
		cgiEnv: append([]string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}, isolation...),
		check:  o.Check,
		logs:   &gittestLog{t: t},
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(s.serveHTTP),
		ReadHeaderTimeout: headerTimeout,
		ErrorLog:          log.New(s.logs, "gittest: http: ", 0),
	}
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logs.printf("gittest: serve: %v", err)
		}
	}()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
		}
		s.logs.close()
	})
	return s
}

// InitRepo creates a bare repository holding one commit on branch main and
// returns its clone URL, <URL>/<name>.git. name must start with a letter or
// digit and contain only letters, digits, '.', '_' and '-'; an invalid or
// existing name, or a failing git command, fails the test.
func (s *Server) InitRepo(t testing.TB, name string) string {
	t.Helper()
	if !repoName.MatchString(name) {
		t.Fatalf("gittest: repository name %q is not a letter or digit followed by letters, digits, '.', '_' or '-'", name)
	}
	bare := s.bare(name)
	if _, err := os.Lstat(bare); err == nil {
		t.Fatalf("gittest: repository %q already exists", name)
	}
	work := t.TempDir()
	s.run(t, "init", "--quiet", "--bare", "--initial-branch="+branch, bare)
	s.run(t, "init", "--quiet", "--initial-branch="+branch, work)
	readme := filepath.Join(work, "README")
	if err := os.WriteFile(readme, []byte(name+"\n"), 0o600); err != nil {
		t.Fatalf("gittest: write %s: %v", readme, err)
	}
	s.run(t, "-C", work, "add", "README")
	s.run(t, "-C", work, "-c", "user.name=gittest", "-c", "user.email=gittest@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "Initial commit")
	s.run(t, "-C", work, "push", "--quiet", bare, branch+":"+branch)
	return s.URL + "/" + name + ".git"
}

// Head returns the commit the current branch of the repository name points
// to. A missing repository or a failing git command fails the test.
func (s *Server) Head(t testing.TB, name string) string {
	t.Helper()
	if !repoName.MatchString(name) {
		t.Fatalf("gittest: repository name %q is not a letter or digit followed by letters, digits, '.', '_' or '-'", name)
	}
	return strings.TrimSpace(s.run(t, "--git-dir="+s.bare(name), "rev-parse", "--verify", "HEAD"))
}

func (s *Server) bare(name string) string {
	return filepath.Join(s.root, name+".git")
}

func (s *Server) run(t testing.TB, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.git, args...) //nolint:gosec // G204: the arguments are built here from validated repository names, not from input.
	cmd.Dir = s.dir
	cmd.Env = s.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("gittest: git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// serveHTTP authenticates the request and buffers its body before the CGI
// sees it: git http-backend does no authentication, and net/http/cgi refuses
// chunked request bodies, which git sends for a push larger than
// http.postBuffer.
func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	user, password, ok := r.BasicAuth()
	if !ok || s.check == nil || !s.check(user, password) {
		w.Header().Set("WWW-Authenticate", `Basic realm="`+realm+`"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
	if err != nil {
		if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "reading the request body failed", http.StatusBadRequest)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.TransferEncoding = nil
	r.Header.Del("Transfer-Encoding")

	handler := &cgi.Handler{
		Path:   s.git,
		Args:   []string{"http-backend"},
		Dir:    s.root,
		Env:    append(slices.Clone(s.cgiEnv), "REMOTE_USER="+user),
		Logger: log.New(s.logs, "gittest: cgi: ", 0),
		Stderr: s.logs,
	}
	handler.ServeHTTP(w, r)
}

// withoutHostGit drops the variables through which the host's git
// configuration, credential helpers, proxies and certificate stores would
// reach a git process.
func withoutHostGit(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return strings.HasPrefix(key, "GIT_") || strings.HasPrefix(key, "SSL_CERT") ||
			strings.HasSuffix(key, "_proxy") || strings.HasSuffix(key, "_PROXY") || key == "HOME"
	})
}

// gittestLog writes the server's and git http-backend's diagnostics to the
// test log until the server stops, and drops them afterwards, when the test
// log may already be closed.
type gittestLog struct {
	t      testing.TB
	mu     sync.Mutex
	closed bool
}

func (l *gittestLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.t.Log(strings.TrimRight(string(p), "\n"))
	}
	return len(p), nil
}

func (l *gittestLog) printf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.t.Logf(format, args...)
	}
}

func (l *gittestLog) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
}
