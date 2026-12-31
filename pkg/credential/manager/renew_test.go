package manager

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// TestRenewSkipsUnavailableTenant checks that renewal neither calls a renewer
// nor fails in a tenant that is disabled or deleted, in either mode.
func TestRenewSkipsUnavailableTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		stops := map[string]func(r *renewRig) error{
			"disabled": func(r *renewRig) error {
				return r.database.roster.SetStatus(t.Context(), renewTenant, tenant.StatusDisabled)
			},
			"deleted": func(r *renewRig) error { return r.database.roster.Delete(t.Context(), renewTenant) },
		}
		for name, stop := range stops {
			t.Run(name, func(t *testing.T) {
				r := newRenewRig(t, e)
				r.enter(t, "globex")
				for _, tenantID := range []string{renewTenant, "globex"} {
					r.seedCredential(t, tenantID, "shared", renewSharedKind, nil)
					r.seedUse(t, tenantID, renewHolder, "git", "shared", nil)
					r.seedCredential(t, tenantID, "per-holder", renewPerHolderKind, nil)
					r.seedUse(t, tenantID, renewHolder, "gh", "per-holder", nil)
				}
				if err := stop(r); err != nil {
					t.Fatalf("stopping the tenant: %v", err)
				}
				for _, mode := range []renewMode{renewForeground, renewBackground} {
					for _, target := range []renewTarget{renewTargetOf("shared"), renewHolderTarget("per-holder", "gh")} {
						if err := r.m.renewer.renew(t.Context(), target, mode); err != nil {
							t.Errorf("renew %+v in mode %d = %v, want nil", target, mode, err)
						}
					}
				}
				if n := r.shared.renewCalls.count() + r.perHolder.renewCalls.count(); n != 0 {
					t.Fatalf("the renewers were called %d times in a stopped tenant, want none", n)
				}

				active := renewTarget{tenant: "globex", credentialID: "shared"}
				renewReachedCommit(t, r.m.renewer.renew(t.Context(), active, renewForeground))
				if n := r.shared.renewCalls.count(); n != 1 {
					t.Errorf("the renewer was called %d times in the active tenant, want 1", n)
				}
			})
		}
	})
}

// TestRenewSkipsCredentialsThatCannotBeRenewed checks that a credential that
// is disabled, unavailable, being deleted, not valid, of a missing, static or
// signing kind, or without a use to issue for, gets no call and no write.
func TestRenewSkipsCredentialsThatCannotBeRenewed(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		skipped := map[string]struct {
			kind   string
			change func(*credentialRow)
		}{
			"disabled":             {renewSharedKind, func(c *credentialRow) { c.Disabled = true }},
			"account-disabled":     {renewSharedKind, func(c *credentialRow) { c.AccountDisabled = true }},
			"membership-suspended": {renewSharedKind, func(c *credentialRow) { c.MembershipSuspended = true }},
			"deleting":             {renewSharedKind, func(c *credentialRow) { c.Deleting = true }},
			"invalid":              {renewSharedKind, func(c *credentialRow) { c.State = string(credential.StateInvalid) }},
			"empty":                {renewSharedKind, func(c *credentialRow) { c.State = string(credential.StateEmpty) }},
			"kind-missing":         {"renew-unknown", nil},
			"static":               {renewStaticKind, nil},
			"signing":              {renewSigningKind, nil},
			"directory-disabled":   {renewDirKind, func(c *credentialRow) { c.Disabled = true }},
			"per-holder-disabled":  {renewPerHolderKind, func(c *credentialRow) { c.Disabled = true }},
		}
		var targets []renewTarget
		for id, s := range skipped {
			r.seedCredential(t, renewTenant, id, s.kind, s.change)
			r.seedUse(t, renewTenant, renewHolder, id, id, nil)
			targets = append(targets, renewHolderTarget(id, id))
		}
		r.seedCredential(t, renewTenant, "unreferenced", renewSharedKind, nil)
		r.seedCredential(t, renewTenant, "per-holder-without-use", renewPerHolderKind, nil)
		r.seedCredential(t, renewTenant, "per-holder-repointed", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "repointed", "elsewhere", nil)
		targets = append(targets,
			renewTargetOf("unreferenced"),
			renewHolderTarget("per-holder-without-use", "missing"),
			renewHolderTarget("per-holder-repointed", "repointed"),
			renewTargetOf("per-holder-repointed"),
			renewTargetOf("absent"))

		writes := r.countWrites(t)
		for _, mode := range []renewMode{renewForeground, renewBackground} {
			for _, target := range targets {
				if err := r.m.renewer.renew(t.Context(), target, mode); err != nil {
					t.Errorf("renew %+v in mode %d = %v, want nil", target, mode, err)
				}
			}
		}
		calls := r.shared.renewCalls.count() + r.perHolder.renewCalls.count() + r.dirs.refreshCalls.count()
		if calls != 0 {
			t.Errorf("renewal made %d calls for credentials it does not serve, want none", calls)
		}
		if n := r.signer.availableCalls.count(); n != 0 {
			t.Errorf("renewal asked a signer %d times, want never", n)
		}
		if n := writes(); n != 0 {
			t.Errorf("renewal ran %d writing statements, want none", n)
		}

		r.seedCredential(t, renewTenant, "renewable", renewSharedKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "renewable", "renewable", nil)
		renewReachedCommit(t, r.m.renewer.renew(t.Context(), renewTargetOf("renewable"), renewForeground))
		if n := len(renewCalls(r.shared, "renewable")); n != 1 {
			t.Errorf("the renewable credential got %d calls, want 1", n)
		}
	})
}

