//go:build integration

package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/google/uuid"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/internal/dockertest"
	"github.com/vislake/speed/pkg/sandbox"
)

// ensureBed is a backend opened against the host's daemon through the module's own Open, with a
// deployment, networks and a mount source root that belong to one test. Its supervisor program is
// the idle stand-in.
type ensureBed struct {
	cli     *client.Client
	rt      *dockerRuntime
	cfg     *moduleConfig
	root    string
	arch    string
	program []byte
}

func newEnsureBed(t *testing.T, edit func(*moduleConfig)) *ensureBed {
	t.Helper()
	cli := dockertest.Client(t) // fails the test, naming DOCKER_HOST, when the daemon cannot be reached
	deployment := dockertest.Deployment(t)
	root := t.TempDir()
	cfg := integrationConfig(t, deployment, root)
	if edit != nil {
		edit(cfg)
	}
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	opened, err := openBackend(ctx, cfg, nil)
	if err != nil {
		t.Fatalf("opening the backend (DOCKER_HOST=%q): %v", os.Getenv("DOCKER_HOST"), err)
	}
	rt := opened.(*dockerRuntime)
	t.Cleanup(func() { _ = rt.calls.d.(*client.Client).Close() })
	arch := dockertest.Arch(t)
	return &ensureBed{
		cli: cli, rt: rt, cfg: cfg, root: root, arch: arch,
		program: dockertest.BuildLinux(t, "./testdata/idle", arch),
	}
}

func (b *ensureBed) instance(mounts ...sandbox.Mount) sandbox.Instance {
	return sandbox.Instance{
		SandboxID:  uuid.Must(uuid.NewV7()).String(),
		Image:      dockertest.Image,
		User:       mountsIdentity(),
		Mounts:     mounts,
		Generation: 1,
		Supervisor: map[string][]byte{b.arch: b.program},
	}
}

func (b *ensureBed) ensure(t *testing.T, inst sandbox.Instance) ([]sandbox.PublishedPort, error) {
	t.Helper()
	res, err := b.ensureResult(t, inst)
	return res.Ports, err
}

func (b *ensureBed) ensureResult(t *testing.T, inst sandbox.Instance) (sandbox.EnsureResult, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Minute))
	defer cancel()
	return b.rt.Ensure(ctx, inst)
}

func (b *ensureBed) mustEnsure(t *testing.T, inst sandbox.Instance) []sandbox.PublishedPort {
	t.Helper()
	return b.mustEnsureResult(t, inst).Ports
}

func (b *ensureBed) mustEnsureResult(t *testing.T, inst sandbox.Instance) sandbox.EnsureResult {
	t.Helper()
	res, err := b.ensureResult(t, inst)
	if err != nil {
		t.Fatalf("Ensure (DOCKER_HOST=%q): %v", os.Getenv("DOCKER_HOST"), err)
	}
	return res
}

// run executes argv in the sandbox and returns what it wrote to standard output and its exit code.
func (b *ensureBed) run(t *testing.T, id string, argv ...string) (string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()
	var out bytes.Buffer
	code, err := b.rt.Exec(ctx, id, sandbox.ExecRequest{Argv: argv, Stdout: &out})
	if err != nil {
		t.Fatalf("exec in %s: %v", id, err)
	}
	return out.String(), code
}

// background starts argv in the sandbox without waiting for it; the cleanup kills processes named
// name while the sandbox still exists and waits for the exec to return.
func (b *ensureBed) background(t *testing.T, id, name string, argv ...string) {
	t.Helper()
	var wg sync.WaitGroup
	wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), coretest.Scale(2*time.Minute))
		defer cancel()
		_, _ = b.rt.Exec(ctx, id, sandbox.ExecRequest{Argv: argv})
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), coretest.Scale(time.Minute))
		defer cancel()
		if seen, err := b.rt.Observe(ctx); err == nil && slices.ContainsFunc(seen, func(o sandbox.Observed) bool { return o.SandboxID == id }) {
			_, _ = b.rt.Exec(ctx, id, sandbox.ExecRequest{Argv: []string{"/bin/sh", "-c", "killall " + name}})
		}
		wg.Wait()
	})
}

