//go:build integration

package docker

import (
	"context"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/dockertest"
)

// lifecycleHost is a runtime over the host's daemon for one deployment of a test.
type lifecycleHost struct {
	cli        *client.Client
	runtime    *dockerRuntime
	deployment string
}

func newLifecycleHost(t *testing.T) *lifecycleHost {
	t.Helper()
	cli := dockertest.Client(t) // fails the test, naming DOCKER_HOST, when the daemon cannot be reached
	deployment := dockertest.Deployment(t)
	logger, _ := newLogCapture()
	return &lifecycleHost{cli: cli, runtime: newDockerRuntime(cli, deployment, logger), deployment: deployment}
}

// another is a second deployment of the same test, on the same daemon.
func (h *lifecycleHost) another(t *testing.T) *lifecycleHost {
	t.Helper()
	deployment := dockertest.Deployment(t)
	logger, _ := newLogCapture()
	return &lifecycleHost{cli: h.cli, runtime: newDockerRuntime(h.cli, deployment, logger), deployment: deployment}
}

func (h *lifecycleHost) ensureImage(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Minute))
	defer cancel()
	if _, err := h.cli.ImageInspect(ctx, dockertest.Image); err == nil {
		return
	}
	pull, err := h.cli.ImagePull(ctx, dockertest.Image, client.ImagePullOptions{})
	if err != nil {
		t.Fatalf("pulling the test image: %v", err)
	}
	defer func() { _ = pull.Close() }()
	if err := pull.Wait(ctx); err != nil {
		t.Fatalf("pulling the test image: %v", err)
	}
}

// recordVolume creates the record volume of a new sandbox identity, labelled as the backend does.
func (h *lifecycleHost) recordVolume(t *testing.T, id string) {
	t.Helper()
	if _, err := h.cli.VolumeCreate(t.Context(), client.VolumeCreateOptions{
		Name:   recordVolumeName(h.deployment, id),
		Labels: sandboxLabels(h.deployment, id),
	}); err != nil {
		t.Fatalf("creating the record volume: %v", err)
	}
}

// start creates a sandbox's record volume and its container, named and labelled as the backend
// does, and starts it on the default network with the test image's sleep as the main process.
// It returns the sandbox identity.
func (h *lifecycleHost) start(t *testing.T) string {
	t.Helper()
	h.ensureImage(t)
	id := uuid.Must(uuid.NewV7()).String()
	h.recordVolume(t, id)
	init := true
	ctx := t.Context()
	if _, err := h.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: containerName(h.deployment, id),
		Config: &container.Config{
			Image:  dockertest.Image,
			Cmd:    []string{"sleep", "299"},
			Labels: sandboxLabels(h.deployment, id),
		},
		HostConfig: &container.HostConfig{
			Init:   &init,
			Mounts: []mount.Mount{{Type: mount.TypeVolume, Source: recordVolumeName(h.deployment, id), Target: sandbox.RecordDir}},
		},
	}); err != nil {
		t.Fatalf("creating the container: %v", err)
	}
	if _, err := h.cli.ContainerStart(ctx, containerName(h.deployment, id), client.ContainerStartOptions{}); err != nil {
		t.Fatalf("starting the container: %v", err)
	}
	return id
}

func (h *lifecycleHost) running(t *testing.T, id string) bool {
	t.Helper()
	res, err := h.cli.ContainerInspect(t.Context(), containerName(h.deployment, id), client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspecting the container: %v", err)
	}
	return res.Container.State != nil && res.Container.State.Running
}

func (h *lifecycleHost) containerExists(t *testing.T, id string) bool {
	t.Helper()
	_, err := h.cli.ContainerInspect(t.Context(), containerName(h.deployment, id), client.ContainerInspectOptions{})
	if err != nil && !errdefs.IsNotFound(err) {
		t.Fatalf("inspecting the container: %v", err)
	}
	return err == nil
}

