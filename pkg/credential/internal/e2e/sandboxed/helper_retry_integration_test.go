//go:build integration

package sandboxed

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit/journal"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/gittest"
	credsandbox "github.com/vislake/speed/pkg/credential/sandbox"
	"github.com/vislake/speed/pkg/sandbox"
	sandboxmanager "github.com/vislake/speed/pkg/sandbox/manager"
)

const (
	retryAlias      = "repo"
	retryField      = "access_token"
	retryHelperPath = sandbox.ScratchDir + "/bin/git-credential-speed"
	retryGitConfig  = sandbox.ScratchDir + "/git/config"
	retryAnswered   = "credential.delivery.helper.answered"
	// retryCallConnect is how long the sandbox's call program waits for its socket, a constant of
	// the supervisor.
	retryCallConnect = 10 * time.Second
	retryUnreachable = "cannot reach the platform"
)

// retryStatic registers a static credential with a fresh access_token and returns it and the value.
func retryStatic(t *testing.T, ctx context.Context, r *credRegistry, name string) (credential.Credential, string) {
	t.Helper()
	token := name + "-" + rand.Text()
	created, err := r.Credentials.Create(ctx, credential.Spec{
		Name: name, Kind: "static", Fields: map[string][]byte{retryField: []byte(token)},
	})
	if err != nil {
		t.Fatalf("registering the static credential %s: %v", name, err)
	}
	return created, token
}

// retryPlan returns a plan with a git-credential helper item whose one route gives the credential
// for host, and a git configuration file that makes git ask that helper for every host.
func retryPlan(credentialID, host string) delivery.Plan {
	return delivery.Plan{
		Use: map[string]credential.Use{retryAlias: {Credential: credentialID}},
		Items: []delivery.Item{
			{Helper: &delivery.HelperTarget{Path: retryHelperPath, Protocol: "git-credential", Routes: []delivery.Route{
				{Host: host, Slots: map[string]string{
					"username": "journey", "password": "${" + retryAlias + "." + retryField + "}",
				}},
			}}},
			{File: &delivery.FileTarget{Path: retryGitConfig, Mode: 0o644}, Value: "[credential]\n\thelper = " + retryHelperPath + "\n"},
		},
	}
}

// retryGitEnv is git's environment: the plan's configuration file and no other, and no prompt.
func retryGitEnv() map[string]string {
	return map[string]string{
		"GIT_CONFIG_GLOBAL":   retryGitConfig,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_TERMINAL_PROMPT": "0",
	}
}

// retryHost returns host:port of a git service's URL, as git sends it to a credential helper.
func retryHost(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parsing the git service's address %q: %v", raw, err)
	}
	return u.Host
}

// retryWaitPlaced waits until the helper item and the git configuration file are delivered.
func retryWaitPlaced(t *testing.T, ctx context.Context, r *credRegistry, sandboxID string) {
	t.Helper()
	credWaitDelivered(t, ctx, r.Deliveries, sandboxID, time.Minute, func(i delivery.Item) bool { return i.Helper != nil })
	credWaitDelivered(t, ctx, r.Deliveries, sandboxID, time.Minute, func(i delivery.Item) bool { return i.File != nil })
}

// retryFetch runs the helper program as git does to fetch host's credential, after sleeping wait.
func retryFetch(host string, wait time.Duration) credCommand {
	return credCommand{
		Argv:  []string{"sh", "-c", "sleep " + strconv.Itoa(int(wait/time.Second)) + "; exec " + retryHelperPath + " get"},
		Stdin: true,
		Input: []byte("protocol=http\nhost=" + host + "\n\n"),
	}
}

// retryAnswerRows waits until the sandbox has at least want rows of the helper's answers, or a
// minute has passed, scaled by coretest.Scale, and returns the rows it has then.
func retryAnswerRows(t *testing.T, ctx context.Context, r *credRegistry, sandboxID string, want int) []journal.Row {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(time.Minute))
	for {
		rows := credAuditRows(t, ctx, r.Journal, retryAnswered, credsandbox.Kind+":"+sandboxID)
		if len(rows) >= want || time.Now().After(deadline) {
			return rows
		}
		time.Sleep(credPollInterval)
	}
}