// listening reports whether the sandbox has a socket in the listening state on the TCP port, as
// /proc/net/tcp and tcp6 show it.
func (b *ensureBed) listening(t *testing.T, id string, port int) bool {
	t.Helper()
	_, code := b.run(t, id, "/bin/sh", "-c", fmt.Sprintf("grep -qi ':%04X [0-9A-F:]* 0A ' /proc/net/tcp /proc/net/tcp6", port))
	return code == 0
}

func (b *ensureBed) waitListening(t *testing.T, id string, port int) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(time.Minute))
	for !b.listening(t, id, port) {
		if time.Now().After(deadline) {
			t.Fatalf("nothing listens on port %d in %s", port, id)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func writeHostFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// readPong connects to the published port, retrying until the listener answers, and returns what
// it sent.
func readPong(t *testing.T, p sandbox.PublishedPort) string {
	t.Helper()
	addr := net.JoinHostPort(p.Host, strconv.Itoa(int(p.HostPort)))
	deadline := time.Now().Add(coretest.Scale(time.Minute))
	for {
		conn, err := net.DialTimeout("tcp", addr, coretest.Scale(5*time.Second))
		if err == nil {
			defer func() { _ = conn.Close() }()
			_ = conn.SetReadDeadline(time.Now().Add(coretest.Scale(10 * time.Second)))
			got, readErr := io.ReadAll(conn)
			if readErr == nil && len(got) > 0 {
				return string(got)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no answer through the published port %s: %v", addr, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestEnsureLifecycleAgainstTheHostDaemon checks against the host daemon that a sandbox created by
// Ensure runs as the declared identity with its mount, published port and generation, and that
// Release and a second Ensure keep its record volume and mount while Remove deletes it.
func TestEnsureLifecycleAgainstTheHostDaemon(t *testing.T) {
	t.Parallel()
	b := newEnsureBed(t, nil)
	writeHostFile(t, filepath.Join(b.root, "hello.txt"), "from the host\n")
	inst := b.instance(sandbox.Mount{Source: "repo", Target: "/repo"})
	inst.Ports = []sandbox.Port{{Port: 8080}}

	firstResult := b.mustEnsureResult(t, inst)
	if firstResult.Arch != dockertest.Arch(t) {
		t.Errorf("Ensure on a new sandbox returned Arch %q, want %q", firstResult.Arch, dockertest.Arch(t))
	}
	first := firstResult.Ports
	if len(first) != 1 || first[0].Port != 8080 || first[0].Protocol != sandbox.TCP || first[0].HostPort == 0 || first[0].Host != "127.0.0.1" {
		t.Fatalf("published ports = %+v", first)
	}
	id := inst.SandboxID

	if out, code := b.run(t, id, "/bin/id", "-u"); code != 0 || strings.TrimSpace(out) != strconv.Itoa(int(inst.User.UID)) {
		t.Errorf("the run identity is %q (exit %d), want %d", out, code, inst.User.UID)
	}
	if out, _ := b.run(t, id, "/bin/cat", "/proc/1/cmdline"); !strings.Contains(out, "init") || strings.HasPrefix(out, sandbox.SupervisorDir) {
		t.Errorf("PID 1 is %q, want the daemon's init and not the main process", out)
	}
	if out, _ := b.run(t, id, "/bin/cat", "/proc/1/cmdline"); !strings.Contains(out, sandbox.SupervisorPath(prestartDigest(b.program))+"\x00idle") {
		t.Errorf("the main process is not the supervisor's idle command: %q", out)
	}
	if out, code := b.run(t, id, "/bin/cat", "/repo/hello.txt"); code != 0 || out != "from the host\n" {
		t.Errorf("the mount holds %q (exit %d)", out, code)
	}
	writeHostFile(t, filepath.Join(b.root, "hello.txt"), "changed on the host\n")
	if out, _ := b.run(t, id, "/bin/cat", "/repo/hello.txt"); out != "changed on the host\n" {
		t.Errorf("a change on the host reads %q in the sandbox", out)
	}
	if out, _ := b.run(t, id, "/bin/cat", sandbox.GenerationPath); out != "1" {
		t.Errorf("the generation reads %q", out)
	}

	b.background(t, id, "nc", "/bin/sh", "-c", "echo pong | nc -l -p 8080")
	b.waitListening(t, id, 8080)
	if got := readPong(t, first[0]); got != "pong\n" {
		t.Errorf("the published port answered %q", got)
	}

	if _, code := b.run(t, id, "/bin/sh", "-c", "echo kept > "+sandbox.RecordDir+"/note"); code != 0 {
		t.Fatalf("writing to the record volume exited %d", code)
	}

	ctx := t.Context()
	if err := b.rt.Release(ctx, id); err != nil {
		t.Fatal(err)
	}
	if seen := b.observed(t); len(seen) != 1 || seen[0].SandboxID != id || seen[0].Running {
		t.Fatalf("after Release Observe = %+v", seen)
	}

	inst.Generation = 2
	secondResult := b.mustEnsureResult(t, inst)
	second := secondResult.Ports
	if len(second) != 1 || second[0].HostPort == 0 {
		t.Fatalf("published ports after the restart = %+v", second)
	}
	if out, _ := b.run(t, id, "/bin/cat", sandbox.GenerationPath); out != "2" {
		t.Errorf("the generation after the restart reads %q", out)
	}
	if out, _ := b.run(t, id, "/bin/cat", sandbox.RecordDir+"/note"); out != "kept\n" {
		t.Errorf("the record volume holds %q after the restart", out)
	}
	if out, _ := b.run(t, id, "/bin/cat", "/repo/hello.txt"); out != "changed on the host\n" {
		t.Errorf("the mount holds %q after the restart", out)
	}
	if seen := b.observed(t); len(seen) != 1 || !seen[0].Running {
		t.Errorf("after the second Ensure Observe = %+v", seen)
	}
	if secondResult.Arch != dockertest.Arch(t) {
		t.Errorf("Ensure after the restart returned Arch %q, want %q", secondResult.Arch, dockertest.Arch(t))
	}
	if running := b.mustEnsureResult(t, inst); running.Arch != dockertest.Arch(t) || !slices.Equal(running.Ports, second) {
		t.Errorf("Ensure on the running sandbox = %+v, want Arch %q and ports %+v", running, dockertest.Arch(t), second)
	}

	if err := b.rt.Remove(ctx, id); err != nil {
		t.Fatal(err)
	}
	if seen := b.observed(t); len(seen) != 0 {
		t.Errorf("after Remove Observe = %+v", seen)
	}
}

func (b *ensureBed) observed(t *testing.T) []sandbox.Observed {
	t.Helper()
	seen, err := b.rt.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return seen
}

// TestPublishedPortIsReassignedAfterRestart checks that a restart publishes the port on a new host
// port and that the port Ensure returns is the one the daemon reports.
func TestPublishedPortIsReassignedAfterRestart(t *testing.T) {
	t.Parallel()
	b := newEnsureBed(t, nil)
	inst := b.instance()
	inst.Ports = []sandbox.Port{{Port: 8080}}

	first := b.mustEnsure(t, inst)
	if err := b.rt.Release(t.Context(), inst.SandboxID); err != nil {
		t.Fatal(err)
	}
	res, err := b.cli.ContainerInspect(t.Context(), containerName(b.cfg.Deployment, inst.SandboxID), client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if bound := res.Container.NetworkSettings.Ports; len(bound) != 0 {
		t.Fatalf("a stopped container still reports ports %v", bound)
	}
	second := b.mustEnsure(t, inst)
	if first[0].HostPort == second[0].HostPort {
		t.Errorf("the host port is %d after the restart as before it", second[0].HostPort)
	}
	res, err = b.cli.ContainerInspect(t.Context(), containerName(b.cfg.Deployment, inst.SandboxID), client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Container.NetworkSettings.Ports; len(got) != 1 {
		t.Fatalf("the daemon reports %v", got)
	}
	for _, bindings := range res.Container.NetworkSettings.Ports {
		if len(bindings) == 0 || bindings[0].HostPort != strconv.Itoa(int(second[0].HostPort)) {
			t.Errorf("Ensure returned %d, the daemon reports %+v", second[0].HostPort, bindings)
		}
	}
}

// subPathBed is a bed whose mount source root holds what the sub-path cases point at.
func subPathBed(t *testing.T) *ensureBed {
	t.Helper()
	b := newEnsureBed(t, nil)
	writeHostFile(t, filepath.Join(b.root, "inside", "f.txt"), "inside content\n")
	for name, target := range map[string]string{
		"rel-in":  "inside",
		"rel-out": "../..",
		"abs-in":  filepath.Join(b.root, "inside"),
	} {
		if err := os.Symlink(target, filepath.Join(b.root, name)); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

// TestSubPathEscapeIsMountNotAllowed checks that a sub-path leaving the mount source root through a
// link is refused with ErrMountNotAllowed carrying no mount, since the daemon's answer names no
// path, and that the refused sandbox does not run.
func TestSubPathEscapeIsMountNotAllowed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, subPath string }{
		{"a relative link out of the root", "rel-out"},
		{"an absolute link to a place inside the root", "abs-in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := subPathBed(t)
			inst := b.instance(sandbox.Mount{Source: "repo", SubPath: tc.subPath, Target: "/work"})
			_, err := b.ensure(t, inst)
			if !errors.Is(err, sandbox.ErrMountNotAllowed) {
				t.Fatalf("Ensure = %v, want ErrMountNotAllowed", err)
			}
			if errors.Is(err, sandbox.ErrRuntimeUnavailable) {
				t.Errorf("the refusal also wraps ErrRuntimeUnavailable: %v", err)
			}
			if got, ok := refusedMount(err); !ok || got != (sandbox.Mount{}) {
				t.Errorf("the refusal carries %+v (%v), want no mount: %v", got, ok, err)
			}
			if seen := b.observed(t); len(seen) == 1 && seen[0].Running {
				t.Errorf("the refused sandbox runs")
			}
		})
	}
}

// TestMissingSubPathIsMountNotAllowed checks that a sub-path that does not exist is refused with
// ErrMountNotAllowed carrying the declared mount whose path the daemon names, out of two mounts of
// the same source, and is not created on the host. Both sub-paths are missing: the daemon lays the
// mounts in no fixed order and does not release one it laid before refusing the next, which would
// leave the source volume with an active mount.
func TestMissingSubPathIsMountNotAllowed(t *testing.T) {
	t.Parallel()
	b := subPathBed(t)
	mounts := []sandbox.Mount{
		{Source: "repo", SubPath: "no/such/dir", Target: "/work"},
		{Source: "repo", SubPath: "gone", Target: "/other"},
	}
	_, err := b.ensure(t, b.instance(mounts...))
	if !errors.Is(err, sandbox.ErrMountNotAllowed) {
		t.Fatalf("Ensure = %v, want ErrMountNotAllowed", err)
	}
	refused, ok := errors.AsType[*sandbox.MountNotAllowedError](err)
	if !ok {
		t.Fatalf("Ensure = %v, want a *MountNotAllowedError", err)
	}
	volume, inspectErr := b.cli.VolumeInspect(t.Context(), "speed-"+b.cfg.Deployment+"-src-repo", client.VolumeInspectOptions{})
	if inspectErr != nil {
		t.Fatalf("inspecting the volume of the mount source: %v", inspectErr)
	}
	got := sandbox.Mount{Source: refused.Source, SubPath: refused.SubPath, Target: refused.Target}
	named := subPathMissingText + filepath.Join(volume.Volume.Mountpoint, got.SubPath) + ": "
	if !slices.Contains(mounts, got) || !strings.Contains(err.Error(), named) {
		t.Errorf("the refusal carries %+v, want the declared mount whose path the daemon names: %v", got, err)
	}
	for _, m := range mounts {
		if _, statErr := os.Stat(filepath.Join(b.root, strings.Split(m.SubPath, "/")[0])); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("the missing sub-path %s was made on the host: %v", m.SubPath, statErr)
		}
	}
}

// TestMountRefusalLeavesTheSourceVolumeRemovable checks that when Ensure refuses one of six mounts of
// the same source because its sub-path is missing while the five others' exist, removing the
// sandbox as the manager does after a failed create leaves neither its container nor its record
// volume, and the source volume can then be removed. The daemon lays a container's mounts in no
// fixed order, so the five mounts that exist make it likely that one is laid before the refused one.
func TestMountRefusalLeavesTheSourceVolumeRemovable(t *testing.T) {
	t.Parallel()
	b := subPathBed(t)
	source, err := sourceVolumeName(b.cfg.Deployment, "repo")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the source volume is %s", source)
	var mounts []sandbox.Mount
	for i := range 5 {
		mounts = append(mounts, sandbox.Mount{Source: "repo", SubPath: "inside", Target: "/work" + strconv.Itoa(i)})
	}
	inst := b.instance(append(mounts, sandbox.Mount{Source: "repo", SubPath: "gone", Target: "/other"})...)
	_, err = b.ensure(t, inst)
	t.Logf("Ensure = %v", err)
	if !errors.Is(err, sandbox.ErrMountNotAllowed) {
		t.Fatalf("Ensure = %v, want ErrMountNotAllowed", err)
	}
	if err := b.rt.Remove(t.Context(), inst.SandboxID); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := b.cli.ContainerInspect(t.Context(), containerName(b.cfg.Deployment, inst.SandboxID), client.ContainerInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Errorf("the container exists after Remove: %v", err)
	}
	if _, err := b.cli.VolumeInspect(t.Context(), recordVolumeName(b.cfg.Deployment, inst.SandboxID), client.VolumeInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Errorf("the record volume exists after Remove: %v", err)
	}
	if _, err := b.cli.VolumeRemove(t.Context(), source, client.VolumeRemoveOptions{}); err != nil {
		t.Errorf("removing the source volume %s: %v", source, err)
	}
}

// TestSubPathThroughARelativeLinkInsideTheRootMounts checks that a sub-path reached through a
// relative link that stays inside the root mounts, and that a read-only mount refuses writes.
func TestSubPathThroughARelativeLinkInsideTheRootMounts(t *testing.T) {
	t.Parallel()
	b := subPathBed(t)
	inst := b.instance(sandbox.Mount{Source: "repo", SubPath: "rel-in", Target: "/work", ReadOnly: true})
	b.mustEnsure(t, inst)
	if out, code := b.run(t, inst.SandboxID, "/bin/cat", "/work/f.txt"); code != 0 || out != "inside content\n" {
		t.Errorf("the sub-path holds %q (exit %d)", out, code)
	}
	if _, code := b.run(t, inst.SandboxID, "/bin/sh", "-c", "echo x > /work/new"); code == 0 {
		t.Errorf("a read-only mount accepted a write")
	}
}

// TestMissingMountSourceVolumeIsMountNotAllowed checks that a mount source whose volume has been
// removed is refused with ErrMountNotAllowed carrying the source alone, without recreating the
// volume or creating a container.
func TestMissingMountSourceVolumeIsMountNotAllowed(t *testing.T) {
	t.Parallel()
	b := newEnsureBed(t, nil)
	volume := "speed-" + b.cfg.Deployment + "-src-repo"
	if _, err := b.cli.VolumeRemove(t.Context(), volume, client.VolumeRemoveOptions{}); err != nil {
		t.Fatalf("removing the volume of the mount source: %v", err)
	}
	inst := b.instance(sandbox.Mount{Source: "repo", Target: "/work"})
	_, err := b.ensure(t, inst)
	if !errors.Is(err, sandbox.ErrMountNotAllowed) {
		t.Fatalf("Ensure = %v, want ErrMountNotAllowed", err)
	}
	if got, ok := refusedMount(err); !ok || got != (sandbox.Mount{Source: "repo"}) {
		t.Errorf("the refusal carries %+v (%v), want the source alone", got, ok)
	}
	if _, err := b.cli.VolumeInspect(t.Context(), volume, client.VolumeInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Errorf("the volume of the mount source exists after the refusal: %v", err)
	}
	if _, err := b.cli.ContainerInspect(t.Context(), containerName(b.cfg.Deployment, inst.SandboxID), client.ContainerInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Errorf("a container was made after the refusal: %v", err)
	}
}

// TestIsolatedSandboxesCannotReachEachOther checks that sandboxes on the shared network reach each
// other, isolated ones do not, and an isolated sandbox still reaches the host.
func TestIsolatedSandboxesCannotReachEachOther(t *testing.T) {
	t.Parallel()
	b := newEnsureBed(t, func(c *moduleConfig) { c.Isolation = true })
	const port = 9000

	// reachable starts a listener in one sandbox and says whether the other connects to it.
	reachable := func(t *testing.T, isolated bool) bool {
		t.Helper()
		a, c := b.instance(), b.instance()
		a.Isolated, c.Isolated = isolated, isolated
		b.mustEnsure(t, a)
		b.mustEnsure(t, c)
		b.background(t, a.SandboxID, "nc", "/bin/sh", "-c", fmt.Sprintf("nc -l -p %d", port))
		b.waitListening(t, a.SandboxID, port)
		netName := b.cfg.Network
		if isolated {
			netName = b.cfg.IsolatedNetwork
		}
		res, err := b.cli.ContainerInspect(t.Context(), containerName(b.cfg.Deployment, a.SandboxID), client.ContainerInspectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		ep := res.Container.NetworkSettings.Networks[netName]
		if ep == nil || !ep.IPAddress.IsValid() {
			t.Fatalf("the container is not on network %s: %+v", netName, res.Container.NetworkSettings.Networks)
		}
		_, code := b.run(t, c.SandboxID, "/bin/nc", "-w", ncWait(), "-z", ep.IPAddress.String(), strconv.Itoa(port))
		return code == 0
	}

	t.Run("sandboxes that are not isolated reach each other", func(t *testing.T) {
		if !reachable(t, false) {
			t.Errorf("the control pair on %s cannot reach each other", b.cfg.Network)
		}
	})
	t.Run("isolated sandboxes do not", func(t *testing.T) {
		if reachable(t, true) {
			t.Errorf("isolated sandboxes reach each other")
		}
	})
	t.Run("an isolated sandbox still reaches out", func(t *testing.T) {
		// The target is a listener of the test process, reached at the gateway of the isolated
		// network on a port the kernel chose.
		iso, err := b.cli.NetworkInspect(t.Context(), b.cfg.IsolatedNetwork, client.NetworkInspectOptions{})
		if err != nil || len(iso.Network.IPAM.Config) == 0 {
			t.Fatalf("reading the isolated network: %v, %+v", err, iso.Network.IPAM)
		}
		gateway := iso.Network.IPAM.Config[0].Gateway.String()
		listener, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatalf("listening on a port of the host: %v", err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		hostPort := listener.Addr().(*net.TCPAddr).Port
		go func() {
			for {
				conn, acceptErr := listener.Accept()
				if acceptErr != nil {
					return
				}
				_, _ = conn.Write([]byte("pong\n"))
				_ = conn.Close()
			}
		}()
		inst := b.instance()
		inst.Isolated = true
		b.mustEnsure(t, inst)
		deadline := time.Now().Add(coretest.Scale(time.Minute))
		for {
			out, code := b.run(t, inst.SandboxID, "/bin/nc", "-w", ncWait(), gateway, strconv.Itoa(hostPort))
			if code == 0 && strings.Contains(out, "pong") {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("an isolated sandbox does not reach %s:%d (exit %d, %q)", gateway, hostPort, code, out)
			}
			time.Sleep(200 * time.Millisecond)
		}
	})
}

// ncWait is the value of nc's -w option: the scaled wait, in whole seconds.
func ncWait() string {
	return strconv.Itoa(int(math.Ceil(coretest.Scale(3 * time.Second).Seconds())))
}
