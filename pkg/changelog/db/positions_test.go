package db

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	speeddb "github.com/vislake/speed/pkg/db"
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

func position(t *testing.T, a *liveAssembly, consumer, stream string) int64 {
	t.Helper()
	pos, err := a.reader.Position(a.database.DB(), consumer, stream)
	if err != nil {
		t.Fatalf("Position(%q, %q): %v", consumer, stream, err)
	}
	return pos
}

func countPositionRows(t *testing.T, a *liveAssembly) int64 {
	t.Helper()
	var n int64
	if err := a.database.DB().Raw(`SELECT count(*) FROM ` + positionsTable).Row().Scan(&n); err != nil {
		t.Fatalf("counting the position rows: %v", err)
	}
	return n
}

// TestPositionReadsWithoutCreatingARow checks Position returns the stored position, 0 for a reader
// with none, and the transaction's own uncommitted Commit, and leaves the position rows as it found
// them.
func TestPositionReadsWithoutCreatingARow(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}, changelog.Stream{Name: "t"}))
	if got := position(t, a, "reader.one", "s"); got != 0 {
		t.Errorf("Position of a reader that never claimed is %d, want 0", got)
	}
	if n := countPositionRows(t, a); n != 0 {
		t.Errorf("Position of a reader that never claimed left %d position rows, want none", n)
	}

	commitInTx(t, a, "reader.one", "s", 5)
	if got := position(t, a, "reader.one", "s"); got != 5 {
		t.Errorf("Position after Commit(5) is %d, want 5", got)
	}
	if got := position(t, a, "reader.two", "s"); got != 0 {
		t.Errorf("Position of another reader is %d, want 0", got)
	}
	if got := position(t, a, "reader.one", "t"); got != 0 {
		t.Errorf("Position of the reader on another stream is %d, want 0", got)
	}
	if n := countPositionRows(t, a); n != 1 {
		t.Errorf("the position rows number %d after one Commit and the reads, want 1", n)
	}

	rolled := errors.New("roll back the commit")
	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		if commitErr := a.positions.Commit(tx, "reader.one", "s", 9); commitErr != nil {
			return commitErr
		}
		if pos, readErr := a.reader.Position(tx, "reader.one", "s"); readErr != nil || pos != 9 {
			t.Errorf("Position inside the committing transaction is %d, %v, want 9, nil", pos, readErr)
		}
		if got := position(t, a, "reader.one", "s"); got != 5 {
			t.Errorf("Position outside the open transaction is %d, want the committed 5", got)
		}
		return rolled
	})
	if !errors.Is(err, rolled) {
		t.Fatalf("the rolled-back commit returned %v", err)
	}
	if got := position(t, a, "reader.one", "s"); got != 5 {
		t.Errorf("Position after the rolled-back Commit(9) is %d, want 5", got)
	}
}

// TestPositionRunsInAReadOnlyTransactionAndOutsideOne checks Position in a read-only transaction,
// which SQLite refuses writes in, on the delivered handle, on a session derived from it and on
// db.Connection's session.
func TestPositionRunsInAReadOnlyTransactionAndOutsideOne(t *testing.T) {
	a := startAssembly(t, sqliteSpec(changelog.Stream{Name: "s"}))
	commitInTx(t, a, "reader.one", "s", 3)

	err := a.database.DB().WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		for _, c := range []struct {
			consumer string
			want     int64
		}{
			{"reader.one", 3},
			{"reader.new", 0},
		} {
			if pos, readErr := a.reader.Position(tx, c.consumer, "s"); readErr != nil || pos != c.want {
				t.Errorf("Position of %s in a read-only transaction is %d, %v, want %d, nil", c.consumer, pos,
					readErr, c.want)
			}
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("running a read-only transaction: %v", err)
	}
	if n := countPositionRows(t, a); n != 1 {
		t.Errorf("the position rows number %d after the reads, want 1", n)
	}

	handle := a.database.DB().WithContext(t.Context())
	for _, c := range []struct {
		what    string
		session *gorm.DB
	}{
		{"the delivered handle", handle},
		{"a session derived from the delivered handle", handle.Session(&gorm.Session{})},
	} {
		if pos, readErr := a.reader.Position(c.session, "reader.one", "s"); readErr != nil || pos != 3 {
			t.Errorf("Position on %s is %d, %v, want 3, nil", c.what, pos, readErr)
		}
	}
	err = speeddb.Connection(t.Context(), a.database.DB(), time.Second, func(session *gorm.DB) error {
		if pos, readErr := a.reader.Position(session, "reader.one", "s"); readErr != nil || pos != 3 {
			t.Errorf("Position via db.Connection is %d, %v, want 3, nil", pos, readErr)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("running through db.Connection on the delivered pool: %v", err)
	}
}

// TestPositionRefusesBadArguments checks nil, another pool, an undeclared stream and a bad consumer
// are refused, with 0 and no statement sent.
func TestPositionRefusesBadArguments(t *testing.T) {
	spec := quietSpec(filepath.Join(t.TempDir(), "changelog.db"), changelog.Stream{Name: "s"})
	a := startAssembly(t, spec)
	b := startAssembly(t, spec)
	marked, statements := countMarkedStatements(t, a.database, b.database)
	handle := a.database.DB().WithContext(marked)

	if pos, err := a.reader.Position(nil, "c", "s"); !errors.Is(err, changelog.ErrNoTransaction) || pos != 0 {
		t.Errorf("Position(nil) gave %d, %v, want 0 and ErrNoTransaction", pos, err)
	}
	other := b.database.DB().WithContext(marked)
	if pos, err := a.reader.Position(other, "c", "s"); !errors.Is(err, changelog.ErrOtherDatabase) || pos != 0 {
		t.Errorf("Position on another assembly's handle gave %d, %v, want 0 and ErrOtherDatabase", pos, err)
	}
	err := speeddb.Connection(marked, b.database.DB(), time.Second, func(session *gorm.DB) error {
		if pos, readErr := a.reader.Position(session, "c", "s"); !errors.Is(readErr, changelog.ErrOtherDatabase) ||
			pos != 0 {
			t.Errorf("Position via another pool's db.Connection gave %d, %v, want 0 and ErrOtherDatabase", pos,
				readErr)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("running through db.Connection on another pool: %v", err)
	}
	if pos, err := a.reader.Position(handle, "c", "missing"); !errors.Is(err, changelog.ErrUnknownStream) ||
		pos != 0 {
		t.Errorf("Position on an undeclared stream gave %d, %v, want 0 and ErrUnknownStream", pos, err)
	}
	for _, consumer := range []string{"", "nul\x00inside", "bad\xffutf8"} {
		pos, err := a.reader.Position(handle, consumer, "s")
		assertPlainError(t, err, fmt.Sprintf("Position with consumer %q", consumer))
		if pos != 0 {
			t.Errorf("Position with consumer %q returned %d beside its error, want 0", consumer, pos)
		}
		if !containsAll(err.Error(), "s", "consumer") {
			t.Errorf("Position refused consumer %q with %q, want the error to name the stream and the consumer",
				consumer, err)
		}
	}
	if n := statements.Load(); n != 0 {
		t.Errorf("the refused Position calls sent %d statements, want none", n)
	}

	if _, err := a.reader.Position(handle, "c", "s"); err != nil {
		t.Errorf("Position on the delivered handle gave %v, want success", err)
	}
	if statements.Load() == 0 {
		t.Error("the statement counter saw no statement of an accepted Position, so it shows nothing of the refusals")
	}
}
