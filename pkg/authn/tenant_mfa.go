package authn

import "context"

// TenantMFARequirement answers whether any tenant an account is an active
// member of requires multi-factor authentication. It is a seam: the tenant side
// implements it and the authentication side consumes it, so that this package
// imports nothing of the tenant tree and the host is what wires the two
// together.
//
// An absent implementation is the legal assembly in which only the account's
// own flag and the deployment's switch decide. A read that fails is the seam
// being unable to answer, and it is never read as "no requirement": the policy
// requires a factor, and the login refuses to complete on a requirement it
// cannot establish.
type TenantMFARequirement interface {
	// RequiresMFA reports whether any tenant the account is an active member of
	// has its multi-factor requirement in force. The account is the one whose
	// factors and policy a login is deciding for.
	RequiresMFA(ctx context.Context, id AccountID) (bool, error)
	// TenantsRequiringMFA lists the identifiers of the tenants whose
	// multi-factor requirement is in force for the account's active
	// memberships, in the order the memberships were read, and reports whether
	// the platform layer is the source. When the platform layer requires it,
	// every active membership's tenant is listed and Platform is true only
	// when the list is non-empty.
	// RequiresMFA reports true exactly when the list is non-empty, and a read
	// that fails is an error, never an empty answer.
	TenantsRequiringMFA(ctx context.Context, id AccountID) (MFARequiringTenants, error)
}

// MFARequiringTenants is the answer of TenantsRequiringMFA: the tenants where
// the multi-factor requirement is in force and whether the platform layer is
// what requires it.
type MFARequiringTenants struct {
	// Platform is true when the platform layer requires multi-factor and the
	// list is non-empty: every active membership's tenant is then listed.
	Platform bool
	// Tenants are the tenants where multi-factor is required, in membership
	// read order.
	Tenants []string
}
