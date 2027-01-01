package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	moderncsqlite "modernc.org/sqlite"

	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

// TestBeginStatementReadsTheLocatorTheWayTheDriverDocumentsIt pins the mode a transaction on each
// locator begins in: IMMEDIATE unless the locator's _txlock names another — the first one.
func TestBeginStatementReadsTheLocatorTheWayTheDriverDocumentsIt(t *testing.T) {
	cases := []struct {
		dsn       string
		readOnly  bool
		statement string
	}{
		{"/var/lib/app/app.db", false, "BEGIN IMMEDIATE"},
		{":memory:", false, "BEGIN IMMEDIATE"},
		{"", false, "BEGIN IMMEDIATE"},
		{"/var/lib/app/app.db?_pragma=foreign_keys(1)", false, "BEGIN IMMEDIATE"},
		{"/var/lib/app/app.db?_txlock=deferred", false, "BEGIN DEFERRED"},
		{"/var/lib/app/app.db?_txlock=Exclusive", false, "BEGIN EXCLUSIVE"},
		{"/var/lib/app/app.db?_txlock=immediate", false, "BEGIN IMMEDIATE"},
		{"file:/var/lib/app/app.db?_txlock=deferred", false, "BEGIN DEFERRED"},
		// The driver reads the first _txlock the query gives.
		{"/var/lib/app/app.db?_txlock=deferred&_txlock=exclusive", false, "BEGIN DEFERRED"},
		// Modernc honours _txlock beside _time_format, and this reading reads it whichever way.
		{"/var/lib/app/app.db?_time_format=sqlite&_txlock=deferred", false, "BEGIN DEFERRED"},
		// A file: URI whose last mode is ro never writes.
		{"file:/var/lib/app/app.db?mode=ro", false, "BEGIN DEFERRED"},
		{"file:/var/lib/app/app.db?mode=ro&mode=rw", false, "BEGIN IMMEDIATE"},
		{"file:/var/lib/app/app.db?mode=rw&mode=ro", false, "BEGIN DEFERRED"},
		{"file:/var/lib/app/app.db#?mode=ro", false, "BEGIN IMMEDIATE"},
		{"file:/var/lib/app/app.db?mode=ro&_txlock=immediate", false, "BEGIN IMMEDIATE"},
		{"/var/lib/app/app.db?mode=ro", false, "BEGIN IMMEDIATE"},
		{"/var/lib/app/app.db", true, "BEGIN DEFERRED"},
		{"/var/lib/app/app.db?_txlock=exclusive", true, "BEGIN DEFERRED"},
	}
	for _, c := range cases {
		l, _ := readLocator(c.dsn)
		got, err := beginStatement(l, c.readOnly)
		if err != nil || got != c.statement {
			t.Errorf("beginStatement(%q, read-only %v) = %q, %v, want %q", c.dsn, c.readOnly, got, err, c.statement)
		}
	}
	l, _ := readLocator("/var/lib/app/app.db?_time_format=sqlite&_txlock=eventually")
	if _, err := beginStatement(l, false); err == nil || !strings.Contains(err.Error(), "_txlock") {
		t.Errorf("a _txlock the driver does not know gave %v, want it refused", err)
	}
}

const (
	holdsNothing   = "nothing"
	holdsWriteLock = "the write lock"
	holdsExclusive = "the database"
)

// TestATransactionBeginsInTheModeItsLocatorGives holds a transaction begun through this engine's
// driver to the lock it holds from its first statement on.
func TestATransactionBeginsInTheModeItsLocatorGives(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name, parameters string
		options          *sql.TxOptions
		holds            string
	}{
		{"a locator naming no mode", "", nil, holdsWriteLock},
		{"a locator setting other parameters", "?_pragma=foreign_keys(1)", nil, holdsWriteLock},
		{"a locator naming deferred", "?_txlock=deferred", nil, holdsNothing},
		{"a locator naming exclusive", "?_txlock=exclusive", nil, holdsExclusive},
		{"deferred beside _time_format", "?_time_format=sqlite&_txlock=deferred", nil, holdsNothing},
		{"exclusive beside _time_format", "?_time_format=sqlite&_txlock=exclusive", nil, holdsExclusive},
		{"a transaction begun read-only", "", &sql.TxOptions{ReadOnly: true}, holdsNothing},
		{"a locator turning query_only on", "?_pragma=query_only(1)", nil, holdsNothing},
		{"query_only beside exclusive", "?_pragma=query_only(1)&_txlock=exclusive", nil, holdsNothing},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := filepath.Join(dir, strings.Repeat("x", i+1)+".db")
			if got := observeBegin(t, file, file+c.parameters, c.options); got != c.holds {
				t.Errorf("a transaction on %q holds %s once begun, want %s", c.parameters, got, c.holds)
			}
		})
	}
	file := filepath.Join(dir, "read-only.db")
	if got := observeBegin(t, file, "file:"+file+"?mode=ro", nil); got != holdsNothing {
		t.Errorf("a transaction on a read-only locator holds %s once begun, want %s", got, holdsNothing)
	}
}

