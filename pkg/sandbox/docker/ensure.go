package docker

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/sandbox"
)

// defaultRegistryHost is the registry an image reference without a host belongs to.
const defaultRegistryHost = "docker.io"

// Ensure makes the sandbox's container run and returns its published ports as the daemon has
// bound them for this start, together with the architecture of its image.
//
// A container that runs only gets the supervisor program put in, and its mounts are not judged
// again. One that exists but does not run has its mount sources checked as for a creation; one of
// those that was never started and whose main process is not the instance's current supervisor is
// removed and made again, keeping the record volume. When the instance has two mounts or more and
// one has a sub-path, probeSubPaths first tries each sub-path alone. The container is then prepared
// by prepareContainerForStart, which inspects it, resolves its mount targets (never started) or
// compares them with the record (started before) and only then puts anything into it, and is
// started. A container that does not exist is made first: every mount source must be
// declared and its volume must exist bound to the configured root, the image is pulled by the pull
// policy and must be a Linux image, the instance must carry a supervisor program for its
// architecture, and then the record volume and the container are made, with the fixed
// configuration of containerSpec. An existing container is not made again when the configuration
// changed.
//
// In all three cases, a container made, one started again and one that runs, the placement that
// puts the supervisor program in also puts the same program at sandbox.CallPath, so when Ensure
// returns the path holds the program for the image's architecture. A path that holds something
// other than a regular file fails Ensure with sandbox.ErrImageUnusable.
//
// Before each start, a container made and one started again but not one that runs, sandbox.ScratchDir
// is put as a directory owned by the run identity with mode 0700, its content kept when it exists.
// A path that holds something other than a directory fails Ensure with sandbox.ErrImageUnusable
// before anything is put into the container.
//
// A refusal of the daemon that names a mount's sub-path comes back wrapping
// sandbox.ErrMountNotAllowed, from a probe and the first archive-get before the start as well as
// from the start, and so does its refusal to lay a mount below a level that is no longer a directory.
// A pull the daemon answered with an error wraps sandbox.ErrImageUnusable, one that failed without
// an answer wraps sandbox.ErrRuntimeUnavailable. Every other failure of the daemon wraps
// sandbox.ErrRuntimeUnavailable.
//
// Every error wrapping sandbox.ErrMountNotAllowed comes back inside a *sandbox.MountNotAllowedError
// carrying the declared mount as far as attributeMountRefusal can tell it.
func (r *dockerRuntime) Ensure(ctx context.Context, inst sandbox.Instance) (sandbox.EnsureResult, error) {
	mountpoints := make(map[string]string, len(inst.Mounts))
	res, err := r.ensure(ctx, inst, mountpoints)
	if errors.Is(err, sandbox.ErrMountNotAllowed) {
		err = attributeMountRefusal(inst.Mounts, mountpoints, err)
	}
	return res, err
}

