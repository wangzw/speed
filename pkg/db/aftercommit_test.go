package db_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/internal/dbsuite"
	"github.com/vislake/speed/pkg/log"
)

const panicValue = "the function gave up"

func onEveryEngine(t *testing.T, run func(t *testing.T, f dbsuite.Fixture, handle *gorm.DB)) {
	t.Helper()
	for _, f := range dbsuite.Fixtures(t) {
		t.Run(f.Dialect, func(t *testing.T) {
			run(t, f, openWithRows(t, f))
		})
	}
}

func openWithRows(t *testing.T, f dbsuite.Fixture) *gorm.DB {
	t.Helper()
	handle := f.Open(t)
	if err := handle.Exec("CREATE TABLE after_commit_rows (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table the case writes into: %v", err)
	}
	return handle
}

func insertRow(tx *gorm.DB, id int) error {
	return tx.Exec("INSERT INTO after_commit_rows (id) VALUES (?)", id).Error
}

func countRows(t *testing.T, handle *gorm.DB, id int) int64 {
	t.Helper()
	var n int64
	if err := handle.Raw("SELECT count(*) FROM after_commit_rows WHERE id = ?", id).Scan(&n).Error; err != nil {
		t.Errorf("reading row %d: %v", id, err)
	}
	return n
}

type ranLog struct {
	mu  sync.Mutex
	ran []string
}

func (r *ranLog) mark(name string) func(context.Context) {
	return func(context.Context) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.ran = append(r.ran, name)
	}
}

func (r *ranLog) names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ran)
}

func register(t *testing.T, ctx context.Context, fn func(context.Context)) {
	t.Helper()
	if err := db.AfterCommit(ctx, fn); err != nil {
		t.Fatalf("registering a function inside the transaction: %v", err)
	}
}

func requireRefused(t *testing.T, ctx context.Context, where string) {
	t.Helper()
	err := db.AfterCommit(ctx, func(context.Context) {
		t.Errorf("a function registered %s ran", where)
	})
	if !errors.Is(err, db.ErrNoAfterCommit) {
		t.Errorf("registering a function %s answered %v, want ErrNoAfterCommit", where, err)
	}
}

func requireRan(t *testing.T, ran *ranLog, when string, want ...string) {
	t.Helper()
	if got := ran.names(); !slices.Equal(got, want) {
		t.Errorf("%s the functions that ran are %q, want %q", when, got, want)
	}
}

type capturedRecords struct {
	mu      sync.Mutex
	records []slog.Record
}

func (c *capturedRecords) Enabled(context.Context, slog.Level) bool { return true }

func (c *capturedRecords) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, r.Clone())
	return nil
}

func (c *capturedRecords) WithAttrs([]slog.Attr) slog.Handler { return c }

func (c *capturedRecords) WithGroup(string) slog.Handler { return c }

func requireOnePanicRecord(t *testing.T, c *capturedRecords) {
	t.Helper()
	c.mu.Lock()
	records := slices.Clone(c.records)
	c.mu.Unlock()
	if len(records) != 1 {
		t.Fatalf("the context's logger received %d record(s), want the one for the panic", len(records))
	}
	record := records[0]
	if record.Level != slog.LevelError {
		t.Errorf("the panic was logged at %v, want ERROR", record.Level)
	}
	attrs := map[string]string{}
	record.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	if attrs["panic"] != panicValue {
		t.Errorf("the record's panic attribute is %q, want %q", attrs["panic"], panicValue)
	}
	if attrs["stack"] == "" {
		t.Errorf("the record carries no stack: %v", attrs)
	}
}

// TestTransactRunsAfterCommitFunctionsInOrderAfterTheCommit checks that the registered functions
// run once each, in registration order, after the commit and before Transact returns, reading the
// committed row through the same handle.
func TestTransactRunsAfterCommitFunctionsInOrderAfterTheCommit(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, _ dbsuite.Fixture, handle *gorm.DB) {
		var ran ranLog
		seen := int64(-1)
		err := db.Transact(t.Context(), handle, func(ctx context.Context, tx *gorm.DB) error {
			if err := insertRow(tx, 1); err != nil {
				return err
			}
			first := ran.mark("first")
			register(t, ctx, func(ctx context.Context) {
				first(ctx)
				seen = countRows(t, handle, 1)
				requireRefused(t, ctx, "from a function running after the commit")
			})
			register(t, ctx, ran.mark("second"))
			requireRan(t, &ran, "before the commit")
			return nil
		})
		if err != nil {
			t.Fatalf("Transact: %v", err)
		}
		requireRan(t, &ran, "when Transact returned", "first", "second")
		if seen != 1 {
			t.Errorf("the first function read %d committed row(s) through the handle, want 1", seen)
		}
	})
}

