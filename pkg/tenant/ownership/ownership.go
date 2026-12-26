// Package ownership performs the organization writes that span the roster, the policy store and the
// membership store: an owner-transfer request and its confirmation, and an organization deletion.
// Only the target's confirmation writes the owner column and the new owner's binding.
package ownership

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/provisioning"
	"github.com/vislake/speed/pkg/authz"
	authzpolicy "github.com/vislake/speed/pkg/authz/policy"
	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/notification"
	"github.com/vislake/speed/pkg/tenant"
	tenantcatalog "github.com/vislake/speed/pkg/tenant/catalog"
)

// ModuleName is this module's name in the registry.
const ModuleName = "tenant.ownership"

//go:embed migrations
var migrationRoot embed.FS

var migrationsFS = func() fs.FS {
	sub, err := fs.Sub(migrationRoot, "migrations")
	if err != nil {
		// The embed directive above is what makes this unreachable: the
		// directory is part of the source tree or the build fails first.
		panic(ModuleName + ": the embedded migration tree: " + err.Error())
	}
	return sub
}()

//go:embed locales/*.json
var localesFS embed.FS

var notificationTypes = []notification.TypeSpec{
	{
		Key:                    notificationTransferRequested,
		Group:                  "tenant",
		TitleKey:               "tenant.owner.transfer_requested.title",
		GroupTitleKey:          "tenant.ownership.group.tenant",
		DefaultChannels:        []notification.Channel{notification.ChannelInApp},
		Unsubscribable:         false,
		RecipientVisibleParams: []string{"tenant", "organization", "owner", "request", "expires_at"},
	},
	{
		Key:                    notificationTransferConfirmed,
		Group:                  "tenant",
		TitleKey:               "tenant.owner.transfer_confirmed.title",
		GroupTitleKey:          "tenant.ownership.group.tenant",
		DefaultChannels:        []notification.Channel{notification.ChannelInApp},
		Unsubscribable:         false,
		RecipientVisibleParams: []string{"tenant", "organization", "responder"},
	},
	{
		Key:                    notificationTransferDeclined,
		Group:                  "tenant",
		TitleKey:               "tenant.owner.transfer_declined.title",
		GroupTitleKey:          "tenant.ownership.group.tenant",
		DefaultChannels:        []notification.Channel{notification.ChannelInApp},
		Unsubscribable:         false,
		RecipientVisibleParams: []string{"tenant", "organization", "responder"},
	},
	{
		Key:                    notificationTransferExpired,
		Group:                  "tenant",
		TitleKey:               "tenant.owner.transfer_expired.title",
		GroupTitleKey:          "tenant.ownership.group.tenant",
		DefaultChannels:        []notification.Channel{notification.ChannelInApp},
		Unsubscribable:         false,
		RecipientVisibleParams: []string{"tenant", "organization"},
	},
}

func init() { core.ProcessRegistry.Register(Module()) }

// Module is the descriptor a host registers. It delivers
// tenant.OrganizationWriter and tenant.OwnershipTarget. The tenant lock is
// optional and defaults to the in-process implementation, and the tenant SSO
// releaser is optional and releases the organization's SSO in the deletion
// when the assembly provides one.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*db.Database)(nil)},
			{Token: (*tenantcatalog.TxCatalog)(nil)},
			{Token: (*authzpolicy.TxManager)(nil)},
			{Token: (*provisioning.MembershipWriter)(nil)},
			{Token: (*authn.Accounts)(nil)},
			{Token: (*authn.InvitationRevoker)(nil), Optional: true},
			{Token: (*provisioning.TenantSSOReleaser)(nil), Optional: true},
			{Token: (*authz.TenantLock)(nil), Optional: true},
			{Token: (*log.Logger)(nil), Optional: true},
			{Token: (*notification.Dispatcher)(nil), Optional: true},
			{Token: (*tenant.Catalog)(nil), Optional: true},
			{Token: (*i18n.Profile)(nil), Optional: true},
			{Token: (*i18n.Resolver)(nil), Optional: true},
			{Token: (*clock.Clock)(nil), Optional: true},
		},
		Provides: []core.Provision{
			{Token: (*tenant.OrganizationWriter)(nil), Exclusive: true},
			{Token: (*tenant.OwnershipTarget)(nil), Exclusive: true},
		},
		Resources: append([]any{
			db.Migrations{FS: migrationsFS},
			i18n.Catalog{FS: localesFS, Pattern: "locales/*.json"},
		}, typeSpecResources()...),
		Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
			return core.Enablement{State: core.StateEnabled}, nil
		},
		New: func(_ context.Context, reg *core.Registry) (any, error) {
			return newProduct(reg)
		},
		Init: func(_ context.Context, reg *core.Registry, instance any) error {
			p, ok := productOf(instance)
			if !ok {
				return nil
			}
			return p.wire(reg)
		},
	}
}

