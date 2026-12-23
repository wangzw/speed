package sqlite_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db/sqlite"
)

const (
	lockHelperModeEnv = "SPEED_DB_SQLITE_LOCK_HELPER"
	lockHelperDSNEnv  = "SPEED_DB_SQLITE_LOCK_DSN"
	lockProcessBound  = 30 * time.Second
)

// TestLockDatabaseProcessHelper holds or probes a database file lock for the cases that need a
// second process; it returns at once when the parent did not launch it.
func TestLockDatabaseProcessHelper(t *testing.T) {
	mode := os.Getenv(lockHelperModeEnv)
	if mode == "" {
		return
	}
	dsn := os.Getenv(lockHelperDSNEnv)
	release, err := sqlite.LockDatabase(dsn)
	if err != nil {
		if mode == "probe" && errors.Is(err, sqlite.ErrDatabaseInUse) {
			fmt.Fprintln(os.Stdout, "lock=in-use")
			return
		}
		t.Fatalf("LockDatabase(%q) in %s mode: %v", dsn, mode, err)
	}
	if release == nil {
		t.Fatal("LockDatabase returned a nil release")
	}
	if mode == "probe" {
		if err := release(); err != nil {
			t.Fatalf("releasing after probing: %v", err)
		}
		fmt.Fprintln(os.Stdout, "lock=free")
		return
	}
	if mode != "hold" {
		t.Fatalf("unknown helper mode %q", mode)
	}
	fmt.Fprintln(os.Stdout, "lock=held")
	_, _ = io.Copy(io.Discard, os.Stdin)
	if err := release(); err != nil {
		t.Fatalf("releasing after stdin closed: %v", err)
	}
}

type lockChild struct {
	t        *testing.T
	cmd      *exec.Cmd
	ctx      context.Context
	cancel   context.CancelFunc
	bound    time.Duration
	in       *os.File
	out      *bufio.Reader
	outFile  *os.File
	stderr   *bytes.Buffer
	first    string
	rest     string
	done     bool
	waitErr  error
	timedOut bool
}

func startLockChild(t *testing.T, mode, dsn, dir string) *lockChild {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("creating the helper's standard input: %v", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		t.Fatalf("creating the helper's standard output: %v", err)
	}
	bound := coretest.Scale(lockProcessBound)
	ctx, cancel := context.WithTimeout(t.Context(), bound)
	stderr := new(bytes.Buffer)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLockDatabaseProcessHelper$", "-test.count=1")
	cmd.Env = append(os.Environ(), lockHelperModeEnv+"="+mode, lockHelperDSNEnv+"="+dsn)
	cmd.Dir = dir
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		cancel()
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		t.Fatalf("starting the lock helper: %v", err)
	}
	_ = inR.Close()
	_ = outW.Close()
	child := &lockChild{
		t: t, cmd: cmd, ctx: ctx, cancel: cancel, bound: bound,
		in: inW, out: bufio.NewReader(outR), outFile: outR, stderr: stderr,
	}
	t.Cleanup(child.cleanup)
	return child
}

func startLockHolder(t *testing.T, dsn, dir string) *lockChild {
	t.Helper()
	child := startLockChild(t, "hold", dsn, dir)
	if got := child.readAnswer(); got != "lock=held" {
		_ = child.cmd.Process.Kill()
		_ = child.wait()
		t.Fatalf("the lock helper announced %q, want %q\nexit: %v\nstderr: %s",
			got, "lock=held", child.waitErr, child.stderr.String())
	}
	return child
}

func probeLock(t *testing.T, dsn, dir string) string {
	t.Helper()
	child := startLockChild(t, "probe", dsn, dir)
	answer := child.readAnswer()
	if answer != "lock=in-use" && answer != "lock=free" {
		_ = child.cmd.Process.Kill()
		_ = child.wait()
		t.Fatalf("the probe helper answered %q\nexit: %v\nstderr: %s",
			answer, child.waitErr, child.stderr.String())
	}
	if err := child.wait(); err != nil {
		t.Fatalf("the probe helper exited with %v after answering %q\nstdout: %q\nstderr: %s",
			err, answer, child.stdout(), child.stderr.String())
	}
	if child.timedOut {
		t.Fatalf("the probe helper did not exit within %v\nstdout: %q\nstderr: %s",
			child.bound, child.stdout(), child.stderr.String())
	}
	return answer
}

func (c *lockChild) readAnswer() string {
	c.t.Helper()
	line, err := c.out.ReadString('\n')
	c.first = strings.TrimSpace(line)
	if err == nil || c.first != "" {
		return c.first
	}
	c.wait()
	if c.timedOut {
		c.t.Fatalf("the lock helper produced no answer within %v\nstdout: %q\nstderr: %s",
			c.bound, c.stdout(), c.stderr.String())
	}
	c.t.Fatalf("reading the lock helper's answer failed: %v (exit %v)\nstdout: %q\nstderr: %s",
		err, c.waitErr, c.stdout(), c.stderr.String())
	return ""
}

func (c *lockChild) stopGraceful() {
	c.t.Helper()
	if c.in != nil {
		_ = c.in.Close()
		c.in = nil
	}
	err := c.wait()
	if c.timedOut {
		c.t.Fatalf("the lock helper did not exit within %v after its input closed\nstdout: %q\nstderr: %s",
			c.bound, c.stdout(), c.stderr.String())
	}
	if err != nil {
		c.t.Fatalf("the lock helper exited with %v after its input closed\nstdout: %q\nstderr: %s",
			err, c.stdout(), c.stderr.String())
	}
}