func observeBegin(t *testing.T, file, dsn string, options *sql.TxOptions) string {
	t.Helper()
	ctx := context.Background()
	observer, err := sql.Open(driverName, file+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatalf("opening the observer on %s: %v", file, err)
	}
	t.Cleanup(func() { _ = observer.Close() })
	observer.SetMaxOpenConns(1)
	if _, err = observer.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS observed (id INTEGER)"); err != nil {
		t.Fatalf("creating the table on %s: %v", file, err)
	}
	pool, err := sql.Open(driverName, dsn)
	if err != nil {
		t.Fatalf("opening %q: %v", dsn, err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	tx, err := pool.BeginTx(ctx, options)
	if err != nil {
		t.Fatalf("beginning a transaction on %q: %v", dsn, err)
	}
	defer func() { _ = tx.Rollback() }()

	var rows int64
	if err = observer.QueryRowContext(ctx, "SELECT count(*) FROM observed").Scan(&rows); err != nil {
		if !strings.Contains(err.Error(), "SQLITE_BUSY") {
			t.Fatalf("reading beside the transaction on %q: %v", dsn, err)
		}
		return holdsExclusive
	}
	if _, err = observer.ExecContext(ctx, "INSERT INTO observed (id) VALUES (1)"); err != nil {
		if !strings.Contains(err.Error(), "SQLITE_BUSY") {
			t.Fatalf("writing beside the transaction on %q: %v", dsn, err)
		}
		return holdsWriteLock
	}
	return holdsNothing
}

// TestABeginRefusedTheWriteLockIsReported holds the DEFERRED begin to the connections whose
// query_only is on.
func TestABeginRefusedTheWriteLockIsReported(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "held.db")
	holder, err := sql.Open(driverName, file)
	if err != nil {
		t.Fatalf("opening the holder on %s: %v", file, err)
	}
	t.Cleanup(func() { _ = holder.Close() })
	if _, err = holder.ExecContext(ctx, "CREATE TABLE held (id INTEGER)"); err != nil {
		t.Fatalf("creating the table on %s: %v", file, err)
	}
	held, err := holder.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("taking the write lock on %s: %v", file, err)
	}
	defer func() { _ = held.Rollback() }()

	pool, err := sql.Open(driverName, file+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatalf("opening the pool on %s: %v", file, err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	tx, err := pool.BeginTx(ctx, nil)
	if err == nil {
		_ = tx.Rollback()
		t.Fatal("a transaction began while another connection held the write lock, want the BEGIN refused")
	}
	if !strings.Contains(err.Error(), "SQLITE_BUSY") {
		t.Errorf("the refused BEGIN gave %v, want SQLite's SQLITE_BUSY", err)
	}
}

type queryCall struct {
	query string
	ctx   context.Context
}

type stubConn struct {
	statements []string
	contexts   []context.Context
	queries    []queryCall
	refused    error
	// onBegin, when set, runs as a successful BEGIN IMMEDIATE finishes: the
	// BEGIN then reports the context's error with its transaction open, as the
	// SQLite driver does when the context ends as the statement ends.
	onBegin func()
	// onDeferred, when set, does the same for the DEFERRED retry.
	onDeferred  func()
	rollbackErr error
	open        bool
}

func (*stubConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (*stubConn) Close() error                        { return nil }
func (*stubConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c *stubConn) ExecContext(ctx context.Context, statement string, _ []driver.NamedValue) (driver.Result, error) {
	c.statements = append(c.statements, statement)
	c.contexts = append(c.contexts, ctx)
	switch statement {
	case "BEGIN IMMEDIATE":
		if c.onBegin != nil {
			c.open = true
			c.onBegin()
			return nil, ctx.Err()
		}
		if c.refused != nil {
			return nil, c.refused
		}
		c.open = true
	case deferredBegin:
		if c.onDeferred != nil {
			c.open = true
			c.onDeferred()
			return nil, ctx.Err()
		}
		c.open = true
	case "ROLLBACK":
		c.open = false
		if c.rollbackErr != nil {
			return nil, c.rollbackErr
		}
	}
	return driver.RowsAffected(0), nil
}

type answeringConn struct {
	*stubConn
	values []driver.Value
	err    error
}

func (c answeringConn) QueryContext(ctx context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.queries = append(c.queries, queryCall{query: query, ctx: ctx})
	if c.err != nil {
		return nil, c.err
	}
	return &stubRows{values: c.values}, nil
}

type stubRows struct {
	values []driver.Value
	read   bool
}

func (*stubRows) Columns() []string { return []string{"query_only"} }
func (*stubRows) Close() error      { return nil }

func (r *stubRows) Next(dest []driver.Value) error {
	if r.read || len(r.values) == 0 {
		return io.EOF
	}
	r.read = true
	copy(dest, r.values)
	return nil
}

// TestARefusedBeginIsRetriedOnlyWhenTheConnectionSaysQueryOnlyIsOn holds the fallback for a BEGIN
// SQLite refused to the connection's answer about query_only.
func TestARefusedBeginIsRetriedOnlyWhenTheConnectionSaysQueryOnlyIsOn(t *testing.T) {
	refused := errors.New("attempt to write a readonly database (8)")
	locator, _ := readLocator("")
	cases := []struct {
		name           string
		answer         func(*stubConn) driver.Conn
		wantStatements []string
		wantRefused    bool
	}{
		{
			name:           "a connection that answers no query",
			answer:         func(c *stubConn) driver.Conn { return c },
			wantStatements: []string{"BEGIN IMMEDIATE"},
			wantRefused:    true,
		},
		{
			name: "a connection whose query fails",
			answer: func(c *stubConn) driver.Conn {
				return answeringConn{stubConn: c, err: errors.New("the pragma could not be read")}
			},
			wantStatements: []string{"BEGIN IMMEDIATE"},
			wantRefused:    true,
		},
		{
			name:           "a connection that reads no row",
			answer:         func(c *stubConn) driver.Conn { return answeringConn{stubConn: c} },
			wantStatements: []string{"BEGIN IMMEDIATE"},
			wantRefused:    true,
		},
		{
			name: "a connection that answers something other than a number",
			answer: func(c *stubConn) driver.Conn {
				return answeringConn{stubConn: c, values: []driver.Value{"on"}}
			},
			wantStatements: []string{"BEGIN IMMEDIATE"},
			wantRefused:    true,
		},
		{
			name: "a connection that answers off",
			answer: func(c *stubConn) driver.Conn {
				return answeringConn{stubConn: c, values: []driver.Value{int64(0)}}
			},
			wantStatements: []string{"BEGIN IMMEDIATE"},
			wantRefused:    true,
		},
		{
			name: "a connection that answers on",
			answer: func(c *stubConn) driver.Conn {
				return answeringConn{stubConn: c, values: []driver.Value{int64(1)}}
			},
			wantStatements: []string{"BEGIN IMMEDIATE", "BEGIN DEFERRED"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stub := &stubConn{refused: refused}
			conn := c.answer(stub)
			wrapped := transactionConn{Conn: conn, execer: conn.(driver.ExecerContext), locator: locator}
			if _, err := wrapped.BeginTx(context.Background(), driver.TxOptions{}); c.wantRefused {
				if !errors.Is(err, refused) {
					t.Errorf("beginning the transaction gave %v, want the refusal of the BEGIN", err)
				}
			} else if err != nil {
				t.Errorf("beginning the transaction gave %v, want the DEFERRED BEGIN to run it", err)
			}
			if !slices.Equal(stub.statements, c.wantStatements) {
				t.Errorf("the connection ran %v, want %v", stub.statements, c.wantStatements)
			}
		})
	}
}

type beginContextKey struct{}

// TestABeginPassesTheCallersContextToItsStatements checks that BeginTx runs
// both the first BEGIN and its DEFERRED retry under the caller's context, while
// the query_only probe keeps the background context.
func TestABeginPassesTheCallersContextToItsStatements(t *testing.T) {
	refused := errors.New("attempt to write a readonly database (8)")
	locator, _ := readLocator("")
	stub := &stubConn{refused: refused}
	conn := answeringConn{stubConn: stub, values: []driver.Value{int64(1)}}
	wrapped := transactionConn{Conn: conn, execer: conn, locator: locator}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), beginContextKey{}, "caller"))
	defer cancel()
	if _, err := wrapped.BeginTx(ctx, driver.TxOptions{}); err != nil {
		t.Fatalf("beginning the transaction gave %v, want the DEFERRED retry to run it", err)
	}
	wantStatements := []string{"BEGIN IMMEDIATE", "BEGIN DEFERRED"}
	if !slices.Equal(stub.statements, wantStatements) {
		t.Fatalf("the connection ran %v, want %v", stub.statements, wantStatements)
	}
	for i, got := range stub.contexts {
		if got != ctx {
			t.Errorf("statement %q ran under context %v, want the caller's context", stub.statements[i], got)
		}
	}
	if len(stub.queries) != 1 || stub.queries[0].query != "PRAGMA query_only" {
		t.Fatalf("the connection was asked %v, want one PRAGMA query_only probe", stub.queries)
	}
	if got := stub.queries[0].ctx; got != context.Background() {
		t.Errorf("the query_only probe ran under context %v, want context.Background()", got)
	}
}

