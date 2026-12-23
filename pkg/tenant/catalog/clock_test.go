package catalog

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/internal/configtest"
	"github.com/vislake/speed/pkg/tenant"
)

// TestModuleDeclaresTheOptionalClock pins the optional clock requirement of the module descriptor.
func TestModuleDeclaresTheOptionalClock(t *testing.T) {
	want := core.Requirement{Token: (*clock.Clock)(nil), Optional: true}
	if !slices.Contains(Module().Requires, want) {
		t.Fatalf("the module requires %+v, want the optional clock requirement %+v", Module().Requires, want)
	}
}

func driveCatalog(t *testing.T, manual *clocktest.Manual, refresh string, depth core.Stage, body func(t *testing.T, reg *core.Registry)) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "catalog.db")
	document := fmt.Sprintf(`{"db":{"sqlite":{"dsn":%q}},"tenant":{"catalog":{"refresh-period":%q}}}`,
		dsn, refresh)
	modules := []core.Module{sqlite.Module(), Module()}
	reader := configtest.Reader(t, document, modules...)

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Register(clock.Module())
	reg.Supply(manual, clock.ModuleName)
	names := []string{clock.ModuleName}
	for _, module := range modules {
		reg.Register(module)
		names = append(names, module.Name)
	}
	err := reg.Drive(t.Context(), core.Drive{
		Depth:        depth,
		Participants: names,
		Action: func(_ context.Context, reg *core.Registry) error {
			body(t, reg)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("driving the catalog module: %v", err)
	}
}

func resolvedCatalog(t *testing.T, reg *core.Registry) (tenant.Catalog, *gorm.DB) {
	t.Helper()
	rosterAPI, err := core.Resolve[tenant.Catalog](reg)
	if err != nil {
		t.Fatalf("taking up the roster: %v", err)
	}
	database, err := core.Resolve[db.Database](reg)
	if err != nil {
		t.Fatalf("taking up the database: %v", err)
	}
	return rosterAPI, database.DB()
}

func waitManualDeadline(t *testing.T, manual *clocktest.Manual, want time.Time) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(5 * time.Second))
	for {
		if got, ok := manual.NextDeadline(); ok && got.Equal(want) {
			return
		}
		if time.Now().After(deadline) {
			got, ok := manual.NextDeadline()
			t.Fatalf("the clock's next deadline is %v (armed=%t), want %v", got, ok, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func readTenantTime(t *testing.T, handle *gorm.DB, column, id string) time.Time {
	t.Helper()
	var held []struct{ At time.Time }
	if err := handle.Raw("SELECT "+column+" AS at FROM tenants WHERE id = ?", id).Scan(&held).Error; err != nil {
		t.Fatalf("reading %s of %q: %v", column, id, err)
	}
	if len(held) != 1 {
		t.Fatalf("the table holds %d rows for %q, want one", len(held), id)
	}
	return held[0].At
}

// TestACreatedTenantCarriesTheModuleClockTime checks that creation and deletion
// write the injected clock's UTC time.
func TestACreatedTenantCarriesTheModuleClockTime(t *testing.T) {
	manual := clocktest.New(time.Date(2031, time.May, 6, 7, 8, 9, 0, time.UTC))
	driveCatalog(t, manual, "0", core.StageInit, func(t *testing.T, reg *core.Registry) {
		rosterAPI, handle := resolvedCatalog(t, reg)
		ctx := context.Background()
		if err := rosterAPI.Create(ctx, tenant.Tenant{
			ID: "acme", Name: "acme", Status: tenant.StatusActive,
		}); err != nil {
			t.Fatalf("creating the tenant: %v", err)
		}
		want := manual.Now().UTC()
		if got := readTenantTime(t, handle, "created_at", "acme"); !got.Equal(want) {
			t.Errorf("the creation time is %v, want the manual clock's %v", got, want)
		}
		if err := rosterAPI.Delete(ctx, "acme"); err != nil {
			t.Fatalf("deleting the tenant: %v", err)
		}
		if got := readTenantTime(t, handle, "deleted_at", "acme"); !got.Equal(want) {
			t.Errorf("the deletion time is %v, want the manual clock's %v", got, want)
		}
	})
}

// TestTheRosterRefreshesOnTheModuleClock checks that the periodic reread runs
// only when the injected clock passes the refresh interval.
func TestTheRosterRefreshesOnTheModuleClock(t *testing.T) {
	manual := clocktest.New(time.Date(2031, time.May, 6, 7, 8, 9, 0, time.UTC))
	start := manual.Now()
	driveCatalog(t, manual, "1h", core.StageStart, func(t *testing.T, reg *core.Registry) {
		rosterAPI, handle := resolvedCatalog(t, reg)
		ctx := context.Background()
		waitManualDeadline(t, manual, start.Add(time.Hour))

		if err := handle.Exec(insert("globex", "globex")).Error; err != nil {
			t.Fatalf("writing a tenant outside the roster: %v", err)
		}
		absent := func() {
			t.Helper()
			if _, found, err := rosterAPI.ByName(ctx, "globex"); err != nil {
				t.Fatalf("reading the roster: %v", err)
			} else if found {
				t.Fatal("the roster already resolves a tenant written after the load")
			}
		}
		absent()
		manual.Advance(time.Hour - time.Second)
		absent()
		manual.Advance(time.Second)
		waitManualDeadline(t, manual, start.Add(2*time.Hour))

		deadline := time.Now().Add(coretest.Scale(5 * time.Second))
		for {
			if _, found, err := rosterAPI.ByName(ctx, "globex"); err != nil {
				t.Fatalf("reading the roster: %v", err)
			} else if found {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("the roster did not reread the table after the clock passed the refresh interval")
			}
			time.Sleep(time.Millisecond)
		}
	})
}
