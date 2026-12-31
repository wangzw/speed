//go:build integration

package sandboxed

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"maps"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/sshtest"
	"github.com/vislake/speed/pkg/sandbox"
)

const (
	signAlias          = "deploy"
	signRepo           = "signed"
	signHelperPath     = sandbox.ScratchDir + "/bin/ssh-agent-deploy"
	signSocket         = sandbox.ScratchDir + "/agent/deploy.sock"
	signKnownHostsPath = sandbox.ScratchDir + "/ssh/known_hosts"
	signRefused        = "Permission denied (publickey)"
)

// signScanScript runs as sh -c with $1 the searched text as printf octal escapes, $2 a control
// marker that is also in the environment as SIGN_SCAN_CONTROL, and $3 the helper program's path. It
// writes the control marker to a file, then prints one line per regular file outside /proc, /sys and
// /dev and per readable /proc/<pid>/environ that holds either text, and one line per readable
// environ of a process running "$3 serve". The searched text is passed escaped so that the command
// record the sandbox keeps does not hold it.
const signScanScript = `needle=$(printf "$1")
control=$2
printf '%s\n' "$control" > "$HOME/scan-control"
find / \( -path /proc -o -path /sys -o -path /dev \) -prune -o -type f -exec grep -lsF -e "$needle" {} + |
	while IFS= read -r f; do echo "file-key $f"; done
find / \( -path /proc -o -path /sys -o -path /dev \) -prune -o -type f -exec grep -lsF -e "$control" {} + |
	while IFS= read -r f; do echo "file-control $f"; done
for e in /proc/[0-9]*/environ; do
	cat "$e" >/dev/null 2>&1 || continue
	if grep -qsF -e "$needle" "$e"; then echo "env-key $e"; fi
	if grep -qsF -e "$control" "$e"; then echo "env-control $e"; fi
	if tr '\0' ' ' < "${e%/environ}/cmdline" 2>/dev/null | grep -qsF -e "$3 serve"; then echo "env-serve $e"; fi
done
`

// signKey returns a fresh ed25519 private key in the OpenSSH format, its public key in SSH wire
// format, and a line of the key's armoured body that encodes private bytes.
func signKey(t *testing.T) (private, public []byte, fragment string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generating an ed25519 key: %v", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatalf("encoding the private key: %v", err)
	}
	private = pem.EncodeToMemory(block)
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("encoding the public key: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(private)), "\n")
	body := lines[1 : len(lines)-1]
	// In an unencrypted ed25519 key the second last body line lies within the private section, past
	// the header and the public key that every key of the type shares in shape.
	fragment = body[len(body)-2]
	if len(fragment) < 32 {
		t.Fatalf("the private key's body line is %d characters long, too short to search for", len(fragment))
	}
	return private, sshPub.Marshal(), fragment
}

// signKnownHosts returns a known_hosts line for the server's host key under both the bare address
// and the [address]:port form.
func signKnownHosts(t *testing.T, s *sshtest.Server) string {
	t.Helper()
	key, err := ssh.ParsePublicKey(s.HostKey)
	if err != nil {
		t.Fatalf("parsing the SSH server's host key: %v", err)
	}
	host, _, err := net.SplitHostPort(s.Addr)
	if err != nil {
		t.Fatalf("splitting the SSH server's address %q: %v", s.Addr, err)
	}
	return knownhosts.Line([]string{s.Addr, host}, key) + "\n"
}

// signOctal returns s as printf octal escapes.
func signOctal(s string) string {
	var b strings.Builder
	for i := range len(s) {
		fmt.Fprintf(&b, `\%03o`, s[i])
	}
	return b.String()
}

// signCommand returns the command's current record.
func signCommand(t *testing.T, ctx context.Context, s sandbox.Sandboxes, commandID string) sandbox.Command {
	t.Helper()
	queryCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	c, err := s.Command(queryCtx, commandID)
	if err != nil {
		t.Fatalf("querying the command %s: %v", commandID, err)
	}
	return c
}

// signExpectServing fails the test unless the serve command is still running.
func signExpectServing(t *testing.T, ctx context.Context, s sandbox.Sandboxes, serveID, when string) {
	t.Helper()
	if c := signCommand(t, ctx, s, serveID); c.State != sandbox.CommandRunning {
		t.Fatalf("serve is %s with reason %q and exit code %d %s, want it running", c.State, c.Reason, c.ExitCode, when)
	}
}