func (c *lockChild) killAndWait() {
	c.t.Helper()
	if err := c.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		c.t.Fatalf("killing the lock helper: %v", err)
	}
	_ = c.wait()
	if c.timedOut {
		c.t.Fatalf("the killed lock helper did not exit within %v\nstdout: %q\nstderr: %s",
			c.bound, c.stdout(), c.stderr.String())
	}
}

func (c *lockChild) wait() error {
	if c.done {
		return c.waitErr
	}
	c.done = true
	c.waitErr = c.cmd.Wait()
	c.timedOut = errors.Is(c.ctx.Err(), context.DeadlineExceeded)
	c.cancel()
	rest, _ := io.ReadAll(c.out)
	c.rest = string(rest)
	_ = c.outFile.Close()
	if c.in != nil {
		_ = c.in.Close()
		c.in = nil
	}
	return c.waitErr
}

func (c *lockChild) stdout() string {
	return c.first + c.rest
}

func (c *lockChild) cleanup() {
	if !c.done {
		_ = c.cmd.Process.Kill()
		_ = c.wait()
	}
	if c.timedOut {
		c.t.Errorf("the lock helper did not finish within %v", c.bound)
	}
}

// TestLockDatabaseHoldsFileLockAndSharesWithinProcess checks that a lockable locator creates the
// lock file beside the database, shares it with a second holder in the same process, and drops
// the file lock only when the last release has run.
func TestLockDatabaseHoldsFileLockAndSharesWithinProcess(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "app.db")
	lockPath := db + ".lock"

	var first, second func() error
	t.Cleanup(func() {
		if first != nil {
			_ = first()
		}
		if second != nil {
			_ = second()
		}
	})

	first, err := sqlite.LockDatabase(db)
	if err != nil {
		t.Fatalf("LockDatabase(%q): %v", db, err)
	}
	if first == nil {
		t.Fatal("LockDatabase returned a nil release")
	}
	info, err := os.Stat(lockPath)
	if err != nil {
		t.Fatalf("LockDatabase(%q) did not create %s: %v", db, lockPath, err)
	}
	if info.Size() != 0 {
		t.Errorf("the lock file holds %d bytes, want it empty", info.Size())
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Errorf("the lock file has mode %v, want owner-only permissions", info.Mode().Perm())
	}

	second, err = sqlite.LockDatabase(db)
	if err != nil {
		t.Fatalf("a second holder in the same process failed: %v", err)
	}
	if second == nil {
		t.Fatal("the second LockDatabase returned a nil release")
	}
	if got := probeLock(t, db, ""); got != "lock=in-use" {
		t.Errorf("a probe process saw %s while this process held the lock, want lock=in-use", got)
	}

	if err = first(); err != nil {
		t.Errorf("releasing the first holder: %v", err)
	}
	if err = first(); err != nil {
		t.Errorf("releasing the first holder twice: %v", err)
	}
	if got := probeLock(t, db, ""); got != "lock=in-use" {
		t.Errorf("a probe process saw %s after only the first holder released, want lock=in-use", got)
	}
	if err = second(); err != nil {
		t.Errorf("releasing the second holder: %v", err)
	}
	if err = second(); err != nil {
		t.Errorf("releasing the second holder twice: %v", err)
	}
	if got := probeLock(t, db, ""); got != "lock=free" {
		t.Errorf("a probe process saw %s after the last holder released, want lock=free", got)
	}
	info, err = os.Stat(lockPath)
	if err != nil {
		t.Fatalf("the lock file did not stay after release: %v", err)
	}
	if info.Size() != 0 {
		t.Errorf("the lock file holds %d bytes after release, want it empty", info.Size())
	}
}

// TestLockDatabaseConcurrentHoldersShareAndRelease checks that concurrent holders in one process
// share one lock without refusing each other, and that concurrent idempotent releases drop it once.
func TestLockDatabaseConcurrentHoldersShareAndRelease(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "concurrent.db")
	const holders = 8

	releases := make([]func() error, holders)
	acquireErrs := make([]error, holders)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range holders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			releases[i], acquireErrs[i] = sqlite.LockDatabase(db)
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range acquireErrs {
		if err != nil {
			t.Fatalf("concurrent holder %d failed: %v", i, err)
		}
		if releases[i] == nil {
			t.Fatalf("concurrent holder %d got a nil release", i)
		}
	}
	t.Cleanup(func() {
		for _, release := range releases {
			_ = release()
		}
	})

	if got := probeLock(t, db, ""); got != "lock=in-use" {
		t.Errorf("a probe process saw %s with holders in this process, want lock=in-use", got)
	}
	releaseErrs := make([]error, holders)
	start = make(chan struct{})
	for i := range holders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := releases[i](); err != nil {
				releaseErrs[i] = err
				return
			}
			releaseErrs[i] = releases[i]()
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range releaseErrs {
		if err != nil {
			t.Errorf("releasing holder %d twice: %v", i, err)
		}
	}
	if got := probeLock(t, db, ""); got != "lock=free" {
		t.Errorf("a probe process saw %s after every holder released, want lock=free", got)
	}
}

