package log

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
)

func newManualClockLogger(t *testing.T, manual *clocktest.Manual, cfg Config) *logger {
	t.Helper()
	reg := registryWithReader(&stubReader{cfg: cfg})
	reg.Register(clock.Module())
	reg.Supply(manual, clock.ModuleName)
	instance, err := Module().New(context.Background(), reg)
	if err != nil {
		t.Fatalf("constructing the product with a supplied manual clock failed: %v", err)
	}
	product, ok := instance.(*logger)
	if !ok {
		t.Fatalf("New delivered %T, want this module's own product", instance)
	}
	t.Cleanup(func() { _ = closeLogger(product) })
	return product
}

func waitForClock(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(5 * time.Second))
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestRotationArchiveNameComesFromTheManualClock checks that a rotation names its archive with the
// clock the module read in New.
func TestRotationArchiveNameComesFromTheManualClock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	start := time.Date(2026, 9, 13, 12, 0, 0, 0, time.Local)
	product := newManualClockLogger(t, clocktest.New(start), Config{
		Level:   "info",
		Outputs: []Output{{To: destFile, Format: formatText, Path: path, MaxSizeMB: ptr(1)}},
	})

	product.Named("test").Info(strings.Repeat("x", 1<<20))
	product.Named("test").Info("the record that rotates")

	archives := otherFilesIn(t, dir, "app.log")
	want := "app-" + start.Format(archiveStamp) + ".log"
	if len(archives) != 1 || archives[0] != want {
		t.Errorf("the rotation left %v, want one archive named %q from the manual clock", archives, want)
	}
}

// TestRetentionPruneRunsOnTheManualClock checks that the background prune is armed at one interval
// on the manual clock and removes an over-age archive after an hour passes and not before.
func TestRetentionPruneRunsOnTheManualClock(t *testing.T) {
	dir := t.TempDir()
	start := time.Now().Truncate(time.Second)
	manual := clocktest.New(start)
	archive := makeArchive(t, dir, start.Add(-23*time.Hour-30*time.Minute), 0, "before retention\n")

	newManualClockLogger(t, manual, Config{
		Level: "info",
		Outputs: []Output{{
			To: destFile, Format: formatText, Path: filepath.Join(dir, "app.log"),
			MaxSizeMB: ptr(0), MaxFiles: ptr(0), MaxAgeDays: ptr(1),
		}},
	})

	if !exists(archive) {
		t.Fatalf("the archive %s was deleted before the manual clock advanced", filepath.Base(archive))
	}
	deadline, ok := manual.NextDeadline()
	if !ok || !deadline.Equal(start.Add(time.Hour)) {
		t.Fatalf("the background prune is armed at %v (present %t), want %v",
			deadline, ok, start.Add(time.Hour))
	}

	manual.Advance(time.Hour)
	waitForClock(t, "the background prune to delete the archive past the retention age",
		func() bool { return !exists(archive) })
}

// TestCloseReturnsWithoutAdvancingTheManualClock checks that stopping the background prune
// returns while the manual clock stands still and leaves no timer armed on it.
func TestCloseReturnsWithoutAdvancingTheManualClock(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 9, 13, 12, 0, 0, 0, time.Local)
	manual := clocktest.New(start)
	product := newManualClockLogger(t, manual, Config{
		Level: "info",
		Outputs: []Output{{
			To: destFile, Format: formatText, Path: filepath.Join(dir, "app.log"),
			MaxSizeMB: ptr(0), MaxFiles: ptr(0), MaxAgeDays: ptr(1),
		}},
	})
	deadline, ok := manual.NextDeadline()
	if !ok || !deadline.Equal(start.Add(time.Hour)) {
		t.Fatalf("the background prune is armed at %v (present %t), want %v",
			deadline, ok, start.Add(time.Hour))
	}

	closed := make(chan error, 1)
	go func() { closed <- closeLogger(product) }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("closing the writer failed: %v", err)
		}
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("closing the writer did not return while the manual clock stood still")
	}
	if got := manual.Waiters(); got != 0 {
		t.Errorf("the manual clock holds %d waiters after the close, want the prune timer stopped", got)
	}
}