// signWaitSocket waits until the signing socket exists in the sandbox, failing the test when the
// serve command finishes first or the socket has not appeared within a minute, scaled by
// coretest.Scale.
func signWaitSocket(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, serveID string) {
	t.Helper()
	bound := coretest.Scale(time.Minute)
	deadline := time.Now().Add(bound)
	for {
		got := credRun(t, ctx, s, sandboxID, credCommand{Argv: []string{"test", "-S", signSocket}})
		if got.Command.Reason == sandbox.ReasonExited && got.Command.ExitCode == 0 {
			return
		}
		if c := signCommand(t, ctx, s, serveID); c.State == sandbox.CommandFinished {
			stderr := credReadOutput(t, ctx, s, serveID, sandbox.Stderr, time.Minute)
			t.Fatalf("serve finished with reason %q and exit code %d before its socket appeared; standard error: %q",
				c.Reason, c.ExitCode, stderr)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the signing socket %s did not appear within %s", signSocket, bound)
		}
		time.Sleep(credPollInterval)
	}
}

// signExpectNoKey fails the test when a regular file of the sandbox outside /proc, /sys and /dev, or
// the environment of a process in it, holds fragment. The scan proves it reads files and
// environments by finding a control marker in both, and that it read the serve command's
// environment.
func signExpectNoKey(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, fragment string) {
	t.Helper()
	control := "sign-scan-control-" + rand.Text()
	got := credRun(t, ctx, s, sandboxID, credCommand{
		Argv: []string{"sh", "-c", signScanScript, "scan", signOctal(fragment), control, signHelperPath},
		Env:  map[string]string{"SIGN_SCAN_CONTROL": control},
	})
	if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 {
		t.Fatalf("the scan for the private key finished with reason %q and exit code %d; standard error: %q",
			got.Command.Reason, got.Command.ExitCode, got.Stderr)
	}
	found := map[string][]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(got.Stdout), "\n") {
		kind, where, _ := strings.Cut(line, " ")
		found[kind] = append(found[kind], where)
	}
	if files := found["file-key"]; len(files) != 0 {
		t.Errorf("files in the sandbox hold a part of the private key: %q", files)
	}
	if envs := found["env-key"]; len(envs) != 0 {
		t.Errorf("process environments in the sandbox hold a part of the private key: %q", envs)
	}
	controlFile := sandbox.ScratchDir + "/scan-control"
	if files := found["file-control"]; !strings.Contains(strings.Join(files, "\n")+"\n", controlFile+"\n") {
		t.Errorf("the scan did not find its control marker in %s, so its file search proves nothing; it found it in %q", controlFile, files)
	}
	if len(found["env-control"]) == 0 {
		t.Error("the scan did not find its control marker in its own environment, so its environment search proves nothing")
	}
	if len(found["env-serve"]) == 0 {
		t.Errorf("the scan read no environment of a process running %s serve; it reported %q", signHelperPath, got.Stdout)
	}
}

