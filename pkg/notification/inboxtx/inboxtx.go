// Package inboxtx is the transactional inbox writer seam: an in-app message
// written inside the caller's database transaction commits or rolls back with
// it. It registers no module; notification.inbox delivers it exclusively.
package inboxtx

import (
	"errors"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/notification"
)

var (
	// ErrNoTransaction reports a session that is not in a transaction: the
	// handle itself, a session derived from it outside Transaction or Begin, or
	// a transaction whose statement or context is nil.
	ErrNoTransaction = errors.New("inboxtx: the session is not in a transaction")
	// ErrOtherDatabase reports a transaction on a connection pool other than the
	// one the database capability delivered. Pools are compared, not the
	// database a connection reaches.
	ErrOtherDatabase = errors.New("inboxtx: the transaction is not on the delivered database")
	// ErrNoOutbox reports an assembly with an event bus and no outbox, where the
	// created event could not follow the caller's commit.
	ErrNoOutbox = errors.New("inboxtx: an event bus is assembled without an outbox, so the created event cannot follow the commit")
)

// Writer writes one in-app message inside the transaction of the write it
// belongs to. It is delivered exclusively by notification.inbox.
type Writer interface {
	// WriteTx writes one message for recipient in tx's own session and under
	// tx's context. The row and its change-log record commit or roll back with
	// tx; WriteTx opens no transaction, takes no other connection and commits
	// nothing. The tenant comes from tx's context, and a context with no tenant
	// is refused and writes nothing. Dedupe, an empty recipient and an empty
	// dedupe key follow notification.Inbox.Write; writing one dedupe key twice
	// in a transaction returns the row the first call wrote.
	//
	// WriteTx refuses, before issuing any statement and writing anything,
	// ErrNoTransaction for tx nil or not in a transaction, ErrOtherDatabase for
	// a transaction on another connection pool (by the criteria of
	// txqueue.Queue.EnqueueTx), notification.ErrInvalidRequest for an empty
	// recipient or dedupe key, an ExpiresAt not later than the write instant or
	// parameters that cannot be encoded, and ErrNoOutbox when an event bus is
	// assembled with no outbox.
	//
	// A new row stages notification.inbox.created through the outbox in tx, to
	// be published after tx commits and never when it rolls back; a repeat of a
	// held dedupe key stages nothing. An assembly with no bus publishes no
	// event. A statement failure is returned to the caller, who rolls back tx:
	// on PostgreSQL the failed statement has already aborted it.
	//
	// Call WriteTx last, just before commit: on PostgreSQL the change-log append
	// holds the stream's counter row until tx ends, and every other inbox write
	// waits for it.
	WriteTx(tx *gorm.DB, recipient string, m notification.Message, dedupeKey string) (notification.Message, error)
}