func (h *lifecycleHost) volumeExists(t *testing.T, id string) bool {
	t.Helper()
	_, err := h.cli.VolumeInspect(t.Context(), recordVolumeName(h.deployment, id), client.VolumeInspectOptions{})
	if err != nil && !errdefs.IsNotFound(err) {
		t.Fatalf("inspecting the volume: %v", err)
	}
	return err == nil
}

// TestReleaseKeepsTheRecordVolume checks against the host daemon that Release stops the container
// and keeps it and its record volume, and that releasing a stopped or missing container succeeds.
func TestReleaseKeepsTheRecordVolume(t *testing.T) {
	t.Parallel()
	h := newLifecycleHost(t)
	id := h.start(t)
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()

	if err := h.runtime.Release(ctx, id); err != nil {
		t.Fatal(err)
	}
	if !h.containerExists(t, id) || h.running(t, id) {
		t.Error("after Release the container should exist and be stopped")
	}
	if !h.volumeExists(t, id) {
		t.Error("Release removed the record volume")
	}
	if err := h.runtime.Release(ctx, id); err != nil {
		t.Errorf("releasing a stopped container: %v", err)
	}
	if err := h.runtime.Release(ctx, uuid.Must(uuid.NewV7()).String()); err != nil {
		t.Errorf("releasing a container that does not exist: %v", err)
	}
}

// TestRemoveIsIdempotent checks against the host daemon that Remove deletes the container and the
// record volume, and that removing again or removing a sandbox with only a record volume succeeds.
func TestRemoveIsIdempotent(t *testing.T) {
	t.Parallel()
	h := newLifecycleHost(t)
	id := h.start(t)
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()

	if err := h.runtime.Remove(ctx, id); err != nil {
		t.Fatal(err)
	}
	if h.containerExists(t, id) {
		t.Error("Remove left the container")
	}
	if h.volumeExists(t, id) {
		t.Error("Remove left the record volume")
	}
	if err := h.runtime.Remove(ctx, id); err != nil {
		t.Errorf("removing again: %v", err)
	}

	only := uuid.Must(uuid.NewV7()).String()
	h.recordVolume(t, only)
	if err := h.runtime.Remove(ctx, only); err != nil {
		t.Errorf("removing a sandbox of which only the record volume is left: %v", err)
	}
	if h.volumeExists(t, only) {
		t.Error("Remove left the record volume of a sandbox without a container")
	}
}

// TestObserveSeesOnlyThisDeployment checks against the host daemon that Observe lists the running,
// stopped and volume-only sandboxes of its own deployment and nothing of another deployment or of a
// mount source volume.
func TestObserveSeesOnlyThisDeployment(t *testing.T) {
	t.Parallel()
	h := newLifecycleHost(t)
	other := h.another(t)
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()

	up := h.start(t)
	stopped := h.start(t)
	if err := h.runtime.Release(ctx, stopped); err != nil {
		t.Fatal(err)
	}
	volumeOnly := uuid.Must(uuid.NewV7()).String()
	h.recordVolume(t, volumeOnly)
	if _, err := h.cli.VolumeCreate(ctx, client.VolumeCreateOptions{
		Name:   "speed-" + h.deployment + "-src-team",
		Labels: deploymentLabels(h.deployment),
	}); err != nil {
		t.Fatal(err)
	}
	foreign := other.start(t)

	got, err := h.runtime.Observe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{up: true, stopped: false, volumeOnly: false}
	if len(got) != len(want) {
		t.Fatalf("Observe listed %+v, want %d sandboxes", got, len(want))
	}
	for _, o := range got {
		running, ok := want[o.SandboxID]
		if !ok || o.Running != running {
			t.Errorf("Observe listed %+v, want exactly %v", o, want)
		}
	}
	theirs, err := other.runtime.Observe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(theirs) != 1 || theirs[0].SandboxID != foreign || !theirs[0].Running {
		t.Errorf("the other deployment's Observe listed %+v", theirs)
	}
}
