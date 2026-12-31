//go:build integration

package delivery

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
	"github.com/vislake/speed/pkg/credential/internal/sshtest"
)

const (
	// entryHelperPackage is the program the cases build and run as serve.
	entryHelperPackage = "github.com/vislake/speed/pkg/credential/helper"
	// entrySocketLimit is the longest Socket a plan may give.
	entrySocketLimit = 100
	// entryAlias is the alias the helper item's key slot names.
	entryAlias = "deploy"
	// entryRepo is the name of the repository the cases clone.
	entryRepo = "repo"
	// entryPrivateKeyMarker is what every private key file in PEM or OpenSSH
	// format contains.
	entryPrivateKeyMarker = "PRIVATE KEY"
)

// entryServe is the serve process of one case.
type entryServe struct {
	exited chan struct{}
	stderr bytes.Buffer
}

// running reports whether the process has not exited.
func (p *entryServe) running() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// entryRig is the signing entry of one case: the helper program running serve
// on a socket in a short directory, a stand-in for the platform behind it that
// answers through answerAgent, an SSH server holding a repository that
// authorizes one key, and the environment the host's git and ssh run in.
type entryRig struct {
	rig       agentRig
	key       agentKey
	server    *sshtest.Server
	url       string
	dir       string
	helperBin string
	agentSock string
	env       []string
	serve     *entryServe
	// disabled makes the uses double answer credential.ErrUnavailable.
	disabled atomic.Bool
}

// entryNewRig starts the whole arrangement for key, which only the uses
// double holds. It fails the case when the host lacks a tool the case runs.
func entryNewRig(t *testing.T, key agentKey) *entryRig {
	t.Helper()
	entryRequireHost(t)
	r := &entryRig{key: key, dir: entryNewDir(t)}
	r.agentSock = filepath.Join(r.dir, "agent.sock")
	channelSock := filepath.Join(r.dir, "channel.sock")

	r.server = sshtest.New(t, sshtest.Options{Authorized: [][]byte{key.pub.Blob}})
	r.url = r.server.InitRepo(t, entryRepo)

	r.rig = agentNewRig(t)
	r.rig.td.uses.keysFn = func(context.Context, credential.Holder, string) ([]credential.PublicKey, error) {
		if r.disabled.Load() {
			return nil, credential.ErrUnavailable
		}
		return []credential.PublicKey{key.pub}, nil
	}
	r.rig.td.uses.signFn = func(_ context.Context, _ credential.Holder, _ string, req credential.SignRequest) ([]byte, error) {
		if r.disabled.Load() {
			return nil, credential.ErrUnavailable
		}
		return agentSign(key.signer, req.Data, req.Flags)
	}

	entryStartChannel(t, r.rig, channelSock)
	r.helperBin = entryBuildHelper(t, r.dir)
	r.serve = entryStartServe(t, r.helperBin, channelSock, r.agentSock)
	r.env = entryEnv(t, r)
	return r
}

// entryRequireHost fails the case unless the host has the programs it runs and
// the running user has the passwd entry ssh looks its home directory up in.
func entryRequireHost(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"go", "git", "ssh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("the host has no %s on PATH, which this test runs: %v", tool, err)
		}
	}
	if _, err := user.LookupId(strconv.Itoa(os.Getuid())); err != nil {
		t.Fatalf("the running user has no entry in /etc/passwd, which ssh needs: %v", err)
	}
}

// entryNewDir creates the case's directory under TMPDIR with a short name and
// removes it when the case ends. It fails the case when a socket path in it
// would be longer than a plan's Socket may be, naming TMPDIR's length.
func entryNewDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "se")
	if err != nil {
		t.Fatalf("create the case directory: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove the case directory: %v", err)
		}
	})
	for _, name := range []string{"agent.sock", "channel.sock"} {
		if n := len(filepath.Join(dir, name)); n > entrySocketLimit {
			t.Fatalf("the socket path %s is %d bytes, over the %d bytes a plan's Socket may hold "+
				"(Linux itself stops at 107, darwin at 103); TMPDIR is %d bytes long, so point TMPDIR at a shorter directory",
				filepath.Join(dir, name), n, entrySocketLimit, len(os.TempDir()))
		}
	}
	return dir
}

