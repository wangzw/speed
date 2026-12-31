// Package delivery delivers the credentials a plan names into execution
// environments, as files, helper programs, environment variables and
// directories, through the carriers the assembly provides.
package delivery

import (
	"context"
	"io/fs"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// Deliveries applies delivery plans to environments. Every method works inside
// the tenant of ctx and answers ErrUnsupported when the carrier kind is not
// registered; the sentinels of package credential are passed through.
type Deliveries interface {
	// Prepare validates p for an environment of carrier kind kind and returns
	// what the environment must be created with. It does not require the
	// environment to exist and records nothing; a plan with Dirs or a helper
	// item must be prepared before its environment is created.
	Prepare(ctx context.Context, kind string, p Plan) (Prepared, error)
	// Apply makes the deliveries of env match p and may be repeated. A plan
	// whose Use and Items are both empty withdraws the files, helpers and
	// environment variables and leaves the directories.
	Apply(ctx context.Context, env Environment, p Plan) error
	// Env returns the environment variables to merge into a new command's
	// environment now; those that cannot be given are listed in Missing.
	Env(ctx context.Context, env Environment) (EnvResult, error)
	// Sync rewrites every file of env, after the environment recovers. It
	// returns nil when env has no plan.
	Sync(ctx context.Context, env Environment) error
	// Forget releases env from package credential and deletes its plan and
	// delivery records, after the environment no longer exists. It releases
	// env even when env has no plan.
	Forget(ctx context.Context, env Environment) error
	// Status reports every item and directory of env's plan.
	Status(ctx context.Context, env Environment) (PlanStatus, error)
	// Withdraw removes every file and helper written into env without
	// touching its uses. Until the next Apply, helper calls for env are
	// answered as having no credential and signing requests fail. It returns
	// nil only once everything is removed and may be retried.
	Withdraw(ctx context.Context, env Environment) error
}

// Environment is a holder: Kind is the carrier kind and ID identifies the
// environment within that carrier.
type Environment = credential.Holder

// Plan declares what one environment receives.
type Plan struct {
	// OnBehalfOf is the user who initiated the call; empty means the user is
	// absent.
	OnBehalfOf string
	// User is the identity the environment runs as. It is required the first
	// time Dirs is given; nil afterwards keeps the recorded one.
	User *credential.User
	// Use maps each alias to the credential it uses.
	Use   map[string]credential.Use
	Items []Item
	// Dirs nil in Apply keeps the directories the environment already has.
	Dirs []DirMount
}

// Item is one delivery: exactly one of Env, File and Helper is non-zero.
type Item struct {
	// Env is the name of an environment variable.
	Env    string
	File   *FileTarget
	Helper *HelperTarget
	// Value is the template of an Env or File item.
	Value string
}

// FileTarget is a file written into the environment.
type FileTarget struct {
	// Path is an absolute path in the environment.
	Path string
	// Mode zero means 0600.
	Mode fs.FileMode
}

// HelperTarget is a helper program written into the environment.
type HelperTarget struct {
	// Path is an absolute path in the environment.
	Path string
	// Protocol is the calling convention the helper answers.
	Protocol string
	// Socket is where the signing socket lives in the environment; required
	// when Protocol is ssh-agent.
	Socket string
	Routes []Route
}

// Route answers the helper calls for one host.
type Route struct {
	// Host empty matches any host.
	Host string
	// Slots maps each slot of the protocol to its template.
	Slots map[string]string
}

// DirMount places a directory credential in the environment.
type DirMount struct {
	// Alias is an alias of Plan.Use that names a directory credential.
	Alias string
	// Target is where the directory appears in the environment.
	Target string
}

// Prepared is what Deliveries.Prepare returns.
type Prepared struct {
	Dirs []DirDeclaration
	// Helper reports that the plan has a helper item.
	Helper bool
}

// DirDeclaration is what the environment must be created with for one
// directory.
type DirDeclaration struct {
	Alias  string
	Target string
	// Declaration comes from the carrier; nil when none is needed.
	Declaration any
}

// EnvResult is what Deliveries.Env returns.
type EnvResult struct {
	Env map[string]string
	// Missing lists the variables that cannot be given now.
	Missing []MissingEnv
}

// MissingEnv is an environment variable that cannot be given now.
type MissingEnv struct {
	Name string
	// Reason is the classified cause.
	Reason string
}

// PlanStatus is what Deliveries.Status returns.
type PlanStatus struct {
	Items []ItemStatus
	Dirs  []DirStatus
}

// ItemStatus is the state of one item.
type ItemStatus struct {
	Item Item
	// Delivered means, for a file or helper, that it should exist and the
	// environment holds the content it should; for an environment variable,
	// that it can be given now.
	Delivered bool
	// Versions maps each alias to the credential version the delivered
	// content derives from.
	Versions map[string]int64
	// ExpiresAt is the earliest expiry among the values in the delivered
	// content.
	ExpiresAt *time.Time
	// Reason is the classified cause when the item is not delivered.
	Reason string
}

// DirStatus is the state of one directory.
type DirStatus struct {
	Mount DirMount
	// Lost means the credential has been deleted.
	Lost bool
	// Placed means the directory is in the environment.
	Placed bool
	// Reason is why the credential cannot be handed out or is invalid, or
	// why placing failed.
	Reason string
}