// TestLockDatabaseExcludesAnotherProcess checks that a second process is refused with the
// sentinel and a refusal naming only the database path, and that the lock follows the child's
// graceful exit and its death alike.
func TestLockDatabaseExcludesAnotherProcess(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "shared.db")
	resolved := resolvedDatabasePath(t, db)

	holder := startLockHolder(t, db, "")
	_, err := sqlite.LockDatabase(db)
	requireDatabaseInUse(t, err, resolved, holder)
	holder.stopGraceful()

	release, err := sqlite.LockDatabase(db)
	if err != nil {
		t.Fatalf("LockDatabase(%q) after the child exited gracefully: %v", db, err)
	}
	if err = release(); err != nil {
		t.Errorf("releasing after the graceful exit: %v", err)
	}

	holder = startLockHolder(t, db, "")
	_, err = sqlite.LockDatabase(db)
	requireDatabaseInUse(t, err, resolved, holder)
	holder.killAndWait()

	release, err = sqlite.LockDatabase(db)
	if err != nil {
		t.Fatalf("LockDatabase(%q) after the child was killed: %v", db, err)
	}
	if err = release(); err != nil {
		t.Errorf("releasing after the killed child: %v", err)
	}
}

func requireDatabaseInUse(t *testing.T, err error, resolved string, holder *lockChild) {
	t.Helper()
	if err == nil {
		t.Fatalf("LockDatabase succeeded while the child process held the lock")
	}
	if !errors.Is(err, sqlite.ErrDatabaseInUse) {
		t.Errorf("LockDatabase gave %v, want an error wrapping ErrDatabaseInUse", err)
	}
	text := err.Error()
	if !strings.Contains(text, resolved) {
		t.Errorf("the refusal %q does not name the resolved database path %s", text, resolved)
	}
	remainder := strings.ReplaceAll(text, resolved, "")
	for _, pid := range []int{os.Getpid(), holder.cmd.Process.Pid} {
		if strings.Contains(remainder, strconv.Itoa(pid)) {
			t.Errorf("the refusal %q names the pid %d, want no holder information", text, pid)
		}
	}
	lower := strings.ToLower(remainder)
	if strings.Contains(lower, "pid") || strings.Contains(lower, "address") {
		t.Errorf("the refusal %q names holder information, want only the database path", text)
	}
}