// TestRenewIssuesFirstValue checks that a credential without a value is issued
// one, written on the credential row for a shared value and on the use row for
// a value issued per holder.
func TestRenewIssuesFirstValue(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		r.seedCredential(t, renewTenant, "shared", renewSharedKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "git", "shared", nil)
		r.seedCredential(t, renewTenant, "per-holder", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "gh", "per-holder", nil)

		renewReachedCommit(t, r.m.renewer.renew(t.Context(), renewTargetOf("shared"), renewForeground))
		if n := len(renewCalls(r.shared, "shared")); n != 1 {
			t.Errorf("the shared credential got %d calls, want 1", n)
		}
		if row := r.credential(t, "shared"); row.Value == "" || row.LeaseHolder != "" {
			t.Errorf("the shared credential has value %t and lease %q, want a value and no lease", row.Value != "", row.LeaseHolder)
		}

		renewReachedCommit(t, r.m.renewer.renew(t.Context(), renewHolderTarget("per-holder", "gh"), renewBackground))
		if n := len(renewCalls(r.perHolder, "per-holder")); n != 1 {
			t.Errorf("the per-holder credential got %d calls, want 1", n)
		}
		if use := r.use(t, "gh"); use.Value == "" || use.LeaseHolder != "" {
			t.Errorf("the use has value %t and lease %q, want a value and no lease", use.Value != "", use.LeaseHolder)
		}
		if row := r.credential(t, "per-holder"); row.Value != "" {
			t.Error("a value issued per holder was written on the credential row")
		}
	})
}

// TestRenewRenewsBelowRatio checks the ratio of a value issued per holder: an
// hour-long value is renewed after forty minutes and not at thirty-nine under
// the default ratio, at thirty-five under a ratio of one half, and judging it
// fresh takes no lease and writes nothing however often it is asked.
func TestRenewRenewsBelowRatio(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		for alias, ratio := range map[string]float64{"default": 0, "half": 0.5} {
			r.seedCredential(t, renewTenant, alias, renewPerHolderKind, nil)
			r.seedUse(t, renewTenant, renewHolder, alias, alias, func(u *useRow) {
				u.RenewBefore = ratio
				u.Value, u.ValueIssuedAt, u.ValueExpiresAt = renewValueColumns(t, testEpoch, time.Hour)
			})
		}
		calls := func(id string) int { return len(renewCalls(r.perHolder, id)) }

		r.manual.Advance(35 * time.Minute)
		renewReachedCommit(t, r.m.renewer.renew(t.Context(), renewHolderTarget("half", "half"), renewForeground))
		if calls("half") != 1 {
			t.Errorf("at 35 minutes the value under a ratio of one half got %d calls, want 1", calls("half"))
		}

		r.manual.Advance(4 * time.Minute)
		before := r.use(t, "default")
		writes := r.countWrites(t)
		for range 3 {
			for _, mode := range []renewMode{renewForeground, renewBackground} {
				if err := r.m.renewer.renew(t.Context(), renewHolderTarget("default", "default"), mode); err != nil {
					t.Fatalf("renew at 39 minutes = %v, want nil", err)
				}
			}
		}
		if calls("default") != 0 {
			t.Errorf("at 39 minutes the value under the default ratio got %d calls, want none", calls("default"))
		}
		if n := writes(); n != 0 {
			t.Errorf("judging a fresh value ran %d writing statements, want none", n)
		}
		if after := r.use(t, "default"); after.LeaseHolder != before.LeaseHolder || after.LeaseUntil != nil {
			t.Errorf("judging a fresh value left the lease %q until %v, want none", after.LeaseHolder, after.LeaseUntil)
		}

		r.manual.Advance(time.Minute + time.Second)
		renewReachedCommit(t, r.m.renewer.renew(t.Context(), renewHolderTarget("default", "default"), renewForeground))
		if calls("default") != 1 {
			t.Errorf("after 40 minutes the value under the default ratio got %d calls, want 1", calls("default"))
		}
	})
}

