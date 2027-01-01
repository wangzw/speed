package db

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// exportedSurface is the root package's exported surface, one entry per
// exported declaration, field and method. PoolOf belongs on it because
// callers comparing pools need the capability without reaching into GORM.
var exportedSurface = []string{
	"const MigrationLockTimeoutKey",
	"const Postgres",
	"const SQLite",
	"const SlowStatementThresholdKey",
	"field BeforeMigrate.Run",
	"field Config.ConnMaxLifetime",
	"field Config.DSN",
	"field Config.EncryptionKey",
	"field Config.EncryptionRetiredKeys",
	"field Config.MaxIdleConns",
	"field Config.MaxOpenConns",
	"field ConnectionsHeldError.Remaining",
	"field MigrationRecord.AppliedAt",
	"field MigrationRecord.File",
	"field MigrationRecord.Module",
	"field Migrations.FS",
	"field PlannedMigration.Body",
	"field PlannedMigration.File",
	"field PlannedMigration.Module",
	"field Plugin.InForce",
	"field Plugin.Plugin",
	"field Spec.Busy",
	"field Spec.ConfigNamespace",
	"field Spec.ConnectionScoped",
	"field Spec.ConstraintViolation",
	"field Spec.DefaultMigrationLockTimeout",
	"field Spec.Dialect",
	"field Spec.Dialector",
	"field Spec.Exclusive",
	"field Spec.Listen",
	"field Spec.ModuleName",
	"field Spec.NewMigrationLock",
	"func AfterCommit",
	"func AppliedMigrations",
	"func Close",
	"func CloseWithin",
	"func Connection",
	"func DeclaredMigrations",
	"func Listen",
	"func NewModule",
	"func OpenedFrom",
	"func PoolOf",
	"func Transact",
	"func WithAfterCommit",
	"method ConnectionsHeldError.Error",
	"method ConnectionsHeldError.Unwrap",
	"method Database.BlindIndex",
	"method Database.DB",
	"method Database.Dialect",
	"method Database.Open",
	"method Dialect.MaxBindVariables",
	"method MigrationLock.Acquire",
	"method MigrationLock.Release",
	"method Notifications.Close",
	"method Notifications.Wait",
	"method Pending.Discard",
	"method Pending.Run",
	"type BeforeMigrate",
	"type Config",
	"type ConnectionsHeldError",
	"type Database",
	"type Dialect",
	"type MigrationLock",
	"type MigrationRecord",
	"type Migrations",
	"type Notifications",
	"type Pending",
	"type PlannedMigration",
	"type Plugin",
	"type Spec",
	"var ErrBusy",
	"var ErrConnectFailed",
	"var ErrForeignInstance",
	"var ErrMigrationFailed",
	"var ErrMigrationLockTimeout",
	"var ErrNoAfterCommit",
	"var ErrPluginFailed",
}

// TestExportedSurfaceIsPinned compares the declarations the source really exports with the list
// above, in both directions: a symbol added to the code and not to the list fails.
func TestExportedSurfaceIsPinned(t *testing.T) {
	_, files := parseProductionFiles(t)
	got := collectExported(files)
	want := slices.Clone(exportedSurface)
	slices.Sort(want)
	slices.Sort(got)

	for _, entry := range got {
		if !slices.Contains(want, entry) {
			t.Errorf("the source exports %q, which the pinned surface does not list. "+
				"Add it to exportedSurface only after deciding it belongs on the surface", entry)
		}
	}
	for _, entry := range want {
		if !slices.Contains(got, entry) {
			t.Errorf("the pinned surface lists %q, which the source no longer exports. "+
				"Removing an entry is a breaking change for every dependant", entry)
		}
	}
}

func parseProductionFiles(t *testing.T) (*token.FileSet, []*ast.File) {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("listing the package's sources: %v", err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		files = append(files, file)
	}
	if len(files) == 0 {
		t.Fatal("no production source was parsed, so nothing was pinned")
	}
	return fset, files
}

func collectExported(files []*ast.File) []string {
	var out []string
	for _, file := range files {
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}
				if d.Recv == nil {
					out = append(out, "func "+d.Name.Name)
					continue
				}
				if recv := receiverName(d.Recv); recv != "" {
					out = append(out, "method "+recv+"."+d.Name.Name)
				}
			case *ast.GenDecl:
				out = append(out, exportedFromGenDecl(d)...)
			}
		}
	}
	return out
}

func receiverName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	expr := recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if index, ok := expr.(*ast.IndexExpr); ok {
		expr = index.X
	}
	ident, ok := expr.(*ast.Ident)
	if !ok || !ident.IsExported() {
		return ""
	}
	return ident.Name
}

func exportedFromGenDecl(d *ast.GenDecl) []string {
	var out []string
	for _, spec := range d.Specs {
		switch s := spec.(type) {
		case *ast.ValueSpec:
			kind := "var"
			if d.Tok == token.CONST {
				kind = "const"
			}
			for _, name := range s.Names {
				if name.IsExported() {
					out = append(out, kind+" "+name.Name)
				}
			}
		case *ast.TypeSpec:
			if !s.Name.IsExported() {
				continue
			}
			out = append(out, "type "+s.Name.Name)
			out = append(out, exportedMembers(s)...)
		}
	}
	return out
}

func exportedMembers(s *ast.TypeSpec) []string {
	var out []string
	switch underlying := s.Type.(type) {
	case *ast.StructType:
		for _, field := range underlying.Fields.List {
			for _, name := range field.Names {
				if name.IsExported() {
					out = append(out, "field "+s.Name.Name+"."+name.Name)
				}
			}
		}
	case *ast.InterfaceType:
		for _, method := range underlying.Methods.List {
			if len(method.Names) == 0 {
				out = append(out, "embed "+s.Name.Name+"."+types.ExprString(method.Type))
				continue
			}
			for _, name := range method.Names {
				if name.IsExported() {
					out = append(out, "method "+s.Name.Name+"."+name.Name)
				}
			}
		}
	}
	return out
}
