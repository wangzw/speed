package docker

import (
	"context"
	"slices"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/sandbox"
)

// Release stops the sandbox's container and keeps it together with the record volume. The stop
// waits as long as the daemon's default grace period, after which the daemon kills the process;
// the container's main process is expected to end on SIGTERM. A container that does not exist, or
// that is already stopped, is a success.
func (r *dockerRuntime) Release(ctx context.Context, sandboxID string) error {
	err := r.calls.ContainerStop(ctx, sandboxID, containerName(r.deployment, sandboxID), client.ContainerStopOptions{})
	if err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	return nil
}

// Remove force-removes the sandbox's container together with its anonymous volumes and then its
// record volume. Each of the two that does not exist counts as removed, so a repeated call
// succeeds. A failure to remove the container leaves the record volume alone.
func (r *dockerRuntime) Remove(ctx context.Context, sandboxID string) error {
	err := r.calls.ContainerRemove(ctx, sandboxID, containerName(r.deployment, sandboxID), client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	if err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	err = r.calls.VolumeRemove(ctx, sandboxID, recordVolumeName(r.deployment, sandboxID), client.VolumeRemoveOptions{})
	if err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	return nil
}

// Observe lists the sandboxes of the deployment: one entry per sandbox identity found on a
// container, stopped ones included, running only when the container is. An identity that is found
// only on a record volume is listed as not running. A volume without the sandbox identity label,
// which is a mount source volume, is not a sandbox. The result is ordered by sandbox identity.
func (r *dockerRuntime) Observe(ctx context.Context) ([]sandbox.Observed, error) {
	containers, err := r.calls.ContainerList(ctx, "", client.ContainerListOptions{All: true, Filters: deploymentFilter(r.deployment)})
	if err != nil {
		return nil, err
	}
	volumes, err := r.calls.VolumeList(ctx, "", client.VolumeListOptions{Filters: deploymentFilter(r.deployment)})
	if err != nil {
		return nil, err
	}
	running := map[string]bool{}
	for _, c := range containers.Items {
		if id, ok := sandboxIDOf(c.Labels); ok {
			running[id] = running[id] || c.State == container.StateRunning
		}
	}
	for _, v := range volumes.Items {
		if id, ok := sandboxIDOf(v.Labels); ok {
			if _, seen := running[id]; !seen {
				running[id] = false
			}
		}
	}
	out := make([]sandbox.Observed, 0, len(running))
	for id, up := range running {
		out = append(out, sandbox.Observed{SandboxID: id, Running: up})
	}
	slices.SortFunc(out, func(a, b sandbox.Observed) int { return strings.Compare(a.SandboxID, b.SandboxID) })
	return out, nil
}

// Ping asks the daemon once whether it answers, through the ping operation, and touches no
// container. A failure wraps sandbox.ErrRuntimeUnavailable and is not retried.
func (r *dockerRuntime) Ping(ctx context.Context) error {
	return r.calls.Ping(ctx)
}
