//go:build integration

package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/dockertest"
)

// journeyInsideRunSpec is journeyRun for a whole command specification.
func journeyInsideRunSpec(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string, spec sandbox.CommandSpec) journeyResult {
	t.Helper()
	runCtx, cancel := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
	defer cancel()
	c, err := s.Run(runCtx, sandboxID, spec)
	if err != nil {
		t.Fatalf("running %q in %q in the sandbox %s: %v", spec.Argv, spec.Dir, sandboxID, err)
	}
	stdout := journeyReadOutput(t, ctx, s, c.ID, sandbox.Stdout, 2*time.Minute)
	stderr := journeyReadOutput(t, ctx, s, c.ID, sandbox.Stderr, time.Minute)
	return journeyResult{Stdout: stdout, Stderr: stderr, Command: journeyWaitCommand(t, ctx, s, c.ID, time.Minute)}
}

// journeyInsideSucceeded fails the test unless the command exited with code 0 and wrote nothing to
// standard error.
func journeyInsideSucceeded(t *testing.T, what string, r journeyResult) {
	t.Helper()
	if r.Command.Reason != sandbox.ReasonExited || r.Command.ExitCode != 0 || r.Stderr != "" {
		t.Fatalf("%s finished with reason %q, exit code %d and standard error %q, want %q, 0 and none",
			what, r.Command.Reason, r.Command.ExitCode, r.Stderr, sandbox.ReasonExited)
	}
}

// journeyInsideWriteFile writes content to path in the sandbox through WriteFile.
func journeyInsideWriteFile(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, path, content string) error {
	t.Helper()
	writeCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	return s.WriteFile(writeCtx, sandboxID, path, strings.NewReader(content), int64(len(content)))
}

// journeyInsideHostOwner returns the owner of the host file at path.
func journeyInsideHostOwner(t *testing.T, path string) sandbox.User {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("reading the owner of %s on the host: %v", path, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("the host file %s carries no owner (%T)", path, info.Sys())
	}
	return sandbox.User{UID: st.Uid, GID: st.Gid}
}

// journeyInsideWorkdirImageName is the complete reference of the image journeyInsideDeriveWorkdirImage
// commits for the deployment; it begins with dockertest.DeploymentPrefix.
func journeyInsideWorkdirImageName(deployment string) string {
	return "docker.io/library/" + deployment + "-workdir:latest"
}

// journeyInsideDeriveWorkdirImage commits dockertest.Image, which must be present on the daemon,
// with workdir as its working directory under ref. The commit's source container is removed at
// once.
func journeyInsideDeriveWorkdirImage(t *testing.T, c *client.Client, deployment, ref, workdir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()
	created, err := c.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:   deployment + "-workdir-source",
		Config: &container.Config{Image: dockertest.Image, Labels: map[string]string{dockertest.DeploymentLabel: deployment}},
	})
	if err != nil {
		t.Fatalf("creating the container to derive %s from: %v", ref, err)
	}
	_, commitErr := c.ContainerCommit(ctx, created.ID, client.ContainerCommitOptions{
		Reference: ref,
		Changes:   []string{"WORKDIR " + workdir},
	})
	if _, err = c.ContainerRemove(ctx, created.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
		t.Errorf("removing the container %s %s was derived from: %v", created.ID, ref, err)
	}
	if commitErr != nil {
		t.Fatalf("committing %s: %v", ref, commitErr)
	}
}

