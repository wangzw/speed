package sso

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/dbtest"
)

type startClockMounter struct{ mount.Mounter }

func registerStartClockStandIn(reg *core.Registry, name string, token core.Token, instance any) {
	reg.Register(core.Module{Name: name, Provides: []core.Provision{{Token: token}}})
	reg.Supply(instance, name)
}

// TestTheSSOStartProbeUsesTheInjectedClock checks that Start's encrypted-column
// probe writes its row with the supplied clock's time.
func TestTheSSOStartProbeUsesTheInjectedClock(t *testing.T) {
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
			database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "sso-start.db"),
				dbtest.Items{"encryption-key": rootKey})
			handle := database.DB().Session(&gorm.Session{Logger: logger.Discard})
			applyMigrations(t, handle, sqliteDialect)

			reg := core.New()
			reg.Register(pkgclock.Module())
			reg.Supply(manual, pkgclock.ModuleName)
			registerStartClockStandIn(reg, "stand-in.db", (*db.Database)(nil), database)
			registerStartClockStandIn(reg, "stand-in.mounter", (*mount.Mounter)(nil), &startClockMounter{})
			registerStartClockStandIn(reg, "stand-in.config", (*config.Reader)(nil),
				authntest.ConfigReader(t, Module(), `{}`))

			instance, err := Module().New(context.Background(), reg)
			if err != nil {
				t.Fatalf("building the SSO module: %v", err)
			}
			p, ok := instance.(*product)
			if !ok {
				t.Fatalf("the module built %T, want the SSO product", instance)
			}
			p.logger = slog.New(slog.DiscardHandler)

			var captured []time.Time
			p.register.handle.Callback().Create().Before("gorm:create").Register("test:sso-start-clock",
				func(tx *gorm.DB) {
					switch row := tx.Statement.Dest.(type) {
					case *idpRow:
						captured = append(captured, row.CreatedAt, row.UpdatedAt)
					case idpRow:
						captured = append(captured, row.CreatedAt, row.UpdatedAt)
					}
				})
			if err := p.start(context.Background(), reg); err != nil {
				t.Fatalf("starting the SSO module: %v", err)
			}
			defer func() {
				if err := p.stop(); err != nil {
					t.Errorf("stopping the SSO module: %v", err)
				}
			}()
			if len(captured) == 0 {
				t.Fatal("the start probe wrote no row")
			}
			for _, at := range captured {
				if !at.Equal(sc.start) {
					t.Errorf("the start probe wrote %v, want %v from the manual clock", at, sc.start)
				}
				if at.Location() != time.UTC {
					t.Errorf("the start probe wrote a time in %v, want UTC", at.Location())
				}
			}
		})
	}
}