// ensure is Ensure before the refused mount is attributed; checkMountSources fills mountpoints.
func (r *dockerRuntime) ensure(ctx context.Context, inst sandbox.Instance, mountpoints map[string]string) (sandbox.EnsureResult, error) {
	name := containerName(r.deployment, inst.SandboxID)
	res, err := r.calls.ContainerInspect(ctx, inst.SandboxID, name)
	var arch string
	var neverStarted bool
	image := inst.Image
	switch {
	case err == nil && res.Container.State != nil && res.Container.State.Running:
		if arch, err = r.imageArchitecture(ctx, inst.SandboxID, res.Container.Image); err != nil {
			return sandbox.EnsureResult{}, err
		}
		if err = r.placeSupervisorIntoRunningContainer(ctx, name, inst, arch); err != nil {
			return sandbox.EnsureResult{}, err
		}
		return r.ensureResult(inst, res.Container, arch)
	case err == nil:
		image = res.Container.Image
		if arch, err = r.imageArchitecture(ctx, inst.SandboxID, image); err != nil {
			return sandbox.EnsureResult{}, err
		}
		if err = r.checkMountSources(ctx, inst, mountpoints); err != nil {
			return sandbox.EnsureResult{}, err
		}
		neverStarted = neverStartedState(res.Container.State)
		if neverStarted {
			if arch, err = r.replaceStaleContainer(ctx, inst, name, res.Container.Config, arch, mountpoints); err != nil {
				return sandbox.EnsureResult{}, err
			}
		}
	case errdefs.IsNotFound(err):
		if arch, err = r.createContainer(ctx, inst, name, mountpoints); err != nil {
			return sandbox.EnsureResult{}, err
		}
		neverStarted = true
	default:
		return sandbox.EnsureResult{}, err
	}

	if err = r.probeSubPaths(ctx, inst, image); err != nil {
		return sandbox.EnsureResult{}, err
	}
	mounts := r.compareMountTargets
	if neverStarted {
		mounts = r.prepareMountTargets
	}
	if err = r.prepareContainerForStart(ctx, name, inst, arch, mounts); err != nil {
		return sandbox.EnsureResult{}, err
	}
	if err = r.calls.ContainerStart(ctx, inst.SandboxID, name); err != nil {
		return sandbox.EnsureResult{}, err
	}
	res, err = r.calls.ContainerInspect(ctx, inst.SandboxID, name)
	if err != nil {
		return sandbox.EnsureResult{}, err
	}
	return r.ensureResult(inst, res.Container, arch)
}

// neverStartedState reports whether the container's state holds no start time.
func neverStartedState(s *container.State) bool {
	if s == nil || s.StartedAt == "" {
		return true
	}
	started, err := time.Parse(time.RFC3339Nano, s.StartedAt)
	return err == nil && started.IsZero()
}

// createContainer makes the record volume and the container of a sandbox that has none, after the
// checks Ensure describes, and returns the architecture of the image.
func (r *dockerRuntime) createContainer(ctx context.Context, inst sandbox.Instance, name string, mountpoints map[string]string) (string, error) {
	if err := r.checkMountSources(ctx, inst, mountpoints); err != nil {
		return "", err
	}
	image, err := r.ensureImage(ctx, inst)
	if err != nil {
		return "", err
	}
	if image.Os != "linux" {
		return "", fmt.Errorf("%w: the image is not a Linux image", sandbox.ErrImageUnusable)
	}
	digest, err := supervisorDigest(inst, image.Architecture)
	if err != nil {
		return "", err
	}
	spec, err := r.containerSpec(inst, name, digest)
	if err != nil {
		return "", err
	}
	if _, err = r.calls.VolumeCreate(ctx, inst.SandboxID, client.VolumeCreateOptions{
		Name:   recordVolumeName(r.deployment, inst.SandboxID),
		Labels: sandboxLabels(r.deployment, inst.SandboxID),
	}); err != nil {
		return "", err
	}
	if _, err = r.calls.ContainerCreate(ctx, inst.SandboxID, spec); err != nil {
		return "", err
	}
	return image.Architecture, nil
}

// supervisorDigest is the hex SHA-256 of the instance's supervisor program for arch, or
// sandbox.ErrSupervisorUnavailable when it has none.
func supervisorDigest(inst sandbox.Instance, arch string) (string, error) {
	program := inst.Supervisor[arch]
	if len(program) == 0 {
		return "", fmt.Errorf("%w: the instance has no supervisor program for the architecture of the image", sandbox.ErrSupervisorUnavailable)
	}
	sum := sha256.Sum256(program)
	return hex.EncodeToString(sum[:]), nil
}

