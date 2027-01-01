package db

import (
	"database/sql"
	"errors"

	"gorm.io/gorm"
)

const (
	commitOrRollbackCallbackName  = "gorm:commit_or_rollback_transaction"
	cancelAfterTxDoneCallbackName = "db:cancel-after-tx-done"
)

// canceledTxDone keeps the text of the error a default transaction ended with
// and adds the statement context's error to its chain.
type canceledTxDone struct {
	err, cause error
}

func (e *canceledTxDone) Error() string { return e.err.Error() }

func (e *canceledTxDone) Unwrap() []error { return []error{e.err, e.cause} }

// installCanceledTxDone makes a write whose context ended inside GORM's default
// transaction, which database/sql then rolled back itself, report the context's
// error beside the sql.ErrTxDone GORM's COMMIT or ROLLBACK answered. A write that
// failed for another reason before its transaction ended keeps its error as it is.
func installCanceledTxDone(session *gorm.DB) error {
	cb := session.Callback()
	return errors.Join(
		cb.Create().After(commitOrRollbackCallbackName).Register(cancelAfterTxDoneCallbackName, cancelAfterTxDone),
		cb.Update().After(commitOrRollbackCallbackName).Register(cancelAfterTxDoneCallbackName, cancelAfterTxDone),
		cb.Delete().After(commitOrRollbackCallbackName).Register(cancelAfterTxDoneCallbackName, cancelAfterTxDone),
	)
}

func cancelAfterTxDone(tx *gorm.DB) {
	ctxErr := tx.Statement.Context.Err()
	if ctxErr == nil || !errors.Is(tx.Error, sql.ErrTxDone) {
		return
	}
	// GORM joins each error after the first with %v, which keeps only the last
	// one's chain, so only the text shows whether anything else failed.
	if text := tx.Error.Error(); text != sql.ErrTxDone.Error() && text != ctxErr.Error()+"; "+sql.ErrTxDone.Error() {
		return
	}
	if _, wrapped := errors.AsType[*canceledTxDone](tx.Error); wrapped {
		return
	}
	tx.Error = &canceledTxDone{err: tx.Error, cause: ctxErr}
	if tx.Statement.Result != nil {
		tx.Statement.Result.Error = tx.Error
	}
}
