//go:build integration

package delivery

import (
	"bytes"
	"context"
	"crypto/rand"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential/internal/gittest"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
)

const (
	answerGitTimeout = time.Minute
	// answerSocketPathLimit is the longest unix socket path Linux accepts, a
	// terminating byte aside.
	answerSocketPathLimit = 107
	// answerLargePush exceeds git's default http.postBuffer of 1 MiB, past
	// which git sends the pack as a chunked request body.
	answerLargePush = 3 << 20
	// answerHelperPackage is the helper program the cases build and run.
	answerHelperPackage = "github.com/vislake/speed/pkg/credential/helper"
)

// answerGitHost is a gittest server that accepts one user name and password and
// counts what its Check saw.
type answerGitHost struct {
	server   *gittest.Server
	cloneURL string
	repo     string
	user     string
	password string

	mu       sync.Mutex
	accepted int
	refused  int
}

// check is the Check of the server.
func (h *answerGitHost) check(user, password string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if user == h.user && password == h.password {
		h.accepted++
		return true
	}
	h.refused++
	return false
}

// seen returns how many requests carried the accepted credentials and how many
// carried others.
func (h *answerGitHost) seen() (accepted, refused int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.accepted, h.refused
}

// hostPort is the host a git client sends for the server.
func (h *answerGitHost) hostPort() string {
	return strings.TrimPrefix(h.server.URL, "http://")
}

// answerGitChannel is a unix socket service that answers each connection with
// the delivery's Answer, as a carrier does for a helper program.
type answerGitChannel struct {
	path string

	mu      sync.Mutex
	actions []string
}

// record keeps the first argument of a request, which names what git asked.
func (c *answerGitChannel) record(args []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(args) == 0 {
		c.actions = append(c.actions, "")
		return
	}
	c.actions = append(c.actions, args[0])
}

// taken returns the actions of the requests received so far, in order.
func (c *answerGitChannel) taken() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.actions)
}

// answerGitRig is a delivery whose helper program, built for the host, is the
// credential helper of a real git client.
type answerGitRig struct {
	answerRig
	helper  string
	gitTool string
	global  string
	home    string
	env     []string
	channel *answerGitChannel
}

// newAnswerGitRig builds the helper program, serves its channel from the
// delivery and prepares the environment of a git client whose only
// configuration is a credential.helper naming the program.
func newAnswerGitRig(t *testing.T) *answerGitRig {
	t.Helper()
	gitTool, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git is not on PATH, and the cases run the host's git as the client: %v", err)
	}
	rig := newAnswerRig(t, answerSQLiteEngine(t))
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the test directory: %v", err)
	}
	helper := answerBuildHelper(t, base)
	if strings.ContainsAny(helper, " \t\n'\"\\$`;&|<>()*?[]#~!{}") {
		t.Fatalf("the helper path %q holds a character git's shell would interpret; point TMPDIR at a plain directory", helper)
	}
	r := &answerGitRig{answerRig: rig, helper: helper, gitTool: gitTool}
	r.channel = answerServeChannel(t, rig)

	var conf bytes.Buffer
	err = helperwire.WriteConf(&conf, helperwire.Conf{
		Path:     helper,
		Channel:  helperwire.Channel{Kind: "unix", Path: r.channel.path},
		RetryFor: "0s",
	})
	if err != nil {
		t.Fatalf("encode the conf file: %v", err)
	}
	if err = os.WriteFile(helper+".conf", conf.Bytes(), 0o600); err != nil {
		t.Fatalf("write the conf file: %v", err)
	}

	r.home = filepath.Join(base, "home")
	if err = os.Mkdir(r.home, 0o700); err != nil {
		t.Fatalf("create %s: %v", r.home, err)
	}
	r.global = filepath.Join(r.home, ".gitconfig")
	config := "[credential]\n\thelper = " + helper + "\n"
	if err = os.WriteFile(r.global, []byte(config), 0o600); err != nil {
		t.Fatalf("write %s: %v", r.global, err)
	}
	r.env = answerGitEnviron(os.Environ(), r.global, r.home)
	return r
}

// answerSQLiteEngine returns the SQLite entry of the engine list: the database
// is not what these cases examine.
func answerSQLiteEngine(t *testing.T) engine {
	t.Helper()
	for _, e := range engines {
		if e.name == "sqlite" {
			return e
		}
	}
	t.Fatal("the engine list has no sqlite entry, and these cases run on SQLite only")
	return engine{}
}