// TestHelperAnswersAreAudited checks that each credential fetch git makes through a helper program
// in a sandbox leaves one audit row naming the sandbox and the host: a row with the alias for the
// host the plan routes, a no-credential row without an alias for a host it does not, and neither
// with the value.
func TestHelperAnswersAreAudited(t *testing.T) {
	t.Parallel()
	forEachCredEngine(t, func(t *testing.T, e credEngine) {
		bed := newCredBed(t, e)
		reg := bed.open(t)
		ctx := credTenant(t, reg, "acme")
		created, token := retryStatic(t, ctx, reg, "audited")
		declared := gittest.New(t, gittest.Options{Addr: reg.ListenAddr(), Check: func(_, password string) bool { return password == token }})
		undeclared := gittest.New(t, gittest.Options{Addr: reg.ListenAddr(), Check: func(string, string) bool { return false }})
		declaredURL := declared.InitRepo(t, "declared")
		undeclaredURL := undeclared.InitRepo(t, "undeclared")
		declaredHost, undeclaredHost := retryHost(t, declared.URL), retryHost(t, undeclared.URL)
		sbx := credCreateWithPlan(t, ctx, reg, bed.declaration("audited"), retryPlan(created.ID, declaredHost))
		retryWaitPlaced(t, ctx, reg, sbx.ID)

		got := credRun(t, ctx, reg.Sandboxes, sbx.ID, credCommand{Argv: []string{"git", "ls-remote", declaredURL}, Env: retryGitEnv()})
		if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 {
			t.Fatalf("git ls-remote of the declared host finished with reason %q and exit code %d, want 0; standard error: %q",
				got.Command.Reason, got.Command.ExitCode, got.Stderr)
		}
		if head := declared.Head(t, "declared"); !strings.Contains(got.Stdout, head) {
			t.Fatalf("git ls-remote of the declared host printed %q, want the commit %s", got.Stdout, head)
		}
		got = credRun(t, ctx, reg.Sandboxes, sbx.ID, credCommand{Argv: []string{"git", "ls-remote", undeclaredURL}, Env: retryGitEnv()})
		if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode == 0 || !strings.Contains(got.Stderr, "terminal prompts disabled") {
			t.Fatalf("git ls-remote of the undeclared host finished with reason %q and exit code %d, want a non-zero exit "+
				"for want of a credential; standard error: %q", got.Command.Reason, got.Command.ExitCode, got.Stderr)
		}

		rows := retryAnswerRows(t, ctx, reg, sbx.ID, 2)
		for i, row := range rows {
			if strings.Contains(fmt.Sprintf("%+v", row), token) {
				t.Fatalf("audit row %d of %d of the helper's answers holds the credential's value", i, len(rows))
			}
		}
		byHost := map[string][]journal.Row{}
		for _, row := range rows {
			byHost[row.Detail["host"]] = append(byHost[row.Detail["host"]], row)
		}
		if len(rows) != 2 || len(byHost[declaredHost]) != 1 || len(byHost[undeclaredHost]) != 1 {
			t.Fatalf("the helper's answers left %d audit rows, want one for %s and one for %s: %+v", len(rows), declaredHost, undeclaredHost, rows)
		}
		for host, want := range map[string]struct{ outcome, aliases string }{
			declaredHost:   {outcome: "success", aliases: retryAlias},
			undeclaredHost: {outcome: "no-credential"},
		} {
			row := byHost[host][0]
			aliases, hasAliases := row.Detail["aliases"]
			if row.Outcome != want.outcome || aliases != want.aliases || hasAliases != (want.aliases != "") ||
				row.Detail["path"] != retryHelperPath || row.Detail["protocol"] != "git-credential" {
				t.Errorf("the audit row for %s is %+v, want outcome %q, aliases %q, path %s and protocol git-credential",
					host, row, want.outcome, want.aliases, retryHelperPath)
			}
		}
	})
}

