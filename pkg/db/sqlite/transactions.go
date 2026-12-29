package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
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
	c := &transactionConn{Conn: conn, execer: execer, locator: locator, invalid: new(atomic.Bool)}
	if hooker, ok := conn.(rollbackHooker); ok {
		hooker.RegisterRollbackHook(c.sqliteRolledBack)
	}
	return c, nil
}

// rollbackHooker is the SQLite connection's rollback-hook registration,
// reached by interface assertion because the driver's connection type is
// unexported.
type rollbackHooker interface {
	RegisterRollbackHook(moderncsqlite.RollbackHookFn)
}

type transactionConn struct {
	driver.Conn
	execer  driver.ExecerContext
	locator sqliteLocator
	invalid *atomic.Bool
	// restoreQueryOnly records that the open read-only transaction turned
	// query_only on and must turn it back off when it ends.
	restoreQueryOnly bool
	// txOpen records an explicit transaction this connection returned and has
	// not yet ended through Commit or Rollback.
	txOpen bool
	// txEnded holds the error a call on the transaction fails with once SQLite
	// ended the open transaction on its own.
	txEnded error
	// rollbackHooked records that SQLite's rollback hook fired during the
	// statement in flight.
	rollbackHooked bool
	// ownRollback suppresses the rollback hook while this module sends
	// ROLLBACK itself.
	ownRollback bool
}

var errTransactionEndedBySQLite = errors.New("db: the transaction was ended by SQLite")

// sqliteRolledBack is called by SQLite's rollback hook. A rollback outside an
// open explicit transaction, and one this module issued itself, are not SQLite
// ending a transaction on its own.
func (c *transactionConn) sqliteRolledBack() {
	if c.ownRollback || !c.txOpen {
		return
	}
	c.rollbackHooked = true
}

func (c *transactionConn) statementStarted() {
	c.rollbackHooked = false
}

// statementEnded records that SQLite ended the open transaction on its own
// during the statement that just returned err.
func (c *transactionConn) statementEnded(err error) {
	if !c.rollbackHooked {
		return
	}
	c.rollbackHooked = false
	if !c.txOpen || c.txEnded != nil {
		return
	}
	if err == nil {
		c.txEnded = errTransactionEndedBySQLite
		return
	}
	c.txEnded = fmt.Errorf("db: the transaction was ended by SQLite: %w", err)
}

// refuseEndedTransaction refuses a call on an explicit transaction once SQLite
// ended it on its own, before the call reaches SQLite. A rollback hook fired
// while a result set was being read is settled here, since that statement
// returned before SQLite ended the transaction.
func (c *transactionConn) refuseEndedTransaction() error {
	if c.rollbackHooked {
		c.statementEnded(nil)
	}
	if !c.txOpen || c.txEnded == nil {
		return nil
	}
	return c.txEnded
}

func (c *transactionConn) clearTransaction() {
	c.txOpen = false
	c.txEnded = nil
	c.rollbackHooked = false
}

func (c *transactionConn) finishTransaction() error {
	c.clearTransaction()
	return c.restoreConnectionQueryOnly()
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
	c.txOpen = true
	c.txEnded = nil
	c.rollbackHooked = false
	if opts.ReadOnly && !c.queryOnly() {
		if err := c.setQueryOnly(true); err != nil {
			refusal := fmt.Errorf("db: turning query_only on for a read-only transaction: %w", err)
			rollbackErr := tx.rollbackStatement()
			c.clearTransaction()
			if rollbackErr != nil {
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
	if err := c.refuseEndedTransaction(); err != nil {
		return nil, err
	}
	stmt, err := c.Conn.Prepare(query)
	if err != nil {
		return nil, err
	}
	return wrapPreparedStatement(stmt, c), nil
}

func (c *transactionConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := c.refuseEndedTransaction(); err != nil {
		return nil, err
	}
	if preparer, ok := c.Conn.(driver.ConnPrepareContext); ok {
		stmt, err := preparer.PrepareContext(ctx, query)
		if err != nil {
			return nil, err
		}
		return wrapPreparedStatement(stmt, c), nil
	}
	return c.Prepare(query)
}

func wrapPreparedStatement(stmt driver.Stmt, conn *transactionConn) driver.Stmt {
	if withContext, ok := stmt.(statementWithContext); ok {
		return zeroResultStmt{statementWithContext: withContext, conn: conn}
	}
	return stmt
}

type statementWithContext interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
}

type zeroResultStmt struct {
	statementWithContext
	conn *transactionConn
}

func (s zeroResultStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), namedArguments(args))
}