// endingContext is a context whose Done channel a test closes with a chosen
// error, so a statement can see the context end as it finishes.
type endingContext struct {
	context.Context
	done chan struct{}
	err  error
}

func newEndingContext() *endingContext {
	return &endingContext{Context: context.Background(), done: make(chan struct{})}
}

func (c *endingContext) Done() <-chan struct{} { return c.done }

func (c *endingContext) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

func (c *endingContext) end(err error) {
	c.err = err
	close(c.done)
}

// TestABeginEndedByTheContextRollsBackTheStatementThatRan checks that a BEGIN
// that took effect but reports the context's error is rolled back on the
// background context before BeginTx returns: the caller gets the context's
// error with no transaction, the connection holds no transaction and the
// query_only probe does not run.
func TestABeginEndedByTheContextRollsBackTheStatementThatRan(t *testing.T) {
	locator, _ := readLocator("")
	for _, endedWith := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(endedWith.Error(), func(t *testing.T) {
			ctx := newEndingContext()
			stub := &stubConn{onBegin: func() { ctx.end(endedWith) }}
			conn := answeringConn{stubConn: stub, values: []driver.Value{int64(1)}}
			wrapped := transactionConn{Conn: conn, execer: conn, locator: locator}
			tx, err := wrapped.BeginTx(ctx, driver.TxOptions{})
			if !errors.Is(err, endedWith) {
				t.Fatalf("beginning the transaction gave %v, want %v", err, endedWith)
			}
			if tx != nil {
				t.Errorf("beginning the transaction returned the transaction %T with %v, want none", tx, err)
			}
			if want := []string{"BEGIN IMMEDIATE", "ROLLBACK"}; !slices.Equal(stub.statements, want) {
				t.Errorf("the connection ran %v, want %v", stub.statements, want)
			}
			if len(stub.contexts) != 2 || stub.contexts[0] != ctx || stub.contexts[1] != context.Background() {
				t.Errorf("the statements ran under contexts %v, want the caller's context for BEGIN and context.Background() for ROLLBACK", stub.contexts)
			}
			if stub.open {
				t.Error("the connection still holds a transaction after BeginTx returned the context's error")
			}
			if len(stub.queries) != 0 {
				t.Errorf("the connection was asked %v, want no query_only probe after a context-ended BEGIN", stub.queries)
			}
		})
	}
}

