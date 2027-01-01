package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	moderncsqlite "modernc.org/sqlite"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/internal/sqlitedialect"
)

func gateState(g *writeGate) (held bool, waiters int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.held, len(g.waiters)
}

func awaitGate(t *testing.T, g *writeGate, held bool, waiters int) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for {
		gotHeld, gotWaiters := gateState(g)
		if gotHeld == held && gotWaiters == waiters {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the gate is held %v with %d waiters, want held %v with %d", gotHeld, gotWaiters, held, waiters)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestTheWriteGateLetsWaitersThroughInTheOrderTheyEntered checks the order the gate hands itself
// over in.
func TestTheWriteGateLetsWaitersThroughInTheOrderTheyEntered(t *testing.T) {
	const waiters = 5
	var g writeGate
	if _, free := g.enter(); !free {
		t.Fatal("a free gate was not taken at once")
	}
	order := make(chan int, waiters)
	for i := range waiters {
		w, free := g.enter()
		if free {
			t.Fatalf("waiter %d took a held gate", i)
		}
		go func() {
			if acquired, err := g.wait(context.Background(), w, time.Hour); acquired && err == nil {
				order <- i
				return
			}
			order <- -1
		}()
	}
	for want := range waiters {
		g.release()
		if got := <-order; got != want {
			t.Fatalf("turn %d went to waiter %d, want waiter %d", want, got, want)
		}
	}
	g.release()
	if held, n := gateState(&g); held || n != 0 {
		t.Errorf("the gate is held %v with %d waiters once everyone left, want it free", held, n)
	}
	if _, free := g.enter(); !free {
		t.Error("the gate released with nobody waiting was not free")
	}
}

// TestAWaiterWhoseContextEndsLeavesTheQueue checks that an ended context takes a waiter out of the
// queue with the context's error, and that a write on a context ended before it queued queues
// nothing.
func TestAWaiterWhoseContextEndsLeavesTheQueue(t *testing.T) {
	var g writeGate
	g.enter()
	first, _ := g.enter()
	second, _ := g.enter()
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if acquired, err := g.wait(ended, first, time.Hour); acquired || !errors.Is(err, context.Canceled) {
		t.Fatalf("the waiter whose context ended gave %v, %v, want context.Canceled", acquired, err)
	}
	if _, n := gateState(&g); n != 1 {
		t.Fatalf("the gate has %d waiters once the first left, want the second alone", n)
	}
	g.release()
	if acquired, err := g.wait(context.Background(), second, time.Hour); !acquired || err != nil {
		t.Errorf("the waiter behind the one that left gave %v, %v, want the gate", acquired, err)
	}

	gate := &writeGate{}
	gate.enter()
	stub := &gatedStub{stubConn: &stubConn{}, busyTimeout: int64(5000)}
	if _, err := newGatedConn(stub, gate).BeginTx(ended, driver.TxOptions{}); !errors.Is(err, context.Canceled) {
		t.Errorf("a write on an ended context gave %v, want context.Canceled", err)
	}
	if _, n := gateState(gate); n != 0 || len(stub.statements) != 0 || len(stub.queries) != 0 {
		t.Errorf("a write on an ended context left %d waiters and ran %v, %v, want nothing", n, stub.statements,
			stub.queries)
	}
}

// TestAWaitThatRunsOutLeavesTheQueue checks that a wait past its bound, or with no bound, gives up
// its place without the gate and leaves the holder holding it.
func TestAWaitThatRunsOutLeavesTheQueue(t *testing.T) {
	for _, bound := range []time.Duration{20 * time.Millisecond, 0} {
		var g writeGate
		g.enter()
		w, _ := g.enter()
		if acquired, err := g.wait(context.Background(), w, bound); acquired || err != nil {
			t.Errorf("a wait bounded by %v gave %v, %v, want neither the gate nor an error", bound, acquired, err)
		}
		if held, n := gateState(&g); !held || n != 0 {
			t.Errorf("after a wait bounded by %v ran out the gate is held %v with %d waiters, want the holder "+
				"alone", bound, held, n)
		}
	}
}

// TestAHandOverThatMeetsTheEndOfAWaitLeavesTheGateWithAHolder checks that a release coinciding with
// a waiter's context or bound ending leaves the gate to the next waiter, never held by nobody.
func TestAHandOverThatMeetsTheEndOfAWaitLeavesTheGateWithAHolder(t *testing.T) {
	for round := range 200 {
		var g writeGate
		g.enter()
		first, _ := g.enter()
		second, _ := g.enter()
		ctx, cancel := context.WithCancel(context.Background())
		bound, byContext := time.Hour, round%2 == 0
		if !byContext {
			bound = time.Millisecond
		}
		start := make(chan struct{})
		go func() {
			<-start
			if !byContext {
				time.Sleep(bound)
			}
			g.release()
		}()
		if byContext {
			go func() {
				<-start
				cancel()
			}()
		}
		close(start)
		acquired, err := g.wait(ctx, first, bound)
		switch {
		case acquired && err == nil:
			g.release()
		case acquired, byContext && !errors.Is(err, context.Canceled), !byContext && err != nil:
			t.Fatalf("round %d: the racing wait gave %v, %v", round, acquired, err)
		}
		if acquired, err := g.wait(context.Background(), second, coretest.Scale(5*time.Second)); !acquired || err != nil {
			t.Fatalf("round %d: the next waiter gave %v, %v, want the gate", round, acquired, err)
		}
		g.release()
		if held, n := gateState(&g); held || n != 0 {
			t.Fatalf("round %d: the gate is held %v with %d waiters once everyone left, want it free", round, held, n)
		}
		cancel()
	}
}

var errPragmaRefused = errors.New("the pragma was refused")

// gatedStub answers the busy timeout it was last told to set and query_only,
// and refuses the refuseSet-th busy timeout it is told to set, counting from 1.
// It panics with stubPanic reading the busy timeout when panicRead is set, and
// on the panicSet-th busy timeout it is told to set.
type gatedStub struct {
	*stubConn
	busyTimeout driver.Value // nil: reading the busy timeout fails
	queryOnly   int64
	refuseSet   int
	panicRead   bool
	panicSet    int
	sets        int
}

const stubPanic = "the stub connection panicked"

func (c *gatedStub) QueryContext(ctx context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.queries = append(c.queries, queryCall{query: query, ctx: ctx})
	if query != "PRAGMA busy_timeout" {
		return &stubRows{values: []driver.Value{c.queryOnly}}, nil
	}
	if c.panicRead {
		panic(stubPanic)
	}
	if c.busyTimeout == nil {
		return nil, errPragmaRefused
	}
	return &stubRows{values: []driver.Value{c.busyTimeout}}, nil
}

func (c *gatedStub) ExecContext(ctx context.Context, statement string, args []driver.NamedValue) (driver.Result, error) {
	if value, ok := strings.CutPrefix(statement, "PRAGMA busy_timeout = "); ok {
		c.sets++
		if c.sets == c.panicSet {
			panic(stubPanic)
		}
		if c.sets == c.refuseSet {
			c.statements = append(c.statements, statement)
			return nil, errPragmaRefused
		}
		if ms, err := strconv.ParseInt(value, 10, 64); err == nil {
			c.busyTimeout = ms
		}
	}
	return c.stubConn.ExecContext(ctx, statement, args)
}

func newGatedConn(stub *gatedStub, gate *writeGate) *transactionConn {
	return &transactionConn{Conn: stub, execer: stub, invalid: new(atomic.Bool), gate: gate}
}

// contended runs call while another connection holds gate, and lets that
// connection go once call has queued.
func contended(t *testing.T, gate *writeGate, call func() error) error {
	t.Helper()
	gate.enter()
	done := make(chan error, 1)
	go func() { done <- call() }()
	awaitGate(t, gate, true, 1)
	gate.release()
	return <-done
}

// TestAnUncontendedWriteTransactionSendsOnlyItsBegin checks that a write transaction taking a free
// gate sends no pragma and holds the gate until it commits.
func TestAnUncontendedWriteTransactionSendsOnlyItsBegin(t *testing.T) {
	gate := &writeGate{}
	stub := &gatedStub{stubConn: &stubConn{}, busyTimeout: int64(5000)}
	conn := newGatedConn(stub, gate)
	tx, err := conn.BeginTx(context.Background(), driver.TxOptions{})
	if err != nil {
		t.Fatalf("beginning the transaction: %v", err)
	}
	if want := []string{"BEGIN IMMEDIATE"}; !slices.Equal(stub.statements, want) || len(stub.queries) != 0 {
		t.Errorf("the connection ran %v and was asked %v, want %v alone", stub.statements, stub.queries, want)
	}
	if held, _ := gateState(gate); !held || !conn.gateHeld {
		t.Error("the open write transaction does not hold the gate")
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("committing: %v", err)
	}
	if held, _ := gateState(gate); held || conn.gateHeld {
		t.Error("the committed transaction still holds the gate")
	}
}

// TestAContendedWriteTransactionBeginsWithinWhatIsLeftOfTheBusyTimeout checks the pragmas around
// the BEGIN of a transaction that waited at the gate.
func TestAContendedWriteTransactionBeginsWithinWhatIsLeftOfTheBusyTimeout(t *testing.T) {
	gate := &writeGate{}
	stub := &gatedStub{stubConn: &stubConn{}, busyTimeout: int64(5000)}
	conn := newGatedConn(stub, gate)
	if err := contended(t, gate, func() error {
		_, err := conn.BeginTx(context.Background(), driver.TxOptions{})
		return err
	}); err != nil {
		t.Fatalf("beginning the transaction: %v", err)
	}
	if len(stub.statements) != 3 || stub.statements[1] != "BEGIN IMMEDIATE" ||
		stub.statements[2] != "PRAGMA busy_timeout = 5000" {
		t.Fatalf("the connection ran %v, want the lowered busy timeout, BEGIN IMMEDIATE and the busy timeout "+
			"put back", stub.statements)
	}
	lowered, err := strconv.Atoi(strings.TrimPrefix(stub.statements[0], "PRAGMA busy_timeout = "))
	if err != nil || lowered < 0 || lowered > 5000 {
		t.Errorf("the busy timeout was lowered with %q, want at most the 5000ms read", stub.statements[0])
	}
	if len(stub.queries) != 2 || stub.queries[0].query != "PRAGMA busy_timeout" ||
		stub.queries[1].query != "PRAGMA busy_timeout" {
		t.Errorf("the connection was asked %v, want the busy timeout read before the wait and before it is "+
			"put back", stub.queries)
	}
	if !conn.gateHeld {
		t.Error("the transaction that waited its turn does not hold the gate")
	}
}

// TestATransactionBegunAfterItsTurnRanOutDoesNotHoldTheGate checks that a BEGIN sent with no busy
// timeout left, which SQLite let through, leaves the gate with its holder.
func TestATransactionBegunAfterItsTurnRanOutDoesNotHoldTheGate(t *testing.T) {
	gate := &writeGate{}
	gate.enter()
	stub := &gatedStub{stubConn: &stubConn{}, busyTimeout: int64(20)}
	conn := newGatedConn(stub, gate)
	tx, err := conn.BeginTx(context.Background(), driver.TxOptions{})
	if err != nil {
		t.Fatalf("beginning the transaction: %v", err)
	}
	want := []string{"PRAGMA busy_timeout = 0", "BEGIN IMMEDIATE", "PRAGMA busy_timeout = 20"}
	if !slices.Equal(stub.statements, want) {
		t.Errorf("the connection ran %v, want %v", stub.statements, want)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("committing: %v", err)
	}
	if held, n := gateState(gate); !held || n != 0 || conn.gateHeld {
		t.Errorf("after the transaction begun out of turn committed the gate is held %v with %d waiters, want "+
			"its holder to keep it", held, n)
	}
}

// TestARefusedBeginLetsTheGateGo checks that a write BEGIN SQLite refused, other than for
// query_only, lets the gate go.
func TestARefusedBeginLetsTheGateGo(t *testing.T) {
	gate := &writeGate{}
	stub := &gatedStub{stubConn: &stubConn{refused: errors.New("disk I/O error")}, busyTimeout: int64(5000)}
	conn := newGatedConn(stub, gate)
	if _, err := conn.BeginTx(context.Background(), driver.TxOptions{}); err == nil {
		t.Fatal("the refused BEGIN began a transaction")
	}
	if held, _ := gateState(gate); held || conn.gateHeld {
		t.Error("the refused BEGIN left the gate held")
	}
}

// TestADeferredRetryAfterQueryOnlyRefusedTheBeginHoldsNoGate checks that the DEFERRED retry after
// query_only refused a write BEGIN runs with the gate already let go.
func TestADeferredRetryAfterQueryOnlyRefusedTheBeginHoldsNoGate(t *testing.T) {
	gate := &writeGate{}
	refused := errors.New("attempt to write a readonly database (8)")
	stub := &gatedStub{stubConn: &stubConn{refused: refused}, busyTimeout: int64(5000), queryOnly: 1}
	var heldDuringRetry bool
	stub.onDeferred = func() { heldDuringRetry, _ = gateState(gate) }
	conn := newGatedConn(stub, gate)
	tx, err := conn.BeginTx(context.Background(), driver.TxOptions{})
	if err != nil {
		t.Fatalf("beginning the transaction: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if heldDuringRetry {
		t.Error("the DEFERRED retry ran while the connection held the gate")
	}
	if held, _ := gateState(gate); held || conn.gateHeld {
		t.Error("the transaction begun DEFERRED holds the gate")
	}
}

// TestAnUnreadableBusyTimeoutQueuesNothing checks that a write whose busy timeout cannot be read
// sends no statement and leaves the queue.
func TestAnUnreadableBusyTimeoutQueuesNothing(t *testing.T) {
	gate := &writeGate{}
	gate.enter()
	stub := &gatedStub{stubConn: &stubConn{}}
	conn := newGatedConn(stub, gate)
	if _, err := conn.BeginTx(context.Background(), driver.TxOptions{}); !errors.Is(err, errPragmaRefused) {
		t.Errorf("beginning the transaction gave %v, want the failed read of the busy timeout", err)
	}
	if len(stub.statements) != 0 {
		t.Errorf("the connection ran %v, want nothing", stub.statements)
	}
	if held, n := gateState(gate); !held || n != 0 || conn.gateHeld {
		t.Errorf("the gate is held %v with %d waiters, want its holder alone", held, n)
	}
}

// TestABusyTimeoutThatCannotBePutBackRetiresTheConnection checks that a connection whose busy
// timeout could not be restored after a queued write is not reused, and that a statement outside a
// transaction still reports its own result.
func TestABusyTimeoutThatCannotBePutBackRetiresTheConnection(t *testing.T) {
	t.Run("a transaction", func(t *testing.T) {
		gate := &writeGate{}
		stub := &gatedStub{stubConn: &stubConn{}, busyTimeout: int64(5000), refuseSet: 2}
		conn := newGatedConn(stub, gate)
		err := contended(t, gate, func() error {
			_, err := conn.BeginTx(context.Background(), driver.TxOptions{})
			return err
		})
		if !errors.Is(err, errPragmaRefused) {
			t.Errorf("beginning the transaction gave %v, want the failure to restore the busy timeout", err)
		}
		if n := len(stub.statements); n != 4 || stub.statements[1] != "BEGIN IMMEDIATE" || stub.statements[3] != "ROLLBACK" {
			t.Errorf("the connection ran %v, want the transaction the BEGIN opened rolled back", stub.statements)
		}
		if conn.IsValid() {
			t.Error("the connection is still offered for reuse")
		}
		if held, _ := gateState(gate); held {
			t.Error("the failed BEGIN left the gate held")
		}
	})
	t.Run("a statement outside a transaction", func(t *testing.T) {
		gate := &writeGate{}
		stub := &gatedStub{stubConn: &stubConn{}, busyTimeout: int64(5000), refuseSet: 2}
		conn := newGatedConn(stub, gate)
		var result driver.Result
		err := contended(t, gate, func() error {
			var err error
			result, err = conn.ExecContext(context.Background(), "DELETE FROM t", nil)
			return err
		})
		if err != nil || result == nil {
			t.Errorf("the statement gave %v, %v, want its own result", result, err)
		}
		if conn.IsValid() {
			t.Error("the connection is still offered for reuse")
		}
		if held, _ := gateState(gate); held {
			t.Error("the statement left the gate held")
		}
	})
}

// TestAPanicWhileAWriteQueuesLetsTheNextWriterThrough checks that a panic while a write queues,
// reading or lowering the busy timeout, reaches the caller and leaves the gate free for the next
// writer.
func TestAPanicWhileAWriteQueuesLetsTheNextWriterThrough(t *testing.T) {
	cases := []struct {
		name string
		stub *gatedStub
		// afterTurn marks a panic that comes once the write was handed the gate.
		afterTurn bool
	}{
		{
			name: "reading the busy timeout",
			stub: &gatedStub{stubConn: &stubConn{}, busyTimeout: int64(5000), panicRead: true},
		},
		{
			name:      "lowering the busy timeout",
			stub:      &gatedStub{stubConn: &stubConn{}, busyTimeout: int64(5000), panicSet: 1},
			afterTurn: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gate := &writeGate{}
			gate.enter()
			conn := newGatedConn(c.stub, gate)
			recovered := make(chan any, 1)
			go func() {
				defer func() { recovered <- recover() }()
				_, _ = conn.BeginTx(context.Background(), driver.TxOptions{})
			}()
			if c.afterTurn {
				awaitGate(t, gate, true, 1)
				gate.release()
			}
			if got := <-recovered; got != stubPanic {
				t.Fatalf("the write ended with %v, want the connection's panic to reach its caller", got)
			}
			if !c.afterTurn {
				gate.release()
			}
			if _, free := gate.enter(); !free {
				held, n := gateState(gate)
				t.Errorf("the next writer could not take the gate after the panic: it is held %v with %d waiters",
					held, n)
			}
		})
	}
}

func busyLocator(file string, timeout time.Duration) string {
	return fmt.Sprintf("%s?_pragma=busy_timeout(%d)", file, timeout.Milliseconds())
}

func openPool(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	pool, err := sql.Open(driverName, dsn)
	if err != nil {
		t.Fatalf("opening %q: %v", dsn, err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if err := pool.PingContext(t.Context()); err != nil {
		t.Fatalf("connecting to %q: %v", dsn, err)
	}
	return pool
}

func mustExec(t *testing.T, pool *sql.DB, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := pool.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("running %q: %v", statement, err)
		}
	}
}

func gateOf(t *testing.T, file string) *writeGate {
	t.Helper()
	resolved, err := resolveDatabasePath(file)
	if err != nil {
		t.Fatalf("resolving %s: %v", file, err)
	}
	writeGates.Lock()
	defer writeGates.Unlock()
	g := writeGates.byKey["file:"+resolved]
	if g == nil {
		t.Fatalf("no write gate is registered for %s", file)
	}
	return g
}

func gateRefs(g *writeGate) int {
	writeGates.Lock()
	defer writeGates.Unlock()
	return g.refs
}

// holdOutsideTheGate holds the write lock on file through the bare driver,
// which does not queue, until the case ends.
func holdOutsideTheGate(t *testing.T, file string) *sql.Tx {
	t.Helper()
	raw, err := sql.Open(sqlitedialect.DriverName, file+"?_txlock=immediate")
	if err != nil {
		t.Fatalf("opening the bare driver on %s: %v", file, err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	tx, err := raw.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatalf("taking the write lock outside the gate: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

type beginResult struct {
	tx  *sql.Tx
	err error
}

func beginAsync(begin func() (*sql.Tx, error)) <-chan beginResult {
	result := make(chan beginResult, 1)
	go func() {
		tx, err := begin()
		result <- beginResult{tx, err}
	}()
	return result
}

// awaitBegun fails the case unless the queued transaction begins soon after
// since; wrong is how long it waits when nothing lets it through.
func awaitBegun(t *testing.T, result <-chan beginResult, since time.Time, wrong time.Duration) {
	t.Helper()
	limit := coretest.DeclaredAgainst(t, 0, 2*time.Second, wrong)
	select {
	case r := <-result:
		if r.err != nil {
			t.Fatalf("the queued transaction failed: %v", r.err)
		}
		_ = r.tx.Rollback()
	case <-time.After(limit):
		t.Fatalf("the queued transaction had not begun %v after it was let through", limit)
	}
	if took := time.Since(since); took > limit {
		t.Errorf("the queued transaction began %v after it was let through, past the bound of %v", took, limit)
	}
}

// TestAWriteWhoseTurnNeverComesIsRefusedBySQLite checks that a write still queued when its busy
// timeout passes fails with SQLite's own SQLITE_BUSY after about one busy timeout.
func TestAWriteWhoseTurnNeverComesIsRefusedBySQLite(t *testing.T) {
	const busyTimeout = 500 * time.Millisecond
	file := filepath.Join(t.TempDir(), "refused.db")
	holderPool := openPool(t, busyLocator(file, busyTimeout))
	mustExec(t, holderPool, "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	holder, err := holderPool.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatalf("taking the gate and the write lock: %v", err)
	}
	defer func() { _ = holder.Rollback() }()
	pool := openPool(t, busyLocator(file, busyTimeout))
	stmt, err := pool.PrepareContext(t.Context(), "INSERT INTO t (id) VALUES (2)")
	if err != nil {
		t.Fatalf("preparing the statement: %v", err)
	}
	defer func() { _ = stmt.Close() }()
	writes := []struct {
		name string
		run  func() error
	}{
		{"a transaction", func() error {
			tx, err := pool.BeginTx(t.Context(), nil)
			if err == nil {
				_ = tx.Rollback()
			}
			return err
		}},
		{"a statement outside a transaction", func() error {
			_, err := pool.ExecContext(t.Context(), "INSERT INTO t (id) VALUES (1)")
			return err
		}},
		{"a prepared statement outside a transaction", func() error {
			_, err := stmt.ExecContext(t.Context())
			return err
		}},
	}
	for _, w := range writes {
		t.Run(w.name, func(t *testing.T) {
			started := time.Now()
			err := w.run()
			took := time.Since(started)
			if _, ok := errors.AsType[*moderncsqlite.Error](err); !ok || !busy(err) {
				t.Errorf("the write gave %v, want the driver's own SQLITE_BUSY", err)
			}
			if took < busyTimeout {
				t.Errorf("the write gave up after %v, before its busy timeout of %v", took, busyTimeout)
			}
			if limit := coretest.DeclaredAgainst(t, busyTimeout, 200*time.Millisecond, 2*busyTimeout); took > limit {
				t.Errorf("the write gave up after %v, past the bound of %v", took, limit)
			}
		})
	}
}

// TestAQueuedWriteWaitsOneBusyTimeoutInAll checks that the wait at the gate and the wait for
// SQLite's lock after it stay within the writer's one busy timeout together.
func TestAQueuedWriteWaitsOneBusyTimeoutInAll(t *testing.T) {
	const whole = time.Second
	file := filepath.Join(t.TempDir(), "whole.db")
	mustExec(t, openPool(t, busyLocator(file, whole)), "CREATE TABLE t (id INTEGER PRIMARY KEY)")
	holdOutsideTheGate(t, file)
	ahead := openPool(t, busyLocator(file, whole/2))
	behind := openPool(t, busyLocator(file, whole))
	gate := gateOf(t, file)
	aheadErr := make(chan error, 1)
	go func() {
		tx, err := ahead.BeginTx(t.Context(), nil)
		if err == nil {
			_ = tx.Rollback()
		}
		aheadErr <- err
	}()
	awaitGate(t, gate, true, 0)
	started := time.Now()
	tx, err := behind.BeginTx(t.Context(), nil)
	took := time.Since(started)
	if err == nil {
		_ = tx.Rollback()
		t.Fatal("the transaction began while another connection held the write lock")
	}
	if !busy(err) {
		t.Errorf("the queued transaction gave %v, want SQLITE_BUSY", err)
	}
	if limit := coretest.DeclaredAgainst(t, whole, 250*time.Millisecond, whole*3/2); took > limit {
		t.Errorf("the queued transaction gave up after %v, past the bound of %v", took, limit)
	}
	if err := <-aheadErr; !busy(err) {
		t.Errorf("the transaction ahead gave %v, want SQLITE_BUSY", err)
	}
}

// TestAQueuedWriteLeavesTheBusyTimeoutTheLocatorSet checks that a transaction that waited at the
// gate finds its connection's busy timeout as the locator set it, inside the transaction and after.
func TestAQueuedWriteLeavesTheBusyTimeoutTheLocatorSet(t *testing.T) {
	file := filepath.Join(t.TempDir(), "restored.db")
	holder, err := openPool(t, busyLocator(file, time.Second)).BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatalf("taking the gate: %v", err)
	}
	defer func() { _ = holder.Rollback() }()
	conn, err := openPool(t, busyLocator(file, 7*time.Second)).Conn(t.Context())
	if err != nil {
		t.Fatalf("taking a connection: %v", err)
	}
	defer func() { _ = conn.Close() }()
	begun := beginAsync(func() (*sql.Tx, error) { return conn.BeginTx(t.Context(), nil) })
	awaitGate(t, gateOf(t, file), true, 1)
	if err := holder.Commit(); err != nil {
		t.Fatalf("letting the gate go: %v", err)
	}
	r := <-begun
	if r.err != nil {
		t.Fatalf("beginning the queued transaction: %v", r.err)
	}
	busyTimeout := func(row *sql.Row) int64 {
		var ms int64
		if err := row.Scan(&ms); err != nil {
			t.Fatalf("reading the busy timeout: %v", err)
		}
		return ms
	}
	if during := busyTimeout(r.tx.QueryRowContext(t.Context(), "PRAGMA busy_timeout")); during != 7000 {
		t.Errorf("the busy timeout inside the queued transaction is %dms, want the 7000ms its locator set", during)
	}
	if err := r.tx.Commit(); err != nil {
		t.Fatalf("committing: %v", err)
	}
	if after := busyTimeout(conn.QueryRowContext(t.Context(), "PRAGMA busy_timeout")); after != 7000 {
		t.Errorf("the busy timeout after the queued transaction is %dms, want the 7000ms its locator set", after)
	}
}

// TestABusyTimeoutAQueuedStatementSetsIsKept checks that a PRAGMA busy_timeout sent through Exec
// after waiting at the gate leaves the connection with the value it set.
func TestABusyTimeoutAQueuedStatementSetsIsKept(t *testing.T) {
	file := filepath.Join(t.TempDir(), "kept.db")
	holder, err := openPool(t, busyLocator(file, time.Second)).BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatalf("taking the gate: %v", err)
	}
	defer func() { _ = holder.Rollback() }()
	conn, err := openPool(t, busyLocator(file, 7*time.Second)).Conn(t.Context())
	if err != nil {
		t.Fatalf("taking a connection: %v", err)
	}
	defer func() { _ = conn.Close() }()
	set := make(chan error, 1)
	go func() {
		_, err := conn.ExecContext(t.Context(), "PRAGMA busy_timeout = 3000")
		set <- err
	}()
	awaitGate(t, gateOf(t, file), true, 1)
	if err := holder.Commit(); err != nil {
		t.Fatalf("letting the gate go: %v", err)
	}
	if err := <-set; err != nil {
		t.Fatalf("setting the busy timeout: %v", err)
	}
	var ms int64
	if err := conn.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&ms); err != nil {
		t.Fatalf("reading the busy timeout: %v", err)
	}
	if ms != 3000 {
		t.Errorf("the busy timeout after the queued PRAGMA is %dms, want the 3000ms it set", ms)
	}
}

// TestAWriterWhoseContextEndsInTheQueueLetsTheNextOneThrough checks that a queued writer whose
// context ends fails with the context's error on a connection that still serves, and that the
// writer behind it begins as soon as the holder commits.
func TestAWriterWhoseContextEndsInTheQueueLetsTheNextOneThrough(t *testing.T) {
	longWait := coretest.Scale(30 * time.Second)
	file := filepath.Join(t.TempDir(), "left.db")
	holder, err := openPool(t, busyLocator(file, longWait)).BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatalf("taking the gate: %v", err)
	}
	defer func() { _ = holder.Rollback() }()
	firstConn, err := openPool(t, busyLocator(file, longWait)).Conn(t.Context())
	if err != nil {
		t.Fatalf("taking a connection: %v", err)
	}
	defer func() { _ = firstConn.Close() }()
	second := openPool(t, busyLocator(file, longWait))
	gate := gateOf(t, file)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	firstErr := make(chan error, 1)
	go func() {
		tx, err := firstConn.BeginTx(ctx, nil)
		if err == nil {
			_ = tx.Rollback()
		}
		firstErr <- err
	}()
	awaitGate(t, gate, true, 1)
	secondBegun := beginAsync(func() (*sql.Tx, error) { return second.BeginTx(t.Context(), nil) })
	awaitGate(t, gate, true, 2)
	cancel()
	if err := <-firstErr; !errors.Is(err, context.Canceled) || busy(err) {
		t.Errorf("the writer whose context ended in the queue gave %v, want context.Canceled and no busy error", err)
	}
	var one int
	if err := firstConn.QueryRowContext(t.Context(), "SELECT 1").Scan(&one); err != nil {
		t.Errorf("the connection of the writer that left the queue no longer serves: %v", err)
	}
	if err := holder.Commit(); err != nil {
		t.Fatalf("letting the gate go: %v", err)
	}
	awaitBegun(t, secondBegun, time.Now(), longWait)
}

// TestReadsDoNotQueueBehindAWriter checks that a read-only transaction, a query outside a
// transaction and a transaction begun deferred go ahead while a write transaction holds the gate.
func TestReadsDoNotQueueBehindAWriter(t *testing.T) {
	const busyTimeout = 3 * time.Second
	file := filepath.Join(t.TempDir(), "reads.db")
	holderPool := openPool(t, busyLocator(file, busyTimeout))
	mustExec(t, holderPool, "CREATE TABLE t (id INTEGER PRIMARY KEY)", "INSERT INTO t (id) VALUES (1)")
	holder, err := holderPool.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatalf("taking the gate: %v", err)
	}
	defer func() { _ = holder.Rollback() }()
	if _, err := holder.ExecContext(t.Context(), "INSERT INTO t (id) VALUES (2)"); err != nil {
		t.Fatalf("writing inside the holder's transaction: %v", err)
	}
	reader := openPool(t, busyLocator(file, busyTimeout))
	deferred := openPool(t, busyLocator(file, busyTimeout)+"&_txlock=deferred")
	const countRows = "SELECT count(*) FROM t"
	committedOnly := func(row *sql.Row) error {
		var n int64
		if err := row.Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("read %d rows, want the 1 committed", n)
		}
		return nil
	}
	reads := []struct {
		name string
		run  func() error
	}{
		{"a read-only transaction", func() error {
			tx, err := reader.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }()
			return committedOnly(tx.QueryRowContext(t.Context(), countRows))
		}},
		{"a query outside a transaction", func() error {
			return committedOnly(reader.QueryRowContext(t.Context(), countRows))
		}},
		{"a transaction begun deferred", func() error {
			tx, err := deferred.BeginTx(t.Context(), nil)
			if err != nil {
				return err
			}
			return tx.Rollback()
		}},
	}
	limit := coretest.DeclaredAgainst(t, 0, time.Second, busyTimeout)
	for _, r := range reads {
		started := time.Now()
		if err := r.run(); err != nil {
			t.Errorf("%s while a writer held the gate: %v", r.name, err)
		}
		if took := time.Since(started); took > limit {
			t.Errorf("%s took %v while a writer held the gate, past the bound of %v", r.name, took, limit)
		}
	}
}