// entryBuildHelper builds the helper program into dir and returns its path.
func entryBuildHelper(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "helper")
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Minute))
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", bin, entryHelperPackage) //nolint:gosec // G204: builds the helper program from a fixed package path into the case's directory.
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the helper program: %v\n%s", err, out)
	}
	return bin
}

// entryStartChannel listens on sock as the channel behind serve and answers each
// request through the rig's answerAgent as a tenant's environment whose helper
// item has one route on entryAlias. It stops when the case ends.
func entryStartChannel(t *testing.T, rig agentRig, sock string) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sock)
	if err != nil {
		t.Fatalf("listen on the channel socket: %v", err)
	}
	helper := agentTarget(agentRoute("", entryAlias))
	var conns sync.WaitGroup
	conns.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Go(func() { entryAnswer(t, rig, helper, conn) })
		}
	})
	t.Cleanup(func() {
		_ = ln.Close()
		conns.Wait()
	})
}

// entryAnswer reads one request from conn, answers it with answerAgent and
// writes the reply, as the platform end of a unix channel does.
func entryAnswer(t *testing.T, rig agentRig, helper HelperTarget, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(coretest.Scale(30 * time.Second)))
	q, err := helperwire.DecodeRequest(conn)
	if err != nil {
		t.Errorf("decode a request from serve: %v", err)
		return
	}
	if q.Path != helper.Path {
		t.Errorf("serve sent the path %q, want %q", q.Path, helper.Path)
	}
	reply, err := rig.td.d.agent.answerAgent(rig.ctx, agentEnv, helper, false,
		HelperRequest{Path: q.Path, Args: q.Args, Stdin: q.Stdin, HostKey: q.HostKey})
	if err != nil {
		t.Errorf("answerAgent: %v", err)
		return
	}
	if err := helperwire.EncodeReply(conn, helperwire.Reply{Stdout: reply.Stdout, ExitCode: reply.ExitCode}); err != nil {
		t.Errorf("encode the reply to serve: %v", err)
	}
}

// entryStartServe writes the helper's conf file beside bin, runs "bin serve" and
// waits until its socket accepts a connection. It stops the process when the
// case ends.
func entryStartServe(t *testing.T, bin, channelSock, agentSock string) *entryServe {
	t.Helper()
	var conf bytes.Buffer
	err := helperwire.WriteConf(&conf, helperwire.Conf{
		Path:     agentPath,
		Channel:  helperwire.Channel{Kind: "unix", Path: channelSock},
		RetryFor: "5s",
		Socket:   agentSock,
	})
	if err != nil {
		t.Fatalf("encode the helper's conf file: %v", err)
	}
	entryWrite(t, bin+".conf", conf.Bytes())

	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, bin, "serve") //nolint:gosec // G204: runs the helper program the case built.
	cmd.Env = []string{}
	p := &entryServe{exited: make(chan struct{})}
	cmd.Stderr = &p.stderr
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start the helper program: %v", err)
	}
	go func() {
		_ = cmd.Wait()
		close(p.exited)
	}()
	t.Cleanup(func() {
		cancel()
		<-p.exited
		if p.stderr.Len() > 0 {
			t.Errorf("serve wrote to its standard error: %s", p.stderr.String())
		}
	})

	deadline := time.NewTimer(coretest.Scale(15 * time.Second))
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", agentSock); err == nil {
			_ = conn.Close()
			return p
		}
		select {
		case <-p.exited:
			t.Fatalf("serve exited before its socket accepted a connection; standard error: %s", p.stderr.String())
		case <-deadline.C:
			t.Fatalf("the signing entry socket %s did not accept a connection in time", agentSock)
		case <-tick.C:
		}
	}
}

