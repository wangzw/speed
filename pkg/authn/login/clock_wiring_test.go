package login

import (
	"context"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/kv"
)

type (
	clockMounter      struct{ mount.Mounter }
	clockKV           struct{ kv.KV }
	clockAccounts     struct{ authn.Accounts }
	clockAccountAdmin struct{ authn.AccountAdmin }
	clockSignups      struct{ authn.Signups }
	clockVerification struct{ authn.SignupVerification }
	clockPasswords    struct{ authn.Passwords }
	clockMemberships  struct{ authn.Memberships }
	clockThrottle     struct{ authn.Throttle }
	clockSessions     struct{ authn.Sessions }
	clockMFA          struct{ authn.MFA }
	clockHuman        struct{ authn.HumanVerifier }
)

func registerClockStandIn(reg *core.Registry, name string, token core.Token, instance any) {
	reg.Register(core.Module{Name: name, Provides: []core.Provision{{Token: token}}})
	reg.Supply(instance, name)
}

// TestTheLoginModuleTakesItsClockFromTheRegistry checks that the login product
// built by its descriptor reads the clock the registry supplies.
func TestTheLoginModuleTakesItsClockFromTheRegistry(t *testing.T) {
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
			registerClockStandIn(reg, "stand-in.kv", (*kv.KV)(nil), &clockKV{})
			registerClockStandIn(reg, "stand-in.accounts", (*authn.Accounts)(nil), &clockAccounts{})
			registerClockStandIn(reg, "stand-in.account-admin", (*authn.AccountAdmin)(nil), &clockAccountAdmin{})
			registerClockStandIn(reg, "stand-in.signups", (*authn.Signups)(nil), &clockSignups{})
			registerClockStandIn(reg, "stand-in.verification", (*authn.SignupVerification)(nil), &clockVerification{})
			registerClockStandIn(reg, "stand-in.passwords", (*authn.Passwords)(nil), &clockPasswords{})
			registerClockStandIn(reg, "stand-in.memberships", (*authn.Memberships)(nil), &clockMemberships{})
			registerClockStandIn(reg, "stand-in.throttle", (*authn.Throttle)(nil), &clockThrottle{})
			registerClockStandIn(reg, "stand-in.sessions", (*authn.Sessions)(nil), &clockSessions{})
			registerClockStandIn(reg, "stand-in.mfa", (*authn.MFA)(nil), &clockMFA{})
			registerClockStandIn(reg, "stand-in.human", (*authn.HumanVerifier)(nil), &clockHuman{})

			instance, err := Module().New(context.Background(), reg)
			if err != nil {
				t.Fatalf("building the login module: %v", err)
			}
			p, ok := instance.(*product)
			if !ok {
				t.Fatalf("the module built %T, want the login product", instance)
			}
			if p.clk != manual {
				t.Error("the login module did not take its clock from the registry")
			}
			if got := p.clock.Now(); !got.Equal(sc.start) {
				t.Errorf("the login product reads %v, want the manual clock's %v", got, sc.start)
			}
		})
	}
}
