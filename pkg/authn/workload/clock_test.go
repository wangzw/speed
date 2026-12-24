package workload

import (
	"context"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
)

type (
	clockResolver        struct{ authn.WorkloadResolver }
	clockServiceAccounts struct{ authn.ServiceAccounts }
	clockSessions        struct{ authn.Sessions }
	clockTokens          struct{ authn.Tokens }
)

func registerClockStandIn(reg *core.Registry, name string, token core.Token, instance any) {
	reg.Register(core.Module{Name: name, Provides: []core.Provision{{Token: token}}})
	reg.Supply(instance, name)
}

// TestTheWorkloadModuleTakesItsClockFromTheRegistry checks that the workload
// product and its verifier read the clock the registry supplies.
func TestTheWorkloadModuleTakesItsClockFromTheRegistry(t *testing.T) {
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
			registerClockStandIn(reg, "stand-in.resolver", (*authn.WorkloadResolver)(nil), &clockResolver{})
			registerClockStandIn(reg, "stand-in.service-accounts", (*authn.ServiceAccounts)(nil), &clockServiceAccounts{})
			registerClockStandIn(reg, "stand-in.sessions", (*authn.Sessions)(nil), &clockSessions{})
			registerClockStandIn(reg, "stand-in.tokens", (*authn.Tokens)(nil), &clockTokens{})
			registerClockStandIn(reg, "stand-in.config", (*config.Reader)(nil), assemblyReader(t, enabledBody()))

			instance, err := Module().New(context.Background(), reg)
			if err != nil {
				t.Fatalf("building the workload module: %v", err)
			}
			p, ok := instance.(*product)
			if !ok {
				t.Fatalf("the module built %T, want the workload product", instance)
			}
			if p.clk != manual {
				t.Error("the workload module did not take its clock from the registry")
			}
			if got := p.now(); !got.Equal(sc.start) {
				t.Errorf("the workload product reads %v, want the manual clock's %v", got, sc.start)
			}
			if got := p.verifier.now(); !got.Equal(sc.start) {
				t.Errorf("the workload verifier reads %v, want the manual clock's %v", got, sc.start)
			}
		})
	}
}
