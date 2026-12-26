package sqlite_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"gorm.io/gorm"
)

// TestResultSetsKeepDriverColumnTypesAndScanner holds that wrapping a result
// set to follow a transaction's end hides nothing the driver's rows offer:
// ColumnTypes reads the declared types and scan types, and a map scan
// receives the values the driver's column scanner yields instead of the raw
// driver.Value conversion.
func TestResultSetsKeepDriverColumnTypesAndScanner(t *testing.T) {
	handle := open(t, filepath.Join(t.TempDir(), "rows.db"))
	if err := handle.Exec("CREATE TABLE t (b BOOLEAN, s VARCHAR(10), d DATETIME)").Error; err != nil {
		t.Fatal(err)
	}
	if err := handle.Exec("INSERT INTO t VALUES (1, 'x', '2026-01-02 03:04:05')").Error; err != nil {
		t.Fatal(err)
	}

	assertReads := func(t *testing.T, q *gorm.DB) {
		t.Helper()
		func() {
			rows, err := q.Raw("SELECT b, s, d FROM t").Rows()
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if closeErr := rows.Close(); closeErr != nil {
					t.Errorf("closing the result set: %v", closeErr)
				}
			}()
			types, err := rows.ColumnTypes()
			if err != nil {
				t.Fatal(err)
			}
			if len(types) != 3 {
				t.Fatalf("ColumnTypes returned %d columns, want 3", len(types))
			}
			wantNames := []string{"BOOLEAN", "VARCHAR(10)", "DATETIME"}
			wantScan := []reflect.Type{reflect.TypeOf(false), reflect.TypeFor[string](), reflect.TypeFor[string]()}
			for i, column := range types {
				if got := column.DatabaseTypeName(); got != wantNames[i] {
					t.Errorf("column %d DatabaseTypeName = %q, want %q", i, got, wantNames[i])
				}
				if got := column.ScanType(); got != wantScan[i] {
					t.Errorf("column %d ScanType = %v, want %v", i, got, wantScan[i])
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
		}()

		var out []map[string]any
		if err := q.Raw("SELECT b, s, d FROM t").Scan(&out).Error; err != nil {
			t.Fatal(err)
		}
		if len(out) != 1 {
			t.Fatalf("map scan returned %d rows, want 1", len(out))
		}
		if got, ok := out[0]["b"].(bool); !ok || !got {
			t.Errorf("map scan b = %#v (%T), want bool true", out[0]["b"], out[0]["b"])
		}
		if got, ok := out[0]["s"].(string); !ok || got != "x" {
			t.Errorf("map scan s = %#v (%T), want string x", out[0]["s"], out[0]["s"])
		}
		if got, ok := out[0]["d"].(string); !ok || got != "2026-01-02T03:04:05Z" {
			t.Errorf("map scan d = %#v (%T), want string 2026-01-02T03:04:05Z", out[0]["d"], out[0]["d"])
		}
	}

	t.Run("outside a transaction", func(t *testing.T) {
		assertReads(t, handle)
	})
	t.Run("inside a transaction", func(t *testing.T) {
		if err := handle.Transaction(func(tx *gorm.DB) error {
			assertReads(t, tx)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}
