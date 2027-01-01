//go:build integration

package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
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

// run executes argv in the container as its user and returns what it wrote to standard output and
// standard error, and its exit code.
func (s *prestartLiveSandbox) run(t *testing.T, argv ...string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	code, err := s.rt.Exec(s.ctx, s.inst.SandboxID, sandbox.ExecRequest{Argv: argv, Stdout: &out, Stderr: &out})
	if err != nil {
		t.Fatalf("exec %v: %v", argv, err)
	}
	return out.String(), code
}

// scratchState is what stat reports for sandbox.ScratchDir in the sandbox: owner, group, mode and
// type.
func (b *ensureBed) scratchState(t *testing.T, id string) string {
	t.Helper()
	out, code := b.run(t, id, "/bin/stat", "-c", "%u:%g %a %F", sandbox.ScratchDir)
	if code != 0 {
		t.Fatalf("stat %s exited %d: %q", sandbox.ScratchDir, code, out)
	}
	return strings.TrimSpace(out)
}

func scratchStateOf(user sandbox.User) string {
	return strconv.FormatUint(uint64(user.UID), 10) + ":" + strconv.FormatUint(uint64(user.GID), 10) + " 700 directory"
}

// TestScratchDirPlacedBeforeTheFirstStart checks against the host daemon that preparing a
// never-started container makes the scratch directory a mode 0700 directory of the run identity,
// and that once the container runs the identity can create a file there, run a program it copied
// there and run a program that listens on a unix socket there.
func TestScratchDirPlacedBeforeTheFirstStart(t *testing.T) {
	t.Parallel()
	s := newPrestartLiveSandbox(t)
	if err := s.rt.prepareContainerForStart(s.ctx, s.name, s.inst, s.arch, nil); err != nil {
		t.Fatalf("preparing the container: %v", err)
	}
	h, _ := s.entry(t, sandbox.ScratchDir)
	if h.Typeflag != tar.TypeDir || h.Uid != os.Getuid() || h.Gid != os.Getgid() || h.Mode&0o777 != 0o700 {
		t.Errorf("%s is type %c, %d:%d, mode %o; want a directory of %d:%d with mode 700",
			sandbox.ScratchDir, h.Typeflag, h.Uid, h.Gid, h.Mode&0o777, os.Getuid(), os.Getgid())
	}
	if err := s.rt.calls.ContainerStart(s.ctx, s.inst.SandboxID, s.name); err != nil {
		t.Fatalf("starting the prepared container: %v", err)
	}

	program, err := prestartArchive(prestartEntry{
		name: "scratchsock", mode: 0o755, uid: int64(os.Getuid()), gid: int64(os.Getgid()),
		body: dockertest.BuildLinux(t, "./testdata/scratchsock", s.arch),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.rt.calls.ArchivePut(s.ctx, s.inst.SandboxID, s.name, client.CopyToContainerOptions{DestinationPath: sandbox.ScratchDir, Content: program}); err != nil {
		t.Fatalf("putting a program into the scratch directory: %v", err)
	}
	for name, step := range map[string]struct {
		script string
		want   string
	}{
		"creating a file":            {"echo made > " + sandbox.ScratchDir + "/made && cat " + sandbox.ScratchDir + "/made", "made\n"},
		"running a program it made":  {"cp /bin/echo " + sandbox.ScratchDir + "/echo && chmod 755 " + sandbox.ScratchDir + "/echo && " + sandbox.ScratchDir + "/echo ran", "ran\n"},
		"listening on a unix socket": {sandbox.ScratchDir + "/scratchsock " + sandbox.ScratchDir + "/sock", "echo ping\n"},
	} {
		if out, code := s.run(t, "/bin/sh", "-c", step.script); code != 0 || out != step.want {
			t.Errorf("%s: exit %d, output %q, want 0 and %q", name, code, out, step.want)
		}
	}
}

// TestScratchDirRepairedOnRestart checks against the host daemon that a scratch directory whose
// owner and mode were changed is set right by the next start, with its content kept.
func TestScratchDirRepairedOnRestart(t *testing.T) {
	t.Parallel()
	b := newEnsureBed(t, nil)
	inst := b.instance()
	id := inst.SandboxID
	want := scratchStateOf(inst.User)
	b.mustEnsure(t, inst)
	if got := b.scratchState(t, id); got != want {
		t.Fatalf("the scratch directory is %q after the first Ensure, want %q", got, want)
	}
	if out, code := b.run(t, id, "/bin/sh", "-c", "echo kept > "+sandbox.ScratchDir+"/kept"); code != 0 {
		t.Fatalf("writing into the scratch directory exited %d: %q", code, out)
	}

	damage, err := prestartArchive(prestartEntry{name: path.Base(sandbox.ScratchDir), dir: true, mode: 0o777})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(time.Minute))
	defer cancel()
	if err := b.rt.calls.ArchivePut(ctx, id, containerName(b.rt.deployment, id), client.CopyToContainerOptions{DestinationPath: "/", Content: damage}); err != nil {
		t.Fatalf("changing the owner and mode of the scratch directory: %v", err)
	}
	if got := b.scratchState(t, id); got != "0:0 777 directory" {
		t.Fatalf("the scratch directory is %q after the change, want 0:0 777 directory", got)
	}

	b.stopped(t, id)
	b.mustEnsure(t, inst)
	if got := b.scratchState(t, id); got != want {
		t.Errorf("the scratch directory is %q after the restart, want %q", got, want)
	}
	if out, _ := b.run(t, id, "/bin/cat", sandbox.ScratchDir+"/kept"); out != "kept\n" {
		t.Errorf("the file in the scratch directory reads %q after the repair, want it kept", out)
	}
}

// TestScratchDirOfAnotherTypeIsImageUnusable checks against the host daemon that a scratch
// directory path that holds a regular file or a symbolic link makes the preparation fail with
// ErrImageUnusable naming it before anything is put into the container, where the daemon's own
// refusal of the put carries no mark of the type.
func TestScratchDirOfAnotherTypeIsImageUnusable(t *testing.T) {
	t.Parallel()
	for name, hdr := range map[string]tar.Header{
		"a regular file":  {Typeflag: tar.TypeReg, Name: path.Base(sandbox.ScratchDir), Mode: 0o644},
		"a symbolic link": {Typeflag: tar.TypeSymlink, Name: path.Base(sandbox.ScratchDir), Linkname: "/etc", Mode: 0o777},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newPrestartLiveSandbox(t)
			var buf bytes.Buffer
			tw := tar.NewWriter(&buf)
			if err := tw.WriteHeader(&hdr); err != nil {
				t.Fatal(err)
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := s.rt.calls.ArchivePut(s.ctx, s.inst.SandboxID, s.name, client.CopyToContainerOptions{DestinationPath: "/", Content: &buf}); err != nil {
				t.Fatalf("putting %s at the scratch directory: %v", name, err)
			}

			err := s.rt.prepareContainerForStart(s.ctx, s.name, s.inst, s.arch, nil)
			if !errors.Is(err, sandbox.ErrImageUnusable) || !strings.Contains(err.Error(), sandbox.ScratchDir) {
				t.Fatalf("preparing a container with %s at the scratch directory gave %v, want ErrImageUnusable naming %s", name, err, sandbox.ScratchDir)
			}
			if found, existsErr := s.rt.prestartExists(s.ctx, s.inst.SandboxID, s.name, sandbox.SupervisorDir); existsErr != nil || found {
				t.Errorf("%s exists (%v) after the refusal (error %v); nothing should have been put", sandbox.SupervisorDir, found, existsErr)
			}
			if h, _ := s.entry(t, sandbox.ScratchDir); h.Typeflag != hdr.Typeflag {
				t.Errorf("the scratch directory path is now type %c, want %c left as it was", h.Typeflag, hdr.Typeflag)
			}

			err = s.rt.giveScratchDirToIdentity(s.ctx, s.name, s.inst)
			if want := `cannot overwrite non-directory "/.speed-scratch" with directory "/"`; err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("putting the directory over %s gave %v, want the daemon's refusal %q", name, err, want)
			}
		})
	}
}

