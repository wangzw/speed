//go:build integration

package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/internal/dockertest"
	"github.com/vislake/speed/pkg/sandbox"
)

// journeyFilesWrite writes content to path in the sandbox through WriteFile with opts.
func journeyFilesWrite(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, path, content string, opts sandbox.WriteOptions) error {
	t.Helper()
	writeCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	return s.WriteFile(writeCtx, sandboxID, path, strings.NewReader(content), int64(len(content)), opts)
}

// journeyFilesRemove removes path in the sandbox through RemoveFile.
func journeyFilesRemove(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, path string) error {
	t.Helper()
	removeCtx, cancel := context.WithTimeout(ctx, coretest.Scale(time.Minute))
	defer cancel()
	return s.RemoveFile(removeCtx, sandboxID, path)
}

// journeyFilesStat returns "<uid>:<gid> <octal permission bits> <file type>" of path as stat in
// the sandbox reports it, without following a symbolic link.
func journeyFilesStat(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, path string) string {
	t.Helper()
	got := journeyRun(t, ctx, s, sandboxID, "stat", "-c", "%u:%g %a %F", path)
	journeyInsideSucceeded(t, "stat "+path, got)
	return strings.TrimSuffix(got.Stdout, "\n")
}

// journeyFilesPresent reports whether anything, a dangling symbolic link included, is at path in
// the sandbox.
func journeyFilesPresent(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, path string) bool {
	t.Helper()
	got := journeyRun(t, ctx, s, sandboxID, "sh", "-c",
		`if [ -e "$1" ] || [ -L "$1" ]; then echo present; else echo absent; fi`, "sh", path)
	journeyInsideSucceeded(t, "looking for "+path, got)
	return got.Stdout == "present\n"
}

// journeyFilesList returns the names in the sandbox directory dir, hidden ones included, in ls
// order.
func journeyFilesList(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID, dir string) []string {
	t.Helper()
	got := journeyRun(t, ctx, s, sandboxID, "ls", "-1A", dir)
	journeyInsideSucceeded(t, "listing "+dir, got)
	return strings.Fields(got.Stdout)
}

// journeyFilesHostList returns the names in the host directory dir, sorted.
func journeyFilesHostList(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("listing %s on the host: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// journeyFilesHandOver gives the host path to the bed's identity when the test runs as root, so
// that the sandbox's run identity owns what the mount source holds.
func journeyFilesHandOver(t *testing.T, bed *journeyBed, path string) {
	t.Helper()
	if os.Getuid() != 0 {
		return
	}
	if err := os.Chown(path, int(bed.User.UID), int(bed.User.GID)); err != nil {
		t.Fatalf("handing %s to %d:%d: %v", path, bed.User.UID, bed.User.GID, err)
	}
}

// journeyFilesOwner is the "<uid>:<gid>" of the bed's identity, as journeyFilesStat writes it.
func journeyFilesOwner(bed *journeyBed) string {
	return fmt.Sprintf("%d:%d", bed.User.UID, bed.User.GID)
}

// TestWriteFileMode checks that WriteFile gives a new file the requested permission bits, the
// default 0644 under the run identity's umask without a mode, and refuses a mode beyond the
// permission bits.
func TestWriteFileMode(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		d := bed.declaration("write-mode")
		d.Mounts = []sandbox.Mount{{Source: journeyMountSource, Target: "/work"}}
		sbx := journeyCreate(t, ctx, reg.Sandboxes, d)
		owner := journeyFilesOwner(bed)

		const secret = "only the identity reads this\n"
		if err := journeyFilesWrite(t, ctx, reg.Sandboxes, sbx.ID, "/work/mode-600", secret, sandbox.WriteOptions{Mode: 0o600}); err != nil {
			t.Fatalf("writing with the mode 0600: %v", err)
		}
		if got, want := journeyFilesStat(t, ctx, reg.Sandboxes, sbx.ID, "/work/mode-600"), owner+" 600 regular file"; got != want {
			t.Errorf("the file written with the mode 0600 stats as %q, want %q", got, want)
		}

		masked := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "sh", "-c", "umask")
		journeyInsideSucceeded(t, "umask", masked)
		umask, err := strconv.ParseUint(strings.TrimSpace(masked.Stdout), 8, 32)
		if err != nil {
			t.Fatalf("umask printed %q: %v", masked.Stdout, err)
		}
		const plain = "written without a mode\n"
		if err = journeyFilesWrite(t, ctx, reg.Sandboxes, sbx.ID, "/work/default", plain, sandbox.WriteOptions{}); err != nil {
			t.Fatalf("writing without a mode: %v", err)
		}
		want := fmt.Sprintf("%s %o regular file", owner, 0o644&^umask)
		if got := journeyFilesStat(t, ctx, reg.Sandboxes, sbx.ID, "/work/default"); got != want {
			t.Errorf("the file written without a mode under the umask %04o stats as %q, want %q", umask, got, want)
		}
		read := journeyRun(t, ctx, reg.Sandboxes, sbx.ID, "cat", "/work/default")
		journeyInsideSucceeded(t, "reading the file written without a mode", read)
		if read.Stdout != plain {
			t.Errorf("a command reads %q from the file written without a mode, want %q", read.Stdout, plain)
		}

		for _, mode := range []fs.FileMode{fs.ModeSetuid | 0o755, fs.ModeSticky | 0o644, 0o4755} {
			err = journeyFilesWrite(t, ctx, reg.Sandboxes, sbx.ID, "/work/bad-mode", "refused\n", sandbox.WriteOptions{Mode: mode})
			if !errors.Is(err, sandbox.ErrInvalidRequest) {
				t.Errorf("writing with the mode %v (%#o) answered %v, want %v", mode, uint32(mode), err, sandbox.ErrInvalidRequest)
			}
		}
		if got, want := journeyFilesHostList(t, bed.MountRoot), []string{"default", "mode-600"}; !slices.Equal(got, want) {
			t.Errorf("the mount source holds %q after the refused writes, want %q", got, want)
		}
	})
}

