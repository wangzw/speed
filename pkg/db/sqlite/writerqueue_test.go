package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/internal/dbsuite"
)

type queuedWrite struct {
	ID     int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Writer string `gorm:"column:writer"`
}

func (queuedWrite) TableName() string { return "writes" }

// leadingTransactions is how many transactions the writer that keeps the lock
// busy commits back to back.
const leadingTransactions = 8

func insertWriter(tx *gorm.DB, writer string) error {
	return tx.Exec("INSERT INTO writes (writer) VALUES (?)", writer).Error
}

// TestAWaitingWriterGoesBeforeAWriterThatKeepsCommitting holds the writers on one database file to
// the order they arrived in: a writer that asked for the write lock while another transaction held
// it is let through when that transaction commits, ahead of the next one its holder begins at once.
// The table's primary key counts the commits, since the write lock lets one writer in at a time.
func TestAWaitingWriterGoesBeforeAWriterThatKeepsCommitting(t *testing.T) {
	inTransaction := func(ctx context.Context, handle *gorm.DB) error {
		return handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return insertWriter(tx, "W") })
	}
	cases := []struct {
		name string
		// ownHandle puts the waiting writer on a handle Open builds on the same file.
		ownHandle bool
		write     func(ctx context.Context, handle *gorm.DB) error
	}{
		{name: "a transaction on the delivered handle", write: inTransaction},
		{name: "a transaction on a handle Open built", ownHandle: true, write: inTransaction},
		{name: "a transaction inside Connection", write: func(ctx context.Context, handle *gorm.DB) error {
			return db.Connection(ctx, handle, coretest.Scale(10*time.Second), func(session *gorm.DB) error {
				return session.Transaction(func(tx *gorm.DB) error { return insertWriter(tx, "W") })
			})
		}},
		{name: "a single Create", write: func(ctx context.Context, handle *gorm.DB) error {
			return handle.WithContext(ctx).Create(&queuedWrite{Writer: "W"}).Error
		}},
		{name: "a statement through Exec", write: func(ctx context.Context, handle *gorm.DB) error {
			return insertWriter(handle.WithContext(ctx), "W")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			locator := scaledLocator(t, "queue.db")
			// The waiting writer's statement waits at the gate on purpose; it is not
			// to be written as slow.
			capability := deliver(t, locator, `"slow-statement-threshold":"0s"`)
			leader := capability.DB()
			if err := leader.Exec("CREATE TABLE writes (id INTEGER PRIMARY KEY AUTOINCREMENT, writer TEXT)").Error; err != nil {
				t.Fatalf("creating the table: %v", err)
			}
			writer, writerInUse := leader, 2
			warmPool(t, poolOf(t, leader))
			if c.ownHandle {
				opened, err := capability.Open(t.Context(), locator)
				if err != nil {
					t.Fatalf("opening a second handle on the file: %v", err)
				}
				t.Cleanup(func() { _ = db.Close(opened) })
				writer, writerInUse = opened, 1
				warmPool(t, poolOf(t, opened))
			}

			start := make(chan struct{})
			wrote := make(chan error, 1)
			go func() {
				<-start
				wrote <- c.write(t.Context(), writer)
			}()
			for i := range leadingTransactions {
				err := leader.Transaction(func(tx *gorm.DB) error {
					if err := insertWriter(tx, "L"); err != nil {
						return err
					}
					if i == 0 {
						close(start)
						awaitInUse(t, poolOf(t, writer), writerInUse)
						time.Sleep(coretest.Scale(100 * time.Millisecond))
					}
					return nil
				})
				if err != nil {
					t.Fatalf("leading transaction %d: %v", i+1, err)
				}
			}
			if err := <-wrote; err != nil {
				t.Fatalf("the waiting writer failed: %v", err)
			}

			var writers []string
			if err := leader.Model(&queuedWrite{}).Order("id").Pluck("writer", &writers).Error; err != nil {
				t.Fatalf("reading the commit order: %v", err)
			}
			if at := slices.Index(writers, "W"); at != 1 {
				t.Errorf("the waiting writer committed at position %d of %s, want second, right after the "+
					"transaction it waited for", at+1, strings.Join(writers, ""))
			}
		})
	}
}

