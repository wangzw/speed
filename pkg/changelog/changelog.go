// Package changelog declares the change log capability: a module appends
// facts to a named stream inside the transaction that makes its write, and
// other modules read them back by position, in commit order, keeping how far
// they have read in the same transaction as their own writes. The db
// subpackage delivers Log, Positions, Starter, KeyReader and PositionReader
// exclusively.
package changelog

import (
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"
)

// Stream declares one named log and how long its entries are kept. Modules
// declare their streams in core.Module.Resources; stream names are unique
// across the assembly (startup check in changelog.db). A stream with an
// invalid Name or a negative Retention fails startup; the implementing module
// reports the error.
type Stream struct {
	// Name is 1 to 200 bytes of valid UTF-8 without NUL.
	Name string
	// Retention is how long entries are kept; 0 means the entries are never
	// removed by retention. It must not be negative.
	Retention time.Duration
}

// Record is what a writer appends. Kind and Key are the writer's
// classification and subject; the log does not interpret them.
type Record struct {
	Kind string
	// Key is at most 1024 bytes, so that the index the reads by key scan can
	// hold it on every engine; Append refuses a longer one with an error
	// wrapping no sentinel.
	Key    string
	Tenant string          // empty where the writer has no tenant model
	Data   json.RawMessage // a JSON object; nil and zero-length are stored as {}
}

// Entry is an appended record as a reader sees it.
type Entry struct {
	Stream   string
	Position int64 // strictly increasing within a stream, in commit order
	Kind     string
	Key      string
	Tenant   string
	Data     json.RawMessage
	At       time.Time // the database's clock at append, in UTC
}

// Page is one read.
type Page struct {
	Entries []Entry
	// Next is the position the next Read passes as after: the last returned
	// position, or after as read when the page is empty (0 for a negative
	// after). A ReadByKey page works the same way, so an empty one leaves Next
	// below Latest when entries with other keys follow.
	Next int64
	// More reports whether entries follow Next in what the transaction sees,
	// its own appends included; on a ReadByKey page only entries with its key
	// count.
	More bool
	// Floor is the lowest position still kept: Latest+1 once every entry has
	// been removed, 1 when nothing was ever appended or started (Starter). Kept
	// positions are contiguous from Floor to Latest. It is set on every answer,
	// including an ErrBeforeFloor one.
	Floor int64
}

// Log is the capability changelog.db delivers, exclusively. Its methods are
// safe for concurrent use from multiple goroutines.
//
// Append rejects a nil session and a session not in a transaction with
// ErrNoTransaction. Read and Latest accept a session inside or outside a
// transaction, a read-only one included, and reject only nil with that error.
// Append, Read and Latest reject a session on another connection pool with
// ErrOtherDatabase; pools are compared, not the database a connection
// reaches. Append, Read and Latest reject an undeclared stream with
// ErrUnknownStream; Changed returns an already closed channel for one.
type Log interface {
	// Append adds r to stream inside the caller's transaction tx and returns
	// its position; the entry becomes visible to readers when tx commits, and a
	// rolled-back append may have its position reused by the next one. The
	// position is strictly increasing within stream and visible in commit
	// order. Data that is nil or of length 0 is stored as {}; Data that is not
	// a JSON object is refused with an error wrapping no sentinel and nothing is
	// written. At is the database's clock in UTC.
	Append(tx *gorm.DB, stream string, r Record) (int64, error)
	// Read returns entries of stream after position after, oldest first, at
	// most limit. limit below 1 is refused with an error wrapping no sentinel
	// and nothing is read; above 1000 is taken as 1000; after below 0 is taken
	// as 0. Page.Floor is the lowest position still kept: Latest+1 once every
	// entry has been removed, 1 when nothing was ever appended or started
	// (Starter); kept positions are contiguous from Floor to Latest, and Floor
	// is set on every answer
	// including an ErrBeforeFloor one. When after < Floor-1, an entry after it
	// was removed: Read returns no entries and an error wrapping ErrBeforeFloor,
	// with only Floor set on the returned Page (Next and More are zero).
	// after == Floor-1 reads normally. An empty page has Next equal to after as
	// read: 0 for a negative after. A Read sees what its transaction sees, the
	// entries that transaction appended included.
	Read(tx *gorm.DB, stream string, after int64, limit int) (Page, error)
	// Latest returns the highest position of stream that tx sees, its own
	// appends included; in a transaction that appended nothing that is the
	// highest committed position, and it is 0 before the first append or start
	// (Starter). Retention never lowers it.
	Latest(tx *gorm.DB, stream string) (int64, error)
	// Changed returns a channel closed after a commit that appended to stream;
	// a hint only: a lost signal delays a reader and loses no entry.
	Changed(stream string) <-chan struct{}
}

// Positions is the capability changelog.db delivers, exclusively, for readers
// that keep their read position with their own writes. Its methods are safe
// for concurrent use from multiple goroutines.
//
// Claim and Commit reject a nil session and a session not in a transaction
// with ErrNoTransaction, a session on another connection pool (compared by
// pool, not by database) with ErrOtherDatabase, and an undeclared stream with
// ErrUnknownStream.
type Positions interface {
	// Claim locks consumer's position on stream inside tx and returns it, 0
	// when new. An empty consumer is refused with an error wrapping no
	// sentinel.
	Claim(tx *gorm.DB, consumer, stream string) (int64, error)
	// Commit stores pos as consumer's position on stream inside tx. An empty
	// consumer and a negative pos are refused with an error wrapping no
	// sentinel. Commit does not require pos to grow or to stay at or below
	// Latest.
	Commit(tx *gorm.DB, consumer, stream string, pos int64) error
}

