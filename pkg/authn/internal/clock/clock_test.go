package clock

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
)

const localZoneChild = "SPEED_AUTHN_CLOCK_LOCAL_ZONE_CHILD"

// inNewYorkLocalZone reports whether the calling test runs in a process whose
// local zone is America/New_York. Otherwise it reruns the test in such a child
// process, fails t unless the child passes, and reports false so the caller
// returns: assigning time.Local would race with this process's own readers.
func inNewYorkLocalZone(t *testing.T) bool {
	t.Helper()
	if os.Getenv(localZoneChild) != "" {
		if _, offset := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.Local).Zone(); offset != -5*60*60 {
			t.Fatalf("the child's local zone is %d seconds from UTC in January, want -18000 (America/New_York)", offset)
		}
		return true
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locating the test binary: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(time.Minute))
	defer cancel()
	child := exec.CommandContext(ctx, exe, "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	child.Env = append(os.Environ(), "TZ=America/New_York", localZoneChild+"=1")
	out, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("the case failed in a process whose local zone is America/New_York: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--- PASS: "+t.Name()) {
		t.Fatalf("the child process did not run the case:\n%s", out)
	}
	return false
}

// TestNowIsInUTCWhateverTheLocalZoneIs holds that Now is in UTC whatever the local zone is.
func TestNowIsInUTCWhateverTheLocalZoneIs(t *testing.T) {
	if !inNewYorkLocalZone(t) {
		return
	}

	if got := Now().Location(); got != time.UTC {
		t.Errorf("Now() is in %v, want UTC", got)
	}
	if got := Source(nil).Now().Location(); got != time.UTC {
		t.Errorf("zero Source reads in %v, want UTC", got)
	}
}

// TestTheZeroSourceReadsTheSystemClock holds that a consumer never handed a source still gets a real time.
func TestTheZeroSourceReadsTheSystemClock(t *testing.T) {
	var s Source

	before := time.Now()
	got := s.Now()
	after := time.Now()

	if got.Before(before.Add(-time.Second)) || got.After(after.Add(time.Second)) {
		t.Errorf("zero Source read %v, want a time between %v and %v", got, before, after)
	}
}

// TestASourceInAnotherZoneYieldsTheSameInstantInUTC holds that normalising a reading keeps the instant.
func TestASourceInAnotherZoneYieldsTheSameInstantInUTC(t *testing.T) {
	zone := time.FixedZone("UTC-5", -5*60*60)
	at := time.Date(2026, 10, 11, 7, 0, 0, 0, zone)

	got := Source(func() time.Time { return at }).Now()

	if got.Location() != time.UTC {
		t.Errorf("Location() = %v, want UTC", got.Location())
	}
	if !got.Equal(at) {
		t.Errorf("instant moved: got %v, want %v", got, at)
	}
	if want := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC); got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestUTCConvertsANonUTCTimeAndKeepsTheZeroTimeZero holds that a set time moves to UTC and an unset one stays zero.
func TestUTCConvertsANonUTCTimeAndKeepsTheZeroTimeZero(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*60*60)
	at := time.Date(2026, 1, 2, 3, 4, 5, 6, zone)

	if got := UTC(at); got.Location() != time.UTC || !got.Equal(at) {
		t.Errorf("UTC(%v) = %v, want the same instant in UTC", at, got)
	}

	zero := UTC(time.Time{})
	if !zero.IsZero() {
		t.Errorf("UTC(zero) = %v, want the zero time", zero)
	}
	if zero != (time.Time{}) {
		t.Errorf("UTC(zero) is not identical to the zero value: %#v", zero)
	}
}

// TestASourceReturningTheZeroTimeStaysZero holds that a source returning the zero time keeps it zero.
func TestASourceReturningTheZeroTimeStaysZero(t *testing.T) {
	got := Source(func() time.Time { return time.Time{} }).Now()
	if !got.IsZero() {
		t.Errorf("got %v, want the zero time", got)
	}
}

// TestFromReadsTheClockAndRawKeepsItsReading holds that From follows the
// supplied clock through Now in UTC and through Raw as the clock read it.
func TestFromReadsTheClockAndRawKeepsItsReading(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*60*60)
	at := time.Date(2027, 5, 6, 15, 0, 0, 0, zone)
	manual := clocktest.New(at)
	s := From(manual)

	if got := s.Now(); got.Location() != time.UTC || !got.Equal(at) {
		t.Errorf("From(manual).Now() = %v, want %v in UTC", got, at)
	}
	if got := s.Raw()(); !got.Equal(at) || got.Location() != zone {
		t.Errorf("From(manual).Raw() = %v, want the clock's reading in %v", got, zone)
	}
	if got := From(nil); got != nil {
		t.Errorf("From(nil) = %v, want the zero Source", got)
	}
}

// TestAReadingIsAWallClockInstant holds that a reading has no monotonic part,
// so in-memory lifetimes must not be measured with it.
func TestAReadingIsAWallClockInstant(t *testing.T) {
	const monotonic = "m="
	if !strings.Contains(time.Now().String(), monotonic) {
		t.Skip("this platform's time.Now carries no monotonic reading")
	}
	for name, got := range map[string]time.Time{
		"Now":        Now(),
		"UTC":        UTC(time.Now()),
		"Source.Now": Source(nil).Now(),
		"a source":   Source(time.Now).Now(),
	} {
		if strings.Contains(got.String(), monotonic) {
			t.Errorf("%s carries a monotonic reading", name)
		}
	}
}
