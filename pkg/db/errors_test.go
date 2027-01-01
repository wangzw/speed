package db_test

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/db"
)

var sentinels = map[string]error{
	"ErrConnectFailed":        db.ErrConnectFailed,
	"ErrPluginFailed":         db.ErrPluginFailed,
	"ErrMigrationFailed":      db.ErrMigrationFailed,
	"ErrMigrationLockTimeout": db.ErrMigrationLockTimeout,
	"ErrForeignInstance":      db.ErrForeignInstance,
}

// runTimeClasses are the exported error classes returned at run time, attached to a statement's
// failure or answered by a call, and are not startup sentinels.
var runTimeClasses = map[string]error{
	"ErrBusy":          db.ErrBusy,
	"ErrNoAfterCommit": db.ErrNoAfterCommit,
}

// TestSentinelsAreDistinct checks that the five classes are actually five.
func TestSentinelsAreDistinct(t *testing.T) {
	names := slices.Sorted(maps.Keys(sentinels))
	for _, a := range names {
		if sentinels[a] == nil {
			t.Errorf("sentinel %s is nil", a)
			continue
		}
		if sentinels[a].Error() == "" {
			t.Errorf("sentinel %s has an empty message", a)
		}
		for _, b := range names {
			if a == b {
				continue
			}
			if errors.Is(sentinels[a], sentinels[b]) {
				t.Errorf("errors.Is(%s, %s) is true, so a caller cannot tell the two classes apart", a, b)
			}
		}
	}
}

// TestSentinelTableHasNoSixthEntry reads the package's own source rather than the list above.
func TestSentinelTableHasNoSixthEntry(t *testing.T) {
	declared, err := exportedErrVars(".")
	if err != nil {
		t.Fatalf("reading the package source: %v", err)
	}
	want := append(slices.Sorted(maps.Keys(sentinels)), slices.Sorted(maps.Keys(runTimeClasses))...)
	slices.Sort(want)
	if !slices.Equal(declared, want) {
		t.Errorf("the package declares the error classes %v, the design gives the startup table %v and "+
			"the run-time classes %v", declared, slices.Sorted(maps.Keys(sentinels)),
			slices.Sorted(maps.Keys(runTimeClasses)))
	}
}

// TestRunTimeClassesStayApartFromTheStartupTable checks that each run-time class is distinct from
// every startup sentinel and reads as a usable diagnostic on its own.
func TestRunTimeClassesStayApartFromTheStartupTable(t *testing.T) {
	for name, class := range runTimeClasses {
		if class == nil || class.Error() == "" {
			t.Errorf("run-time class %s is nil or has an empty message", name)
			continue
		}
		if msg := class.Error(); !strings.HasPrefix(msg, "db: ") || len(strings.Fields(msg)) < 4 {
			t.Errorf("%s reads %q, which does not say which module it came from and what failed", name, msg)
		}
		for sentinelName, sentinel := range sentinels {
			if errors.Is(class, sentinel) || errors.Is(sentinel, class) {
				t.Errorf("run-time class %s matches startup sentinel %s, so a caller cannot tell them apart",
					name, sentinelName)
			}
		}
	}
}

// TestSentinelMessagesStateTheirSubject checks that each message is usable on its own in a startup
// diagnostic: prefixed with the package, and saying what failed rather than only naming a category.
func TestSentinelMessagesStateTheirSubject(t *testing.T) {
	for name, sentinel := range sentinels {
		msg := sentinel.Error()
		if !strings.HasPrefix(msg, "db: ") {
			t.Errorf("%s reads %q, which does not say which module it came from", name, msg)
		}
		if len(strings.Fields(msg)) < 4 {
			t.Errorf("%s reads %q, which names a category without saying what failed", name, msg)
		}
	}
}

// TestWrappingKeepsTheChain is the executable form of the "%w everywhere" rule.
func TestWrappingKeepsTheChain(t *testing.T) {
	cause := errors.New("dial tcp 127.0.0.1:5432: connection refused")
	for name, sentinel := range sentinels {
		wrapped := fmt.Errorf("%w: opening postgres: %w", sentinel, cause)
		if !errors.Is(wrapped, sentinel) {
			t.Errorf("a wrap of %s does not match it with errors.Is", name)
		}
		if !errors.Is(wrapped, cause) {
			t.Errorf("a wrap of %s loses the underlying cause", name)
		}
	}
}

func exportedErrVars(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				value, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, ident := range value.Names {
					if strings.HasPrefix(ident.Name, "Err") && ident.IsExported() {
						names = append(names, ident.Name)
					}
				}
			}
		}
	}
	slices.Sort(names)
	return names, nil
}

// TestCloseToleratesAHandleWithNothingToClose covers the two shapes Close meets on a rollback path,
// where it runs on whatever a failed startup left behind.
func TestCloseToleratesAHandleWithNothingToClose(t *testing.T) {
	if err := db.Close(nil); err != nil {
		t.Errorf("closing a nil handle reported %v, want nil: the rollback path reaches instances that were never constructed", err)
	}

	// A handle carrying no connection pool. gorm.DB embeds *gorm.Config, so
	// the Config has to be there for this to be a handle at all rather than a
	// struct literal gorm.Open never produces.
	err := db.Close(&gorm.DB{Config: &gorm.Config{}})
	if err == nil {
		t.Fatal("closing a handle with no connection pool reported no error")
	}
	if !errors.Is(err, gorm.ErrInvalidDB) {
		t.Errorf("closing a handle with no connection pool gave %v, which does not carry gorm.ErrInvalidDB", err)
	}
}
