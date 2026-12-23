package sqlite

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

type failingPragmaConn struct {
	pragmaOnErr  error
	pragmaOffErr error
	rollbackErr  error
	statements   []string
}

func (c *failingPragmaConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("the failure fixture prepares no statement")
}

func (*failingPragmaConn) Close() error { return nil }

func (*failingPragmaConn) Begin() (driver.Tx, error) {
	return nil, errors.New("the failure fixture begins no transaction through the driver")
}

func (c *failingPragmaConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.statements = append(c.statements, query)
	switch query {
	case "PRAGMA query_only = ON":
		if c.pragmaOnErr != nil {
			return nil, c.pragmaOnErr
		}
	case "PRAGMA query_only = OFF":
		if c.pragmaOffErr != nil {
			return nil, c.pragmaOffErr
		}
	case "ROLLBACK":
		if c.rollbackErr != nil {
			return nil, c.rollbackErr
		}
	}
	return zeroResult{}, nil
}

func (*failingPragmaConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if query != "PRAGMA query_only" {
		return nil, errors.New("the failure fixture answers only PRAGMA query_only: " + query)
	}
	return &singleValueRows{value: int64(0)}, nil
}

type singleValueRows struct {
	value driver.Value
	done  bool
}

func (*singleValueRows) Columns() []string { return []string{"value"} }
func (*singleValueRows) Close() error      { return nil }

func (r *singleValueRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	dest[0] = r.value
	r.done = true
	return nil
}

var (
	errPragmaOn  = errors.New("query_only could not be turned on")
	errPragmaOff = errors.New("query_only could not be turned off")
	errRollback  = errors.New("rollback failed")
)

// TestABeginReadOnlyFailureMarksAnInvalidConnection checks the paths where
// turning query_only on or restoring it fails: a failed rollback or restore
// marks the connection invalid, while a successful rollback leaves it valid.
func TestABeginReadOnlyFailureMarksAnInvalidConnection(t *testing.T) {
	t.Run("query_only on fails and rollback succeeds", func(t *testing.T) {
		fake := &failingPragmaConn{pragmaOnErr: errPragmaOn}
		conn := &transactionConn{Conn: fake, execer: fake}
		tx, err := conn.BeginTx(context.Background(), driver.TxOptions{ReadOnly: true})
		if tx != nil {
			t.Errorf("BeginTx returned a transaction %v after query_only failed", tx)
		}
		if !errors.Is(err, errPragmaOn) || !strings.Contains(err.Error(), "turning query_only on") {
			t.Errorf("BeginTx gave %v, want an error wrapping %v and naming query_only", err, errPragmaOn)
		}
		if !conn.IsValid() {
			t.Error("the connection was marked invalid after a successful rollback")
		}
		if conn.txOpen {
			t.Error("the connection still records an open transaction after the rollback")
		}
		want := []string{"BEGIN DEFERRED", "PRAGMA query_only = ON", "ROLLBACK"}
		if !slices.Equal(fake.statements, want) {
			t.Errorf("the statements were %v, want %v", fake.statements, want)
		}
	})

	t.Run("query_only on fails and rollback fails", func(t *testing.T) {
		fake := &failingPragmaConn{pragmaOnErr: errPragmaOn, rollbackErr: errRollback}
		conn := &transactionConn{Conn: fake, execer: fake}
		tx, err := conn.BeginTx(context.Background(), driver.TxOptions{ReadOnly: true})
		if tx != nil {
			t.Errorf("BeginTx returned a transaction %v after query_only failed", tx)
		}
		if !errors.Is(err, errPragmaOn) || !errors.Is(err, errRollback) {
			t.Errorf("BeginTx gave %v, want an error wrapping %v and %v", err, errPragmaOn, errRollback)
		}
		if conn.IsValid() {
			t.Error("the connection stayed valid after query_only and rollback both failed")
		}
	})

	for _, ending := range []string{"commit", "rollback"} {
		t.Run("query_only restore fails on "+ending, func(t *testing.T) {
			fake := &failingPragmaConn{pragmaOffErr: errPragmaOff}
			conn := &transactionConn{Conn: fake, execer: fake}
			tx, err := conn.BeginTx(context.Background(), driver.TxOptions{ReadOnly: true})
			if err != nil {
				t.Fatalf("beginning the read-only transaction: %v", err)
			}
			if !conn.IsValid() {
				t.Fatal("the connection was marked invalid before the restore")
			}
			if ending == "commit" {
				err = tx.Commit()
			} else {
				err = tx.Rollback()
			}
			if !errors.Is(err, errPragmaOff) || !strings.Contains(err.Error(), "turning query_only off") {
				t.Errorf("%s gave %v, want an error wrapping %v and naming query_only", ending, err, errPragmaOff)
			}
			if conn.IsValid() {
				t.Errorf("the connection stayed valid after the query_only restore failed on %s", ending)
			}
			if conn.restoreQueryOnly {
				t.Error("the connection still records query_only as needing a restore")
			}
		})
	}
}
