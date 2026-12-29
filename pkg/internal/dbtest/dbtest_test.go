package dbtest

import (
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// recordingTB records the failures a fixture reports instead of failing the test, and ends the
// calling goroutine on Fatalf as testing.T does.
type recordingTB struct {
	testing.TB
	mu       sync.Mutex
	fatals   []string
	failures []string
}

func (*recordingTB) Helper() {}

func (r *recordingTB) Fatalf(format string, args ...any) {
	r.mu.Lock()
	r.fatals = append(r.fatals, fmt.Sprintf(format, args...))
	r.mu.Unlock()
	runtime.Goexit()
}

func (r *recordingTB) Errorf(format string, args ...any) {
	r.mu.Lock()
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
	r.mu.Unlock()
}

// runRecording runs fixture on its own goroutine, so that a Fatalf ends only that goroutine, and
// returns what the fixture reported.
func runRecording(t *testing.T, fixture func(testing.TB)) *recordingTB {
	t.Helper()
	recorder := &recordingTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fixture(recorder)
	}()
	<-done
	return recorder
}

// TestSQLiteInADirectoryNameWithURLMetacharacters reproduces the failure a locator built by
// concatenation has.
func TestSQLiteInADirectoryNameWithURLMetacharacters(t *testing.T) {
	for range 2 {
		t.Run("same", func(t *testing.T) {
			if db := SQLite(t, ":memory:", nil); db == nil {
				t.Fatal("the fixture delivered no handle")
			}
		})
	}
}

// TestTheDefaultLocatorSurvivesURLMetacharacters checks that a file path containing #, ? or a space
// reads back unchanged from its default locator.
func TestTheDefaultLocatorSurvivesURLMetacharacters(t *testing.T) {
	for _, path := range []string{
		"/tmp/a#1/config.json",
		"/tmp/a?b/config.json",
		"/tmp/a b/config.json",
	} {
		parsed, err := url.Parse(defaultLocator(path))
		if err != nil {
			t.Fatalf("parsing the locator for %q: %v", path, err)
		}
		if parsed.Path != path {
			t.Errorf("the locator for %q reads back as %q", path, parsed.Path)
		}
	}
}

// TestSQLiteFailsOnAnUnexpectedDiagnostic checks that a diagnostic other than a sensitive item
// notice of the engine fails the calling test and is listed, instead of going to the process's
// stderr.
func TestSQLiteFailsOnAnUnexpectedDiagnostic(t *testing.T) {
	t.Setenv(hostPrefix+"_STRAY", "1")
	recorder := runRecording(t, func(tb testing.TB) { SQLite(tb, ":memory:", nil) })
	if len(recorder.fatals) != 0 {
		t.Fatalf("the fixture failed fatally: %q", recorder.fatals)
	}
	if len(recorder.failures) != 1 || !strings.Contains(recorder.failures[0], hostPrefix+"_STRAY") {
		t.Errorf("the fixture reported %q, want one failure naming %s_STRAY", recorder.failures, hostPrefix)
	}
}

// TestUnexpectedDiagnosticsLetsOnlyTheNamespacesSensitiveItemsThrough checks that a sensitive
// item notice outside the loaded namespace, and any other line, is reported.
func TestUnexpectedDiagnosticsLetsOnlyTheNamespacesSensitiveItemsThrough(t *testing.T) {
	own := `config: sensitive item "db.sqlite.dsn" takes its value from the primary config source`
	foreign := `config: sensitive item "db.postgres.dsn" takes its value from its declared default`
	sibling := `config: sensitive item "db.sqlite2.dsn" takes its value from its declared default`
	reworded := `config: sensitive item "db.sqlite.dsn" was set`
	stray := `config: environment variable X_STRAY is set under the "X" prefix and no input item reads it, so it is ignored`
	got := unexpectedDiagnostics("db.sqlite", strings.Join([]string{own, foreign, "", sibling, reworded, stray}, "\n")+"\n")
	want := []string{foreign, sibling, reworded, stray}
	if !slices.Equal(got, want) {
		t.Errorf("unexpectedDiagnostics reported %q, want %q", got, want)
	}
}

// TestSQLiteStaysQuietOnItsOwnSensitiveItems checks that the notices for the engine's own
// sensitive items are expected and fail nothing.
func TestSQLiteStaysQuietOnItsOwnSensitiveItems(t *testing.T) {
	recorder := runRecording(t, func(tb testing.TB) { SQLite(tb, ":memory:", nil) })
	if len(recorder.fatals) != 0 || len(recorder.failures) != 0 {
		t.Errorf("the fixture failed fatally with %q and reported %q, want neither", recorder.fatals, recorder.failures)
	}
}
