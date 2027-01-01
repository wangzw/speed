package credential

import (
	"context"
	"time"
)

// Uses lets a holder use credentials, delivered exclusively by the
// credential.manager module. Every method works inside the tenant of ctx.
type Uses interface {
	// Preview validates uses as Hold would and returns the location of each
	// directory credential after refreshing it. It records nothing.
	Preview(ctx context.Context, o HoldOptions, uses map[string]Use) (map[string]DirRef, error)
	// Hold registers the complete set of credentials a holder uses; an empty
	// set withdraws all its uses and keeps the holder. It may be repeated.
	Hold(ctx context.Context, h Holder, o HoldOptions, uses map[string]Use) error
	// Value returns the current value of an alias, renewing it first when it
	// is missing, expired or short of its renewal ratio. It never returns an
	// expired value and answers ErrInvalidUse for a directory or signing alias.
	Value(ctx context.Context, h Holder, alias string) (Value, error)
	// Refresh renews the aliases of h that lack a value or are short of their
	// ratio; it returns the first error after trying them all.
	Refresh(ctx context.Context, h Holder) error
	// Snapshot returns the current sequence and the state of every alias
	// without renewing and without contacting a third party.
	Snapshot(ctx context.Context, h Holder) (Snapshot, error)
	// Directory returns the directory of an alias, refreshed first. It answers
	// ErrInvalidUse for a value or signing alias.
	Directory(ctx context.Context, h Holder, alias string) (DirRef, error)
	// Release withdraws a holder that no longer exists. It returns nil when
	// there is no such holder.
	Release(ctx context.Context, h Holder) error
	// Sequences pages through the holders of one kind with their change
	// sequences, ordered by tenant then ID. Under tenant.CrossTenant it spans
	// all tenants, otherwise only the tenant of ctx. after is the Cursor of the
	// previous page. A page with holders answers the Cursor of its last holder,
	// the last page included; the page past the last holder is empty and
	// answers after, so paging ends at the first empty page.
	Sequences(ctx context.Context, kind string, after Cursor, limit int) ([]HolderSequence, Cursor, error)
	// Keys returns the public keys a signing alias can sign with now. It
	// answers ErrInvalidUse for a value or directory alias and ErrUnavailable
	// when the credential cannot sign.
	Keys(ctx context.Context, h Holder, alias string) ([]PublicKey, error)
	// Sign signs r.Data with the key r.Key names and returns the content of
	// the signature string of the SSH agent protocol. It answers ErrUnknownKey
	// when the credential has no such key and re-checks availability on every
	// call.
	Sign(ctx context.Context, h Holder, alias string, r SignRequest) ([]byte, error)
}

// PublicKey is a public key a signing credential can sign with.
type PublicKey struct {
	// Blob is the key in the SSH wire format.
	Blob    []byte
	Comment string
}

// SignRequest asks for one signature.
type SignRequest struct {
	// Key is the public key to sign with, in the SSH wire format.
	Key []byte
	// Data is the data to sign.
	Data []byte
	// Flags are the signature flags of the SSH agent protocol.
	Flags uint32
	// HostKey is the server host key the requester reports, nil when there is
	// none. It only enters the audit and is not verified.
	HostKey []byte
}

// HolderSequence is the change sequence of one holder.
type HolderSequence struct {
	Tenant   string
	Holder   Holder
	Sequence int64
}

// Listener is delivered by a consumer that wants to follow changes at once;
// credential.manager takes up all of them in Init. HolderChanged is called
// after a write that raised the holder's change sequence has committed, in
// the process that made it, and must return immediately. It is a hint only:
// Uses.Sequences remains the basis for catching up.
type Listener interface {
	HolderChanged(ctx context.Context, tenant string, h Holder)
}

// Holder identifies a party that uses credentials.
type Holder struct {
	// Kind is chosen by the consumer.
	Kind string `json:"kind"`
	// ID is unique within the kind and tenant.
	ID string `json:"id"`
}