// TestLockDatabaseContendsAcrossSpellings checks that relative and absolute paths, paths through
// symbolic links to directories and files, links with relative targets, multi-hop dangling chains,
// and paths with a parent-directory component after a directory link all resolve to one lock.
func TestLockDatabaseContendsAcrossSpellings(t *testing.T) {
	t.Run("relative to the child's directory and absolute", func(t *testing.T) {
		dir := t.TempDir()
		db := filepath.Join(dir, "relative.db")

		holder := startLockHolder(t, "relative.db", dir)
		_, err := sqlite.LockDatabase(db)
		requireDatabaseInUse(t, err, resolvedDatabasePath(t, db), holder)
		holder.stopGraceful()

		release, err := sqlite.LockDatabase(db)
		if err != nil {
			t.Fatalf("LockDatabase(%q): %v", db, err)
		}
		t.Cleanup(func() { _ = release() })
		if got := probeLock(t, "relative.db", dir); got != "lock=in-use" {
			t.Errorf("a child naming the file relatively saw %s while this process held it absolutely", got)
		}
		if err := release(); err != nil {
			t.Errorf("releasing: %v", err)
		}
		if got := probeLock(t, "relative.db", dir); got != "lock=free" {
			t.Errorf("a child naming the file relatively saw %s after release", got)
		}
	})

	t.Run("a symbolic link to the directory", func(t *testing.T) {
		base := t.TempDir()
		realDir := filepath.Join(base, "data")
		if err := os.Mkdir(realDir, 0o700); err != nil {
			t.Fatalf("creating the database directory: %v", err)
		}
		link := filepath.Join(base, "link")
		if err := os.Symlink(realDir, link); err != nil {
			t.Fatalf("linking to the database directory: %v", err)
		}
		direct := filepath.Join(realDir, "app.db")
		throughLink := filepath.Join(link, "app.db")

		release, err := sqlite.LockDatabase(throughLink)
		if err != nil {
			t.Fatalf("LockDatabase(%q): %v", throughLink, err)
		}
		t.Cleanup(func() { _ = release() })
		if got := probeLock(t, direct, ""); got != "lock=in-use" {
			t.Errorf("a child naming the real directory saw %s while this process held the file through a link", got)
		}
		if _, err := os.Stat(direct + ".lock"); err != nil {
			t.Errorf("no lock file was created beside the real file: %v", err)
		}
		if err := release(); err != nil {
			t.Errorf("releasing: %v", err)
		}
		if got := probeLock(t, direct, ""); got != "lock=free" {
			t.Errorf("a child naming the real directory saw %s after release", got)
		}
	})

	t.Run("a symbolic link to the file", func(t *testing.T) {
		base := t.TempDir()
		target := filepath.Join(base, "target.db")
		if err := os.WriteFile(target, nil, 0o600); err != nil {
			t.Fatalf("creating the database file: %v", err)
		}
		link := filepath.Join(base, "link.db")
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("linking to the database file: %v", err)
		}

		release, err := sqlite.LockDatabase(link)
		if err != nil {
			t.Fatalf("LockDatabase(%q): %v", link, err)
		}
		t.Cleanup(func() { _ = release() })
		if got := probeLock(t, target, ""); got != "lock=in-use" {
			t.Errorf("a child naming the target file saw %s while this process held it through a link", got)
		}
		if _, err := os.Stat(target + ".lock"); err != nil {
			t.Errorf("no lock file was created beside the target file: %v", err)
		}
		if err := release(); err != nil {
			t.Errorf("releasing: %v", err)
		}
		if got := probeLock(t, target, ""); got != "lock=free" {
			t.Errorf("a child naming the target file saw %s after release", got)
		}
	})

	t.Run("a symbolic link whose target does not exist yet", func(t *testing.T) {
		base := t.TempDir()
		target := filepath.Join(base, "target.db")
		link := filepath.Join(base, "link.db")
		if err := os.Symlink(filepath.Base(target), link); err != nil {
			t.Fatalf("linking to the missing database file: %v", err)
		}

		release, err := sqlite.LockDatabase(link)
		if err != nil {
			t.Fatalf("LockDatabase(%q) before its target exists: %v", link, err)
		}
		t.Cleanup(func() { _ = release() })
		if _, err := os.Stat(target + ".lock"); err != nil {
			t.Errorf("LockDatabase(%q) did not create %s beside the target: %v", link, target+".lock", err)
		}
		if _, err := os.Stat(link + ".lock"); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("LockDatabase(%q) created a lock beside the link itself: %v", link, err)
		}
		if err := os.WriteFile(target, nil, 0o600); err != nil {
			t.Fatalf("creating the target after the lock was taken: %v", err)
		}
		if got := probeLock(t, link, ""); got != "lock=in-use" {
			t.Errorf("a child naming the link saw %s after the target was created while this process held the lock, want lock=in-use", got)
		}
		if err := release(); err != nil {
			t.Errorf("releasing: %v", err)
		}
		if got := probeLock(t, link, ""); got != "lock=free" {
			t.Errorf("a child naming the link saw %s after release, want lock=free", got)
		}
	})

	t.Run("a multi-hop chain of dangling symbolic links", func(t *testing.T) {
		base := t.TempDir()
		target := filepath.Join(base, "target.db")
		third := filepath.Join(base, "third.db")
		second := filepath.Join(base, "second.db")
		first := filepath.Join(base, "first.db")
		for _, link := range []struct {
			path, target string
		}{
			{third, "target.db"},
			{second, "third.db"},
			{first, "second.db"},
		} {
			if err := os.Symlink(link.target, link.path); err != nil {
				t.Fatalf("linking %s to %s: %v", link.path, link.target, err)
			}
		}

		release, err := sqlite.LockDatabase(first)
		if err != nil {
			t.Fatalf("LockDatabase(%q) through a chain of dangling links: %v", first, err)
		}
		t.Cleanup(func() { _ = release() })
		if _, err := os.Stat(target + ".lock"); err != nil {
			t.Errorf("LockDatabase(%q) did not create %s beside the final target: %v", first, target+".lock", err)
		}
		for _, link := range []string{first, second, third} {
			if _, err := os.Stat(link + ".lock"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("LockDatabase(%q) created a lock beside the link %s: %v", first, link, err)
			}
		}
		if err := os.WriteFile(target, nil, 0o600); err != nil {
			t.Fatalf("creating the final target: %v", err)
		}
		for _, name := range []string{target, third, second, first} {
			if got := probeLock(t, name, ""); got != "lock=in-use" {
				t.Errorf("a child naming %s saw %s while this process held the lock through the chain, want lock=in-use", name, got)
			}
		}
		if err := release(); err != nil {
			t.Errorf("releasing the lock taken through the chain: %v", err)
		}
		if got := probeLock(t, target, ""); got != "lock=free" {
			t.Errorf("a child naming %s saw %s after release, want lock=free", target, got)
		}
	})

	t.Run("a relative link target with a parent directory through a directory link", func(t *testing.T) {
		base := t.TempDir()
		realSub := filepath.Join(base, "real", "sub")
		if err := os.MkdirAll(realSub, 0o700); err != nil {
			t.Fatalf("creating the real directory: %v", err)
		}
		alias := filepath.Join(base, "alias")
		if err := os.Symlink(realSub, alias); err != nil {
			t.Fatalf("linking to the real directory: %v", err)
		}
		if err := os.Symlink("../x.db", filepath.Join(realSub, "link.db")); err != nil {
			t.Fatalf("linking to the parent-relative database name: %v", err)
		}
		through := filepath.Join(alias, "link.db")
		direct := filepath.Join(base, "real", "x.db")

		release, err := sqlite.LockDatabase(through)
		if err != nil {
			t.Fatalf("LockDatabase(%q): %v", through, err)
		}
		t.Cleanup(func() { _ = release() })
		if got := probeLock(t, direct, ""); got != "lock=in-use" {
			t.Errorf("a child naming the real target %s saw %s while this process held it through %s, want lock=in-use", direct, got, through)
		}
		if _, err := os.Stat(direct + ".lock"); err != nil {
			t.Errorf("no lock file was created beside the real target %s: %v", direct, err)
		}
		if err := release(); err != nil {
			t.Errorf("releasing: %v", err)
		}
		if got := probeLock(t, direct, ""); got != "lock=free" {
			t.Errorf("a child naming the real target %s saw %s after release, want lock=free", direct, got)
		}
	})

	t.Run("a database name with a parent directory after a directory link", func(t *testing.T) {
		base := t.TempDir()
		realSub := filepath.Join(base, "real", "sub")
		if err := os.MkdirAll(realSub, 0o700); err != nil {
			t.Fatalf("creating the real directory: %v", err)
		}
		alias := filepath.Join(base, "alias")
		if err := os.Symlink(realSub, alias); err != nil {
			t.Fatalf("linking to the real directory: %v", err)
		}
		// Built without filepath.Join so the parent-directory component stays in
		// the name, as the kernel sees it after resolving alias.
		through := alias + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "y.db"
		direct := filepath.Join(base, "real", "y.db")

		release, err := sqlite.LockDatabase(through)
		if err != nil {
			t.Fatalf("LockDatabase(%q): %v", through, err)
		}
		t.Cleanup(func() { _ = release() })
		if got := probeLock(t, direct, ""); got != "lock=in-use" {
			t.Errorf("a child naming the real target %s saw %s while this process held it through %s, want lock=in-use", direct, got, through)
		}
		if _, err := os.Stat(direct + ".lock"); err != nil {
			t.Errorf("no lock file was created beside the real target %s: %v", direct, err)
		}
		if err := release(); err != nil {
			t.Errorf("releasing: %v", err)
		}
		if got := probeLock(t, direct, ""); got != "lock=free" {
			t.Errorf("a child naming the real target %s saw %s after release, want lock=free", direct, got)
		}
	})
}

