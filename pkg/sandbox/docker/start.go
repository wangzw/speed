package docker

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/sandbox"
)

// iccOption is the bridge network option that switches communication between containers on the
// network on or off; the daemon reports it as the string "false" when it is off.
const iccOption = "com.docker.network.bridge.enable_icc"

// sourceDeviceOption is the volume option that holds the directory a mount source volume is bound
// to.
const sourceDeviceOption = "device"

// startBackend makes what the backend needs to exist before a sandbox does: the two networks and
// one volume for each mount source. Its first call to the daemon is the connectivity check, and
// a failure to get through ends it with an error wrapping sandbox.ErrRuntimeUnavailable.
func (r *dockerRuntime) startBackend(ctx context.Context) error {
	if !r.cfg.DiskLimit {
		r.logger.Info(logPrefix+"Limits.DiskBytes is ignored because the disk limit is not switched on",
			"setting", diskLimitItem, "value", false)
	}
	if err := r.ensureNetwork(ctx, r.cfg.Network, networkItem, false); err != nil {
		return err
	}
	if err := r.ensureNetwork(ctx, r.cfg.IsolatedNetwork, isolatedNetworkItem, true); err != nil {
		return err
	}
	for _, source := range slices.Sorted(maps.Keys(r.mountRoots)) {
		if err := r.ensureSourceVolume(ctx, source, r.mountRoots[source]); err != nil {
			return err
		}
	}
	return nil
}

// ensureNetwork makes the bridge network exist. A network that exists is kept as it is, except
// that an isolated one must have inter-container communication off, or the start fails naming
// item.
func (r *dockerRuntime) ensureNetwork(ctx context.Context, name, item string, isolated bool) error {
	res, err := r.calls.NetworkInspect(ctx, "", name)
	if err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	if err != nil {
		opts := client.NetworkCreateOptions{Driver: "bridge", Labels: deploymentLabels(r.deployment)}
		if isolated {
			opts.Options = map[string]string{iccOption: "false"}
		}
		_, err = r.calls.NetworkCreate(ctx, "", name, opts)
		if err == nil {
			return nil
		}
		if !errdefs.IsConflict(err) {
			return err
		}
		// Another replica of the deployment made it first.
		if res, err = r.calls.NetworkInspect(ctx, "", name); err != nil {
			return err
		}
	}
	if isolated && res.Network.Options[iccOption] != "false" {
		return invalidConfig(item, "names the network %q, which exists with inter-container communication on", name)
	}
	return nil
}

// ensureSourceVolume makes the volume of a mount source exist, bound to root. A volume that
// exists and is bound elsewhere is removed and made again; one that a container still uses cannot
// be removed, and the start fails naming the source and the volume.
func (r *dockerRuntime) ensureSourceVolume(ctx context.Context, source, root string) error {
	name, err := sourceVolumeName(r.deployment, source)
	if err != nil {
		return invalidConfig(mountSourcesItem, "holds a source %q whose volume name is too long", source)
	}
	res, err := r.calls.VolumeInspect(ctx, "", name)
	switch {
	case err == nil:
		if res.Volume.Options[sourceDeviceOption] == root {
			return nil
		}
		if err = r.calls.VolumeRemove(ctx, "", name, client.VolumeRemoveOptions{}); err != nil {
			if errdefs.IsConflict(err) {
				return fmt.Errorf("%w: %s.%s: the volume %q of the source %q is bound to another directory "+
					"than the configured one and a container still uses it; remove the containers or the volume",
					sandbox.ErrInvalidConfig, ModuleName, mountSourcesItem, name, source)
			}
			if !errdefs.IsNotFound(err) {
				return err
			}
		}
	case !errdefs.IsNotFound(err):
		return err
	}
	_, err = r.calls.VolumeCreate(ctx, "", client.VolumeCreateOptions{
		Name:   name,
		Driver: "local",
		DriverOpts: map[string]string{
			"type":             "none",
			"o":                "bind",
			sourceDeviceOption: root,
		},
		Labels: deploymentLabels(r.deployment),
	})
	return err
}
