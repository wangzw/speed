package credential

import (
	"context"
	"time"
)

// Authorizer obtains credentials through a user's authorization at a
// provider, delivered exclusively by the credential.manager module. Every
// method works inside the tenant of ctx.
type Authorizer interface {
	// Begin starts an authorization and returns what to show the user. It
	// answers ErrInvalidSpec for a provider that is not configured and
	// ErrAddressNotAllowed when a provider address is a disallowed private one.
	Begin(ctx context.Context, r AuthRequest) (AuthSession, error)
	// Complete finishes a code flow with the state and code of the callback.
	// It answers ErrNotFound when the state matches no session or the
	// session's owner differs from owner.
	Complete(ctx context.Context, owner Owner, state, code string) (Credential, error)
	// Poll asks the provider once whether a device flow has completed. It
	// answers ErrPending while it has not, and ErrAuthFailed for a failed
	// session.
	Poll(ctx context.Context, id string) (AuthSession, error)
	// Session reads a session without asking the provider.
	Session(ctx context.Context, id string) (AuthSession, error)
	// Cancel deletes an unfinished session. It answers ErrPending while
	// another call is completing it.
	Cancel(ctx context.Context, id string) error
	// Providers returns the names of the configured providers.
	Providers(ctx context.Context) ([]string, error)
}

// Flow is the authorization flow of a session.
type Flow string

// The flows.
const (
	FlowCode   Flow = "code"
	FlowDevice Flow = "device"
)

// AuthStatus is the progress of an authorization session.
type AuthStatus string

// The statuses.
const (
	AuthPending   AuthStatus = "pending"
	AuthCompleted AuthStatus = "completed"
	AuthFailed    AuthStatus = "failed"
)

// AuthRequest starts an authorization.
type AuthRequest struct {
	// Provider is a provider declared in the configuration.
	Provider    string
	Flow        Flow
	Name        string
	Description string
	CreatedBy   string
	Owner       Owner
	Scopes      []string
	Unattended  bool
	// NewID is optional; the new credential takes this ID.
	NewID string
	// Credential, when non-empty, reauthorizes that credential.
	Credential string
}

// AuthSession is an authorization in progress or finished.
type AuthSession struct {
	// ID is not a secret and may appear in paths and logs.
	ID string
	// State is non-empty only in the result of Begin; the callback finds the
	// session by it.
	State  string
	Owner  Owner
	Flow   Flow
	Status AuthStatus
	// Credential is the resulting credential when Status is AuthCompleted.
	Credential string
	// URL is the address for the user to open in the code flow.
	URL string
	// UserCode and VerificationURL are for the device flow.
	UserCode        string
	VerificationURL string
	// Interval is the least time between two Poll calls in the device flow.
	Interval  time.Duration
	ExpiresAt time.Time
	// Reason is the classified cause when Status is AuthFailed.
	Reason string
}