// TestSigningEntryClone checks that git in a sandbox clones over SSH through the helper program's
// signing entry with an ssh-key credential, that no file and no process environment in the sandbox
// holds the private key, that cloning fails while the credential is disabled, and that it succeeds
// again once the credential is enabled, without restarting serve.
func TestSigningEntryClone(t *testing.T) {
	t.Parallel()
	forEachCredEngine(t, func(t *testing.T, e credEngine) {
		bed := newCredBed(t, e)
		reg := bed.open(t)
		ctx := credTenant(t, reg, "acme")
		private, public, fragment := signKey(t)
		created, err := reg.Credentials.Create(ctx, credential.Spec{
			Name: signAlias, Kind: "ssh-key", Fields: map[string][]byte{"private_key": private},
		})
		if err != nil {
			t.Fatalf("registering the ssh-key credential: %v", err)
		}
		server := sshtest.New(t, sshtest.Options{Addr: reg.ListenAddr(), Authorized: [][]byte{public}})
		repoURL := server.InitRepo(t, signRepo)
		sbx := credCreateWithPlan(t, ctx, reg, bed.declaration("signing"), delivery.Plan{
			Use: map[string]credential.Use{signAlias: {Credential: created.ID}},
			Items: []delivery.Item{
				{Helper: &delivery.HelperTarget{
					Path: signHelperPath, Protocol: "ssh-agent", Socket: signSocket,
					Routes: []delivery.Route{{Slots: map[string]string{"key": "${" + signAlias + ".key}"}}},
				}},
				{Env: "SSH_AUTH_SOCK", Value: "${socket(" + signHelperPath + ")}"},
				{File: &delivery.FileTarget{Path: signKnownHostsPath, Mode: 0o644}, Value: signKnownHosts(t, server)},
			},
		})
		credWaitDelivered(t, ctx, reg.Deliveries, sbx.ID, time.Minute, func(i delivery.Item) bool { return i.Helper != nil })
		credWaitDelivered(t, ctx, reg.Deliveries, sbx.ID, time.Minute, func(i delivery.Item) bool { return i.File != nil })
		envs, err := reg.Deliveries.Env(ctx, credEnvOf(sbx.ID))
		if err != nil {
			t.Fatalf("reading the environment variables of the sandbox %s: %v", sbx.ID, err)
		}
		if len(envs.Missing) != 0 || envs.Env["SSH_AUTH_SOCK"] != signSocket {
			t.Fatalf("Env gave SSH_AUTH_SOCK=%q with missing %+v, want %q and none missing",
				envs.Env["SSH_AUTH_SOCK"], envs.Missing, signSocket)
		}

		serve := credStart(t, ctx, reg.Sandboxes, sbx.ID, credCommand{Argv: []string{signHelperPath, "serve"}})
		signWaitSocket(t, ctx, reg.Sandboxes, sbx.ID, serve.ID)
		cloneEnv := map[string]string{
			"GIT_SSH_COMMAND":     "ssh -o UserKnownHostsFile=" + signKnownHostsPath + " -o StrictHostKeyChecking=yes -o BatchMode=yes",
			"GIT_TERMINAL_PROMPT": "0",
		}
		maps.Copy(cloneEnv, envs.Env)
		clone := func(dir string) credResult {
			return credRun(t, ctx, reg.Sandboxes, sbx.ID, credCommand{
				Argv: []string{"git", "clone", "--quiet", repoURL, dir},
				Env:  cloneEnv,
			})
		}
		expectCloned := func(dir, when string) {
			t.Helper()
			got := clone(dir)
			if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 {
				t.Fatalf("git clone %s finished with reason %q and exit code %d, want 0; standard error: %q",
					when, got.Command.Reason, got.Command.ExitCode, got.Stderr)
			}
			head := credRun(t, ctx, reg.Sandboxes, sbx.ID, credCommand{Argv: []string{"git", "-C", dir, "rev-parse", "HEAD"}})
			if want := server.Head(t, signRepo); strings.TrimSpace(head.Stdout) != want {
				t.Fatalf("the clone %s is at %q, want the server's %s; standard error: %q", when, head.Stdout, want, head.Stderr)
			}
		}

		expectCloned("before", "through the signing entry")
		signExpectNoKey(t, ctx, reg.Sandboxes, sbx.ID, fragment)

		if err = reg.Credentials.Disable(ctx, created.ID); err != nil {
			t.Fatalf("disabling the credential: %v", err)
		}
		got := clone("disabled")
		if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode == 0 || !strings.Contains(got.Stderr, signRefused) {
			t.Fatalf("git clone with the credential disabled finished with reason %q and exit code %d, want a non-zero exit "+
				"with %q; standard error: %q", got.Command.Reason, got.Command.ExitCode, signRefused, got.Stderr)
		}
		signExpectServing(t, ctx, reg.Sandboxes, serve.ID, "while the credential is disabled")

		if err = reg.Credentials.Enable(ctx, created.ID); err != nil {
			t.Fatalf("enabling the credential: %v", err)
		}
		expectCloned("after", "after the credential is enabled again")
		signExpectServing(t, ctx, reg.Sandboxes, serve.ID, "after the credential is enabled again")

		cancelCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
		defer cancel()
		if err = reg.Sandboxes.Cancel(cancelCtx, serve.ID); err != nil {
			t.Fatalf("cancelling serve: %v", err)
		}
		if c := credWaitCommand(t, ctx, reg.Sandboxes, serve.ID, time.Minute); c.Reason != sandbox.ReasonCancelled {
			t.Errorf("serve finished with reason %q and exit code %d, want %q", c.Reason, c.ExitCode, sandbox.ReasonCancelled)
		}
	})
}
