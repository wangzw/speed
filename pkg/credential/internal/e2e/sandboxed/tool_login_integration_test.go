//go:build integration

package sandboxed

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	credmanager "github.com/vislake/speed/pkg/credential/manager"
	credsandbox "github.com/vislake/speed/pkg/credential/sandbox"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/sandbox"
)

const (
	toolTenant    = "acme"
	toolOwner     = "member-a"
	toolOther     = "member-b"
	toolAccount   = "member-a@faketool.test"
	toolAlias     = "tool"
	toolTarget    = "/tool"
	toolTokenTTL  = 30 * time.Second
	toolKindIdle  = 45 * time.Second
	toolIdleAfter = 150 * time.Second
	// toolHandOver is the time declared for creating a sandbox once the token has expired; with the
	// token's lifetime it stays short of toolIdleAfter, when an idle refresh could come first.
	toolHandOver = 60 * time.Second
	// toolExpiryNotice covers every fixed deadline the cases set.
	toolExpiryNotice = time.Hour
	toolDeadlineIn   = 45 * time.Second
	toolClockSlack   = time.Second
	toolRefreshed    = "credential.manager.directory.refreshed"
)

// toolOpen prepares a bed with the faketool kind, the members toolOwner and toolOther and the expiry
// notice, opens a registry on it and returns a context of toolTenant.
func toolOpen(t *testing.T, e credEngine) (*credBed, *credRegistry, context.Context) {
	t.Helper()
	bed := newCredBed(t, e)
	bed.Kinds = append(bed.Kinds, newFaketoolKind(toolTokenTTL, toolKindIdle))
	bed.KindConfig[faketoolKindName]["idle-after"] = toolIdleAfter.String()
	bed.Settings[credmanager.ModuleName+".expiry-notice"] = toolExpiryNotice
	for _, member := range []string{toolOwner, toolOther} {
		m := authn.Membership{Account: authn.AccountID(member), Tenant: toolTenant, Active: true}
		if err := bed.Roster.Put(t.Context(), m); err != nil {
			t.Fatalf("recording the membership of %s: %v", member, err)
		}
	}
	reg := bed.open(t)
	return bed, reg, credTenant(t, reg, toolTenant)
}

// toolRegister registers an empty faketool login owned by toolOwner.
func toolRegister(t *testing.T, ctx context.Context, reg *credRegistry, name string) credential.Credential {
	t.Helper()
	c, err := reg.Credentials.Create(ctx, credential.Spec{
		Name: name, CreatedBy: toolOwner, Owner: credential.Owner{User: toolOwner}, Kind: faketoolKindName,
	})
	if err != nil {
		t.Fatalf("registering the faketool login %s: %v", name, err)
	}
	return c
}

// toolPlan places the faketool login id at toolTarget on behalf of onBehalfOf.
func toolPlan(bed *credBed, onBehalfOf, id string) delivery.Plan {
	return delivery.Plan{
		OnBehalfOf: onBehalfOf,
		User:       bed.PlanUser(),
		Use:        map[string]credential.Use{toolAlias: {Credential: id}},
		Dirs:       []delivery.DirMount{{Alias: toolAlias, Target: toolTarget}},
	}
}

// toolSandbox creates a sandbox with the login id placed for toolOwner and waits until it is placed.
func toolSandbox(t *testing.T, ctx context.Context, bed *credBed, reg *credRegistry, key, id string) sandbox.Sandbox {
	t.Helper()
	sbx := credCreateWithPlan(t, ctx, reg, bed.declaration(key), toolPlan(bed, toolOwner, id))
	bound := coretest.Scale(time.Minute)
	deadline := time.Now().Add(bound)
	for {
		statusCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
		status, err := reg.Deliveries.Status(statusCtx, credEnvOf(sbx.ID))
		cancel()
		if err != nil {
			t.Fatalf("reading the plan status of the sandbox %s: %v", sbx.ID, err)
		}
		if len(status.Dirs) == 1 && status.Dirs[0].Placed {
			return sbx
		}
		if time.Now().After(deadline) {
			t.Fatalf("the login is not placed in the sandbox %s after %s: %+v", sbx.ID, bound, status.Dirs)
		}
		time.Sleep(credPollInterval)
	}
}

