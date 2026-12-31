//go:build integration

package sandboxed

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/delivery"
	"github.com/vislake/speed/pkg/credential/internal/gittest"
	"github.com/vislake/speed/pkg/credential/internal/oauthtest"
	credsandbox "github.com/vislake/speed/pkg/credential/sandbox"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/sandbox"
)

const (
	repoTenant   = "acme"
	repoProvider = "forge"
	repoRedirect = "https://app.example.invalid/credential/callback"
	repoAlias    = "forge"
	// repoAccessTTL leaves a renewal window, a third of the lifetime at the default renew-before
	// ratio, longer than twice the floor of renew-interval.
	repoAccessTTL  = 75 * time.Second
	repoTokenEnv   = "FORGE_TOKEN"
	repoHelperPath = sandbox.ScratchDir + "/bin/git-credential-forge"
	repoConfigPath = sandbox.ScratchDir + "/gitconfig"
	repoTokenDir   = sandbox.ScratchDir + "/forge"
	repoTokenPath  = repoTokenDir + "/token"
	repoClone      = sandbox.ScratchDir + "/repo"
)

// repoRefreshToken matches a refresh token as oauthtest mints it: "rt-" and the 26 characters of
// rand.Text. Its access tokens begin with "at-" instead.
var repoRefreshToken = regexp.MustCompile(`rt-[A-Z2-7]{26}`)

// repoForge is a bed's code hosting service with the provider that authorizes access to it.
type repoForge struct {
	Provider *oauthtest.Provider
	Git      *gittest.Server
	// Host is the git service's host and port as git names it to a credential helper.
	Host string
}

// newRepoForge starts the provider, declares it on the bed, opens a registry and starts the git
// service on the registry's gateway, accepting the access tokens the provider still honours.
func newRepoForge(t *testing.T, bed *credBed) (*credRegistry, repoForge) {
	t.Helper()
	provider := oauthtest.New(t, credCA, oauthtest.Options{AccessTTL: repoAccessTTL})
	bed.Providers = append(bed.Providers, provider.Entry(repoProvider, repoRedirect))
	reg := bed.open(t)
	git := gittest.New(t, gittest.Options{
		Addr:  reg.ListenAddr(),
		Check: func(_, password string) bool { return provider.TokenValid(password) },
	})
	u, err := url.Parse(git.URL)
	if err != nil {
		t.Fatalf("parsing the git service's address: %v", err)
	}
	return reg, repoForge{Provider: provider, Git: git, Host: u.Host}
}

// repoMember records account as an active member of the journeys' tenant.
func repoMember(t *testing.T, bed *credBed, account string) {
	t.Helper()
	m := authn.Membership{Account: authn.AccountID(account), Tenant: repoTenant, Active: true, Source: "admin"}
	if err := bed.Roster.Put(t.Context(), m); err != nil {
		t.Fatalf("recording the membership of %s: %v", account, err)
	}
}

// repoAuthorize runs the code flow for owner, has the provider consent for account and returns the
// credential Complete yields. reauthorize, when not empty, names the credential to authorize again.
func repoAuthorize(ctx context.Context, f repoForge, reg *credRegistry, owner credential.Owner, name, account, reauthorize string) (credential.Credential, error) {
	session, err := reg.Authorizer.Begin(ctx, credential.AuthRequest{
		Provider: repoProvider, Flow: credential.FlowCode, Name: name, CreatedBy: owner.User, Owner: owner,
		Credential: reauthorize,
	})
	if err != nil {
		return credential.Credential{}, fmt.Errorf("beginning the authorization: %w", err)
	}
	code := f.Provider.ConsentURL(session.URL, account)
	return reg.Authorizer.Complete(ctx, owner, session.State, code)
}