// TestLockDatabaseResolvesRelativeNameFromPhysicalWorkingDirectory checks that a relative
// database name resolves from the real working directory rather than a logical $PWD reached
// through a symbolic link.
func TestLockDatabaseResolvesRelativeNameFromPhysicalWorkingDirectory(t *testing.T) {
	base := resolvedTempDir(t)
	realCwd := filepath.Join(base, "deep", "real")
	realX := filepath.Join(base, "deep", "x")
	logicalX := filepath.Join(base, "x")
	for _, dir := range []string{realCwd, realX, logicalX} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("creating %s: %v", dir, err)
		}
	}
	if err := os.Symlink(realCwd, filepath.Join(base, "link")); err != nil {
		t.Fatalf("linking to the working directory: %v", err)
	}
	t.Chdir(filepath.Join(base, "link"))

	release, err := sqlite.LockDatabase("../x/app.db")
	if err != nil {
		t.Fatalf("LockDatabase(%q): %v", "../x/app.db", err)
	}
	t.Cleanup(func() { _ = release() })
	if _, err := os.Stat(filepath.Join(realX, "app.db.lock")); err != nil {
		t.Errorf("no lock file was created beside the real target %s: %v", filepath.Join(realX, "app.db"), err)
	}
	if _, err := os.Stat(filepath.Join(logicalX, "app.db.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("LockDatabase created a lock file under the logical path %s: %v", logicalX, err)
	}
	if got := probeLock(t, filepath.Join(realX, "app.db"), ""); got != "lock=in-use" {
		t.Errorf("a child naming the real target saw %s while this process held the lock, want lock=in-use", got)
	}
	if err := release(); err != nil {
		t.Errorf("releasing: %v", err)
	}
	if got := probeLock(t, filepath.Join(realX, "app.db"), ""); got != "lock=free" {
		t.Errorf("a child naming the real target saw %s after release, want lock=free", got)
	}
}

// TestLockDatabaseRelativeNameSharesLockWithRealPath checks that a relative name resolved from
// a working directory entered through a symbolic link shares the lock with the real absolute
// path in the same process.
func TestLockDatabaseRelativeNameSharesLockWithRealPath(t *testing.T) {
	base := resolvedTempDir(t)
	realDir := filepath.Join(base, "deep", "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatalf("creating the real directory: %v", err)
	}
	if err := os.Symlink(realDir, filepath.Join(base, "link")); err != nil {
		t.Fatalf("linking to the working directory: %v", err)
	}
	t.Chdir(filepath.Join(base, "link"))

	first, err := sqlite.LockDatabase("app.db")
	if err != nil {
		t.Fatalf("LockDatabase(%q): %v", "app.db", err)
	}
	t.Cleanup(func() { _ = first() })
	second, err := sqlite.LockDatabase(filepath.Join(realDir, "app.db"))
	if err != nil {
		t.Fatalf("a second holder in the same process naming the real path failed: %v", err)
	}
	if err := second(); err != nil {
		t.Errorf("releasing the second holder: %v", err)
	}
	if got := probeLock(t, filepath.Join(realDir, "app.db"), ""); got != "lock=in-use" {
		t.Errorf("a child naming the real target saw %s while this process held the lock, want lock=in-use", got)
	}
	if err := first(); err != nil {
		t.Errorf("releasing the first holder: %v", err)
	}
	if got := probeLock(t, filepath.Join(realDir, "app.db"), ""); got != "lock=free" {
		t.Errorf("a child naming the real target saw %s after release, want lock=free", got)
	}
}

