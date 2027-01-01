package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/oauthtest"
	"github.com/vislake/speed/pkg/tenant"
)

// The other tenants of the round cases: one disabled and one deleted once
// seeded.
const (
	roundDisabledTenant = "beta"
	roundDeletedTenant  = "gamma"
)

// The holders of the idle cases, named after their idle_after.
var (
	roundIdleHolder    = credential.Holder{Kind: "sandbox", ID: "sbx-idle"}
	roundNeverHolder   = credential.Holder{Kind: "sandbox", ID: "sbx-never"}
	roundDefaultHolder = credential.Holder{Kind: "sandbox", ID: "sbx-default"}
)

// roundRun fails the case unless one round answers nil.
func roundRun(t *testing.T, r *renewRig) {
	t.Helper()
	if err := r.m.renewRound(t.Context()); err != nil {
		t.Fatalf("renewRound = %v, want nil", err)
	}
}

// roundSeedHolder inserts the holder row of h in tenantID with idleAfter
// milliseconds.
func roundSeedHolder(t *testing.T, r *renewRig, tenantID string, h credential.Holder, idleAfter int64) {
	t.Helper()
	row := holderRow{TenantID: tenant.ID(tenantID), Kind: h.Kind, ID: h.ID, IdleAfter: idleAfter}
	tablesMustCreate(t, r.database, "holder "+h.ID, &row)
}

// roundRequested marks a seeded use as requested at at.
func roundRequested(at time.Time) func(*useRow) {
	return func(u *useRow) { u.RequestedAt = new(at.UnixMilli()) }
}

// roundUse reads h's use of alias in tenantID.
func roundUse(t *testing.T, r *renewRig, tenantID string, h credential.Holder, alias string) useRow {
	t.Helper()
	var row useRow
	err := r.database.session(t).Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?",
		tenantID, h.Kind, h.ID, alias).Take(&row).Error
	if err != nil {
		t.Fatalf("reading the use %s of %s in %s: %v", alias, h.ID, tenantID, err)
	}
	return row
}

// roundTenants registers roundDisabledTenant and roundDeletedTenant, both
// active until roundStop changes them.
func roundTenants(t *testing.T, r *renewRig) {
	t.Helper()
	r.enter(t, roundDisabledTenant)
	r.enter(t, roundDeletedTenant)
}

// roundStop disables roundDisabledTenant and deletes roundDeletedTenant.
func roundStop(t *testing.T, r *renewRig) {
	t.Helper()
	if err := r.database.roster.SetStatus(t.Context(), roundDisabledTenant, tenant.StatusDisabled); err != nil {
		t.Fatalf("disabling %s: %v", roundDisabledTenant, err)
	}
	if err := r.database.roster.Delete(t.Context(), roundDeletedTenant); err != nil {
		t.Fatalf("deleting %s: %v", roundDeletedTenant, err)
	}
}

// roundEvents returns the staged events of type typ.
func roundEvents(r *renewRig, typ string) []any {
	var out []any
	for _, evt := range r.changes.stageCalls.all() {
		if evt.Type == typ {
			out = append(out, evt.Payload)
		}
	}
	return out
}

// TestRenewRoundRenewsDueRows checks that a round issues a missing value,
// renews per-holder and shared values that reached the renew-before ratio and
// leaves those that have not.
func TestRenewRoundRenewsDueRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.seedCredential(t, renewTenant, "ph", renewPerHolderKind, nil)
		value, issued, expires := renewValueColumns(t, testEpoch, time.Hour)
		r.seedUse(t, renewTenant, renewHolder, "git", "ph", func(u *useRow) {
			u.RequestedAt = new(testEpoch.UnixMilli())
			u.Value, u.ValueIssuedAt, u.ValueExpiresAt = value, issued, expires
		})
		r.seedUse(t, renewTenant, renewHolder, "fresh", "ph", roundRequested(testEpoch))
		for id, lifetime := range map[string]time.Duration{"sh-short": time.Hour, "sh-long": 3 * time.Hour} {
			v, i, x := renewValueColumns(t, testEpoch, lifetime)
			r.seedCredential(t, renewTenant, id, renewSharedKind, func(c *credentialRow) {
				c.Value, c.ValueIssuedAt, c.ValueExpiresAt = v, i, x
			})
			r.seedUse(t, renewTenant, renewHolder, "use-"+id, id, roundRequested(testEpoch))
		}

		roundRun(t, r)
		if r.use(t, "fresh").Value == "" {
			t.Error("the requested use without a value got none")
		}
		if got := r.use(t, "git").ValueIssuedAt; got == nil || *got != *issued {
			t.Errorf("the fresh value of git was renewed: issued at %v", got)
		}
		if n := r.shared.renewCalls.count(); n != 0 {
			t.Errorf("the shared renewer was called %d times before any value was due", n)
		}

		r.manual.Advance(50 * time.Minute)
		roundRun(t, r)
		due := testEpoch.Add(50 * time.Minute).UnixMilli()
		if got := r.use(t, "git").ValueIssuedAt; got == nil || *got != due {
			t.Errorf("the per-holder value below the ratio was issued at %v, want %d", got, due)
		}
		if n := len(renewCalls(r.perHolder, "ph")); n != 2 {
			t.Errorf("the per-holder renewer was called %d times, want 2: fresh once and git once", n)
		}
		if n := len(renewCalls(r.shared, "sh-short")); n != 1 {
			t.Errorf("the due shared value was renewed %d times, want 1", n)
		}
		if got := r.credential(t, "sh-short").ValueIssuedAt; got == nil || *got != due {
			t.Errorf("the due shared value was issued at %v, want %d", got, due)
		}
		if n := len(renewCalls(r.shared, "sh-long")); n != 0 {
			t.Errorf("the shared value above the ratio was renewed %d times", n)
		}
	})
}

