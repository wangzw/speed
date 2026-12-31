package manager

import (
	"context"
	"crypto/x509"
	"net/http"
	"net/url"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
)

// tunables reads the runtime settings. The assembly implements it. A read that
// fails takes the declared default and logs a Warn; tenantMaxCredentials reads
// the tenant layer and the rest read the global layer.
type tunables interface {
	renewBefore(ctx context.Context) float64
	renewInterval(ctx context.Context) time.Duration
	renewTimeout(ctx context.Context) time.Duration
	refreshTimeout(ctx context.Context) time.Duration
	// leaseDuration is the larger of the lease-duration setting and timeout
	// plus one minute.
	leaseDuration(ctx context.Context, timeout time.Duration) time.Duration
	useIdleAfter(ctx context.Context) time.Duration
	revokeAttempts(ctx context.Context) int
	scanInterval(ctx context.Context) time.Duration
	snapshotLimit(ctx context.Context) int64
	authSessionTTL(ctx context.Context) time.Duration
	expiryNotice(ctx context.Context) time.Duration
	tenantMaxCredentials(ctx context.Context, tenant string) int
	userMaxCredentials(ctx context.Context) int
}

// config is the decoded and validated configuration; it does not change after
// Init.
type config struct {
	directoryRoot string
	// providers is keyed by provider name.
	providers map[string]provider
	// kinds is keyed by kind name.
	kinds map[string]kindConfig
	// rootCAs is the pool the outbound clients verify against; nil means the
	// system roots. Only tests set it: the configuration decoding leaves it nil.
	rootCAs *x509.CertPool
}

// provider is one entry of the providers configuration. An address that is not
// configured is nil.
//
//nolint:unused // the fields are read by the code that runs the authorization flows
type provider struct {
	name         string
	authURL      *url.URL
	tokenURL     *url.URL
	deviceURL    *url.URL
	revokeURL    *url.URL
	userinfoURL  *url.URL
	clientID     string
	clientSecret string
	redirectURL  *url.URL
	scopes       []string
	allowPrivate bool
}

// kindConfig is the configuration of one kind. tree is what Support.Config and
// Support.ConfigList read: keys are paths under kinds.<kind>, such as
// "agents.<name>.socket".
//
//nolint:unused // image and idleAfter are read by the directory code
type kindConfig struct {
	image string
	// idleAfter zero takes the value the kind gives.
	idleAfter time.Duration
	// tree is the decoded subtree as it came, so a list is a []any.
	tree map[string]any
}

// A seam implementation reaches the other seams and the dependencies through
// the manager when it is called, never when it is built, so a test double
// swapped in after construction takes effect.

// renewer is the only entry that renews, issues and refreshes. It enters the
// tenant through tenant.Catalog first.
type renewer interface {
	renew(ctx context.Context, t renewTarget, mode renewMode) error
}

// renewTarget names what to renew. With a holder it is that holder's use of
// the alias, whose value is issued per holder; without one it is the credential
// row itself, whose value is shared or which is a directory credential.
//
//nolint:unused // the fields are read by the renewer's implementation
type renewTarget struct {
	tenant       string
	credentialID string
	holder       credential.Holder
	alias        string
}

// renewMode says who renews and so how long it waits for the lease.
type renewMode int

const (
	// renewForeground serves a caller (Value, Refresh, Preview, Directory):
	// it waits for the lease, at most renew-timeout.
	renewForeground renewMode = iota
	// renewBackground serves the renewal loop: it skips what it cannot lease.
	renewBackground
)

// revoker revokes the values the revocations table marks.
type revoker interface {
	// revokeMarked revokes the rows marked must-revoke that sel selects. A
	// failure at the third party is recorded on the row and retried by the
	// loop, not returned; only an internal error is.
	revokeMarked(ctx context.Context, tenant string, sel revokeSelector) error
}

// revokeSelector selects revocation rows by credential or by holder; exactly
// one of the two is given.
//
//nolint:unused // the fields are read by the revoker's implementation
type revokeSelector struct {
	credentialID string
	holder       credential.Holder
}

// changes raises change sequences and defers what must follow a commit.
type changes interface {
	// bump adds one to the change sequence of each holder in tx.
	bump(tx *gorm.DB, tenant string, holders []credential.Holder) error
	// stage stages evt in tx's outbox when there is one; without one it
	// registers the publication to run after the commit.
	stage(tx *gorm.DB, evt event.Event) error
	// afterCommit registers fn to run once after tx commits, in registration
	// order, and drops it on rollback. tx must come from manager.transact: on
	// a transaction opened any other way it answers an internal error, which
	// wraps no sentinel and which the caller returns from the transaction
	// function so that the transaction rolls back.
	afterCommit(tx *gorm.DB, fn func()) error
}

// dirStore keeps the directories of directory credentials on disk. An
// implementation may also implement io.Closer; the module's Stop calls Close
// after asserting it.
type dirStore interface {
	// create makes the empty directory of a new credential.
	create(ctx context.Context, tenant, id string) error
	// ensure returns the directory's path, rebuilding it from the snapshot
	// when it is missing.
	ensure(ctx context.Context, tenant, id string) (path string, err error)
	// clear empties the directory and keeps it.
	clear(ctx context.Context, tenant, id string) error
	// remove deletes the directory.
	remove(ctx context.Context, tenant, id string) error
	// refresh refreshes the login in the directory of row when mode says it is
	// due: foreground only when the kind reports the token unusable,
	// background only when the directory has gone idle.
	refresh(ctx context.Context, row credentialRow, mode renewMode) error
	// rootMounted reports whether the directory root is mounted and holds the
	// marker file.
	rootMounted(ctx context.Context) bool
}

// deleter removes credentials.
type deleter interface {
	// deleteCredential deletes one credential. It may be repeated and carries
	// on what an earlier call left unfinished.
	deleteCredential(ctx context.Context, tenant, id string, m deleteMode) error
}

// deleteMode says what asked for a deletion.
type deleteMode int

const (
	// deleteRequested is Delete with Force false.
	deleteRequested deleteMode = iota
	// deleteRequestedForce is Delete with Force true.
	deleteRequestedForce
	// deleteHook is the forced deletion of the membership and account hooks.
	deleteHook
	// deletePersonal is the account deletion that removes a personal tenant's
	// credentials in one pass and their directories at once.
	deletePersonal
)

// kinds is the registry of the declared credential kinds.
type kinds interface {
	// lookup returns the kind of that name.
	lookup(name string) (credential.Kind, bool)
	// list returns every kind ordered by name.
	list() []credential.Kind
	// unavailable says why the row cannot be handed out, empty when it can.
	unavailable(ctx context.Context, row credentialRow) credential.Unavailable
	// support builds the Support a kind receives, with the outbound client
	// that fits provider: the public-only client when provider is empty,
	// otherwise the provider's own. Callers never pick a client themselves.
	support(ctx context.Context, kind, tenant, provider string) credential.Support
	// providerClient returns the outbound client of a configured provider. It
	// is never nil: an empty name gets the public-only client and an
	// unconfigured provider a client whose every request fails.
	providerClient(name string) *http.Client
}
