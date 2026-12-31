package manager

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
)

// TestRenewTakesLeaseUntilExpiry checks the lease statements against the
// database clock: a lease is taken only when there is none or it has expired,
// it lasts leaseDuration of the call's limit, it is released only by its own
// holder, and of two concurrent takers exactly one wins.
func TestRenewTakesLeaseUntilExpiry(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		r.seedCredential(t, renewTenant, "c1", renewSharedKind, nil)
		r.seedCredential(t, renewTenant, "c2", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "gh", "c2", nil)
		entry := renewEntry{m: r.m}
		shared, _ := r.m.kinds.lookup(renewSharedKind)
		perHolder, _ := r.m.kinds.lookup(renewPerHolderKind)
		attempt := func() *renewAttempt {
			return &renewAttempt{target: renewTargetOf("c1"), kind: shared, cred: r.credential(t, "c1")}
		}
		take := func(a *renewAttempt) string {
			t.Helper()
			token, err := entry.takeLease(t.Context(), a)
			if err != nil {
				t.Fatalf("takeLease: %v", err)
			}
			return token
		}

		before := r.databaseNow(t)
		first := attempt()
		if first.token = take(first); first.token == "" {
			t.Fatal("takeLease on a row without a lease took none")
		}
		after := r.databaseNow(t)
		row := r.credential(t, "c1")
		lease := r.tunables.leaseDuration(t.Context(), r.tunables.RenewTimeout).Milliseconds()
		if row.LeaseHolder != first.token || row.LeaseUntil == nil ||
			*row.LeaseUntil < before+lease || *row.LeaseUntil > after+lease {
			t.Errorf("the lease is %q until %v, want %q until between %d and %d",
				row.LeaseHolder, row.LeaseUntil, first.token, before+lease, after+lease)
		}
		if token := take(attempt()); token != "" {
			t.Error("takeLease took a lease another holder holds")
		}

		r.leaseCredential(t, "c1", "other", time.Minute)
		if token := take(attempt()); token != "" {
			t.Error("takeLease took a lease that lasts another minute by the database clock")
		}
		r.leaseCredential(t, "c1", "other", -time.Millisecond)
		second := attempt()
		if second.token = take(second); second.token == "" {
			t.Error("takeLease did not take a lease that has expired by the database clock")
		}

		if err := entry.releaseLease(r.database.session(t), first); err != nil {
			t.Fatalf("releaseLease: %v", err)
		}
		if row = r.credential(t, "c1"); row.LeaseHolder != second.token {
			t.Errorf("a stale holder's release left the lease to %q, want it kept by %q", row.LeaseHolder, second.token)
		}
		if err := entry.releaseLease(r.database.session(t), second); err != nil {
			t.Fatalf("releaseLease: %v", err)
		}
		if row = r.credential(t, "c1"); row.LeaseHolder != "" || row.LeaseUntil != nil {
			t.Errorf("the holder's release left the lease %q until %v, want none", row.LeaseHolder, row.LeaseUntil)
		}

		for round := range 5 {
			var wg sync.WaitGroup
			tokens := make([]string, 2)
			errs := make([]error, 2)
			start := make(chan struct{})
			for i := range tokens {
				a := attempt()
				wg.Go(func() {
					<-start
					tokens[i], errs[i] = entry.takeLease(t.Context(), a)
				})
			}
			close(start)
			wg.Wait()
			won := 0
			for i, token := range tokens {
				if errs[i] != nil {
					t.Fatalf("round %d: a concurrent takeLease failed: %v", round, errs[i])
				}
				if token != "" {
					won++
				}
			}
			if won != 1 {
				t.Fatalf("round %d: %d concurrent takers got the lease, want exactly 1", round, won)
			}
			r.updateCredential(t, "c1", map[string]any{"lease_holder": "", "lease_until": nil})
		}

		use := r.use(t, "gh")
		onUse := &renewAttempt{target: renewHolderTarget("c2", "gh"), kind: perHolder, cred: r.credential(t, "c2"), use: &use}
		if onUse.token = take(onUse); onUse.token == "" {
			t.Fatal("takeLease on a use without a lease took none")
		}
		if got := r.use(t, "gh"); got.LeaseHolder != onUse.token || got.LeaseUntil == nil {
			t.Errorf("the use's lease is %q until %v, want %q", got.LeaseHolder, got.LeaseUntil, onUse.token)
		}
		if got := r.credential(t, "c2"); got.LeaseHolder != "" || got.LeaseUntil != nil {
			t.Errorf("a lease on the use left the credential's lease %q until %v, want none", got.LeaseHolder, got.LeaseUntil)
		}
	})
}

