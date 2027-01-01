//go:build integration

package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/internal/dockertest"
	"github.com/vislake/speed/pkg/sandbox"
)

// mountsBed is a container that has never been started, built straight on the host daemon with one
// volume per target, and the runtime that prepares and checks it.
type mountsBed struct {
	rt   *dockerRuntime
	cli  *client.Client
	inst sandbox.Instance
	name string
}

// mountsIdentity is the identity the test's sandbox runs as: the test process's own, except that a
// process running as root takes 1000:1000, so that "owned by the identity" tells from the default.
func mountsIdentity() sandbox.User {
	uid, gid := uint32(os.Getuid()), uint32(os.Getgid())
	if uid == 0 {
		uid, gid = 1000, 1000
	}
	return sandbox.User{UID: uid, GID: gid}
}

func newMountsBed(t *testing.T, targets ...string) *mountsBed {
	t.Helper()
	dockertest.Client(t) // fails the test, naming DOCKER_HOST, when the daemon cannot be reached
	deployment := dockertest.Deployment(t)
	cli, err := client.New(client.FromEnv, client.WithHTTPResponseHook(recordStatus))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	logger, _ := newLogCapture()
	rt := newDockerRuntime(cli, deployment, logger)

	id := uuid.Must(uuid.NewV7()).String()
	user := mountsIdentity()
	inst := sandbox.Instance{SandboxID: id, Image: dockertest.Image, User: user}
	var mounts []mount.Mount
	for i, target := range targets {
		vol := containerName(deployment, id) + "-v" + strconv.Itoa(i)
		if _, err := cli.VolumeCreate(t.Context(), client.VolumeCreateOptions{Name: vol, Labels: deploymentLabels(deployment)}); err != nil {
			t.Fatalf("creating a volume: %v", err)
		}
		mounts = append(mounts, mount.Mount{
			Type: mount.TypeVolume, Source: vol, Target: target,
			VolumeOptions: &mount.VolumeOptions{NoCopy: true, Labels: deploymentLabels(deployment)},
		})
		inst.Mounts = append(inst.Mounts, sandbox.Mount{Source: "src", Target: target})
	}

	pullCtx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Minute))
	defer cancel()
	if err := rt.calls.PullImage(pullCtx, id, dockertest.Image, client.ImagePullOptions{}); err != nil {
		t.Fatalf("pulling the image: %v", err)
	}
	name := containerName(deployment, id)
	if _, err := rt.calls.ContainerCreate(pullCtx, id, client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image:  dockertest.Image,
			Cmd:    []string{"sleep", "300"},
			User:   strconv.FormatUint(uint64(user.UID), 10) + ":" + strconv.FormatUint(uint64(user.GID), 10),
			Labels: sandboxLabels(deployment, id),
		},
		HostConfig: &container.HostConfig{NetworkMode: "none", Mounts: mounts},
	}); err != nil {
		t.Fatalf("creating the container: %v", err)
	}
	return &mountsBed{rt: rt, cli: cli, inst: inst, name: name}
}

// header is the first tar header of an archive-get of p: the type, owner and link text of the
// entry itself, whatever it holds.
func (b *mountsBed) header(t *testing.T, p string) *tar.Header {
	t.Helper()
	got, err := b.rt.calls.ArchiveGet(t.Context(), b.inst.SandboxID, b.name, p)
	if err != nil {
		t.Fatalf("reading %s: %v", p, err)
	}
	defer func() { _ = got.Content.Close() }()
	h, err := tar.NewReader(got.Content).Next()
	if err != nil {
		t.Fatalf("reading the first entry of %s: %v", p, err)
	}
	return h
}

func (b *mountsBed) wantOwner(t *testing.T, p string, want sandbox.User) {
	t.Helper()
	h := b.header(t, p)
	if uint32(h.Uid) != want.UID || uint32(h.Gid) != want.GID {
		t.Errorf("%s is owned by %d:%d, want %d:%d", p, h.Uid, h.Gid, want.UID, want.GID)
	}
}

