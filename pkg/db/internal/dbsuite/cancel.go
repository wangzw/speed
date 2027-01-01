package dbsuite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
)

type cancelPoint struct {
	t           *testing.T
	beforeWrite bool
	cancel      context.CancelFunc
}

// CanceledBeforeCommit holds a handle an engine's module delivered to reporting the cancellation of a write GORM wraps in its default transaction when the statement's context ends between the BEGIN and the COMMIT and database/sql has already rolled the transaction back: whether the write ran or was refused for the cancellation, the error matches both context.Canceled and sql.ErrTxDone, its text still says sql.ErrTxDone's, and the row is not written. The caller then claims the failed statements its log holds, which must be none. wait bounds each wait for database/sql to finish the transaction, and the caller scales it. The case leaves two callbacks registered on the handle, inert outside it.
func CanceledBeforeCommit(t *testing.T, handle *gorm.DB, wait time.Duration) {
	t.Helper()
	if err := handle.Exec("CREATE TABLE canceled_rows (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table the case writes into: %v", err)
	}
	var armed atomic.Pointer[cancelPoint]
	cancelAt := func(beforeWrite bool) func(tx *gorm.DB) {
		return func(tx *gorm.DB) {
			point := armed.Load()
			if point == nil || point.beforeWrite != beforeWrite || tx.Statement.Table != "canceled_rows" {
				return
			}
			point.cancel()
			AwaitRollback(point.t, tx, wait)
		}
	}
	cb := handle.Callback().Create()
	if err := errors.Join(
		cb.After("gorm:begin_transaction").Before("gorm:create").
			Register("dbsuite:cancel-before-create", cancelAt(true)),
		cb.After("gorm:create").Before("gorm:commit_or_rollback_transaction").
			Register("dbsuite:cancel-after-create", cancelAt(false)),
	); err != nil {
		t.Fatalf("registering the callbacks that cancel the write: %v", err)
	}
	for _, c := range []struct {
		name        string
		beforeWrite bool
	}{
		{"after the write ran, so the COMMIT finds the transaction over", false},
		{"before the write ran, so the write is refused and the ROLLBACK finds the transaction over", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			armed.Store(&cancelPoint{t: t, beforeWrite: c.beforeWrite, cancel: cancel})
			defer armed.Store(nil)
			got := handle.WithContext(ctx).Table("canceled_rows").Create(map[string]any{"id": 1}).Error
			if !errors.Is(got, context.Canceled) || !errors.Is(got, sql.ErrTxDone) {
				t.Errorf("the write canceled inside its transaction gave %v, want an error matching both "+
					"context.Canceled and sql.ErrTxDone", got)
			}
			if got != nil && !strings.Contains(got.Error(), sql.ErrTxDone.Error()) {
				t.Errorf("the write canceled inside its transaction reads %q, want its text to still say %q",
					got, sql.ErrTxDone)
			}
			var rows int64
			if err := handle.Raw("SELECT count(*) FROM canceled_rows").Scan(&rows).Error; err != nil {
				t.Fatalf("reading the table after the canceled write: %v", err)
			}
			if rows != 0 {
				t.Errorf("the table holds %d rows after the canceled write, want its transaction rolled back", rows)
			}
		})
	}
}

// AwaitRollback is called from a callback of a statement running in the transaction GORM opened around it, after the statement's context ended, and returns once database/sql has finished that transaction, so the COMMIT or ROLLBACK GORM asks for next answers sql.ErrTxDone. It fails t when the statement runs on no *sql.Tx or the transaction is not over within wait, a bound the caller scales.
func AwaitRollback(t *testing.T, tx *gorm.DB, wait time.Duration) {
	t.Helper()
	held, ok := tx.Statement.ConnPool.(*sql.Tx)
	if !ok {
		t.Errorf("the statement runs on %T, want the *sql.Tx GORM opened around it", tx.Statement.ConnPool)
		return
	}
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		_, err := held.ExecContext(context.Background(), "SELECT 1")
		if errors.Is(err, sql.ErrTxDone) {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Errorf("database/sql had not finished the transaction %v after its context ended; the last "+
				"probe answered %v", wait, err)
			return
		}
	}
}
