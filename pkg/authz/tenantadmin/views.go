package tenantadmin

import (
	"context"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/i18n"
)

// AuthzTenantAdminPermissionView is one governed permission as the catalog route
// shows it. The name is exported because the OpenAPI fragment names each
// component after its Go type; keep it distinct from the platform management
// surface's views, since the merge refuses one component name carrying
// different content.
type AuthzTenantAdminPermissionView struct {
	_ struct{} `description:"One permission of the tenant-governed set."`

	// Permission is the permission name as the catalog declares it.
	Permission string `json:"permission" required:"true" description:"The permission name as the catalog declares it, for example authz.tenant.role.read. Only the authn.* permissions are the same vocabulary as authn.Action and carry its string."`

	// Description is the permission's description rendered in the request's language, empty when none is available.
	Description string `json:"description" required:"true" description:"The permission's description, rendered in the request's language from the key the declaring module gave it. Empty when the assembly delivers no message localizer or the module gave the permission no description key. A key no catalog carries comes back as the key itself, the i18n fallback."`

	// Group is the group the declaring module places the permission in.
	Group string `json:"group" required:"true" description:"The group the declaring module places the permission in, for example authorization or membership. Empty when the module gave it no group; a client groups such a permission as it sees fit."`

	// Dangerous reports whether granting the permission widens the grantee's power over other accounts or over the tenant's policy.
	Dangerous bool `json:"dangerous" required:"true" description:"True when granting the permission widens the grantee's power over other accounts or over the tenant's policy; a client calls such a permission out before an operator grants it."`

	// Grantable reports whether the caller holds the permission in the tenant and may grant it.
	Grantable bool `json:"grantable" required:"true" description:"True when the caller holds the permission in the tenant and may therefore grant it to a role. A permission the caller does not hold is still listed: the catalog is the whole governed set, not the caller's grantable subset."`
}

func (p *product) permissionViewOf(ctx context.Context, perm authz.Permission, grantable bool) AuthzTenantAdminPermissionView {
	view := AuthzTenantAdminPermissionView{Permission: string(perm), Grantable: grantable}
	if meta, ok := p.catalog.Metadata(perm); ok {
		view.Group = meta.Group
		view.Dangerous = meta.Dangerous
	}
	key, ok := p.catalog.DescriptionKey(perm)
	if !ok || key == "" || p.localizer == nil {
		return view
	}
	view.Description = p.localizer.Localize(ctx, i18n.Key(key), nil)
	return view
}

// AuthzTenantAdminRoleView is one role as the role routes show it.
type AuthzTenantAdminRoleView struct {
	_ struct{} `description:"One role of a tenant as the role routes report it."`

	// Tenant is the name of the tenant the role belongs to.
	Tenant string `json:"tenant" required:"true" description:"The name of the tenant the role belongs to."`
	// Role is the role's name within the tenant.
	Role string `json:"role" required:"true" description:"The role name within the tenant. A role is never renamed: the name is the key a binding holds."`
	// Builtin marks a role this face may neither rewrite nor remove, nor change its grants.
	Builtin bool `json:"builtin" required:"true" description:"True for a builtin role: the tenant management face can neither rewrite nor remove it, nor change its grants. The mark is set by the host that seeds the policy data and is never cleared."`

	// Description is the role's description in the request's language.
	Description string `json:"description" required:"true" description:"The role's description in the request's language: a builtin role's key is rendered through the message localizer (falling back to the key), and a role the management face created carries the operator's free text as written."`

	// PermissionCount is how many permission grants the role holds within the tenant.
	PermissionCount int `json:"permission_count" required:"true" description:"How many permission grants the role holds within the tenant. A role holding none answers zero."`

	MemberCount *int `json:"member_count" required:"true" nullable:"true" description:"How many active user accounts hold the role within the tenant. Null when the assembly delivers no account identity reader: the count cannot be told apart from an unavailable identity state, so it is not reported as zero."`

	// CanManage reports whether the caller holds authz.tenant.role.manage in the tenant.
	CanManage bool `json:"can_manage" required:"true" description:"True when the caller holds authz.tenant.role.manage in the tenant, which decides whether a client renders the grant and revoke controls."`

	// CreatedAt is when the role was written.
	CreatedAt time.Time `json:"created_at" required:"true" description:"When the role was written, as an RFC 3339 instant in UTC."`
}