// TestRenewSharedValueUsesLargestRatio checks that a shared value is judged
// against the largest ratio of the uses that refer to it, a zero ratio taking
// the setting's default.
func TestRenewSharedValueUsesLargestRatio(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		ratios := map[string][]float64{
			"largest-half":    {0.2, 0.5},
			"largest-default": {0.2, 0},
			"only-low":        {0.2},
		}
		for id, rs := range ratios {
			r.seedCredential(t, renewTenant, id, renewSharedKind, func(c *credentialRow) {
				c.Value, c.ValueIssuedAt, c.ValueExpiresAt = renewValueColumns(t, testEpoch, time.Hour)
			})
			for i, ratio := range rs {
				holder := credential.Holder{Kind: "sandbox", ID: id + "-" + string(rune('a'+i))}
				r.seedUse(t, renewTenant, holder, "git", id, func(u *useRow) { u.RenewBefore = ratio })
			}
		}
		renewed := func(id string) {
			t.Helper()
			renewReachedCommit(t, r.m.renewer.renew(t.Context(), renewTargetOf(id), renewBackground))
			if got := len(renewCalls(r.shared, id)); got != 1 {
				t.Fatalf("at %v credential %s got %d calls, want 1", r.manual.Now().Sub(testEpoch), id, got)
			}
		}
		fresh := func(id string) {
			t.Helper()
			if err := r.m.renewer.renew(t.Context(), renewTargetOf(id), renewBackground); err != nil {
				t.Fatalf("renew %s = %v, want nil", id, err)
			}
			if got := len(renewCalls(r.shared, id)); got != 0 {
				t.Fatalf("at %v credential %s got %d calls, want none", r.manual.Now().Sub(testEpoch), id, got)
			}
		}

		r.manual.Advance(35 * time.Minute)
		renewed("largest-half")
		fresh("largest-default")
		fresh("only-low")

		r.manual.Advance(4 * time.Minute)
		fresh("largest-default")

		r.manual.Advance(time.Minute + time.Second)
		renewed("largest-default")
		fresh("only-low")

		r.manual.Advance(8 * time.Minute)
		renewed("only-low")
	})
}

// TestRenewLeavesValuesWithoutExpiryAndPastDeadline checks that a value that
// does not expire, and one that expires no earlier than the credential, are
// not renewed however far their ratio has run.
func TestRenewLeavesValuesWithoutExpiryAndPastDeadline(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		deadlines := map[string]struct {
			lifetime time.Duration
			deadline *int64
		}{
			"no-expiry":        {0, nil},
			"at-deadline":      {time.Hour, new(testEpoch.Add(time.Hour).UnixMilli())},
			"past-deadline":    {time.Hour, new(testEpoch.Add(30 * time.Minute).UnixMilli())},
			"before-deadline":  {time.Hour, new(testEpoch.Add(2 * time.Hour).UnixMilli())},
			"without-deadline": {time.Hour, nil},
		}
		for id, d := range deadlines {
			r.seedCredential(t, renewTenant, id, renewSharedKind, func(c *credentialRow) {
				c.ExpiresAt = d.deadline
				c.Value, c.ValueIssuedAt, c.ValueExpiresAt = renewValueColumns(t, testEpoch, d.lifetime)
			})
			r.seedUse(t, renewTenant, renewHolder, id, id, nil)
		}

		r.manual.Advance(50 * time.Minute)
		for id := range deadlines {
			err := r.m.renewer.renew(t.Context(), renewTargetOf(id), renewBackground)
			want := 0
			if id == "before-deadline" || id == "without-deadline" {
				want = 1
				renewReachedCommit(t, err)
			} else if err != nil {
				t.Errorf("renew %s = %v, want nil", id, err)
			}
			if got := len(renewCalls(r.shared, id)); got != want {
				t.Errorf("credential %s got %d calls at 50 minutes, want %d", id, got, want)
			}
		}

		r.manual.Advance(1000 * time.Hour)
		if err := r.m.renewer.renew(t.Context(), renewTargetOf("no-expiry"), renewBackground); err != nil {
			t.Errorf("renew no-expiry = %v, want nil", err)
		}
		if got := len(renewCalls(r.shared, "no-expiry")); got != 0 {
			t.Errorf("a value without an expiry got %d calls, want none", got)
		}
	})
}

