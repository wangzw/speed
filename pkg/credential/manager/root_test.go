package manager

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"
)

// rootLogSink collects what a text handler writes, one record per line.
type rootLogSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *rootLogSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

// atLevel returns the records written at level, such as "WARN".
func (s *rootLogSink) atLevel(level string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for line := range strings.SplitSeq(s.buf.String(), "\n") {
		if strings.Contains(line, " level="+level+" ") {
			out = append(out, line)
		}
	}
	return out
}

func (s *rootLogSink) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// rootFixture is a manager whose directory-root is a fresh temporary
// directory, with the guard under test and the log it writes.
type rootFixture struct {
	tm    *testManager
	dir   string
	guard *rootGuard
	logs  *rootLogSink
}

func newRootFixture(t *testing.T, e engine) rootFixture {
	t.Helper()
	dir := t.TempDir()
	return newRootFixtureAt(t, e, dir)
}

func newRootFixtureAt(t *testing.T, e engine, dir string) rootFixture {
	t.Helper()
	tm := newTestManager(t, e, withConfig(config{directoryRoot: dir}))
	logs := &rootLogSink{}
	tm.m.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return rootFixture{tm: tm, dir: dir, guard: newRootGuard(tm.m), logs: logs}
}

// replica returns a guard of a second manager that shares the database and the
// directory root of f, as another replica of the deployment would.
func (f rootFixture) replica(t *testing.T) (*rootGuard, *rootLogSink) {
	t.Helper()
	m, err := newManager(deps{
		DB:         f.tm.database.DB(),
		Dialect:    f.tm.database.Dialect(),
		BlindIndex: f.tm.database.BlindIndex,
		Tunables:   newFakeTunables(),
		Config:     config{directoryRoot: f.dir},
		Clock:      f.tm.clock,
		Catalog:    f.tm.database.roster,
		TxCatalog:  f.tm.m.txCatalog,
	})
	if err != nil {
		t.Fatalf("building the second replica: %v", err)
	}
	logs := &rootLogSink{}
	m.logger = slog.New(slog.NewTextHandler(logs, nil))
	return newRootGuard(m), logs
}

func (f rootFixture) rows(t *testing.T) []rootRow {
	t.Helper()
	var rows []rootRow
	if err := f.tm.database.session(t).Find(&rows).Error; err != nil {
		t.Fatalf("reading the root table: %v", err)
	}
	return rows
}

// onlyRow returns the one row of the root table and fails when there is not
// exactly one.
func (f rootFixture) onlyRow(t *testing.T) rootRow {
	t.Helper()
	rows := f.rows(t)
	if len(rows) != 1 {
		t.Fatalf("the root table holds %d rows, want 1: %+v", len(rows), rows)
	}
	return rows[0]
}

func (f rootFixture) markerPath() string { return filepath.Join(f.dir, rootMarkerFile) }

func (f rootFixture) markerContent(t *testing.T) string {
	t.Helper()
	content, err := os.ReadFile(f.markerPath())
	if err != nil {
		t.Fatalf("reading the marker file: %v", err)
	}
	return string(content)
}

// TestRootFirstUseWritesMarker checks that the first judgement of an empty root
// inserts the row, writes the marker file with permissions 0600 and records
// it, and that the next judgement changes nothing.
func TestRootFirstUseWritesMarker(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRootFixture(t, e)
		if len(f.rows(t)) != 0 {
			t.Fatalf("the root table has a row before the first use")
		}

		if !f.guard.ensure(t.Context()) {
			t.Fatalf("the root is not mounted on first use")
		}

		row := f.onlyRow(t)
		if row.Marker == "" || !row.MarkerWritten {
			t.Errorf("the row after the first use = %+v, want a marker and marker_written set", row)
		}
		if got := f.markerContent(t); got != row.Marker {
			t.Errorf("the marker file holds %q, want the row's marker %q", got, row.Marker)
		}
		info, err := os.Stat(f.markerPath())
		if err != nil {
			t.Fatalf("stat of the marker file: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("the marker file has permissions %o, want 600", perm)
		}
		if !f.guard.ensure(t.Context()) {
			t.Errorf("the root is not mounted at the second judgement")
		}
		if again := f.onlyRow(t); again != row {
			t.Errorf("the row changed at the second judgement: %+v, was %+v", again, row)
		}
	})
}

