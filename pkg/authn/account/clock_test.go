package account

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/password"
	"github.com/vislake/speed/pkg/authn/provisioning/provisioningtest"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/dbtest"
)

func waitForAccountClock(what string, cond func() bool) error {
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

// TestTheAccountGovernorsWaitOnTheInjectedClock checks that both password
// governors wait for capacity on the clock their product was built with.
func TestTheAccountGovernorsWaitOnTheInjectedClock(t *testing.T) {
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	const wait = time.Second
	cfg := configDefaults
	cfg.PasswordConcurrency = 1
	cfg.SignupConcurrency = 1
	r, err := cfg.resolve()
	if err != nil {
		t.Fatalf("resolving the configuration: %v", err)
	}
	for _, tc := range []struct {
		name     string
		governor func(*product) *password.Governor
	}{
		{
			name:     "password governor",
			governor: func(p *product) *password.Governor { return p.gov },
		},
		{
			name:     "signup governor",
			governor: func(p *product) *password.Governor { return p.signupGov },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manual := clocktest.New(start)
			p := newProduct(stubDatabase{}, r, manual)
			g := tc.governor(p)
			release, err := g.Hold(context.Background(), 0, 0)
			if err != nil {
				t.Fatalf("taking the only slot: %v", err)
			}
			defer release()

			done := make(chan error, 1)
			go func() {
				_, err := g.Hold(context.Background(), 0, wait)
				done <- err
			}()
			if err := waitForAccountClock("the governor's capacity wait on the manual clock", func() bool {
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
					t.Fatalf("the capacity wait returned %v, want one wrapping %v",
						err, authn.ErrBusy)
				}
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Fatal("the capacity wait did not end when the manual clock passed it")
			}
		})
	}
}

// TestTheAccountModuleTakesItsTimeFromTheClock checks that an account module
// built by the registry reads its times and sweep intervals from the supplied
// clock.
func TestTheAccountModuleTakesItsTimeFromTheClock(t *testing.T) {
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "account.db"), nil)
	applyMigrations(t, database.DB(), db.SQLite)
	reader := authntest.ConfigReader(t, Module(), `{}`)
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	manual := clocktest.New(start)

	reg := core.New()
	reg.Register(config.Module())
	reg.Register(standInDBModule(stubDatabase{handle: database.DB(), dialect: database.Dialect()}))
	reg.Register(provisioningtest.Module())
	reg.Register(Module())
	reg.Register(pkgclock.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Supply(manual, pkgclock.ModuleName)

	err := reg.Drive(t.Context(), core.Drive{
		Depth: core.StageStart,
		Participants: []string{
			ModuleName, standInDBName, provisioningtest.ModuleName, config.ModuleName, pkgclock.ModuleName,
		},
		Action: func(_ context.Context, reg *core.Registry) error {
			accounts, err := core.Resolve[authn.Accounts](reg)
			if err != nil {
				return err
			}
			p, _ := accounts.(*product)
			if p == nil {
				return fmt.Errorf("the delivered instance is not the account product")
			}
			if err := waitForAccountClock("the three sweep timers on the manual clock", func() bool {
				return manual.Waiters() >= 3
			}); err != nil {
				return err
			}
			at, ok := manual.NextDeadline()
			if !ok || !at.Equal(start.Add(throttleSweepEvery)) {
				return fmt.Errorf("the next sweep deadline is %v (present %v), want %v", at, ok, start.Add(throttleSweepEvery))
			}
			if got := p.now.Now(); !got.Equal(start) {
				return fmt.Errorf("the product reads %v, want the manual clock's %v", got, start)
			}

			old := start.Add(-defaults.ThrottleDecay - time.Hour)
			if err := p.handle.Exec("INSERT INTO "+tableThrottles+
				" (scope, key_hash, failures, first_failure_at, last_failure_at, locked_until) VALUES (?, ?, ?, ?, ?, NULL)",
				string(authn.ScopeIdentifier), "stale-key", 1, old, old).Error; err != nil {
				return fmt.Errorf("seeding a stale throttle row: %w", err)
			}
			manual.Advance(throttleSweepEvery)
			return waitForAccountClock("the throttle sweep to delete the stale row", func() bool {
				var n int64
				if err := p.handle.Table(tableThrottles).Where("key_hash = ?", "stale-key").Count(&n).Error; err != nil {
					return false
				}
				return n == 0
			})
		},
	})
	if err != nil {
		t.Fatalf("the account clock case failed: %v", err)
	}
}