func (s zeroResultStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if err := s.conn.refuseEndedTransaction(); err != nil {
		return nil, err
	}
	s.conn.statementStarted()
	result, err := s.statementWithContext.ExecContext(ctx, args)
	s.conn.statementEnded(err)
	return normalizeResult(result, err)
}

func (s zeroResultStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), namedArguments(args))
}

// namedArguments numbers positional arguments from 1, the way database/sql
// hands them to the Context methods.
func namedArguments(args []driver.Value) []driver.NamedValue {
	named := make([]driver.NamedValue, len(args))
	for i, arg := range args {
		named[i] = driver.NamedValue{Ordinal: i + 1, Value: arg}
	}
	return named
}

func (s zeroResultStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if err := s.conn.refuseEndedTransaction(); err != nil {
		return nil, err
	}
	s.conn.statementStarted()
	rows, err := s.statementWithContext.QueryContext(ctx, args)
	s.conn.statementEnded(err)
	return s.conn.trackRows(rows, err)
}

func (c *transactionConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.refuseEndedTransaction(); err != nil {
		return nil, err
	}
	c.statementStarted()
	result, err := c.execer.ExecContext(ctx, query, args)
	c.statementEnded(err)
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
	if err := c.refuseEndedTransaction(); err != nil {
		return nil, err
	}
	if queryer, ok := c.Conn.(driver.QueryerContext); ok {
		c.statementStarted()
		rows, err := queryer.QueryContext(ctx, query, args)
		c.statementEnded(err)
		return c.trackRows(rows, err)
	}
	return nil, driver.ErrSkip
}

type trackedRows struct {
	driver.Rows
	conn *transactionConn
}

func (r *trackedRows) Next(dest []driver.Value) error {
	err := r.Rows.Next(dest)
	if err != nil && !errors.Is(err, io.EOF) {
		r.conn.rowsEnded(err)
	}
	return err
}

func (r *trackedRows) Close() error {
	err := r.Rows.Close()
	r.conn.rowsEnded(err)
	return err
}

// rowsEnded records the error the result set returned after SQLite ended the
// open transaction while it was being read.
func (c *transactionConn) rowsEnded(err error) {
	if !c.rollbackHooked {
		return
	}
	c.statementEnded(err)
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
// whenever the refusal had already ended the transaction. Once SQLite ended
// the transaction on its own, Commit refuses without reaching SQLite. It
// restores query_only when the transaction turned it on.
func (t transaction) Commit() error {
	c := t.conn
	if ended := c.refuseEndedTransaction(); ended != nil {
		restoreErr := c.finishTransaction()
		if restoreErr == nil {
			return ended
		}
		return errors.Join(ended, restoreErr)
	}
	err := t.run(context.Background(), "COMMIT")
	if err != nil {
		_ = t.Rollback()
		return err
	}
	return c.finishTransaction()
}

// Rollback ends the transaction. Once SQLite ended it on its own, Rollback
// sends no statement and succeeds, restoring query_only when the transaction
// turned it on.
func (t transaction) Rollback() error {
	c := t.conn
	if c.refuseEndedTransaction() != nil {
		return c.finishTransaction()
	}
	err := t.rollbackStatement()
	if err != nil && !noTransactionToRollBack(err) && c.invalid != nil {
		c.invalid.Store(true)
	}
	restoreErr := c.finishTransaction()
	switch {
	case restoreErr == nil:
		return err
	case err == nil:
		return restoreErr
	default:
		return errors.Join(err, restoreErr)
	}
}

// rollbackStatement sends ROLLBACK on the background context while suppressing
// the rollback hook, which fires for this module's own rollback too.
func (t transaction) rollbackStatement() error {
	c := t.conn
	c.ownRollback = true
	defer func() { c.ownRollback = false }()
	return t.run(context.Background(), "ROLLBACK")
}

func (c *transactionConn) restoreConnectionQueryOnly() error {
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
		if rollbackErr := t.rollbackStatement(); rollbackErr != nil && !noTransactionToRollBack(rollbackErr) {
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
	c := t.conn
	c.statementStarted()
	_, err := c.execer.ExecContext(ctx, statement, nil)
	c.statementEnded(err)
	return err
}
