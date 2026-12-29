package docker

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/vislake/speed/pkg/sandbox"
)

// dockerRuntime is the backend's state: the recorded daemon, the deployment name, the module's
// logger and the judged configuration.
type dockerRuntime struct {
	calls      *calls
	deployment string
	logger     *slog.Logger
	cfg        moduleConfig
	// mountRoots holds the cleaned root directory of each mount source, by source name.
	mountRoots map[string]string
}

func newDockerRuntime(d daemon, deployment string, logger *slog.Logger) *dockerRuntime {
	c := newCalls(d, logger)
	return &dockerRuntime{calls: c, deployment: deployment, logger: c.logger}
}

// newConfiguredRuntime is newDockerRuntime for a configuration that validate has judged.
func newConfiguredRuntime(d daemon, cfg *moduleConfig, checked validated, logger *slog.Logger) *dockerRuntime {
	rt := newDockerRuntime(d, cfg.Deployment, logger)
	rt.cfg = *cfg
	rt.mountRoots = checked.mountRoots
	return rt
}

var _ sandbox.Runtime = (*dockerRuntime)(nil)

// Name is the module's name.
func (r *dockerRuntime) Name() string { return ModuleName }

// Capabilities states what the configuration vouches for: a size limit on the writable layer and
// the isolation of sandboxes.
func (r *dockerRuntime) Capabilities() sandbox.Capabilities {
	return sandbox.Capabilities{DiskLimit: r.cfg.DiskLimit, Isolation: r.cfg.Isolation}
}

// Ensure holds the place of the ensure part of the backend; until that exists it refuses every call.
func errPending(method string) error {
	return fmt.Errorf("%w: %s is not implemented", sandbox.ErrRuntimeUnavailable, method)
}

func (r *dockerRuntime) Ensure(context.Context, sandbox.Instance) ([]sandbox.PublishedPort, error) {
	return nil, errPending("Ensure")
}