// Starter is the capability changelog.db delivers, exclusively, for a host
// that moves a log it already numbers onto a stream and keeps the numbers its
// readers hold. Its methods are safe for concurrent use from multiple
// goroutines.
//
// StartAfter rejects a nil session and a session not in a transaction with
// ErrNoTransaction, a session on another connection pool (compared by pool,
// not by database) with ErrOtherDatabase, and an undeclared stream with
// ErrUnknownStream.
type Starter interface {
	// StartAfter makes after the last position of stream inside tx: once tx
	// commits, Latest is after, Floor is after+1 and the next Append returns
	// after+1, the state of a stream whose first after entries were appended
	// and then all removed by retention, so a Read after a position below
	// after wraps ErrBeforeFloor. It succeeds on a stream that has never been
	// appended to or started (Latest is 0), or when Latest equals after, which
	// changes nothing and returns nil. Every other stream, one whose entries
	// retention removed included, is refused with an error wrapping ErrStarted
	// and is left as it was. A negative after, or one equal to math.MaxInt64,
	// which leaves no position for the next append, is refused with an error
	// wrapping no sentinel. StartAfter takes the stream's counter as Append
	// does, so on one stream it and an Append in another transaction run one
	// after the other, and a rolled-back start leaves the stream as it was.
	StartAfter(tx *gorm.DB, stream string, after int64) error
}

// KeyReader is the capability changelog.db delivers, exclusively, for readers
// that follow the entries of one Key in a stream. Its methods are safe for
// concurrent use from multiple goroutines.
//
// ReadByKey and NewestByKey accept a session inside or outside a transaction,
// a read-only one included, and reject nil with ErrNoTransaction, a session on
// another connection pool (compared by pool, not by database) with
// ErrOtherDatabase, and an undeclared stream with ErrUnknownStream. They
// compare key with Key byte for byte and interpret neither: the empty key
// matches the entries whose Key is empty, and a key that is not valid UTF-8,
// contains a NUL byte or is longer than 1024 bytes, which Append never
// stores, is refused with an error wrapping no sentinel. limit below 1 is
// refused with an error wrapping no sentinel and nothing is read; above 1000
// is taken as 1000.
type KeyReader interface {
	// ReadByKey returns the entries of stream whose Key equals key and whose
	// position is after after, oldest first, at most limit; after below 0 is
	// taken as 0. Positions are the stream's, so the returned ones need not be
	// contiguous. Next is the last returned position, or after as read when the
	// page is empty: an empty page does not move Next to Latest. More reports
	// whether entries with key follow Next. Floor is the stream's and is set on
	// every answer. When after < Floor-1, ReadByKey returns no entries and an
	// error wrapping ErrBeforeFloor, with only Floor set on the returned Page,
	// even when none of the removed entries carried key. A ReadByKey sees what
	// its transaction sees, the entries that transaction appended included.
	ReadByKey(tx *gorm.DB, stream, key string, after int64, limit int) (Page, error)
	// NewestByKey returns the newest entries of stream whose Key equals key,
	// newest first, at most limit, and an empty slice when none matches. It
	// returns only kept entries and never ErrBeforeFloor. It sees what its
	// transaction sees, the entries that transaction appended included.
	NewestByKey(tx *gorm.DB, stream, key string, limit int) ([]Entry, error)
}

// PositionReader is the capability changelog.db delivers, exclusively, for
// code that looks at how far a reader has read without reading for it. Its
// method is safe for concurrent use from multiple goroutines.
//
// Position accepts a session inside or outside a transaction, a read-only one
// included, and rejects nil with ErrNoTransaction, a session on another
// connection pool (compared by pool, not by database) with ErrOtherDatabase,
// and an undeclared stream with ErrUnknownStream.
type PositionReader interface {
	// Position returns the position consumer has stored on stream as tx sees
	// it, 0 when consumer has none there. It creates no row and takes no lock:
	// it does not wait for a Claim held by another transaction and does not
	// see that transaction's uncommitted Commit. An empty consumer, or one that
	// is not valid UTF-8 or contains a NUL byte, is refused with an error
	// wrapping no sentinel.
	Position(tx *gorm.DB, consumer, stream string) (int64, error)
}

var (
	// ErrNoTransaction is returned by Append, StartAfter, Claim and Commit for
	// a nil session or one not in a transaction, and by Read, Latest,
	// ReadByKey, NewestByKey and Position for a nil session.
	ErrNoTransaction = errors.New("changelog: the session is not in a transaction")
	// ErrOtherDatabase is returned by every method that takes a session for a
	// session on a connection pool other than the one changelog.db was
	// delivered on. Pools are compared, not the database a connection reaches:
	// another pool on the same SQLite file is refused too.
	ErrOtherDatabase = errors.New("changelog: the session is not on the delivered database")
	// ErrUnknownStream is returned by every method that returns an error for a
	// stream not declared in the assembly.
	ErrUnknownStream = errors.New("changelog: the stream is not declared")
	// ErrBeforeFloor is returned by Read and ReadByKey when after is below
	// Floor-1, so an entry after it was removed by retention (for ReadByKey, an
	// entry with any Key); the returned Page has only Floor set, which says
	// where the kept entries start.
	ErrBeforeFloor = errors.New("changelog: the position is before the retained entries")
	// ErrStarted is returned by StartAfter for a stream whose Latest is not 0,
	// because it was appended to or started before, when the position asked
	// for is not its Latest.
	ErrStarted = errors.New("changelog: the stream was already appended to or started")
)
