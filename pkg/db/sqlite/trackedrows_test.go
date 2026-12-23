package sqlite

import (
	"database/sql/driver"
	"errors"
	"io"
	"reflect"
	"sync/atomic"
	"testing"
)

type plainRows struct {
	columns  []string
	nextErr  error
	closeErr error
}

func (r *plainRows) Columns() []string { return r.columns }
func (r *plainRows) Close() error      { return r.closeErr }
func (r *plainRows) Next([]driver.Value) error {
	return r.nextErr
}

type fullRows struct {
	*plainRows
	nextRowErr   error
	nextSetErr   error
	hasNext      bool
	nextRowCalls int
	scanColCalls int
	nextSetCalls int
}

func (r *fullRows) ColumnTypeDatabaseTypeName(int) string { return "BOOLEAN" }
func (r *fullRows) ColumnTypeLength(int) (int64, bool)    { return 10, true }
func (r *fullRows) ColumnTypeNullable(int) (bool, bool)   { return true, true }
func (r *fullRows) ColumnTypePrecisionScale(int) (int64, int64, bool) {
	return 2, 1, true
}

func (r *fullRows) ColumnTypeScanType(int) reflect.Type { return reflect.TypeOf(false) }
func (r *fullRows) HasNextResultSet() bool              { return r.hasNext }
func (r *fullRows) NextResultSet() error {
	r.nextSetCalls++
	return r.nextSetErr
}

func (r *fullRows) NextRow() error {
	r.nextRowCalls++
	return r.nextRowErr
}

func (r *fullRows) ScanColumn(driver.ScanContext, int, any) error {
	r.scanColCalls++
	return nil
}