// TestASavepointInsideAWriteTransactionDoesNotQueueAgain checks that nested GORM transactions and
// plain statements inside a write transaction go ahead of the writer queued behind it, which
// begins once the outer transaction commits.
func TestASavepointInsideAWriteTransactionDoesNotQueueAgain(t *testing.T) {
	const busyTimeout = 3 * time.Second
	longWait := coretest.Scale(30 * time.Second)
	file := filepath.Join(t.TempDir(), "savepoints.db")
	handle, openErr := gorm.Open(Dialector(busyLocator(file, busyTimeout)), &gorm.Config{Logger: logger.Discard})
	if openErr != nil {
		t.Fatalf("opening the handle: %v", openErr)
	}
	if pool, err := handle.DB(); err == nil {
		t.Cleanup(func() { _ = pool.Close() })
	}
	if err := handle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	waiter := openPool(t, busyLocator(file, longWait))
	gate := gateOf(t, file)
	errRolledBack := errors.New("rolled back to the savepoint")
	var waiterBegun <-chan beginResult
	err := handle.Transaction(func(tx *gorm.DB) error {
		waiterBegun = beginAsync(func() (*sql.Tx, error) { return waiter.BeginTx(t.Context(), nil) })
		awaitGate(t, gate, true, 1)
		started := time.Now()
		if err := tx.Exec("INSERT INTO t (id) VALUES (1)").Error; err != nil {
			return err
		}
		if err := tx.Transaction(func(nested *gorm.DB) error {
			return nested.Exec("INSERT INTO t (id) VALUES (2)").Error
		}); err != nil {
			return err
		}
		if err := tx.Transaction(func(nested *gorm.DB) error {
			if err := nested.Exec("INSERT INTO t (id) VALUES (3)").Error; err != nil {
				return err
			}
			return errRolledBack
		}); !errors.Is(err, errRolledBack) {
			return fmt.Errorf("the nested transaction rolled back to its savepoint gave %w", err)
		}
		if took, limit := time.Since(started), coretest.DeclaredAgainst(t, 0, time.Second, busyTimeout); took > limit {
			t.Errorf("the statements inside the transaction took %v, past the bound of %v", took, limit)
		}
		select {
		case <-waiterBegun:
			t.Fatal("the queued writer began while the transaction ahead of it was open")
		default:
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the outer transaction: %v", err)
	}
	awaitBegun(t, waiterBegun, time.Now(), longWait)
}

// TestConnectionsToOneDatabaseShareOneWriteGate checks which connections queue at all, and that
// the connections to one database share a gate whichever way the locator names it.
func TestConnectionsToOneDatabaseShareOneWriteGate(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	file := filepath.Join(dir, "shared.db")
	d := transactionDriver{Driver: registeredDriver()}
	open := func(name string) *transactionConn {
		t.Helper()
		conn, err := d.Open(name)
		if err != nil {
			t.Fatalf("opening %q: %v", name, err)
		}
		return conn.(*transactionConn)
	}
	relative, absolute := open("shared.db"), open(file)
	if relative.gate == nil || relative.gate != absolute.gate {
		t.Errorf("a relative and an absolute name of one file have gates %p and %p, want one", relative.gate,
			absolute.gate)
	}
	const sharedMemdb = "file:/speed-writegate-shared?vfs=memdb"
	first, second := open(sharedMemdb), open(sharedMemdb)
	if first.gate == nil || first.gate != second.gate {
		t.Errorf("two connections to a shared memdb database have gates %p and %p, want one", first.gate,
			second.gate)
	}
	for _, name := range []string{
		"", ":memory:", "file:speed-writegate-private?vfs=memdb", "file:" + file + "?mode=ro",
		"file:" + file + "?immutable=1",
	} {
		conn := open(name)
		if conn.gate != nil {
			t.Errorf("a connection to %q has a write gate, want none", name)
		}
		_ = conn.Close()
	}
	for _, conn := range []*transactionConn{relative, absolute, first, second} {
		if err := conn.Close(); err != nil {
			t.Errorf("closing a connection: %v", err)
		}
	}
	resolved, err := resolveDatabasePath(file)
	if err != nil {
		t.Fatalf("resolving %s: %v", file, err)
	}
	writeGates.Lock()
	defer writeGates.Unlock()
	for _, key := range []string{"file:" + resolved, "memdb:/speed-writegate-shared"} {
		if _, ok := writeGates.byKey[key]; ok {
			t.Errorf("the gate of %s is still registered once its connections closed", key)
		}
	}
}

// TestEveryEndOfAWriteLetsTheNextWriterThrough checks that the writer queued behind another begins
// soon after that one's turn ends, whichever way it ends.
func TestEveryEndOfAWriteLetsTheNextWriterThrough(t *testing.T) {
	cases := []struct {
		name string
		// hold takes the gate on file and returns what ends the turn.
		hold func(t *testing.T, file string) (end func())
	}{
		{"a BEGIN that gives up waiting for the lock", func(t *testing.T, file string) func() {
			outside := holdOutsideTheGate(t, file)
			failed := make(chan error, 1)
			pool := openPool(t, busyLocator(file, 500*time.Millisecond))
			go func() {
				tx, err := pool.BeginTx(t.Context(), nil)
				if err == nil {
					_ = tx.Rollback()
				}
				failed <- err
			}()
			awaitGate(t, gateOf(t, file), true, 0)
			return func() {
				if err := <-failed; !busy(err) {
					t.Errorf("the BEGIN waiting for the lock gave %v, want SQLITE_BUSY", err)
				}
				if err := outside.Rollback(); err != nil {
					t.Errorf("giving the lock up: %v", err)
				}
			}
		}},
		{"a refused commit", func(t *testing.T, file string) func() {
			pool := openPool(t, busyLocator(file, time.Second)+"&_pragma=foreign_keys(1)")
			tx, err := pool.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatalf("taking the gate: %v", err)
			}
			t.Cleanup(func() { _ = tx.Rollback() })
			if _, err := tx.ExecContext(t.Context(), "INSERT INTO children (id, parent) VALUES (1, 99)"); err != nil {
				t.Fatalf("writing the row whose parent is missing: %v", err)
			}
			return func() {
				if err := tx.Commit(); err == nil {
					t.Error("the commit of a row whose parent is missing went through")
				}
			}
		}},
		{"a panic in a GORM transaction", func(t *testing.T, file string) func() {
			handle, err := gorm.Open(Dialector(busyLocator(file, time.Second)), &gorm.Config{Logger: logger.Discard})
			if err != nil {
				t.Fatalf("opening the handle: %v", err)
			}
			if pool, err := handle.DB(); err == nil {
				t.Cleanup(func() { _ = pool.Close() })
			}
			held, panicNow, recovered := make(chan struct{}), make(chan struct{}), make(chan any, 1)
			go func() {
				defer func() { recovered <- recover() }()
				_ = handle.Transaction(func(*gorm.DB) error {
					close(held)
					<-panicNow
					panic("the transaction's callback panicked")
				})
			}()
			<-held
			return func() {
				close(panicNow)
				if <-recovered == nil {
					t.Error("the callback's panic did not reach the caller of Transaction")
				}
			}
		}},
		{"closing the connection", func(t *testing.T, file string) func() {
			conn, err := transactionDriver{Driver: registeredDriver()}.Open(busyLocator(file, time.Second))
			if err != nil {
				t.Fatalf("opening the connection: %v", err)
			}
			holder := conn.(*transactionConn)
			if _, err := holder.BeginTx(t.Context(), driver.TxOptions{}); err != nil {
				t.Fatalf("taking the gate: %v", err)
			}
			gate := holder.gate
			refs := gateRefs(gate)
			return func() {
				if err := conn.Close(); err != nil {
					t.Errorf("closing the connection: %v", err)
				}
				if got := gateRefs(gate); got != refs-1 {
					t.Errorf("the gate counts %d connections once one closed, want %d", got, refs-1)
				}
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			longWait := coretest.Scale(30 * time.Second)
			file := filepath.Join(t.TempDir(), "ended.db")
			mustExec(t, openPool(t, busyLocator(file, time.Second)),
				"CREATE TABLE parents (id INTEGER PRIMARY KEY)",
				"CREATE TABLE children (id INTEGER PRIMARY KEY, "+
					"parent INTEGER REFERENCES parents (id) DEFERRABLE INITIALLY DEFERRED)")
			waiter := openPool(t, busyLocator(file, longWait))
			end := c.hold(t, file)
			begun := beginAsync(func() (*sql.Tx, error) { return waiter.BeginTx(t.Context(), nil) })
			awaitGate(t, gateOf(t, file), true, 1)
			end()
			awaitBegun(t, begun, time.Now(), longWait)
		})
	}
}
