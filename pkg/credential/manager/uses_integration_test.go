//go:build integration

package manager

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
)

// holdConcurrentCalls is how many Holds of one holder start at once.
const holdConcurrentCalls = 8

// holdConcurrentRounds is how many times each of two holders with crossed sets
// holds them again.
const holdConcurrentRounds = 10

// holdConcurrentContext is the context the concurrent cases run Hold on: it
// ends when they have waited longer than any wait for a lock should take.
func holdConcurrentContext(t *testing.T, ctx context.Context) context.Context {
	t.Helper()
	bounded, cancel := context.WithTimeout(ctx, coretest.Scale(30*time.Second))
	t.Cleanup(cancel)
	return bounded
}

// TestHoldConcurrentHolderInsert checks that Holds inserting the same holder
// row at once all succeed on one row: the later ones read the row the first
// inserted. The holds point at distinct credentials so that no credential
// lock orders them.
func TestHoldConcurrentHolderInsert(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		ctx = holdConcurrentContext(t, ctx)
		for i := range holdConcurrentCalls {
			useSeed(t, tm, holdCaseCredential(fmt.Sprintf("c%d", i), "static", credential.FormValue, 1))
		}
		errs := make([]error, holdConcurrentCalls)
		concurrently(holdConcurrentCalls, func(i int) {
			errs[i] = tm.m.Hold(ctx, holdCaseHolder, credential.HoldOptions{OnBehalfOf: "alice"},
				map[string]credential.Use{"a": {Credential: fmt.Sprintf("c%d", i)}})
		})
		for i, err := range errs {
			if err != nil {
				t.Errorf("Hold %d = %v, want nil", i, err)
			}
		}
		var count int64
		err := tm.m.db.WithContext(tm.seeded(t)).Model(&holderRow{}).
			Where("tenant_id = ? AND kind = ? AND id = ?", holdCaseTenant, holdCaseHolder.Kind, holdCaseHolder.ID).
			Count(&count).Error
		if err != nil {
			t.Fatalf("counting the holder rows: %v", err)
		}
		holder, _ := holdCaseReadHolder(t, tm, holdCaseHolder)
		if count != 1 || holder.Sequence != holdConcurrentCalls || holder.OnBehalfOf != "alice" {
			t.Errorf("%d holder rows, the row %+v; want one with sequence %d acting for alice",
				count, holder, holdConcurrentCalls)
		}
		if uses := holdCaseReadUses(t, tm, holdCaseHolder); len(uses) != 1 {
			t.Errorf("use rows = %+v, want the one alias", uses)
		}
	})
}

// TestHoldReinsertsHolderReleasedBeforeItsLock checks, on PostgreSQL, that a
// Hold whose insert of the holder row found the row and did nothing, and which
// then finds the row gone because a Release of the same holder committed before
// Hold locked it, inserts the row again and lands. SQLite is left out: its
// single writer would make the Release wait for Hold's transaction.
func TestHoldReinsertsHolderReleasedBeforeItsLock(t *testing.T) {
	i := slices.IndexFunc(engines, func(e engine) bool { return e.name == "postgres" })
	if i < 0 {
		t.Fatal("the integration build lists no postgres engine")
	}
	tm, ctx := newHoldCaseManager(t, engines[i])
	ctx = holdConcurrentContext(t, ctx)
	useSeed(t, tm,
		holdCaseCredential("c1", "static", credential.FormValue, 1),
		holdCaseCredential("c2", "static", credential.FormValue, 1),
		holdCaseHolderRow(holdCaseHolder, 3, ""),
		useUseRow(holdCaseTenant, holdCaseHolder, "old", "c1"),
	)
	holdCaseOnStatement(t, tm, "FROM "+holdersTable, func(*gorm.DB) error {
		return tm.m.Release(ctx, holdCaseHolder)
	})

	if err := tm.m.Hold(ctx, holdCaseHolder, credential.HoldOptions{}, map[string]credential.Use{
		"a": {Credential: "c2"},
	}); err != nil {
		t.Fatalf("Hold racing a Release of its holder = %v, want nil", err)
	}

	holder, ok := holdCaseReadHolder(t, tm, holdCaseHolder)
	want := holderRow{TenantID: holdCaseTenant, Kind: holdCaseHolder.Kind, ID: holdCaseHolder.ID, Sequence: 1}
	if !ok || !reflect.DeepEqual(holder, want) {
		t.Errorf("holder row = %+v (found %v), want the new row %+v", holder, ok, want)
	}
	wantUses := map[string]useRow{"a": {
		TenantID: holdCaseTenant, HolderKind: holdCaseHolder.Kind, HolderID: holdCaseHolder.ID, Alias: "a",
		CredentialID: "c2", Version: 1,
	}}
	if got := holdCaseReadUses(t, tm, holdCaseHolder); !reflect.DeepEqual(got, wantUses) {
		t.Errorf("use rows = %+v, want %+v", got, wantUses)
	}
}

// TestHoldConcurrentCrossedSetsDoNotDeadlock checks that two holders holding
// the same credentials under crossed aliases, again and again at once, never
// deadlock: the credential rows are locked in ID order.
func TestHoldConcurrentCrossedSetsDoNotDeadlock(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldCaseManager(t, e)
		ctx = holdConcurrentContext(t, ctx)
		useSeed(t, tm,
			holdCaseCredential("c1", "per-holder", credential.FormValue, 1),
			holdCaseCredential("c2", "per-holder", credential.FormValue, 1),
			holdCaseCredential("d1", "dir", credential.FormDirectory, 1),
		)
		user := holdValidationUser()
		sets := [2]struct {
			holder credential.Holder
			first  string
			second string
		}{
			{holdCaseHolder, "c1", "c2"},
			{holdCaseOther, "c2", "c1"},
		}
		errs := make([]error, len(sets))
		concurrently(len(sets), func(i int) {
			s := sets[i]
			for round := range holdConcurrentRounds {
				scope := map[string]string{"round": fmt.Sprint(round)}
				err := tm.m.Hold(ctx, s.holder, credential.HoldOptions{User: user}, map[string]credential.Use{
					"x": {Credential: s.first, Params: scope},
					"y": {Credential: s.second, Params: scope},
					"d": {Credential: "d1"},
				})
				if err != nil {
					errs[i] = fmt.Errorf("round %d: %w", round, err)
					return
				}
			}
		})
		for i, err := range errs {
			if err != nil {
				t.Errorf("holder %d: %v", i, err)
			}
		}
		for _, s := range sets {
			if holder, _ := holdCaseReadHolder(t, tm, s.holder); holder.Sequence != holdConcurrentRounds {
				t.Errorf("sequence of %s = %d, want %d", s.holder.ID, holder.Sequence, holdConcurrentRounds)
			}
		}
	})
}
