// Package db provides database access: the capability modules take up, the resource types they declare migrations and plugins through, and the logic the implementation subpackages share. The calling surface is GORM's *gorm.DB, which this package wraps rather than abstracts.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Dialect names a database engine. The set is closed: each implementation subpackage fixes one value, and a new engine adds a value here beside its subpackage. A value is also the name of a migration set's subdirectory for that engine.
type Dialect string

const (
	// Postgres is PostgreSQL, delivered by pkg/db/postgres.
	Postgres Dialect = "postgres"
	// SQLite is SQLite, delivered by pkg/db/sqlite.
	SQLite Dialect = "sqlite"
)

// MaxBindVariables returns the most values one statement can bind on this
// engine as its driver and server enforce it: 32766 for SQLite, 65535 for
// PostgreSQL. Any other value returns 0. This module does not lower the limit
// on its connections; a host that lowered it uses its own value.
func (d Dialect) MaxBindVariables() int {
	switch d {
	case Postgres:
		return 65535
	case SQLite:
		return 32766
	default:
		return 0
	}
}

// Database is the capability this directory delivers, the handle coming out of
// it through DB. Take it up with core.Resolve[db.Database](reg) and declare the
// dependency as core.Requirement{Token: (*db.Database)(nil)}.
type Database interface {
	// DB returns the handle to the database the configuration names, with
	// every declared plugin and the encryption serializer installed.
	DB() *gorm.DB
	// Dialect reports which engine is behind the handle. Callers writing
	// native SQL branch on it, because placeholder syntax and function names
	// differ between engines.
	Dialect() Dialect
	// BlindIndex returns the deterministic digest of a plaintext, for the column an equality query matches. It is computed over the plaintext as given, with no normalisation, and the caller fills the column: a row written without it is still written, but an equality query against it finds nothing rather than failing. It panics when the instance holds no encryption key.
	BlindIndex(plaintext string) string
	// Open establishes an additional connection to another database, assembled like the delivered handle but carrying no migrations; the caller closes it with Close in its own Close stage. A locator naming a database private to one connection gets a pool of one. A blank locator is refused with ErrConnectFailed, and the attempt is bound to ctx.
	Open(ctx context.Context, dsn string) (*gorm.DB, error)
}

// Close releases a handle's connection pool. It is reentrant: closing an already
// closed handle, or nil, reports no error.
func Close(handle *gorm.DB) error {
	_, err := closePool(handle)
	return err
}

// ConnectionsHeldError reports that the wait of CloseWithin passed while
// connections were still in use.
type ConnectionsHeldError struct {
	// Remaining is the number of connections still open when the wait passed.
	Remaining int
}

// Error names how many connections were still open when the wait passed and
// that they were still in use.
func (e *ConnectionsHeldError) Error() string {
	if e.Remaining == 1 {
		return "db: 1 connection was still in use when the close wait passed"
	}
	return fmt.Sprintf("db: %d connections were still in use when the close wait passed", e.Remaining)
}

// Unwrap returns context.DeadlineExceeded.
func (e *ConnectionsHeldError) Unwrap() error { return context.DeadlineExceeded }

// CloseWithin releases a handle's connection pool and then, when wait is
// positive, waits until no connection of the pool remains open or wait passes.
// It returns nil when every connection closed in time, or a
// *ConnectionsHeldError with the count still open when wait passed; a pool-close
// error is returned or joined with that error. A nil handle returns nil, wait
// zero or negative behaves as Close, and it is reentrant.
func CloseWithin(handle *gorm.DB, wait time.Duration) error {
	if wait <= 0 {
		return Close(handle)
	}
	pool, closeErr := closePool(handle)
	if pool == nil {
		return closeErr
	}
	remaining, passed := waitForPoolDrain(pool, wait)
	if !passed {
		return closeErr
	}
	held := &ConnectionsHeldError{Remaining: remaining}
	if closeErr != nil {
		return errors.Join(held, closeErr)
	}
	return held
}

func closePool(handle *gorm.DB) (*sql.DB, error) {
	if handle == nil {
		return nil, nil
	}
	pool, err := handle.DB()
	if err != nil {
		return nil, fmt.Errorf("db: the handle has no connection pool to close: %w", err)
	}
	if err := pool.Close(); err != nil {
		return pool, fmt.Errorf("db: closing the connection pool failed: %w", err)
	}
	return pool, nil
}

const closeWaitPollInterval = 10 * time.Millisecond

func waitForPoolDrain(pool *sql.DB, wait time.Duration) (remaining int, passed bool) {
	if pool.Stats().OpenConnections == 0 {
		return 0, false
	}
	ticker := time.NewTicker(closeWaitPollInterval)
	defer ticker.Stop()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-ticker.C:
			if pool.Stats().OpenConnections == 0 {
				return 0, false
			}
		case <-timer.C:
			remaining := pool.Stats().OpenConnections
			if remaining == 0 {
				return 0, false
			}
			return remaining, true
		}
	}
}