// TestWriteFileParents checks that WriteFile with Parents creates the missing directories owned by
// the run identity with mode 0700, that without Parents it creates none and answers
// ErrFileNotFound, and that a regular file on the way is refused.
func TestWriteFileParents(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		d := bed.declaration("write-parents")
		d.Mounts = []sandbox.Mount{{Source: journeyMountSource, Target: "/home/app"}}
		sbx := journeyCreate(t, ctx, reg.Sandboxes, d)
		owner := journeyFilesOwner(bed)
		if got := journeyFilesList(t, ctx, reg.Sandboxes, sbx.ID, "/home/app"); len(got) != 0 {
			t.Fatalf("/home/app holds %q before any write, want nothing", got)
		}

		const token = "the tool's token\n"
		const path = "/home/app/.config/tool/token"
		err := journeyFilesWrite(t, ctx, reg.Sandboxes, sbx.ID, path, token, sandbox.WriteOptions{})
		if !errors.Is(err, sandbox.ErrFileNotFound) {
			t.Errorf("writing %s without Parents answered %v, want %v", path, err, sandbox.ErrFileNotFound)
		}
		if got := journeyFilesList(t, ctx, reg.Sandboxes, sbx.ID, "/home/app"); len(got) != 0 {
			t.Errorf("/home/app holds %q in the sandbox after the write without Parents, want nothing", got)
		}
		if got := journeyFilesHostList(t, bed.MountRoot); len(got) != 0 {
			t.Errorf("the mount source holds %q on the host after the write without Parents, want nothing", got)
		}

		if err = journeyFilesWrite(t, ctx, reg.Sandboxes, sbx.ID, path, token, sandbox.WriteOptions{Parents: true}); err != nil {
			t.Fatalf("writing %s with Parents: %v", path, err)
		}
		for _, dir := range []string{"/home/app/.config", "/home/app/.config/tool"} {
			if got, want := journeyFilesStat(t, ctx, reg.Sandboxes, sbx.ID, dir), owner+" 700 directory"; got != want {
				t.Errorf("the directory %s created by Parents stats as %q, want %q", dir, got, want)
			}
		}
		if read := journeyReadFile(t, ctx, reg.Sandboxes, sbx.ID, path); read != token {
			t.Errorf("%s reads %q after the write with Parents, want %q", path, read, token)
		}

		const plain = "a regular file\n"
		if err = journeyFilesWrite(t, ctx, reg.Sandboxes, sbx.ID, "/home/app/plain", plain, sandbox.WriteOptions{}); err != nil {
			t.Fatalf("writing /home/app/plain: %v", err)
		}
		err = journeyFilesWrite(t, ctx, reg.Sandboxes, sbx.ID, "/home/app/plain/sub/token", token, sandbox.WriteOptions{Parents: true})
		if !errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Errorf("writing below a regular file with Parents answered %v, want %v", err, sandbox.ErrInvalidRequest)
		}
		if got := journeyFilesStat(t, ctx, reg.Sandboxes, sbx.ID, "/home/app/plain"); !strings.HasPrefix(got, owner+" ") || !strings.HasSuffix(got, " regular file") {
			t.Errorf("/home/app/plain stats as %q after the refused write below it, want a regular file owned by %s", got, owner)
		}
		if read := journeyReadFile(t, ctx, reg.Sandboxes, sbx.ID, "/home/app/plain"); read != plain {
			t.Errorf("/home/app/plain reads %q after the refused write below it, want %q", read, plain)
		}
		if got, want := journeyFilesHostList(t, bed.MountRoot), []string{".config", "plain"}; !slices.Equal(got, want) {
			t.Errorf("the mount source holds %q after the refused write below a regular file, want %q", got, want)
		}
	})
}

