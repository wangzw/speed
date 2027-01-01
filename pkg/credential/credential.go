// Package credential is the third-party credential capability's interface
// package. It carries the Credentials, Uses, Authorizer, Runner and Listener
// interfaces, the public types, the resource type Kind with the interfaces a
// kind implements, the event names and payloads, and the sentinels. It
// registers no module.
package credential

import (
	"context"
	"time"
)

// Credentials manages credentials, delivered exclusively by the
// credential.manager module. Every method works inside the tenant of ctx; a
// ctx without a tenant answers ErrNotFound. No method returns a secret.
type Credentials interface {
	// Create registers a credential from s. It answers ErrNameTaken, ErrIDTaken,
	// ErrUnknownKind, ErrQuotaExceeded, ErrUnsupported or ErrInvalidSpec when s
	// cannot be accepted. ErrIDTaken also satisfies ErrInvalidSpec, so a caller
	// that tells them apart tests ErrIDTaken first.
	Create(ctx context.Context, s Spec) (Credential, error)
	// Replace swaps the original of a value or signing credential for fields.
	Replace(ctx context.Context, id string, fields map[string][]byte) (Credential, error)
	// Update changes the name, description or unattended permission.
	Update(ctx context.Context, id string, p Patch) (Credential, error)
	// Disable stops a credential from being handed out. It is idempotent.
	Disable(ctx context.Context, id string) error
	// Enable undoes Disable. It is idempotent.
	Enable(ctx context.Context, id string) error
	// Get returns one credential.
	Get(ctx context.Context, id string) (Credential, error)
	// List returns the credentials matching q.
	List(ctx context.Context, q ListQuery) ([]Credential, error)
	// Holders returns the holders currently using the credential.
	Holders(ctx context.Context, id string) ([]Holder, error)
	// Delete removes a credential. It answers ErrInUse while holders use it
	// unless o.Force is set.
	Delete(ctx context.Context, id string, o DeleteOptions) error
	// Kinds returns the kinds declared by the enabled modules.
	Kinds(ctx context.Context) ([]KindInfo, error)
}

// Spec declares a credential to create.
type Spec struct {
	// ID is optional; when given it must not be referenced in the tenant.
	ID          string
	Name        string
	Description string
	// CreatedBy is the account that registers the credential; it may be empty.
	CreatedBy string
	// Owner is the tenant when its User is empty.
	Owner Owner
	Kind  string
	// Fields is the original of a value or signing credential; a directory
	// credential carries none.
	Fields map[string][]byte
	// Unattended permits a user-owned credential to be used while its owner is
	// absent.
	Unattended bool
}

// Owner says whom a credential belongs to.
type Owner struct {
	// User is the owning user; empty means the tenant.
	User string
}

// Patch changes a credential; a nil field is left unchanged.
type Patch struct {
	Name        *string
	Description *string
	Unattended  *bool
}

// DeleteOptions modifies Credentials.Delete.
type DeleteOptions struct {
	// Force deletes the credential even while holders use it.
	Force bool
}

// ListQuery filters Credentials.List.
type ListQuery struct {
	// Owner restricts the result to one owner; nil means any.
	Owner *Owner
	// Kind restricts the result to one kind; empty means any.
	Kind string
}

// Form is how a kind stores and delivers its credentials.
type Form string

// The forms.
const (
	FormValue     Form = "value"
	FormDirectory Form = "directory"
	FormSigning   Form = "signing"
)

// State is whether a credential holds a usable original.
type State string

// The states.
const (
	StateEmpty   State = "empty"
	StateValid   State = "valid"
	StateInvalid State = "invalid"
)

// Credential is the view of a credential. It carries no secret.
type Credential struct {
	ID          string
	Name        string
	Description string
	Owner       Owner
	Kind        string
	Form        Form
	// Provider is the provider an authorized credential was obtained from;
	// empty for the others.
	Provider   string
	Version    int64
	State      State
	Unattended bool

	// Account is non-empty when the kind can read it.
	Account string
	// ExpiresAt is the deadline of the original, after which neither renewal
	// nor refresh extends it; nil when it cannot be read.
	ExpiresAt *time.Time
	CreatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
	// RenewedAt is the last successful renewal or refresh.
	RenewedAt *time.Time
	// LastError is the classified cause of the last failed renewal or
	// refresh, cleared by a success.
	LastError string
	// InvalidReason is the classified cause when State is StateInvalid.
	InvalidReason string
	// Unavailable is non-empty when the credential cannot be handed out now.
	Unavailable Unavailable
}

// Unavailable is why a credential cannot be handed out now.
type Unavailable string

// The reasons a credential is unavailable.
const (
	// UnavailableDisabled means Disable stopped the credential.
	UnavailableDisabled Unavailable = "disabled"
	// UnavailableAccountDisabled means the owning account is disabled.
	UnavailableAccountDisabled Unavailable = "account-disabled"
	// UnavailableMembershipSuspended means the owning user's membership in
	// the tenant is suspended.
	UnavailableMembershipSuspended Unavailable = "membership-suspended"
	// UnavailableKindMissing means the kind is not declared by an enabled
	// module.
	UnavailableKindMissing Unavailable = "kind-missing"
	// UnavailableProviderMissing means the provider is not configured.
	UnavailableProviderMissing Unavailable = "provider-missing"
)

// KindInfo describes a kind to callers of Credentials.Kinds.
type KindInfo struct {
	Name string
	Form Form
	// Auth marks a kind that can only be created through an Authorizer.
	Auth bool
	// FreeForm marks a kind whose registered fields are arbitrary and handed
	// to the holder as registered.
	FreeForm bool
	// Inputs are the fields to give at registration when FreeForm is false.
	Inputs []string
	// OptionalInputs are the fields that may also be given at registration.
	OptionalInputs []string
	// Outputs are the fields of the value when FreeForm is false.
	Outputs []string
}