// journeyInsideCgroupLimits returns pids.max, memory.max and cpu.max as the sandbox's cgroup shows
// them.
func journeyInsideCgroupLimits(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string) (pids, memory, cpu string) {
	t.Helper()
	got := journeyRun(t, ctx, s, sandboxID, "cat", "/sys/fs/cgroup/pids.max", "/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/cpu.max")
	journeyInsideSucceeded(t, "reading the cgroup limits", got)
	lines := strings.Split(strings.TrimSuffix(got.Stdout, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("the cgroup limits read %q, want three lines", got.Stdout)
	}
	return lines[0], lines[1], lines[2]
}

// journeyInsideCPUQuota parses a cpu.max line holding a quota, and reports false for any other.
func journeyInsideCPUQuota(line string) (quota, period int64, ok bool) {
	q, p, found := strings.Cut(line, " ")
	if !found {
		return 0, 0, false
	}
	quota, qErr := strconv.ParseInt(q, 10, 64)
	period, pErr := strconv.ParseInt(p, 10, 64)
	return quota, period, qErr == nil && pErr == nil && period > 0
}

// journeyInsideProcStat returns the state and parent of the process pid in the sandbox, and false
// when the sandbox has no such process.
func journeyInsideProcStat(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string, pid int) (state string, ppid int, exists bool) {
	t.Helper()
	got := journeyRun(t, ctx, s, sandboxID, "sh", "-c", fmt.Sprintf("cat /proc/%d/stat 2>/dev/null; true", pid))
	journeyInsideSucceeded(t, "reading the orphan's stat", got)
	if got.Stdout == "" {
		return "", 0, false
	}
	// The command name in parentheses may hold spaces; the fields after it do not.
	i := strings.LastIndexByte(got.Stdout, ')')
	if i < 0 {
		t.Fatalf("the stat of the process %d reads %q", pid, got.Stdout)
	}
	fields := strings.Fields(got.Stdout[i+1:])
	if len(fields) < 2 {
		t.Fatalf("the stat of the process %d reads %q", pid, got.Stdout)
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Fatalf("the stat of the process %d carries the parent %q: %v", pid, fields[1], err)
	}
	return fields[0], ppid, true
}

// TestRunAsIdentity checks that commands run as the declared identity and that the files they and
// WriteFile create in a read-write mount belong to it on the host.
func TestRunAsIdentity(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		d := bed.declaration("identity")
		d.Mounts = []sandbox.Mount{{Source: journeyMountSource, Target: "/work"}}
		sbx := journeyCreate(t, ctx, reg.Sandboxes, d)

		got := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "sh", "-c", "id -u; id -g")
		journeyInsideSucceeded(t, "id", got)
		if want := fmt.Sprintf("%d\n%d\n", bed.User.UID, bed.User.GID); got.Stdout != want {
			t.Errorf("id -u and id -g printed %q, want %q", got.Stdout, want)
		}

		made := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "sh", "-c", "echo made > /work/by-command")
		journeyInsideSucceeded(t, "creating a file in the mount", made)
		if err := journeyInsideWriteFile(t, ctx, reg.Sandboxes, sbx.ID, "/work/by-write-file", "written\n"); err != nil {
			t.Fatalf("writing a file in the mount: %v", err)
		}
		for _, name := range []string{"by-command", "by-write-file"} {
			if owner := journeyInsideHostOwner(t, filepath.Join(bed.MountRoot, name)); owner != bed.User {
				t.Errorf("the host file %s belongs to %d:%d, want %d:%d",
					name, owner.UID, owner.GID, bed.User.UID, bed.User.GID)
			}
		}
	})
}

// TestOutOfMemory checks that a first process killed for lack of memory ends its command as oom,
// and that a command whose child is killed so and which exits by itself is exited with OOMKilled.
func TestOutOfMemory(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		d := bed.declaration("oom")
		d.Limits.MemoryBytes = 32 << 20
		sbx := journeyCreate(t, ctx, reg.Sandboxes, d)
		// A command substitution keeps all it reads in the shell, so this shell outgrows the limit.
		// It raises its own oom_score_adj, or exits adjFailed, so that the killer picks it rather
		// than a supervisor process sharing the limit, which would end the command as lost.
		const adjFailed = 99
		hog := fmt.Sprintf("echo 1000 > /proc/self/oom_score_adj || exit %d; x=$(yes | head -c 268435456)", adjFailed)

		first := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "sh", "-c", hog)
		if first.Command.ExitCode == adjFailed {
			t.Fatalf("the shell could not write its oom_score_adj (exit code %d)", adjFailed)
		}
		if first.Command.Reason != sandbox.ReasonOOM || !first.Command.OOMKilled {
			t.Errorf("the command whose first process outgrew the limit finished with reason %q and OOMKilled %t, want %q and true",
				first.Command.Reason, first.Command.OOMKilled, sandbox.ReasonOOM)
		}

		const exitCode = 7
		child := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "sh", "-c",
			fmt.Sprintf("sh -c '%s'; [ $? -ne %d ] || exit %d; exit %d", hog, adjFailed, adjFailed, exitCode))
		if child.Command.ExitCode == adjFailed {
			t.Fatalf("the child shell could not write its oom_score_adj (exit code %d)", adjFailed)
		}
		if child.Command.Reason != sandbox.ReasonExited || child.Command.ExitCode != exitCode || !child.Command.OOMKilled {
			t.Errorf("the command whose child outgrew the limit finished with reason %q, exit code %d and OOMKilled %t, want %q, %d and true",
				child.Command.Reason, child.Command.ExitCode, child.Command.OOMKilled, sandbox.ReasonExited, exitCode)
		}
	})
}

