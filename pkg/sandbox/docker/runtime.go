package docker

import "log/slog"

// dockerRuntime is the backend's state: the recorded daemon, the deployment name and the module's
// logger. The configuration of the module adds its fields here; newDockerRuntime keeps the
// parameters it has.
type dockerRuntime struct {
	calls      *calls
	deployment string
	logger     *slog.Logger
}

func newDockerRuntime(d daemon, deployment string, logger *slog.Logger) *dockerRuntime {
	c := newCalls(d, logger)
	return &dockerRuntime{calls: c, deployment: deployment, logger: c.logger}
}
