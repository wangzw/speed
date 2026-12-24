package authn

import (
	"context"
	"time"
)

// ServiceAccount is one service account together with the tenant that owns it.
type ServiceAccount struct {
	// Account is the account row; its Kind is always KindService.
	Account Account
	// Tenant is the identifier of the tenant that owns the account.
	Tenant string
}

// ServiceAccountQuery selects one page of a tenant's service accounts. The zero
// value asks for the first page at the default size.
type ServiceAccountQuery struct {
	// Cursor continues after the account it names; empty starts at the first page.
	Cursor string
	// Limit is the page size: 0 means 100, and a larger value is capped at 1000.
	Limit int
}

// ServiceAccounts creates service accounts and issues, lists and revokes their
// secrets. It is declared here and delivered exclusively by authn.serviceaccount.
//
// CreateServiceAccount creates an enabled service account through
// AccountAdmin.Create and writes its membership in tenant in the same
// transaction; the display name is at most 100 characters. An empty tenant or a
// display name empty after trimming or over 100 characters is ErrInvalidArgument;
// an identifier collision from AccountAdmin.Create is ErrAccountExists.
//
// ServiceAccount reads the account row and its one membership. An absent,
// deleted or non-service account is ErrAccountNotFound; a service account
// without exactly one membership is a data defect and answers ErrUnavailable.
//
// TenantServiceAccounts lists, in ascending account-identifier order, the
// service accounts of tenant, disabled ones included and tombstones excluded; an
// empty next string means there is no further page.
//
// CreateServiceSecret mints a 256-bit secret with the spd_cs_ prefix for an
// undeleted service account and stores only its SHA-256 digest, so the plaintext
// appears in the return values once. issuer is recorded as the account that
// issued the secret and may be empty when a host issues through this interface.
// An absent or deleted account and an account that is not a service account are
// ErrAccountNotFound; a label over 100 bytes or expires not after the current
// instant is ErrInvalidArgument; a missing expiry while a maximum lifetime is
// configured is ErrSecretExpiryRequired, and one beyond it is
// ErrSecretExpiryTooLong.
//
// ListServiceSecrets reports each secret's identifier, label, issuer, creation
// instant, expiry, revocation and last use, never the secret itself. An absent
// or non-service account is ErrAccountNotFound.
//
// RevokeServiceSecret writes revoked_at and, after it commits, revokes the
// secret's service sessions. The call is idempotent: a repeat changes no row
// and revokes the sessions again, completing an interrupted cleanup; a session
// revocation that fails answers ErrCleanupIncomplete. A secret that is absent
// or belongs to another account is ErrSecretNotFound.
//
// The interface itself asks no permission, no anti-escalation judgement, writes
// no audit row and refuses no personal tenant: these belong on the routes, and a
// host that calls through the interface owns access control and audit.
type ServiceAccounts interface {
	CreateServiceAccount(ctx context.Context, tenant, displayName string) (ServiceAccount, error)
	ServiceAccount(ctx context.Context, id AccountID) (ServiceAccount, error)
	TenantServiceAccounts(ctx context.Context, tenant string, q ServiceAccountQuery) (list []ServiceAccount, next string, err error)
	CreateServiceSecret(ctx context.Context, id, issuer AccountID, label string, expires *time.Time) (secretID, secret string, err error)
	ListServiceSecrets(ctx context.Context, id AccountID) ([]ServiceSecretInfo, error)
	RevokeServiceSecret(ctx context.Context, id AccountID, secretID string) error
}

// ServiceSecretPolicy judges whether an issuer may issue a service secret for
// another account. It is declared here and implemented by the authorization
// capability; a module takes it up optionally, and its absence refuses issuance
// rather than allowing it.
type ServiceSecretPolicy interface {
	// Issuable reports whether every permission target holds in tenant's policy
	// domain is within the set issuer holds in the same domain. It answers
	// ErrSecretEscalation when the target holds a permission the issuer does not,
	// and ErrUnavailable when the held sets cannot be read.
	Issuable(ctx context.Context, tenant string, issuer, target AccountID) error
}
