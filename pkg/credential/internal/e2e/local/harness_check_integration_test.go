//go:build integration

package local

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
)

// TestJourneyHarness checks the journey fixture itself: both assemblies start, an authorization
// against the fake provider succeeds over TLS, the helper program is built, git runs with its
// explicit environment and asks the hosting service without a helper, and the event recorder, the
// tree snapshot and the owner reading work.
func TestJourneyHarness(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		checkHarnessCapabilities(t, reg)
		ctx := journeyTenant(t, reg, journeyTenantID)

		const account = "alice"
		granted := reg.Authorize(t, ctx, journeyGrant{
			Owner: credential.Owner{User: journeyUserA}, Name: "harness-grant", Account: account,
		})
		if granted.State != credential.StateValid || granted.Account != account ||
			granted.Owner.User != journeyUserA || granted.Provider != journeyProvider {
			t.Errorf("the authorization gave a credential in state %q with account %q, owner %q and provider %q; "+
				"want %q, %q, %q and %q", granted.State, granted.Account, granted.Owner.User, granted.Provider,
				credential.StateValid, account, journeyUserA, journeyProvider)
		}

		checkHarnessEvents(t, bed, reg)

		if info, err := os.Stat(bed.HelperFile); err != nil || info.Size() == 0 || len(journeyHelper(t)) == 0 {
			t.Errorf("the helper program file %s is missing or empty (stat error: %v)", bed.HelperFile, err)
		}
		if length := len(bed.SocketDir) + 1 + journeySocketNameLen; length > journeySocketPathLimit() {
			t.Errorf("a socket in socket-dir would take %d bytes, over the limit of %d", length, journeySocketPathLimit())
		}

		checkHarnessGitEnv(t, bed)
		checkHarnessGit(t, bed)
		checkHarnessTree(t, bed)

		reg.Close(t)
		// The assembly without delivery opens the database the full one migrated, and the migrations
		// no registered module declares are reported, per docs/design/modules/design-db.md.
		bed.ExpectedLogs = []journeyLogExpect{{
			Message: "unknown migrations",
			Fields: map[string]any{
				"count":      2,
				"migrations": []string{"credential.delivery/0001_delivery.sql", "credential.local/0001_local.sql"},
			},
		}}
		bed.WithoutDelivery = true
		bare := bed.open(t)
		if !errors.Is(bare.DeliveriesErr, core.ErrMissingProvider) {
			t.Errorf("resolving delivery.Deliveries without credential.delivery answered %v, want %v",
				bare.DeliveriesErr, core.ErrMissingProvider)
		}
		if bare.Deliveries != nil || bare.Locals != nil || bare.Credentials == nil || bare.Uses == nil || bare.Authorizer == nil {
			t.Errorf("the assembly without delivery has Deliveries %v, Locals %v, Credentials %v, Uses %v and Authorizer %v; "+
				"want the first two nil and the rest set",
				bare.Deliveries != nil, bare.Locals != nil, bare.Credentials != nil, bare.Uses != nil, bare.Authorizer != nil)
		}
	})
}

func checkHarnessCapabilities(t *testing.T, reg *journeyRegistry) {
	t.Helper()
	present := map[string]bool{
		"credential.Credentials": reg.Credentials != nil,
		"credential.Uses":        reg.Uses != nil,
		"credential.Authorizer":  reg.Authorizer != nil,
		"delivery.Deliveries":    reg.Deliveries != nil,
		"local.Locals":           reg.Locals != nil,
		"tenant.Catalog":         reg.Catalog != nil,
		"event.Bus":              reg.Bus != nil,
	}
	for name, ok := range present {
		if !ok {
			t.Errorf("the full assembly delivered no %s", name)
		}
	}
	if reg.DeliveriesErr != nil {
		t.Errorf("resolving delivery.Deliveries in the full assembly answered %v", reg.DeliveriesErr)
	}
}

// checkHarnessEvents disables a held credential and expects one withdrawn event for it through the
// outbox, the relay and the bus.
func checkHarnessEvents(t *testing.T, bed *journeyBed, reg *journeyRegistry) {
	t.Helper()
	ctx := journeyTenant(t, reg, journeyTenantID)
	static, err := reg.Credentials.Create(journeyBound(t, ctx), credential.Spec{
		Name: "harness-static", Kind: "static", CreatedBy: journeyUserB,
		Fields: map[string][]byte{"token": []byte("harness-field")},
	})
	if err != nil {
		t.Fatalf("creating the static credential: %v", err)
	}
	holder := credential.Holder{Kind: "journey-harness", ID: "check"}
	uses := map[string]credential.Use{"static": {Credential: static.ID}}
	if err = reg.Uses.Hold(journeyBound(t, ctx), holder, credential.HoldOptions{}, uses); err != nil {
		t.Fatalf("holding the static credential: %v", err)
	}
	if err = reg.Credentials.Disable(journeyBound(t, ctx), static.ID); err != nil {
		t.Fatalf("disabling the static credential: %v", err)
	}
	forStatic := func(e journeyEvent) bool {
		return journeyPayload[credential.CredentialWithdrawn](t, e).CredentialID == static.ID
	}
	got := bed.Events.Wait(t, credential.EventCredentialWithdrawn, time.Minute, forStatic)
	payload := journeyPayload[credential.CredentialWithdrawn](t, got)
	if got.TenantID != journeyTenantID || payload.Reason != "disabled" || !slices.Contains(payload.Holders, holder) {
		t.Errorf("the withdrawn event is in tenant %q with reason %q and holders %v; want %q, disabled and %v among them",
			got.TenantID, payload.Reason, payload.Holders, journeyTenantID, holder)
	}
	if n := bed.Events.Count(credential.EventCredentialWithdrawn, forStatic); n != 1 {
		t.Errorf("%d withdrawn events arrived for the static credential, want 1", n)
	}
}

