// Package txqueue ties a job's submission to the caller's transaction: the job
// row commits or rolls back with the caller's own statements, and is claimable
// only after the caller commits.
package txqueue

import (
	"errors"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/jobs"
)

// ErrNoTransaction is returned for a session that is not in a transaction: the
// handle itself, a session derived from it outside Transaction or Begin, or a
// transaction whose statement or context is nil.
var ErrNoTransaction = errors.New("txqueue: the session is not in a transaction")

// ErrOtherDatabase is returned for a transaction on a connection pool other
// than the one the database capability delivered.
var ErrOtherDatabase = errors.New("txqueue: the transaction is not on the delivered database")

// Queue is the capability the jobs.db module delivers exclusively.
type Queue interface {
	// EnqueueTx writes one job in tx's own session, under tx's context, and
	// returns its identifier. The row commits or rolls back with tx and is not
	// claimable before tx commits. The tenant comes from tx's context; task
	// validation, handler lookup, running state, idempotency and options follow
	// jobs.Queue.Enqueue. A session that is not in a transaction is
	// ErrNoTransaction, and one not on the delivered pool is ErrOtherDatabase;
	// nothing is written on any error.
	EnqueueTx(tx *gorm.DB, t jobs.Task, opts ...jobs.EnqueueOption) (jobs.JobID, error)
}