// TestRenewRoundSkipsIdleAndNeverRequestedUses checks that a use never
// requested gets no value, that a use idle past its holder's limit is not
// renewed, and that idle_after -1 and a use-idle-after of zero never idle.
func TestRenewRoundSkipsIdleAndNeverRequestedUses(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.tunables.UseIdleAfter = 0
		r.perHolder.renewFn = func(_ context.Context, s credential.Support, _ map[string][]byte, _ map[string]string) (credential.Renewed, error) {
			now := s.Now()
			return credential.Renewed{Fields: map[string][]byte{"token": []byte("issued")}, IssuedAt: now, ExpiresAt: now.Add(time.Hour)}, nil
		}
		r.seedCredential(t, renewTenant, "ph", renewPerHolderKind, nil)
		holders := map[credential.Holder]int64{
			roundIdleHolder:    time.Hour.Milliseconds(),
			roundNeverHolder:   -1,
			roundDefaultHolder: 0,
		}
		for h, idle := range holders {
			roundSeedHolder(t, r, renewTenant, h, idle)
			value, issued, expires := renewValueColumns(t, testEpoch, time.Hour)
			r.seedUse(t, renewTenant, h, "git", "ph", func(u *useRow) {
				u.RequestedAt = new(testEpoch.UnixMilli())
				u.Value, u.ValueIssuedAt, u.ValueExpiresAt = value, issued, expires
			})
		}
		r.seedUse(t, renewTenant, roundIdleHolder, "unused", "ph", nil)

		renewals := map[credential.Holder][]time.Duration{}
		last := map[credential.Holder]int64{}
		for h := range holders {
			last[h] = testEpoch.UnixMilli()
		}
		for range 18 {
			r.manual.Advance(10 * time.Minute)
			roundRun(t, r)
			for h := range holders {
				if got := roundUse(t, r, renewTenant, h, "git").ValueIssuedAt; got != nil && *got != last[h] {
					last[h] = *got
					renewals[h] = append(renewals[h], time.Duration(*got-testEpoch.UnixMilli())*time.Millisecond)
				}
			}
		}
		if got := renewals[roundIdleHolder]; !slices.Equal(got, []time.Duration{50 * time.Minute}) {
			t.Errorf("the holder idle after an hour was renewed at %v, want only at 50m", got)
		}
		for _, h := range []credential.Holder{roundNeverHolder, roundDefaultHolder} {
			got := renewals[h]
			if len(got) < 2 || got[len(got)-1] <= time.Hour {
				t.Errorf("the holder %s that never idles was renewed at %v, want renewals past the first hour", h.ID, got)
			}
		}
		if use := roundUse(t, r, renewTenant, roundIdleHolder, "unused"); use.Value != "" || use.ValueIssuedAt != nil {
			t.Error("the use never requested was issued a value")
		}
	})
}

// TestRenewRoundSharedValueFollowsAnyActiveUse checks that a shared value is
// renewed when one of its uses is active even if another is idle, and not when
// all of its uses are idle or never requested.
func TestRenewRoundSharedValueFollowsAnyActiveUse(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		roundSeedHolder(t, r, renewTenant, roundIdleHolder, time.Hour.Milliseconds())
		roundSeedHolder(t, r, renewTenant, roundDefaultHolder, 0)
		longAgo := testEpoch.Add(-2 * time.Hour)
		for _, id := range []string{"mixed", "dormant", "unrequested"} {
			r.seedCredential(t, renewTenant, id, renewSharedKind, nil)
		}
		r.seedUse(t, renewTenant, roundIdleHolder, "mixed", "mixed", roundRequested(longAgo))
		r.seedUse(t, renewTenant, roundDefaultHolder, "mixed", "mixed", roundRequested(testEpoch))
		r.seedUse(t, renewTenant, roundIdleHolder, "dormant", "dormant", roundRequested(longAgo))
		r.seedUse(t, renewTenant, roundDefaultHolder, "unrequested", "unrequested", nil)

		roundRun(t, r)
		for id, want := range map[string]int{"mixed": 1, "dormant": 0, "unrequested": 0} {
			if got := len(renewCalls(r.shared, id)); got != want {
				t.Errorf("credential %s was renewed %d times, want %d", id, got, want)
			}
		}
		if r.credential(t, "mixed").Value == "" {
			t.Error("the shared value with an active use was not written")
		}
	})
}

// TestRenewRoundSkipsStoppedTenants checks that a disabled tenant gets no
// renewal but its revocations and deletions go on, that a deleted tenant gets
// nothing, and that a tenant enabled again is renewed in the next round.
func TestRenewRoundSkipsStoppedTenants(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		roundTenants(t, r)
		all := []string{renewTenant, roundDisabledTenant, roundDeletedTenant}
		for _, id := range all {
			r.seedCredential(t, id, "ph", renewPerHolderKind, nil)
			r.seedCredential(t, id, "c-del", renewPerHolderKind, func(c *credentialRow) { c.Deleting = true })
			r.seedUse(t, id, renewHolder, "git", "ph", roundRequested(testEpoch))
			revokeSeed(t, r, id, "rev", "ph", renewHolder, nil)
		}
		roundStop(t, r)

		roundRun(t, r)
		for id, want := range map[string]bool{renewTenant: true, roundDisabledTenant: false, roundDeletedTenant: false} {
			if got := roundUse(t, r, id, renewHolder, "git").Value != ""; got != want {
				t.Errorf("tenant %s: the due use has a value %v, want %v", id, got, want)
			}
		}
		for id, want := range map[string]int{renewTenant: 0, roundDisabledTenant: 0, roundDeletedTenant: 1} {
			if got := len(revokeRows(t, r, id)); got != want {
				t.Errorf("tenant %s: %d revocations are left, want %d", id, got, want)
			}
		}
		var deleted []string
		for _, c := range r.deleter.deleteCredentialCalls.all() {
			deleted = append(deleted, c.Tenant+"/"+c.ID)
		}
		if want := []string{renewTenant + "/c-del", roundDisabledTenant + "/c-del"}; !slices.Equal(deleted, want) {
			t.Errorf("the deletions carried on are %v, want %v", deleted, want)
		}
		for _, id := range []string{roundDisabledTenant, roundDeletedTenant} {
			if len(r.logs.lines(slog.LevelDebug, "tenant_id="+id)) == 0 {
				t.Errorf("no Debug line names the skipped tenant %s", id)
			}
		}

		if err := r.database.roster.SetStatus(t.Context(), roundDisabledTenant, tenant.StatusActive); err != nil {
			t.Fatalf("enabling %s: %v", roundDisabledTenant, err)
		}
		roundRun(t, r)
		if roundUse(t, r, roundDisabledTenant, renewHolder, "git").Value == "" {
			t.Error("the tenant enabled again was not renewed in the next round")
		}
		if roundUse(t, r, roundDeletedTenant, renewHolder, "git").Value != "" {
			t.Error("the deleted tenant was renewed")
		}
	})
}