// TestImageWorkingDirectory checks that a command without a directory starts in the image's
// working directory, and one with a directory starts there.
func TestImageWorkingDirectory(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		c := dockertest.Client(t)
		var derived string
		// Registered before the bed so that it runs after the deployment's containers are removed.
		t.Cleanup(func() {
			if derived == "" {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), coretest.Scale(time.Minute))
			defer cancel()
			if _, err := c.ImageRemove(ctx, derived, client.ImageRemoveOptions{Force: true, PruneChildren: true}); err != nil {
				t.Errorf("removing the derived image %s: %v", derived, err)
			}
		})
		bed := newJourneyBed(t, e)
		ref := journeyInsideWorkdirImageName(bed.Deployment)
		bed.Images = append(bed.Images, ref)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		pwd := func(sandboxID, dir string) string {
			t.Helper()
			got := journeyInsideRunSpec(t, ctx, reg.Sandboxes, sandboxID, sandbox.CommandSpec{Argv: []string{"sh", "-c", "pwd -P"}, Dir: dir})
			journeyInsideSucceeded(t, fmt.Sprintf("pwd in %q", dir), got)
			return strings.TrimSuffix(got.Stdout, "\n")
		}

		// Creating this sandbox first makes the backend pull dockertest.Image when it is missing.
		plain := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("plain"))
		if got := pwd(plain.ID, ""); got != "/" {
			t.Errorf("a command without a directory in %s starts in %q, want /", journeyImage, got)
		}

		const workdir = "/etc"
		journeyInsideDeriveWorkdirImage(t, c, bed.Deployment, ref, workdir)
		derived = ref
		d := bed.declaration("workdir")
		d.Image = ref
		sbx := journeyCreate(t, ctx, reg.Sandboxes, d)
		if got := pwd(sbx.ID, ""); got != workdir {
			t.Errorf("a command without a directory in the image with WORKDIR %s starts in %q, want %s", workdir, got, workdir)
		}
		if got := pwd(sbx.ID, "/"); got != "/" {
			t.Errorf("a command with the directory / in the image with WORKDIR %s starts in %q, want /", workdir, got)
		}
	})
}

// TestWriteFileRefusesMountTarget checks that WriteFile refuses a path a file is mounted at,
// leaving the mounted file and its directory as they were, and writes beside it.
func TestWriteFileRefusesMountTarget(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		const original = "mounted from the host\n"
		hostFile := filepath.Join(bed.MountRoot, "config.txt")
		if err := os.WriteFile(hostFile, []byte(original), 0o644); err != nil {
			t.Fatalf("writing the file in the mount source: %v", err)
		}
		if os.Getuid() == 0 {
			if err := os.Chown(hostFile, int(bed.User.UID), int(bed.User.GID)); err != nil {
				t.Fatalf("handing %s to %d:%d: %v", hostFile, bed.User.UID, bed.User.GID, err)
			}
		}
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		d := bed.declaration("mount-target")
		d.Mounts = []sandbox.Mount{{Source: journeyMountSource, SubPath: "config.txt", Target: "/data/config.txt"}}
		sbx := journeyCreate(t, ctx, reg.Sandboxes, d)
		if read := journeyReadFile(t, ctx, reg.Sandboxes, sbx.ID, "/data/config.txt"); read != original {
			t.Fatalf("the mounted file reads %q in the sandbox, want %q", read, original)
		}

		err := journeyInsideWriteFile(t, ctx, reg.Sandboxes, sbx.ID, "/data/config.txt", "replaced\n")
		if !errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Errorf("writing the mount target answered %v, want %v", err, sandbox.ErrInvalidRequest)
		}
		if data, readErr := os.ReadFile(hostFile); readErr != nil || !bytes.Equal(data, []byte(original)) {
			t.Errorf("the host file reads %q (%v) after the refused write, want %q", data, readErr, original)
		}
		listed := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "ls", "-A", "/data")
		journeyInsideSucceeded(t, "listing the mount target's directory", listed)
		if listed.Stdout != "config.txt\n" {
			t.Errorf("the mount target's directory holds %q after the refused write, want only config.txt", listed.Stdout)
		}

		const beside = "written beside the mount\n"
		if err = journeyInsideWriteFile(t, ctx, reg.Sandboxes, sbx.ID, "/data/other.txt", beside); err != nil {
			t.Fatalf("writing a file beside the mount target: %v", err)
		}
		if read := journeyReadFile(t, ctx, reg.Sandboxes, sbx.ID, "/data/other.txt"); read != beside {
			t.Errorf("the file written beside the mount target reads %q, want %q", read, beside)
		}
	})
}