// replaceStaleContainer removes a never-started container whose main process is not the instance's
// current supervisor for arch, with its anonymous volumes, and makes it again by createContainer,
// keeping the record volume.
// A container whose main process is current is left as it is. It returns the
// architecture of the image the container now has.
func (r *dockerRuntime) replaceStaleContainer(ctx context.Context, inst sandbox.Instance, name string, cfg *container.Config, arch string,
	mountpoints map[string]string,
) (string, error) {
	digest, err := supervisorDigest(inst, arch)
	if err != nil {
		return "", err
	}
	if cfg != nil && slices.Equal(cfg.Entrypoint, []string{sandbox.SupervisorPath(digest), "idle"}) {
		return arch, nil
	}
	if err = r.calls.ContainerRemove(ctx, inst.SandboxID, name, client.ContainerRemoveOptions{RemoveVolumes: true}); err != nil && !errdefs.IsNotFound(err) {
		return "", err
	}
	return r.createContainer(ctx, inst, name, mountpoints)
}

// checkMountSources refuses an instance that mounts a source the configuration does not declare,
// or whose volume is missing or bound to another directory than the configured root. The daemon
// would make an empty volume of a missing name when the container is created, so the volumes are
// looked at first. Nothing is made. Each source's volume mountpoint is put in mountpoints.
func (r *dockerRuntime) checkMountSources(ctx context.Context, inst sandbox.Instance, mountpoints map[string]string) error {
	used := map[string]struct{}{}
	for _, m := range inst.Mounts {
		if _, ok := r.mountRoots[m.Source]; !ok {
			return &sandbox.MountNotAllowedError{
				Source: m.Source, SubPath: m.SubPath, Target: m.Target,
				Err: fmt.Errorf("%w: the mount source %q is not declared", sandbox.ErrMountNotAllowed, m.Source),
			}
		}
		used[m.Source] = struct{}{}
	}
	for _, source := range slices.Sorted(maps.Keys(used)) {
		refused := func(err error) error { return &sandbox.MountNotAllowedError{Source: source, Err: err} }
		volume, err := sourceVolumeName(r.deployment, source)
		if err != nil {
			return refused(fmt.Errorf("%w: %w", sandbox.ErrMountNotAllowed, err))
		}
		res, err := r.calls.VolumeInspect(ctx, inst.SandboxID, volume)
		if errdefs.IsNotFound(err) {
			return refused(fmt.Errorf("%w: the volume of the mount source %q does not exist", sandbox.ErrMountNotAllowed, source))
		}
		if err != nil {
			return err
		}
		if res.Volume.Options[sourceDeviceOption] != r.mountRoots[source] {
			return refused(fmt.Errorf("%w: the volume of the mount source %q is not bound to its configured root", sandbox.ErrMountNotAllowed, source))
		}
		mountpoints[source] = res.Volume.Mountpoint
	}
	return nil
}

// probeSubPaths tries each mount with a sub-path alone, in a container of image with the deployment
// label and no sandbox identity, when the instance has two mounts or more and one has a sub-path; a
// refusal carries its mount, and a probe that cannot be removed adds that failure to the error. It
// must run before the sandbox's container is read: an archive call the daemon refuses partway
// leaves the mounts laid before the refusal active, and no removal releases them.
func (r *dockerRuntime) probeSubPaths(ctx context.Context, inst sandbox.Instance, image string) error {
	if len(inst.Mounts) < 2 || !slices.ContainsFunc(inst.Mounts, func(m sandbox.Mount) bool { return m.SubPath != "" }) {
		return nil
	}
	for _, m := range inst.Mounts {
		if m.SubPath == "" {
			continue
		}
		if err := r.probeSubPath(ctx, inst.SandboxID, image, m); err != nil {
			return err
		}
	}
	return nil
}