// answerBuildHelper builds the helper program with cgo off for the host's
// system and architecture into dir and returns its path.
func answerBuildHelper(t *testing.T, dir string) string {
	t.Helper()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go is not on PATH, and the cases build the helper program with it: %v", err)
	}
	out := filepath.Join(dir, "credential-helper")
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Minute))
	defer cancel()
	var output bytes.Buffer
	cmd := exec.CommandContext(ctx, goTool, "build", "-o", out, answerHelperPackage) //nolint:gosec // G204: the program and the package are constants of this test.
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err = cmd.Run(); err != nil {
		t.Fatalf("building %s: %v\n%s", answerHelperPackage, err, output.String())
	}
	return out
}

// answerSocketPath returns a socket path in a new directory with a short name,
// removed when the case ends, and fails the case when the path is too long for
// a unix socket.
func answerSocketPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "gh")
	if err != nil {
		t.Fatalf("create the socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	if len(path) > answerSocketPathLimit {
		t.Fatalf("the socket path %q is %d bytes, over the %d a unix socket allows; TMPDIR is %d bytes long, point TMPDIR at a shorter directory",
			path, len(path), answerSocketPathLimit, len(os.TempDir()))
	}
	return path
}

// answerServeChannel listens on a unix socket and answers every connection by
// decoding a helper request, calling Answer for answerEnv with rig's context
// and writing the reply back; an Answer error fails the case and closes the
// connection. The listener closes and its connections finish when the case
// ends.
func answerServeChannel(t *testing.T, rig answerRig) *answerGitChannel {
	t.Helper()
	c := &answerGitChannel{path: answerSocketPath(t)}
	listener, err := net.Listen("unix", c.path)
	if err != nil {
		t.Fatalf("listen on %s: %v", c.path, err)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { c.serve(t, rig, conn) })
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		wg.Wait()
	})
	return c
}

// serve answers the one request on conn.
func (c *answerGitChannel) serve(t *testing.T, rig answerRig, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(coretest.Scale(answerGitTimeout))); err != nil {
		t.Errorf("set the connection deadline: %v", err)
		return
	}
	q, err := helperwire.DecodeRequest(conn)
	if err != nil {
		t.Errorf("decode the helper request: %v", err)
		return
	}
	c.record(q.Args)
	reply, err := rig.td.d.Answer(rig.ctx, answerEnv, HelperRequest{Path: q.Path, Args: q.Args, Stdin: q.Stdin, HostKey: q.HostKey})
	if err != nil {
		t.Errorf("Answer for the call of %v: %v", c.lastAction(), err)
		return
	}
	if err = helperwire.EncodeReply(conn, helperwire.Reply{Stdout: reply.Stdout, ExitCode: reply.ExitCode}); err != nil {
		t.Errorf("encode the helper reply: %v", err)
	}
}

// lastAction returns the action of the latest request received.
func (c *answerGitChannel) lastAction() string {
	taken := c.taken()
	if len(taken) == 0 {
		return ""
	}
	return taken[len(taken)-1]
}

// answerGitEnviron returns environ without the variables through which the
// host's git configuration, credential helpers, proxies, certificate stores and
// agents would reach git, plus the variables that confine git to the global
// file, stop it looking for a repository above home (TMPDIR may lie inside the
// repository the tests run from), make its messages English and keep it from
// prompting on a terminal.
func answerGitEnviron(environ []string, global, home string) []string {
	kept := slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return strings.HasPrefix(key, "GIT_") || strings.HasPrefix(key, "SSL_CERT") ||
			strings.HasSuffix(key, "_proxy") || strings.HasSuffix(key, "_PROXY") ||
			strings.HasPrefix(key, "LC_") || strings.HasPrefix(key, "XDG_") ||
			key == "HOME" || key == "LANG" || key == "LANGUAGE" || key == "SSH_AUTH_SOCK" || key == "SSH_ASKPASS"
	})
	return append(kept, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+global, "GIT_TERMINAL_PROMPT=0",
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(home), "HOME="+home, "LC_ALL=C")
}

// git runs the host's git in the test's home directory and returns its
// combined output.
func (r *answerGitRig) git(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(answerGitTimeout))
	defer cancel()
	cmd := exec.CommandContext(ctx, r.gitTool, args...) //nolint:gosec // G204: the arguments are written by the cases, not read from input.
	cmd.Dir = r.home
	cmd.Env = r.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// mustGit runs git and fails the case when it fails.
func (r *answerGitRig) mustGit(t *testing.T, args ...string) string {
	t.Helper()
	out, err := r.git(args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", args[0], err, out)
	}
	return out
}

// newHost starts a git hosting server that accepts user and password and
// creates the repository repo on it.
func (r *answerGitRig) newHost(t *testing.T, user, password, repo string) *answerGitHost {
	t.Helper()
	h := &answerGitHost{user: user, password: password, repo: repo}
	h.server = gittest.New(t, gittest.Options{Check: h.check})
	h.cloneURL = h.server.InitRepo(t, repo)
	return h
}

