//go:build integration

package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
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

// prestartLiveSandbox is a container of the host daemon that was created the way the backend
// creates one, with a record volume, and has not been started.
type prestartLiveSandbox struct {
	rt   *dockerRuntime
	cli  *client.Client
	name string
	arch string
	inst sandbox.Instance
	ctx  context.Context
}

func newPrestartLiveSandbox(t *testing.T) *prestartLiveSandbox {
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
	user := sandbox.User{UID: uint32(os.Getuid()), GID: uint32(os.Getgid())}
	arch := dockertest.Arch(t)

	pullCtx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Minute))
	defer cancel()
	if err := rt.calls.PullImage(pullCtx, id, dockertest.Image, client.ImagePullOptions{}); err != nil {
		t.Fatalf("pulling the image: %v", err)
	}
	ctx, cancelAll := context.WithTimeout(t.Context(), coretest.Scale(3*time.Minute))
	t.Cleanup(cancelAll)

	name := containerName(deployment, id)
	recordVolume := recordVolumeName(deployment, id)
	if _, err := rt.calls.VolumeCreate(ctx, id, client.VolumeCreateOptions{Name: recordVolume, Labels: sandboxLabels(deployment, id)}); err != nil {
		t.Fatalf("creating the record volume: %v", err)
	}
	if _, err := rt.calls.ContainerCreate(ctx, id, client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image:  dockertest.Image,
			User:   strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid()),
			Cmd:    []string{"sleep", "300"},
			Labels: sandboxLabels(deployment, id),
		},
		HostConfig: &container.HostConfig{
			NetworkMode: container.NetworkMode("none"),
			Mounts:      []mount.Mount{{Type: mount.TypeVolume, Source: recordVolume, Target: sandbox.RecordDir}},
		},
	}); err != nil {
		t.Fatalf("creating the container: %v", err)
	}
	return &prestartLiveSandbox{
		rt: rt, cli: cli, name: name, arch: arch, ctx: ctx,
		inst: sandbox.Instance{
			SandboxID:  id,
			User:       user,
			Generation: 3,
			Supervisor: map[string][]byte{arch: dockertest.BuildLinux(t, "./testdata/idle", arch)},
		},
	}
}