// probeSubPath makes, reads and removes the probe container of one mount for probeSubPaths.
func (r *dockerRuntime) probeSubPath(ctx context.Context, sandboxID, image string, m sandbox.Mount) error {
	volume, err := sourceVolumeName(r.deployment, m.Source)
	if err != nil {
		return &sandbox.MountNotAllowedError{Source: m.Source, SubPath: m.SubPath, Target: m.Target, Err: fmt.Errorf("%w: %w", sandbox.ErrMountNotAllowed, err)}
	}
	created, err := r.calls.ContainerCreate(ctx, sandboxID, client.ContainerCreateOptions{
		Config: &container.Config{Image: image, Entrypoint: []string{"probe"}, Labels: deploymentLabels(r.deployment)},
		HostConfig: &container.HostConfig{NetworkMode: "none", Mounts: []mount.Mount{{
			Type: mount.TypeVolume, Source: volume, Target: m.Target, ReadOnly: true,
			VolumeOptions: &mount.VolumeOptions{NoCopy: true, Subpath: m.SubPath},
		}}},
	})
	if err != nil {
		return err
	}
	_, _, err = r.prestartFirstHeader(ctx, sandboxID, created.ID, "/")
	if err = mountLocationRefusal([]sandbox.Mount{m}, err); errors.Is(err, sandbox.ErrMountNotAllowed) {
		err = &sandbox.MountNotAllowedError{Source: m.Source, SubPath: m.SubPath, Target: m.Target, Err: err}
	}
	removeErr := r.calls.ContainerRemove(ctx, sandboxID, created.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	if removeErr != nil && !errdefs.IsNotFound(removeErr) {
		return errors.Join(err, fmt.Errorf("removing the probe container %s: %w", created.ID, removeErr))
	}
	return err
}

// attributeMountRefusal returns err, which wraps sandbox.ErrMountNotAllowed, inside a
// *sandbox.MountNotAllowedError that carries the declared mount it is about, as far as that can be
// told. A refusal that carries a Target alone gets the Source and SubPath of the mount with that
// Target; the declaration checks keep targets distinct. The daemon's "cannot access path <p>"
// names the mountpoint of the source's volume joined with the sub-path, which mountpoints holds
// from checkMountSources: the one mount whose path that is gets all three fields, several mounts of
// one source and sub-path get Source and SubPath alone. Any other refusal carries no mount.
func attributeMountRefusal(mounts []sandbox.Mount, mountpoints map[string]string, err error) error {
	if refused, ok := errors.AsType[*sandbox.MountNotAllowedError](err); ok {
		for _, m := range mounts {
			if refused.Source == "" && refused.Target != "" && m.Target == refused.Target {
				refused.Source, refused.SubPath = m.Source, m.SubPath
			}
		}
		return err
	}
	refused := &sandbox.MountNotAllowedError{Err: err}
	text := err.Error()
	var named []sandbox.Mount
	for _, m := range mounts {
		mountpoint, ok := mountpoints[m.Source]
		if ok && m.SubPath != "" && strings.Contains(text, subPathMissingText+path.Join(mountpoint, m.SubPath)+": ") {
			named = append(named, m)
		}
	}
	switch {
	case len(named) == 1:
		refused.Source, refused.SubPath, refused.Target = named[0].Source, named[0].SubPath, named[0].Target
	case len(named) > 1:
		refused.Source, refused.SubPath = named[0].Source, named[0].SubPath
	}
	return refused
}

// ensureImage makes the image available by the pull policy and returns what the daemon holds of
// it: "missing" pulls only an image that is not there, "always" pulls before every creation.
func (r *dockerRuntime) ensureImage(ctx context.Context, inst sandbox.Instance) (client.ImageInspectResult, error) {
	if r.cfg.Pull != pullAlways {
		res, err := r.calls.ImageInspect(ctx, inst.SandboxID, inst.Image)
		if err == nil {
			return res, nil
		}
		if !errdefs.IsNotFound(err) {
			return client.ImageInspectResult{}, err
		}
	}
	if err := r.pullImage(ctx, inst); err != nil {
		return client.ImageInspectResult{}, err
	}
	return r.calls.ImageInspect(ctx, inst.SandboxID, inst.Image)
}

// pullImage pulls the image with the credential of the registry the reference names, if the
// configuration holds one. A pull the daemon answered with an error is told from one that failed
// without an answer: the first wraps sandbox.ErrImageUnusable, the second keeps
// sandbox.ErrRuntimeUnavailable.
func (r *dockerRuntime) pullImage(ctx context.Context, inst sandbox.Instance) error {
	opts := client.ImagePullOptions{}
	host := registryHost(inst.Image)
	if cred, ok := r.cfg.Registries[host]; ok {
		auth, err := json.Marshal(map[string]string{"username": cred.Username, "password": cred.Password, "serveraddress": host})
		if err != nil {
			return err
		}
		opts.RegistryAuth = base64.URLEncoding.EncodeToString(auth)
	}
	err := r.calls.PullImage(ctx, inst.SandboxID, inst.Image, opts)
	if err == nil {
		return nil
	}
	if _, answered := causeOf(err); answered {
		return fmt.Errorf("%w: pulling the image: %w", sandbox.ErrImageUnusable, withoutUnavailable(err))
	}
	return err
}

// withoutUnavailable is err without the sandbox.ErrRuntimeUnavailable that calls wrapped it in,
// so the caller wraps it in another sentinel and the two stay apart.
func withoutUnavailable(err error) error {
	multi, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return err
	}
	var rest []error
	for _, e := range multi.Unwrap() {
		if !errors.Is(e, sandbox.ErrRuntimeUnavailable) {
			rest = append(rest, e)
		}
	}
	if len(rest) == 0 {
		return errors.New("the daemon refused")
	}
	return errors.Join(rest...)
}