// TestHelperRetriesAcrossRestart checks that git in a sandbox that asks the helper program for a
// credential while the business process is down gets it once a new process is up, when the outage
// and the channel's handover together are shorter than helper-retry.
func TestHelperRetriesAcrossRestart(t *testing.T) {
	t.Parallel()
	helperRetry := min(coretest.Scale(2*time.Minute), 30*time.Minute)
	lease, ok := credSettingFloor[sandboxmanager.ModuleName+".lease-duration"].(time.Duration)
	if !ok {
		t.Fatalf("the bed's sandbox lease-duration is %T, want a time.Duration", credSettingFloor[sandboxmanager.ModuleName+".lease-duration"])
	}
	// A new process takes the channel over at worst once the old holder's lease has run out and its
	// next reconcile round has come.
	handover := lease + credReconcileInterval
	// git starts wait after the command, which must come once Close has returned.
	wait, outage := coretest.Scale(5*time.Second).Round(time.Second), coretest.Scale(20*time.Second)
	if outage+handover >= helperRetry {
		t.Fatalf("an outage of %s plus a handover of %s does not fit in helper-retry %s", outage, handover, helperRetry)
	}
	forEachCredEngine(t, func(t *testing.T, e credEngine) {
		bed := newCredBed(t, e)
		bed.Settings[delivery.ModuleName+".helper-retry"] = helperRetry
		first := bed.open(t)
		firstCtx := credTenant(t, first, "acme")
		created, token := retryStatic(t, firstCtx, first, "restart")
		server := gittest.New(t, gittest.Options{Addr: first.ListenAddr(), Check: func(_, password string) bool { return password == token }})
		repoURL := server.InitRepo(t, "restart")
		sbx := credCreateWithPlan(t, firstCtx, first, bed.declaration("restart"), retryPlan(created.ID, retryHost(t, server.URL)))
		retryWaitPlaced(t, firstCtx, first, sbx.ID)

		cmd := credStart(t, firstCtx, first.Sandboxes, sbx.ID, credCommand{
			Argv: []string{"sh", "-c", "sleep " + strconv.Itoa(int(wait/time.Second)) + "; date +%s >&2; exec git ls-remote " + repoURL},
			Env:  retryGitEnv(),
		})
		first.Close(t)
		closed := time.Now()
		time.Sleep(outage)
		reopened := time.Now()
		second := bed.open(t)
		ctx := credTenant(t, second, "acme")

		got := credFinish(t, ctx, second.Sandboxes, cmd.ID, helperRetry+2*time.Minute)
		if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 {
			t.Fatalf("git ls-remote across the restart finished with reason %q and exit code %d, want 0; standard error: %q",
				got.Command.Reason, got.Command.ExitCode, got.Stderr)
		}
		if head := server.Head(t, "restart"); !strings.Contains(got.Stdout, head) {
			t.Fatalf("git ls-remote across the restart printed %q, want the commit %s", got.Stdout, head)
		}
		line, _, _ := strings.Cut(got.Stderr, "\n")
		started, err := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
		if err != nil {
			t.Fatalf("the command's first line of standard error %q is not the time git started: %v", line, err)
		}
		if started < closed.Unix() || started > reopened.Unix() {
			t.Fatalf("git started at %s, outside the outage from %s to %s, so it did not fetch while the process was down",
				time.Unix(started, 0).UTC(), closed.UTC().Truncate(time.Second), reopened.UTC())
		}
	})
}

// TestHelperGivesUpWithExit75 checks that the helper program in a sandbox, asked for a credential
// while the business process stays down longer than helper-retry, ends with exit code 75 and says
// on its standard error that it cannot reach the platform, and that a fetch for a host the plan
// does not route, once a process is up, exits zero without output instead.
func TestHelperGivesUpWithExit75(t *testing.T) {
	t.Parallel()
	const helperRetry = 5 * time.Second
	// The helper starts wait after the command, once Close has returned, and stops at the first failed
	// attempt past helper-retry; an attempt lasts up to the call program's connect limit.
	wait := coretest.Scale(2 * time.Second).Round(time.Second)
	outage := wait + helperRetry + retryCallConnect + coretest.Scale(20*time.Second)
	const declaredHost, undeclaredHost = "declared.example", "undeclared.example"
	forEachCredEngine(t, func(t *testing.T, e credEngine) {
		bed := newCredBed(t, e)
		bed.Settings[delivery.ModuleName+".helper-retry"] = helperRetry
		first := bed.open(t)
		firstCtx := credTenant(t, first, "acme")
		created, _ := retryStatic(t, firstCtx, first, "unreachable")
		sbx := credCreateWithPlan(t, firstCtx, first, bed.declaration("unreachable"), retryPlan(created.ID, declaredHost))
		retryWaitPlaced(t, firstCtx, first, sbx.ID)

		cmd := credStart(t, firstCtx, first.Sandboxes, sbx.ID, retryFetch(declaredHost, wait))
		first.Close(t)
		time.Sleep(outage)
		second := bed.open(t)
		ctx := credTenant(t, second, "acme")

		got := credFinish(t, ctx, second.Sandboxes, cmd.ID, time.Minute)
		if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 75 {
			t.Fatalf("the helper program finished with reason %q and exit code %d, want %q and 75; standard error: %q",
				got.Command.Reason, got.Command.ExitCode, sandbox.ReasonExited, got.Stderr)
		}
		if got.Stdout != "" || !strings.Contains(got.Stderr, retryUnreachable) {
			t.Errorf("the helper program that gave up wrote %d bytes to its standard output and %q to its standard error, "+
				"want none and a line saying it %s", len(got.Stdout), got.Stderr, retryUnreachable)
		}

		// Until the new process holds the sandbox's channel the fetch also gives up with 75.
		bound := coretest.Scale(time.Minute)
		deadline := time.Now().Add(bound)
		for {
			got = credRun(t, ctx, second.Sandboxes, sbx.ID, retryFetch(undeclaredHost, 0))
			if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 75 || time.Now().After(deadline) {
				break
			}
			time.Sleep(credPollInterval)
		}
		if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 || got.Stdout != "" || got.Stderr != "" {
			t.Errorf("the fetch for an undeclared host finished with reason %q and exit code %d, %d bytes of standard output "+
				"and standard error %q, want exit code 0 and no output", got.Command.Reason, got.Command.ExitCode, len(got.Stdout), got.Stderr)
		}
	})
}