// TestScratchDirContentSurvivesRestartNotRebuild checks against the host daemon that what the run
// identity left in the scratch directory is still there after the container is stopped and
// started again, and gone after the container is removed and made again.
func TestScratchDirContentSurvivesRestartNotRebuild(t *testing.T) {
	t.Parallel()
	b := newEnsureBed(t, nil)
	inst := b.instance()
	id := inst.SandboxID
	want := scratchStateOf(inst.User)
	b.mustEnsure(t, inst)
	if out, code := b.run(t, id, "/bin/sh", "-c", "echo hello > "+sandbox.ScratchDir+"/keep"); code != 0 {
		t.Fatalf("writing into the scratch directory exited %d: %q", code, out)
	}

	b.stopped(t, id)
	b.mustEnsure(t, inst)
	if out, code := b.run(t, id, "/bin/cat", sandbox.ScratchDir+"/keep"); code != 0 || out != "hello\n" {
		t.Errorf("after a restart the file reads %q (exit %d), want hello", out, code)
	}
	if got := b.scratchState(t, id); got != want {
		t.Errorf("the scratch directory is %q after the restart, want %q", got, want)
	}

	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()
	if err := b.rt.Remove(ctx, id); err != nil {
		t.Fatalf("removing the sandbox: %v", err)
	}
	b.mustEnsure(t, inst)
	if got := b.scratchState(t, id); got != want {
		t.Errorf("the scratch directory is %q after a rebuild, want %q", got, want)
	}
	if out, code := b.run(t, id, "/bin/ls", "-A", sandbox.ScratchDir); code != 0 || out != "" {
		t.Errorf("after a rebuild the scratch directory holds %q (exit %d), want it empty", out, code)
	}
}