// TestTransactDropsAfterCommitFunctionsOnRollback checks that a transaction whose function fails
// or panics runs none of its functions and refuses registration once it has ended.
func TestTransactDropsAfterCommitFunctionsOnRollback(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, _ dbsuite.Fixture, handle *gorm.DB) {
		t.Run("the function returns an error", func(t *testing.T) {
			var ran ranLog
			var captured context.Context
			refusal := errors.New("the write is refused")
			err := db.Transact(t.Context(), handle, func(ctx context.Context, tx *gorm.DB) error {
				captured = ctx
				if err := insertRow(tx, 1); err != nil {
					return err
				}
				register(t, ctx, ran.mark("dropped"))
				return refusal
			})
			if !errors.Is(err, refusal) {
				t.Fatalf("Transact answered %v, want the function's error", err)
			}
			requireRan(t, &ran, "after the rollback")
			if n := countRows(t, handle, 1); n != 0 {
				t.Errorf("the rolled-back row is there %d time(s)", n)
			}
			requireRefused(t, captured, "after the transaction rolled back")
		})
		t.Run("the function panics", func(t *testing.T) {
			var ran ranLog
			var captured context.Context
			recovered := func() (value any) {
				defer func() { value = recover() }()
				_ = db.Transact(t.Context(), handle, func(ctx context.Context, tx *gorm.DB) error {
					captured = ctx
					if err := insertRow(tx, 2); err != nil {
						return err
					}
					register(t, ctx, ran.mark("dropped"))
					panic(panicValue)
				})
				return nil
			}()
			if recovered != panicValue {
				t.Fatalf("Transact passed on %v, want the function's panic", recovered)
			}
			requireRan(t, &ran, "after the panic")
			if n := countRows(t, handle, 2); n != 0 {
				t.Errorf("the row of the panicked transaction is there %d time(s)", n)
			}
			requireRefused(t, captured, "after the transaction panicked")
		})
	})
}

// TestTransactDropsAfterCommitFunctionsWhenTheCommitIsRefused checks that a commit the database
// refuses, over a deferred foreign key, runs none of the registered functions.
func TestTransactDropsAfterCommitFunctionsWhenTheCommitIsRefused(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, f dbsuite.Fixture, handle *gorm.DB) {
		schema := []string{
			"CREATE TABLE commit_owners (id INTEGER PRIMARY KEY)",
			"CREATE TABLE commit_pets (id INTEGER PRIMARY KEY, " +
				"owner_id INTEGER REFERENCES commit_owners (id) DEFERRABLE INITIALLY DEFERRED)",
		}
		if f.Dialect == string(db.SQLite) {
			// The fixture holds its pool to one connection, so the pragma holds for the case.
			schema = append([]string{"PRAGMA foreign_keys = ON"}, schema...)
		}
		for _, statement := range schema {
			if err := handle.Exec(statement).Error; err != nil {
				t.Fatalf("preparing the refused commit: %v", err)
			}
		}
		var ran ranLog
		var captured context.Context
		early := errors.New("a statement was refused before the commit")
		err := db.Transact(t.Context(), handle, func(ctx context.Context, tx *gorm.DB) error {
			captured = ctx
			if err := tx.Exec("INSERT INTO commit_pets (id, owner_id) VALUES (1, 999)").Error; err != nil {
				return fmt.Errorf("%w: %w", early, err)
			}
			register(t, ctx, ran.mark("dropped"))
			return nil
		})
		switch {
		case errors.Is(err, early):
			t.Fatal(err)
		case err == nil:
			t.Fatal("the commit the database was to refuse went through")
		}
		requireRan(t, &ran, "after the refused commit")
		requireRefused(t, captured, "after the database refused the commit")
	})
}

