package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

// driverName is the database/sql driver every connection this engine opens goes
// through: the pure-Go driver, with its transactions begun and ended here.
const driverName = "speed-db-sqlite"

func init() { sql.Register(driverName, transactionDriver{Driver: registeredDriver()}) }

// registeredDriver is taken from the binding's own registration, so functions a
// host registers with the driver package reach these connections too.
func registeredDriver() driver.Driver {
	pool, err := sql.Open(sqlitedialect.DriverName, "")
	if err != nil {
		panic("db: the SQLite driver is not registered under " + sqlitedialect.DriverName + ": " + err.Error())
	}
	inner := pool.Driver()
	_ = pool.Close()
	return inner
}

// transactionDriver opens connections through the SQLite driver, beginning transactions in the locator's mode. SQLite keeps a transaction open when it refuses to commit it, while database/sql treats Commit as final and returns the connection still inside one; a refused COMMIT is therefore rolled back on its own connection before the connection is released.
type transactionDriver struct{ driver.Driver }

func (d transactionDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.Driver.Open(name)
	if err != nil {
		return nil, err
	}
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		return nil, errors.Join(fmt.Errorf("db: the SQLite driver's connection %T runs no statement "+
			"under a context", conn), conn.Close())
	}
	locator, _ := readLocator(name)
	if _, err := beginStatement(locator, false); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return &transactionConn{Conn: conn, execer: execer, locator: locator, invalid: new(atomic.Bool)}, nil
}

type transactionConn struct {
	driver.Conn
	execer  driver.ExecerContext
	locator sqliteLocator
	invalid *atomic.Bool
	// restoreQueryOnly records that the open read-only transaction turned
	// query_only on and must turn it back off when it ends.
	restoreQueryOnly bool
}

var (
	_ driver.ConnBeginTx        = (*transactionConn)(nil)
	_ driver.ConnPrepareContext = (*transactionConn)(nil)
	_ driver.ExecerContext      = (*transactionConn)(nil)
	_ driver.QueryerContext     = (*transactionConn)(nil)
	_ driver.Pinger             = (*transactionConn)(nil)
	_ driver.Validator          = (*transactionConn)(nil)
)

// IsValid reports whether the connection can be reused. It is false once a
// cleanup ROLLBACK failed other than with no transaction active, because a
// transaction may still be open.
func (c *transactionConn) IsValid() bool {
	return c.invalid == nil || !c.invalid.Load()
}

// Begin is required by driver.Conn; it takes the same path as BeginTx.
func (c *transactionConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

// BeginTx begins a transaction with the statement beginStatement gives, under
// the caller's context: a context that ends during the lock wait ends the wait
// with the context's error and begins no transaction. A connection whose
// query_only is on refuses every BEGIN but a deferred one, so that refusal is
// retried as DEFERRED whatever mode the locator names, unless the context has
// ended. A read-only transaction turns query_only on when the connection's is
// off and restores it at Commit or Rollback.
func (c *transactionConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	statement, err := beginStatement(c.locator, opts.ReadOnly)
	if err != nil {
		return nil, err
	}
	if c.invalid == nil {
		c.invalid = new(atomic.Bool)
	}
	tx := transaction{conn: c}
	if err := tx.begin(ctx, statement); err != nil {
		if statement == deferredBegin || ctx.Err() != nil || !c.queryOnly() {
			return nil, err
		}
		if err := tx.begin(ctx, deferredBegin); err != nil {
			return nil, err
		}
	}
	if opts.ReadOnly && !c.queryOnly() {
		if err := c.setQueryOnly(true); err != nil {
			refusal := fmt.Errorf("db: turning query_only on for a read-only transaction: %w", err)
			if rollbackErr := tx.run(context.Background(), "ROLLBACK"); rollbackErr != nil {
				if c.invalid != nil {
					c.invalid.Store(true)
				}
				return nil, errors.Join(refusal,
					fmt.Errorf("db: rolling back after query_only could not be turned on: %w", rollbackErr))
			}
			return nil, refusal
		}
		c.restoreQueryOnly = true
	}
	return tx, nil
}

// queryOnly reports whether the connection's query_only is on. A connection
// that does not answer is taken for one whose query_only is off.
func (c *transactionConn) queryOnly() bool {
	queryer, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return false
	}
	rows, err := queryer.QueryContext(context.Background(), "PRAGMA query_only", nil)
	if err != nil {
		return false
	}
	defer func() { _ = rows.Close() }()
	value := make([]driver.Value, 1)
	if rows.Next(value) != nil {
		return false
	}
	on, ok := value[0].(int64)
	return ok && on != 0
}

func (c *transactionConn) setQueryOnly(on bool) error {
	statement := "PRAGMA query_only = OFF"
	if on {
		statement = "PRAGMA query_only = ON"
	}
	_, err := c.execer.ExecContext(context.Background(), statement, nil)
	return err
}