// TestLockDatabaseResolvesLinkTargetThroughDirectoryLinkAndParent checks that a symbolic link
// whose target walks through a directory link and then a parent-directory component locks beside
// the file the kernel opens, in both relative and absolute target forms.
func TestLockDatabaseResolvesLinkTargetThroughDirectoryLinkAndParent(t *testing.T) {
	for _, absolute := range []bool{false, true} {
		name := "a relative target"
		if absolute {
			name = "an absolute target"
		}
		t.Run(name, func(t *testing.T) {
			base := resolvedTempDir(t)
			deep := filepath.Join(base, "a", "b")
			if err := os.MkdirAll(deep, 0o700); err != nil {
				t.Fatalf("creating the target directory: %v", err)
			}
			if err := os.Symlink(deep, filepath.Join(base, "dl")); err != nil {
				t.Fatalf("linking dl to the target directory: %v", err)
			}
			target := "dl" + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "x.db"
			if absolute {
				target = base + string(os.PathSeparator) + target
			}
			link := filepath.Join(base, "link.db")
			if err := os.Symlink(target, link); err != nil {
				t.Fatalf("linking to %s: %v", target, err)
			}
			h := open(t, link)
			if err := h.Exec("CREATE TABLE t (id INTEGER)").Error; err != nil {
				t.Fatalf("creating the table through %s: %v", link, err)
			}
			kernel := filepath.Join(base, "a", "x.db")
			if _, err := os.Stat(kernel); err != nil {
				t.Fatalf("SQLite did not create %s: %v", kernel, err)
			}

			release, err := sqlite.LockDatabase(link)
			if err != nil {
				t.Fatalf("LockDatabase(%q): %v", link, err)
			}
			t.Cleanup(func() { _ = release() })
			if _, err := os.Stat(kernel + ".lock"); err != nil {
				t.Errorf("LockDatabase(%q) did not create %s beside the kernel target: %v", link, kernel+".lock", err)
			}
			if _, err := os.Stat(filepath.Join(base, "x.db.lock")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("LockDatabase(%q) created a lock beside the lexically cleaned target: %v", link, err)
			}
			if got := probeLock(t, kernel, ""); got != "lock=in-use" {
				t.Errorf("a child naming the kernel target saw %s while this process held the lock, want lock=in-use", got)
			}
			if err := release(); err != nil {
				t.Errorf("releasing: %v", err)
			}
			if got := probeLock(t, kernel, ""); got != "lock=free" {
				t.Errorf("a child naming the kernel target saw %s after release, want lock=free", got)
			}
		})
	}
}

// TestLockDatabaseResolvesLocatorSpellings checks that a driver query suffix, a file: URI and an
// escaped file: URI name resolve to the same lock path as the plain file.
func TestLockDatabaseResolvesLocatorSpellings(t *testing.T) {
	cases := []struct {
		name string
		base string
		dsn  func(string) string
	}{
		{
			name: "a plain path with a driver query suffix",
			base: "suffixed.db",
			dsn:  func(plain string) string { return plain + "?_pragma=foreign_keys(1)" },
		},
		{
			name: "a file: URI",
			base: "uri.db",
			dsn:  func(plain string) string { return "file:" + plain },
		},
		{
			name: "a file: URI with an escaped name",
			base: "escaped name.db",
			dsn:  func(plain string) string { return "file:" + strings.ReplaceAll(plain, " ", "%20") },
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			plain := filepath.Join(dir, c.base)
			dsn := c.dsn(plain)

			release, err := sqlite.LockDatabase(plain)
			if err != nil {
				t.Fatalf("LockDatabase(%q): %v", plain, err)
			}
			t.Cleanup(func() { _ = release() })
			if got := probeLock(t, dsn, ""); got != "lock=in-use" {
				t.Errorf("the child naming the file as %q saw %s, want lock=in-use", dsn, got)
			}
			if err = release(); err != nil {
				t.Errorf("releasing %q: %v", plain, err)
			}
			if got := probeLock(t, dsn, ""); got != "lock=free" {
				t.Errorf("the child naming the file as %q saw %s after release, want lock=free", dsn, got)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("reading the directory: %v", err)
			}
			if len(entries) != 1 || entries[0].Name() != c.base+".lock" {
				var names []string
				for _, entry := range entries {
					names = append(names, entry.Name())
				}
				t.Errorf("the directory holds %v, want only %s", names, c.base+".lock")
			}
		})
	}
}