// registryHost is the registry host of an image reference: the part before the first "/" when it
// looks like a host, otherwise Docker Hub.
func registryHost(ref string) string {
	first, _, found := strings.Cut(ref, "/")
	if found && (strings.ContainsAny(first, ".:") || first == "localhost") {
		return first
	}
	return defaultRegistryHost
}

// imageArchitecture is the architecture of a Linux image in the GOARCH spelling.
func (r *dockerRuntime) imageArchitecture(ctx context.Context, sandboxID, image string) (string, error) {
	res, err := r.calls.ImageInspect(ctx, sandboxID, image)
	if err != nil {
		return "", err
	}
	if res.Os != "linux" {
		return "", fmt.Errorf("%w: the image is not a Linux image", sandbox.ErrImageUnusable)
	}
	return res.Architecture, nil
}

// containerSpec is the creation request of a sandbox's container with its fixed configuration:
// the supervisor's idle command as main process under the daemon's init, the run identity as
// uid:gid, no capability, no new privileges, no log, and only the declared mounts and the record
// volume. The image's working directory is left as it is.
func (r *dockerRuntime) containerSpec(inst sandbox.Instance, name, digest string) (client.ContainerCreateOptions, error) {
	init := true
	exposed := network.PortSet{}
	bindings := network.PortMap{}
	hostIP, err := netip.ParseAddr(r.cfg.PublishAddress)
	if err != nil {
		return client.ContainerCreateOptions{}, invalidConfig(publishAddressItem, "is not an IP address")
	}
	for _, p := range inst.Ports {
		port, ok := network.PortFrom(p.Port, network.IPProtocol(portProtocol(p.Protocol)))
		if !ok {
			return client.ContainerCreateOptions{}, fmt.Errorf("%w: port %d has no protocol", sandbox.ErrInvalidRequest, p.Port)
		}
		exposed[port] = struct{}{}
		bindings[port] = []network.PortBinding{{HostIP: hostIP}}
	}

	mounts := make([]mount.Mount, 0, len(inst.Mounts)+1)
	for _, m := range inst.Mounts {
		volume, err := sourceVolumeName(r.deployment, m.Source)
		if err != nil {
			return client.ContainerCreateOptions{}, &sandbox.MountNotAllowedError{
				Source: m.Source, SubPath: m.SubPath, Target: m.Target,
				Err: fmt.Errorf("%w: %w", sandbox.ErrMountNotAllowed, err),
			}
		}
		mounts = append(mounts, mount.Mount{
			Type:          mount.TypeVolume,
			Source:        volume,
			Target:        m.Target,
			ReadOnly:      m.ReadOnly,
			VolumeOptions: &mount.VolumeOptions{NoCopy: true, Subpath: m.SubPath},
		})
	}
	mounts = append(mounts, mount.Mount{
		Type:   mount.TypeVolume,
		Source: recordVolumeName(r.deployment, inst.SandboxID),
		Target: sandbox.RecordDir,
	})

	env := make([]string, 0, len(inst.Env))
	for _, k := range slices.Sorted(maps.Keys(inst.Env)) {
		env = append(env, k+"="+inst.Env[k])
	}

	netName := r.cfg.Network
	if inst.Isolated {
		netName = r.cfg.IsolatedNetwork
	}
	host := &container.HostConfig{
		Init:         &init,
		CapDrop:      []string{"ALL"},
		SecurityOpt:  []string{"no-new-privileges"},
		Privileged:   false,
		LogConfig:    container.LogConfig{Type: "none"},
		NetworkMode:  container.NetworkMode(netName),
		Mounts:       mounts,
		PortBindings: bindings,
	}
	host.Memory = inst.Limits.MemoryBytes
	host.NanoCPUs = inst.Limits.CPUMillis * 1_000_000
	if inst.Limits.PIDs > 0 {
		host.PidsLimit = &inst.Limits.PIDs
	}
	if r.cfg.DiskLimit && inst.Limits.DiskBytes > 0 {
		host.StorageOpt = map[string]string{"size": strconv.FormatInt(inst.Limits.DiskBytes, 10)}
	}
	return client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			User:         strconv.FormatUint(uint64(inst.User.UID), 10) + ":" + strconv.FormatUint(uint64(inst.User.GID), 10),
			Image:        inst.Image,
			Env:          env,
			ExposedPorts: exposed,
			Entrypoint:   []string{sandbox.SupervisorPath(digest), "idle"},
			Labels:       sandboxLabels(r.deployment, inst.SandboxID),
		},
		HostConfig: host,
	}, nil
}

