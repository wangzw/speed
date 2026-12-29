//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

const (
	idleRootEnv       = "SPEED_IDLE_TEST_ROOT"
	idleGenerationEnv = "SPEED_IDLE_TEST_GENERATION"
)

func init() {
	startHelperRoles["idle-serve"] = func() int {
		return idleServe(context.Background(), os.Getenv(idleRootEnv), os.Getenv(idleGenerationEnv), os.Stderr)
	}
}

type idleFixture struct {
	root, generation string
}

func idleNewFixture(t *testing.T, generation string) idleFixture {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, wire.CommandsDir), 0o755); err != nil {
		t.Fatal(err)
	}
	gen := filepath.Join(t.TempDir(), "generation")
	if generation != "" {
		persistWrite(t, gen, generation)
	}
	return idleFixture{root: root, generation: gen}
}

// command makes a command directory; boot "" writes no boot file.
func (f idleFixture) command(t *testing.T, id, boot string) string {
	t.Helper()
	dir := wire.CommandDir(f.root, id)
	for _, d := range []string{dir, filepath.Join(dir, wire.StdoutDir), filepath.Join(dir, wire.StderrDir)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if boot != "" {
		persistWrite(t, filepath.Join(dir, wire.BootFile), boot)
	}
	return dir
}

func (f idleFixture) settle(t *testing.T) string {
	t.Helper()
	var stderr bytes.Buffer
	idleSettle(f.root, f.generation, &stderr)
	return stderr.String()
}

func idleReadStatus(t *testing.T, dir string) (wire.Status, bool) {
	t.Helper()
	p, err := os.ReadFile(filepath.Join(dir, wire.StatusFile))
	if os.IsNotExist(err) {
		return wire.Status{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := wire.DecodeStatus(p)
	if err != nil {
		t.Fatalf("decode status: %v", err)
	}
	return s, true
}

func idleExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// TestIdleWritesWorkDir checks that idle records its working directory in the record directory at
// start-up, where the later calls read it.
func TestIdleWritesWorkDir(t *testing.T) {
	f := idleNewFixture(t, "3")
	f.settle(t)
	want, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(f.root, wire.WorkDirFile))
	if err != nil || string(got) != want {
		t.Fatalf("workdir = %q, %v; want %q", got, err, want)
	}
	if dir, found := persistReadWorkDir(f.root); !found || dir != want {
		t.Fatalf("persistReadWorkDir = %q, %v", dir, found)
	}
}

// TestIdleMarksPreviousBootLost checks that at start-up idle settles every unfinished command of an
// earlier boot as lost, whether or not it had been claimed, and claims the unclaimed ones so a late
// start cannot run them.
func TestIdleMarksPreviousBootLost(t *testing.T) {
	for _, claimed := range []bool{false, true} {
		f := idleNewFixture(t, "5")
		dir := f.command(t, "old", "4")
		if claimed {
			persistWrite(t, filepath.Join(dir, wire.ClaimFile), "")
		}
		if msg := f.settle(t); msg != "" {
			t.Fatalf("claimed=%v: diagnostics %q", claimed, msg)
		}
		if !idleExists(filepath.Join(dir, wire.ClaimFile)) {
			t.Errorf("claimed=%v: claim missing", claimed)
		}
		if s, ok := idleReadStatus(t, dir); !ok || s.Reason != "lost" {
			t.Errorf("claimed=%v: status = %+v, %v", claimed, s, ok)
		}
	}
}

// TestIdleLostStatusFields checks that the lost status idle writes has no exit code, no OOM flag, a
// UTC finish time of now, and output lengths computed from the command's valid segments only.
func TestIdleLostStatusFields(t *testing.T) {
	f := idleNewFixture(t, "2")
	dir := f.command(t, "c1", "1")
	out := filepath.Join(dir, wire.StdoutDir)
	persistWrite(t, filepath.Join(out, wire.SegmentName(0)), "aaaa")
	persistWrite(t, filepath.Join(out, wire.SegmentName(4)), "bbb")
	persistWrite(t, filepath.Join(out, "not-a-segment"), strings.Repeat("x", 100))
	empty := f.command(t, "c2", "1")

	before := time.Now().Add(-time.Second)
	f.settle(t)
	after := time.Now().Add(time.Second)

	s, ok := idleReadStatus(t, dir)
	if !ok {
		t.Fatal("no status")
	}
	if s.Reason != "lost" || s.ExitCode != 0 || s.OOMKilled {
		t.Errorf("status = %+v", s)
	}
	if s.StdoutLength != 7 || s.StderrLength != 0 {
		t.Errorf("lengths = %d, %d; want 7, 0", s.StdoutLength, s.StderrLength)
	}
	if s.FinishedAt.Location() != time.UTC || s.FinishedAt.Before(before) || s.FinishedAt.After(after) {
		t.Errorf("FinishedAt = %v, want UTC within [%v, %v]", s.FinishedAt, before, after)
	}
	if e, _ := idleReadStatus(t, empty); e.StdoutLength != 0 || e.StderrLength != 0 {
		t.Errorf("no segments: lengths %d, %d", e.StdoutLength, e.StderrLength)
	}
}

// TestIdleLeavesCurrentAndUnbooted checks that idle leaves alone commands of the current boot, of a
// later boot, and those whose boot record is missing or malformed.
func TestIdleLeavesCurrentAndUnbooted(t *testing.T) {
	f := idleNewFixture(t, "5")
	same := f.command(t, "same", "5")
	newer := f.command(t, "newer", "6")
	noBoot := f.command(t, "noboot", "")
	badBoot := f.command(t, "badboot", "4\n")
	for _, d := range []string{same, newer, noBoot, badBoot} {
		f.settle(t)
		if idleExists(filepath.Join(d, wire.StatusFile)) || idleExists(filepath.Join(d, wire.ClaimFile)) {
			t.Errorf("%s was touched", filepath.Base(d))
		}
	}
}

// TestIdleKeepsExistingStatus checks that idle keeps the status of a command that already finished
// and creates no claim for it.
func TestIdleKeepsExistingStatus(t *testing.T) {
	f := idleNewFixture(t, "5")
	dir := f.command(t, "done", "1")
	want := wire.EncodeStatus(wire.Status{Reason: "exited", ExitCode: 3, FinishedAt: time.Unix(1, 0)})
	if err := os.WriteFile(filepath.Join(dir, wire.StatusFile), want, 0o600); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	got, err := os.ReadFile(filepath.Join(dir, wire.StatusFile))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("status changed: %q, %v", got, err)
	}
	if idleExists(filepath.Join(dir, wire.ClaimFile)) {
		t.Error("claim created for a finished command")
	}
}

// TestIdleWithoutGeneration checks that without a boot generation idle examines no command, reports
// it in one newline-terminated diagnostic line, still writes the working directory, and adds a
// separate line if that fails.
func TestIdleWithoutGeneration(t *testing.T) {
	f := idleNewFixture(t, "")
	dir := f.command(t, "old", "1")
	msg := f.settle(t)
	if !strings.HasSuffix(msg, "\n") || strings.Count(msg, "\n") != 1 {
		t.Errorf("diagnostic for the missing generation is %q, want one line ending in a newline", msg)
	}
	if idleExists(filepath.Join(dir, wire.StatusFile)) {
		t.Error("command examined without a generation")
	}
	if !idleExists(filepath.Join(f.root, wire.WorkDirFile)) {
		t.Error("workdir not written")
	}

	// A workdir that cannot be written adds its own diagnostic, on a line of its own.
	f2 := idleNewFixture(t, "")
	if err := os.Mkdir(filepath.Join(f2.root, wire.WorkDirFile), 0o755); err != nil {
		t.Fatal(err)
	}
	msg = f2.settle(t)
	lines := strings.SplitAfter(msg, "\n")
	if len(lines) != 3 || lines[2] != "" {
		t.Fatalf("diagnostics %q, want two lines each ending in a newline", msg)
	}
	for _, line := range lines[:2] {
		if !strings.HasPrefix(line, "idle: ") {
			t.Errorf("diagnostic line %q does not start with %q", line, "idle: ")
		}
	}
}

// TestIdleSkipsHostileEntries checks that idle ignores symbolic links, plain files and
// non-canonical names in the commands directory and still settles the valid commands after them.
func TestIdleSkipsHostileEntries(t *testing.T) {
	f := idleNewFixture(t, "5")
	commands := filepath.Join(f.root, wire.CommandsDir)
	target := f.command(t, "elsewhere", "1")
	if err := os.Rename(target, filepath.Join(f.root, "elsewhere")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.root, "elsewhere"), filepath.Join(commands, "link")); err != nil {
		t.Fatal(err)
	}
	persistWrite(t, filepath.Join(commands, "file"), "x")
	bad := f.command(t, "bad name", "1")
	good := f.command(t, "good", "1")

	f.settle(t)

	if idleExists(filepath.Join(f.root, "elsewhere", wire.StatusFile)) {
		t.Error("symbolic link to a command directory was followed")
	}
	if idleExists(filepath.Join(bad, wire.StatusFile)) {
		t.Error("entry with a non-canonical name was marked")
	}
	if _, ok := idleReadStatus(t, good); !ok {
		t.Error("valid command after hostile entries was not marked")
	}
}

// TestIdleKeepsWaitingAndStopsOnSIGTERM checks that after its start-up work idle keeps running as
// the instance's main process until it receives SIGTERM, and then exits.
func TestIdleKeepsWaitingAndStopsOnSIGTERM(t *testing.T) {
	f := idleNewFixture(t, "5")
	dir := f.command(t, "old", "1")
	p := startHelper(t, "idle-serve", startHelperOptions{
		NewSession: true,
		Env:        []string{idleRootEnv + "=" + f.root, idleGenerationEnv + "=" + f.generation},
	})

	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for !idleExists(filepath.Join(dir, wire.StatusFile)) {
		if time.Now().After(deadline) {
			t.Fatal("idle did not finish its start-up work")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(coretest.Scale(500 * time.Millisecond))
	if err := syscall.Kill(p.Pid, 0); err != nil {
		t.Fatalf("idle is gone before SIGTERM: %v", err)
	}
	if err := syscall.Kill(p.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
	case <-time.After(coretest.Scale(10 * time.Second)):
		t.Fatal("idle did not exit after SIGTERM")
	}
}