// TestRenewBackgroundSkipsHeldLease checks that a background renewal that
// finds the lease held gives up at once, without a call or a change to the
// lease.
func TestRenewBackgroundSkipsHeldLease(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		r.seedCredential(t, renewTenant, "shared", renewSharedKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "git", "shared", nil)
		r.seedCredential(t, renewTenant, "per-holder", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "gh", "per-holder", nil)
		r.leaseCredential(t, "shared", "other", time.Minute)
		r.leaseUse(t, "gh", "other", time.Minute)
		sharedLease, useLease := r.credential(t, "shared").LeaseUntil, r.use(t, "gh").LeaseUntil

		for _, target := range []renewTarget{renewTargetOf("shared"), renewHolderTarget("per-holder", "gh")} {
			if err := r.m.renewer.renew(t.Context(), target, renewBackground); err != nil {
				t.Errorf("renew %+v = %v, want nil", target, err)
			}
		}
		if n := r.shared.renewCalls.count() + r.perHolder.renewCalls.count(); n != 0 {
			t.Errorf("the renewers were called %d times under another holder's lease, want none", n)
		}
		if got := r.credential(t, "shared"); got.LeaseHolder != "other" || *got.LeaseUntil != *sharedLease {
			t.Errorf("the credential's lease became %q until %v, want other's untouched", got.LeaseHolder, *got.LeaseUntil)
		}
		if got := r.use(t, "gh"); got.LeaseHolder != "other" || *got.LeaseUntil != *useLease {
			t.Errorf("the use's lease became %q until %v, want other's untouched", got.LeaseHolder, *got.LeaseUntil)
		}
	})
}

// TestRenewForegroundWaitsForLease checks that a foreground renewal that finds
// the lease held rereads in real time and gives up after renew-timeout on the
// manager's clock: it takes the other holder's value without a call of its
// own, takes the lease once it is freed, and when renew-timeout passes answers
// nil with an unexpired value or for a directory and ErrUpstream otherwise.
func TestRenewForegroundWaitsForLease(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("another holder renews", func(t *testing.T) {
			r := newRenewRig(t, e)
			r.seedCredential(t, renewTenant, "c1", renewSharedKind, nil)
			r.seedUse(t, renewTenant, renewHolder, "git", "c1", nil)
			r.leaseCredential(t, "c1", "other", time.Hour)
			refused := r.countLeaseRefusals(t)
			done := r.renewAsync(t.Context(), renewTargetOf("c1"), renewForeground)
			renewAwaitCount(t, refused, 1, "the refused lease takes")

			value, issued, expires := renewValueColumns(t, r.manual.Now(), time.Hour)
			r.updateCredential(t, "c1", map[string]any{
				"value": value, "value_issued_at": issued, "value_expires_at": expires,
				"lease_holder": "", "lease_until": nil,
			})
			if err := renewAwait(t, done, "renew's answer"); err != nil {
				t.Errorf("renew after another holder renewed = %v, want nil", err)
			}
			if n := r.shared.renewCalls.count(); n != 0 {
				t.Errorf("the renewer was called %d times after another holder renewed, want none", n)
			}
		})

		t.Run("the lease is freed without a value", func(t *testing.T) {
			r := newRenewRig(t, e)
			r.seedCredential(t, renewTenant, "c1", renewSharedKind, nil)
			r.seedUse(t, renewTenant, renewHolder, "git", "c1", nil)
			r.leaseCredential(t, "c1", "other", time.Hour)
			refused := r.countLeaseRefusals(t)
			done := r.renewAsync(t.Context(), renewTargetOf("c1"), renewForeground)
			renewAwaitCount(t, refused, 1, "the refused lease takes")

			r.updateCredential(t, "c1", map[string]any{"lease_holder": "", "lease_until": nil})
			renewReachedCommit(t, renewAwait(t, done, "renew's answer"))
			if n := r.shared.renewCalls.count(); n != 1 {
				t.Errorf("the renewer was called %d times once the lease was freed, want 1", n)
			}
		})

		dueValue := func(c *credentialRow) {
			c.Value, c.ValueIssuedAt, c.ValueExpiresAt = renewValueColumns(t, testEpoch.Add(-50*time.Minute), time.Hour)
		}
		timeouts := map[string]struct {
			kind   string
			change func(*credentialRow)
			want   error
		}{
			"no value":        {renewSharedKind, nil, credential.ErrUpstream},
			"unexpired value": {renewSharedKind, dueValue, nil},
			"directory":       {renewDirKind, nil, nil},
		}
		for name, c := range timeouts {
			t.Run("renew-timeout passes with "+name, func(t *testing.T) {
				r := newRenewRig(t, e)
				r.seedCredential(t, renewTenant, "c1", c.kind, c.change)
				r.seedUse(t, renewTenant, renewHolder, "git", "c1", nil)
				r.leaseCredential(t, "c1", "other", time.Hour)
				refused := r.countLeaseRefusals(t)
				done := r.renewAsync(t.Context(), renewTargetOf("c1"), renewForeground)
				renewAwaitCount(t, refused, 1, "the refused lease takes")

				r.manual.Advance(r.tunables.RenewTimeout - time.Millisecond)
				renewAwaitCount(t, refused, refused()+2, "the refused lease takes")
				select {
				case err := <-done:
					t.Fatalf("renew answered %v before renew-timeout passed", err)
				default:
				}
				r.manual.Advance(time.Millisecond)
				err := renewAwait(t, done, "renew's answer")
				if (c.want == nil && err != nil) || (c.want != nil && !errors.Is(err, c.want)) {
					t.Errorf("renew after renew-timeout = %v, want %v", err, c.want)
				}
				if n := r.shared.renewCalls.count() + r.dirs.refreshCalls.count(); n != 0 {
					t.Errorf("renewal made %d calls without the lease, want none", n)
				}
			})
		}
	})
}