func portProtocol(p sandbox.Protocol) sandbox.Protocol {
	if p == "" {
		return sandbox.TCP
	}
	return p
}

// ensureResult is what Ensure returns for an inspected, running container whose image has
// architecture arch.
func (r *dockerRuntime) ensureResult(inst sandbox.Instance, info container.InspectResponse, arch string) (sandbox.EnsureResult, error) {
	ports, err := r.publishedPorts(inst, info)
	if err != nil {
		return sandbox.EnsureResult{}, err
	}
	return sandbox.EnsureResult{Ports: ports, Arch: arch}, nil
}

// publishedPorts reads the instance's ports off an inspected container, where the daemon has put
// the host side it allocated for the current start.
func (r *dockerRuntime) publishedPorts(inst sandbox.Instance, info container.InspectResponse) ([]sandbox.PublishedPort, error) {
	if len(inst.Ports) == 0 {
		return nil, nil
	}
	var bound network.PortMap
	if info.NetworkSettings != nil {
		bound = info.NetworkSettings.Ports
	}
	out := make([]sandbox.PublishedPort, 0, len(inst.Ports))
	for _, p := range inst.Ports {
		proto := portProtocol(p.Protocol)
		key, _ := network.PortFrom(p.Port, network.IPProtocol(proto))
		pp, ok := firstBinding(bound[key])
		if !ok {
			return nil, fmt.Errorf("%w: port %d/%s has no host port bound", sandbox.ErrRuntimeUnavailable, p.Port, proto)
		}
		host := r.cfg.PublishAddress
		if pp.ip.IsValid() {
			host = pp.ip.String()
		}
		out = append(out, sandbox.PublishedPort{Port: p.Port, Protocol: proto, Host: host, HostPort: pp.port})
	}
	return out, nil
}

type hostBinding struct {
	ip   netip.Addr
	port uint16
}

func firstBinding(bs []network.PortBinding) (hostBinding, bool) {
	for _, b := range bs {
		port, err := strconv.ParseUint(b.HostPort, 10, 16)
		if err == nil && port != 0 {
			return hostBinding{ip: b.HostIP, port: uint16(port)}, true
		}
	}
	return hostBinding{}, false
}