func toolEnv() map[string]string {
	return map[string]string{"FAKETOOL_CONFIG": toolTarget, "FAKETOOL_TOKEN_TTL": toolTokenTTL.String()}
}

// toolRun runs the fake tool with args in the sandbox.
func toolRun(t *testing.T, ctx context.Context, reg *credRegistry, sandboxID string, args ...string) credResult {
	t.Helper()
	return credRun(t, ctx, reg.Sandboxes, sandboxID, credCommand{Argv: append([]string{faketoolPath}, args...), Env: toolEnv()})
}

// toolUse runs faketool use in the sandbox and fails the test, naming step, unless it succeeds.
func toolUse(t *testing.T, ctx context.Context, reg *credRegistry, sandboxID, step string) credResult {
	t.Helper()
	got := toolRun(t, ctx, reg, sandboxID, "use")
	if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 {
		t.Fatalf("%s: faketool use in the sandbox %s finished with reason %q and exit code %d, want 0; standard error: %q",
			step, sandboxID, got.Command.Reason, got.Command.ExitCode, got.Stderr)
	}
	return got
}

// toolUseFails runs faketool use in the sandbox and fails the test, naming step, unless it exits with
// code.
func toolUseFails(t *testing.T, ctx context.Context, reg *credRegistry, sandboxID, step string, code int) {
	t.Helper()
	got := toolRun(t, ctx, reg, sandboxID, "use")
	if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != code {
		t.Errorf("%s: faketool use in the sandbox %s finished with reason %q and exit code %d, want %d; standard error: %q",
			step, sandboxID, got.Command.Reason, got.Command.ExitCode, code, got.Stderr)
	}
}

// toolLogin runs faketool login with args in a pseudo-terminal of the sandbox and types account at
// its prompt; it fails the test, naming step, unless the tool logs in.
func toolLogin(t *testing.T, ctx context.Context, reg *credRegistry, sandboxID, account, step string, args ...string) {
	t.Helper()
	cmd := credStart(t, ctx, reg.Sandboxes, sandboxID, credCommand{
		Argv: append([]string{faketoolPath, "login"}, args...), Env: toolEnv(), TTY: true,
	})
	writeCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	// A pseudo-terminal's input cannot be closed, so it is left open.
	if _, err := reg.Sandboxes.WriteInput(writeCtx, cmd.ID, strings.NewReader(account+"\n"), false); err != nil {
		t.Fatalf("%s: typing the account into faketool login: %v", step, err)
	}
	got := credFinish(t, ctx, reg.Sandboxes, cmd.ID, 2*time.Minute)
	if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 || !strings.Contains(got.Stdout, "logged in as "+account) {
		t.Fatalf("%s: faketool login in the sandbox %s finished with reason %q and exit code %d; terminal: %q",
			step, sandboxID, got.Command.Reason, got.Command.ExitCode, got.Stdout)
	}
}

func toolGet(t *testing.T, ctx context.Context, reg *credRegistry, id string) credential.Credential {
	t.Helper()
	getCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	c, err := reg.Credentials.Get(getCtx, id)
	if err != nil {
		t.Fatalf("reading the credential %s: %v", id, err)
	}
	return c
}

// toolWaitCredential polls the credential until ok accepts it and returns it; it fails the test,
// naming step and what was waited for, when that has not happened within the bound, scaled.
func toolWaitCredential(t *testing.T, ctx context.Context, reg *credRegistry, id, step string, within time.Duration,
	what string, ok func(credential.Credential) bool,
) credential.Credential {
	t.Helper()
	bound := coretest.Scale(within)
	deadline := time.Now().Add(bound)
	for {
		c := toolGet(t, ctx, reg, id)
		if ok(c) {
			return c
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: the credential is not %s after %s: state %s, account %q, version %d, expires at %v",
				step, what, bound, c.State, c.Account, c.Version, c.ExpiresAt)
		}
		time.Sleep(credPollInterval)
	}
}