// TestValueTakesFreedLeaseWhileTheClockStandsStill checks that Value, finding
// the renewal lease held, takes it once it is freed and completes while the
// manager's clock does not move.
func TestValueTakesFreedLeaseWhileTheClockStandsStill(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		r.seedCredential(t, renewTenant, "c1", renewSharedKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "git", "c1", nil)
		r.leaseCredential(t, "c1", "other", time.Hour)
		refused := r.countLeaseRefusals(t)
		bound := coretest.Scale(5 * time.Second)
		ctx, cancel := context.WithTimeout(r.enter(t, renewTenant), 10*bound)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := r.m.Value(ctx, renewHolder, "git")
			done <- err
		}()
		renewAwaitCount(t, refused, 1, "the refused lease takes")

		r.updateCredential(t, "c1", map[string]any{"lease_holder": "", "lease_until": nil})
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Value once the lease was freed = %v, want the renewed value", err)
			}
		case <-time.After(bound):
			cancel()
			t.Errorf("Value did not complete within %v of the lease being freed; it answered %v once cancelled",
				bound, renewAwait(t, done, "Value's answer once cancelled"))
		}
		if n := r.shared.renewCalls.count(); n != 1 {
			t.Errorf("the renewer was called %d times once the lease was freed, want 1", n)
		}
	})
}

// TestRenewRereadsAfterLease checks that a renewal reads the rows again once
// it holds the lease and, when the value has meanwhile been renewed or the
// credential disabled, makes no call and releases the lease.
func TestRenewRereadsAfterLease(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		changes := map[string]func(r *renewRig) map[string]any{
			"renewed elsewhere": func(r *renewRig) map[string]any {
				value, issued, expires := renewValueColumns(t, r.manual.Now(), time.Hour)
				return map[string]any{"value": value, "value_issued_at": issued, "value_expires_at": expires}
			},
			"disabled": func(*renewRig) map[string]any { return map[string]any{"disabled": true} },
		}
		for name, change := range changes {
			t.Run(name, func(t *testing.T) {
				r := newRenewRig(t, e)
				r.seedCredential(t, renewTenant, "c1", renewSharedKind, nil)
				r.seedUse(t, renewTenant, renewHolder, "git", "c1", nil)
				var leased credentialRow
				r.afterLeaseTaken(t, func() {
					leased = r.credential(t, "c1")
					r.updateCredential(t, "c1", change(r))
				})

				if err := r.m.renewer.renew(t.Context(), renewTargetOf("c1"), renewForeground); err != nil {
					t.Fatalf("renew = %v, want nil", err)
				}
				if leased.LeaseHolder == "" {
					t.Fatal("renew took no lease")
				}
				if n := r.shared.renewCalls.count(); n != 0 {
					t.Errorf("the renewer was called %d times, want none", n)
				}
				if row := r.credential(t, "c1"); row.LeaseHolder != "" || row.LeaseUntil != nil {
					t.Errorf("the lease is %q until %v after renew, want it released", row.LeaseHolder, row.LeaseUntil)
				}
			})
		}
	})
}