// TestAWriteQueuedPastItsBusyTimeoutReportsErrBusy checks that a write on the delivered handle whose
// turn did not come within its busy timeout fails with ErrBusy and the driver's own error.
func TestAWriteQueuedPastItsBusyTimeoutReportsErrBusy(t *testing.T) {
	capability := deliver(t, filepath.Join(t.TempDir(), "busy.db")+"?_pragma=busy_timeout(300)")
	handle := capability.DB()
	if err := handle.Exec("CREATE TABLE writes (id INTEGER PRIMARY KEY AUTOINCREMENT, writer TEXT)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	holder := handle.Begin()
	if holder.Error != nil {
		t.Fatalf("taking the write gate: %v", holder.Error)
	}
	defer holder.Rollback()
	writes := []struct {
		name  string
		write func() error
	}{
		{"a transaction", func() error {
			return handle.Transaction(func(tx *gorm.DB) error { return insertWriter(tx, "W") })
		}},
		{"a statement through Exec", func() error { return insertWriter(handle, "W") }},
	}
	for _, w := range writes {
		if err := w.write(); !errors.Is(err, db.ErrBusy) || !carriesSQLiteError(err) {
			t.Errorf("%s queued past its busy timeout gave %v, want ErrBusy carrying the driver's error", w.name, err)
		}
	}
	dbsuite.StatementLogOf(t, capability).ClaimFailures(t, 1)
}

// TestATransactionSQLiteEndsLetsTheNextWriterThrough checks that a writer queued behind a
// transaction goes ahead as soon as SQLite ends that transaction on its own, before its holder
// rolls it back.
func TestATransactionSQLiteEndsLetsTheNextWriterThrough(t *testing.T) {
	const probeName = "speed_queue_interrupted_write"
	probe := newCyclingProbe(t, probeName)
	file := filepath.Join(t.TempDir(), "ended-by-sqlite.db")
	holderHandle, holderPool := openSingleConnection(t, file)
	if err := holderHandle.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error; err != nil {
		t.Fatalf("creating the table: %v", err)
	}
	longWait := coretest.Scale(30 * time.Second)
	writer := open(t, fmt.Sprintf("%s?_pragma=busy_timeout(%d)", file, longWait.Milliseconds()))
	warmPool(t, poolOf(t, writer))
	tx, err := holderPool.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("beginning the holder's transaction: %v", err)
	}
	defer func() { _ = tx.Rollback() }()

	cycle := probe.arm()
	writeCtx, cancelWrite := context.WithCancel(context.Background())
	defer cancelWrite()
	interrupted := make(chan error, 1)
	go func() {
		_, err := tx.ExecContext(writeCtx, unboundedInsertWith(probeName))
		interrupted <- err
	}()
	cycle.waitStarted(t, interrupted)
	wrote := make(chan error, 1)
	go func() { wrote <- writer.Exec("INSERT INTO t (id) VALUES (-1)").Error }()
	awaitInUse(t, poolOf(t, writer), 1)
	time.Sleep(coretest.Scale(100 * time.Millisecond))
	cancelWrite()
	cycle.releaseProbe()
	if err := <-interrupted; !errors.Is(err, context.Canceled) {
		t.Fatalf("the interrupted write gave %v, want context.Canceled", err)
	}
	limit := coretest.DeclaredAgainst(t, 0, 2*time.Second, longWait)
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatalf("the queued writer failed: %v", err)
		}
	case <-time.After(limit):
		t.Fatalf("the queued writer had not written %v after SQLite ended the transaction ahead of it", limit)
	}
}

func poolOf(t *testing.T, handle *gorm.DB) *sql.DB {
	t.Helper()
	pool, err := handle.DB()
	if err != nil {
		t.Fatalf("reaching the pool: %v", err)
	}
	return pool
}

// warmPool leaves two idle connections in pool, so a writer takes one that is
// already open and the pool counts it in use only once it is.
func warmPool(t *testing.T, pool *sql.DB) {
	t.Helper()
	var conns []*sql.Conn
	for range 2 {
		conn, err := pool.Conn(t.Context())
		if err != nil {
			t.Fatalf("opening a connection: %v", err)
		}
		conns = append(conns, conn)
	}
	for _, conn := range conns {
		if err := conn.Close(); err != nil {
			t.Fatalf("returning a connection: %v", err)
		}
	}
}

func awaitInUse(t *testing.T, pool *sql.DB, want int) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for {
		got := pool.Stats().InUse
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pool has %d connections in use, want %d once the waiting writer took one", got, want)
		}
		time.Sleep(time.Millisecond)
	}
}
