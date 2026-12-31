//go:build integration

package manager

import (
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