type clockAccountHook struct {
	authn.AccountLifecycle
	entered chan struct{}
	errs    chan error
}

func (h *clockAccountHook) ServiceSecretRevoked(ctx context.Context, _ authn.AccountID, _ string) error {
	close(h.entered)
	<-ctx.Done()
	err := ctx.Err()
	h.errs <- err
	return err
}

type clockMembershipHook struct {
	authn.MembershipLifecycle
	entered chan struct{}
	errs    chan error
}

func (h *clockMembershipHook) MembershipRemoved(ctx context.Context, _ authn.AccountID, _ string) error {
	close(h.entered)
	<-ctx.Done()
	err := ctx.Err()
	h.errs <- err
	return err
}

// TestTheAccountHookTimeoutFollowsTheClock checks that the lifecycle hooks'
// timeout runs on the injected clock with the manual clock far in the past and
// far in the future and with and without a real request deadline.
func TestTheAccountHookTimeoutFollowsTheClock(t *testing.T) {
	starts := []struct {
		name  string
		start time.Time
	}{
		{name: "manual clock far in the past", start: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
		{name: "manual clock far in the future", start: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	parents := []struct {
		name     string
		deadline time.Duration
	}{
		{name: "no request deadline"},
		{name: "request carries a real one-hour deadline", deadline: time.Hour},
	}
	for _, sc := range starts {
		for _, pc := range parents {
			t.Run(sc.name+"/"+pc.name, func(t *testing.T) {
				manual := clocktest.New(sc.start)
				accountHook := &clockAccountHook{entered: make(chan struct{}), errs: make(chan error, 1)}
				membershipHook := &clockMembershipHook{entered: make(chan struct{}), errs: make(chan error, 1)}
				p := &product{
					clk:             manual,
					logger:          slog.New(slog.DiscardHandler),
					hooks:           []authn.AccountLifecycle{accountHook},
					membershipHooks: []authn.MembershipLifecycle{membershipHook},
				}
				ctx := context.Background()
				if pc.deadline > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, pc.deadline)
					defer cancel()
				}

				cases := []struct {
					name    string
					entered chan struct{}
					errs    chan error
					call    func() error
				}{
					{
						name:    "account lifecycle hook",
						entered: accountHook.entered,
						errs:    accountHook.errs,
						call: func() error {
							return p.callHooks(ctx, "acct-1", nil,
								func(hookCtx context.Context, h authn.AccountLifecycle) error {
									return h.ServiceSecretRevoked(hookCtx, "acct-1", "secret-1")
								})
						},
					},
					{
						name:    "membership lifecycle hook",
						entered: membershipHook.entered,
						errs:    membershipHook.errs,
						call:    func() error { return p.callMembershipHooks(ctx, "acct-1", "tenant-a") },
					},
				}
				for _, tc := range cases {
					t.Run(tc.name, func(t *testing.T) {
						done := make(chan error, 1)
						go func() { done <- tc.call() }()
						select {
						case <-tc.entered:
						case <-time.After(coretest.Scale(5 * time.Second)):
							t.Fatal("the lifecycle hook did not start")
						}
						want := manual.Now().Add(hookTimeout)
						if at, ok := manual.NextDeadline(); !ok || !at.Equal(want) {
							t.Fatalf("the hook timeout is armed at %v (present %v), want %v", at, ok, want)
						}
						select {
						case err := <-done:
							t.Fatalf("the hook returned before the manual clock advanced: %v", err)
						default:
						}
						manual.Advance(hookTimeout)
						select {
						case err := <-done:
							if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, authn.ErrCleanupIncomplete) {
								t.Fatalf("the hook timeout returned %v, want the cleanup failure wrapping %v",
									err, context.DeadlineExceeded)
							}
						case <-time.After(coretest.Scale(5 * time.Second)):
							t.Fatal("the hook did not return when the manual clock passed its timeout")
						}
						select {
						case err := <-tc.errs:
							if !errors.Is(err, context.DeadlineExceeded) {
								t.Fatalf("the hook ended with %v, want %v", err, context.DeadlineExceeded)
							}
						default:
							t.Fatal("the hook reported no context error")
						}
					})
				}
			})
		}
	}
}