// entry is the first header and the content of what the container holds at path.
func (s *prestartLiveSandbox) entry(t *testing.T, path string) (*tar.Header, string) {
	t.Helper()
	res, err := s.rt.calls.ArchiveGet(s.ctx, s.inst.SandboxID, s.name, path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	defer func() { _ = res.Content.Close() }()
	reader := tar.NewReader(res.Content)
	h, err := reader.Next()
	if err != nil {
		t.Fatalf("reading the header of %s: %v", path, err)
	}
	var body bytes.Buffer
	if h.Typeflag == tar.TypeReg {
		if _, err := io.Copy(&body, reader); err != nil {
			t.Fatalf("reading the content of %s: %v", path, err)
		}
	}
	return h, body.String()
}

func (s *prestartLiveSandbox) expectFile(t *testing.T, path string, mode int64, body string) {
	t.Helper()
	h, got := s.entry(t, path)
	if h.Typeflag != tar.TypeReg || h.Uid != 0 || h.Gid != 0 || h.Mode&0o777 != mode {
		t.Errorf("%s is type %c, %d:%d, mode %o; want a regular file, 0:0, mode %o", path, h.Typeflag, h.Uid, h.Gid, h.Mode&0o777, mode)
	}
	if got != body {
		t.Errorf("%s holds %d bytes of other content than expected (%d bytes)", path, len(got), len(body))
	}
}

// TestPreStartOnANeverStartedContainer checks against the host daemon that preparing a
// never-started container puts in a root-owned supervisor, its generation and a record volume root
// owned by the run identity, that a repeat rewrites the generation, and that it then starts.
func TestPreStartOnANeverStartedContainer(t *testing.T) {
	t.Parallel()
	s := newPrestartLiveSandbox(t)
	program := s.inst.Supervisor[s.arch]

	if err := s.rt.prepareContainerForStart(s.ctx, s.name, s.inst, s.arch, nil); err != nil {
		t.Fatalf("preparing the container: %v", err)
	}
	s.expectFile(t, sandbox.SupervisorPath(prestartDigest(program)), 0o555, string(program))
	s.expectFile(t, sandbox.GenerationPath, 0o444, "3")
	record, _ := s.entry(t, sandbox.RecordDir)
	if record.Typeflag != tar.TypeDir || record.Uid != os.Getuid() || record.Gid != os.Getgid() {
		t.Errorf("the record volume's root is type %c, %d:%d; want a directory of %d:%d",
			record.Typeflag, record.Uid, record.Gid, os.Getuid(), os.Getgid())
	}
	for _, dir := range []string{sandbox.SupervisorDir, sandbox.SupervisorDir + "/" + prestartDigest(program)} {
		h, _ := s.entry(t, dir)
		if h.Typeflag != tar.TypeDir || h.Uid != 0 || h.Gid != 0 || h.Mode&0o022 != 0 {
			t.Errorf("%s is type %c, %d:%d, mode %o", dir, h.Typeflag, h.Uid, h.Gid, h.Mode&0o777)
		}
	}

	// A second start passes the inspection of what the first one put, and rewrites the generation.
	s.inst.Generation = 11
	if err := s.rt.prepareContainerForStart(s.ctx, s.name, s.inst, s.arch, nil); err != nil {
		t.Fatalf("preparing the container again: %v", err)
	}
	s.expectFile(t, sandbox.GenerationPath, 0o444, "11")
	s.expectFile(t, sandbox.SupervisorPath(prestartDigest(program)), 0o555, string(program))

	if err := s.rt.calls.ContainerStart(s.ctx, s.inst.SandboxID, s.name); err != nil {
		t.Fatalf("starting the prepared container: %v", err)
	}
}

// TestSupervisorPlacedIntoARunningContainer checks against the host daemon that a newer supervisor
// can be placed into a running container next to the earlier one without changing its generation.
func TestSupervisorPlacedIntoARunningContainer(t *testing.T) {
	t.Parallel()
	s := newPrestartLiveSandbox(t)
	first := s.inst.Supervisor[s.arch]
	if err := s.rt.prepareContainerForStart(s.ctx, s.name, s.inst, s.arch, nil); err != nil {
		t.Fatalf("preparing the container: %v", err)
	}
	if err := s.rt.calls.ContainerStart(s.ctx, s.inst.SandboxID, s.name); err != nil {
		t.Fatalf("starting the container: %v", err)
	}

	second := append(bytes.Clone(first), []byte("a newer supervisor")...)
	s.inst.Supervisor = map[string][]byte{s.arch: second}
	s.inst.Generation = 99
	if err := s.rt.placeSupervisorIntoRunningContainer(s.ctx, s.name, s.inst, s.arch); err != nil {
		t.Fatalf("placing a supervisor into the running container: %v", err)
	}
	s.expectFile(t, sandbox.SupervisorPath(prestartDigest(second)), 0o555, string(second))
	s.expectFile(t, sandbox.SupervisorPath(prestartDigest(first)), 0o555, string(first))
	s.expectFile(t, sandbox.GenerationPath, 0o444, "3")
}

// entry is the first header and the content of what the sandbox's container holds at path.
func (b *ensureBed) entry(t *testing.T, id, path string) (*tar.Header, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	res, err := b.rt.calls.ArchiveGet(ctx, id, containerName(b.rt.deployment, id), path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	defer func() { _ = res.Content.Close() }()
	reader := tar.NewReader(res.Content)
	h, err := reader.Next()
	if err != nil {
		t.Fatalf("reading the header of %s: %v", path, err)
	}
	var body bytes.Buffer
	if h.Typeflag == tar.TypeReg {
		if _, err := io.Copy(&body, reader); err != nil {
			t.Fatalf("reading the content of %s: %v", path, err)
		}
	}
	return h, body.String()
}

func (b *ensureBed) expectFile(t *testing.T, id, path string, mode int64, body string) {
	t.Helper()
	h, got := b.entry(t, id, path)
	if h.Typeflag != tar.TypeReg || h.Uid != 0 || h.Gid != 0 || h.Mode&0o777 != mode {
		t.Errorf("%s is type %c, %d:%d, mode %o; want a regular file, 0:0, mode %o", path, h.Typeflag, h.Uid, h.Gid, h.Mode&0o777, mode)
	}
	if got != body {
		t.Errorf("%s holds %d bytes of other content than expected (%d bytes)", path, len(got), len(body))
	}
}

// stamp is the inode and the status change time to the nanosecond of the file at path in the
// sandbox. A file the daemon replaced has another inode or another time, whatever its content.
func (b *ensureBed) stamp(t *testing.T, id, path string) string {
	t.Helper()
	out, code := b.run(t, id, "/bin/stat", "-c", "%i %z", path)
	if code != 0 || strings.TrimSpace(out) == "" {
		t.Fatalf("stat %s exited %d: %q", path, code, out)
	}
	return out
}

// TestCallPathInRunningContainer checks against the host daemon that Ensure puts the call program
// in when it makes a sandbox, leaves it untouched when it is current, and replaces it in a running
// container whose instance carries a newer supervisor, next to the earlier supervisor and without
// changing the generation.
func TestCallPathInRunningContainer(t *testing.T) {
	t.Parallel()
	b := newEnsureBed(t, nil)
	inst := b.instance()
	id := inst.SandboxID
	first := b.program

	b.mustEnsure(t, inst)
	b.expectFile(t, id, sandbox.CallPath, 0o755, string(first))
	before := b.stamp(t, id, sandbox.CallPath)

	b.mustEnsure(t, inst)
	if after := b.stamp(t, id, sandbox.CallPath); after != before {
		t.Errorf("a current call program was replaced: %q before, %q after", before, after)
	}

	second := append(bytes.Clone(first), []byte("a newer supervisor")...)
	inst.Supervisor = map[string][]byte{b.arch: second}
	inst.Generation = 99
	b.mustEnsure(t, inst)
	b.expectFile(t, id, sandbox.CallPath, 0o755, string(second))
	if after := b.stamp(t, id, sandbox.CallPath); after == before {
		t.Errorf("a call program of other content was not replaced: %q", after)
	}
	b.expectFile(t, id, sandbox.SupervisorPath(prestartDigest(second)), 0o555, string(second))
	b.expectFile(t, id, sandbox.SupervisorPath(prestartDigest(first)), 0o555, string(first))
	if out, _ := b.run(t, id, "/bin/cat", sandbox.GenerationPath); out != "1" {
		t.Errorf("the generation reads %q after placing into the running container, want 1", out)
	}
}

// TestCallPathExecutableByUser checks against the host daemon that the run identity, with every
// capability dropped and no-new-privileges, can execute the call program, sees the program name the
// caller wrote as its argv[0] whose last element is call, and can neither rewrite, delete, rename
// nor change the mode of it, nor add a file next to it.
func TestCallPathExecutableByUser(t *testing.T) {
	t.Parallel()
	b := newEnsureBed(t, nil)
	inst := b.instance()
	id := inst.SandboxID
	b.mustEnsure(t, inst)
	uid := strconv.Itoa(int(inst.User.UID))

	// Started with the argument idle the stand-in waits, so the process can be looked at while it
	// runs; its command line holds argv[0] as the caller wrote it. The script polls every 0.05 seconds
	// and gives up after the number of polls in its second argument.
	polls := strconv.Itoa(int(coretest.Scale(20*time.Second) / (50 * time.Millisecond)))
	const watch = `export PATH=` + sandbox.SupervisorDir + `:$PATH
"$1" idle &
pid=$!
n=0
until [ "$(tr '\0' ' ' < /proc/$pid/cmdline)" = "$1 idle " ]; do
	n=$((n+1))
	if [ $n -gt "$2" ]; then echo "cmdline: $(tr '\0' ' ' < /proc/$pid/cmdline)"; kill $pid; exit 3; fi
	sleep 0.05
done
echo "argv: $(tr '\0' ' ' < /proc/$pid/cmdline)"
grep -E '^(Uid|Gid|CapInh|CapPrm|CapEff|CapBnd|CapAmb|NoNewPrivs):' /proc/$pid/status
kill $pid
wait $pid
exit 0`
	for name, invoked := range map[string]string{"by its path": sandbox.CallPath, "through PATH": "call", "by a relative path": "../.speed-sandbox/call"} {
		t.Run(name, func(t *testing.T) {
			out, code := b.run(t, id, "/bin/sh", "-c", "cd /bin && "+watch, "sh", invoked, polls)
			if code != 0 {
				t.Fatalf("the call program of the run identity exited %d: %s", code, out)
			}
			for _, want := range []string{
				"argv: " + invoked + " idle \n",
				"Uid:\t" + uid + "\t" + uid + "\t" + uid + "\t" + uid + "\n",
				"CapInh:\t0000000000000000\n", "CapPrm:\t0000000000000000\n", "CapEff:\t0000000000000000\n",
				"CapBnd:\t0000000000000000\n", "CapAmb:\t0000000000000000\n", "NoNewPrivs:\t1\n",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("the output lacks %q:\n%s", want, out)
				}
			}
		})
	}

	for name, argv := range map[string][]string{
		"truncating it":            {"/bin/sh", "-c", ": > " + sandbox.CallPath},
		"appending to it":          {"/bin/sh", "-c", "echo x >> " + sandbox.CallPath},
		"deleting it":              {"/bin/rm", sandbox.CallPath},
		"renaming it":              {"/bin/mv", sandbox.CallPath, sandbox.CallPath + ".moved"},
		"changing its mode":        {"/bin/chmod", "0777", sandbox.CallPath},
		"adding a file next to it": {"/bin/touch", sandbox.SupervisorDir + "/other"},
	} {
		if _, code := b.run(t, id, argv...); code == 0 {
			t.Errorf("%s succeeded for the run identity", name)
		}
	}
	b.expectFile(t, id, sandbox.CallPath, 0o755, string(b.program))
}