// repoPlan is the plan of the journey's sandbox: a git credential helper for the forge's host, a
// git configuration that points git at it, the access token in a file of a directory the sandbox
// lacks, and the access token in an environment variable.
func repoPlan(onBehalfOf, credentialID, host string) delivery.Plan {
	gitConfig := fmt.Sprintf("[credential \"http://%s\"]\n\thelper = %s\n"+
		"[user]\n\tname = Journey\n\temail = journey@example.invalid\n[commit]\n\tgpgsign = false\n",
		host, repoHelperPath)
	token := "${" + repoAlias + ".access_token}"
	return delivery.Plan{
		OnBehalfOf: onBehalfOf,
		Use:        map[string]credential.Use{repoAlias: {Credential: credentialID}},
		Items: []delivery.Item{
			{Helper: &delivery.HelperTarget{Path: repoHelperPath, Protocol: "git-credential", Routes: []delivery.Route{
				{Host: host, Slots: map[string]string{"username": "x-access-token", "password": token}},
			}}},
			{File: &delivery.FileTarget{Path: repoConfigPath, Mode: 0o600}, Value: gitConfig},
			{File: &delivery.FileTarget{Path: repoTokenPath, Mode: 0o600}, Value: token},
			{Env: repoTokenEnv, Value: token},
		},
	}
}

// repoCreate creates a sandbox with p and waits until its helper and both files are delivered.
func repoCreate(t *testing.T, ctx context.Context, reg *credRegistry, bed *credBed, key string, p delivery.Plan) sandbox.Sandbox {
	t.Helper()
	sbx := credCreateWithPlan(t, ctx, reg, bed.declaration(key), p)
	credWaitDelivered(t, ctx, reg.Deliveries, sbx.ID, 2*time.Minute, func(i delivery.Item) bool { return i.Helper != nil })
	for _, path := range []string{repoConfigPath, repoTokenPath} {
		credWaitDelivered(t, ctx, reg.Deliveries, sbx.ID, 2*time.Minute, func(i delivery.Item) bool {
			return i.File != nil && i.File.Path == path
		})
	}
	return sbx
}

// repoGit runs git with args in the sandbox under the delivered configuration, with prompts off.
func repoGit(t *testing.T, ctx context.Context, reg *credRegistry, sandboxID string, args ...string) credResult {
	t.Helper()
	return credRun(t, ctx, reg.Sandboxes, sandboxID, credCommand{
		Argv: append([]string{"git"}, args...),
		Env:  map[string]string{"GIT_CONFIG_GLOBAL": repoConfigPath, "GIT_TERMINAL_PROMPT": "0"},
	})
}

// repoSucceeded reports whether the command exited with zero.
func repoSucceeded(r credResult) bool {
	return r.Command.Reason == sandbox.ReasonExited && r.Command.ExitCode == 0
}

// repoMustClone clones the repository at cloneURL into repoClone and fails the test, naming step,
// unless git succeeds.
func repoMustClone(t *testing.T, ctx context.Context, reg *credRegistry, sandboxID, cloneURL, step string) {
	t.Helper()
	if got := repoGit(t, ctx, reg, sandboxID, "clone", "--quiet", cloneURL, repoClone); !repoSucceeded(got) {
		t.Fatalf("%s: git clone finished with reason %q and exit code %d; standard error: %q",
			step, got.Command.Reason, got.Command.ExitCode, got.Stderr)
	}
}

// repoPush commits an empty change named message in repoClone and pushes it to main. It returns
// the push's result and the local commit.
func repoPush(t *testing.T, ctx context.Context, reg *credRegistry, sandboxID, message, step string) (credResult, string) {
	t.Helper()
	if got := repoGit(t, ctx, reg, sandboxID, "-C", repoClone, "commit", "--quiet", "--allow-empty", "-m", message); !repoSucceeded(got) {
		t.Fatalf("%s: git commit finished with reason %q and exit code %d; standard error: %q",
			step, got.Command.Reason, got.Command.ExitCode, got.Stderr)
	}
	head := repoGit(t, ctx, reg, sandboxID, "-C", repoClone, "rev-parse", "HEAD")
	if !repoSucceeded(head) {
		t.Fatalf("%s: git rev-parse finished with exit code %d; standard error: %q", step, head.Command.ExitCode, head.Stderr)
	}
	return repoGit(t, ctx, reg, sandboxID, "-C", repoClone, "push", "--quiet", "origin", "HEAD:main"), strings.TrimSpace(head.Stdout)
}

// repoMustPush pushes a new commit and fails the test, naming step, unless the push succeeds and
// the service's repository is at the new commit.
func repoMustPush(t *testing.T, ctx context.Context, reg *credRegistry, f repoForge, sandboxID, repo, step string) {
	t.Helper()
	got, local := repoPush(t, ctx, reg, sandboxID, step, step)
	if !repoSucceeded(got) {
		t.Fatalf("%s: git push finished with reason %q and exit code %d; standard error: %q",
			step, got.Command.Reason, got.Command.ExitCode, got.Stderr)
	}
	if remote := f.Git.Head(t, repo); remote != local {
		t.Errorf("%s: the service's repository is at %s after the push, want the pushed commit %s", step, remote, local)
	}
}