// checkHarnessGitEnv checks the environment journeyGitEnv builds, without running git.
func checkHarnessGitEnv(t *testing.T, bed *journeyBed) {
	t.Helper()
	host := []string{
		"PATH=/usr/bin:/bin",
		"LANG=C.UTF-8",
		"GIT_CONFIG_PARAMETERS='credential.helper'='!host-helper'",
		"GIT_ASKPASS=/bin/false",
		"GIT_CONFIG_GLOBAL=/host/.gitconfig",
		"http_proxy=http://proxy.invalid:3128",
		"HTTPS_PROXY=http://proxy.invalid:3128",
		"SSL_CERT_FILE=/host/ca.pem",
		"SSL_CERT_DIR=/host/certs",
		"HOME=/host/home",
		"XDG_CONFIG_HOME=/host/home/.config",
	}
	added := []string{
		"HOME=" + bed.GitHome(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CEILING_DIRECTORIES=" + bed.gitCeiling(),
	}
	want := append([]string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}, added...)
	if got := journeyGitEnv(host, bed.GitHome(), bed.gitCeiling()); !slices.Equal(got, want) {
		t.Errorf("journeyGitEnv gave %q, want %q", got, want)
	}

	env := bed.GitEnv()
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if journeyGitDropped(key) && !slices.Contains(added, kv) {
			t.Errorf("the git environment carries %s, which it should leave out", key)
		}
	}
	for _, kv := range added {
		if !slices.Contains(env, kv) {
			t.Errorf("the git environment lacks %s", kv)
		}
	}
}

// checkHarnessGit runs git: it reads no configuration at all in the bed, and without a credential
// helper it cannot list a repository of the hosting service, ending within the bound without
// offering a password.
func checkHarnessGit(t *testing.T, bed *journeyBed) {
	t.Helper()
	if out := bed.Git(t, bed.Dir, "config", "--list", "--show-origin"); strings.TrimSpace(out) != "" {
		t.Errorf("git read configuration in the bed:\n%s", out)
	}
	repo := bed.Hosting.InitRepo(t, "harness")
	if res := bed.RunGit(t, bed.Dir, "ls-remote", repo); res.Err == nil {
		t.Errorf("git ls-remote without a credential helper succeeded; output:\n%s", res.Output)
	}
	if n := len(bed.HostingPasswords()); n != 0 {
		t.Errorf("the hosting service was shown %d passwords, want none", n)
	}
}

// checkHarnessTree checks the owner of Root and that a snapshot of Host without Root sees a change
// outside Root and none inside it.
func checkHarnessTree(t *testing.T, bed *journeyBed) {
	t.Helper()
	if uid := journeyOwner(t, bed.Root); int64(uid) != int64(os.Getuid()) {
		t.Errorf("the root %s belongs to uid %d, want the process's %d", bed.Root, uid, os.Getuid())
	}
	before := journeySnapshot(t, bed.Host, "root")
	if len(before) == 0 {
		t.Fatal("the snapshot of the host holds no entry")
	}
	if err := os.WriteFile(filepath.Join(bed.Root, "inside.txt"), []byte("inside\n"), 0o600); err != nil {
		t.Fatalf("writing under the root: %v", err)
	}
	if diff := journeyTreeDiff(before, journeySnapshot(t, bed.Host, "root")); len(diff) != 0 {
		t.Errorf("a write under the root changed the snapshot that leaves it out: %q", diff)
	}
	const rel = "home/app/.gitconfig"
	changed := "[user]\n\tname = changed\n"
	if err := os.WriteFile(filepath.Join(bed.Outside, filepath.FromSlash(rel)), []byte(changed), 0o600); err != nil {
		t.Fatalf("rewriting the sentinel: %v", err)
	}
	want := []string{fmt.Sprintf("outside/%s: content changed (%d bytes, was %d)", rel, len(changed), len(journeySentinels[rel]))}
	if diff := journeyTreeDiff(before, journeySnapshot(t, bed.Host, "root")); !slices.Equal(diff, want) {
		t.Errorf("rewriting a sentinel gave the difference %q, want %q", diff, want)
	}
}
