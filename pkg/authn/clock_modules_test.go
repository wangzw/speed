package authn_test

import (
	"testing"

	"github.com/vislake/speed/pkg/authn/account"
	"github.com/vislake/speed/pkg/authn/admin"
	"github.com/vislake/speed/pkg/authn/authorize"
	"github.com/vislake/speed/pkg/authn/gate"
	"github.com/vislake/speed/pkg/authn/impersonation"
	"github.com/vislake/speed/pkg/authn/invite"
	"github.com/vislake/speed/pkg/authn/login"
	"github.com/vislake/speed/pkg/authn/mfa"
	"github.com/vislake/speed/pkg/authn/mfa/totp"
	"github.com/vislake/speed/pkg/authn/session"
	"github.com/vislake/speed/pkg/authn/sms"
	"github.com/vislake/speed/pkg/authn/sso"
	"github.com/vislake/speed/pkg/authn/sso/oidc"
	"github.com/vislake/speed/pkg/authn/sso/saml"
	"github.com/vislake/speed/pkg/authn/static"
	"github.com/vislake/speed/pkg/authn/token"
	"github.com/vislake/speed/pkg/authn/workload"
	pkgclock "github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/core"
)

// TestEveryAdoptingModuleDeclaresTheOptionalClock checks that every authn module
// that reads the current time or runs a sweep declares the optional clock.
func TestEveryAdoptingModuleDeclaresTheOptionalClock(t *testing.T) {
	modules := map[string]func() core.Module{
		"authn.account":       account.Module,
		"authn.admin":         admin.Module,
		"authn.authorize":     authorize.Module,
		"authn.gate":          gate.Module,
		"authn.impersonation": impersonation.Module,
		"authn.invite":        invite.Module,
		"authn.login":         login.Module,
		"authn.mfa":           mfa.Module,
		"authn.mfa.totp":      totp.Module,
		"authn.session":       session.Module,
		"authn.sms":           sms.Module,
		"authn.sso":           sso.Module,
		"authn.sso.oidc":      oidc.Module,
		"authn.sso.saml":      saml.Module,
		"authn.static":        static.Module,
		"authn.token":         token.Module,
		"authn.workload":      workload.Module,
	}
	clock := core.Token((*pkgclock.Clock)(nil))
	for name, module := range modules {
		found := false
		for _, r := range module().Requires {
			if r.Token == clock {
				found = true
				if !r.Optional {
					t.Errorf("%s requires the clock, want it optional", name)
				}
			}
		}
		if !found {
			t.Errorf("%s does not declare the optional clock", name)
		}
	}
}