// TestANestedTransactRunsItsFunctionsAfterTheOutermostCommit checks that a Transact nested in
// another, whether it finds the outer scope through its context or through the transaction's
// statement context, runs nothing when it returns and hands its functions to the outermost commit
// in registration order.
func TestANestedTransactRunsItsFunctionsAfterTheOutermostCommit(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, _ dbsuite.Fixture, handle *gorm.DB) {
		var ran ranLog
		err := db.Transact(t.Context(), handle, func(ctx context.Context, tx *gorm.DB) error {
			register(t, ctx, ran.mark("outer before"))
			if err := db.Transact(ctx, tx, func(ctx context.Context, tx *gorm.DB) error {
				if err := insertRow(tx, 1); err != nil {
					return err
				}
				register(t, ctx, ran.mark("inner through the context"))
				return nil
			}); err != nil {
				return err
			}
			if err := db.Transact(t.Context(), tx, func(ctx context.Context, _ *gorm.DB) error {
				register(t, ctx, ran.mark("inner through the handle"))
				return nil
			}); err != nil {
				return err
			}
			requireRan(t, &ran, "before the outermost commit")
			register(t, ctx, ran.mark("outer after"))
			return nil
		})
		if err != nil {
			t.Fatalf("Transact: %v", err)
		}
		requireRan(t, &ran, "after the outermost commit",
			"outer before", "inner through the context", "inner through the handle", "outer after")
		if n := countRows(t, handle, 1); n != 1 {
			t.Errorf("the nested write is there %d time(s), want once", n)
		}
	})
}

// TestARolledBackSavepointDropsOnlyItsOwnFunctions checks that a nested Transact that fails drops
// its own functions and writes while the outer transaction's functions run after its commit.
func TestARolledBackSavepointDropsOnlyItsOwnFunctions(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, _ dbsuite.Fixture, handle *gorm.DB) {
		var ran ranLog
		refusal := errors.New("the nested write is refused")
		err := db.Transact(t.Context(), handle, func(ctx context.Context, tx *gorm.DB) error {
			if err := insertRow(tx, 1); err != nil {
				return err
			}
			register(t, ctx, ran.mark("outer before"))
			nested := db.Transact(ctx, tx, func(ctx context.Context, tx *gorm.DB) error {
				if err := insertRow(tx, 2); err != nil {
					return err
				}
				register(t, ctx, ran.mark("rolled back"))
				return refusal
			})
			if !errors.Is(nested, refusal) {
				return fmt.Errorf("the nested Transact answered %w, want its function's error", nested)
			}
			register(t, ctx, ran.mark("outer after"))
			return nil
		})
		if err != nil {
			t.Fatalf("Transact: %v", err)
		}
		requireRan(t, &ran, "after the outer commit", "outer before", "outer after")
		if kept, dropped := countRows(t, handle, 1), countRows(t, handle, 2); kept != 1 || dropped != 0 {
			t.Errorf("the outer row is there %d time(s) and the rolled-back one %d, want 1 and 0", kept, dropped)
		}
	})
}

// TestAnOuterRollbackDropsTheFunctionsOfACompletedInnerTransact checks that the functions a nested
// Transact handed up are dropped when the outer transaction rolls back.
func TestAnOuterRollbackDropsTheFunctionsOfACompletedInnerTransact(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, _ dbsuite.Fixture, handle *gorm.DB) {
		var ran ranLog
		var inner context.Context
		refusal := errors.New("the outer write is refused")
		err := db.Transact(t.Context(), handle, func(ctx context.Context, tx *gorm.DB) error {
			register(t, ctx, ran.mark("outer"))
			if err := db.Transact(ctx, tx, func(ctx context.Context, tx *gorm.DB) error {
				inner = ctx
				register(t, ctx, ran.mark("inner"))
				return insertRow(tx, 1)
			}); err != nil {
				return err
			}
			return refusal
		})
		if !errors.Is(err, refusal) {
			t.Fatalf("Transact answered %v, want the outer function's error", err)
		}
		requireRan(t, &ran, "after the outer rollback")
		if n := countRows(t, handle, 1); n != 0 {
			t.Errorf("the nested write outlived the outer rollback %d time(s)", n)
		}
		requireRefused(t, inner, "on the nested scope after the outer rollback")
	})
}

// TestATransactOnAnotherHandleRunsAtItsOwnCommit checks that a Transact on a handle outside any
// transaction is a transaction of its own, whose functions run at its own commit whatever becomes
// of the transaction around it.
func TestATransactOnAnotherHandleRunsAtItsOwnCommit(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, f dbsuite.Fixture, handle *gorm.DB) {
		other := openWithRows(t, f)
		var ran ranLog
		refusal := errors.New("the outer write is refused")
		err := db.Transact(t.Context(), handle, func(ctx context.Context, _ *gorm.DB) error {
			register(t, ctx, ran.mark("outer"))
			if err := db.Transact(ctx, other, func(ctx context.Context, tx *gorm.DB) error {
				register(t, ctx, ran.mark("other"))
				return insertRow(tx, 1)
			}); err != nil {
				return err
			}
			requireRan(t, &ran, "after the other handle's commit", "other")
			return refusal
		})
		if !errors.Is(err, refusal) {
			t.Fatalf("Transact answered %v, want the outer function's error", err)
		}
		requireRan(t, &ran, "after the outer rollback", "other")
		if n := countRows(t, other, 1); n != 1 {
			t.Errorf("the other handle's row is there %d time(s), want once", n)
		}
	})
}