// TestADeferredRetryEndedByTheContextRollsBackTheStatementThatRan checks that a
// DEFERRED retry that took effect but reports the context's error is rolled back
// on the background context, returning the context's error and no transaction.
func TestADeferredRetryEndedByTheContextRollsBackTheStatementThatRan(t *testing.T) {
	refused := errors.New("attempt to write a readonly database (8)")
	locator, _ := readLocator("")
	for _, endedWith := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(endedWith.Error(), func(t *testing.T) {
			ctx := newEndingContext()
			stub := &stubConn{
				refused:    refused,
				onDeferred: func() { ctx.end(endedWith) },
			}
			conn := answeringConn{stubConn: stub, values: []driver.Value{int64(1)}}
			wrapped := transactionConn{Conn: conn, execer: conn, locator: locator}
			if ctx.Err() != nil {
				t.Fatalf("the caller's context ended before the DEFERRED retry: %v", ctx.Err())
			}
			tx, err := wrapped.BeginTx(ctx, driver.TxOptions{})
			if !errors.Is(err, endedWith) {
				t.Fatalf("beginning the transaction gave %v, want %v", err, endedWith)
			}
			if tx != nil {
				t.Errorf("beginning the transaction returned the transaction %T with %v, want none", tx, err)
			}
			wantStatements := []string{"BEGIN IMMEDIATE", "BEGIN DEFERRED", "ROLLBACK"}
			if !slices.Equal(stub.statements, wantStatements) {
				t.Errorf("the connection ran %v, want %v", stub.statements, wantStatements)
			}
			wantContexts := []context.Context{ctx, ctx, context.Background()}
			if len(stub.contexts) != len(wantContexts) {
				t.Fatalf("the statements ran under %d contexts, want %d", len(stub.contexts), len(wantContexts))
			}
			for i, want := range wantContexts {
				if stub.contexts[i] != want {
					t.Errorf("%s ran under context %v, want %v", stub.statements[i], stub.contexts[i], want)
				}
			}
			if stub.open {
				t.Error("the connection still holds a transaction after the DEFERRED retry ended")
			}
		})
	}
}