// entryEnv returns the environment the host's git and ssh run in: the process
// environment without the variables that would let the host's git or ssh
// configuration, proxies or agent reach the case, with the system and user git
// configuration shut out, git kept from finding a repository around the case's
// directory and the signing entry as the only agent. ssh reads no
// configuration file and no default private key.
func entryEnv(t *testing.T, r *entryRig) []string {
	t.Helper()
	hostKey, err := ssh.ParsePublicKey(r.server.HostKey)
	if err != nil {
		t.Fatalf("parse the server's host key: %v", err)
	}
	host, _, err := net.SplitHostPort(r.server.Addr)
	if err != nil {
		t.Fatalf("split %q: %v", r.server.Addr, err)
	}
	knownHosts := filepath.Join(r.dir, "known_hosts")
	entryWrite(t, knownHosts, []byte(knownhosts.Line([]string{r.server.Addr, host}, hostKey)+"\n"))
	gitConfig := filepath.Join(r.dir, "gitconfig")
	entryWrite(t, gitConfig, nil)
	sshCommand := "ssh -F none -o BatchMode=yes -o UserKnownHostsFile='" + knownHosts +
		"' -o GlobalKnownHostsFile=/dev/null -o StrictHostKeyChecking=yes -o IdentityFile='" +
		filepath.Join(r.dir, "no-key") + "'"

	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(name, "GIT_"), strings.HasPrefix(name, "SSL_CERT"),
			strings.HasSuffix(name, "_proxy"), strings.HasSuffix(name, "_PROXY"),
			name == "HOME", name == "SSH_AUTH_SOCK", name == "SSH_AGENT_PID":
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+gitConfig,
		"HOME="+r.dir,
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(r.dir),
		"SSH_AUTH_SOCK="+r.agentSock,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_SSH_COMMAND="+sshCommand,
	)
}

func entryWrite(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// git runs the host's git in the case's directory under the rig's environment
// and returns its standard output without the trailing newline, its standard
// error and the error of the run.
func (r *entryRig) git(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // G204: runs the host's git with arguments the case builds.
	cmd.Dir = r.dir
	cmd.Env = r.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return strings.TrimSuffix(stdout.String(), "\n"), stderr.String(), err
}

// clone clones the server's repository into the directory name under the case's
// directory and returns the standard error and the error of git clone.
func (r *entryRig) clone(t *testing.T, name string) (string, error) {
	t.Helper()
	_, stderr, err := r.git(t, "clone", "--quiet", r.url, name)
	return stderr, err
}

// expectClone fails the case unless cloning into name succeeds and the clone's
// HEAD is the commit the server's branch main points at.
func (r *entryRig) expectClone(t *testing.T, name string) {
	t.Helper()
	if stderr, err := r.clone(t, name); err != nil {
		t.Fatalf("git clone through the signing entry failed: %v\n%s", err, stderr)
	}
	got, stderr, err := r.git(t, "-C", name, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("git rev-parse HEAD in the clone: %v\n%s", err, stderr)
	}
	if want := r.server.Head(t, entryRepo); got != want {
		t.Fatalf("cloned HEAD = %s, want %s", got, want)
	}
}

// expectSigned fails the case unless the uses double was asked to sign, and
// every request it recorded was for the rig's key under the helper item's
// alias, carried flags and the host key the server reported.
func (r *entryRig) expectSigned(t *testing.T, flags uint32) {
	t.Helper()
	calls := r.rig.td.uses.signCalls.all()
	if len(calls) == 0 {
		t.Fatal("Uses.Sign was never called")
	}
	for _, c := range calls {
		got := c.Request
		switch {
		case c.Holder != agentEnv, c.Alias != entryAlias:
			t.Errorf("Sign was called for %v alias %q, want %v alias %q", c.Holder, c.Alias, agentEnv, entryAlias)
		case !bytes.Equal(got.Key, r.key.pub.Blob):
			t.Errorf("Sign was asked for a key other than the case's (%d bytes)", len(got.Key))
		case got.Flags != flags:
			t.Errorf("SignRequest.Flags = %d, want %d", got.Flags, flags)
		case !bytes.Equal(got.HostKey, r.server.HostKey):
			t.Errorf("SignRequest.HostKey is %d bytes and differs from the server's host key (%d bytes); "+
				"session-bind did not reach the core", len(got.HostKey), len(r.server.HostKey))
		}
	}
}

// expectNoPrivateKey fails the case if a file in the case's directory other
// than the helper program holds a private key, if the environment git and ssh
// ran in carries one, or if SSH_AUTH_SOCK is anything but the signing entry.
// Files and variables are named, never printed.
func (r *entryRig) expectNoPrivateKey(t *testing.T) {
	t.Helper()
	err := filepath.WalkDir(r.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || path == r.helperBin {
			return err
		}
		content, err := os.ReadFile(path) //nolint:gosec // G304: walks the case's own directory.
		if err != nil {
			return err
		}
		if bytes.Contains(content, []byte(entryPrivateKeyMarker)) {
			t.Errorf("the file %s holds a private key", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan the case directory for private keys: %v", err)
	}
	var sockets []string
	for _, kv := range r.env {
		name, value, _ := strings.Cut(kv, "=")
		if strings.Contains(value, entryPrivateKeyMarker) {
			t.Errorf("the environment variable %s holds a private key", name)
		}
		switch name {
		case "SSH_AUTH_SOCK":
			sockets = append(sockets, value)
		case "SSH_AGENT_PID":
			t.Errorf("the environment carries SSH_AGENT_PID, which belongs to another agent")
		}
	}
	if !slices.Equal(sockets, []string{r.agentSock}) {
		t.Errorf("SSH_AUTH_SOCK = %v, want only the signing entry %s", sockets, r.agentSock)
	}
}

// entryRSAKey returns a 2048-bit RSA key.
func entryRSAKey(t *testing.T) agentKey {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate an RSA key: %v", err)
	}
	return agentNewKey(t, priv, "entry-rsa")
}

// entryEd25519Key returns a fresh ed25519 key.
func entryEd25519Key(t *testing.T) agentKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate an ed25519 key: %v", err)
	}
	return agentNewKey(t, priv, "entry-ed25519")
}