// TestPreparationWrittenBeforeTheFirstStart checks against the host daemon that preparing a
// never-started container appends the passwd entry to the image's /etc/passwd with its owner and
// mode kept and makes the link under LinkDir as root, that a second preparation leaves both as
// they are, and that a passwd name another uid holds fails with ErrImageUnusable naming it.
func TestPreparationWrittenBeforeTheFirstStart(t *testing.T) {
	t.Parallel()
	s := newPrestartLiveSandbox(t)
	s.inst.User = sandbox.User{UID: 61234, GID: 61235}
	s.inst.Preparation = sandbox.Preparation{
		Passwd: &sandbox.PasswdEntry{Name: "prepared", Home: sandbox.ScratchDir, Shell: "/bin/sh"},
		Links:  []sandbox.Link{{Name: "prepared-tool", Target: "/opt/tools/bin/tool"}},
	}
	before, original := s.entry(t, "/etc/passwd")
	want := original
	if want != "" && !strings.HasSuffix(want, "\n") {
		want += "\n"
	}
	want += "prepared:x:61234:61235::/.speed-scratch:/bin/sh\n"
	for _, round := range []string{"the first preparation", "a repeat"} {
		if err := s.rt.prepareContainerForStart(s.ctx, s.name, s.inst, s.arch, nil); err != nil {
			t.Fatalf("%s: %v", round, err)
		}
		after, content := s.entry(t, "/etc/passwd")
		if content != want || after.Uid != before.Uid || after.Gid != before.Gid || after.Mode != before.Mode {
			t.Errorf("%s: /etc/passwd is %d:%d mode %o holding %q, want %d:%d mode %o holding %q",
				round, after.Uid, after.Gid, after.Mode, content, before.Uid, before.Gid, before.Mode, want)
		}
		link, found, err := s.rt.prestartFirstHeader(s.ctx, s.inst.SandboxID, s.name, sandbox.LinkDir+"/prepared-tool")
		if err != nil || !found || link.Typeflag != tar.TypeSymlink || link.Linkname != "/opt/tools/bin/tool" || link.Uid != 0 || link.Gid != 0 {
			t.Errorf("%s: the link is %+v (found %v, error %v), want a root-owned link to /opt/tools/bin/tool", round, link, found, err)
		}
		dir, found, err := s.rt.prestartFirstHeader(s.ctx, s.inst.SandboxID, s.name, sandbox.LinkDir)
		if err != nil || !found || dir.Typeflag != tar.TypeDir || dir.Uid != 0 || dir.Gid != 0 {
			t.Errorf("%s: %s is %+v (found %v, error %v), want a root-owned directory", round, sandbox.LinkDir, dir, found, err)
		}
	}

	t.Run("a passwd name another uid holds", func(t *testing.T) {
		t.Parallel()
		s := newPrestartLiveSandbox(t)
		s.inst.User = sandbox.User{UID: 61234, GID: 61235}
		s.inst.Preparation.Passwd = &sandbox.PasswdEntry{Name: "root", Home: "/", Shell: "/bin/sh"}
		err := s.rt.prepareContainerForStart(s.ctx, s.name, s.inst, s.arch, nil)
		if !errors.Is(err, sandbox.ErrImageUnusable) || !strings.Contains(err.Error(), `"root"`) {
			t.Fatalf("preparing gave %v, want ErrImageUnusable naming \"root\"", err)
		}
		if found, existsErr := s.rt.prestartExists(s.ctx, s.inst.SandboxID, s.name, sandbox.SupervisorDir); existsErr != nil || found {
			t.Errorf("%s exists (%v, error %v) after the refusal; nothing should have been put", sandbox.SupervisorDir, found, existsErr)
		}
	})
}