// TestRemoveFile checks that RemoveFile removes a file, succeeds on a path that is gone, refuses a
// directory and a mounted file, and answers ErrStateConflict while the sandbox is suspended.
func TestRemoveFile(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		filesDir := filepath.Join(bed.MountRoot, "files")
		if err := os.Mkdir(filesDir, 0o755); err != nil {
			t.Fatalf("creating the directory in the mount source: %v", err)
		}
		journeyFilesHandOver(t, bed, filesDir)
		const mounted = "mounted from the host\n"
		hostFile := filepath.Join(bed.MountRoot, "config.txt")
		if err := os.WriteFile(hostFile, []byte(mounted), 0o644); err != nil {
			t.Fatalf("writing the file in the mount source: %v", err)
		}
		journeyFilesHandOver(t, bed, hostFile)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		d := bed.declaration("remove-file")
		d.Mounts = []sandbox.Mount{
			{Source: journeyMountSource, SubPath: "files", Target: "/work"},
			{Source: journeyMountSource, SubPath: "config.txt", Target: "/data/config.txt"},
		}
		sbx := journeyCreate(t, ctx, reg.Sandboxes, d)
		s := reg.Sandboxes

		if err := journeyFilesWrite(t, ctx, s, sbx.ID, "/work/gone.txt", "to be removed\n", sandbox.WriteOptions{}); err != nil {
			t.Fatalf("writing /work/gone.txt: %v", err)
		}
		if err := journeyFilesRemove(t, ctx, s, sbx.ID, "/work/gone.txt"); err != nil {
			t.Fatalf("removing /work/gone.txt: %v", err)
		}
		if journeyFilesPresent(t, ctx, s, sbx.ID, "/work/gone.txt") {
			t.Errorf("a command still finds /work/gone.txt after it was removed")
		}
		if err := journeyFilesRemove(t, ctx, s, sbx.ID, "/work/gone.txt"); err != nil {
			t.Errorf("removing /work/gone.txt a second time answered %v, want success", err)
		}

		made := journeyRun(t, ctx, s, sbx.ID, "sh", "-c", "mkdir /work/dir && echo inner > /work/dir/inner")
		journeyInsideSucceeded(t, "creating a directory with a file in it", made)
		if err := journeyFilesRemove(t, ctx, s, sbx.ID, "/work/dir"); !errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Errorf("removing the directory /work/dir answered %v, want %v", err, sandbox.ErrInvalidRequest)
		}
		if got := journeyFilesStat(t, ctx, s, sbx.ID, "/work/dir"); !strings.HasSuffix(got, " directory") {
			t.Errorf("/work/dir stats as %q after the refused removal, want a directory", got)
		}
		if read := journeyReadFile(t, ctx, s, sbx.ID, "/work/dir/inner"); read != "inner\n" {
			t.Errorf("/work/dir/inner reads %q after the refused removal of its directory, want %q", read, "inner\n")
		}

		for _, path := range []string{"/work/never", "/work/no-such-dir/file"} {
			if err := journeyFilesRemove(t, ctx, s, sbx.ID, path); err != nil {
				t.Errorf("removing %s, which does not exist, answered %v, want success", path, err)
			}
		}

		if err := journeyFilesRemove(t, ctx, s, sbx.ID, "/data/config.txt"); !errors.Is(err, sandbox.ErrInvalidRequest) {
			t.Errorf("removing the mount target /data/config.txt answered %v, want %v", err, sandbox.ErrInvalidRequest)
		}
		if data, err := os.ReadFile(hostFile); err != nil || !bytes.Equal(data, []byte(mounted)) {
			t.Errorf("the mounted host file reads %q (%v) after the refused removal, want %q", data, err, mounted)
		}
		if read := journeyReadFile(t, ctx, s, sbx.ID, "/data/config.txt"); read != mounted {
			t.Errorf("/data/config.txt reads %q in the sandbox after the refused removal, want %q", read, mounted)
		}

		if err := journeyFilesWrite(t, ctx, s, sbx.ID, "/work/kept.txt", "kept while suspended\n", sandbox.WriteOptions{}); err != nil {
			t.Fatalf("writing /work/kept.txt: %v", err)
		}
		suspendCtx, cancelSuspend := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
		defer cancelSuspend()
		if err := s.Suspend(suspendCtx, sbx.ID, sandbox.SuspendOptions{}); err != nil {
			t.Fatalf("suspending the sandbox: %v", err)
		}
		if err := journeyFilesRemove(t, ctx, s, sbx.ID, "/work/kept.txt"); !errors.Is(err, sandbox.ErrStateConflict) {
			t.Errorf("removing a file in the suspended sandbox answered %v, want %v", err, sandbox.ErrStateConflict)
		}
		if _, err := os.Stat(filepath.Join(filesDir, "kept.txt")); err != nil {
			t.Errorf("the host file kept.txt is gone after the refused removal in the suspended sandbox: %v", err)
		}
		resumeCtx, cancelResume := context.WithTimeout(ctx, coretest.Scale(5*time.Minute))
		defer cancelResume()
		if err := s.Resume(resumeCtx, sbx.ID); err != nil {
			t.Fatalf("resuming the sandbox: %v", err)
		}
		if err := journeyFilesRemove(t, ctx, s, sbx.ID, "/work/kept.txt"); err != nil {
			t.Fatalf("removing /work/kept.txt after the resumption: %v", err)
		}
		if journeyFilesPresent(t, ctx, s, sbx.ID, "/work/kept.txt") {
			t.Errorf("a command still finds /work/kept.txt after it was removed")
		}
		if got, want := journeyFilesHostList(t, filesDir), []string{"dir"}; !slices.Equal(got, want) {
			t.Errorf("the mounted directory holds %q on the host at the end, want %q", got, want)
		}
	})
}