// TestRenewRoundRevokesMarkedRows checks that the due rows marked must-revoke
// are revoked through the revoker and deleted, that a backed-off row waits for
// its next attempt and that an unmarked row that has not expired stays.
func TestRenewRoundRevokesMarkedRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
		revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, nil)
		revokeSeed(t, r, renewTenant, "r2", "c1", revokeOtherHolder, func(row *revocationRow) {
			row.Attempts, row.NextAttemptAt = 1, new(testEpoch.Add(time.Minute).UnixMilli())
		})
		revokeSeed(t, r, renewTenant, "r3", "c1", roundIdleHolder, func(row *revocationRow) { row.MustRevoke = false })

		roundRun(t, r)
		if got := revokeTokens(r.perHolder); !slices.Equal(got, []string{"r1"}) {
			t.Errorf("Revoke got %v, want only the due r1", got)
		}
		if got := revokeRowIDs(revokeRows(t, r, renewTenant)); !slices.Equal(got, []string{"r2", "r3"}) {
			t.Errorf("the revocations left are %v, want r2 and r3", got)
		}

		r.manual.Advance(2 * time.Minute)
		roundRun(t, r)
		if got := revokeTokens(r.perHolder); !slices.Equal(got, []string{"r1", "r2"}) {
			t.Errorf("Revoke got %v, want r1 and then r2 once it was due", got)
		}
		if got := revokeRowIDs(revokeRows(t, r, renewTenant)); !slices.Equal(got, []string{"r3"}) {
			t.Errorf("the revocations left are %v, want only the unmarked r3", got)
		}
	})
}

// TestRenewRoundDeletesExpiredRevocations checks that an unmarked revocation
// whose value has expired is deleted without a revocation call, and that one
// that has not expired or has no expiry stays.
func TestRenewRoundDeletesExpiredRevocations(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
		expired := new(testEpoch.UnixMilli())
		revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, func(row *revocationRow) {
			row.MustRevoke, row.ValueExpiresAt = false, expired
		})
		revokeSeed(t, r, renewTenant, "r3", "c1", roundIdleHolder, func(row *revocationRow) { row.MustRevoke = false })
		revokeSeed(t, r, renewTenant, "r4", "c1", roundNeverHolder, func(row *revocationRow) {
			row.MustRevoke, row.ValueExpiresAt = false, nil
		})

		roundRun(t, r)
		if got := revokeRowIDs(revokeRows(t, r, renewTenant)); !slices.Equal(got, []string{"r3", "r4"}) {
			t.Errorf("the revocations left are %v, want r3 and r4", got)
		}
		if n := r.perHolder.revokeCalls.count(); n != 0 {
			t.Errorf("Revoke was called %d times for values that had expired", n)
		}

		r.manual.Advance(2 * time.Hour)
		roundRun(t, r)
		if got := revokeRowIDs(revokeRows(t, r, renewTenant)); !slices.Equal(got, []string{"r4"}) {
			t.Errorf("the revocations left are %v, want only r4, which has no expiry", got)
		}
	})
}

// TestRenewRoundRevokesExpiredMarkedRows checks that a revocation marked
// must-revoke is revoked even though its value has expired, since it carries
// the old state, and is deleted only after the call succeeds; a failed call
// keeps the row for a retry after the backoff, while an unmarked expired row
// is deleted without a call.
func TestRenewRoundRevokesExpiredMarkedRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
		expired := new(testEpoch.UnixMilli())
		revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, func(row *revocationRow) { row.ValueExpiresAt = expired })
		revokeSeed(t, r, renewTenant, "r2", "c1", revokeOtherHolder, func(row *revocationRow) {
			row.MustRevoke, row.ValueExpiresAt = false, expired
		})
		revokeSeed(t, r, renewTenant, "r3", "c1", roundIdleHolder, func(row *revocationRow) { row.ValueExpiresAt = expired })
		failR3 := true
		var present []string
		r.perHolder.revokeFn = func(_ context.Context, _ credential.Support, _, fields map[string][]byte) error {
			id := string(fields["token"])
			if _, ok := revokeRows(t, r, renewTenant)[id]; ok {
				present = append(present, id)
			}
			if id == "r3" && failR3 {
				return errTransient
			}
			return nil
		}

		roundRun(t, r)
		if got := revokeTokens(r.perHolder); !slices.Equal(got, []string{"r1", "r3"}) {
			t.Fatalf("Revoke got %v, want the marked r1 and r3 although their values expired", got)
		}
		for _, c := range r.perHolder.revokeCalls.all() {
			if got := string(c.State["refresh"]); got != "c1" {
				t.Errorf("Revoke of %s got state %q, want the row's state", c.Fields["token"], got)
			}
		}
		if slices.Sort(present); !slices.Equal(present, []string{"r1", "r3"}) {
			t.Errorf("the rows present during their Revoke call are %v, want r1 and r3", present)
		}
		rows := revokeRows(t, r, renewTenant)
		if got := revokeRowIDs(rows); !slices.Equal(got, []string{"r3"}) {
			t.Fatalf("the revocations left are %v, want only r3, whose revocation failed", got)
		}
		if row := rows["r3"]; row.Attempts != 1 || row.NextAttemptAt == nil {
			t.Errorf("the failed r3 reads attempts %d, next %v; want one attempt and a retry instant", row.Attempts, row.NextAttemptAt)
		}

		failR3 = false
		r.manual.Advance(time.Minute)
		roundRun(t, r)
		if got := revokeTokens(r.perHolder); !slices.Equal(got, []string{"r1", "r3", "r3"}) {
			t.Errorf("Revoke got %v, want r3 retried after its backoff", got)
		}
		if got := revokeRowIDs(revokeRows(t, r, renewTenant)); len(got) != 0 {
			t.Errorf("the revocations left are %v, want none once r3 was revoked", got)
		}
	})
}

