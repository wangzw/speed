// Package sqlite is the SQLite implementation of the database capability pkg/db
// declares: it binds the pure-Go driver, names the configuration namespace, and
// holds a locator that names a per-connection database to a single connection.
//
// The locator keys this engine commits to, with their defaults, stay the same
// across a change of driver:
//
//   - _busy_timeout: how long a lock wait lasts, in milliseconds. The dialect
//     adds _pragma=busy_timeout(5000) when the locator gives no busy timeout;
//     the driver's _timeout alias and _pragma=busy_timeout(n) both count as
//     giving one.
//   - _journal_mode: SQLite's default, the rollback journal; WAL is not the
//     default. It applies to file databases.
//   - _foreign_keys: SQLite's default, off.
//   - _timezone: UTC. A time.Time written is converted to UTC before it is
//     stored as text in the _time_format, and a time.Time read back is in
//     time.UTC; a different zone named in the locator is honoured. Text
//     already stored with another offset is not rewritten and reads back as
//     the same instant in UTC.
//   - _txlock: how a transaction begins: IMMEDIATE by default, and DEFERRED
//     for a read-only transaction and for a mode=ro locator that names no
//     _txlock.
//   - _time_format: sqlite.
//   - _pragma: passed to SQLite as given.
//
// Each key applies to every connection of the pool, and to every connection
// Open builds, whatever order the locator writes them in. Which value takes
// effect when one setting is given in two spellings at once is outside the
// commitment.
package sqlite

import (
	"errors"

	"gorm.io/gorm"
	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

const (
	// ModuleName is this implementation's name in the registry, its identity in
	// startup diagnostics and enablement lookups. A host that imports both
	// engines names the module to say which one a supplied instance belongs to.
	ModuleName = "db.sqlite"
	// ConfigNamespace is where this implementation's input items are mounted,
	// the module name, disjoint from every other implementation's.
	ConfigNamespace = ModuleName
)

// Dialect is the engine this subpackage delivers, and the name of the
// subdirectory a migration set keeps this engine's files in.
const Dialect = db.SQLite

// Dialector binds the SQLite driver to a connection locator, for pkg/db to open the handle with. A connection outside the assembly is gorm.Open(Dialector(dsn), …) followed by DB(), carrying the same driver and defaults as the delivered connection; the driver's registered name is not part of the API. A locator that puts its connections in shared-cache mode is refused: awaiting a table lock there is not bounded by the busy timeout, and only a context that never ends (no cancellation and no deadline) leaves it unbounded.
func Dialector(dsn string) gorm.Dialector {
	dialector := &sqlitedialect.Dialector{DriverName: driverName, DSN: dsn}
	if sharesCache(dsn) {
		return refusedDialector{Dialector: dialector}
	}
	return dialector
}

var errSharedCache = errors.New("db: SQLite is not opened in shared-cache mode (a file: locator with " +
	"cache=shared): the driver waits for a table lock another connection of the cache holds until that " +
	"connection's transaction ends; the busy timeout does not end that wait, and only the statement's " +
	"context ending does, so only a context that never ends (no cancellation and no deadline) leaves " +
	"it unbounded. An in-memory database " +
	"of the process's own is :memory:, which this module holds to one connection; a database several " +
	"connections share is a file")

// refusedDialector fails at initialisation, before any connection is made.
type refusedDialector struct{ *sqlitedialect.Dialector }

func (refusedDialector) Initialize(*gorm.DB) error { return errSharedCache }

// sharesCache reads the locator the way the driver and SQLite do: a file: URI
// whose last cache parameter is shared, naming anything but a temporary
// database. Outside a file: URI the parameters belong to the driver.
func sharesCache(dsn string) bool {
	l, ok := readLocator(dsn)
	return ok && l.sharedCache && l.name != ""
}

// constraintViolation classifies UNIQUE, PRIMARY KEY and ROWID refusals as a duplicated key and FOREIGN KEY as a foreign key violation; the rowid is classified here because the driver's own GORM translation leaves it out. A foreign key is enforced only where the locator turns it on.
func constraintViolation(err error) error {
	var refusal *moderncsqlite.Error
	if !errors.As(err, &refusal) {
		return nil
	}
	switch refusal.Code() {
	case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, sqlite3.SQLITE_CONSTRAINT_ROWID:
		return gorm.ErrDuplicatedKey
	case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
		return gorm.ErrForeignKeyViolated
	default:
		return nil
	}
}

// busy reports whether the driver error is SQLite giving up waiting for a lock:
// a primary result code of SQLITE_BUSY or SQLITE_LOCKED, every extended code
// included.
func busy(err error) bool {
	var refusal *moderncsqlite.Error
	if !errors.As(err, &refusal) {
		return false
	}
	switch refusal.Code() & 0xff {
	case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
		return true
	default:
		return false
	}
}

func init() { core.ProcessRegistry.Register(Module()) }

// Module is this module's descriptor, exported for registries that do not
// inherit the process-level registrations. It supplies no migration mutex and
// takes the process-exclusive lock on the database file through LockDatabase
// when the exclusive item is enabled.
func Module() core.Module {
	return db.NewModule(db.Spec{
		ModuleName:          ModuleName,
		ConfigNamespace:     ConfigNamespace,
		Dialect:             Dialect,
		Dialector:           Dialector,
		ConstraintViolation: constraintViolation,
		Busy:                busy,
		ConnectionScoped:    connectionScoped,
		Exclusive:           LockDatabase,
	})
}