type product struct {
	database         db.Database
	txRoster         tenantcatalog.TxCatalog
	txManager        authzpolicy.TxManager
	membershipWriter provisioning.MembershipWriter
	accounts         authn.Accounts
	invitations      authn.InvitationRevoker
	ssoReleaser      provisioning.TenantSSOReleaser
	lock             authz.TenantLock
	logger           *slog.Logger
	dispatcher       notification.Dispatcher
	roster           tenant.Catalog
	profiles         []i18n.Profile
	resolver         i18n.Resolver
	clock            clock.Clock
}

var (
	_ tenant.OrganizationWriter = (*product)(nil)
	_ tenant.OwnershipTarget    = (*product)(nil)
)

func typeSpecResources() []any {
	out := make([]any, len(notificationTypes))
	for i, spec := range notificationTypes {
		out[i] = spec
	}
	return out
}

func productOf(instance any) (*product, bool) {
	p, ok := instance.(*product)
	return p, ok && p != nil
}

func newProduct(reg *core.Registry) (*product, error) {
	database, err := core.Resolve[db.Database](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the database: %w", ModuleName, err)
	}
	txRoster, err := core.Resolve[tenantcatalog.TxCatalog](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the roster's transaction-aware writes: %w", ModuleName, err)
	}
	txManager, err := core.Resolve[authzpolicy.TxManager](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the policy transaction-aware writes: %w", ModuleName, err)
	}
	membershipWriter, err := core.Resolve[provisioning.MembershipWriter](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the transaction-aware membership writes: %w", ModuleName, err)
	}
	accounts, err := core.Resolve[authn.Accounts](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the account read surface: %w", ModuleName, err)
	}
	return &product{
		database:         database,
		txRoster:         txRoster,
		txManager:        txManager,
		membershipWriter: membershipWriter,
		accounts:         accounts,
		lock:             authz.NewInProcessTenantLock(),
		logger:           log.Default(),
		clock:            clock.Of(reg),
	}, nil
}

func (p *product) wire(reg *core.Registry) error {
	if delivered, err := core.Resolve[log.Logger](reg); err == nil {
		p.logger = delivered.Named(ModuleName)
	}
	lock, found, err := optional[authz.TenantLock](reg, "the tenant lock")
	if err != nil {
		return err
	}
	if found {
		p.lock = lock
	}
	revoker, revokerFound, err := optional[authn.InvitationRevoker](reg, "the invitation revoker")
	if err != nil {
		return err
	}
	if revokerFound {
		p.invitations = revoker
	}
	releaser, releaserFound, err := optional[provisioning.TenantSSOReleaser](reg, "the tenant SSO releaser")
	if err != nil {
		return err
	}
	if releaserFound {
		p.ssoReleaser = releaser
	}
	dispatcher, dispatcherFound, err := optional[notification.Dispatcher](reg, "the notification dispatcher")
	if err != nil {
		return err
	}
	if dispatcherFound {
		p.dispatcher = dispatcher
	}
	roster, rosterFound, err := optional[tenant.Catalog](reg, "the tenant roster")
	if err != nil {
		return err
	}
	if rosterFound {
		p.roster = roster
	}
	p.profiles = core.ResolveAll[i18n.Profile](reg)
	resolver, resolverFound, err := optional[i18n.Resolver](reg, "the i18n resolver")
	if err != nil {
		return err
	}
	if resolverFound {
		p.resolver = resolver
	}
	return nil
}

func optional[T any](reg *core.Registry, what string) (T, bool, error) {
	var zero T
	v, err := core.Resolve[T](reg)
	switch {
	case err == nil:
		return v, true, nil
	case errors.Is(err, core.ErrMissingProvider):
		return zero, false, nil
	default:
		return zero, false, fmt.Errorf("%s: taking up %s: %w", ModuleName, what, err)
	}
}

func checkTenant(id tenant.ID) error {
	if !tenant.IsIdentifier(string(id)) {
		return fmt.Errorf("%w: identifier %q", tenant.ErrInvalidTenant, id)
	}
	return nil
}

func checkAccount(target string) error {
	if strings.TrimSpace(target) == "" {
		return fmt.Errorf("%w: the target account is empty", tenant.ErrOwnerNotMember)
	}
	if _, err := authn.ParseAccountID(target); err != nil {
		return fmt.Errorf("%w: the target %q is not an account identifier: %w", tenant.ErrOwnerNotMember, target, err)
	}
	return nil
}

func (p *product) runAfter(ctx context.Context, after []func(context.Context) error) {
	for _, fn := range after {
		if fn == nil {
			continue
		}
		if err := fn(ctx); err != nil {
			p.logger.Warn(ModuleName+": the work a write left for after the commit failed; this process "+
				"may serve a snapshot older than the write", "cause", err.Error())
		}
	}
}

func (p *product) begin(ctx context.Context, body func(tx *gorm.DB) error) error {
	return p.database.DB().WithContext(ctx).Transaction(body)
}