// TestRenewRoundResumesDeletions checks that the credentials being deleted are
// carried on with deleteRequestedForce in active and disabled tenants and not
// in a deleted one.
func TestRenewRoundResumesDeletions(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		roundTenants(t, r)
		deleting := func(c *credentialRow) { c.Deleting = true }
		r.seedCredential(t, renewTenant, "d1", renewSharedKind, deleting)
		r.seedCredential(t, renewTenant, "d2", renewStaticKind, deleting)
		r.seedCredential(t, renewTenant, "keep", renewSharedKind, nil)
		r.seedCredential(t, roundDisabledTenant, "d3", renewDirKind, deleting)
		r.seedCredential(t, roundDeletedTenant, "d4", renewSharedKind, deleting)
		roundStop(t, r)

		roundRun(t, r)
		want := []fakeDeleteCall{
			{Tenant: renewTenant, ID: "d1", Mode: deleteRequestedForce},
			{Tenant: renewTenant, ID: "d2", Mode: deleteRequestedForce},
			{Tenant: roundDisabledTenant, ID: "d3", Mode: deleteRequestedForce},
		}
		if got := r.deleter.deleteCredentialCalls.all(); !slices.Equal(got, want) {
			t.Errorf("deleteCredential got %+v, want %+v", got, want)
		}
	})
}

// TestRenewRoundPublishesExpiringOnce checks that the expiring event is staged
// once when a deadline comes within expiry-notice, again for a new deadline,
// never for a credential without a deadline and never when expiry-notice is
// zero.
func TestRenewRoundPublishesExpiringOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		deadline := testEpoch.Add(100 * time.Hour)
		r.seedCredential(t, renewTenant, "soon", renewSharedKind, func(c *credentialRow) {
			c.ExpiresAt = new(deadline.UnixMilli())
		})
		r.seedCredential(t, renewTenant, "static", renewStaticKind, nil)

		roundRun(t, r)
		if got := roundEvents(r, credential.EventCredentialExpiring); len(got) != 0 {
			t.Fatalf("expiring events %v were staged before the notice period", got)
		}
		r.manual.Advance(30 * time.Hour)
		roundRun(t, r)
		roundRun(t, r)
		want := []any{credential.CredentialExpiring{CredentialID: "soon", Deadline: deadline.UTC()}}
		if got := roundEvents(r, credential.EventCredentialExpiring); !slices.Equal(got, want) {
			t.Fatalf("the expiring events are %v, want once %v", got, want)
		}
		if got := r.credential(t, "soon").ExpiryNotified; got == nil || *got != deadline.UnixMilli() {
			t.Errorf("expiry_notified is %v, want the deadline %d", got, deadline.UnixMilli())
		}
		for _, evt := range r.changes.stageCalls.all() {
			if evt.TenantID != renewTenant {
				t.Errorf("an event was staged for tenant %q, want %q", evt.TenantID, renewTenant)
			}
		}

		next := testEpoch.Add(200 * time.Hour)
		r.updateCredential(t, "soon", map[string]any{"expires_at": next.UnixMilli()})
		roundRun(t, r)
		if got := roundEvents(r, credential.EventCredentialExpiring); len(got) != 1 {
			t.Fatalf("the expiring events are %v before the new deadline came within the notice", got)
		}
		r.manual.Advance(100 * time.Hour)
		roundRun(t, r)
		want = append(want, credential.CredentialExpiring{CredentialID: "soon", Deadline: next.UTC()})
		if got := roundEvents(r, credential.EventCredentialExpiring); !slices.Equal(got, want) {
			t.Errorf("the expiring events are %v, want %v", got, want)
		}

		t.Run("expiry-notice zero", func(t *testing.T) {
			z := newRevokeRig(t, e)
			z.tunables.ExpiryNotice = 0
			z.seedCredential(t, renewTenant, "soon", renewSharedKind, func(c *credentialRow) {
				c.ExpiresAt = new(testEpoch.Add(time.Minute).UnixMilli())
			})
			roundRun(t, z)
			if got := roundEvents(z, credential.EventCredentialExpiring); len(got) != 0 {
				t.Errorf("expiring events %v were staged with expiry-notice zero", got)
			}
			if got := z.credential(t, "soon").ExpiryNotified; got != nil {
				t.Errorf("expiry_notified is %d with expiry-notice zero", *got)
			}
		})
	})
}

