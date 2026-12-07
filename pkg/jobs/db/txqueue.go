package db

import (
	"fmt"
	"reflect"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/jobs"
	"github.com/vislake/speed/pkg/jobs/txqueue"
)

func (q *queue) EnqueueTx(tx *gorm.DB, t jobs.Task, opts ...jobs.EnqueueOption) (jobs.JobID, error) {
	if err := q.judge(tx); err != nil {
		return "", err
	}
	if !q.running.Load() {
		return "", fmt.Errorf("%w: the queue has not started or has stopped", jobs.ErrNotRunning)
	}
	if err := q.validate(t); err != nil {
		return "", err
	}
	// NewDB is load-bearing: it keeps the clauses the caller chained on tx out of
	// the job write and the read-back, while the session stays on tx's connection
	// and context.
	session := tx.Session(&gorm.Session{NewDB: true, Context: tx.Statement.Context})
	return q.enqueue(session, t, opts...)
}

func (q *queue) judge(tx *gorm.DB) error {
	if tx == nil || tx.Statement == nil || tx.Statement.Context == nil {
		return fmt.Errorf("%w: EnqueueTx was handed no session in a transaction", txqueue.ErrNoTransaction)
	}
	committer, ok := tx.Statement.ConnPool.(gorm.TxCommitter)
	if !ok || committer == nil || isNilPointer(committer) {
		return fmt.Errorf("%w: enqueue the job on the session the transaction hands its closure, not on "+
			"the handle the transaction was opened on", txqueue.ErrNoTransaction)
	}
	pool, err := tx.DB()
	if err != nil || pool != q.pool {
		return fmt.Errorf("%w: the queue writes the jobs of the database the database capability "+
			"delivered, and this transaction was begun on another connection pool", txqueue.ErrOtherDatabase)
	}
	return nil
}

func isNilPointer(v any) bool {
	rv := reflect.ValueOf(v)
	return rv.Kind() == reflect.Pointer && rv.IsNil()
}