func sqliteExecError(t *testing.T, statement string) error {
	t.Helper()
	pool, err := sql.Open(driverName, ":memory:")
	if err != nil {
		t.Fatalf("opening a SQLite pool: %v", err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	_, err = pool.ExecContext(context.Background(), statement)
	if err == nil {
		t.Fatalf("SQLite accepted %q, want it refused", statement)
	}
	if _, ok := errors.AsType[*moderncsqlite.Error](err); !ok {
		t.Fatalf("%q failed with %v (%T), want *moderncsqlite.Error", statement, err, err)
	}
	return err
}

// TestABeginEndedByTheContextReportsAFailedCleanupRollback checks that a cleanup
// ROLLBACK failing with anything but no transaction active combines its failure
// with the context's error and marks the connection invalid for database/sql.
func TestABeginEndedByTheContextReportsAFailedCleanupRollback(t *testing.T) {
	locator, _ := readLocator("")
	sqliteRefusal := sqliteExecError(t, "INSERT INTO absent_table (id) VALUES (1)")
	cases := []struct {
		name        string
		rollbackErr error
	}{
		{"a plain error", errors.New("the rollback failed")},
		{"a SQLite error other than no transaction", sqliteRefusal},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := newEndingContext()
			stub := &stubConn{
				onBegin:     func() { ctx.end(context.DeadlineExceeded) },
				rollbackErr: c.rollbackErr,
			}
			wrapped := &transactionConn{Conn: stub, execer: stub, locator: locator}
			tx, err := wrapped.BeginTx(ctx, driver.TxOptions{})
			if tx != nil {
				t.Errorf("beginning the transaction returned the transaction %T with %v, want none", tx, err)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("beginning the transaction gave %v, want context.DeadlineExceeded", err)
			}
			if !errors.Is(err, c.rollbackErr) {
				t.Errorf("beginning the transaction gave %v, want it to carry the cleanup ROLLBACK failure %v", err, c.rollbackErr)
			}
			want := []string{"BEGIN IMMEDIATE", "ROLLBACK"}
			if !slices.Equal(stub.statements, want) {
				t.Errorf("the connection ran %v, want %v", stub.statements, want)
			}
			if len(stub.contexts) != 2 || stub.contexts[0] != ctx || stub.contexts[1] != context.Background() {
				t.Errorf("the statements ran under contexts %v, want the caller's context for BEGIN and context.Background() for ROLLBACK", stub.contexts)
			}
			validator, ok := any(wrapped).(driver.Validator)
			if !ok {
				t.Error("the connection does not implement driver.Validator, so database/sql cannot discard it")
			} else if validator.IsValid() {
				t.Error("the connection is still valid after its cleanup ROLLBACK failed")
			}
		})
	}
}