// TestRenewRoundInvalidatesExpiredCredentials checks that a valid credential
// past its deadline becomes invalid for the reason expired, with the
// invalidated event, the holders bumped, the audit row and the Warn, and that
// a credential already invalid is left alone.
func TestRenewRoundInvalidatesExpiredCredentials(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &auditSink{}
		r := newRevokeRig(t, e, withAudit(sink))
		past := new(testEpoch.Add(-time.Hour).UnixMilli())
		r.seedCredential(t, renewTenant, "gone", renewSharedKind, func(c *credentialRow) { c.ExpiresAt = past })
		r.seedCredential(t, renewTenant, "already", renewSharedKind, func(c *credentialRow) {
			c.ExpiresAt, c.State, c.InvalidReason = past, string(credential.StateInvalid), renewReasonRejected
		})
		r.seedUse(t, renewTenant, revokeOtherHolder, "git", "gone", nil)
		r.seedUse(t, renewTenant, renewHolder, "git", "gone", nil)
		r.seedUse(t, renewTenant, roundIdleHolder, "git", "already", nil)

		roundRun(t, r)
		row := r.credential(t, "gone")
		if row.State != string(credential.StateInvalid) || row.InvalidReason != "expired" {
			t.Errorf("the credential past its deadline is %s (%q), want invalid (expired)", row.State, row.InvalidReason)
		}
		want := []any{credential.CredentialInvalidated{CredentialID: "gone", Reason: "expired"}}
		if got := roundEvents(r, credential.EventCredentialInvalidated); !slices.Equal(got, want) {
			t.Errorf("the invalidated events are %v, want %v", got, want)
		}
		bumps := r.changes.bumpCalls.all()
		if len(bumps) != 1 || !slices.Equal(bumps[0].Holders, []credential.Holder{renewHolder, revokeOtherHolder}) {
			t.Errorf("bump got %+v, want the two holders of the credential once", bumps)
		}
		if got := r.credential(t, "already"); got.InvalidReason != renewReasonRejected {
			t.Errorf("the credential already invalid now has the reason %q", got.InvalidReason)
		}

		if n := len(sink.forAction(auditInvalidated)); n != 0 {
			t.Errorf("%d audit rows were written before the commit actions ran", n)
		}
		r.changes.runPending()
		entries := sink.forAction(auditInvalidated)
		if len(entries) != 1 || entries[0].Detail[auditCredentialIDKey] != "gone" {
			t.Errorf("the invalidation audit rows are %+v, want one for gone", entries)
		}
		warns := r.logs.lines(slog.LevelWarn, "a credential became invalid")
		if len(warns) != 1 || !strings.Contains(warns[0], "credential_id=gone") || !strings.Contains(warns[0], "reason=expired") {
			t.Errorf("the invalidation Warn lines are %q, want one for gone with the reason expired", warns)
		}

		roundRun(t, r)
		if got := roundEvents(r, credential.EventCredentialInvalidated); len(got) != 1 {
			t.Errorf("the invalidated events are %v after a second round, want still one", got)
		}
	})
}

// TestRenewRoundPurgesExpiredAuthSessions checks that the authorization
// sessions that have expired are deleted, those that have not stay, and a
// deleted tenant's are left alone.
func TestRenewRoundPurgesExpiredAuthSessions(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		roundTenants(t, r)
		at := r.databaseNow(t)
		for _, s := range []struct {
			tenantID, id string
			expires      int64
		}{
			{renewTenant, "s-old", at - 1},
			{renewTenant, "s-now", at},
			{renewTenant, "s-new", at + time.Minute.Milliseconds()},
			{roundDisabledTenant, "s-off", at - 1},
			{roundDeletedTenant, "s-gone", at - 1},
		} {
			row := tablesAuthSessionRow(t, tenant.ID(s.tenantID), s.id, nil)
			row.ExpiresAt = s.expires
			tablesMustCreate(t, r.database, "session "+s.id, &row)
		}
		roundStop(t, r)

		roundRun(t, r)
		var left []string
		if err := r.database.session(t).Model(&authSessionRow{}).Order("id").Pluck("id", &left).Error; err != nil {
			t.Fatalf("reading the sessions: %v", err)
		}
		if want := []string{"s-gone", "s-new"}; !slices.Equal(left, want) {
			t.Errorf("the sessions left are %v, want %v", left, want)
		}
	})
}

// TestRenewRoundKeepsLiveAuthSessionsAheadOfTheDatabaseClock checks that a
// round judges an authorization session's expiry on the database clock, so a
// manager clock running more than auth-session-ttl ahead of it purges no live
// session and Complete still finds it.
func TestRenewRoundKeepsLiveAuthSessionsAheadOfTheDatabaseClock(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newAuthFixture(t, e, oauthtest.Options{AccessTTL: 30 * time.Minute}, nil, withClock(clocktest.New(time.Now())))
		round := func() {
			t.Helper()
			if err := f.tm.m.renewRound(t.Context()); err != nil {
				t.Fatalf("renewRound = %v, want nil", err)
			}
		}
		f.tm.manual.Advance(2 * time.Hour)
		round()
		r := authRequest(credential.FlowCode, "alice")
		s, code := f.consent(t, r, "octocat")
		f.tm.manual.Advance(time.Minute)
		round()
		if _, err := f.tm.m.Complete(f.ctx, r.Owner, s.State, code); err != nil {
			t.Errorf("Complete after a round on a clock two hours ahead = %v, want the credential", err)
		}
	})
}

// TestRenewRoundContinuesAfterRowFailure checks that a row that fails is
// logged and the round goes on with the other rows and answers nil.
func TestRenewRoundContinuesAfterRowFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.seedCredential(t, renewTenant, "ph", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "broken", "ph", func(u *useRow) {
			u.RequestedAt, u.Params = new(testEpoch.UnixMilli()), "not-json"
		})
		r.seedUse(t, renewTenant, renewHolder, "git", "ph", roundRequested(testEpoch))
		deleting := func(c *credentialRow) { c.Deleting = true }
		r.seedCredential(t, renewTenant, "d1", renewSharedKind, deleting)
		r.seedCredential(t, renewTenant, "d2", renewSharedKind, deleting)
		r.deleter.deleteCredentialFn = func(_ context.Context, _, id string, _ deleteMode) error {
			if id == "d1" {
				return errors.New("the deletion broke")
			}
			return nil
		}

		roundRun(t, r)
		if r.use(t, "git").Value == "" {
			t.Error("the use after the failing one was not renewed")
		}
		if n := r.deleter.deleteCredentialCalls.count(); n != 2 {
			t.Errorf("deleteCredential was called %d times, want 2: the failing d1 and then d2", n)
		}
		renewErrors := r.logs.lines(slog.LevelError, "could not renew a credential")
		if len(renewErrors) != 1 || !strings.Contains(renewErrors[0], "credential_id=ph") {
			t.Errorf("the renewal Error lines are %q, want one for ph", renewErrors)
		}
		deleteErrors := r.logs.lines(slog.LevelError, "could not carry on a deletion")
		if len(deleteErrors) != 1 || !strings.Contains(deleteErrors[0], "credential_id=d1") {
			t.Errorf("the deletion Error lines are %q, want one for d1", deleteErrors)
		}
	})
}

