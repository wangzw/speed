package credential

import (
	"context"
	"time"
)

// Runner runs an official tool against a directory credential in a temporary
// execution environment. A sandbox carrier delivers it exclusively;
// credential.manager takes it up dynamically in Init rather than declaring it
// as a dependency.
type Runner interface {
	// Run runs s inside the tenant of ctx and returns the tool's exit code. It
	// answers an error when the command times out, is lost or runs out of
	// memory.
	Run(ctx context.Context, s RunSpec) (exitCode int, err error)
	// Sweep cleans up what earlier runs did not get to clean up.
	Sweep(ctx context.Context) error
}

// RunSpec describes one tool run.
type RunSpec struct {
	Image string
	User  User
	// Dir is the directory handed to the tool.
	Dir DirRef
	// Target is where the directory appears in the execution environment.
	Target  string
	Argv    []string
	Env     map[string]string
	Timeout time.Duration
}