// TestABeginEndedByTheContextIgnoresACleanupRollbackWithNoTransaction checks
// that a cleanup ROLLBACK refused because no transaction is active is ignored:
// the context's error is returned alone and the connection stays valid.
func TestABeginEndedByTheContextIgnoresACleanupRollbackWithNoTransaction(t *testing.T) {
	locator, _ := readLocator("")
	noTransaction := sqliteExecError(t, "ROLLBACK")
	if !strings.Contains(noTransaction.Error(), "no transaction is active") {
		t.Fatalf("ROLLBACK without a transaction gave %v, want SQLite's no transaction refusal", noTransaction)
	}
	ctx := newEndingContext()
	stub := &stubConn{
		onBegin:     func() { ctx.end(context.Canceled) },
		rollbackErr: noTransaction,
	}
	wrapped := &transactionConn{Conn: stub, execer: stub, locator: locator}
	tx, err := wrapped.BeginTx(ctx, driver.TxOptions{})
	if tx != nil {
		t.Errorf("beginning the transaction returned the transaction %T with %v, want none", tx, err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("beginning the transaction gave %v, want context.Canceled", err)
	}
	if errors.Is(err, noTransaction) {
		t.Errorf("beginning the transaction gave %v, want the no-transaction ROLLBACK refusal ignored", err)
	}
	want := []string{"BEGIN IMMEDIATE", "ROLLBACK"}
	if !slices.Equal(stub.statements, want) {
		t.Errorf("the connection ran %v, want %v", stub.statements, want)
	}
	validator, ok := any(wrapped).(driver.Validator)
	if !ok {
		t.Fatal("the connection does not implement driver.Validator")
	}
	if !validator.IsValid() {
		t.Error("the connection is invalid after a cleanup ROLLBACK found no transaction to roll back")
	}
}

// TestABeginThatSucceededReturnsTheTransactionWithoutRollingItBack checks that
// a BEGIN that reports no error returns its transaction even after the context
// ends, without a cleanup ROLLBACK.
func TestABeginThatSucceededReturnsTheTransactionWithoutRollingItBack(t *testing.T) {
	locator, _ := readLocator("")
	ctx, cancel := context.WithCancel(context.Background())
	stub := &stubConn{}
	wrapped := transactionConn{Conn: stub, execer: stub, locator: locator}
	tx, err := wrapped.BeginTx(ctx, driver.TxOptions{})
	if err != nil {
		t.Fatalf("beginning the transaction gave %v, want nil", err)
	}
	if tx == nil {
		t.Fatal("beginning the transaction returned no transaction with nil error")
	}
	cancel()
	if want := []string{"BEGIN IMMEDIATE"}; !slices.Equal(stub.statements, want) {
		t.Errorf("the connection ran %v, want %v", stub.statements, want)
	}
	if !stub.open {
		t.Error("the connection lost the transaction the successful BEGIN began")
	}
}

// TestABeginEndedByTheContextReturnsNoTransactionEvenWhenQueryOnlyIsOn checks
// that a first BEGIN that ends with the context's error is returned as it is,
// with no transaction, no DEFERRED retry through the query_only fallback and
// no cleanup ROLLBACK.
func TestABeginEndedByTheContextReturnsNoTransactionEvenWhenQueryOnlyIsOn(t *testing.T) {
	locator, _ := readLocator("")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	defer cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	<-expired.Done()
	cases := []struct {
		name string
		ctx  context.Context
		want error
	}{
		{"canceled", canceled, context.Canceled},
		{"expired", expired, context.DeadlineExceeded},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stub := &stubConn{refused: c.ctx.Err()}
			conn := answeringConn{stubConn: stub, values: []driver.Value{int64(1)}}
			wrapped := transactionConn{Conn: conn, execer: conn, locator: locator}
			tx, err := wrapped.BeginTx(c.ctx, driver.TxOptions{})
			if !errors.Is(err, c.want) {
				t.Fatalf("beginning the transaction gave %v, want %v", err, c.want)
			}
			if tx != nil {
				t.Errorf("beginning the transaction returned the transaction %T with %v, want none", tx, err)
			}
			if want := []string{"BEGIN IMMEDIATE"}; !slices.Equal(stub.statements, want) {
				t.Errorf("the connection ran %v, want %v", stub.statements, want)
			}
		})
	}
}

// TestABeginEndedByTheContextLeavesNoTransactionBehind holds the SQLite
// driver's BEGIN to a lock holder releasing the write lock as the caller's
// context expires. When the driver reports a BEGIN that took effect as the
// context's error, the connection must carry no transaction: a raw ROLLBACK is
// refused and a later BeginTx on the same sole connection succeeds.
func TestABeginEndedByTheContextLeavesNoTransactionBehind(t *testing.T) {
	const (
		iterations       = 40
		lockRelease      = 7 * time.Millisecond
		firstContextWait = 8 * time.Millisecond
		contextWaitStep  = 50 * time.Microsecond
	)
	file := filepath.Join(t.TempDir(), "begin-race.db")

	waiter, err := sql.Open(driverName, file+"?_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatalf("opening the waiting pool: %v", err)
	}
	t.Cleanup(func() { _ = waiter.Close() })
	waiter.SetMaxOpenConns(1)
	waiter.SetMaxIdleConns(1)
	if _, createErr := waiter.ExecContext(context.Background(), "CREATE TABLE race_rows (id INTEGER PRIMARY KEY, n INTEGER)"); createErr != nil {
		t.Fatalf("creating the table: %v", createErr)
	}

	// The holder takes the lock through the bare driver, outside the write gate,
	// so the BEGIN waits in SQLite's busy handler and can meet the context's end.
	holder, err := sql.Open(sqlitedialect.DriverName, file+"?_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatalf("opening the holder pool: %v", err)
	}
	t.Cleanup(func() { _ = holder.Close() })
	holder.SetMaxOpenConns(1)

	ctx := context.Background()
	ended := 0
	for i := range iterations {
		tx, err := holder.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("iteration %d: beginning the holder: %v", i, err)
		}
		if _, writeErr := tx.ExecContext(ctx, "INSERT INTO race_rows (id, n) VALUES (1, 0)"); writeErr != nil {
			_ = tx.Rollback()
			t.Fatalf("iteration %d: taking the write lock: %v", i, writeErr)
		}

		waitCtx, cancel := context.WithTimeout(ctx, firstContextWait+time.Duration(i%18)*contextWaitStep)
		started := time.Now()
		released := make(chan error, 1)
		go func() {
			time.Sleep(time.Until(started.Add(lockRelease)))
			released <- tx.Rollback()
		}()

		begun, beginErr := waiter.BeginTx(waitCtx, nil)
		cancel()
		if releaseErr := <-released; releaseErr != nil {
			t.Fatalf("iteration %d: releasing the holder: %v", i, releaseErr)
		}
		if beginErr == nil {
			if rollbackErr := begun.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
				t.Fatalf("iteration %d: rolling back the begun transaction: %v", i, rollbackErr)
			}
			continue
		}
		if !errors.Is(beginErr, context.DeadlineExceeded) {
			t.Fatalf("iteration %d: beginning the transaction gave %v, want context.DeadlineExceeded", i, beginErr)
		}
		ended++

		if _, rollbackErr := waiter.ExecContext(ctx, "ROLLBACK"); rollbackErr == nil {
			t.Fatalf("iteration %d: ROLLBACK after the context-ended BEGIN succeeded, want no transaction to roll back", i)
		} else if !strings.Contains(rollbackErr.Error(), "no transaction") {
			t.Errorf("iteration %d: ROLLBACK after the context-ended BEGIN gave %v, want the refusal for no transaction", i, rollbackErr)
		}
		later, laterErr := waiter.BeginTx(ctx, nil)
		if laterErr != nil {
			t.Fatalf("iteration %d: beginning a transaction after the context-ended BEGIN gave %v, want a clean connection", i, laterErr)
		}
		if endErr := later.Rollback(); endErr != nil {
			t.Fatalf("iteration %d: rolling the later transaction back: %v", i, endErr)
		}
	}
	if ended == 0 {
		t.Fatalf("no BEGIN ended with context.DeadlineExceeded in %d iterations", iterations)
	}
}

