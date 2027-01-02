package sqlite_test

import (
	"bytes"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/db/internal/dbsuite"
	"github.com/vislake/speed/pkg/db/sqlite"
)

// TestNoBoundValueReachesTheOutput runs the engine-neutral logging case on the handle this engine's
// module delivers.
func TestNoBoundValueReachesTheOutput(t *testing.T) {
	dbsuite.BoundValuesReachNoOutput(t, sqlite.ModuleName, "result code 1299",
		func(t *testing.T) string { return filepath.Join(t.TempDir(), "logged.db") },
		rerun,
		func(t *testing.T, dsn string) *gorm.DB { return deliverWith(t, false, dsn).DB() })
}

// TestTheStatementLogPassesOnEveryRecordButAFailedStatement checks that the statement log keeps
// the failed statements for the cases to claim and passes every other record on unchanged.
func TestTheStatementLogPassesOnEveryRecordButAFailedStatement(t *testing.T) {
	var forwarded bytes.Buffer
	statements := dbsuite.NewStatementLog(t)
	statements.ForwardTo(slog.NewTextHandler(&forwarded, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	}))
	logger := statements.Named(sqlite.ModuleName)
	logger.Warn("slow statement", "statement", "SELECT 1")
	logger.Error("gorm error", "error", "no such table")
	logger.Error("statement failed", "statement", "INSERT INTO widgets (id) VALUES (1)")

	statements.ClaimFailures(t, 1)
	want := `level=WARN msg="slow statement" module=` + sqlite.ModuleName + ` statement="SELECT 1"` + "\n" +
		`level=ERROR msg="gorm error" module=` + sqlite.ModuleName + ` error="no such table"` + "\n"
	if got := forwarded.String(); got != want {
		t.Errorf("the records passed on are\n%s\nwant\n%s", got, want)
	}
}

func rerun(t *testing.T, variable string) (stdout, stderr []byte, err error) {
	child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
	child.Env = append(os.Environ(), variable)
	var out, errOut bytes.Buffer
	child.Stdout, child.Stderr = &out, &errOut
	err = child.Run()
	return out.Bytes(), errOut.Bytes(), err
}