// repoMustNotPush pushes a new commit and fails the test, naming step, unless the push fails and
// the service's repository stays where it was.
func repoMustNotPush(t *testing.T, ctx context.Context, reg *credRegistry, f repoForge, sandboxID, repo, step string) {
	t.Helper()
	before := f.Git.Head(t, repo)
	got, _ := repoPush(t, ctx, reg, sandboxID, step, step)
	if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode == 0 {
		t.Errorf("%s: git push finished with reason %q and exit code %d, want a failed push", step, got.Command.Reason, got.Command.ExitCode)
	}
	if after := f.Git.Head(t, repo); after != before {
		t.Errorf("%s: the service's repository moved from %s to %s although the push should fail", step, before, after)
	}
}

// repoHelperToken runs the delivered helper program's get for the forge's host and returns the
// password it answers.
func repoHelperToken(t *testing.T, ctx context.Context, reg *credRegistry, f repoForge, sandboxID, step string) string {
	t.Helper()
	got := credRun(t, ctx, reg.Sandboxes, sandboxID, credCommand{
		Argv:  []string{repoHelperPath, "get"},
		Stdin: true,
		Input: []byte("protocol=http\nhost=" + f.Host + "\n\n"),
	})
	if !repoSucceeded(got) {
		t.Fatalf("%s: the helper program finished with reason %q and exit code %d; standard error: %q",
			step, got.Command.Reason, got.Command.ExitCode, got.Stderr)
	}
	for line := range strings.Lines(got.Stdout) {
		if password, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "password="); ok {
			return password
		}
	}
	t.Fatalf("%s: the helper program's answer (%d bytes) carries no password", step, len(got.Stdout))
	return ""
}

// repoWaitInvalidated waits for the invalidation event of the credential and returns its reason.
func repoWaitInvalidated(t *testing.T, bed *credBed, credentialID string, within time.Duration) string {
	t.Helper()
	var reason string
	bed.Events.WaitFor(t, credential.EventCredentialInvalidated, within, func(evt event.Event) bool {
		var p credential.CredentialInvalidated
		if event.DecodePayload(evt.Payload, &p) != nil || p.CredentialID != credentialID {
			return false
		}
		reason = p.Reason
		return true
	})
	return reason
}

// repoWaitNotHolding polls the credential's holders until env is not among them; it fails the
// test, naming step, when env is still a holder after within, scaled by coretest.Scale.
func repoWaitNotHolding(t *testing.T, ctx context.Context, reg *credRegistry, credentialID string, env credential.Holder, within time.Duration, step string) {
	t.Helper()
	bound := coretest.Scale(within)
	deadline := time.Now().Add(bound)
	for {
		holders, err := reg.Credentials.Holders(ctx, credentialID)
		if err != nil {
			t.Fatalf("%s: reading the holders of the credential: %v", step, err)
		}
		if !slices.Contains(holders, env) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %+v still holds the credential after %s", step, env, bound)
		}
		time.Sleep(credPollInterval)
	}
}

// repoState returns the credential's current view, failing the test with step on an error.
func repoState(t *testing.T, ctx context.Context, reg *credRegistry, credentialID, step string) credential.Credential {
	t.Helper()
	c, err := reg.Credentials.Get(ctx, credentialID)
	if err != nil {
		t.Fatalf("%s: reading the credential: %v", step, err)
	}
	return c
}