// TestLockDatabaseTakesNoLockForNonWritableLocators checks that each locator naming nothing that
// can be locked returns a no-op release and creates no lock file.
func TestLockDatabaseTakesNoLockForNonWritableLocators(t *testing.T) {
	cases := []struct {
		name string
		dsn  func(dir string) string
	}{
		{"the empty locator", func(string) string { return "" }},
		{"the in-memory locator", func(string) string { return ":memory:" }},
		{"a shared in-memory locator", func(string) string { return "file::memory:?cache=shared" }},
		{"a mode=memory locator", func(dir string) string {
			return "file:" + filepath.Join(dir, "memory.db") + "?mode=memory"
		}},
		{"a mode=ro locator", func(dir string) string {
			return "file:" + filepath.Join(dir, "read-only.db") + "?mode=ro"
		}},
		{"a vfs=memdb locator", func(dir string) string {
			return "file:" + filepath.Join(dir, "memdb.db") + "?vfs=memdb"
		}},
		{"a plain path on vfs=memdb", func(dir string) string {
			return filepath.Join(dir, "plain-memdb.db") + "?vfs=memdb"
		}},
		{"a locator the package cannot parse", func(dir string) string {
			return "file:" + filepath.Join(dir, "refused.db") + "?mode=bogus"
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(base, "work")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatalf("creating the working directory: %v", err)
			}
			t.Chdir(dir)
			dsn := c.dsn(dir)
			release, err := sqlite.LockDatabase(dsn)
			if err != nil {
				t.Fatalf("LockDatabase(%q) gave %v, want no error", dsn, err)
			}
			if release == nil {
				t.Fatalf("LockDatabase(%q) returned a nil release", dsn)
			}
			if err = release(); err != nil {
				t.Errorf("the no-op release for %q gave %v", dsn, err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("reading the directory: %v", err)
			}
			if len(entries) != 0 {
				var names []string
				for _, entry := range entries {
					names = append(names, entry.Name())
				}
				t.Errorf("LockDatabase(%q) left %v in the directory, want nothing", dsn, names)
			}
			if _, err := os.Stat(dir + ".lock"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("LockDatabase(%q) created the lock file %s.lock, want none", dsn, dir)
			}
		})
	}
}

// TestLockDatabaseReadsTheImmutableParameter checks that a leading decimal number with any
// non-zero digit, on, yes and true make immutable true, and only true values keep the file from
// being locked.
func TestLockDatabaseReadsTheImmutableParameter(t *testing.T) {
	cases := []struct {
		name     string
		query    string
		lockable bool
	}{
		{"immutable=1", "?immutable=1", false},
		{"immutable=10", "?immutable=10", false},
		{"immutable=01", "?immutable=01", false},
		{"immutable=yes", "?immutable=yes", false},
		{"immutable=true", "?immutable=true", false},
		{"immutable=on", "?immutable=on", false},
		{"immutable=0", "?immutable=0", true},
		{"immutable=false", "?immutable=false", true},
		{"an earlier immutable=1 wins", "?immutable=1&immutable=0", false},
		{"an earlier immutable=0 wins", "?immutable=0&immutable=1", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			plain := filepath.Join(dir, "app.db")
			dsn := "file:" + plain + c.query
			release, err := sqlite.LockDatabase(dsn)
			if err != nil {
				t.Fatalf("LockDatabase(%q): %v", dsn, err)
			}
			if release == nil {
				t.Fatalf("LockDatabase(%q) returned a nil release", dsn)
			}
			t.Cleanup(func() { _ = release() })
			wantHeld, wantFree := "lock=free", "lock=free"
			if c.lockable {
				wantHeld = "lock=in-use"
			}
			if got := probeLock(t, dsn, ""); got != wantHeld {
				t.Errorf("the child naming %q saw %s, want %s when lockable=%v", dsn, got, wantHeld, c.lockable)
			}
			_, statErr := os.Stat(plain + ".lock")
			if c.lockable && statErr != nil {
				t.Errorf("LockDatabase(%q) did not create %s: %v", dsn, plain+".lock", statErr)
			}
			if !c.lockable && statErr == nil {
				t.Errorf("LockDatabase(%q) created %s for an immutable locator", dsn, plain+".lock")
			}
			if err = release(); err != nil {
				t.Errorf("releasing %q: %v", dsn, err)
			}
			if got := probeLock(t, dsn, ""); got != wantFree {
				t.Errorf("the child naming %q saw %s after release, want %s", dsn, got, wantFree)
			}
		})
	}
}