// TestATransactInsideAForeignTransactionRefusesRegistration checks that a Transact nested in a
// transaction it did not begin, or in one of another handle than its context's scope, refuses
// registration rather than attaching it to a transaction that will not run it.
func TestATransactInsideAForeignTransactionRefusesRegistration(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, f dbsuite.Fixture, handle *gorm.DB) {
		t.Run("GORM began the outer transaction", func(t *testing.T) {
			err := handle.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
				return db.Transact(t.Context(), tx, func(ctx context.Context, _ *gorm.DB) error {
					requireRefused(t, ctx, "in a transaction GORM began")
					return nil
				})
			})
			if err != nil {
				t.Fatalf("the transactions failed: %v", err)
			}
		})
		t.Run("the context carries another handle's scope", func(t *testing.T) {
			other := openWithRows(t, f)
			var ran ranLog
			err := db.Transact(t.Context(), other, func(ctx context.Context, _ *gorm.DB) error {
				register(t, ctx, ran.mark("other"))
				return handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					return db.Transact(ctx, tx, func(ctx context.Context, _ *gorm.DB) error {
						requireRefused(t, ctx, "in a transaction of another handle than the context's scope")
						return nil
					})
				})
			})
			if err != nil {
				t.Fatalf("the transactions failed: %v", err)
			}
			requireRan(t, &ran, "after both commits", "other")
		})
	})
}

// TestATransactInsideAGORMTransactionJoinsThePendingOfItsContext checks that a Transact nested in
// a transaction GORM began under a WithAfterCommit context joins that Pending: a savepoint that
// succeeds hands its functions to the Pending, one that fails drops its functions with its writes,
// and nothing runs before the holder runs the Pending.
func TestATransactInsideAGORMTransactionJoinsThePendingOfItsContext(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, _ dbsuite.Fixture, handle *gorm.DB) {
		var ran ranLog
		ctx, pending := db.WithAfterCommit(t.Context())
		refusal := errors.New("the nested write is refused")
		err := handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := db.Transact(ctx, tx, func(ctx context.Context, tx *gorm.DB) error {
				register(t, ctx, ran.mark("joined"))
				return insertRow(tx, 1)
			}); err != nil {
				return err
			}
			nested := db.Transact(ctx, tx, func(ctx context.Context, tx *gorm.DB) error {
				if err := insertRow(tx, 2); err != nil {
					return err
				}
				register(t, ctx, ran.mark("dropped"))
				return refusal
			})
			if !errors.Is(nested, refusal) {
				return fmt.Errorf("the failing nested Transact answered %w, want its function's error", nested)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("the GORM transaction: %v", err)
		}
		requireRan(t, &ran, "when the GORM transaction returned")
		pending.Run(ctx)
		requireRan(t, &ran, "after the Pending ran", "joined")
		if kept, dropped := countRows(t, handle, 1), countRows(t, handle, 2); kept != 1 || dropped != 0 {
			t.Errorf("the joined row is there %d time(s) and the rolled-back one %d, want 1 and 0", kept, dropped)
		}
	})
}

// TestTransactOnAPinnedSessionRunsAfterCommitFunctions checks that a Transact on a session
// Connection pinned runs its functions after the commit, reading the committed row on that
// session.
func TestTransactOnAPinnedSessionRunsAfterCommitFunctions(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, _ dbsuite.Fixture, handle *gorm.DB) {
		var ran ranLog
		seen := int64(-1)
		err := db.Connection(t.Context(), handle, time.Minute, func(session *gorm.DB) error {
			if err := db.Transact(t.Context(), session, func(ctx context.Context, tx *gorm.DB) error {
				if err := insertRow(tx, 1); err != nil {
					return err
				}
				pinned := ran.mark("pinned")
				register(t, ctx, func(ctx context.Context) {
					pinned(ctx)
					seen = countRows(t, session, 1)
				})
				return nil
			}); err != nil {
				return err
			}
			requireRan(t, &ran, "when Transact returned on the pinned session", "pinned")
			return nil
		})
		if err != nil {
			t.Fatalf("Connection: %v", err)
		}
		if seen != 1 {
			t.Errorf("the function read %d committed row(s) on the pinned session, want 1", seen)
		}
	})
}