// TestGitCloneThroughSigningEntry checks that the host's git, through the
// host's ssh and the helper program's serve, clones a repository from a server
// that authorizes only an ed25519 key held by the uses double, that the host
// key ssh reported with session-bind reached Uses.Sign, and that no private
// key exists in the case's files or environment.
func TestGitCloneThroughSigningEntry(t *testing.T) {
	r := entryNewRig(t, entryEd25519Key(t))

	r.expectClone(t, "clone")

	r.expectSigned(t, 0)
	r.expectNoPrivateKey(t)
}

// TestGitCloneThroughSigningEntryRSA checks that an RSA key held by the uses
// double clones the same way and that ssh asks for the rsa-sha2-512 signature,
// flag 4, of the signing entry.
func TestGitCloneThroughSigningEntryRSA(t *testing.T) {
	r := entryNewRig(t, entryRSAKey(t))

	r.expectClone(t, "clone")

	r.expectSigned(t, 4)
	r.expectNoPrivateKey(t)
}

// TestSigningEntryAfterDisable checks that once the uses double answers
// ErrUnavailable a clone fails with ssh's public key refusal while serve keeps
// running, and that a clone through the same serve succeeds again once the
// uses double answers again.
func TestSigningEntryAfterDisable(t *testing.T) {
	r := entryNewRig(t, entryEd25519Key(t))
	r.expectClone(t, "before")

	r.disabled.Store(true)
	stderr, err := r.clone(t, "disabled")
	exit, isExit := errors.AsType[*exec.ExitError](err)
	if !isExit || exit.ExitCode() == 0 {
		t.Fatalf("git clone with the key unavailable = %v, want a non-zero exit", err)
	}
	if !strings.Contains(stderr, "Permission denied (publickey)") {
		t.Errorf("git clone with the key unavailable wrote %q, want it to contain %q", stderr, "Permission denied (publickey)")
	}
	if !r.serve.running() {
		t.Fatal("serve exited while the key was unavailable")
	}

	r.disabled.Store(false)
	r.expectClone(t, "after")
	if !r.serve.running() {
		t.Fatal("serve exited after the key became available again")
	}
	r.expectNoPrivateKey(t)
}