// TestAuthorizedRepositoryWork checks the authorized repository work journey: a member authorizes
// the code host, a sandbox clones and, after two renewals, pushes with the delivered helper, the
// credential is refused to callers acting without the member unless she allows it, a revocation at
// the provider invalidates it, reauthorizing with the same account restores pushing without a new
// plan, and destroying the sandbox ends its use.
func TestAuthorizedRepositoryWork(t *testing.T) {
	t.Parallel()
	forEachCredEngine(t, func(t *testing.T, e credEngine) {
		const member, account, repo = "member-a", "account-a", "work"
		bed := newCredBed(t, e)
		repoMember(t, bed, member)
		reg, forge := newRepoForge(t, bed)
		ctx := credTenant(t, reg, repoTenant)
		owner := credential.Owner{User: member}
		cloneURL := forge.Git.InitRepo(t, repo)

		created, err := repoAuthorize(ctx, forge, reg, owner, "forge", account, "")
		if err != nil {
			t.Fatalf("step 1: completing the authorization: %v", err)
		}
		listed, err := reg.Credentials.List(ctx, credential.ListQuery{Owner: &owner})
		if err != nil {
			t.Fatalf("step 1: listing the member's credentials: %v", err)
		}
		i := slices.IndexFunc(listed, func(c credential.Credential) bool { return c.ID == created.ID })
		switch {
		case i < 0:
			t.Fatalf("step 1: the member's credentials %+v lack the authorized one", listed)
		case listed[i].State != credential.StateValid || listed[i].Account != account || listed[i].Provider != repoProvider:
			t.Fatalf("step 1: the authorized credential is %s with account %q and provider %q, want %s with %q and %q",
				listed[i].State, listed[i].Account, listed[i].Provider, credential.StateValid, account, repoProvider)
		}

		plan := repoPlan(member, created.ID, forge.Host)
		sbx := repoCreate(t, ctx, reg, bed, "work", plan)
		env := credEnvOf(sbx.ID)
		repoMustClone(t, ctx, reg, sbx.ID, cloneURL, "step 3")

		first := credReadFile(t, ctx, reg.Sandboxes, sbx.ID, repoTokenPath)
		if !forge.Provider.TokenValid(first) || repoRefreshToken.MatchString(first) {
			t.Errorf("step 2: the token file (%d bytes) does not hold a valid access token", len(first))
		}
		stat := credRun(t, ctx, reg.Sandboxes, sbx.ID, credCommand{Argv: []string{"stat", "-c", "%u:%g %a", repoTokenPath, repoTokenDir}})
		want := fmt.Sprintf("%d:%d 600\n%d:%d ", bed.User.UID, bed.User.GID, bed.User.UID, bed.User.GID)
		if !repoSucceeded(stat) || !strings.HasPrefix(stat.Stdout, want) {
			t.Errorf("step 2: the token file and its directory are %q (standard error %q), want the run identity's and mode 600 on the file",
				stat.Stdout, stat.Stderr)
		}
		envResult, err := reg.Deliveries.Env(ctx, env)
		if err != nil {
			t.Fatalf("step 2: reading the environment variables of the sandbox: %v", err)
		}
		token, ok := envResult.Env[repoTokenEnv]
		if !ok || len(envResult.Missing) != 0 || !forge.Provider.TokenValid(token) || repoRefreshToken.MatchString(token) {
			t.Fatalf("step 2: Env gives %d variables and misses %+v, want %s holding a valid access token",
				len(envResult.Env), envResult.Missing, repoTokenEnv)
		}
		printed := credRun(t, ctx, reg.Sandboxes, sbx.ID, credCommand{Argv: []string{"env"}, Env: envResult.Env})
		if !repoSucceeded(printed) || !strings.Contains(printed.Stdout, repoTokenEnv+"="+token+"\n") {
			t.Errorf("step 2: the command's environment (%d bytes) lacks %s as Env gives it", len(printed.Stdout), repoTokenEnv)
		}
		if repoRefreshToken.MatchString(printed.Stdout) {
			t.Errorf("step 2: the command's environment holds a refresh token")
		}
		grep := credRun(t, ctx, reg.Sandboxes, sbx.ID, credCommand{
			Argv: []string{"grep", "-rlE", repoRefreshToken.String(), sandbox.ScratchDir},
		})
		if grep.Command.Reason != sandbox.ReasonExited || grep.Command.ExitCode != 1 {
			t.Errorf("step 2: searching the sandbox's files for a refresh token exited with %d, want 1 (no match); files: %q, standard error: %q",
				grep.Command.ExitCode, grep.Stdout, grep.Stderr)
		}

		// One token request redeemed the code; two more are the renewals.
		renewalsBound := coretest.Scale(4 * time.Minute)
		renewalsDeadline := time.Now().Add(renewalsBound)
		for forge.Provider.Calls("/token") < 3 {
			if time.Now().After(renewalsDeadline) {
				t.Fatalf("step 4: the provider's token endpoint has %d requests after %s, want the redemption and two renewals",
					forge.Provider.Calls("/token"), renewalsBound)
			}
			time.Sleep(credPollInterval)
		}
		repoMustPush(t, ctx, reg, forge, sbx.ID, repo, "step 4")

		rewriteBound := coretest.Scale(2 * time.Minute)
		rewriteDeadline := time.Now().Add(rewriteBound)
		renewed := credReadFile(t, ctx, reg.Sandboxes, sbx.ID, repoTokenPath)
		for renewed == first {
			if time.Now().After(rewriteDeadline) {
				t.Fatalf("step 5: the token file still holds the first token %s after the renewals", rewriteBound)
			}
			time.Sleep(credPollInterval)
			renewed = credReadFile(t, ctx, reg.Sandboxes, sbx.ID, repoTokenPath)
		}
		if !forge.Provider.TokenValid(renewed) || repoRefreshToken.MatchString(renewed) {
			t.Errorf("step 5: the rewritten token file (%d bytes) does not hold an unexpired access token", len(renewed))
		}
		if answered := repoHelperToken(t, ctx, reg, forge, sbx.ID, "step 5"); !forge.Provider.TokenValid(answered) {
			t.Errorf("step 5: the helper program answers a token (%d bytes) the provider does not accept", len(answered))
		}

		unattended := repoPlan("", created.ID, forge.Host)
		if _, err = reg.Deliveries.Prepare(ctx, credsandbox.Kind, unattended); !errors.Is(err, credential.ErrNotPermitted) {
			t.Errorf("step 6: preparing the plan without an initiator answered %v, want %v", err, credential.ErrNotPermitted)
		}
		if _, err = reg.Credentials.Update(ctx, created.ID, credential.Patch{Unattended: new(true)}); err != nil {
			t.Fatalf("step 6: allowing unattended use: %v", err)
		}
		if _, err = reg.Deliveries.Prepare(ctx, credsandbox.Kind, unattended); err != nil {
			t.Errorf("step 6: preparing the plan without an initiator after allowing unattended use: %v", err)
		}
		if _, err = reg.Credentials.Update(ctx, created.ID, credential.Patch{Unattended: new(false)}); err != nil {
			t.Fatalf("step 6: forbidding unattended use: %v", err)
		}
		if _, err = reg.Deliveries.Prepare(ctx, credsandbox.Kind, unattended); !errors.Is(err, credential.ErrNotPermitted) {
			t.Errorf("step 6: preparing the plan without an initiator after forbidding unattended use answered %v, want %v",
				err, credential.ErrNotPermitted)
		}

		bed.ExpectLog(credInvalidatedLog(created.ID, "rejected",
			"step 7 revokes the grant at the provider, so the next renewal is refused; written by renewInvalidate "+
				"in manager/renew_commit.go; design-credential.md: renewal step 6 and the log row for a credential that becomes invalid"))
		revoked := time.Now()
		forge.Provider.RevokeGrant(account)
		if reason := repoWaitInvalidated(t, bed, created.ID, 3*time.Minute); reason != "rejected" {
			t.Errorf("step 7: the credential was invalidated for %q, want rejected", reason)
		}
		if got := repoState(t, ctx, reg, created.ID, "step 7"); got.State != credential.StateInvalid {
			t.Errorf("step 7: the credential is %s after the refused renewal, want %s", got.State, credential.StateInvalid)
		}
		// Every access token issued before the revocation has expired by then.
		time.Sleep(time.Until(revoked.Add(repoAccessTTL + time.Second)))
		repoMustNotPush(t, ctx, reg, forge, sbx.ID, repo, "step 7")

		again, err := repoAuthorize(ctx, forge, reg, owner, "forge", account, created.ID)
		if err != nil {
			t.Fatalf("step 8: reauthorizing with the same account: %v", err)
		}
		if again.ID != created.ID || again.State != credential.StateValid {
			t.Fatalf("step 8: reauthorizing yields credential %s in state %s, want %s in state %s",
				again.ID, again.State, created.ID, credential.StateValid)
		}
		repoMustPush(t, ctx, reg, forge, sbx.ID, repo, "step 8")

		destroyCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Minute))
		defer cancel()
		if err = reg.Sandboxes.Destroy(destroyCtx, sbx.ID); err != nil {
			t.Fatalf("step 9: destroying the sandbox: %v", err)
		}
		repoWaitNotHolding(t, ctx, reg, created.ID, env, 2*time.Minute, "step 9")
	})
}