// toolReadLogin reads the login file of the credential id from the bed's directory root.
func toolReadLogin(t *testing.T, bed *credBed, id string) faketoolLogin {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(bed.Root, toolTenant, id, faketoolLoginFile))
	if err != nil {
		t.Fatalf("reading the saved login file of %s: %v", id, err)
	}
	var l faketoolLogin
	if err = json.Unmarshal(data, &l); err != nil {
		t.Fatalf("decoding the saved login file of %s: %v", id, err)
	}
	return l
}

// toolSleepUntil returns once at has passed on the host's clock, which the sandboxes share.
func toolSleepUntil(at time.Time) {
	time.Sleep(time.Until(at) + toolClockSlack)
}

// toolRefreshRows counts the audit rows of the module's refreshes of the credential id.
func toolRefreshRows(t *testing.T, ctx context.Context, reg *credRegistry, id string) int {
	t.Helper()
	n := 0
	for _, row := range credAuditRows(t, ctx, reg.Journal, toolRefreshed, "") {
		if row.Detail["credential_id"] == id {
			n++
		}
	}
	return n
}

// toolSuspend suspends each sandbox and fails the test unless it is suspended.
func toolSuspend(t *testing.T, ctx context.Context, reg *credRegistry, ids ...string) {
	t.Helper()
	for _, id := range ids {
		callCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Minute))
		err := reg.Sandboxes.Suspend(callCtx, id, sandbox.SuspendOptions{})
		cancel()
		if err != nil {
			t.Fatalf("suspending the sandbox %s: %v", id, err)
		}
		if got := credGet(t, ctx, reg.Sandboxes, id); got.State != sandbox.StateSuspended {
			t.Fatalf("the sandbox %s is %s after Suspend, want %s", id, got.State, sandbox.StateSuspended)
		}
	}
}

// toolResume resumes the sandbox and fails the test unless it is running.
func toolResume(t *testing.T, ctx context.Context, reg *credRegistry, id string) {
	t.Helper()
	callCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Minute))
	defer cancel()
	if err := reg.Sandboxes.Resume(callCtx, id); err != nil {
		t.Fatalf("resuming the sandbox %s: %v", id, err)
	}
	if got := credGet(t, ctx, reg.Sandboxes, id); got.State != sandbox.StateRunning {
		t.Fatalf("the sandbox %s is %s after Resume, want %s", id, got.State, sandbox.StateRunning)
	}
}

// toolEventOf accepts an event whose payload names the credential id.
func toolEventOf(id string) func(event.Event) bool {
	return func(evt event.Event) bool {
		var p struct {
			CredentialID string `json:"credential_id"`
		}
		return event.DecodePayload(evt.Payload, &p) == nil && p.CredentialID == id
	}
}

// toolInvalidatedFor waits for id's invalidation event and checks that its reason is reason.
func toolInvalidatedFor(t *testing.T, bed *credBed, id, step, reason string) {
	t.Helper()
	evt := bed.Events.WaitFor(t, credential.EventCredentialInvalidated, time.Minute, toolEventOf(id))
	var p credential.CredentialInvalidated
	if err := event.DecodePayload(evt.Payload, &p); err != nil || p.Reason != reason {
		t.Errorf("%s: the invalidation event says %q (decoding error %v), want %q", step, p.Reason, err, reason)
	}
}

func toolValid(account string) func(credential.Credential) bool {
	return func(c credential.Credential) bool { return c.State == credential.StateValid && c.Account == account }
}