// TestRenewBackoffReturnsLastFailure checks that a target whose next attempt
// is not due gets no call: it answers nil while there is an unexpired value
// and, in the foreground, the kind of the last failure otherwise.
func TestRenewBackoffReturnsLastFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		next := new(testEpoch.Add(10 * time.Second).UnixMilli())
		r.seedCredential(t, renewTenant, "upstream", renewSharedKind, func(c *credentialRow) {
			c.NextAttemptAt, c.LastError, c.Attempts = next, renewCauseUpstream, 1
		})
		r.seedUse(t, renewTenant, renewHolder, "upstream", "upstream", nil)
		r.seedCredential(t, renewTenant, "kept", renewSharedKind, func(c *credentialRow) {
			c.NextAttemptAt, c.LastError, c.Attempts = next, renewCauseUpstream, 1
			c.Value, c.ValueIssuedAt, c.ValueExpiresAt = renewValueColumns(t, testEpoch.Add(-50*time.Minute), time.Hour)
		})
		r.seedUse(t, renewTenant, renewHolder, "kept", "kept", nil)
		r.seedCredential(t, renewTenant, "bad-params", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "bad-params", "bad-params", func(u *useRow) {
			u.NextAttemptAt, u.LastError, u.Attempts = next, renewCauseBadParams, 1
		})

		answers := []struct {
			target renewTarget
			mode   renewMode
			want   error
		}{
			{renewTargetOf("upstream"), renewForeground, credential.ErrUpstream},
			{renewTargetOf("upstream"), renewBackground, nil},
			{renewTargetOf("kept"), renewForeground, nil},
			{renewHolderTarget("bad-params", "bad-params"), renewForeground, credential.ErrBadParams},
			{renewHolderTarget("bad-params", "bad-params"), renewBackground, nil},
		}
		for _, a := range answers {
			err := r.m.renewer.renew(t.Context(), a.target, a.mode)
			if (a.want == nil && err != nil) || (a.want != nil && !errors.Is(err, a.want)) {
				t.Errorf("renew %+v in mode %d = %v, want %v", a.target, a.mode, err, a.want)
			}
		}
		if n := r.shared.renewCalls.count() + r.perHolder.renewCalls.count(); n != 0 {
			t.Errorf("the renewers were called %d times during the backoff, want none", n)
		}

		r.manual.Advance(10 * time.Second)
		renewReachedCommit(t, r.m.renewer.renew(t.Context(), renewTargetOf("upstream"), renewForeground))
		if n := len(renewCalls(r.shared, "upstream")); n != 1 {
			t.Errorf("once the backoff ran out the renewer got %d calls, want 1", n)
		}
	})
}

// TestRenewPassesStateAndParams checks what the renewer receives: the
// credential's original as state, the use's params for a value issued per
// holder and nil params for a shared one, and the support of the credential's
// tenant and provider.
func TestRenewPassesStateAndParams(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		for id, kind := range map[string]string{"per-holder": renewPerHolderKind, "shared": renewSharedKind} {
			r.seedCredential(t, renewTenant, id, kind, nil)
			r.seedUse(t, renewTenant, renewHolder, id, id, func(u *useRow) {
				params, err := encodeObject("params", map[string]string{"scope": "repo:" + id})
				u.Params = tablesMustEncode(t, params, err)
			})
		}
		renewReachedCommit(t, r.m.renewer.renew(t.Context(), renewHolderTarget("per-holder", "per-holder"), renewForeground))
		renewReachedCommit(t, r.m.renewer.renew(t.Context(), renewHolderTarget("shared", "shared"), renewForeground))

		want := map[string]map[string]string{
			"per-holder": {"scope": "repo:per-holder"},
			"shared":     nil,
		}
		for id, renewer := range map[string]*testRenewer{"per-holder": r.perHolder, "shared": r.shared} {
			calls := renewCalls(renewer, id)
			if len(calls) != 1 {
				t.Fatalf("credential %s got %d calls, want 1", id, len(calls))
			}
			c := calls[0]
			if len(c.State) != 1 || string(c.State["refresh"]) != id {
				t.Errorf("credential %s: Renew got state %q, want the original {refresh: %s}", id, c.State, id)
			}
			if !maps.Equal(c.Params, want[id]) || (want[id] == nil) != (c.Params == nil) {
				t.Errorf("credential %s: Renew got params %v, want %v", id, c.Params, want[id])
			}
			if c.Support.Tenant != renewTenant {
				t.Errorf("credential %s: Support.Tenant = %q, want %q", id, c.Support.Tenant, renewTenant)
			}
			if c.Support.HTTP != r.m.kinds.providerClient("") {
				t.Errorf("credential %s: Support.HTTP is not the public client a credential without a provider takes", id)
			}
		}
	})
}