// TestOrphansAreReaped checks that a process a finished command left behind is adopted by the
// sandbox's init and leaves no zombie once it exits.
func TestOrphansAreReaped(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		sbx := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("orphans"))

		const script = `setsid sh -c 'echo $$ > /tmp/orphan.pid; while [ ! -e /tmp/orphan.release ]; do sleep 1; done' </dev/null >/dev/null 2>&1 &
while [ ! -s /tmp/orphan.pid ]; do sleep 1; done
cat /tmp/orphan.pid`
		left := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "sh", "-c", script)
		journeyInsideSucceeded(t, "leaving the orphan", left)
		pid, err := strconv.Atoi(strings.TrimSpace(left.Stdout))
		if err != nil {
			t.Fatalf("the command printed the orphan's pid as %q: %v", left.Stdout, err)
		}

		state, ppid, exists := journeyInsideProcStat(t, ctx, reg.Sandboxes, sbx.ID, pid)
		if !exists {
			t.Fatalf("the orphan %d is gone before it was released", pid)
		}
		if state == "Z" || ppid != 1 {
			t.Errorf("the orphan %d is in state %s with parent %d after its command finished, want a live process whose parent is 1",
				pid, state, ppid)
		}

		released := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "touch", "/tmp/orphan.release")
		journeyInsideSucceeded(t, "releasing the orphan", released)
		bound := coretest.Scale(time.Minute)
		deadline := time.Now().Add(bound)
		for {
			state, _, exists = journeyInsideProcStat(t, ctx, reg.Sandboxes, sbx.ID, pid)
			if !exists {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the released orphan %d is still in state %s after %s", pid, state, bound)
			}
			time.Sleep(journeyPollInterval)
		}
	})
}

// TestDefaultLimitsApplyInTheContainer checks that a sandbox declared without limits takes the
// default-* settings, their declared defaults when unset, and that its container enforces them.
func TestDefaultLimitsApplyInTheContainer(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		unset := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("declared-defaults"))
		if want := (sandbox.Limits{PIDs: 1024}); unset.Limits != want {
			t.Errorf("the sandbox created under the declared defaults has the limits %+v, want %+v", unset.Limits, want)
		}
		pids, memory, cpu := journeyInsideCgroupLimits(t, ctx, reg.Sandboxes, unset.ID)
		if pids != "1024" || memory != "max" || !strings.HasPrefix(cpu, "max ") {
			t.Errorf("the declared defaults give pids.max %q, memory.max %q and cpu.max %q, want 1024, max and no quota",
				pids, memory, cpu)
		}
		reg.Close(t)

		const cpuMillis, memoryBytes, pidCount = 500, 64 << 20, 64
		bed.Settings["default-cpu-millis"] = int64(cpuMillis)
		bed.Settings["default-memory-bytes"] = int64(memoryBytes)
		bed.Settings["default-pids"] = int64(pidCount)
		reg = bed.open(t)
		ctx = journeyTenant(t, reg, "acme")
		set := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("set-defaults"))
		if want := (sandbox.Limits{CPUMillis: cpuMillis, MemoryBytes: memoryBytes, PIDs: pidCount}); set.Limits != want {
			t.Errorf("the sandbox created under set defaults has the limits %+v, want %+v", set.Limits, want)
		}
		pids, memory, cpu = journeyInsideCgroupLimits(t, ctx, reg.Sandboxes, set.ID)
		if pids != strconv.Itoa(pidCount) || memory != strconv.Itoa(memoryBytes) {
			t.Errorf("the set defaults give pids.max %q and memory.max %q, want %d and %d", pids, memory, pidCount, memoryBytes)
		}
		if quota, period, ok := journeyInsideCPUQuota(cpu); !ok || quota*1000 != cpuMillis*period {
			t.Errorf("the set defaults give cpu.max %q, want a quota of %d thousandths of the period", cpu, cpuMillis)
		}

		got, err := reg.Sandboxes.Get(ctx, unset.ID)
		if err != nil {
			t.Fatalf("reading the sandbox created under the declared defaults: %v", err)
		}
		if want := (sandbox.Limits{PIDs: 1024}); got.Limits != want {
			t.Errorf("after the defaults changed, the earlier sandbox has the limits %+v, want %+v", got.Limits, want)
		}
	})
}