// TestSharedToolLogin checks the shared tool login journey: a login made once in one sandbox serves
// every sandbox it is placed in, a refresh in one is seen by the others and by the saved copy, an
// idle login is refreshed while its sandboxes are suspended, a new sandbox gets a login refreshed
// before it is handed over, and logging out and in again invalidates and restores it everywhere.
func TestSharedToolLogin(t *testing.T) {
	t.Parallel()
	forEachCredEngine(t, func(t *testing.T, e credEngine) {
		bed, reg, ctx := toolOpen(t, e)

		cred := toolRegister(t, ctx, reg, "shared-login")
		if got := toolGet(t, ctx, reg, cred.ID); got.State != credential.StateEmpty {
			t.Fatalf("step 1: the registered login is %s, want %s", got.State, credential.StateEmpty)
		}

		one := toolSandbox(t, ctx, bed, reg, "one", cred.ID)
		toolLogin(t, ctx, reg, one.ID, toolAccount, "step 2")
		toolWaitCredential(t, ctx, reg, cred.ID, "step 3", time.Minute, "valid with the account", toolValid(toolAccount))

		two := toolSandbox(t, ctx, bed, reg, "two", cred.ID)
		three := toolSandbox(t, ctx, bed, reg, "three", cred.ID)
		toolUse(t, ctx, reg, two.ID, "step 4")
		toolUse(t, ctx, reg, three.ID, "step 4")

		before := toolReadLogin(t, bed, cred.ID)
		version := toolGet(t, ctx, reg, cred.ID).Version
		toolSleepUntil(before.ExpiresAt)
		if got := toolUse(t, ctx, reg, one.ID, "step 5"); !strings.Contains(got.Stdout, "refreshed") {
			t.Errorf("step 5: faketool use in sandbox one did not refresh the expired token; output: %q", got.Stdout)
		}
		for _, sbx := range []sandbox.Sandbox{two, three} {
			if got := toolUse(t, ctx, reg, sbx.ID, "step 5"); strings.Contains(got.Stdout, "refreshed") {
				t.Errorf("step 5: faketool use in the sandbox %s refreshed again instead of using sandbox one's refresh", sbx.ID)
			}
		}
		after := toolReadLogin(t, bed, cred.ID)
		if after.AccessToken == before.AccessToken || !after.ExpiresAt.After(before.ExpiresAt) {
			t.Errorf("step 5: the saved login file still holds the expired token (expiry %v, was %v)", after.ExpiresAt, before.ExpiresAt)
		}
		toolWaitCredential(t, ctx, reg, cred.ID, "step 5", time.Minute, "recorded at a later version",
			func(c credential.Credential) bool { return c.State == credential.StateValid && c.Version > version })

		rows := toolRefreshRows(t, ctx, reg, cred.ID)
		toolSuspend(t, ctx, reg, one.ID, two.ID, three.ID)
		bound := coretest.Scale(toolIdleAfter + 3*time.Minute)
		for waitUntil := time.Now().Add(bound); toolRefreshRows(t, ctx, reg, cred.ID) <= rows; time.Sleep(time.Second) {
			if time.Now().After(waitUntil) {
				t.Fatalf("step 6: the idle login was not refreshed within %s of suspending its sandboxes", bound)
			}
		}
		idle := toolReadLogin(t, bed, cred.ID)
		if idle.Refreshes <= after.Refreshes {
			t.Errorf("step 6: the login file records %d refreshes after the idle refresh, was %d", idle.Refreshes, after.Refreshes)
		}
		toolResume(t, ctx, reg, one.ID)
		toolUse(t, ctx, reg, one.ID, "step 6")
		// The use refreshes the token itself when the idle refresh's token has expired by then.
		current := toolReadLogin(t, bed, cred.ID)

		window := coretest.DeclaredAgainst(t, toolTokenTTL, toolHandOver, toolIdleAfter)
		issued := current.ExpiresAt.Add(-toolTokenTTL)
		rows = toolRefreshRows(t, ctx, reg, cred.ID)
		toolSleepUntil(current.ExpiresAt)
		four := toolSandbox(t, ctx, bed, reg, "four", cred.ID)
		if elapsed := time.Since(issued); elapsed >= window {
			t.Fatalf("step 7: sandbox four was handed the login %s after the last refresh, not within %s, so an idle refresh may have come first", elapsed, window)
		}
		if n := toolRefreshRows(t, ctx, reg, cred.ID); n <= rows {
			t.Errorf("step 7: no refresh was recorded while sandbox four was prepared with an expired token")
		}
		if handed := toolReadLogin(t, bed, cred.ID); !handed.ExpiresAt.After(current.ExpiresAt) {
			t.Errorf("step 7: sandbox four was handed the login expiring at %v, not one refreshed after it expired at %v", handed.ExpiresAt, current.ExpiresAt)
		}
		toolUse(t, ctx, reg, four.ID, "step 7")

		toolResume(t, ctx, reg, two.ID)
		bed.ExpectLog(credInvalidatedLog(cred.ID, "logged-out",
			"step 8 logs the tool out, so the inspection finds no login where the credential was valid; written by "+
				"inspectCredential in manager/inspect.go; design-credential.md: directory credentials, watch and snapshot, "+
				"and the log row for a credential that becomes invalid"))
		if got := toolRun(t, ctx, reg, one.ID, "logout"); got.Command.ExitCode != 0 {
			t.Fatalf("step 8: faketool logout exited with %d; standard error: %q", got.Command.ExitCode, got.Stderr)
		}
		toolWaitCredential(t, ctx, reg, cred.ID, "step 8", time.Minute, "invalid",
			func(c credential.Credential) bool { return c.State == credential.StateInvalid })
		toolInvalidatedFor(t, bed, cred.ID, "step 8", "logged-out")
		toolUseFails(t, ctx, reg, two.ID, "step 8", faketoolExitLoggedOut)

		toolLogin(t, ctx, reg, one.ID, toolAccount, "step 9")
		toolWaitCredential(t, ctx, reg, cred.ID, "step 9", time.Minute, "valid again", toolValid(toolAccount))
		toolUse(t, ctx, reg, two.ID, "step 9")
	})
}

