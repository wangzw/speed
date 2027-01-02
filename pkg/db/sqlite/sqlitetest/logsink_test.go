package sqlitetest_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/db/sqlite/sqlitetest"
	"github.com/vislake/speed/pkg/log"
)

// logTB records what Log receives in place of the test's own output.
type logTB struct {
	testing.TB
	mu    sync.Mutex
	lines []string
}

func (l *logTB) Log(args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprint(args...))
}

func (l *logTB) records() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// refuseAWrite opens the fixture with opts and writes inside a read-only transaction, which
// SQLite refuses, and returns the error the transaction gives.
func refuseAWrite(t testing.TB, opts sqlitetest.Options) error {
	t.Helper()
	database := sqlitetest.OpenWith(t, opts, migrationModule("widgets-migrations", "0001_widgets.sql", widgetsMigration))
	return database.DB().Transaction(func(tx *gorm.DB) error {
		return tx.Exec("INSERT INTO widgets (id) VALUES (1)").Error
	}, &sql.TxOptions{ReadOnly: true})
}

type noRedaction struct{}

func (noRedaction) AddKeys(...string)              {}
func (noRedaction) AddPattern(string, log.Matcher) {}

// probeLogger is a log provider a host's own test assembly would give the fixture.
type probeLogger struct {
	mu    sync.Mutex
	names []string
}

func (p *probeLogger) Named(name string) *slog.Logger {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.names = append(p.names, name)
	return slog.New(slog.DiscardHandler)
}

func (*probeLogger) Redaction() log.Redaction { return noRedaction{} }

func (p *probeLogger) module() core.Module {
	return core.Module{
		Name:     "probe-log",
		Provides: []core.Provision{{Token: (*log.Logger)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return p, nil },
	}
}

// TestLogRoutesAnExpectedStatementErrorToTheGivenTB checks that the failed-statement record of
// a write the test provoked on purpose reaches the TB given as Options.Log.
func TestLogRoutesAnExpectedStatementErrorToTheGivenTB(t *testing.T) {
	rec := &logTB{TB: t}
	err := refuseAWrite(t, sqlitetest.Options{Log: rec})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "readonly") {
		t.Fatalf("the write in the read-only transaction gave %v, want a readonly refusal", err)
	}
	for _, line := range rec.records() {
		if strings.Contains(line, "level=ERROR") && strings.Contains(line, "statement failed") &&
			strings.Contains(line, "module="+sqlite.ModuleName) {
			return
		}
	}
	t.Errorf("no record with level=ERROR, statement failed and module=%s reached the TB; it received %q",
		sqlite.ModuleName, rec.records())
}

// TestARefusedDuplicateKeyIsNotWrittenAsAFailedStatement checks that a row its primary key refuses
// reaches the caller as gorm.ErrDuplicatedKey and is written as no ERROR record, while a write
// refused for another reason on the same database still is.
func TestARefusedDuplicateKeyIsNotWrittenAsAFailedStatement(t *testing.T) {
	rec := &logTB{TB: t}
	database := sqlitetest.OpenWith(t, sqlitetest.Options{Log: rec},
		migrationModule("widgets-migrations", "0001_widgets.sql", widgetsMigration))
	if err := database.DB().Exec("INSERT INTO widgets (id) VALUES (1)").Error; err != nil {
		t.Fatalf("writing the first row: %v", err)
	}
	err := database.DB().Exec("INSERT INTO widgets (id) VALUES (1)").Error
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("a second row under the same key gave %v, want gorm.ErrDuplicatedKey in its chain", err)
	}
	for _, line := range rec.records() {
		if strings.Contains(line, "level=ERROR") {
			t.Errorf("the refused duplicate was written as an ERROR record: %s", line)
		}
	}

	if err := database.DB().Exec("INSERT INTO widgets_missing (id) VALUES (1)").Error; err == nil {
		t.Fatal("a write to a table that does not exist succeeded")
	}
	for _, line := range rec.records() {
		if strings.Contains(line, "level=ERROR") && strings.Contains(line, "statement failed") {
			return
		}
	}
	t.Errorf("the write to a missing table wrote no ERROR record either, so the TB receives none: %q",
		rec.records())
}

const logChildEnv = "SPEED_SQLITETEST_LOG_CHILD"

// TestLogKeepsTheRecordOffStandardOutput checks that, with Options.Log, the failed-statement
// record is not written to the process's standard output, and that without it the record is
// (the record's default destination), so the first check tells a routed record from a missing one.
func TestLogKeepsTheRecordOffStandardOutput(t *testing.T) {
	switch os.Getenv(logChildEnv) {
	case "with":
		refuseAWrite(t, sqlitetest.Options{Log: &logTB{TB: t}})
		return
	case "without":
		refuseAWrite(t, sqlitetest.Options{})
		return
	}
	run := func(mode string) string {
		child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
		child.Env = append(os.Environ(), logChildEnv+"="+mode)
		var out bytes.Buffer
		child.Stdout = &out
		if err := child.Run(); err != nil {
			t.Fatalf("the child run %q failed: %v\n%s", mode, err, out.String())
		}
		return out.String()
	}
	if out := run("without"); !strings.Contains(out, "statement failed") {
		t.Errorf("without Log the standard output lacks the failed-statement record: %q", out)
	}
	if out := run("with"); strings.Contains(out, "statement failed") {
		t.Errorf("with Log the failed-statement record still reached the standard output: %q", out)
	}
}

// TestLogDefaultLeavesTheAssemblyUnchanged checks that without Options.Log the fixture provides
// no log capability of its own: a given module's provider is the one db.sqlite takes up.
func TestLogDefaultLeavesTheAssemblyUnchanged(t *testing.T) {
	probe := &probeLogger{}
	sqlitetest.Open(t, probe.module())
	probe.mu.Lock()
	defer probe.mu.Unlock()
	if len(probe.names) != 1 || probe.names[0] != sqlite.ModuleName {
		t.Errorf("the given provider was asked to name loggers for %q, want [%q]", probe.names, sqlite.ModuleName)
	}
}

// TestLogWithAGivenLogProviderFails checks that a given module that provides the log capability
// beside Options.Log fails the test through the assembly, as the capability has two providers.
func TestLogWithAGivenLogProviderFails(t *testing.T) {
	recorder := &recordingTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		sqlitetest.OpenWith(recorder, sqlitetest.Options{Log: &logTB{TB: t}}, (&probeLogger{}).module())
	}()
	<-done
	fatals := recorder.fatals()
	if len(fatals) != 1 || !strings.Contains(fatals[0], core.ErrAmbiguousProvider.Error()) {
		t.Errorf("Fatalf calls = %q, want one carrying %q", fatals, core.ErrAmbiguousProvider)
	}
}
