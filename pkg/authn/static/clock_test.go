package static

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/verdict"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
)

func waitForStaticClock(what string, cond func() bool) error {
	stop := time.NewTimer(coretest.Scale(5 * time.Second))
	defer stop.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		if cond() {
			return nil
		}
		select {
		case <-stop.C:
			return errors.New("timed out waiting for " + what)
		case <-tick.C:
		}
	}
}

// TestTheStaticModuleTakesItsClockFromTheRegistry checks that the static
// backend built by its descriptor reads the clock the registry supplies and
// stamps AuthTime from it.
func TestTheStaticModuleTakesItsClockFromTheRegistry(t *testing.T) {
	body := `{"authn":{"static":{"subjects":{"alice":"` + cheapEntry(t, "correct horse") + `"}}}}`
	starts := []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, sc := range starts {
		t.Run(sc.name, func(t *testing.T) {
			manual := clocktest.New(sc.start)
			reg := core.New()
			reg.Register(pkgclock.Module())
			reg.Supply(manual, pkgclock.ModuleName)
			reg.Register(core.Module{
				Name:     "stand-in.config",
				Provides: []core.Provision{{Token: (*config.Reader)(nil)}},
			})
			reg.Supply(authntest.ConfigReader(t, Module(), body), "stand-in.config")

			instance, err := Module().New(context.Background(), reg)
			if err != nil {
				t.Fatalf("building the static module: %v", err)
			}
			b, ok := instance.(*backend)
			if !ok {
				t.Fatalf("the module built %T, want the static backend", instance)
			}
			if b.clk != manual {
				t.Error("the static module did not take its clock from the registry")
			}
			got := b.Verify(context.Background(), basic("alice", "correct horse"))
			if outcome(got).String() != "authenticated" {
				t.Fatalf("Verify answered %s, want authenticated: %v", outcome(got), cause(got))
			}
			p := verdict.PrincipalOf(got)
			if !p.AuthTime.Equal(sc.start) {
				t.Errorf("AuthTime = %v, want %v from the manual clock", p.AuthTime, sc.start)
			}
			if p.AuthTime.Location() != time.UTC {
				t.Errorf("AuthTime is in %v, want UTC", p.AuthTime.Location())
			}
		})
	}
}

// TestTheStaticGovernorWaitsOnTheInjectedClock checks that the static backend's
// password governor waits for capacity on the clock its backend was built with.
func TestTheStaticGovernorWaitsOnTheInjectedClock(t *testing.T) {
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	const wait = time.Second
	cfg := moduleConfig{
		Subjects:    map[string]string{"alice": cheapEntry(t, "correct horse")},
		CacheSize:   configDefaults.CacheSize,
		Concurrency: 1,
	}
	r, err := cfg.resolve()
	if err != nil {
		t.Fatalf("resolving the configuration: %v", err)
	}
	manual := clocktest.New(start)
	b := newBackendWithClock(r, manual)
	b.logger = slog.New(slog.DiscardHandler)

	release, err := b.governor.Hold(context.Background(), 0, 0)
	if err != nil {
		t.Fatalf("taking the only slot: %v", err)
	}
	defer release()

	done := make(chan error, 1)
	go func() {
		_, err := b.governor.Hold(context.Background(), 0, wait)
		done <- err
	}()
	if err := waitForStaticClock("the governor's capacity wait on the manual clock", func() bool {
		at, ok := manual.NextDeadline()
		return ok && at.Equal(start.Add(wait))
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Fatalf("the capacity wait returned before the manual clock advanced: %v", err)
	default:
	}
	manual.Advance(wait)
	select {
	case err := <-done:
		if !errors.Is(err, authn.ErrBusy) {
			t.Fatalf("the capacity wait returned %v, want one wrapping %v", err, authn.ErrBusy)
		}
	case <-time.After(coretest.Scale(5 * time.Second)):
		t.Fatal("the capacity wait did not end when the manual clock passed it")
	}
}

// TestTheBackendReadsTheInjectedClock checks that a static backend built with a
// clock stamps each authentication time from that clock, in UTC.
func TestTheBackendReadsTheInjectedClock(t *testing.T) {
	cfg := moduleConfig{
		Subjects:    map[string]string{"alice": cheapEntry(t, "correct horse")},
		CacheSize:   configDefaults.CacheSize,
		Concurrency: configDefaults.Concurrency,
	}
	r, err := cfg.resolve()
	if err != nil {
		t.Fatalf("resolving the configuration: %v", err)
	}
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	manual := clocktest.New(start)
	b := newBackendWithClock(r, manual)
	b.logger = slog.New(slog.DiscardHandler)

	got := b.Verify(context.Background(), basic("alice", "correct horse"))
	if outcome(got).String() != "authenticated" {
		t.Fatalf("Verify answered %s, want authenticated: %v", outcome(got), cause(got))
	}
	p := verdict.PrincipalOf(got)
	if !p.AuthTime.Equal(start) {
		t.Errorf("AuthTime = %v, want %v from the manual clock", p.AuthTime, start)
	}
	if p.AuthTime.Location() != time.UTC {
		t.Errorf("AuthTime is in %v, want UTC", p.AuthTime.Location())
	}
}