// TestLockDatabaseWrapsFailuresThatAreNotInUse checks that a failure resolving or creating the
// lock wraps its cause and does not wrap ErrDatabaseInUse.
func TestLockDatabaseWrapsFailuresThatAreNotInUse(t *testing.T) {
	t.Run("a missing directory", func(t *testing.T) {
		dir := t.TempDir()
		dsn := filepath.Join(dir, "missing", "app.db")
		release, err := sqlite.LockDatabase(dsn)
		if err == nil {
			if release != nil {
				_ = release()
			}
			t.Fatalf("LockDatabase(%q) succeeded in a directory that does not exist", dsn)
		}
		if errors.Is(err, sqlite.ErrDatabaseInUse) {
			t.Errorf("LockDatabase(%q) gave %v, want a failure that does not wrap ErrDatabaseInUse", dsn, err)
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("LockDatabase(%q) gave %v, want it to wrap the missing directory", dsn, err)
		}
	})

	t.Run("a symbolic link loop", func(t *testing.T) {
		dir := t.TempDir()
		first := filepath.Join(dir, "first.db")
		second := filepath.Join(dir, "second.db")
		if err := os.Symlink(filepath.Base(second), first); err != nil {
			t.Fatalf("linking to the second database path: %v", err)
		}
		if err := os.Symlink(filepath.Base(first), second); err != nil {
			t.Fatalf("linking back to the first database path: %v", err)
		}
		release, err := sqlite.LockDatabase(first)
		if err == nil {
			if release != nil {
				_ = release()
			}
			t.Fatalf("LockDatabase(%q) succeeded through a symbolic link loop", first)
		}
		if errors.Is(err, sqlite.ErrDatabaseInUse) {
			t.Errorf("LockDatabase(%q) gave %v, want a failure that does not wrap ErrDatabaseInUse", first, err)
		}
		if !strings.Contains(err.Error(), "too many symbolic links") {
			t.Errorf("LockDatabase(%q) gave %v, want an error saying there are too many symbolic links", first, err)
		}
	})

	t.Run("a lock file that cannot be created", func(t *testing.T) {
		dir := t.TempDir()
		dsn := filepath.Join(dir, "app.db")
		if err := os.Mkdir(dsn+".lock", 0o700); err != nil {
			t.Fatalf("creating a directory where the lock file belongs: %v", err)
		}
		release, err := sqlite.LockDatabase(dsn)
		if err == nil {
			if release != nil {
				_ = release()
			}
			t.Fatalf("LockDatabase(%q) succeeded with a directory at the lock path", dsn)
		}
		if errors.Is(err, sqlite.ErrDatabaseInUse) {
			t.Errorf("LockDatabase(%q) gave %v, want a failure that does not wrap ErrDatabaseInUse", dsn, err)
		}
		var pathErr *os.PathError
		if !errors.As(err, &pathErr) {
			t.Errorf("LockDatabase(%q) gave %v, want it to wrap the cause of the failed creation", dsn, err)
		}
	})

	t.Run("an unwritable directory", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can create files in a directory without write permission")
		}
		base := t.TempDir()
		dir := filepath.Join(base, "read-only")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("creating the read-only directory: %v", err)
		}
		dsn := filepath.Join(dir, "app.db")
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatalf("removing write permission from %s: %v", dir, err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

		release, err := sqlite.LockDatabase(dsn)
		if err == nil {
			if release != nil {
				_ = release()
			}
			t.Fatalf("LockDatabase(%q) succeeded in a directory without write permission", dsn)
		}
		if errors.Is(err, sqlite.ErrDatabaseInUse) {
			t.Errorf("LockDatabase(%q) gave %v, want a failure that does not wrap ErrDatabaseInUse", dsn, err)
		}
		if !errors.Is(err, os.ErrPermission) {
			t.Errorf("LockDatabase(%q) gave %v, want it to wrap a permission failure", dsn, err)
		}
		if _, statErr := os.Stat(dsn + ".lock"); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("stat on the lock file in the unwritable directory gave %v, want os.ErrNotExist", statErr)
		}
	})
}

// TestLockDatabaseSymlinkHopLimit checks the boundary of the symbolic-link hop bound: a chain of
// 40 links resolves and takes the lock, while a chain of 41 is refused without wrapping
// ErrDatabaseInUse.
func TestLockDatabaseSymlinkHopLimit(t *testing.T) {
	t.Run("40 hops resolve to the final name", func(t *testing.T) {
		dir := t.TempDir()
		first, target := makeSymlinkChain(t, dir, 40)
		release, err := sqlite.LockDatabase(first)
		if err != nil {
			t.Fatalf("LockDatabase(%q) through 40 symbolic links: %v", first, err)
		}
		t.Cleanup(func() { _ = release() })
		if _, err := os.Stat(target + ".lock"); err != nil {
			t.Errorf("LockDatabase(%q) did not create %s: %v", first, target+".lock", err)
		}
		if err := release(); err != nil {
			t.Errorf("releasing the lock taken through 40 links: %v", err)
		}
	})

	t.Run("41 hops fail", func(t *testing.T) {
		dir := t.TempDir()
		first, target := makeSymlinkChain(t, dir, 41)
		release, err := sqlite.LockDatabase(first)
		if err == nil {
			if release != nil {
				_ = release()
			}
			t.Fatalf("LockDatabase(%q) succeeded through 41 symbolic links", first)
		}
		if errors.Is(err, sqlite.ErrDatabaseInUse) {
			t.Errorf("LockDatabase(%q) gave %v, want a failure that does not wrap ErrDatabaseInUse", first, err)
		}
		if !strings.Contains(err.Error(), "too many symbolic links") {
			t.Errorf("LockDatabase(%q) gave %v, want an error saying there are too many symbolic links", first, err)
		}
		if _, statErr := os.Stat(target + ".lock"); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("LockDatabase(%q) created %s despite exceeding the hop bound: %v", first, target+".lock", statErr)
		}
	})
}

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolving the temporary directory: %v", err)
	}
	return base
}

func makeSymlinkChain(t *testing.T, dir string, hops int) (first, target string) {
	t.Helper()
	target = filepath.Join(dir, "target.db")
	next := filepath.Base(target)
	for i := hops; i >= 1; i-- {
		name := fmt.Sprintf("link%d.db", i)
		if err := os.Symlink(next, filepath.Join(dir, name)); err != nil {
			t.Fatalf("creating symbolic link %s -> %s: %v", name, next, err)
		}
		next = name
	}
	return filepath.Join(dir, "link1.db"), target
}

func resolvedDatabasePath(t *testing.T, file string) string {
	t.Helper()
	if resolved, err := filepath.EvalSymlinks(file); err == nil {
		return resolved
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(file))
	if err != nil {
		t.Fatalf("resolving the directory of %s: %v", file, err)
	}
	return filepath.Join(dir, filepath.Base(file))
}