// TestRootTwoReplicasConverge checks that a replica that read the root table
// empty and then lost the insert to another replica takes up the other's row:
// its insert does nothing, and it writes the other's marker and records it.
func TestRootTwoReplicasConverge(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRootFixture(t, e)
		other, _ := f.replica(t)
		first := newRootRow("marker-of-the-replica-that-came-first")
		var inserted atomic.Bool
		creates := f.tm.database.DB().Callback().Create()
		err := creates.Before("gorm:create").Register("test:root-insert-of-another-replica", func(tx *gorm.DB) {
			if _, ok := tx.Statement.Dest.(*rootRow); !ok || !inserted.CompareAndSwap(false, true) {
				return
			}
			if err := tx.Session(&gorm.Session{NewDB: true}).Create(&first).Error; err != nil {
				t.Errorf("inserting the other replica's row: %v", err)
			}
		})
		if err != nil {
			t.Fatalf("registering the callback: %v", err)
		}

		if !f.guard.ensure(t.Context()) {
			t.Fatalf("the replica that came second did not find the root mounted")
		}

		if !inserted.Load() {
			t.Fatalf("the replica that came second never inserted a row")
		}
		row := f.onlyRow(t)
		if row.Marker != first.Marker || !row.MarkerWritten {
			t.Errorf("the row = %+v, want the first replica's marker with marker_written set", row)
		}
		if got := f.markerContent(t); got != first.Marker {
			t.Errorf("the marker file holds %q, want the first replica's marker %q", got, first.Marker)
		}
		if !other.ensure(t.Context()) {
			t.Errorf("the first replica does not find the root mounted")
		}
	})
}

// TestRootCompletesUnwrittenMarker checks that a replica finding a row whose
// marker is not yet written writes that marker and records it.
func TestRootCompletesUnwrittenMarker(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRootFixture(t, e)
		seeded := newRootRow("marker-left-unwritten")
		if err := f.tm.database.session(t).Create(&seeded).Error; err != nil {
			t.Fatalf("seeding the root row: %v", err)
		}
		other, _ := f.replica(t)

		if !other.ensure(t.Context()) {
			t.Fatalf("the replica did not complete the marker")
		}

		if got := f.markerContent(t); got != seeded.Marker {
			t.Errorf("the marker file holds %q, want the row's marker %q", got, seeded.Marker)
		}
		row := f.onlyRow(t)
		if row.Marker != seeded.Marker || !row.MarkerWritten {
			t.Errorf("the row = %+v, want the seeded marker with marker_written set", row)
		}
		if !f.guard.ensure(t.Context()) {
			t.Errorf("the first replica does not find the completed root mounted")
		}
	})
}

// TestRootMissingMarkerAfterWritten checks that once the marker is recorded, a
// missing marker file or a root that cannot be opened is not mounted and that
// neither the file nor the row is written again.
func TestRootMissingMarkerAfterWritten(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		t.Run("marker file removed", func(t *testing.T) {
			f := newRootFixture(t, e)
			if !f.guard.ensure(t.Context()) {
				t.Fatalf("the root is not mounted on first use")
			}
			written := f.onlyRow(t)
			if err := os.Remove(f.markerPath()); err != nil {
				t.Fatalf("removing the marker file: %v", err)
			}

			if f.guard.ensure(t.Context()) {
				t.Errorf("the root is mounted without its marker file")
			}

			if _, err := os.Stat(f.markerPath()); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the marker file was written again: stat answered %v", err)
			}
			if row := f.onlyRow(t); row != written {
				t.Errorf("the row changed: %+v, was %+v", row, written)
			}
		})
		t.Run("root directory absent", func(t *testing.T) {
			f := newRootFixtureAt(t, e, filepath.Join(t.TempDir(), "absent"))

			if f.guard.ensure(t.Context()) {
				t.Errorf("a root that does not exist is mounted")
			}

			if rows := f.rows(t); len(rows) != 0 {
				t.Errorf("the root table gained rows for a root that cannot be opened: %+v", rows)
			}
			if _, err := os.Stat(f.dir); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the root directory was created: stat answered %v", err)
			}
		})
	})
}

// TestRootMarkerMismatch checks that a marker file holding another marker is
// not mounted and is left as it is.
func TestRootMarkerMismatch(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRootFixture(t, e)
		if !f.guard.ensure(t.Context()) {
			t.Fatalf("the root is not mounted on first use")
		}
		written := f.onlyRow(t)
		if err := os.WriteFile(f.markerPath(), []byte("a-marker-of-another-deployment"), 0o600); err != nil {
			t.Fatalf("replacing the marker file: %v", err)
		}

		if f.guard.ensure(t.Context()) {
			t.Errorf("the root is mounted although its marker names another deployment")
		}

		if got := f.markerContent(t); got != "a-marker-of-another-deployment" {
			t.Errorf("the marker file was rewritten: it holds %q", got)
		}
		if row := f.onlyRow(t); row != written {
			t.Errorf("the row changed: %+v, was %+v", row, written)
		}
	})
}

