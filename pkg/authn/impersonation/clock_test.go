package impersonation

import (
	"context"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
)

type clockDB struct{ db.Database }

func (clockDB) DB() *gorm.DB        { return nil }
func (clockDB) Dialect() db.Dialect { return db.SQLite }

type (
	clockMounter      struct{ mount.Mounter }
	clockSessions     struct{ authn.Sessions }
	clockAccounts     struct{ authn.Accounts }
	clockVerification struct{ authn.SignupVerification }
	clockMemberships  struct{ authn.Memberships }
	clockMFA          struct{ authn.MFA }
	clockAudit        struct{ audit.Audit }
	clockScopeGuard   struct{ authn.ScopeGuard }
)

func registerClockStandIn(reg *core.Registry, name string, token core.Token, instance any) {
	reg.Register(core.Module{Name: name, Provides: []core.Provision{{Token: token}}})
	reg.Supply(instance, name)
}

// TestTheImpersonationModuleTakesItsClockFromTheRegistry checks that the
// impersonation product built by its descriptor uses the supplied clock.
func TestTheImpersonationModuleTakesItsClockFromTheRegistry(t *testing.T) {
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
			registerClockStandIn(reg, "stand-in.db", (*db.Database)(nil), clockDB{})
			registerClockStandIn(reg, "stand-in.mounter", (*mount.Mounter)(nil), &clockMounter{})
			registerClockStandIn(reg, "stand-in.sessions", (*authn.Sessions)(nil), &clockSessions{})
			registerClockStandIn(reg, "stand-in.accounts", (*authn.Accounts)(nil), &clockAccounts{})
			registerClockStandIn(reg, "stand-in.verification", (*authn.SignupVerification)(nil), &clockVerification{})
			registerClockStandIn(reg, "stand-in.memberships", (*authn.Memberships)(nil), &clockMemberships{})
			registerClockStandIn(reg, "stand-in.mfa", (*authn.MFA)(nil), &clockMFA{})
			registerClockStandIn(reg, "stand-in.audit", (*audit.Audit)(nil), &clockAudit{})
			registerClockStandIn(reg, "stand-in.guard", (*authn.ScopeGuard)(nil), &clockScopeGuard{})

			instance, err := Module().New(context.Background(), reg)
			if err != nil {
				t.Fatalf("building the impersonation module: %v", err)
			}
			p, ok := instance.(*product)
			if !ok {
				t.Fatalf("the module built %T, want the impersonation product", instance)
			}
			if p.clk != manual {
				t.Error("the impersonation module did not take its clock from the registry")
			}
			if got := p.clock.Now(); !got.Equal(sc.start) {
				t.Errorf("the impersonation product reads %v, want the manual clock's %v", got, sc.start)
			}
		})
	}
}
