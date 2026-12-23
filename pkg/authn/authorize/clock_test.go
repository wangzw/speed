package authorize

import (
	"context"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/grant"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/kv"
)

type (
	clockMounter     struct{ mount.Mounter }
	clockRegistrar   struct{ grant.Registrar }
	clockKV          struct{ kv.KV }
	clockSessions    struct{ authn.Sessions }
	clockTokens      struct{ authn.Tokens }
	clockAccounts    struct{ authn.Accounts }
	clockMemberships struct{ authn.Memberships }
)

func registerClockStandIn(reg *core.Registry, name string, token core.Token, instance any) {
	reg.Register(core.Module{Name: name, Provides: []core.Provision{{Token: token}}})
	reg.Supply(instance, name)
}

// TestTheAuthorizeModuleTakesItsClockFromTheRegistry checks that the authorize
// product and its metadata document cache use the clock the registry supplies.
func TestTheAuthorizeModuleTakesItsClockFromTheRegistry(t *testing.T) {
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
			registerClockStandIn(reg, "stand-in.mounter", (*mount.Mounter)(nil), &clockMounter{})
			registerClockStandIn(reg, "stand-in.grant", (*grant.Registrar)(nil), &clockRegistrar{})
			registerClockStandIn(reg, "stand-in.kv", (*kv.KV)(nil), &clockKV{})
			registerClockStandIn(reg, "stand-in.sessions", (*authn.Sessions)(nil), &clockSessions{})
			registerClockStandIn(reg, "stand-in.tokens", (*authn.Tokens)(nil), &clockTokens{})
			registerClockStandIn(reg, "stand-in.accounts", (*authn.Accounts)(nil), &clockAccounts{})
			registerClockStandIn(reg, "stand-in.memberships", (*authn.Memberships)(nil), &clockMemberships{})
			registerClockStandIn(reg, "stand-in.config", (*config.Reader)(nil), configReader(t, assemblyConfig))

			instance, err := Module().New(context.Background(), reg)
			if err != nil {
				t.Fatalf("building the authorize module: %v", err)
			}
			p, ok := instance.(*product)
			if !ok {
				t.Fatalf("the module built %T, want the authorize product", instance)
			}
			if p.clk != manual {
				t.Error("the authorize module did not take its clock from the registry")
			}
			if got := p.clock.Now(); !got.Equal(sc.start) {
				t.Errorf("the authorize product reads %v, want the manual clock's %v", got, sc.start)
			}
			if p.documents.now == nil {
				t.Fatal("the metadata documents read no clock")
			}
			if got := p.documents.now(); !got.Equal(sc.start) {
				t.Errorf("the metadata documents read %v, want the manual clock's %v", got, sc.start)
			}
		})
	}
}