// journeyFilesUnwritableImageName is the complete reference of the image
// journeyFilesDeriveUnwritableImage commits for the deployment; it begins with
// dockertest.DeploymentPrefix.
func journeyFilesUnwritableImageName(deployment string) string {
	return "docker.io/library/" + deployment + "-unwritable:latest"
}

// journeyFilesUnwritableScript clears the write permission for others on every directory of the
// container's own file system.
const journeyFilesUnwritableScript = `find / -xdev -type d -perm -0002 -exec chmod o-w {} \;`

// journeyFilesDeriveUnwritableImage commits under ref dockertest.Image, which must be present on
// the daemon, after journeyFilesUnwritableScript has run in it as root. The commit's source
// container is removed at once.
func journeyFilesDeriveUnwritableImage(t *testing.T, c *client.Client, deployment, ref string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(2*time.Minute))
	defer cancel()
	created, err := c.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: deployment + "-unwritable-source",
		Config: &container.Config{
			Image:  dockertest.Image,
			User:   "0:0",
			Cmd:    []string{"sh", "-c", journeyFilesUnwritableScript},
			Labels: map[string]string{dockertest.DeploymentLabel: deployment},
		},
	})
	if err != nil {
		t.Fatalf("creating the container to derive %s from: %v", ref, err)
	}
	defer func() {
		if _, rmErr := c.ContainerRemove(context.WithoutCancel(ctx), created.ID, client.ContainerRemoveOptions{Force: true}); rmErr != nil {
			t.Errorf("removing the container %s %s was derived from: %v", created.ID, ref, rmErr)
		}
	}()
	if _, err = c.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatalf("starting the container to derive %s from: %v", ref, err)
	}
	waited := c.ContainerWait(ctx, created.ID, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
	select {
	case res := <-waited.Result:
		if res.StatusCode != 0 {
			t.Fatalf("%q exited with %d in the container to derive %s from", journeyFilesUnwritableScript, res.StatusCode, ref)
		}
	case err = <-waited.Error:
		t.Fatalf("waiting for the container to derive %s from: %v", ref, err)
	}
	if _, err = c.ContainerCommit(ctx, created.ID, client.ContainerCommitOptions{
		Reference: ref,
		Changes:   []string{`CMD ["sh"]`},
	}); err != nil {
		t.Fatalf("committing %s: %v", ref, err)
	}
}