// TestRenewBoundsTheCallByRenewTimeout checks that the renewer's context ends
// when renew-timeout has passed on the manager's clock, and not before.
func TestRenewBoundsTheCallByRenewTimeout(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		r.seedCredential(t, renewTenant, "c1", renewSharedKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "git", "c1", nil)
		started := make(chan context.Context, 1)
		r.shared.renewFn = func(ctx context.Context, _ credential.Support, _ map[string][]byte, _ map[string]string) (credential.Renewed, error) {
			started <- ctx
			<-ctx.Done()
			return credential.Renewed{}, ctx.Err()
		}
		done := r.renewAsync(t.Context(), renewTargetOf("c1"), renewForeground)
		callCtx := renewAwait(t, started, "the renewer's call")

		r.manual.Advance(r.tunables.RenewTimeout - time.Millisecond)
		if err := callCtx.Err(); err != nil {
			t.Fatalf("the call's context ended %v before renew-timeout: %v", r.tunables.RenewTimeout-time.Millisecond, err)
		}
		r.manual.Advance(time.Millisecond)
		renewAwait(t, callCtx.Done(), "the end of the call's context at renew-timeout")
		if !errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			t.Errorf("the call's context ended with %v, want the deadline", callCtx.Err())
		}
		if err := renewAwait(t, done, "renew's answer"); !errors.Is(err, credential.ErrUpstream) {
			t.Errorf("renew after the call ran out of time = %v, want ErrUpstream", err)
		}
	})
}

// TestRenewDirectoryCallsRefreshWithItsOwnTimeout checks that a directory
// credential is refreshed through the directory store, not a renewer, within
// refresh-timeout, under a lease sized for that limit, and that a failed
// refresh answers nil and is recorded on the credential row.
func TestRenewDirectoryCallsRefreshWithItsOwnTimeout(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		r.tunables.LeaseDuration = time.Minute
		r.seedCredential(t, renewTenant, "dir", renewDirKind, nil)
		started := make(chan context.Context, 1)
		r.dirs.refreshFn = func(ctx context.Context, _ credentialRow, _ renewMode) error {
			started <- ctx
			<-ctx.Done()
			return ctx.Err()
		}
		before := r.databaseNow(t)
		done := r.renewAsync(t.Context(), renewTargetOf("dir"), renewForeground)
		callCtx := renewAwait(t, started, "the directory refresh")
		after := r.databaseNow(t)

		lease := r.tunables.leaseDuration(t.Context(), r.tunables.RefreshTimeout).Milliseconds()
		row := r.credential(t, "dir")
		if row.LeaseUntil == nil || *row.LeaseUntil < before+lease || *row.LeaseUntil > after+lease {
			t.Errorf("the directory's lease lasts until %v, want between %d and %d", row.LeaseUntil, before+lease, after+lease)
		}

		r.manual.Advance(r.tunables.RefreshTimeout - time.Millisecond)
		if err := callCtx.Err(); err != nil {
			t.Fatalf("the refresh's context ended before refresh-timeout: %v", err)
		}
		r.manual.Advance(time.Millisecond)
		renewAwait(t, callCtx.Done(), "the end of the refresh's context at refresh-timeout")
		renewReachedCommit(t, renewAwait(t, done, "renew's answer"))

		calls := r.dirs.refreshCalls.all()
		if len(calls) != 1 || calls[0].Row.ID != "dir" || calls[0].Mode != renewForeground {
			t.Errorf("the directory store's refresh calls are %+v, want one for dir in the foreground", calls)
		}
		if n := r.dir.refreshCalls.count() + r.shared.renewCalls.count() + r.perHolder.renewCalls.count(); n != 0 {
			t.Errorf("renewal called a kind %d times itself, want none", n)
		}
		failed := r.credential(t, "dir")
		wantNext := r.manual.Now().Add(renewBackoffFirst).UnixMilli()
		if failed.Attempts != 1 || failed.LastError != renewCauseUpstream || failed.NextAttemptAt == nil ||
			*failed.NextAttemptAt != wantNext || failed.LeaseHolder != "" || failed.State != string(credential.StateValid) {
			t.Errorf("after the failed refresh the row has attempts %d, last_error %q, next attempt %v, lease %q, state %q; "+
				"want 1, %q, %d, none, valid", failed.Attempts, failed.LastError, failed.NextAttemptAt, failed.LeaseHolder,
				failed.State, renewCauseUpstream, wantNext)
		}
	})
}
