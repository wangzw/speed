package oidc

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
	clockProviders struct{ authn.SSOProviders }
	clockAccounts  struct{ authn.Accounts }
)

func registerClockStandIn(reg *core.Registry, name string, token core.Token, instance any) {
	reg.Register(core.Module{Name: name, Provides: []core.Provision{{Token: token}}})
	reg.Supply(instance, name)
}

// TestTheOIDCModuleTakesItsClockFromTheRegistry checks that the OIDC product
// and its provider cache read the clock the registry supplies.
func TestTheOIDCModuleTakesItsClockFromTheRegistry(t *testing.T) {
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
			registerClockStandIn(reg, "stand-in.providers", (*authn.SSOProviders)(nil), &clockProviders{})
			registerClockStandIn(reg, "stand-in.accounts", (*authn.Accounts)(nil), &clockAccounts{})
			registerClockStandIn(reg, "stand-in.config", (*config.Reader)(nil), validReader())

			instance, err := Module().New(context.Background(), reg)
			if err != nil {
				t.Fatalf("building the OIDC module: %v", err)
			}
			p, ok := instance.(*product)
			if !ok {
				t.Fatalf("the module built %T, want the OIDC product", instance)
			}
			if p.clk != manual {
				t.Error("the OIDC module did not take its clock from the registry")
			}
			if got := p.clock.Now(); !got.Equal(sc.start) {
				t.Errorf("the OIDC product reads %v, want the manual clock's %v", got, sc.start)
			}
			if p.cache.now == nil {
				t.Fatal("the provider cache reads no clock")
			}
			if got := p.cache.now(); !got.Equal(sc.start) {
				t.Errorf("the provider cache reads %v, want the manual clock's %v", got, sc.start)
			}
		})
	}
}