// TestSharedToolLoginAlternatives checks the journey's alternative paths: another member's sandbox is
// refused the login, a deleted login directory is rebuilt for a new sandbox, a login under another
// account changes the credential's account, and a login with a fixed deadline is announced once and
// then expires until the member logs in again.
func TestSharedToolLoginAlternatives(t *testing.T) {
	t.Parallel()
	forEachCredEngine(t, func(t *testing.T, e credEngine) {
		bed, reg, ctx := toolOpen(t, e)

		t.Run("unpermitted-member", func(t *testing.T) {
			cred := toolRegister(t, ctx, reg, "unpermitted")
			one := toolSandbox(t, ctx, bed, reg, "unpermitted-one", cred.ID)
			toolLogin(t, ctx, reg, one.ID, toolAccount, "alternative 1")
			toolWaitCredential(t, ctx, reg, cred.ID, "alternative 1", time.Minute, "valid", toolValid(toolAccount))
			callCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Minute))
			defer cancel()
			if _, err := reg.Deliveries.Prepare(callCtx, credsandbox.Kind, toolPlan(bed, toolOther, cred.ID)); !errors.Is(err, credential.ErrNotPermitted) {
				t.Errorf("alternative 1: preparing another member's sandbox with the login answered %v, want %v", err, credential.ErrNotPermitted)
			}
		})

		t.Run("directory-rebuilt", func(t *testing.T) {
			cred := toolRegister(t, ctx, reg, "rebuilt")
			one := toolSandbox(t, ctx, bed, reg, "rebuilt-one", cred.ID)
			toolLogin(t, ctx, reg, one.ID, toolAccount, "alternative 2")
			toolWaitCredential(t, ctx, reg, cred.ID, "alternative 2", time.Minute, "valid", toolValid(toolAccount))
			dir := filepath.Join(bed.Root, toolTenant, cred.ID)
			if err := os.RemoveAll(dir); err != nil {
				t.Fatalf("alternative 2: removing the saved login directory: %v", err)
			}
			four := toolSandbox(t, ctx, bed, reg, "rebuilt-four", cred.ID)
			toolUse(t, ctx, reg, four.ID, "alternative 2")
			if _, err := os.Stat(filepath.Join(dir, faketoolLoginFile)); err != nil {
				t.Errorf("alternative 2: the saved login file is not back on the host: %v", err)
			}
		})

		t.Run("account-changed", func(t *testing.T) {
			const second = "member-a-second@faketool.test"
			cred := toolRegister(t, ctx, reg, "account-changed")
			one := toolSandbox(t, ctx, bed, reg, "account-one", cred.ID)
			toolLogin(t, ctx, reg, one.ID, toolAccount, "alternative 3")
			toolWaitCredential(t, ctx, reg, cred.ID, "alternative 3", time.Minute, "valid", toolValid(toolAccount))
			bed.ExpectLog(credLogExpectation{
				Level:  slog.LevelWarn,
				Module: credmanager.ModuleName,
				Msg:    credmanager.ModuleName + ": the account of a directory credential changed",
				Attrs:  map[string]string{"credential_id": cred.ID},
				Why: "alternative 3 logs in again under a second account, so the inspection finds another account; written by " +
					"inspectCredential in manager/inspect.go; design-credential.md: directory credentials, watch and snapshot, " +
					"and the log row for a changed account in a directory",
			})
			toolLogin(t, ctx, reg, one.ID, second, "alternative 3")
			toolWaitCredential(t, ctx, reg, cred.ID, "alternative 3", time.Minute, "valid with the second account", toolValid(second))
			bed.Events.WaitFor(t, credential.EventAccountChanged, time.Minute, toolEventOf(cred.ID))
		})

		t.Run("deadline-expired", func(t *testing.T) {
			cred := toolRegister(t, ctx, reg, "deadline")
			one := toolSandbox(t, ctx, bed, reg, "deadline-one", cred.ID)
			two := toolSandbox(t, ctx, bed, reg, "deadline-two", cred.ID)
			deadline := time.Now().Add(toolDeadlineIn).UTC().Truncate(time.Second)
			bed.ExpectLog(credInvalidatedLog(cred.ID, "expired",
				"alternative 4 logs in with a deadline and waits past it, so the renewal round's expiry check invalidates the "+
					"credential; written by renewInvalidate in manager/renew_commit.go, called by renewRoundExpire in manager/round.go; "+
					"design-credential.md: credential lifecycle, expiry, and the log row for a credential that becomes invalid"))
			toolLogin(t, ctx, reg, one.ID, toolAccount, "alternative 4", "-deadline", deadline.Format(time.RFC3339))
			toolWaitCredential(t, ctx, reg, cred.ID, "alternative 4", time.Minute, "valid with the deadline",
				func(c credential.Credential) bool {
					return toolValid(toolAccount)(c) && c.ExpiresAt != nil && c.ExpiresAt.Equal(deadline)
				})
			expiring := bed.Events.WaitFor(t, credential.EventCredentialExpiring, toolDeadlineIn, toolEventOf(cred.ID))
			var notice credential.CredentialExpiring
			if err := event.DecodePayload(expiring.Payload, &notice); err != nil || !notice.Deadline.Equal(deadline) {
				t.Errorf("alternative 4: the expiring event names the deadline %v (decoding error %v), want %v", notice.Deadline, err, deadline)
			}
			toolWaitCredential(t, ctx, reg, cred.ID, "alternative 4", toolDeadlineIn+time.Minute, "invalid past the deadline",
				func(c credential.Credential) bool { return c.State == credential.StateInvalid })
			toolInvalidatedFor(t, bed, cred.ID, "alternative 4", "expired")
			toolUseFails(t, ctx, reg, one.ID, "alternative 4", faketoolExitPastLogin)
			toolUseFails(t, ctx, reg, two.ID, "alternative 4", faketoolExitPastLogin)
			n := 0
			for _, evt := range bed.Events.OfType(credential.EventCredentialExpiring) {
				if toolEventOf(cred.ID)(evt) {
					n++
				}
			}
			if n != 1 {
				t.Errorf("alternative 4: %d expiring events name the login, want one", n)
			}
			toolLogin(t, ctx, reg, one.ID, toolAccount, "alternative 4")
			toolWaitCredential(t, ctx, reg, cred.ID, "alternative 4", time.Minute, "valid again without a deadline",
				func(c credential.Credential) bool { return toolValid(toolAccount)(c) && c.ExpiresAt == nil })
			toolUse(t, ctx, reg, two.ID, "alternative 4")
		})
	})
}