// journeyFilesWritableDirs returns the directories on the sandbox's root file system that its run
// identity can write, other than sandbox.ScratchDir and those inside it. It fails the test when
// the search reports anything but a directory it may not read.
func journeyFilesWritableDirs(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string) []string {
	t.Helper()
	// find -xdev still lists the mount points it does not descend into, such as the record volume's.
	script := fmt.Sprintf(`root=$(stat -c %%d /) || exit 1
find / -xdev -type d | while IFS= read -r d; do
	case "$d" in %[1]s|%[1]s/*) continue ;; esac
	[ "$(stat -c %%d "$d")" = "$root" ] || continue
	if [ -w "$d" ]; then echo "$d"; fi
done`, sandbox.ScratchDir)
	got := journeyRun(t, ctx, s, sandboxID, "sh", "-c", script)
	if got.Command.Reason != sandbox.ReasonExited || got.Command.ExitCode != 0 {
		t.Fatalf("searching for writable directories finished with reason %q and exit code %d; standard error: %q",
			got.Command.Reason, got.Command.ExitCode, got.Stderr)
	}
	for line := range strings.SplitSeq(strings.TrimSpace(got.Stderr), "\n") {
		if line != "" && !strings.Contains(line, "Permission denied") {
			t.Fatalf("searching for writable directories reported %q", line)
		}
	}
	return strings.Fields(got.Stdout)
}

// TestScratchDirIsPrivate checks that a non-root run identity in an image without a writable
// directory can write and execute files in sandbox.ScratchDir, which it owns with mode 0700 and
// which no other sandbox sees.
func TestScratchDirIsPrivate(t *testing.T) {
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
		if bed.User.UID == 0 {
			t.Fatalf("the run identity is %d:%d, want a non-root one", bed.User.UID, bed.User.GID)
		}
		ref := journeyFilesUnwritableImageName(bed.Deployment)
		bed.Images = append(bed.Images, ref)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, "acme")
		s := reg.Sandboxes

		// Creating this sandbox first makes the backend pull dockertest.Image when it is missing.
		pull := journeyCreate(t, ctx, s, bed.declaration("pull"))
		if dirs := journeyFilesWritableDirs(t, ctx, s, pull.ID); !slices.Contains(dirs, "/tmp") {
			t.Fatalf("the search finds %q writable in %s, without /tmp, so it cannot tell an image without a writable directory",
				dirs, journeyImage)
		}
		journeyFilesDeriveUnwritableImage(t, c, bed.Deployment, ref)
		derived = ref

		owner := journeyFilesOwner(bed)
		ids := map[string]string{}
		for _, name := range []string{"a", "b"} {
			d := bed.declaration("scratch-" + name)
			d.Image = ref
			sbx := journeyCreate(t, ctx, s, d)
			ids[name] = sbx.ID
			if dirs := journeyFilesWritableDirs(t, ctx, s, sbx.ID); len(dirs) != 0 {
				t.Fatalf("the run identity can write %q in the sandbox %s of %s besides %s, want none",
					dirs, name, ref, sandbox.ScratchDir)
			}
			if got, want := journeyFilesStat(t, ctx, s, sbx.ID, sandbox.ScratchDir), owner+" 700 directory"; got != want {
				t.Errorf("%s stats as %q in the sandbox %s, want %q", sandbox.ScratchDir, got, name, want)
			}

			byCommand := sandbox.ScratchDir + "/by-command-" + name + ".sh"
			marker := "made-by-command-" + name
			ran := journeyRun(t, ctx, s, sbx.ID, "sh", "-c",
				`printf '#!/bin/sh\necho %s\n' "$1" > "$2" && chmod 0755 "$2" && "$2"`, "sh", marker, byCommand)
			journeyInsideSucceeded(t, "writing and running a script in "+sandbox.ScratchDir, ran)
			if ran.Stdout != marker+"\n" {
				t.Errorf("the script a command wrote in the sandbox %s printed %q, want %q", name, ran.Stdout, marker+"\n")
			}

			byWriteFile := sandbox.ScratchDir + "/by-write-file-" + name + ".sh"
			written := "written-by-write-file-" + name
			if err := journeyFilesWrite(t, ctx, s, sbx.ID, byWriteFile, "#!/bin/sh\necho "+written+"\n", sandbox.WriteOptions{Mode: 0o755}); err != nil {
				t.Fatalf("writing %s in the sandbox %s: %v", byWriteFile, name, err)
			}
			ran = journeyRun(t, ctx, s, sbx.ID, byWriteFile)
			journeyInsideSucceeded(t, "running "+byWriteFile, ran)
			if ran.Stdout != written+"\n" {
				t.Errorf("the script WriteFile wrote in the sandbox %s printed %q, want %q", name, ran.Stdout, written+"\n")
			}
		}

		for name, id := range ids {
			want := []string{"by-command-" + name + ".sh", "by-write-file-" + name + ".sh"}
			if got := journeyFilesList(t, ctx, s, id, sandbox.ScratchDir); !slices.Equal(got, want) {
				t.Errorf("%s holds %q in the sandbox %s, want only its own %q", sandbox.ScratchDir, got, name, want)
			}
		}
	})
}