// TestRootNotConfigured checks that without directory-root the root is not
// mounted and the table gains no row.
func TestRootNotConfigured(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e)
		guard := newRootGuard(tm.m)

		if guard.ensure(t.Context()) {
			t.Errorf("the root is mounted although directory-root is not configured")
		}

		var rows []rootRow
		if err := tm.database.session(t).Find(&rows).Error; err != nil {
			t.Fatalf("reading the root table: %v", err)
		}
		if len(rows) != 0 {
			t.Errorf("the root table gained rows without a configured root: %+v", rows)
		}
	})
}

// TestRootReverifiedEachCall checks that every judgement reads the marker
// file afresh, so that the verdict follows the file going and coming back.
func TestRootReverifiedEachCall(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRootFixture(t, e)
		if !f.guard.ensure(t.Context()) {
			t.Fatalf("the root is not mounted on first use")
		}
		marker := f.onlyRow(t).Marker

		if err := os.Remove(f.markerPath()); err != nil {
			t.Fatalf("removing the marker file: %v", err)
		}
		if f.guard.ensure(t.Context()) {
			t.Errorf("the root is still mounted after its marker file was removed")
		}

		if err := os.WriteFile(f.markerPath(), []byte(marker), 0o600); err != nil {
			t.Fatalf("restoring the marker file: %v", err)
		}
		if !f.guard.ensure(t.Context()) {
			t.Errorf("the root is not mounted after its marker file came back")
		}
	})
}

// TestRootLogsOnTransitionOnly checks that the Warn is written when a root
// judged mounted turns unmounted and the Info when it is mounted again, once
// per change, without the root's path or marker, and that a guard whose first
// judgement finds the root unmounted writes no Warn.
func TestRootLogsOnTransitionOnly(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newRootFixture(t, e)
		check := func(step string, warns, infos int) {
			t.Helper()
			if got := len(f.logs.atLevel("WARN")); got != warns {
				t.Errorf("%s: %d Warn records, want %d:\n%s", step, got, warns, f.logs.text())
			}
			if got := len(f.logs.atLevel("INFO")); got != infos {
				t.Errorf("%s: %d Info records, want %d:\n%s", step, got, infos, f.logs.text())
			}
		}

		f.guard.ensure(t.Context())
		f.guard.ensure(t.Context())
		check("two judgements of a mounted root", 0, 0)

		marker := f.onlyRow(t).Marker
		if err := os.Remove(f.markerPath()); err != nil {
			t.Fatalf("removing the marker file: %v", err)
		}
		for range 3 {
			f.guard.ensure(t.Context())
		}
		check("three judgements after the marker file went", 1, 0)

		if err := os.WriteFile(f.markerPath(), []byte(marker), 0o600); err != nil {
			t.Fatalf("restoring the marker file: %v", err)
		}
		f.guard.ensure(t.Context())
		f.guard.ensure(t.Context())
		check("two judgements after the marker file came back", 1, 1)

		if text := f.logs.text(); strings.Contains(text, f.dir) || strings.Contains(text, marker) {
			t.Errorf("the log carries the root's path or its marker:\n%s", text)
		}

		if err := os.Remove(f.markerPath()); err != nil {
			t.Fatalf("removing the marker file again: %v", err)
		}
		fresh, freshLogs := f.replica(t)
		fresh.ensure(t.Context())
		fresh.ensure(t.Context())
		if got := len(freshLogs.atLevel("WARN")); got != 0 {
			t.Errorf("a guard whose first judgement finds the root unmounted wrote %d Warn records, want 0:\n%s",
				got, freshLogs.text())
		}
		if err := os.WriteFile(f.markerPath(), []byte(marker), 0o600); err != nil {
			t.Fatalf("restoring the marker file: %v", err)
		}
		fresh.ensure(t.Context())
		if err := os.Remove(f.markerPath()); err != nil {
			t.Fatalf("removing the marker file a third time: %v", err)
		}
		fresh.ensure(t.Context())
		fresh.ensure(t.Context())
		if got := len(freshLogs.atLevel("WARN")); got != 1 {
			t.Errorf("a guard that found the root mounted and then not wrote %d Warn records, want 1:\n%s",
				got, freshLogs.text())
		}
	})
}
