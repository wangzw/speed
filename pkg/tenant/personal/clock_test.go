package personal_test

import (
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/tenant/personal"
)

// TestModuleDeclaresTheOptionalClock pins the optional clock requirement of the module descriptor.
func TestModuleDeclaresTheOptionalClock(t *testing.T) {
	want := core.Requirement{Token: (*clock.Clock)(nil), Optional: true}
	if !slices.Contains(personal.Module().Requires, want) {
		t.Fatalf("the module requires %+v, want the optional clock requirement %+v", personal.Module().Requires, want)
	}
}

func withAssemblyClock(t *testing.T, manual *clocktest.Manual, body func(t *testing.T, a *assembly)) {
	t.Helper()
	withAssemblyExtra(t, []core.Module{standIn("stand-in.clock", manual, (*clock.Clock)(nil))}, body)
}

func readTime(t *testing.T, handle *gorm.DB, query string, args ...any) time.Time {
	t.Helper()
	var held []struct{ At time.Time }
	if err := handle.Raw(query, args...).Scan(&held).Error; err != nil {
		t.Fatalf("reading the recorded time: %v", err)
	}
	if len(held) != 1 {
		t.Fatalf("the query returned %d rows, want one", len(held))
	}
	return held[0].At
}

// TestAPersonalTenantCarriesTheModuleClockTime checks that the times written
// for a newly provisioned personal tenant come from the injected clock in UTC.
func TestAPersonalTenantCarriesTheModuleClockTime(t *testing.T) {
	manual := clocktest.New(time.Date(2031, time.June, 7, 8, 9, 10, 0, time.UTC))
	withAssemblyClock(t, manual, func(t *testing.T, a *assembly) {
		created, err := a.admin.Create(t.Context(), authn.CreateAccount{Username: "alice", Via: "admin"})
		if err != nil {
			t.Fatalf("creating an account: %v", err)
		}
		want := manual.Now().UTC()
		personalID := string(personal.TenantID(created.ID))
		if got := readTime(t, a.handle, "SELECT created_at AS at FROM tenants WHERE id = ?", personalID); !got.Equal(want) {
			t.Errorf("the tenant's creation time is %v, want the manual clock's %v", got, want)
		}
		if got := readTime(t, a.handle,
			"SELECT created_at AS at FROM authz_roles WHERE tenant_id = ? AND role = ?",
			personalID, string(authz.TenantAdminRole)); !got.Equal(want) {
			t.Errorf("the role's creation time is %v, want the manual clock's %v", got, want)
		}
	})
}
