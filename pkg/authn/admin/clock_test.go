package admin

import (
	"context"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/clock"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
)

type adminClockStubs struct {
	mount.Mounter
	authn.Accounts
	authn.AccountAdmin
	authn.Memberships
	authn.SignupVerification
	audit.Audit
}

func adminProvisions() []core.Provision {
	tokens := []core.Token{
		(*mount.Mounter)(nil), (*authn.Accounts)(nil), (*authn.AccountAdmin)(nil),
		(*authn.Memberships)(nil), (*authn.SignupVerification)(nil), (*audit.Audit)(nil),
	}
	out := make([]core.Provision, len(tokens))
	for i, token := range tokens {
		out[i] = core.Provision{Token: token}
	}
	return out
}

// TestTheAdminModuleTakesItsClockFromTheRegistry checks that the admin product
// built by its descriptor reads the clock the registry supplies.
func TestTheAdminModuleTakesItsClockFromTheRegistry(t *testing.T) {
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
			reg.Register(core.Module{Name: "stand-in.admin-deps", Provides: adminProvisions()})
			reg.Supply(&adminClockStubs{}, "stand-in.admin-deps")
			reg.Register(core.Module{
				Name:     "stand-in.config",
				Provides: []core.Provision{{Token: (*config.Reader)(nil)}},
			})
			reg.Supply(authntest.ConfigReader(t, Module(), `{}`), "stand-in.config")

			instance, err := Module().New(context.Background(), reg)
			if err != nil {
				t.Fatalf("building the admin module: %v", err)
			}
			p, ok := instance.(*product)
			if !ok {
				t.Fatalf("the module built %T, want the admin product", instance)
			}
			if p.clk != manual {
				t.Error("the admin module did not take its clock from the registry")
			}
			if got := p.clock.Now(); !got.Equal(sc.start) {
				t.Errorf("the admin product reads %v, want the manual clock's %v", got, sc.start)
			}
			if got := p.now(); !got.Equal(sc.start) {
				t.Errorf("now() = %v, want the manual clock's %v", got, sc.start)
			}
		})
	}
}

// TestTheAdminProductReadsTheInjectedClock checks that the admin product's
// current instant comes from the clock it was given.
func TestTheAdminProductReadsTheInjectedClock(t *testing.T) {
	start := time.Date(2027, time.May, 6, 7, 8, 9, 0, time.UTC)
	m := &product{clock: clock.From(clocktest.New(start))}
	if got := m.now(); !got.Equal(start) {
		t.Errorf("now = %v, want %v", got, start)
	}
}
