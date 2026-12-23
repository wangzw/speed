package db

import (
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
)

func claimInTx(t *testing.T, a *liveAssembly, consumer, stream string) int64 {
	t.Helper()
	var pos int64
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		var err error
		pos, err = a.positions.Claim(tx, consumer, stream)
		return err
	})
	if err != nil {
		t.Fatalf("claiming %q on stream %q: %v", consumer, stream, err)
	}
	return pos
}

func commitInTx(t *testing.T, a *liveAssembly, consumer, stream string, pos int64) {
	t.Helper()
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		return a.positions.Commit(tx, consumer, stream, pos)
	})
	if err != nil {
		t.Fatalf("committing %d for %q on stream %q: %v", pos, consumer, stream, err)
	}
}

// TestClaimAndCommit covers new and existing consumer rows, overwrites and plain-argument refusals.
func TestClaimAndCommit(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))

	if got := claimInTx(t, a, "reader.one", "s"); got != 0 {
		t.Errorf("the first Claim returned %d, want 0", got)
	}
	if got := claimInTx(t, a, "reader.one", "s"); got != 0 {
		t.Errorf("Claim before any Commit returned %d, want 0", got)
	}

	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		pos, err := a.positions.Claim(tx, "reader.one", "s")
		if err != nil {
			return err
		}
		if pos != 0 {
			t.Errorf("Claim in the writing transaction returned %d, want 0", pos)
		}
		return a.positions.Commit(tx, "reader.one", "s", 5)
	})
	if err != nil {
		t.Fatalf("claiming and committing 5: %v", err)
	}
	if got := claimInTx(t, a, "reader.one", "s"); got != 5 {
		t.Errorf("Claim after Commit(5) returned %d, want 5", got)
	}

	commitInTx(t, a, "reader.two", "s", 8)
	if got := claimInTx(t, a, "reader.two", "s"); got != 8 {
		t.Errorf("Claim after Commit without Claim returned %d, want 8", got)
	}

	commitInTx(t, a, "reader.one", "s", 2)
	if got := claimInTx(t, a, "reader.one", "s"); got != 2 {
		t.Errorf("Commit(2) after position 5 gave Claim %d, want 2", got)
	}
	commitInTx(t, a, "reader.one", "s", 999)
	if got := claimInTx(t, a, "reader.one", "s"); got != 999 {
		t.Errorf("Commit(999) past Latest gave Claim %d, want 999", got)
	}
	commitInTx(t, a, "reader.one", "s", 0)
	if got := claimInTx(t, a, "reader.one", "s"); got != 0 {
		t.Errorf("Commit(0) gave Claim %d, want 0", got)
	}

	rolled := errors.New("roll back the claim")
	err = a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if _, claimErr := a.positions.Claim(tx, "reader.rolled", "s"); claimErr != nil {
			return claimErr
		}
		if commitErr := a.positions.Commit(tx, "reader.rolled", "s", 4); commitErr != nil {
			return commitErr
		}
		return rolled
	})
	if !errors.Is(err, rolled) {
		t.Fatalf("the rolled-back claim returned %v", err)
	}
	if got := claimInTx(t, a, "reader.rolled", "s"); got != 0 {
		t.Errorf("Claim after a rolled-back Claim and Commit returned %d, want 0", got)
	}

	err = a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if _, claimErr := a.positions.Claim(tx, "", "s"); claimErr == nil {
			t.Error("Claim with an empty consumer returned no error")
		} else {
			assertPlainError(t, claimErr, "Claim with an empty consumer")
		}
		if commitErr := a.positions.Commit(tx, "", "s", 1); commitErr == nil {
			t.Error("Commit with an empty consumer returned no error")
		} else {
			assertPlainError(t, commitErr, "Commit with an empty consumer")
		}
		if commitErr := a.positions.Commit(tx, "reader.three", "s", -1); commitErr == nil {
			t.Error("Commit with a negative position returned no error")
		} else {
			assertPlainError(t, commitErr, "Commit with a negative position")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("running the refusal transaction: %v", err)
	}
	if got := claimInTx(t, a, "reader.three", "s"); got != 0 {
		t.Errorf("Claim after the refused Commit returned %d, want 0", got)
	}
}