func TestTrackRowsExposesOnlyInterfacesTheRowsImplement(t *testing.T) {
	conn := &transactionConn{}
	plain := &plainRows{columns: []string{"b"}}
	wrapped, err := conn.trackRows(plain, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := wrapped.(driver.RowsColumnTypeDatabaseTypeName); ok {
		t.Error("a plain driver.Rows was wrapped with ColumnTypeDatabaseTypeName")
	}
	if _, ok := wrapped.(driver.RowsColumnTypeLength); ok {
		t.Error("a plain driver.Rows was wrapped with ColumnTypeLength")
	}
	if _, ok := wrapped.(driver.RowsColumnTypeNullable); ok {
		t.Error("a plain driver.Rows was wrapped with ColumnTypeNullable")
	}
	if _, ok := wrapped.(driver.RowsColumnTypePrecisionScale); ok {
		t.Error("a plain driver.Rows was wrapped with ColumnTypePrecisionScale")
	}
	if _, ok := wrapped.(driver.RowsColumnTypeScanType); ok {
		t.Error("a plain driver.Rows was wrapped with ColumnTypeScanType")
	}
	if _, ok := wrapped.(driver.RowsNextResultSet); ok {
		t.Error("a plain driver.Rows was wrapped with RowsNextResultSet")
	}
	if _, ok := wrapped.(driver.RowsColumnScanner); ok {
		t.Error("a plain driver.Rows was wrapped with RowsColumnScanner")
	}

	full := &fullRows{plainRows: plain}
	wrapped, err = conn.trackRows(full, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := wrapped.(driver.RowsColumnTypeDatabaseTypeName).ColumnTypeDatabaseTypeName(0); got != "BOOLEAN" {
		t.Errorf("ColumnTypeDatabaseTypeName = %q, want BOOLEAN", got)
	}
	if got, ok := wrapped.(driver.RowsColumnTypeLength).ColumnTypeLength(0); !ok || got != 10 {
		t.Errorf("ColumnTypeLength = %d, %v, want 10, true", got, ok)
	}
	if got, ok := wrapped.(driver.RowsColumnTypeNullable).ColumnTypeNullable(0); !ok || !got {
		t.Errorf("ColumnTypeNullable = %v, %v, want true, true", got, ok)
	}
	if p, s, ok := wrapped.(driver.RowsColumnTypePrecisionScale).ColumnTypePrecisionScale(0); !ok || p != 2 || s != 1 {
		t.Errorf("ColumnTypePrecisionScale = %d, %d, %v, want 2, 1, true", p, s, ok)
	}
	if got := wrapped.(driver.RowsColumnTypeScanType).ColumnTypeScanType(0); got != reflect.TypeOf(false) {
		t.Errorf("ColumnTypeScanType = %v, want bool", got)
	}
	scanner := wrapped.(driver.RowsColumnScanner)
	if err := scanner.NextRow(); err != nil {
		t.Fatal(err)
	}
	if err := scanner.ScanColumn(driver.ScanContext{}, 0, nil); err != nil {
		t.Fatal(err)
	}
	if full.nextRowCalls != 1 || full.scanColCalls != 1 {
		t.Errorf("calls forwarded: NextRow %d, ScanColumn %d, want 1 each", full.nextRowCalls, full.scanColCalls)
	}
	nextSet := wrapped.(driver.RowsNextResultSet)
	if nextSet.HasNextResultSet() != full.hasNext {
		t.Errorf("HasNextResultSet = %v, want %v", nextSet.HasNextResultSet(), full.hasNext)
	}
	if err := nextSet.NextResultSet(); err != nil {
		t.Fatal(err)
	}
	if full.nextSetCalls != 1 {
		t.Errorf("NextResultSet calls forwarded = %d, want 1", full.nextSetCalls)
	}
}

func TestTrackRowsRecordsScannerAndResultSetErrors(t *testing.T) {
	interrupted := errors.New("interrupted")
	conn := &transactionConn{txOpen: true, invalid: new(atomic.Bool)}
	full := &fullRows{plainRows: &plainRows{columns: []string{"b"}}, nextRowErr: interrupted}
	wrapped, err := conn.trackRows(full, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn.rollbackHooked = true
	if nextErr := wrapped.(driver.RowsColumnScanner).NextRow(); !errors.Is(nextErr, interrupted) {
		t.Fatalf("NextRow gave %v, want %v", nextErr, interrupted)
	}
	if conn.txEnded == nil || !errors.Is(conn.txEnded, interrupted) {
		t.Errorf("a scanner error during a rollback left txEnded = %v, want it wrapping %v", conn.txEnded, interrupted)
	}

	conn = &transactionConn{txOpen: true, invalid: new(atomic.Bool)}
	full = &fullRows{plainRows: &plainRows{columns: []string{"b"}}, nextSetErr: interrupted}
	wrapped, err = conn.trackRows(full, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn.rollbackHooked = true
	if nextErr := wrapped.(driver.RowsNextResultSet).NextResultSet(); !errors.Is(nextErr, interrupted) {
		t.Fatalf("NextResultSet gave %v, want %v", nextErr, interrupted)
	}
	if conn.txEnded == nil || !errors.Is(conn.txEnded, interrupted) {
		t.Errorf("a result-set error during a rollback left txEnded = %v, want it wrapping %v", conn.txEnded, interrupted)
	}

	conn = &transactionConn{txOpen: true, invalid: new(atomic.Bool)}
	full = &fullRows{plainRows: &plainRows{columns: []string{"b"}}, nextRowErr: io.EOF, nextSetErr: io.EOF}
	wrapped, err = conn.trackRows(full, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn.rollbackHooked = true
	if nextErr := wrapped.(driver.RowsColumnScanner).NextRow(); !errors.Is(nextErr, io.EOF) {
		t.Fatalf("NextRow gave %v, want EOF", nextErr)
	}
	if conn.txEnded != nil {
		t.Errorf("EOF from NextRow settled the transaction as %v", conn.txEnded)
	}
	conn.rollbackHooked = true
	if nextErr := wrapped.(driver.RowsNextResultSet).NextResultSet(); !errors.Is(nextErr, io.EOF) {
		t.Fatalf("NextResultSet gave %v, want EOF", nextErr)
	}
	if conn.txEnded != nil {
		t.Errorf("EOF from NextResultSet settled the transaction as %v", conn.txEnded)
	}
}
