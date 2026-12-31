// Package local is the carrier for tools that run directly on the platform's
// host: an environment is a root directory the caller prepares, and the module
// credential.local delivers the carrier and the Locals that open and close
// such environments.
package local

import (
	"context"
	"errors"
)

// Kind is the carrier kind of local environments, the Kind of the
// delivery.Environment a caller builds for one.
const Kind = "local"

// ErrElsewhere is returned by Close when the environment belongs to another
// host.
var ErrElsewhere = errors.New("local: the environment belongs to another host")

// Locals opens and closes local environments. Open and Close of one
// environment exclude each other within the process.
type Locals interface {
	// Open records the environment, or updates its record, and makes it
	// running on this host.
	Open(ctx context.Context, id string, s LocalSpec) error
	// Close withdraws what was delivered into the environment and deletes its
	// record. An environment that has no record succeeds; one that belongs to
	// another host answers ErrElsewhere.
	Close(ctx context.Context, id string) error
}

// LocalSpec describes a local environment.
type LocalSpec struct {
	// Root is an existing directory on this host, owned by the process's uid;
	// every file of the environment is written under it.
	Root string
}