// TestRenewRoundLogsACredentialDeletedElsewhereAtDebug checks that a
// credential another path deleted after the round collected it is logged at
// Debug rather than Error and the tenant's later steps still run, while any
// other failure of the same step stays an Error.
func TestRenewRoundLogsACredentialDeletedElsewhereAtDebug(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		deleting := func(c *credentialRow) { c.Deleting = true }
		r.seedCredential(t, renewTenant, "d1", renewSharedKind, deleting)
		r.seedCredential(t, renewTenant, "d2", renewSharedKind, deleting)
		r.seedCredential(t, renewTenant, "late", renewSharedKind, func(c *credentialRow) {
			c.ExpiresAt = new(testEpoch.Add(-time.Hour).UnixMilli())
		})
		r.deleter.deleteCredentialFn = func(_ context.Context, _, id string, _ deleteMode) error {
			if id == "d1" {
				return fmt.Errorf("%w: credential %s", credential.ErrNotFound, id)
			}
			return errors.New("the deletion broke")
		}

		roundRun(t, r)
		if n := r.deleter.deleteCredentialCalls.count(); n != 2 {
			t.Errorf("deleteCredential was called %d times, want 2: d1 and then d2", n)
		}
		if got := r.credential(t, "late"); got.State != string(credential.StateInvalid) {
			t.Errorf("the credential past its deadline is %s after the deletions, want invalid", got.State)
		}
		deleteErrors := r.logs.lines(slog.LevelError, "could not carry on a deletion")
		if len(deleteErrors) != 1 || !strings.Contains(deleteErrors[0], "credential_id=d2") {
			t.Errorf("the deletion Error lines are %q, want one for d2", deleteErrors)
		}
		gone := r.logs.lines(slog.LevelDebug, "credential_id=d1")
		if len(gone) != 1 || !strings.Contains(gone[0], "carry on a deletion") {
			t.Errorf("the Debug lines for d1 are %q, want one naming the deletion", gone)
		}
	})
}

// TestRenewRoundLogsATenantStepNotFoundAtError checks that a step on a whole
// tenant answering credential.ErrNotFound is still logged at Error.
func TestRenewRoundLogsATenantStepNotFoundAtError(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.seedCredential(t, renewTenant, "d1", renewSharedKind, func(c *credentialRow) { c.Deleting = true })
		r.m.txCatalog = &memberFakeTxCatalog{
			TxCatalog: r.m.txCatalog,
			getTxFn: func(context.Context, *gorm.DB, tenant.ID) (tenant.Tenant, bool, error) {
				return tenant.Tenant{}, false, fmt.Errorf("%w: tenant %s", credential.ErrNotFound, renewTenant)
			},
		}

		roundRun(t, r)
		lines := r.logs.lines(slog.LevelError, "could not read the tenant")
		if len(lines) != 1 || !strings.Contains(lines[0], "tenant_id="+renewTenant) {
			t.Errorf("the tenant Error lines are %q, want one for %s", lines, renewTenant)
		}
	})
}

// TestRenewRoundLogsSummary checks that the round ends with a Debug line
// counting its renewals and failures, a renewal skipped for a held lease being
// neither.
func TestRenewRoundLogsSummary(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.perHolder.renewFn = func(_ context.Context, _ credential.Support, state map[string][]byte, _ map[string]string) (credential.Renewed, error) {
			if string(state["refresh"]) == "bad" {
				return credential.Renewed{}, errTransient
			}
			return credential.Renewed{Fields: map[string][]byte{"token": []byte("issued")}}, nil
		}
		for _, id := range []string{"good", "bad", "held"} {
			r.seedCredential(t, renewTenant, id, renewPerHolderKind, nil)
			r.seedUse(t, renewTenant, renewHolder, id, id, roundRequested(testEpoch))
		}
		r.leaseUse(t, "held", "another-replica", time.Minute)

		roundRun(t, r)
		lines := r.logs.lines(slog.LevelDebug, "a renewal round ended")
		if len(lines) != 1 {
			t.Fatalf("the round wrote %d summary lines, want 1: %q", len(lines), lines)
		}
		for _, field := range []string{"duration_ms=0", "renewed=1", "failed=1"} {
			if !strings.Contains(lines[0], field) {
				t.Errorf("the summary %q lacks %s", lines[0], field)
			}
		}
	})
}

// roundEarlyTenant is a tenant whose ID sorts before renewTenant's, deleted by
// roundDeleteEarly once seeded.
const roundEarlyTenant = "aaa"

// roundDeleteEarly deletes roundEarlyTenant.
func roundDeleteEarly(t *testing.T, r *renewRig) {
	t.Helper()
	if err := r.database.roster.Delete(t.Context(), roundEarlyTenant); err != nil {
		t.Fatalf("deleting %s: %v", roundEarlyTenant, err)
	}
}

// roundSeedMany inserts renewRoundLimit rows that row builds from the IDs
// prefix000 onward.
func roundSeedMany[T any](t *testing.T, r *renewRig, prefix string, row func(id string) T) {
	t.Helper()
	rows := make([]T, 0, renewRoundLimit)
	for i := range renewRoundLimit {
		rows = append(rows, row(fmt.Sprintf("%s%03d", prefix, i)))
	}
	tablesMustCreate(t, r.database, prefix+" rows", &rows)
}