func (p *product) roleViewOf(ctx context.Context, r authz.RoleRecord, permissionCount int, memberCount *int, canManage bool, tenantName string) AuthzTenantAdminRoleView {
	return AuthzTenantAdminRoleView{
		Tenant:          tenantName,
		Role:            string(r.Role),
		Builtin:         r.Builtin,
		Description:     p.roleDescription(ctx, r),
		PermissionCount: permissionCount,
		MemberCount:     memberCount,
		CanManage:       canManage,
		CreatedAt:       r.CreatedAt.UTC(),
	}
}

func (p *product) roleDescription(ctx context.Context, r authz.RoleRecord) string {
	if !r.Builtin {
		return r.Description
	}
	if r.DescriptionKey == "" {
		return r.Description
	}
	if p.localizer == nil {
		return r.DescriptionKey
	}
	return p.localizer.Localize(ctx, i18n.Key(r.DescriptionKey), nil)
}

// AuthzTenantAdminGrantView is one permission grant as the grant routes show it.
type AuthzTenantAdminGrantView struct {
	_ struct{} `description:"One permission grant of a role: the permission it was written as, and the (resource, action) pair the policy engine matches on."`

	// Tenant is the name of the tenant the grant belongs to.
	Tenant string `json:"tenant" required:"true" description:"The name of the tenant the grant belongs to."`
	// Role is the role holding the grant.
	Role string `json:"role" required:"true" description:"The role holding the grant."`
	// Permission is the permission the pair translates to, empty when no declared permission matches.
	Permission string `json:"permission" required:"true" description:"The permission the (resource, action) pair translates to, for example authz.tenant.role.manage; the empty string when the pair matches no declared permission, which is a grant left from a vocabulary this process no longer carries."`
	// Resource is the resource the grant matches on.
	Resource string `json:"resource" required:"true" description:"The resource the grant matches on, kept beside the permission so an untranslatable grant can still be diagnosed."`
	// Action is the action the grant matches on.
	Action string `json:"action" required:"true" description:"The action the grant matches on, kept beside the permission so an untranslatable grant can still be diagnosed."`
	// CreatedAt is when the grant was written.
	CreatedAt time.Time `json:"created_at" required:"true" description:"When the grant was written, as an RFC 3339 instant in UTC."`
}

func (p *product) grantViewOf(g authz.GrantRecord, tenantName string) AuthzTenantAdminGrantView {
	view := AuthzTenantAdminGrantView{
		Tenant:    tenantName,
		Role:      string(g.Role),
		Resource:  g.Resource,
		Action:    g.Action,
		CreatedAt: g.CreatedAt.UTC(),
	}
	if permission, ok := p.catalog.PermissionOf(g.Resource, g.Action); ok {
		view.Permission = string(permission)
	}
	return view
}

// AuthzTenantAdminBindingView is one role binding as the binding routes show it.
type AuthzTenantAdminBindingView struct {
	_ struct{} `description:"One role binding: an account holds a role within a tenant."`

	// Tenant is the name of the tenant the binding belongs to.
	Tenant string `json:"tenant" required:"true" description:"The name of the tenant the binding belongs to."`
	// Account is the account the role is bound to.
	Account string `json:"account" required:"true" description:"The account the role is bound to."`
	// Role is the role bound to the account.
	Role string `json:"role" required:"true" description:"The role bound to the account."`
	// GrantedAt is when the binding was written.
	GrantedAt time.Time `json:"granted_at" required:"true" description:"When the binding was written, as an RFC 3339 instant in UTC."`
}

func bindingViewOf(b authz.Binding, tenantName string) AuthzTenantAdminBindingView {
	return AuthzTenantAdminBindingView{
		Tenant:    tenantName,
		Account:   b.Account,
		Role:      string(b.Role),
		GrantedAt: b.GrantedAt.UTC(),
	}
}

func bindingViewsOf(bindings []authz.Binding, tenantName string) []AuthzTenantAdminBindingView {
	views := make([]AuthzTenantAdminBindingView, len(bindings))
	for i, b := range bindings {
		views[i] = bindingViewOf(b, tenantName)
	}
	return views
}

