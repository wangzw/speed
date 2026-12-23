package session

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/gate"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
)

func waitForSessionClock(what string, cond func() bool) error {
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
			return fmt.Errorf("timed out waiting for %s", what)
		case <-tick.C:
		}
	}
}

func driveSessionClock(t *testing.T, manual *clocktest.Manual, action func(context.Context, *core.Registry, *fakeAccounts) error) error {
	t.Helper()
	d := dialects[0]
	database := d.open(t, d.newDSN(t))
	applyMigration(t, database.DB(), d)
	mounter := mounttest.New(t)
	accounts := newFakeAccounts()
	accounts.add(alice, nil)
	reader := authntest.ConfigReaderAll(t,
		`{"authn":{"gate":{"mount":{"public-url":"https://app.example.com"}}}}`, Module(), gate.Module())

	reg := core.New()
	reg.Register(Module())
	reg.Register(standIn(dbModule, (*db.Database)(nil)))
	reg.Register(standIn(mountModule, (*mount.Mounter)(nil)))
	reg.Register(standIn(accountsModule, (*authn.Accounts)(nil)))
	reg.Register(config.Module())
	reg.Register(pkgclock.Module())
	reg.Supply(database, dbModule)
	reg.Supply(mounter, mountModule)
	reg.Supply(accounts, accountsModule)
	reg.Supply(reader, config.ModuleName)
	reg.Supply(manual, pkgclock.ModuleName)
	return reg.Drive(t.Context(), core.Drive{
		Depth: core.StageStart,
		Participants: []string{
			ModuleName, dbModule, mountModule, accountsModule, config.ModuleName, pkgclock.ModuleName,
		},
		Action: func(ctx context.Context, reg *core.Registry) error {
			return action(ctx, reg, accounts)
		},
	})
}

// TestTheSessionModuleTakesItsTimeFromTheClock checks that a session module
// built by the registry reads its times, cache lifetimes and sweep interval
// from the supplied clock.
func TestTheSessionModuleTakesItsTimeFromTheClock(t *testing.T) {
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	manual := clocktest.New(start)
	err := driveSessionClock(t, manual, func(ctx context.Context, reg *core.Registry, fake *fakeAccounts) error {
		sessions, err := core.Resolve[authn.Sessions](reg)
		if err != nil {
			return err
		}
		p, _ := sessions.(*product)
		if p == nil {
			return fmt.Errorf("the delivered instance is not the session product")
		}
		if waitErr := waitForSessionClock("the sweep timer on the manual clock", func() bool {
			at, ok := manual.NextDeadline()
			return ok && at.Equal(start.Add(sweepInterval))
		}); waitErr != nil {
			return waitErr
		}
		if got := p.clock.Now(); !got.Equal(start) {
			return fmt.Errorf("the product reads %v, want the manual clock's %v", got, start)
		}

		issued, err := sessions.Create(ctx, authn.NewSession{
			Account:   alice,
			Kind:      authn.SessionBrowser,
			Methods:   []authn.Method{authn.MethodPassword},
			Assurance: authn.AssuranceSingle,
			AuthTime:  start,
			Client:    authn.ClientInfo{IP: "192.0.2.7", UserAgent: "test-agent"},
		})
		if err != nil {
			return fmt.Errorf("creating a session: %w", err)
		}
		wantExpires := start.Add(defaults.AbsoluteTimeout)
		if !issued.ExpiresAt.Equal(wantExpires) {
			return fmt.Errorf("the session expires at %v, want %v from the manual clock", issued.ExpiresAt, wantExpires)
		}
		if issued.ExpiresAt.Location() != time.UTC {
			return fmt.Errorf("the session time is in %v, want UTC", issued.ExpiresAt.Location())
		}

		cookie := authn.Credential{Cookie: p.cookie.name(), Value: issued.Token, Peer: "192.0.2.7:1234"}
		fake.gets.Store(0)
		verify := func() error {
			if got := outcomeOf(p.Verify(ctx, cookie)).String(); got != "authenticated" {
				return fmt.Errorf("Verify answered %s, want authenticated", got)
			}
			return nil
		}
		if err := verify(); err != nil {
			return err
		}
		if err := verify(); err != nil {
			return err
		}
		served := fake.gets.Load()
		if served != 1 {
			return fmt.Errorf("the cache served %d account reads, want 1", served)
		}
		manual.Advance(defaults.CheckTTL - time.Nanosecond)
		if err := verify(); err != nil {
			return err
		}
		if got := fake.gets.Load(); got != served {
			return fmt.Errorf("the account was read again before the lifetime passed: %d reads, want %d", got, served)
		}
		manual.Advance(time.Nanosecond)
		if err := verify(); err != nil {
			return err
		}
		if got := fake.gets.Load(); got <= served {
			return fmt.Errorf("the account was not read again after the lifetime passed: %d reads, want more than %d", got, served)
		}

		ended := start.Add(-defaults.Retention - 24*time.Hour)
		if err := p.handle.Exec("UPDATE "+tableName+" SET expires_at = ? WHERE id = ?", ended, string(issued.ID)).Error; err != nil {
			return fmt.Errorf("aging the session: %w", err)
		}
		manual.Advance(sweepInterval)
		return waitForSessionClock("the sweep to delete the ended session", func() bool {
			var n int64
			if err := p.handle.Table(tableName).Where("id = ?", string(issued.ID)).Count(&n).Error; err != nil {
				return false
			}
			return n == 0
		})
	})
	if err != nil {
		t.Fatalf("the session clock case failed: %v", err)
	}
}

// TestStoppingTheSessionSweepDoesNotWaitOnTheClock checks that Stop returns
// within its real bound when the manual clock was never advanced.
func TestStoppingTheSessionSweepDoesNotWaitOnTheClock(t *testing.T) {
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	manual := clocktest.New(start)
	err := driveSessionClock(t, manual, func(ctx context.Context, reg *core.Registry, _ *fakeAccounts) error {
		sessions, err := core.Resolve[authn.Sessions](reg)
		if err != nil {
			return err
		}
		p, _ := sessions.(*product)
		if p == nil {
			return fmt.Errorf("the delivered instance is not the session product")
		}
		if waitErr := waitForSessionClock("the sweep timer on the manual clock", func() bool {
			_, ok := manual.NextDeadline()
			return ok
		}); waitErr != nil {
			return waitErr
		}
		limit := coretest.DeclaredAgainst(t, 0, 500*time.Millisecond, stopWait)
		done := make(chan error, 1)
		began := time.Now()
		go func() { done <- Module().Stop(ctx, reg, p) }()
		select {
		case err := <-done:
			if err != nil {
				return fmt.Errorf("stopping the module: %w", err)
			}
			if took := time.Since(began); took > limit {
				return fmt.Errorf("Stop took %v with the clock never advanced, past the %s bound a prompt "+
					"stop gets", took, limit)
			}
			return nil
		case <-time.After(coretest.Scale(stopWait)):
			return fmt.Errorf("Stop did not return within %s with the clock never advanced",
				coretest.Scale(stopWait))
		}
	})
	if err != nil {
		t.Fatalf("the session stop case failed: %v", err)
	}
}