// grant makes the core hold user and password of h under alias and returns the
// route that hands them to git for h's host.
func (r *answerGitRig) grant(h *answerGitHost, alias string) Route {
	answerSnapshotValue(r.td.uses, answerEnv, alias, answerFields("user", h.user, "token", h.password))
	return Route{Host: h.hostPort(), Slots: map[string]string{
		"username": "${" + alias + ".user}",
		"password": "${" + alias + ".token}",
	}}
}

// installPlan writes the plan of answerEnv: the git helper program with routes.
func (r *answerGitRig) installPlan(t *testing.T, routes ...Route) {
	t.Helper()
	r.plan(t, answerEnv, false, answerHelperItem(r.helper, protocolGit, routes...))
}

// clone clones h's repository and returns the working directory.
func (r *answerGitRig) clone(t *testing.T, h *answerGitHost) string {
	t.Helper()
	work := filepath.Join(t.TempDir(), "work")
	r.mustGit(t, "clone", "--quiet", h.cloneURL, work)
	return work
}

// answerTreeHolds reports whether any file under dir, the .git directory
// included, contains text.
func answerTreeHolds(t *testing.T, dir, text string) bool {
	t.Helper()
	found := false
	fsys := os.DirFS(dir)
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		if bytes.Contains(b, []byte(text)) {
			found = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	return found
}

// answerGitCredentials are the credentials the cases give the hosts. Each host
// has its own, so a credential delivered to the wrong host shows.
const (
	answerGitUserA     = "alice-a"
	answerGitPasswordA = "answer-git-password-of-host-a"
	answerGitUserB     = "bob-b"
	answerGitPasswordB = "answer-git-password-of-host-b"
	answerGitUserC     = "carol-c"
	answerGitPasswordC = "answer-git-password-of-host-c"
)

// TestGitConfigIsolated checks that the environment the cases give git leaves
// no configuration but the test's own file, whatever the host's git is
// configured with.
func TestGitConfigIsolated(t *testing.T) {
	r := newAnswerGitRig(t)

	out := r.mustGit(t, "config", "--list", "--show-origin")

	origin := "file:" + r.global
	sawHelper := false
	for line := range strings.Lines(out) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			continue
		}
		from, setting, ok := strings.Cut(line, "\t")
		if !ok || from != origin {
			t.Errorf("git read the configuration line %q, whose origin is not the test's file %s", line, r.global)
			continue
		}
		if setting == "credential.helper="+r.helper {
			sawHelper = true
		}
	}
	if !sawHelper {
		t.Errorf("git did not read credential.helper=%s from the test's file; its configuration is:\n%s", r.helper, out)
	}
}

// TestGitCloneThroughHelper checks that git clones from a server that asks for
// credentials, with the helper program as its only source of them, and that
// the password is left neither in the clone nor in its configuration.
func TestGitCloneThroughHelper(t *testing.T) {
	r := newAnswerGitRig(t)
	a := r.newHost(t, answerGitUserA, answerGitPasswordA, "project")
	r.installPlan(t, r.grant(a, "a"))

	work := r.clone(t, a)

	if _, err := os.Stat(filepath.Join(work, "README")); err != nil {
		t.Fatalf("the clone lacks the initial commit's README: %v", err)
	}
	if accepted, refused := a.seen(); accepted == 0 || refused != 0 {
		t.Errorf("the server saw %d requests with the delivered credentials and %d with others", accepted, refused)
	}
	if answerTreeHolds(t, work, answerGitPasswordA) {
		t.Error("the clone or its configuration holds the password delivered to git")
	}
	if got, want := r.channel.taken(), []string{"get", "store"}; !slices.Equal(got, want) {
		t.Errorf("git asked the helper %v, want %v", got, want)
	}
}

// TestGitHostsGetTheirOwnCredentials checks that two servers on different ports
// are each cloned with the credentials of their own route, and that a server
// without a route gets none and the clone fails saying git has no credentials.
func TestGitHostsGetTheirOwnCredentials(t *testing.T) {
	r := newAnswerGitRig(t)
	a := r.newHost(t, answerGitUserA, answerGitPasswordA, "project")
	b := r.newHost(t, answerGitUserB, answerGitPasswordB, "project")
	c := r.newHost(t, answerGitUserC, answerGitPasswordC, "project")
	r.installPlan(t, r.grant(a, "a"), r.grant(b, "b"))

	r.clone(t, a)
	r.clone(t, b)
	out, err := r.git("clone", "--quiet", c.cloneURL, filepath.Join(t.TempDir(), "work"))

	if err == nil {
		t.Fatal("git cloned a server no route has credentials for")
	}
	if !strings.Contains(out, "could not read Username") || !strings.Contains(out, "terminal prompts disabled") {
		t.Errorf("git's message does not say it had no credentials:\n%s", out)
	}
	for name, h := range map[string]*answerGitHost{"a": a, "b": b} {
		if accepted, refused := h.seen(); accepted == 0 || refused != 0 {
			t.Errorf("server %s saw %d requests with its own credentials and %d with others", name, accepted, refused)
		}
	}
	if accepted, refused := c.seen(); accepted+refused != 0 {
		t.Errorf("the server without a route saw %d requests with credentials", accepted+refused)
	}
}