func (c *transactionConn) Prepare(query string) (driver.Stmt, error) {
	stmt, err := c.Conn.Prepare(query)
	if err != nil {
		return nil, err
	}
	return wrapPreparedStatement(stmt), nil
}

func (c *transactionConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if preparer, ok := c.Conn.(driver.ConnPrepareContext); ok {
		stmt, err := preparer.PrepareContext(ctx, query)
		if err != nil {
			return nil, err
		}
		return wrapPreparedStatement(stmt), nil
	}
	return c.Prepare(query)
}

func wrapPreparedStatement(stmt driver.Stmt) driver.Stmt {
	if withContext, ok := stmt.(statementWithContext); ok {
		return zeroResultStmt{statementWithContext: withContext}
	}
	return stmt
}

type statementWithContext interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
}

type zeroResultStmt struct{ statementWithContext }

func (s zeroResultStmt) Exec(args []driver.Value) (driver.Result, error) {
	result, err := s.statementWithContext.Exec(args)
	return normalizeResult(result, err)
}

func (s zeroResultStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	result, err := s.statementWithContext.ExecContext(ctx, args)
	return normalizeResult(result, err)
}

func (c *transactionConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	result, err := c.execer.ExecContext(ctx, query, args)
	return normalizeResult(result, err)
}

// normalizeResult replaces the nil driver.Result modernc returns when a text
// executes no statement; database/sql wraps that nil and GORM panics reading
// RowsAffected.
func normalizeResult(result driver.Result, err error) (driver.Result, error) {
	if err != nil || result != nil {
		return result, err
	}
	return zeroResult{}, nil
}

// zeroResult stands in for the nil result modernc returns for a text that
// executes no statement. The old driver exposed the connection's current
// changes() and last_insert_rowid(); a deterministic 0, 0 is accepted instead.
type zeroResult struct{}

func (zeroResult) LastInsertId() (int64, error) { return 0, nil }
func (zeroResult) RowsAffected() (int64, error) { return 0, nil }

func (c *transactionConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if queryer, ok := c.Conn.(driver.QueryerContext); ok {
		return queryer.QueryContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *transactionConn) Ping(ctx context.Context) error {
	if pinger, ok := c.Conn.(driver.Pinger); ok {
		return pinger.Ping(ctx)
	}
	return nil
}

type transaction struct {
	conn *transactionConn
}

// Commit rolls the transaction back when the COMMIT is refused, and reports
// only the refusal: SQLite answers the rollback with "no transaction is active"
// whenever the refusal had already ended the transaction. It restores
// query_only when the transaction turned it on.
func (t transaction) Commit() error {
	err := t.run(context.Background(), "COMMIT")
	if err != nil {
		_ = t.Rollback()
		return err
	}
	return t.restoreQueryOnly()
}

func (t transaction) Rollback() error {
	err := t.run(context.Background(), "ROLLBACK")
	if err != nil && !noTransactionToRollBack(err) && t.conn.invalid != nil {
		t.conn.invalid.Store(true)
	}
	restoreErr := t.restoreQueryOnly()
	switch {
	case restoreErr == nil:
		return err
	case err == nil:
		return restoreErr
	default:
		return errors.Join(err, restoreErr)
	}
}

func (t transaction) restoreQueryOnly() error {
	c := t.conn
	if !c.restoreQueryOnly {
		return nil
	}
	c.restoreQueryOnly = false
	if err := c.setQueryOnly(false); err != nil {
		if c.invalid != nil {
			c.invalid.Store(true)
		}
		return fmt.Errorf("db: turning query_only off after a read-only transaction: %w", err)
	}
	return nil
}

// begin sends BEGIN under ctx and rolls it back on the background context when
// the driver reports the context's error, since the statement may have taken
// effect before the context ended. A ROLLBACK refusing because no transaction is
// active is ignored; any other failure marks the connection invalid and is
// returned joined to the context's error. A context already ended ran no
// statement.
func (t transaction) begin(ctx context.Context, statement string) error {
	ended := ctx.Err() != nil
	err := t.run(ctx, statement)
	if err != nil && !ended && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		if rollbackErr := t.run(context.Background(), "ROLLBACK"); rollbackErr != nil && !noTransactionToRollBack(rollbackErr) {
			t.conn.invalid.Store(true)
			return errors.Join(err, fmt.Errorf("db: rolling back after a context-ended BEGIN: %w", rollbackErr))
		}
	}
	return err
}

// noTransactionToRollBack reports whether err is SQLite's refusal to roll back
// because no transaction is active.
func noTransactionToRollBack(err error) bool {
	var refusal *moderncsqlite.Error
	if !errors.As(err, &refusal) || refusal.Code()&0xff != sqlite3.SQLITE_ERROR {
		return false
	}
	return strings.Contains(refusal.Error(), "no transaction is active")
}

func (t transaction) run(ctx context.Context, statement string) error {
	_, err := t.conn.execer.ExecContext(ctx, statement, nil)
	return err
}