// HoldOptions modifies Uses.Hold and Uses.Preview.
type HoldOptions struct {
	// OnBehalfOf is the user who initiated the call; empty means the user is
	// absent.
	OnBehalfOf string
	// User is the identity the tool runs as; required when uses contain a
	// directory credential.
	User *User
	// IdleAfter is how long without a request for a value before background
	// renewal stops; zero takes the setting's default and NeverIdle never
	// stops.
	IdleAfter time.Duration
}

// NeverIdle is the HoldOptions.IdleAfter that keeps a use renewed forever.
const NeverIdle time.Duration = -1

// User is an operating-system identity.
type User struct {
	UID, GID int
}

// Use is a holder's use of one credential under an alias.
type Use struct {
	// Credential is the credential's ID.
	Credential string
	// Params is handed to the renewer and not interpreted here.
	Params map[string]string
	// RenewBefore renews when the remaining lifetime falls below this
	// ratio; zero takes the setting's default.
	RenewBefore float64
}

// Value is the value of one alias.
type Value struct {
	Fields map[string][]byte
	// Version is the credential version the value derives from.
	Version int64
	// ExpiresAt is nil when the value does not expire.
	ExpiresAt *time.Time
}

// Snapshot is the state of every alias of a holder at one moment.
type Snapshot struct {
	// Sequence is the change sequence at the moment of reading.
	Sequence int64
	// Uses maps each alias to its state.
	Uses map[string]UseState
}

// Outcome is what a use yields in a Snapshot.
type Outcome string

// The outcomes.
const (
	OutcomeValue     Outcome = "value"
	OutcomeNone      Outcome = "none"
	OutcomeKeep      Outcome = "keep"
	OutcomeDirectory Outcome = "directory"
	OutcomeSigner    Outcome = "signer"
)

// UseState is the state of one alias.
type UseState struct {
	Outcome Outcome
	// Value is the current value when Outcome is OutcomeValue or OutcomeKeep.
	Value Value
	// Reason says why no value can be given, the directory cannot be handed
	// out or the credential cannot sign; empty otherwise.
	Reason Reason
}

// Reason is why a use yields no value.
type Reason string

// The reasons.
const (
	// ReasonPending means the credential is usable and has no value yet.
	ReasonPending Reason = "pending"
	// ReasonUpstream means renewal failed and the previous value has expired.
	ReasonUpstream Reason = "upstream"
	// ReasonBadParams means the third party rejects the use's params.
	ReasonBadParams Reason = "bad-params"
	// ReasonMissingField means the value lacks the requested field.
	ReasonMissingField Reason = "missing-field"
	// ReasonInvalid means the credential is invalid.
	ReasonInvalid Reason = "invalid"
	// ReasonDeleted means the credential was deleted.
	ReasonDeleted Reason = "deleted"
	// ReasonDisabled means Disable stopped the credential.
	ReasonDisabled Reason = "disabled"
	// ReasonAccountDisabled means the owning account is disabled.
	ReasonAccountDisabled Reason = "account-disabled"
	// ReasonMembershipSuspended means the owning user's membership is
	// suspended.
	ReasonMembershipSuspended Reason = "membership-suspended"
	// ReasonKindMissing means the kind is not declared by an enabled module.
	ReasonKindMissing Reason = "kind-missing"
	// ReasonProviderMissing means the provider is not configured.
	ReasonProviderMissing Reason = "provider-missing"
	// ReasonTenantDisabled means the tenant is disabled.
	ReasonTenantDisabled Reason = "tenant-disabled"
)

// DirRef locates a directory credential.
type DirRef struct {
	Tenant     string
	Credential string
	// Path is the directory's location in this process's file system.
	Path string
}

// Cursor is an opaque position in Uses.Sequences; the empty cursor starts from
// the beginning.
type Cursor string