// TestTargetsThroughImageSymlinks checks against the host daemon that preparing mount targets
// resolves them through the image's links and new parents, writes a root-owned read-only record, is
// repeatable and refuses the root and the record directory.
func TestTargetsThroughImageSymlinks(t *testing.T) {
	t.Parallel()
	// busybox has lib64 -> lib; the second target has parents the image does not
	b := newMountsBed(t, "/lib64/mnt-link-target", "/mnt-new/up/target")
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()
	if err := b.rt.prepareMountTargets(ctx, b.inst); err != nil {
		t.Fatalf("preparing the targets: %v", err)
	}

	record, err := b.rt.readMountTargetRecord(ctx, b.inst.SandboxID, b.name)
	if err != nil {
		t.Fatal(err)
	}
	if got := record["/lib64/mnt-link-target"]; got.Resolved != "/lib/mnt-link-target" {
		t.Errorf("the target through lib64 resolved to %q, want /lib/mnt-link-target", got.Resolved)
	}
	if got := record["/mnt-new/up/target"]; got.Resolved != "/mnt-new/up/target" {
		t.Errorf("the target with new parents resolved to %q", got.Resolved)
	}
	h := b.header(t, sandbox.SupervisorDir+"/mount-targets")
	if h.Uid != 0 || h.Gid != 0 || h.Mode&0o777 != 0o444 {
		t.Errorf("the record is %d:%d %o, want 0:0 0444", h.Uid, h.Gid, h.Mode&0o777)
	}

	// running the steps again changes nothing
	if err := b.rt.prepareMountTargets(ctx, b.inst); err != nil {
		t.Fatalf("preparing the targets a second time: %v", err)
	}

	for _, target := range []string{"/", sandbox.RecordDir + "/x"} {
		inst := b.inst
		inst.Mounts = []sandbox.Mount{{Source: "src", Target: target}}
		if err := b.rt.prepareMountTargets(ctx, inst); !errors.Is(err, sandbox.ErrMountNotAllowed) {
			t.Errorf("target %s: the error is %v, want ErrMountNotAllowed", target, err)
		}
	}
}

// TestNewParentsOwnedByTheIdentity checks against the host daemon that the parent directories made
// for a mount target belong to the run identity, while the target itself and levels inside another
// mount are left alone.
func TestNewParentsOwnedByTheIdentity(t *testing.T) {
	t.Parallel()
	b := newMountsBed(t, "/mnt-owner/a/b/target", "/mnt-owner/a/b/target/inner/deep")
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()
	if err := b.rt.prepareMountTargets(ctx, b.inst); err != nil {
		t.Fatalf("preparing the targets: %v", err)
	}
	user := b.inst.User
	for _, p := range []string{"/mnt-owner", "/mnt-owner/a", "/mnt-owner/a/b"} {
		b.wantOwner(t, p, user)
	}
	// the target itself is the mount source's root, and what lies inside another mount is left alone
	if h := b.header(t, "/mnt-owner/a/b/target"); uint32(h.Uid) == user.UID && user.UID != 0 {
		t.Errorf("the target itself was handed to the identity")
	}
	if h := b.header(t, "/mnt-owner/a/b/target/inner"); uint32(h.Uid) == user.UID && user.UID != 0 {
		t.Errorf("a level inside another mount was handed to the identity")
	}
}

// TestASwappedParentIsRefusedBeforeRestart checks against the host daemon that a parent of a mount
// target swapped for a link by the run identity is refused with ErrMountNotAllowed naming that
// level before the container restarts.
func TestASwappedParentIsRefusedBeforeRestart(t *testing.T) {
	t.Parallel()
	b := newMountsBed(t, "/mnt-swap/mid/data")
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(3*time.Minute))
	defer cancel()
	if err := b.rt.prepareMountTargets(ctx, b.inst); err != nil {
		t.Fatalf("preparing the targets: %v", err)
	}
	if _, err := b.cli.ContainerStart(ctx, b.name, client.ContainerStartOptions{}); err != nil {
		t.Fatalf("starting the container: %v", err)
	}
	var out strings.Builder
	res, err := b.rt.calls.Exec(ctx, b.inst.SandboxID, b.name, sandbox.ExecRequest{
		Argv:   []string{"/bin/sh", "-c", "mv /mnt-swap/mid /mnt-swap/mid.old && ln -s /tmp /mnt-swap/mid"},
		Stdout: &out, Stderr: &out,
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("swapping the parent as the identity gave %+v, %v, %q", res, err, out.String())
	}
	timeout := 1
	if _, stopErr := b.cli.ContainerStop(ctx, b.name, client.ContainerStopOptions{Timeout: &timeout}); stopErr != nil {
		t.Fatalf("stopping the container: %v", stopErr)
	}

	err = b.rt.compareMountTargets(ctx, b.inst)
	if !errors.Is(err, sandbox.ErrMountNotAllowed) {
		t.Fatalf("the check of the swapped parent gave %v, want ErrMountNotAllowed", err)
	}
	if !strings.Contains(err.Error(), `"/mnt-swap/mid"`) {
		t.Errorf("the error %q does not name the swapped level", err)
	}
}