// TestTransactLogsAFailedAfterCommitFunctionAndReturnsNil checks that a function panicking after
// the commit is logged as one Error record through the context's logger, that the functions after
// it still run, and that Transact returns nil.
func TestTransactLogsAFailedAfterCommitFunctionAndReturnsNil(t *testing.T) {
	onEveryEngine(t, func(t *testing.T, _ dbsuite.Fixture, handle *gorm.DB) {
		records := &capturedRecords{}
		ctx := log.WithLogger(t.Context(), slog.New(records))
		var ran ranLog
		err := db.Transact(ctx, handle, func(ctx context.Context, tx *gorm.DB) error {
			if err := insertRow(tx, 1); err != nil {
				return err
			}
			register(t, ctx, ran.mark("before"))
			register(t, ctx, func(context.Context) { panic(panicValue) })
			register(t, ctx, ran.mark("after"))
			return nil
		})
		if err != nil {
			t.Fatalf("Transact answered %v although the transaction committed", err)
		}
		requireRan(t, &ran, "past the panicking function", "before", "after")
		requireOnePanicRecord(t, records)
	})
}

// TestAfterCommitWithoutAScopeAnswersErrNoAfterCommit checks that a registration no scope will run
// is refused with ErrNoAfterCommit, and that a nil function is no work.
func TestAfterCommitWithoutAScopeAnswersErrNoAfterCommit(t *testing.T) {
	t.Run("a context with no scope", func(t *testing.T) {
		requireRefused(t, t.Context(), "on a context with no scope")
	})
	t.Run("a scope that was run", func(t *testing.T) {
		ctx, pending := db.WithAfterCommit(t.Context())
		pending.Run(ctx)
		requireRefused(t, ctx, "after Run")
	})
	t.Run("a scope that was discarded", func(t *testing.T) {
		ctx, pending := db.WithAfterCommit(t.Context())
		register(t, ctx, func(context.Context) { t.Error("a function of a discarded scope ran") })
		pending.Discard()
		pending.Run(ctx)
		requireRefused(t, ctx, "after Discard")
	})
	t.Run("from a function the scope runs", func(t *testing.T) {
		ctx, pending := db.WithAfterCommit(t.Context())
		var answered error
		register(t, ctx, func(ctx context.Context) {
			answered = db.AfterCommit(ctx, func(context.Context) {})
		})
		pending.Run(ctx)
		if !errors.Is(answered, db.ErrNoAfterCommit) {
			t.Errorf("registering from a function the scope runs answered %v, want ErrNoAfterCommit", answered)
		}
	})
	t.Run("a nil function", func(t *testing.T) {
		if err := db.AfterCommit(t.Context(), nil); err != nil {
			t.Errorf("registering a nil function answered %v, want nil: it is no work", err)
		}
	})
}

// TestPendingRunsEveryFunctionOnceAndLogsAPanic checks that Run runs every registered function
// once, in registration order, logs a panicking one as an Error record and goes on, runs nothing
// when called again, and takes registrations from several goroutines.
func TestPendingRunsEveryFunctionOnceAndLogsAPanic(t *testing.T) {
	t.Run("in order, past a panic, once", func(t *testing.T) {
		records := &capturedRecords{}
		ctx, pending := db.WithAfterCommit(log.WithLogger(t.Context(), slog.New(records)))
		var ran ranLog
		register(t, ctx, ran.mark("first"))
		register(t, ctx, func(context.Context) { panic(panicValue) })
		register(t, ctx, ran.mark("third"))
		pending.Run(ctx)
		pending.Run(ctx)
		requireRan(t, &ran, "after two runs", "first", "third")
		requireOnePanicRecord(t, records)
	})
	t.Run("registrations from several goroutines", func(t *testing.T) {
		ctx, pending := db.WithAfterCommit(t.Context())
		var ran ranLog
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				if err := db.AfterCommit(ctx, ran.mark(fmt.Sprint(i))); err != nil {
					t.Errorf("registering from goroutine %d: %v", i, err)
				}
			})
		}
		wg.Wait()
		pending.Run(ctx)
		got := ran.names()
		slices.Sort(got)
		if want := []string{"0", "1", "2", "3", "4", "5", "6", "7"}; !slices.Equal(got, want) {
			t.Errorf("the functions that ran are %q, want each of %q once", got, want)
		}
	})
}