// TestGitPushLargeThroughHelper checks that a push larger than http.postBuffer,
// which git sends as a chunked body, succeeds on the helper's credentials and
// moves the server's head.
func TestGitPushLargeThroughHelper(t *testing.T) {
	r := newAnswerGitRig(t)
	a := r.newHost(t, answerGitUserA, answerGitPasswordA, "large")
	r.installPlan(t, r.grant(a, "a"))
	work := r.clone(t, a)
	before := a.server.Head(t, a.repo)
	blob := make([]byte, answerLargePush)
	if _, err := rand.Read(blob); err != nil {
		t.Fatalf("generate the blob: %v", err)
	}
	if err := os.WriteFile(filepath.Join(work, "blob.bin"), blob, 0o600); err != nil {
		t.Fatalf("write the blob: %v", err)
	}
	r.mustGit(t, "-C", work, "add", "--all")
	r.mustGit(t, "-C", work, "-c", "user.name=client", "-c", "user.email=client@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "Add a large blob")
	pushed := strings.TrimSpace(r.mustGit(t, "-C", work, "rev-parse", "--verify", "HEAD"))

	r.mustGit(t, "-C", work, "push", "--quiet", "origin", "main")

	if got := a.server.Head(t, a.repo); got != pushed || got == before {
		t.Fatalf("Head = %s after pushing %s (it was %s before)", got, pushed, before)
	}
}

// TestGitFetchesAudited checks that every git operation is audited and counted
// once, by the call that asked for the credential: a success names the aliases,
// a host without a route is audited as no credential with its host and no
// aliases, and the store git sends after a success is neither audited nor
// counted.
func TestGitFetchesAudited(t *testing.T) {
	r := newAnswerGitRig(t)
	a := r.newHost(t, answerGitUserA, answerGitPasswordA, "project")
	b := r.newHost(t, answerGitUserB, answerGitPasswordB, "project")
	c := r.newHost(t, answerGitUserC, answerGitPasswordC, "project")
	r.installPlan(t, r.grant(a, "a"), r.grant(b, "b"))

	work := r.clone(t, a)
	r.mustGit(t, "-C", work, "fetch", "--quiet", "origin")
	r.clone(t, b)
	if _, err := r.git("clone", "--quiet", c.cloneURL, filepath.Join(t.TempDir(), "work")); err == nil {
		t.Fatal("git cloned a server no route has credentials for")
	}

	rows := answerEntries(r.td.audit)
	want := []audit.Entry{
		r.fetchRow(a, audit.OutcomeSuccess, "a"),
		r.fetchRow(a, audit.OutcomeSuccess, "a"),
		r.fetchRow(b, audit.OutcomeSuccess, "b"),
		r.fetchRow(c, auditNoCredential, ""),
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("the audit rows are %+v, want %+v", rows, want)
	}
	wantActions := []string{"get", "store", "get", "store", "get", "store", "get"}
	if got := r.channel.taken(); !slices.Equal(got, wantActions) {
		t.Errorf("git asked the helper %v, want %v", got, wantActions)
	}
	wantCounts := map[string]int64{
		protocolGit + "/" + audit.OutcomeSuccess: 3,
		protocolGit + "/" + auditNoCredential:    1,
	}
	if got := answerRequestCounts(t, r.reader); !reflect.DeepEqual(got, wantCounts) {
		t.Errorf("the helper requests counted are %v, want %v", got, wantCounts)
	}
}

// fetchRow is the audit row of a get call for h's host that ended in outcome
// and used aliases, none when aliases is empty.
func (r *answerGitRig) fetchRow(h *answerGitHost, outcome, aliases string) audit.Entry {
	detail := map[string]string{
		auditPathKey:     r.helper,
		auditProtocolKey: protocolGit,
		auditHostKey:     h.hostPort(),
	}
	if aliases != "" {
		detail[auditAliasesKey] = aliases
	}
	return audit.Entry{
		Action:  auditHelperAnswered,
		Object:  answerEnv.Kind + ":" + answerEnv.ID,
		Outcome: outcome,
		Detail:  detail,
	}
}