// stopped stops the sandbox's container so that the next Ensure restarts it.
func (b *ensureBed) stopped(t *testing.T, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	timeout := 1
	if _, err := b.cli.ContainerStop(ctx, containerName(b.cfg.Deployment, id), client.ContainerStopOptions{Timeout: &timeout}); err != nil {
		t.Fatalf("stopping the container: %v", err)
	}
}

// TestAParentSwappedForAFileIsRefusedBeforeRestart checks against the host daemon that Ensure
// refuses to restart a container whose mount target has a parent swapped for a file, with
// ErrMountNotAllowed naming the target and carrying the mount declared for it.
func TestAParentSwappedForAFileIsRefusedBeforeRestart(t *testing.T) {
	t.Parallel()
	b := newEnsureBed(t, nil)
	inst := b.instance(sandbox.Mount{Source: "repo", Target: "/mnt-swap/mid/data"})
	b.mustEnsure(t, inst)
	if out, code := b.run(t, inst.SandboxID, "/bin/sh", "-c", "mv /mnt-swap/mid /mnt-swap/mid.old && touch /mnt-swap/mid"); code != 0 {
		t.Fatalf("swapping the parent as the identity exited %d: %q", code, out)
	}
	b.stopped(t, inst.SandboxID)

	_, err := b.ensure(t, inst)
	if !errors.Is(err, sandbox.ErrMountNotAllowed) {
		t.Fatalf("Ensure after the parent became a file gave %v, want ErrMountNotAllowed", err)
	}
	if !strings.Contains(err.Error(), `"/mnt-swap/mid/data"`) {
		t.Errorf("the error %q does not name the mount target", err)
	}
	if got, ok := refusedMount(err); !ok || got != inst.Mounts[0] {
		t.Errorf("the refusal carries %+v (%v), want %+v", got, ok, inst.Mounts[0])
	}
}

// TestAMissingLevelIsRecreatedByTheDaemonOnRestart checks against the host daemon that a level of
// the mount path that was moved away is accepted on restart, because the daemon recreates it as a
// root-owned directory and lays the mount.
func TestAMissingLevelIsRecreatedByTheDaemonOnRestart(t *testing.T) {
	t.Parallel()
	b := newEnsureBed(t, nil)
	inst := b.instance(sandbox.Mount{Source: "repo", Target: "/mnt-swap/mid/data"})
	b.mustEnsure(t, inst)
	if out, code := b.run(t, inst.SandboxID, "/bin/sh", "-c", "mv /mnt-swap/mid /mnt-swap/mid.old"); code != 0 {
		t.Fatalf("moving the parent away as the identity exited %d: %q", code, out)
	}
	b.stopped(t, inst.SandboxID)

	b.mustEnsure(t, inst)
	out, code := b.run(t, inst.SandboxID, "/bin/sh", "-c", "stat -c '%u:%g %a %F' /mnt-swap/mid; grep -c ' /mnt-swap/mid/data ' /proc/self/mountinfo")
	if code != 0 {
		t.Fatalf("inspecting the recreated level exited %d: %q", code, out)
	}
	if want := "0:0 755 directory\n1\n"; out != want {
		t.Errorf("the recreated level and the mount are %q, want %q", out, want)
	}
}

// TestATargetResolvingIntoTheScratchDirIsMountNotAllowed checks against the host daemon that a
// mount target that reaches the scratch directory through a symbolic link of the image, as the
// link itself or with a level below it, is refused with ErrMountNotAllowed naming the directory.
func TestATargetResolvingIntoTheScratchDirIsMountNotAllowed(t *testing.T) {
	t.Parallel()
	b := newMountsBed(t)
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()

	var link bytes.Buffer
	tw := tar.NewWriter(&link)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "mnt-to-scratch", Linkname: sandbox.ScratchDir, Mode: 0o777}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.rt.calls.ArchivePut(ctx, b.inst.SandboxID, b.name, client.CopyToContainerOptions{DestinationPath: "/", Content: &link}); err != nil {
		t.Fatalf("putting a link to the scratch directory into the image: %v", err)
	}

	for _, target := range []string{"/mnt-to-scratch", "/mnt-to-scratch/work"} {
		inst := b.inst
		inst.Mounts = []sandbox.Mount{{Source: "src", Target: target}}
		err := b.rt.prepareMountTargets(ctx, inst)
		if !errors.Is(err, sandbox.ErrMountNotAllowed) || !strings.Contains(err.Error(), sandbox.ScratchDir) {
			t.Errorf("target %s: the error is %v, want ErrMountNotAllowed naming %s", target, err, sandbox.ScratchDir)
		}
	}
}
