package delivery

import (
	"context"
	"io/fs"

	"github.com/vislake/speed/pkg/credential"
)

// Carrier reaches the environments of one kind. Its methods answer
// ErrNotRunning when the environment exists but cannot be written now,
// ErrBusy when it is occupied or temporarily unavailable, and ErrGone only
// when it is known not to exist. A carrier calls Deliveries.Sync after an
// environment recovers and Deliveries.Forget after it no longer exists, or
// documents who does.
type Carrier interface {
	// Kind is the carrier kind, the Kind of its environments.
	Kind() string
	// Stat reports on an environment, including one that is not running.
	Stat(ctx context.Context, id string) (CarrierInfo, error)
	// WriteFile writes content at path as the environment's run identity with
	// mode, creating missing parent directories; a reader never sees a
	// partial write.
	WriteFile(ctx context.Context, id, path string, mode fs.FileMode, content []byte) error
	// RemoveFile removes path; a path that does not exist succeeds.
	RemoveFile(ctx context.Context, id, path string) error
	// DeclareDir returns what an environment must be created with for the
	// directory to appear at target, nil when nothing is needed. It does not
	// require the environment to exist and does not change the directory's
	// contents.
	DeclareDir(ctx context.Context, ref credential.DirRef, target string) (any, error)
	// CheckDir answers ErrUnsupported when the existing environment cannot
	// take the directory at target.
	CheckDir(ctx context.Context, id string, ref credential.DirRef, target string) error
	// PlaceDir makes the directory appear at target in the existing
	// environment, doing nothing when the creation declaration already did.
	// It may be repeated and does not change the directory's content.
	PlaceDir(ctx context.Context, id string, ref credential.DirRef, target string) error
	// UnplaceDir undoes PlaceDir, doing nothing when PlaceDir was not done.
	// It does not change the directory's content.
	UnplaceDir(ctx context.Context, id string, target string) error
	// SocketAddress returns the address tools connect to for the signing
	// socket of an ssh-agent helper item. It has no side effect and does not
	// require the environment to be running.
	SocketAddress(ctx context.Context, id string, helper HelperTarget) (string, error)
	// PlaceSocket makes the signing socket connectable. It may be repeated.
	PlaceSocket(ctx context.Context, id string, helper HelperTarget) error
	// RemoveSocket undoes PlaceSocket and deletes a socket file left at the
	// address; it succeeds when there is nothing. It reads only helper.Path
	// and helper.Socket.
	RemoveSocket(ctx context.Context, id string, helper HelperTarget) error
	// HelperChannel returns the channel written into a helper's
	// configuration file.
	HelperChannel(ctx context.Context, id string) ([]byte, error)
}

// CarrierInfo is what Carrier.Stat reports.
type CarrierInfo struct {
	Running bool
	// Arch is spelled as GOARCH; empty while unknown.
	Arch string
	// Helper reports that the environment can host helper calls.
	Helper bool
	// Root is the environment's root as tools see it, the template's ${root}.
	Root string
}
