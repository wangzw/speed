package token

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/gate"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	"github.com/vislake/speed/pkg/authn/session"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/dbtest"
)

func waitForTokenClock(what string, cond func() bool) error {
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

// TestTheTokenModuleTakesItsTimeFromTheClock checks that a token module built
// by the registry reads its issued times and sweep interval from the supplied
// clock.
func TestTheTokenModuleTakesItsTimeFromTheClock(t *testing.T) {
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "tokens.db")+"?_pragma=busy_timeout(5000)", nil)
	applyModuleMigrations(t, database.DB(), Module(), session.Module())
	mounter := mounttest.New(t)
	keyPath := generatedKey(t, algES256)
	body := `{"authn":{"gate":{"mount":{"public-url":"https://app.example.com"}},"token":{` +
		`"issuer":"https://auth.example.com","algorithm":"ES256","signing-key-file":"` + keyPath + `"}}}`
	reader := authntest.ConfigReaderAll(t, body, Module(), gate.Module(), session.Module())
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	manual := clocktest.New(start)
	sessions := newFakeSessions()

	reg := core.New()
	reg.Register(Module())
	reg.Register(standIn(dbStandIn, (*db.Database)(nil)))
	reg.Register(standIn(mountStandIn, (*mount.Mounter)(nil)))
	reg.Register(standIn(accountsStandIn, (*authn.Accounts)(nil)))
	reg.Register(standIn(sessionsStandIn, (*authn.Sessions)(nil)))
	reg.Register(standIn(passwordsStandIn, (*authn.Passwords)(nil)))
	reg.Register(standIn(throttleStandIn, (*authn.Throttle)(nil)))
	reg.Register(config.Module())
	reg.Register(pkgclock.Module())
	reg.Supply(database, dbStandIn)
	reg.Supply(mounter, mountStandIn)
	reg.Supply(&fakeAccounts{}, accountsStandIn)
	reg.Supply(sessions, sessionsStandIn)
	reg.Supply(newFakePasswords(), passwordsStandIn)
	reg.Supply(newFakeThrottle(), throttleStandIn)
	reg.Supply(reader, config.ModuleName)
	reg.Supply(manual, pkgclock.ModuleName)

	err := reg.Drive(t.Context(), core.Drive{
		Depth: core.StageStart,
		Participants: []string{
			ModuleName, dbStandIn, mountStandIn, accountsStandIn, sessionsStandIn,
			passwordsStandIn, throttleStandIn, config.ModuleName, pkgclock.ModuleName,
		},
		Action: func(ctx context.Context, reg *core.Registry) error {
			tokens, err := core.Resolve[authn.Tokens](reg)
			if err != nil {
				return err
			}
			p, _ := tokens.(*product)
			if p == nil {
				return fmt.Errorf("the delivered instance is not the token product")
			}
			if waitErr := waitForTokenClock("the sweep timer on the manual clock", func() bool {
				at, ok := manual.NextDeadline()
				return ok && at.Equal(start.Add(sweepInterval))
			}); waitErr != nil {
				return waitErr
			}
			if got := p.clock.Now(); !got.Equal(start) {
				return fmt.Errorf("the product reads %v, want the manual clock's %v", got, start)
			}

			access, err := tokens.Issue(ctx, authn.IssueToken{
				Account:   account,
				Session:   "sess-1",
				Methods:   []authn.Method{authn.MethodPassword},
				Assurance: authn.AssuranceSingle,
				AuthTime:  start,
			})
			if err != nil {
				return fmt.Errorf("issuing a token: %w", err)
			}
			wantExpires := start.Add(defaults.AccessTTL)
			if !access.ExpiresAt.Equal(wantExpires) {
				return fmt.Errorf("the token expires at %v, want %v from the manual clock", access.ExpiresAt, wantExpires)
			}
			if access.ExpiresAt.Location() != time.UTC {
				return fmt.Errorf("the token time is in %v, want UTC", access.ExpiresAt.Location())
			}

			sessionID := authn.SessionID("sess-refresh-clock")
			sessions.put(sessionID, authn.SessionStatus{
				Active:    true,
				Account:   account,
				Kind:      authn.SessionToken,
				Methods:   []authn.Method{authn.MethodPassword},
				Assurance: authn.AssuranceSingle,
				AuthTime:  start,
			})
			first, err := tokens.NewRefresh(ctx, sessionID)
			if err != nil {
				return fmt.Errorf("creating a refresh token: %w", err)
			}
			if want := start.Add(defaults.RefreshIdleTTL); !first.ExpiresAt.Equal(want) {
				return fmt.Errorf("the refresh token expires at %v, want %v from the manual clock",
					first.ExpiresAt, want)
			}
			manual.Advance(time.Minute)
			refreshedAt := start.Add(time.Minute)
			rotated, second, err := tokens.Refresh(ctx, first.Value)
			if err != nil {
				return fmt.Errorf("refreshing a token: %w", err)
			}
			if want := refreshedAt.Add(defaults.AccessTTL); !rotated.ExpiresAt.Equal(want) {
				return fmt.Errorf("the refreshed access token expires at %v, want %v from the manual clock",
					rotated.ExpiresAt, want)
			}
			if rotated.ExpiresAt.Location() != time.UTC {
				return fmt.Errorf("the refreshed access token time is in %v, want UTC", rotated.ExpiresAt.Location())
			}
			if want := refreshedAt.Add(defaults.RefreshIdleTTL); !second.ExpiresAt.Equal(want) {
				return fmt.Errorf("the rotated refresh token expires at %v, want %v from the manual clock",
					second.ExpiresAt, want)
			}

			stale := start.Add(-time.Hour)
			if err := p.handle.Exec("INSERT INTO "+tableName+
				" (id, session_id, token_hash, parent_id, issued_at, idle_expires_at, used_at, replaced_by) "+
				"VALUES (?, ?, ?, NULL, ?, ?, NULL, NULL)",
				"stale-1", "no-such-session", "hash-stale", start, stale).Error; err != nil {
				return fmt.Errorf("seeding a stale refresh row: %w", err)
			}
			manual.Advance(sweepInterval)
			return waitForTokenClock("the sweep to delete the stale refresh row", func() bool {
				var n int64
				if err := p.handle.Table(tableName).Where("id = ?", "stale-1").Count(&n).Error; err != nil {
					return false
				}
				return n == 0
			})
		},
	})
	if err != nil {
		t.Fatalf("the token clock case failed: %v", err)
	}
}