// TestPreparationWrittenWhenAStoppedContainerRestarts checks against the host daemon that Ensure
// writes the preparation items before it starts again a container that was started before and
// stopped.
func TestPreparationWrittenWhenAStoppedContainerRestarts(t *testing.T) {
	t.Parallel()
	b := newEnsureBed(t, nil)
	inst := b.instance()
	inst.User = sandbox.User{UID: 61234, GID: 61235}
	id, name := inst.SandboxID, containerName(b.rt.deployment, inst.SandboxID)
	b.mustEnsure(t, inst)
	_, original := b.entry(t, id, "/etc/passwd")
	link := sandbox.LinkDir + "/restarted-tool"
	if _, found, err := b.rt.prestartFirstHeader(t.Context(), id, name, link); err != nil || found {
		t.Fatalf("%s exists (%v, error %v) before the preparation was declared", link, found, err)
	}
	b.stopped(t, id)

	inst.Preparation = sandbox.Preparation{
		Passwd: &sandbox.PasswdEntry{Name: "restarted", Home: sandbox.ScratchDir, Shell: "/bin/sh"},
		Links:  []sandbox.Link{{Name: "restarted-tool", Target: "/opt/tools/bin/tool"}},
	}
	b.mustEnsure(t, inst)
	want := original
	if want != "" && !strings.HasSuffix(want, "\n") {
		want += "\n"
	}
	want += "restarted:x:61234:61235::/.speed-scratch:/bin/sh\n"
	if _, got := b.entry(t, id, "/etc/passwd"); got != want {
		t.Errorf("after the restart /etc/passwd holds %q, want %q", got, want)
	}
	h, found, err := b.rt.prestartFirstHeader(t.Context(), id, name, link)
	if err != nil || !found || h.Typeflag != tar.TypeSymlink || h.Linkname != "/opt/tools/bin/tool" || h.Uid != 0 {
		t.Errorf("after the restart the link is %+v (found %v, error %v), want a root-owned link to /opt/tools/bin/tool", h, found, err)
	}
}
