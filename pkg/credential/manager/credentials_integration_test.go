//go:build integration

package manager

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestCreateConcurrentSameNameOneWins checks on each engine that of two
// concurrent creations of one name by one owner exactly one succeeds and the
// other answers ErrNameTaken.
func TestCreateConcurrentSameNameOneWins(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		const rounds, racers = 5, 2
		for round := range rounds {
			name := fmt.Sprintf("raced-%d", round)
			start := make(chan struct{})
			errs := make([]error, racers)
			var wg sync.WaitGroup
			for i := range racers {
				wg.Go(func() {
					<-start
					_, errs[i] = tm.m.Create(ctx, createStaticSpec(name))
				})
			}
			close(start)
			wg.Wait()
			won, taken := 0, 0
			for _, err := range errs {
				switch {
				case err == nil:
					won++
				case errors.Is(err, credential.ErrNameTaken):
					taken++
				default:
					t.Errorf("round %d: a concurrent Create answered %v", round, err)
				}
			}
			if won != 1 || taken != racers-1 {
				t.Errorf("round %d: %d creations won and %d answered ErrNameTaken, want 1 and %d", round, won, taken, racers-1)
			}
		}
		if got := len(createRows(t, tm, "acme")); got != rounds {
			t.Errorf("acme holds %d rows, want %d", got, rounds)
		}
	})
}

// TestCreateQuotaAcrossDialects checks on each engine that the tenant-level
// and user-level limits count the owner's rows, those being deleted included.
func TestCreateQuotaAcrossDialects(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		tm.tunables.TenantMaxCredentials, tm.tunables.UserMaxCredentials = 2, 1
		create := func(owner, name string) error {
			spec := createStaticSpec(name)
			spec.Owner = credential.Owner{User: owner}
			_, err := tm.m.Create(ctx, spec)
			return err
		}
		createExpect(t, "the first tenant-level credential", create("", "t1"), nil)
		createExpect(t, "alice's first credential", create("alice", "u1"), nil)
		if err := tm.database.session(t).Exec("UPDATE "+credentialsTable+" SET deleting = ? WHERE tenant_id = ?",
			true, "acme").Error; err != nil {
			t.Fatal(err)
		}
		createExpect(t, "the second tenant-level credential", create("", "t2"), nil)
		createExpect(t, "the third tenant-level credential", create("", "t3"), credential.ErrQuotaExceeded)
		createExpect(t, "alice's second credential beside one being deleted", create("alice", "u2"), credential.ErrQuotaExceeded)
		createExpect(t, "bob's first credential", create("bob", "u1"), nil)
	})
}

// TestDisableTransactionAcrossDialects checks on each engine that Disable is
// one transaction whose row lock makes concurrent calls take effect once: the
// holders are bumped, the event is staged and the value is moved a single
// time, and an Enable after them restores the credential.
func TestDisableTransactionAcrossDialects(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "raced-disable")
		const racers = 4
		start := make(chan struct{})
		errs := make([]error, racers)
		var wg sync.WaitGroup
		for i := range racers {
			wg.Go(func() {
				<-start
				errs[i] = tm.m.Disable(ctx, got.ID)
			})
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("concurrent Disable %d answered %v", i, err)
			}
		}

		if !withdrawRow(t, tm, got.ID).Disabled {
			t.Errorf("the credential is not disabled")
		}
		if n := tm.changes.bumpCalls.count(); n != 1 {
			t.Errorf("bump was called %d times, want once", n)
		}
		if n := tm.changes.stageCalls.count(); n != 1 {
			t.Errorf("%d events were staged, want one", n)
		}
		if n := len(withdrawRevocations(t, tm)); n != 1 {
			t.Errorf("%d revocation rows were written, want one", n)
		}
		if err := tm.m.Enable(ctx, got.ID); err != nil {
			t.Fatalf("Enable: %v", err)
		}
		if withdrawRow(t, tm, got.ID).Disabled {
			t.Errorf("the credential is still disabled after Enable")
		}
	})
}

// TestReplaceLastWriterWins checks on each engine that concurrent replacements
// of one credential are serialized by its row lock: each takes its own
// version, and the original stored is the one that took the last.
func TestReplaceLastWriterWins(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		got := modifyUsed(t, tm, ctx, "raced-replace")
		const rounds, racers = 5, 2
		version := got.Version
		for round := range rounds {
			start := make(chan struct{})
			views := make([]credential.Credential, racers)
			errs := make([]error, racers)
			originals := make([]map[string][]byte, racers)
			var wg sync.WaitGroup
			for i := range racers {
				originals[i] = map[string][]byte{"token": fmt.Appendf(nil, "round-%d-racer-%d", round, i)}
				wg.Go(func() {
					<-start
					views[i], errs[i] = tm.m.Replace(ctx, got.ID, originals[i])
				})
			}
			close(start)
			wg.Wait()
			last := -1
			for i, err := range errs {
				if err != nil {
					t.Fatalf("round %d: concurrent Replace %d answered %v", round, i, err)
				}
				if views[i].Version == version+racers {
					last = i
				}
			}
			if last < 0 || views[0].Version == views[1].Version {
				t.Fatalf("round %d: the replacements took versions %d and %d, want %d and %d",
					round, views[0].Version, views[1].Version, version+1, version+racers)
			}
			version += racers
			row := withdrawRow(t, tm, got.ID)
			if row.Version != version {
				t.Errorf("round %d: the row is at version %d, want %d", round, row.Version, version)
			}
			if fields := replaceDecodedFields(t, row); string(fields["token"]) != string(originals[last]["token"]) {
				t.Errorf("round %d: the stored original is %q, want the one of the replacement at version %d",
					round, fields["token"], version)
			}
		}
		if n := tm.changes.bumpCalls.count(); n != rounds*racers {
			t.Errorf("bump was called %d times, want %d", n, rounds*racers)
		}
	})
}

