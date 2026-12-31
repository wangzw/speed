package credential

import (
	"context"
	"io/fs"
	"net/http"
	"time"

	"github.com/vislake/speed/pkg/log"
)

// Kind is the resource type of a credential kind, declared by modules and
// consumed by credential.manager through core.Resources. A kind is registered
// at init time, so it gets no logger, clock or outbound client of its own:
// credential.manager passes them on each call through Support. Two enabled
// modules declaring the same Name fail the start.
type Kind struct {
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
	// Renewer is for a value kind; nil means a static credential.
	Renewer Renewer
	// Dir is for a directory kind; nil means the generic kind.
	Dir DirKind
	// Signer is for a signing kind.
	Signer Signer
}

// Support is what credential.manager hands a kind on each call.
type Support struct {
	// HTTP is the restricted outbound client.
	HTTP *http.Client
	Now  func() time.Time
	// Log may be nil.
	Log log.Logger
	// Config reads the string at key under this kind's kinds.<kind>
	// configuration; ok is false when the key is absent or not a string.
	Config func(key string) (string, bool)
	// ConfigList reads the list of strings at key; ok is false when the key is
	// absent or not a list of strings.
	ConfigList func(key string) ([]string, bool)
	// Tenant is the tenant of this call.
	Tenant string
}

// Renewer derives a fresh value from a credential's original. A Renewer
// must meet these obligations:
//
//   - Renew keeps no state between calls: whatever must persist is returned in
//     Renewed.State.
//   - Renew answers ErrRejected when the third party plainly rejects the
//     original, ErrBadParams when it plainly rejects the params, and anything
//     else as a transient failure; the client's own misconfiguration is never
//     ErrRejected.
//   - Renew, Revoke and Discard return errors that carry no body of the third
//     party's response.
//   - Revoke and Discard are best effort and repeatable, and their failure
//     does not stop later steps.
//   - Discard revokes the value it is given and the original once each; it is
//     the only place that revokes a shared value.
type Renewer interface {
	// Renew returns a new value from state, which is the original as last
	// returned in Renewed.State or registered.
	Renew(ctx context.Context, s Support, state map[string][]byte, params map[string]string) (Renewed, error)
	// Revoke revokes a value issued for one holder.
	Revoke(ctx context.Context, s Support, state map[string][]byte, fields map[string][]byte) error
	// Discard is called when the original is deleted; value is the shared
	// value, nil when there is none.
	Discard(ctx context.Context, s Support, state, value map[string][]byte) error
	// PerHolder reports whether each holder's alias gets its own value, which
	// is revoked when it is no longer used. When false the uses of a
	// credential share one value, State changes on renewal, and uses carry no
	// params.
	PerHolder() bool
}

// Renewed is the result of Renewer.Renew.
type Renewed struct {
	// Fields is the value handed to the holder.
	Fields map[string][]byte
	// IssuedAt is the time of issue; the zero value means the time Renew
	// returned.
	IssuedAt time.Time
	// ExpiresAt is the end of validity; the zero value means no expiry.
	ExpiresAt time.Time
	// State, when non-empty, replaces the original.
	State map[string][]byte
	// Account is non-empty when the third-party account can be read.
	Account string
	// Deadline is the original's deadline, which refresh cannot extend; nil
	// unless the third party or the tool states one.
	Deadline *time.Time
}

// Signer signs with a credential whose private key never leaves the platform.
// A Signer must meet these obligations:
//
//   - Keys and Sign never write the private key into anything they return, a
//     log or an error.
//   - Sign answers an error for Flags it does not recognise rather than
//     ignoring them.
//   - Check and Available contact no third party and connect to no socket.
type Signer interface {
	// Check validates fields on Create and Replace; an error keeps the
	// credential from being stored.
	Check(ctx context.Context, s Support, owner Owner, fields map[string][]byte) error
	// Available says whether the credential can sign now and, when it cannot,
	// why. It looks only at the fields and the configuration.
	Available(ctx context.Context, s Support, state map[string][]byte) (Reason, bool)
	// Keys returns the public keys the credential can sign with.
	Keys(ctx context.Context, s Support, state map[string][]byte) ([]PublicKey, error)
	// Sign signs r.Data with the key r.Key names and returns the content of
	// the signature string of the SSH agent protocol.
	Sign(ctx context.Context, s Support, state map[string][]byte, r SignRequest) ([]byte, error)
}

// DirKind is implemented by a kind that knows a tool's directory layout. A
// DirKind must meet these obligations:
//
//   - Every method reaches the directory only through the Dir it is given.
//   - Inspect only reads and never changes the directory; content in an
//     unexpected format counts as an absent login and never panics.
//   - Lock excludes the tool's own lock and makes the tool see it as valid
//     while held.
//   - Refresh does not go through Lock when it runs the official tool, which
//     runs with the image and identity of the RunSpec it is given.
//   - DirState.Deadline is set only when the third party or the tool states a
//     time that refresh cannot extend.
type DirKind interface {
	// Files returns the paths in the directory that belong to the credential;
	// empty means the whole directory.
	Files() []string
	// Inspect reads the login state of the directory.
	Inspect(dir Dir) (DirState, error)
	// Lock takes the tool's lock.
	Lock(ctx context.Context, dir Dir) (release func(), err error)
	// Refresh renews the login, running the official tool through run when
	// NeedsRunner is true.
	Refresh(ctx context.Context, s Support, dir Dir, run Runner, spec RunSpec) error
	// IdleAfter is the default for how long an idle directory goes before it
	// is refreshed.
	IdleAfter() time.Duration
	// NeedsRunner reports whether refreshing runs the official tool.
	NeedsRunner() bool
}

// Dir is a restricted handle on one credential directory. A name is a path
// relative to the directory. Every method fails when a component of the path
// is a symbolic link or the last one is not a regular file. The handle does
// not reveal where the directory is on the host.
type Dir interface {
	// List returns the regular files of the directory; each FileInfo's Name
	// is the path relative to the directory, not a base name.
	List() ([]fs.FileInfo, error)
	// ReadFile reads a file; it fails without reading when the file exceeds
	// limit bytes.
	ReadFile(name string, limit int64) ([]byte, error)
	// WriteFile writes a temporary file and renames it into place.
	WriteFile(name string, mode fs.FileMode, data []byte) error
	// Remove removes a file.
	Remove(name string) error
	// Mkdir makes a directory; a directory-style lock uses it.
	Mkdir(name string) error
	// Rmdir removes a directory.
	Rmdir(name string) error
	// Touch creates a file or updates its modification time.
	Touch(name string) error
	// Flock takes a flock(2) file lock on a regular file of the directory. It
	// is invisible to fcntl record locks, so a tool that locks with fcntl is
	// not excluded by it.
	Flock(ctx context.Context, name string) (unlock func(), err error)
}

// DirState is the login state a DirKind reads from a directory.
type DirState struct {
	Login LoginState
	// Stale means the token has expired or is about to, and refreshing is
	// needed before it is usable.
	Stale   bool
	Account string
	// Deadline is when the login ends, which refresh cannot extend; nil when
	// unknown.
	Deadline *time.Time
}

// LoginState is whether a directory holds a login.
type LoginState string

// The login states.
const (
	LoginAbsent LoginState = "absent"
	LoginUsable LoginState = "usable"
	LoginDead   LoginState = "dead"
)