// TestRepositoryWorkAlternatives checks the alternative paths of the authorized repository work
// journey: the device flow, a credential the tenant owns, a suspension before pushing, a
// reauthorization with another account, and the member leaving the tenant.
func TestRepositoryWorkAlternatives(t *testing.T) {
	t.Parallel()
	forEachCredEngine(t, func(t *testing.T, e credEngine) {
		bed := newCredBed(t, e)
		for _, m := range []string{"member-a", "member-b", "member-c", "member-d", "member-e"} {
			repoMember(t, bed, m)
		}
		reg, forge := newRepoForge(t, bed)

		t.Run("device flow", func(t *testing.T) {
			ctx := credTenant(t, reg, repoTenant)
			owner := credential.Owner{User: "member-a"}
			session, err := reg.Authorizer.Begin(ctx, credential.AuthRequest{
				Provider: repoProvider, Flow: credential.FlowDevice, Name: "forge-device", CreatedBy: owner.User, Owner: owner,
			})
			if err != nil {
				t.Fatalf("beginning the device flow: %v", err)
			}
			if session.UserCode == "" {
				t.Fatalf("the device flow's session carries no user code")
			}
			forge.Provider.ConsentDevice(session.UserCode, "account-device")
			bound := coretest.Scale(2 * time.Minute)
			deadline := time.Now().Add(bound)
			for {
				session, err = reg.Authorizer.Poll(ctx, session.ID)
				if err == nil {
					break
				}
				if !errors.Is(err, credential.ErrPending) {
					t.Fatalf("polling the device flow: %v", err)
				}
				if time.Now().After(deadline) {
					t.Fatalf("the device flow is still pending after %s: %v", bound, err)
				}
				time.Sleep(credPollInterval)
			}
			if session.Status != credential.AuthCompleted || session.Credential == "" {
				t.Fatalf("the device flow ended %s with credential %q, want %s with a credential", session.Status, session.Credential, credential.AuthCompleted)
			}
			got := repoState(t, ctx, reg, session.Credential, "device flow")
			if got.State != credential.StateValid || got.Account != "account-device" || got.Owner != owner {
				t.Errorf("the device flow's credential is %s with account %q owned by %+v, want %s with %q owned by %+v",
					got.State, got.Account, got.Owner, credential.StateValid, "account-device", owner)
			}
		})

		t.Run("tenant credential", func(t *testing.T) {
			ctx := credTenant(t, reg, repoTenant)
			created, err := repoAuthorize(ctx, forge, reg, credential.Owner{}, "forge-tenant", "account-tenant", "")
			if err != nil {
				t.Fatalf("completing the tenant's authorization: %v", err)
			}
			if created.Owner.User != "" || created.State != credential.StateValid {
				t.Fatalf("the tenant's authorization yields a credential owned by %q in state %s, want the tenant's in state %s",
					created.Owner.User, created.State, credential.StateValid)
			}
			sbx := repoCreate(t, ctx, reg, bed, "tenant", repoPlan("member-b", created.ID, forge.Host))
			repoMustClone(t, ctx, reg, sbx.ID, forge.Git.InitRepo(t, "tenant"), "another member's sandbox")
			own, err := reg.Credentials.List(ctx, credential.ListQuery{Owner: &credential.Owner{User: "member-a"}})
			if err != nil {
				t.Fatalf("listing member-a's credentials: %v", err)
			}
			if slices.ContainsFunc(own, func(c credential.Credential) bool { return c.ID == created.ID }) {
				t.Errorf("member-a's own credentials include the tenant's")
			}
		})

		t.Run("suspended before pushing", func(t *testing.T) {
			ctx := credTenant(t, reg, repoTenant)
			created, err := repoAuthorize(ctx, forge, reg, credential.Owner{User: "member-c"}, "forge-suspend", "account-suspend", "")
			if err != nil {
				t.Fatalf("completing the authorization: %v", err)
			}
			sbx := repoCreate(t, ctx, reg, bed, "suspend", repoPlan("member-c", created.ID, forge.Host))
			repoMustClone(t, ctx, reg, sbx.ID, forge.Git.InitRepo(t, "suspend"), "clone")
			lifeCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Minute))
			defer cancel()
			if err = reg.Sandboxes.Suspend(lifeCtx, sbx.ID, sandbox.SuspendOptions{}); err != nil {
				t.Fatalf("suspending the sandbox: %v", err)
			}
			if err = reg.Sandboxes.Resume(lifeCtx, sbx.ID); err != nil {
				t.Fatalf("resuming the sandbox: %v", err)
			}
			if got := credGet(t, ctx, reg.Sandboxes, sbx.ID); got.State != sandbox.StateRunning {
				t.Fatalf("the resumed sandbox is %s, want %s", got.State, sandbox.StateRunning)
			}
			if err = reg.Deliveries.Sync(lifeCtx, credEnvOf(sbx.ID)); err != nil {
				t.Fatalf("syncing the resumed sandbox: %v", err)
			}
			repoMustPush(t, ctx, reg, forge, sbx.ID, "suspend", "push after resuming")
		})

		t.Run("reauthorized with another account", func(t *testing.T) {
			ctx := credTenant(t, reg, repoTenant)
			owner := credential.Owner{User: "member-d"}
			created, err := repoAuthorize(ctx, forge, reg, owner, "forge-account", "account-d", "")
			if err != nil {
				t.Fatalf("completing the authorization: %v", err)
			}
			holder := credential.Holder{Kind: "journey", ID: "reauthorized"}
			uses := map[string]credential.Use{repoAlias: {Credential: created.ID}}
			if err = reg.Uses.Hold(ctx, holder, credential.HoldOptions{OnBehalfOf: owner.User}, uses); err != nil {
				t.Fatalf("holding the credential: %v", err)
			}
			t.Cleanup(func() {
				if releaseErr := reg.Uses.Release(context.WithoutCancel(ctx), holder); releaseErr != nil {
					t.Errorf("releasing the holder: %v", releaseErr)
				}
			})
			// Background renewal serves only a use whose value has been requested.
			if _, err = reg.Uses.Value(ctx, holder, repoAlias); err != nil {
				t.Fatalf("requesting the value: %v", err)
			}
			bed.ExpectLog(credInvalidatedLog(created.ID, "rejected",
				"the case revokes account-d's grant at the provider, so the next renewal is refused; written by renewInvalidate "+
					"in manager/renew_commit.go; design-credential.md: renewal step 6 and the log row for a credential that becomes invalid"))
			forge.Provider.RevokeGrant("account-d")
			repoWaitInvalidated(t, bed, created.ID, 3*time.Minute)
			if _, err = repoAuthorize(ctx, forge, reg, owner, "forge-account", "account-other", created.ID); !errors.Is(err, credential.ErrAccountChange) {
				t.Errorf("reauthorizing with another account answered %v, want %v", err, credential.ErrAccountChange)
			}
			if got := repoState(t, ctx, reg, created.ID, "after the refused reauthorization"); got.State != credential.StateInvalid || got.Account != "account-d" {
				t.Errorf("after the refused reauthorization the credential is %s with account %q, want %s with %q",
					got.State, got.Account, credential.StateInvalid, "account-d")
			}
		})

		t.Run("member removed", func(t *testing.T) {
			ctx := credTenant(t, reg, repoTenant)
			const member = "member-e"
			created, err := repoAuthorize(ctx, forge, reg, credential.Owner{User: member}, "forge-member", "account-e", "")
			if err != nil {
				t.Fatalf("completing the authorization: %v", err)
			}
			sbx := repoCreate(t, ctx, reg, bed, "member", repoPlan(member, created.ID, forge.Host))
			repoMustClone(t, ctx, reg, sbx.ID, forge.Git.InitRepo(t, "member"), "clone")
			if err = bed.Roster.Remove(ctx, authn.AccountID(member), repoTenant); err != nil {
				t.Fatalf("removing the membership: %v", err)
			}
			if len(reg.MembershipLifecycles) == 0 {
				t.Fatal("the assembly delivers no authn.MembershipLifecycle")
			}
			for _, l := range reg.MembershipLifecycles {
				if err = l.MembershipRemoved(t.Context(), authn.AccountID(member), repoTenant); err != nil {
					t.Fatalf("telling %T of the removed membership: %v", l, err)
				}
			}
			if _, err = reg.Credentials.Get(ctx, created.ID); !errors.Is(err, credential.ErrNotFound) {
				t.Errorf("reading the removed member's credential answered %v, want %v", err, credential.ErrNotFound)
			}
			repoMustNotPush(t, ctx, reg, forge, sbx.ID, "member", "push after the removal")
		})
	})
}