// roundDueValue sets on a use the value columns of a value that has passed the
// default renew-before ratio.
func roundDueValue(t *testing.T) func(*useRow) {
	t.Helper()
	value, issued, expires := renewValueColumns(t, testEpoch.Add(-50*time.Minute), time.Hour)
	return func(u *useRow) {
		u.RequestedAt = new(testEpoch.UnixMilli())
		u.Value, u.ValueIssuedAt, u.ValueExpiresAt = value, issued, expires
	}
}

// TestRenewRoundPagesPastSkippedRows checks, for each sort of row the round
// reads, that renewRoundLimit rows it skips, sorting before a row it must
// handle, do not keep that row from being handled in the same round.
func TestRenewRoundPagesPastSkippedRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		longAgo := new(testEpoch.Add(-2 * time.Hour).UnixMilli())
		perHolderUse := func(tenantID, credentialID string, h credential.Holder, requested *int64) func(string) useRow {
			return func(id string) useRow {
				return useRow{
					TenantID: tenant.ID(tenantID), HolderKind: h.Kind, HolderID: h.ID, Alias: id,
					CredentialID: credentialID, Version: 1, RequestedAt: requested,
				}
			}
		}
		seedDueUse := func(t *testing.T, r *renewRig) {
			r.seedCredential(t, renewTenant, "ph", renewPerHolderKind, nil)
			r.seedUse(t, renewTenant, renewHolder, "git", "ph", roundDueValue(t))
		}
		wantDueUseRenewed := func(t *testing.T, r *renewRig) {
			got := r.use(t, "git").ValueIssuedAt
			if got == nil {
				t.Fatal("the due use has no value")
			}
			if *got != testEpoch.UnixMilli() {
				t.Errorf("the due use was issued at %d, want renewed in this round at %d", *got, testEpoch.UnixMilli())
			}
		}
		seedDueShared := func(t *testing.T, r *renewRig) {
			value, issued, expires := renewValueColumns(t, testEpoch.Add(-50*time.Minute), time.Hour)
			r.seedCredential(t, renewTenant, "due", renewSharedKind, func(c *credentialRow) {
				c.Value, c.ValueIssuedAt, c.ValueExpiresAt = value, issued, expires
			})
			r.seedUse(t, renewTenant, renewHolder, "due", "due", roundRequested(testEpoch))
		}
		wantDueSharedRenewed := func(t *testing.T, r *renewRig) {
			if n := len(renewCalls(r.shared, "due")); n != 1 {
				t.Errorf("the due shared value was renewed %d times, want once in this round", n)
			}
		}

		t.Run("idle per-holder uses", func(t *testing.T) {
			r := newRevokeRig(t, e)
			seedDueUse(t, r)
			roundSeedHolder(t, r, renewTenant, roundIdleHolder, time.Hour.Milliseconds())
			roundSeedMany(t, r, "idle", perHolderUse(renewTenant, "ph", roundIdleHolder, longAgo))
			roundRun(t, r)
			wantDueUseRenewed(t, r)
		})

		t.Run("per-holder uses of an unavailable credential", func(t *testing.T) {
			r := newRevokeRig(t, e)
			seedDueUse(t, r)
			r.seedCredential(t, renewTenant, "off", renewPerHolderKind, func(c *credentialRow) { c.Disabled = true })
			roundSeedMany(t, r, "off", perHolderUse(renewTenant, "off", renewHolder, new(testEpoch.UnixMilli())))
			roundRun(t, r)
			wantDueUseRenewed(t, r)
			if n := len(renewCalls(r.perHolder, "off")); n != 0 {
				t.Errorf("the disabled credential was renewed %d times", n)
			}
		})

		t.Run("per-holder uses of a deleted tenant", func(t *testing.T) {
			r := newRevokeRig(t, e)
			seedDueUse(t, r)
			r.enter(t, roundEarlyTenant)
			r.seedCredential(t, roundEarlyTenant, "ph", renewPerHolderKind, nil)
			roundSeedMany(t, r, "gone", perHolderUse(roundEarlyTenant, "ph", renewHolder, new(testEpoch.UnixMilli())))
			roundDeleteEarly(t, r)
			roundRun(t, r)
			wantDueUseRenewed(t, r)
		})

		t.Run("shared values without an active use", func(t *testing.T) {
			r := newRevokeRig(t, e)
			seedDueShared(t, r)
			roundSeedHolder(t, r, renewTenant, roundIdleHolder, time.Hour.Milliseconds())
			roundSeedMany(t, r, "idle", func(id string) credentialRow { return renewCredentialRow(t, renewTenant, id, renewSharedKind) })
			roundSeedMany(t, r, "idle", func(id string) useRow {
				return perHolderUse(renewTenant, id, roundIdleHolder, longAgo)(id)
			})
			roundRun(t, r)
			wantDueSharedRenewed(t, r)
		})

		t.Run("shared values of a deleted tenant", func(t *testing.T) {
			r := newRevokeRig(t, e)
			seedDueShared(t, r)
			r.enter(t, roundEarlyTenant)
			roundSeedMany(t, r, "gone", func(id string) credentialRow {
				return renewCredentialRow(t, roundEarlyTenant, id, renewSharedKind)
			})
			roundSeedMany(t, r, "gone", func(id string) useRow {
				return perHolderUse(roundEarlyTenant, id, renewHolder, new(testEpoch.UnixMilli()))(id)
			})
			roundDeleteEarly(t, r)
			roundRun(t, r)
			wantDueSharedRenewed(t, r)
		})

		t.Run("revocations of a deleted tenant", func(t *testing.T) {
			r := newRevokeRig(t, e)
			r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
			revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, nil)
			r.enter(t, roundEarlyTenant)
			roundSeedMany(t, r, "gone", func(id string) revocationRow {
				return revocationRow{TenantID: roundEarlyTenant, ID: id, CredentialID: id, Kind: renewPerHolderKind, MustRevoke: true}
			})
			roundDeleteEarly(t, r)
			roundRun(t, r)
			if got := revokeTokens(r.perHolder); !slices.Equal(got, []string{"r1"}) {
				t.Errorf("Revoke got %v, want r1 in this round", got)
			}
		})

		t.Run("expired revocations of a deleted tenant", func(t *testing.T) {
			r := newRevokeRig(t, e)
			r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
			expired := func(row *revocationRow) { row.MustRevoke, row.ValueExpiresAt = false, new(testEpoch.UnixMilli()) }
			revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, expired)
			r.enter(t, roundEarlyTenant)
			roundSeedMany(t, r, "gone", func(id string) revocationRow {
				row := revocationRow{TenantID: roundEarlyTenant, ID: id, CredentialID: "c1", Kind: renewPerHolderKind}
				expired(&row)
				return row
			})
			roundDeleteEarly(t, r)
			roundRun(t, r)
			if got := revokeRowIDs(revokeRows(t, r, renewTenant)); len(got) != 0 {
				t.Errorf("the revocations left are %v, want the expired r1 deleted in this round", got)
			}
		})

		t.Run("deletions in a deleted tenant", func(t *testing.T) {
			r := newRevokeRig(t, e)
			r.seedCredential(t, renewTenant, "d1", renewSharedKind, func(c *credentialRow) { c.Deleting = true })
			r.enter(t, roundEarlyTenant)
			roundSeedMany(t, r, "gone", func(id string) credentialRow {
				row := renewCredentialRow(t, roundEarlyTenant, id, renewSharedKind)
				row.Deleting = true
				return row
			})
			roundDeleteEarly(t, r)
			roundRun(t, r)
			want := []fakeDeleteCall{{Tenant: renewTenant, ID: "d1", Mode: deleteRequestedForce}}
			if got := r.deleter.deleteCredentialCalls.all(); !slices.Equal(got, want) {
				t.Errorf("deleteCredential got %+v, want %+v", got, want)
			}
		})

		t.Run("authorization sessions of a deleted tenant", func(t *testing.T) {
			r := newRevokeRig(t, e)
			session := func(tenantID tenant.ID, id string) authSessionRow {
				row := tablesAuthSessionRow(t, tenantID, id, nil)
				row.ExpiresAt = testEpoch.UnixMilli()
				return row
			}
			s1 := session(renewTenant, "s1")
			tablesMustCreate(t, r.database, "session s1", &s1)
			r.enter(t, roundEarlyTenant)
			roundSeedMany(t, r, "gone", func(id string) authSessionRow { return session(roundEarlyTenant, id) })
			roundDeleteEarly(t, r)
			roundRun(t, r)
			var left []string
			err := r.database.session(t).Model(&authSessionRow{}).Where("tenant_id = ?", renewTenant).Pluck("id", &left).Error
			if err != nil || len(left) != 0 {
				t.Errorf("the sessions of %s left are %v (%v), want s1 purged in this round", renewTenant, left, err)
			}
		})

		t.Run("deadlines in a deleted tenant", func(t *testing.T) {
			r := newRevokeRig(t, e)
			deadline := testEpoch.Add(2 * time.Hour)
			r.seedCredential(t, renewTenant, "soon", renewSharedKind, func(c *credentialRow) { c.ExpiresAt = new(deadline.UnixMilli()) })
			r.enter(t, roundEarlyTenant)
			roundSeedMany(t, r, "gone", func(id string) credentialRow {
				row := renewCredentialRow(t, roundEarlyTenant, id, renewSharedKind)
				row.ExpiresAt = new(testEpoch.Add(time.Hour).UnixMilli())
				return row
			})
			roundDeleteEarly(t, r)
			roundRun(t, r)
			want := []any{credential.CredentialExpiring{CredentialID: "soon", Deadline: deadline.UTC()}}
			if got := roundEvents(r, credential.EventCredentialExpiring); !slices.Equal(got, want) {
				t.Errorf("the expiring events are %v, want %v in this round", got, want)
			}
		})
	})
}