// TestALocatorWithATxlockTheDriverDoesNotKnowIsNotOpened covers the one reading of _txlock that is
// refused: a value the driver does not know.
func TestALocatorWithATxlockTheDriverDoesNotKnowIsNotOpened(t *testing.T) {
	dir := t.TempDir()
	for _, parameters := range []string{"?_txlock=eventually", "?_time_format=sqlite&_txlock=eventually"} {
		pool, err := sql.Open(driverName, filepath.Join(dir, "refused.db")+parameters)
		if err != nil {
			t.Fatalf("opening the pool: %v", err)
		}
		err = pool.PingContext(context.Background())
		_ = pool.Close()
		if err == nil || !strings.Contains(err.Error(), `unknown _txlock "eventually"`) {
			t.Errorf("a connection on %q gave %v, want the _txlock refused", parameters, err)
		}
	}
}

// legacyStmt answers the deprecated driver.Stmt methods and their Context
// counterparts the same way, so a wrapper that moves between the two is seen
// only through what it does around the call. Like modernc's statement, Exec and
// Query number their arguments from 1 and hand them to the Context methods, and
// those record what they receive unchanged.
type legacyStmt struct {
	result driver.Result
	rows   driver.Rows
	err    error
	during func()
	calls  int
	args   []driver.NamedValue
}

func (*legacyStmt) Close() error  { return nil }
func (*legacyStmt) NumInput() int { return -1 }

func (s *legacyStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), numberedValues(args))
}

func (s *legacyStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), numberedValues(args))
}

func (s *legacyStmt) ExecContext(_ context.Context, args []driver.NamedValue) (driver.Result, error) {
	err := s.run(args)
	return s.result, err
}

func (s *legacyStmt) QueryContext(_ context.Context, args []driver.NamedValue) (driver.Rows, error) {
	err := s.run(args)
	return s.rows, err
}

func (s *legacyStmt) run(args []driver.NamedValue) error {
	s.calls++
	s.args = args
	if s.during != nil {
		s.during()
	}
	return s.err
}

