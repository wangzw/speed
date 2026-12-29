package dbsuite

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/log"
)

// failedStatement is the message of the record the database module's logger
// writes for a statement that failed.
const failedStatement = "statement failed"

// StatementLog is a log capability for an assembly under test. It keeps the
// failed-statement records written through it, and the test that made it fails
// at its end for every one no ClaimFailures call took; every other record goes
// unchanged to the process default logger, or to the handler ForwardTo set.
// Safe for concurrent use.
type StatementLog struct {
	mu      sync.Mutex
	failed  []failedRecord
	forward slog.Handler
}

type failedRecord struct {
	level     slog.Level
	statement string
}

func listed(records []failedRecord) string {
	var b strings.Builder
	for _, r := range records {
		fmt.Fprintf(&b, "\n\t%s statement=%q", r.level, r.statement)
	}
	return b.String()
}

var _ log.Logger = (*StatementLog)(nil)

// NewStatementLog returns an empty log whose unclaimed failed statements fail
// t when t ends.
func NewStatementLog(t testing.TB) *StatementLog {
	l := new(StatementLog)
	t.Cleanup(func() {
		if unclaimed := l.take(); len(unclaimed) > 0 {
			t.Errorf("%d failed statements were logged that no case claimed:%s", len(unclaimed), listed(unclaimed))
		}
	})
	return l
}

// Module returns the descriptor that delivers the log as the log capability
// from its New.
func (l *StatementLog) Module() core.Module {
	return core.Module{
		Name:     "statementlog",
		Provides: []core.Provision{{Token: (*log.Logger)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return l, nil },
	}
}

// Named returns a logger whose records carry name as their module attribute.
func (l *StatementLog) Named(name string) *slog.Logger {
	l.mu.Lock()
	next := l.forward
	l.mu.Unlock()
	if next == nil {
		next = log.Default().Handler()
	}
	return slog.New(statementHandler{into: l, next: next}).With(log.ModuleAttrKey, name)
}

// ForwardTo makes h, in place of the process default logger, the destination
// of the records other than failed statements written through the loggers
// Named returns from then on.
func (l *StatementLog) ForwardTo(h slog.Handler) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.forward = h
}

// Redaction returns a registration that keeps no rule.
func (l *StatementLog) Redaction() log.Redaction { return noRules{} }

// ClaimFailures fails t unless want failed statements were logged since the
// previous claim, and takes them, so the end of the test does not report them
// again.
func (l *StatementLog) ClaimFailures(t testing.TB, want int) {
	t.Helper()
	if got := l.take(); len(got) != want {
		t.Errorf("%d failed statements were logged, want %d:%s", len(got), want, listed(got))
	}
}

func (l *StatementLog) take() []failedRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	failed := l.failed
	l.failed = nil
	return failed
}

var remembered sync.Map

// Remember makes the log the one StatementLogOf returns for key until t ends.
func (l *StatementLog) Remember(t testing.TB, key any) {
	remembered.Store(key, l)
	t.Cleanup(func() { remembered.CompareAndDelete(key, l) })
}

// StatementLogOf returns the log remembered for key, and fails t when there
// is none.
func StatementLogOf(t testing.TB, key any) *StatementLog {
	t.Helper()
	if found, ok := remembered.Load(key); ok {
		if l, ok := found.(*StatementLog); ok {
			return l
		}
	}
	t.Fatalf("no statement log is remembered for the %T", key)
	return nil
}

type statementHandler struct {
	into *StatementLog
	next slog.Handler
}

func (statementHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h statementHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Message != failedStatement {
		if !h.next.Enabled(ctx, r.Level) {
			return nil
		}
		return h.next.Handle(ctx, r)
	}
	record := failedRecord{level: r.Level}
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "statement" {
			record.statement = a.Value.String()
		}
		return true
	})
	h.into.mu.Lock()
	h.into.failed = append(h.into.failed, record)
	h.into.mu.Unlock()
	return nil
}

func (h statementHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return statementHandler{into: h.into, next: h.next.WithAttrs(attrs)}
}

func (h statementHandler) WithGroup(name string) slog.Handler {
	return statementHandler{into: h.into, next: h.next.WithGroup(name)}
}

type noRules struct{}

func (noRules) AddKeys(...string)              {}
func (noRules) AddPattern(string, log.Matcher) {}

// sensitiveItems are the keys of the items a database module declares
// sensitive.
var sensitiveItems = []string{"dsn", "encryption-key", "encryption-retired-keys"}

// Diagnostics collects the diagnostics a configuration load writes. Safe for
// concurrent use; Check reads it once the load has stopped writing.
type Diagnostics struct {
	mu      sync.Mutex
	written strings.Builder
}

// Write appends p to the diagnostics collected and never fails.
func (d *Diagnostics) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.written.Write(p)
}

// Check fails t unless the lines written are one sensitive-item line for each
// sensitive item of the database module named module, plus every line of
// expected, each once and in any order. An empty module expects no
// sensitive-item line.
func (d *Diagnostics) Check(t testing.TB, module string, expected ...string) {
	t.Helper()
	d.mu.Lock()
	written := d.written.String()
	d.mu.Unlock()

	var wanted []string
	for _, text := range expected {
		wanted = append(wanted, strings.Split(text, "\n")...)
	}
	seen := make(map[string]int, len(sensitiveItems))
	if written != "" {
		for line := range strings.SplitSeq(strings.TrimSuffix(written, "\n"), "\n") {
			if i := slices.Index(wanted, line); i >= 0 {
				wanted = slices.Delete(wanted, i, i+1)
			} else if key, ok := sensitiveItem(module, line); ok {
				seen[key]++
			} else {
				t.Errorf("the configuration load wrote a diagnostic no case expects: %s", line)
			}
		}
	}
	for _, line := range wanted {
		t.Errorf("the configuration load did not write the expected diagnostic: %s", line)
	}
	if module == "" {
		return
	}
	for _, key := range sensitiveItems {
		if n := seen[key]; n != 1 {
			t.Errorf("the configuration load wrote %d lines for the sensitive item %s.%s, want one", n, module, key)
		}
	}
}

func sensitiveItem(module, line string) (string, bool) {
	if module == "" {
		return "", false
	}
	for _, key := range sensitiveItems {
		if strings.HasPrefix(line, `config: sensitive item "`+module+"."+key+`" takes its value from `) {
			return key, true
		}
	}
	return "", false
}