// TestRenewRoundSparesDeadlineRenewedInTheRound checks that a credential past
// its deadline whose renewal earlier in the same round handed back a later
// deadline is not invalidated by that round's expiry check.
func TestRenewRoundSparesDeadlineRenewedInTheRound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.shared.renewFn = func(_ context.Context, s credential.Support, _ map[string][]byte, _ map[string]string) (credential.Renewed, error) {
			now := s.Now()
			return credential.Renewed{
				Fields: map[string][]byte{"token": []byte("issued")}, IssuedAt: now, ExpiresAt: now.Add(30 * time.Minute),
				Deadline: new(now.Add(time.Hour)),
			}, nil
		}
		r.seedCredential(t, renewTenant, "c1", renewSharedKind, func(c *credentialRow) {
			c.ExpiresAt = new(testEpoch.Add(-time.Hour).UnixMilli())
		})
		r.seedUse(t, renewTenant, renewHolder, "git", "c1", roundRequested(testEpoch))

		roundRun(t, r)
		if n := len(renewCalls(r.shared, "c1")); n != 1 {
			t.Fatalf("the credential was renewed %d times, want once", n)
		}
		row := r.credential(t, "c1")
		if row.State != string(credential.StateValid) || row.ExpiresAt == nil || *row.ExpiresAt != testEpoch.Add(time.Hour).UnixMilli() {
			t.Errorf("the credential is %s (%q) with deadline %v, want valid with the renewed deadline", row.State, row.InvalidReason, row.ExpiresAt)
		}
		if got := roundEvents(r, credential.EventCredentialInvalidated); len(got) != 0 {
			t.Errorf("invalidated events %v were staged for a credential whose deadline was renewed", got)
		}
		if bumps := r.changes.bumpCalls.all(); len(bumps) != 1 {
			t.Errorf("bump got %+v, want only the renewal's", bumps)
		}
	})
}
