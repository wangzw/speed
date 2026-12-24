// Package demomigrations makes a narrow assembly of the demo declare the
// migrations the demo binary applies.
package demomigrations

import (
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"

	// Every platform package the demo binary assembles whose module declares
	// migrations, imported for its registration in core.ProcessRegistry.
	_ "github.com/vislake/speed/pkg/audit/journal"
	_ "github.com/vislake/speed/pkg/authn/account"
	_ "github.com/vislake/speed/pkg/authn/impersonation"
	_ "github.com/vislake/speed/pkg/authn/invite"
	_ "github.com/vislake/speed/pkg/authn/mfa"
	_ "github.com/vislake/speed/pkg/authn/mfa/totp"
	_ "github.com/vislake/speed/pkg/authn/mfa/webauthn"
	_ "github.com/vislake/speed/pkg/authn/serviceaccount"
	_ "github.com/vislake/speed/pkg/authn/session"
	_ "github.com/vislake/speed/pkg/authn/sms"
	_ "github.com/vislake/speed/pkg/authn/sso"
	_ "github.com/vislake/speed/pkg/authn/token"
	_ "github.com/vislake/speed/pkg/authz/policy"
	_ "github.com/vislake/speed/pkg/changelog/db"
	_ "github.com/vislake/speed/pkg/event/outbox/relay"
	_ "github.com/vislake/speed/pkg/jobs/db"
	_ "github.com/vislake/speed/pkg/notification/delivery"
	_ "github.com/vislake/speed/pkg/notification/inbox"
	_ "github.com/vislake/speed/pkg/notification/preferences"
	_ "github.com/vislake/speed/pkg/objectstore/metadata"
	_ "github.com/vislake/speed/pkg/settings"
	_ "github.com/vislake/speed/pkg/sms/budget"
	_ "github.com/vislake/speed/pkg/sms/registry"
	_ "github.com/vislake/speed/pkg/tenant/catalog"
	_ "github.com/vislake/speed/pkg/tenant/ownership"
)

// Declare registers in reg every module of the demo's assembly that declares
// migrations and that reg does not hold yet, as a registration only.
func Declare(reg *core.Registry) {
	for _, module := range core.ProcessRegistry.Modules() {
		if !declaresMigrations(module) {
			continue
		}
		if _, held := reg.Lookup(module.Name); held {
			continue
		}
		reg.Register(module)
	}
}

func declaresMigrations(module core.Module) bool {
	for _, resource := range module.Resources {
		if _, ok := resource.(db.Migrations); ok {
			return true
		}
	}
	return false
}