// AuthzTenantAdminRoleBindingView is one account holding a role, as the role
// usage read shows it.
type AuthzTenantAdminRoleBindingView struct {
	_ struct{} `description:"One account holding a role within a tenant, as the role usage read shows it."`

	// Account is the account the role is bound to.
	Account string `json:"account" required:"true" description:"The account the role is bound to."`

	// DisplayName is the account's display name, empty when no identity reader is assembled or the account is unknown.
	DisplayName string `json:"display_name" required:"true" description:"The account's display name, as the host's account identity reader reports it. Empty when the assembly delivers no identity reader or the reader knows no name for the account."`

	// Username is the account's login username, empty when no identity reader is assembled or the account has none.
	Username string `json:"username" required:"true" description:"The account's login username, as the host's account identity reader reports it: unique, user-facing, and not an identifier of the account. Empty when the assembly delivers no identity reader or the account has none; it is never a fallback to another login identifier."`

	// Active reports whether the account is still active, nil when the state is unknown.
	Active *bool `json:"active" required:"true" nullable:"true" description:"Whether the account is still active. Null when the assembly delivers no account identity reader or the reader does not know the account: an unavailable identity state is reported as unknown, never as false."`

	// Kind is the holder account's kind, user or service, nil when unknown.
	Kind *string `json:"kind" required:"true" nullable:"true" description:"The holder account's kind: user or service. Null when the assembly delivers no account identity reader or the reader does not know the account. An account the reader knows without a kind reads as user."`

	// GrantedAt is when the binding was written.
	GrantedAt time.Time `json:"granted_at" required:"true" description:"When the binding was written, as an RFC 3339 instant in UTC."`
}

func roleBindingViewOf(b authz.Binding, identity authz.AccountIdentity, known bool) AuthzTenantAdminRoleBindingView {
	view := AuthzTenantAdminRoleBindingView{
		Account:   b.Account,
		GrantedAt: b.GrantedAt.UTC(),
	}
	if !known {
		return view
	}
	view.DisplayName = identity.DisplayName
	view.Username = identity.Username
	active := identity.Active
	view.Active = &active
	kind := identity.Kind
	if kind == "" {
		kind = string(authn.KindUser)
	}
	view.Kind = &kind
	return view
}

func roleBindingViewsOf(bindings []authz.Binding, identities map[string]authz.AccountIdentity) []AuthzTenantAdminRoleBindingView {
	views := make([]AuthzTenantAdminRoleBindingView, len(bindings))
	for i, b := range bindings {
		identity, known := identities[b.Account]
		views[i] = roleBindingViewOf(b, identity, known)
	}
	return views
}

func (p *product) roleMemberCounts(ctx context.Context, tenant string, roles []authz.RoleRecord) (map[authz.Role]*int, error) {
	counts := make(map[authz.Role]*int, len(roles))
	if p.identities == nil {
		for _, role := range roles {
			counts[role.Role] = nil
		}
		return counts, nil
	}
	bindings, err := p.manager.Bindings(ctx, tenant)
	if err != nil {
		return nil, p.failureOf("listing the roles' bindings", err)
	}
	accountsByRole := make(map[authz.Role][]string, len(roles))
	seen := make(map[string]struct{}, len(bindings))
	accounts := make([]string, 0, len(bindings))
	for _, b := range bindings {
		accountsByRole[b.Role] = append(accountsByRole[b.Role], b.Account)
		if _, twice := seen[b.Account]; twice {
			continue
		}
		seen[b.Account] = struct{}{}
		accounts = append(accounts, b.Account)
	}
	var identities map[string]authz.AccountIdentity
	if len(accounts) > 0 {
		identities, err = p.accountIdentities(ctx, tenant, accounts)
		if err != nil {
			return nil, err
		}
	}
	for _, role := range roles {
		active := 0
		for _, account := range accountsByRole[role.Role] {
			identity, known := identities[account]
			if known && identity.Active && (identity.Kind == "" || identity.Kind == string(authn.KindUser)) {
				active++
			}
		}
		count := active
		counts[role.Role] = &count
	}
	return counts, nil
}

func (p *product) accountIdentities(ctx context.Context, tenant string, accounts []string) (map[string]authz.AccountIdentity, error) {
	if p.identities == nil {
		return nil, nil
	}
	identities, err := p.identities.Identities(ctx, tenant, accounts)
	if err != nil {
		return nil, p.unavailable("reading the accounts behind the role bindings", err)
	}
	return identities, nil
}