// TestDeleteStepsAcrossDialects checks on each engine that the first and the
// last step of a deletion are transactions: a deletion without force is
// refused while the credential is used, and concurrent hook deletions all
// succeed while the holders are bumped, the event staged and the removed audit
// row written once, leaving the uses marked deleted and no credential,
// revocation or session row behind.
func TestDeleteStepsAcrossDialects(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &auditSink{}
		tm, ctx, _ := deleteManager(t, e, withAudit(sink))
		got := deleteUsed(t, tm, ctx, "raced-delete")
		withdrawPriorRevocation(t, tm, "prior", got.ID, withdrawHolderA, "earlier")
		deleteSession(t, tm, "reauth", got.ID)

		createExpect(t, "Delete without force", tm.m.Delete(ctx, got.ID, credential.DeleteOptions{}), credential.ErrInUse)
		if row := withdrawRow(t, tm, got.ID); row.Deleting {
			t.Fatalf("the refused Delete marked the credential deleted")
		}

		const racers = 4
		start := make(chan struct{})
		errs := make([]error, racers)
		var wg sync.WaitGroup
		for i := range racers {
			wg.Go(func() {
				<-start
				errs[i] = tm.m.deleter.deleteCredential(ctx, "acme", got.ID, deleteHook)
			})
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("concurrent deletion %d answered %v", i, err)
			}
		}

		deleteGone(t, tm, got.ID)
		if n := tm.changes.bumpCalls.count(); n != 1 {
			t.Errorf("bump was called %d times, want once", n)
		}
		if n := tm.changes.stageCalls.count(); n != 1 {
			t.Errorf("%d events were staged, want one", n)
		}
		tm.changes.runPending()
		if rows := sink.forAction(auditRemoved); len(rows) != 1 || rows[0].Detail[auditCredentialIDKey] != got.ID {
			t.Errorf("the removed audit rows are %+v, want one for %s", rows, got.ID)
		}
		uses := withdrawUses(t, tm)
		if len(uses) != 2 {
			t.Fatalf("the use rows are %+v, want both kept", uses)
		}
		for _, use := range uses {
			if !use.CredentialDeleted || use.Value != "" {
				t.Errorf("the use row %s is %+v, want it marked deleted with no value", use.HolderID, use)
			}
		}
		if rows := withdrawRevocations(t, tm); len(rows) != 0 {
			t.Errorf("the revocation rows %+v are left", rows)
		}
		if ids := deleteSessions(t, tm); len(ids) != 0 {
			t.Errorf("the authorization sessions %v are left", ids)
		}
	})
}

// TestDeleteResumesAcrossDialects checks on each engine that a deletion that
// stopped after its first step is finished by the next call, with the rows
// gone and the holders bumped and the event staged only once.
func TestDeleteResumesAcrossDialects(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := deleteManager(t, e)
		got := deleteUsed(t, tm, ctx, "resumed-delete")
		first := true
		tm.revoker.revokeMarkedFn = func(context.Context, string, revokeSelector) error {
			if first {
				first = false
				panic(deleteCrash{})
			}
			return nil
		}

		if !deleteSurvive(func() { _ = tm.m.Delete(ctx, got.ID, credential.DeleteOptions{Force: true}) }) {
			t.Fatal("the first deletion did not stop after its first step")
		}
		if row := withdrawRow(t, tm, got.ID); !row.Deleting {
			t.Fatalf("the row is %+v, want it marked deleted", row)
		}
		if n := len(withdrawRevocations(t, tm)); n != 1 {
			t.Fatalf("%d revocation rows were written, want the moved value", n)
		}

		if err := tm.m.deleter.deleteCredential(ctx, "acme", got.ID, deleteRequestedForce); err != nil {
			t.Fatalf("resuming the deletion: %v", err)
		}
		deleteGone(t, tm, got.ID)
		if rows := withdrawRevocations(t, tm); len(rows) != 0 {
			t.Errorf("the revocation rows %+v are left", rows)
		}
		for _, use := range withdrawUses(t, tm) {
			if !use.CredentialDeleted {
				t.Errorf("the use row %s is %+v, want it marked deleted", use.HolderID, use)
			}
		}
		if bumps, stages := tm.changes.bumpCalls.count(), tm.changes.stageCalls.count(); bumps != 1 || stages != 1 {
			t.Errorf("bump was called %d times and %d events staged, want once each", bumps, stages)
		}
		if n := tm.revoker.revokeMarkedCalls.count(); n != 2 {
			t.Errorf("revokeMarked was called %d times, want once per call", n)
		}
	})
}
