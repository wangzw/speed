package db

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db/internal/dbsuite"
)

func txDoneHandle(t *testing.T, rec *recordingHandler) *gorm.DB {
	t.Helper()
	handle := loggingOn(t, rec, notSlow)
	if err := installCanceledTxDone(handle); err != nil {
		t.Fatalf("installing the callbacks under test: %v", err)
	}
	return handle
}

func registerCreateHook(t *testing.T, handle *gorm.DB, after, before string, fn func(*gorm.DB)) {
	t.Helper()
	if err := handle.Callback().Create().After(after).Before(before).Register("db:test-hook", fn); err != nil {
		t.Fatalf("registering the test's callback: %v", err)
	}
}

func assertOneFailure(t *testing.T, rec *recordingHandler, classes string) {
	t.Helper()
	records := rec.written()
	if len(records) != 1 || records[0].Message != "statement failed" || records[0].Level != slog.LevelError {
		t.Fatalf("the write was logged as %d records, want one statement failed record:\n%s", len(records),
			everythingOf(records))
	}
	if got, _ := textOf(attributesOf(t, records[0]), "classes"); got != classes {
		t.Errorf("the failed statement carries the classes %q, want %q", got, classes)
	}
}

// TestCancelAfterTxDoneLeavesALiveContextsErrorAlone checks that sql.ErrTxDone from a default
// transaction something else finished, on a context that has not ended, stays a plain failure.
func TestCancelAfterTxDoneLeavesALiveContextsErrorAlone(t *testing.T) {
	rec := &recordingHandler{}
	handle := txDoneHandle(t, rec)
	registerCreateHook(t, handle, "gorm:create", commitOrRollbackCallbackName, func(tx *gorm.DB) {
		held, ok := tx.Statement.ConnPool.(*sql.Tx)
		if !ok {
			t.Errorf("the write runs on %T, want the *sql.Tx GORM opened around it", tx.Statement.ConnPool)
			return
		}
		if err := held.Rollback(); err != nil {
			t.Errorf("rolling the transaction back under the write: %v", err)
		}
	})

	err := handle.Create(&loggedEntry{Value: "tx-done-live"}).Error
	if !errors.Is(err, sql.ErrTxDone) || errors.Is(err, context.Canceled) {
		t.Errorf("the write gave %v, want sql.ErrTxDone without context.Canceled", err)
	}
	if _, wrapped := errors.AsType[*canceledTxDone](err); wrapped {
		t.Errorf("the write on a live context gave %v wrapped as a cancellation", err)
	}
	assertOneFailure(t, rec, "")
}

// TestCancelAfterTxDoneLeavesAnEarlierFailureAlone checks that a write refused for another reason
// stays a failure when its context ends before the ROLLBACK and the ROLLBACK answers sql.ErrTxDone.
func TestCancelAfterTxDoneLeavesAnEarlierFailureAlone(t *testing.T) {
	rec := &recordingHandler{}
	handle := txDoneHandle(t, rec)
	if err := handle.Create(&loggedEntry{Value: "tx-done-taken"}).Error; err != nil {
		t.Fatalf("writing the row the refused write collides with: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	registerCreateHook(t, handle, "gorm:create", commitOrRollbackCallbackName, func(tx *gorm.DB) {
		cancel()
		dbsuite.AwaitRollback(t, tx, coretest.Scale(3*time.Second))
	})

	err := handle.WithContext(ctx).Create(&loggedEntry{Value: "tx-done-taken"}).Error
	if !errors.Is(err, sql.ErrTxDone) || errors.Is(err, context.Canceled) {
		t.Errorf("the refused write gave %v, want sql.ErrTxDone without context.Canceled", err)
	}
	assertOneFailure(t, rec, "")
}

// TestCancelAfterTxDoneLeavesAFailureAddedBeforeTheEndAlone checks that a failure another callback
// adds just before the default transaction ends stays a failure when the context ends as well.
func TestCancelAfterTxDoneLeavesAFailureAddedBeforeTheEndAlone(t *testing.T) {
	rec := &recordingHandler{}
	handle := txDoneHandle(t, rec)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	registerCreateHook(t, handle, "gorm:create", commitOrRollbackCallbackName, func(tx *gorm.DB) {
		_ = tx.AddError(errors.New("the audit row was refused"))
		cancel()
		dbsuite.AwaitRollback(t, tx, coretest.Scale(3*time.Second))
	})

	err := handle.WithContext(ctx).Create(&loggedEntry{Value: "tx-done-audited"}).Error
	if !errors.Is(err, sql.ErrTxDone) || errors.Is(err, context.Canceled) {
		t.Errorf("the write whose callback failed gave %v, want sql.ErrTxDone without context.Canceled", err)
	}
	assertOneFailure(t, rec, "")
}

// TestCancelAfterTxDoneLeavesACommittedWriteAlone checks that a write whose context ends only once
// its default transaction has committed reports success.
func TestCancelAfterTxDoneLeavesACommittedWriteAlone(t *testing.T) {
	rec := &recordingHandler{}
	handle := txDoneHandle(t, rec)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	registerCreateHook(t, handle, commitOrRollbackCallbackName, cancelAfterTxDoneCallbackName, func(*gorm.DB) {
		cancel()
	})

	if err := handle.WithContext(ctx).Create(&loggedEntry{Value: "tx-done-kept"}).Error; err != nil {
		t.Errorf("the committed write gave %v, want no error", err)
	}
	var rows int64
	if err := handle.Model(&loggedEntry{}).Where("value = ?", "tx-done-kept").Count(&rows).Error; err != nil {
		t.Fatalf("reading the table back: %v", err)
	}
	if rows != 1 {
		t.Errorf("the table holds %d rows of the committed write, want 1", rows)
	}
	if records := rec.written(); len(records) != 0 {
		t.Errorf("the committed write was logged as %d records, want none:\n%s", len(records), everythingOf(records))
	}
}

// deadlineAtWill ends when its case chooses and then reports context.DeadlineExceeded, as a context
// whose deadline passed does; a real deadline would race the BEGIN it has to follow.
type deadlineAtWill struct{ context.Context }

func (c deadlineAtWill) Err() error {
	if c.Context.Err() != nil {
		return context.DeadlineExceeded
	}
	return nil
}

// TestCancelAfterTxDoneCarriesAnExceededDeadlineAsAFailure checks that a write whose deadline passes
// inside its default transaction reports context.DeadlineExceeded beside sql.ErrTxDone and stays
// logged as a failure of that class.
func TestCancelAfterTxDoneCarriesAnExceededDeadlineAsAFailure(t *testing.T) {
	rec := &recordingHandler{}
	handle := txDoneHandle(t, rec)
	inner, end := context.WithCancel(t.Context())
	defer end()
	registerCreateHook(t, handle, "gorm:create", commitOrRollbackCallbackName, func(tx *gorm.DB) {
		end()
		dbsuite.AwaitRollback(t, tx, coretest.Scale(3*time.Second))
	})

	err := handle.WithContext(deadlineAtWill{inner}).Create(&loggedEntry{Value: "tx-done-late"}).Error
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, sql.ErrTxDone) {
		t.Errorf("the write gave %v, want an error matching both context.DeadlineExceeded and sql.ErrTxDone", err)
	}
	assertOneFailure(t, rec, context.DeadlineExceeded.Error())
}