func numberedValues(values []driver.Value) []driver.NamedValue {
	out := make([]driver.NamedValue, len(values))
	for i, v := range values {
		out[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return out
}

type closeFailureRows struct{ err error }

func (closeFailureRows) Columns() []string         { return nil }
func (r closeFailureRows) Close() error            { return r.err }
func (closeFailureRows) Next([]driver.Value) error { return io.EOF }

// TestZeroResultStmtLegacyMethodsMatchTheContextMethods holds Exec and Query to what ExecContext
// and QueryContext do: refuse an ended transaction before the statement runs, settle a transaction
// SQLite ended during it, give a statement that executes nothing a zero result, and track the rows
// a query returns.
func TestZeroResultStmtLegacyMethodsMatchTheContextMethods(t *testing.T) {
	failure := errors.New("the statement failed")
	closeFailure := errors.New("the result set failed on close")
	args := []driver.Value{int64(7), "x"}
	wantArgs := []driver.NamedValue{{Ordinal: 1, Value: int64(7)}, {Ordinal: 2, Value: "x"}}
	calls := []struct {
		name  string
		exec  func(zeroResultStmt) (driver.Result, error)
		query func(zeroResultStmt) (driver.Rows, error)
	}{
		{
			"legacy",
			func(z zeroResultStmt) (driver.Result, error) { return z.Exec(args) },
			func(z zeroResultStmt) (driver.Rows, error) { return z.Query(args) },
		},
		{
			"context",
			func(z zeroResultStmt) (driver.Result, error) {
				return z.ExecContext(context.Background(), numberedValues(args))
			},
			func(z zeroResultStmt) (driver.Rows, error) {
				return z.QueryContext(context.Background(), numberedValues(args))
			},
		},
	}
	cases := []struct {
		name           string
		result         driver.Result
		err            error
		endedBefore    bool
		rollbackDuring bool
		wantCalls      int
		wantAffected   int64
		wantEnded      error
	}{
		{name: "a statement that executes nothing", wantCalls: 1},
		{name: "a statement that changes rows", result: driver.RowsAffected(3), wantCalls: 1, wantAffected: 3},
		{name: "a failing statement", err: failure, wantCalls: 1},
		{
			name: "a transaction SQLite already ended", endedBefore: true,
			wantEnded: errTransactionEndedBySQLite,
		},
		{
			name: "a transaction SQLite ends during the statement", rollbackDuring: true, wantCalls: 1,
			wantEnded: errTransactionEndedBySQLite,
		},
		{
			name: "a failing statement that ends the transaction", err: failure, rollbackDuring: true, wantCalls: 1,
			wantEnded: failure,
		},
	}
	newStmt := func(rows driver.Rows, c int) (zeroResultStmt, *legacyStmt, *transactionConn) {
		conn := &transactionConn{txOpen: true}
		if cases[c].endedBefore {
			conn.txEnded = errTransactionEndedBySQLite
		}
		stub := &legacyStmt{result: cases[c].result, rows: rows, err: cases[c].err}
		if cases[c].rollbackDuring {
			stub.during = conn.sqliteRolledBack
		}
		return zeroResultStmt{statementWithContext: stub, conn: conn}, stub, conn
	}
	checkSettled := func(t *testing.T, c int, err error, stub *legacyStmt, conn *transactionConn) {
		t.Helper()
		want := cases[c].err
		if cases[c].endedBefore {
			want = errTransactionEndedBySQLite
		}
		if !errors.Is(err, want) {
			t.Errorf("the call returned %v, want %v", err, want)
		}
		if stub.calls != cases[c].wantCalls {
			t.Errorf("the statement ran %d times, want %d", stub.calls, cases[c].wantCalls)
		}
		if stub.calls == 1 && !slices.Equal(stub.args, wantArgs) {
			t.Errorf("the statement received %v, want %v", stub.args, wantArgs)
		}
		if wantEnded := cases[c].wantEnded; !errors.Is(conn.txEnded, wantEnded) {
			t.Errorf("the transaction was left ended by %v, want %v", conn.txEnded, wantEnded)
		}
	}
	for _, call := range calls {
		for c := range cases {
			t.Run(call.name+"/exec/"+cases[c].name, func(t *testing.T) {
				z, stub, conn := newStmt(nil, c)
				result, err := call.exec(z)
				checkSettled(t, c, err, stub, conn)
				if err != nil || cases[c].endedBefore {
					return
				}
				if result == nil {
					t.Fatalf("the call returned a nil result, want one that reports %d rows", cases[c].wantAffected)
				}
				if got, _ := result.RowsAffected(); got != cases[c].wantAffected {
					t.Errorf("the result reports %d rows affected, want %d", got, cases[c].wantAffected)
				}
			})
			t.Run(call.name+"/query/"+cases[c].name, func(t *testing.T) {
				z, stub, conn := newStmt(closeFailureRows{}, c)
				rows, err := call.query(z)
				checkSettled(t, c, err, stub, conn)
				if err == nil && rows == nil {
					t.Errorf("the call returned no rows")
				}
			})
		}
		t.Run(call.name+"/query/rows ended by SQLite", func(t *testing.T) {
			conn := &transactionConn{txOpen: true}
			stub := &legacyStmt{rows: closeFailureRows{err: closeFailure}}
			rows, err := call.query(zeroResultStmt{statementWithContext: stub, conn: conn})
			if err != nil {
				t.Fatalf("the query failed: %v", err)
			}
			conn.sqliteRolledBack()
			if got := rows.Close(); !errors.Is(got, closeFailure) {
				t.Fatalf("closing the rows returned %v, want %v", got, closeFailure)
			}
			if !errors.Is(conn.txEnded, closeFailure) {
				t.Errorf("the transaction was left ended by %v, want the failure of the rows closed after SQLite ended it", conn.txEnded)
			}
		})
	}
}
