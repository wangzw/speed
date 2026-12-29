//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

const (
	runTestID       = "cmd-1"
	runTestModeEnv  = "SPEED_RUN_TEST_MODE"
	runTestIDEnv    = "SPEED_RUN_TEST_ID"
	runTestRootEnv  = "SPEED_RUN_TEST_ROOT"
	runTestGenEnv   = "SPEED_RUN_TEST_GENERATION"
	runTestStarted  = "started"
	runTestAbandon  = "abandon"
	runTestSilent   = "silent"
	runTestEntry    = "start-run-entry"
	runTestCaller   = "start-run-caller"
	runTestSecret   = "TOPSECRET-4417"
	runTestPlanFile = ".plan"
	runTestPidFile  = ".pid"
)

// The stand-in supervisor writes what it received and its pid next to the record directory,
// then behaves as the mode says. It is reached through the real run handler, which sees the
// role variable.
func init() {
	startHelperRoles[runTestEntry] = func() int {
		runSupervisorBody = func(ctx context.Context, plan runSupervisorPlan, report func(runReport)) int {
			data, _ := json.Marshal(plan)
			base := filepath.Join(plan.Root, plan.CommandID)
			_ = os.WriteFile(base+runTestPlanFile, data, 0o600)
			_ = os.WriteFile(base+runTestPidFile, []byte(strconv.Itoa(os.Getpid())), 0o600)
			switch os.Getenv(runTestModeEnv) {
			case runTestStarted:
				report(runReportStarted)
				select {
				case <-ctx.Done():
				case <-time.After(time.Hour):
				}
			case runTestAbandon:
				report(runReportAbandoned)
			}
			return 0
		}
		return dispatch(context.Background(), wire.Args(wire.SubRun, os.Getenv(runTestIDEnv)), invocation{
			Root: os.Getenv(runTestRootEnv), Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		})
	}
	startHelperRoles[runTestCaller] = func() int {
		exe, err := os.Executable()
		if err != nil {
			return 3
		}
		return runExecute(context.Background(), runTestConfig(exe, os.Getenv(runTestRootEnv),
			os.Getenv(runTestGenEnv), os.Getenv(runTestModeEnv), os.Getenv(runTestIDEnv)), invocation{
			Root: os.Getenv(runTestRootEnv), CommandID: os.Getenv(runTestIDEnv),
			Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		})
	}
}

func runTestConfig(exe, root, genPath, mode, id string) runConfig {
	return runConfig{
		Root:           root,
		GenerationPath: genPath,
		Self: runSelf{Path: exe, Args: []string{"-test.run=^TestStartHelperProcess$"}, Env: []string{
			startHelperEnv + "=" + runTestEntry, runTestModeEnv + "=" + mode, runTestIDEnv + "=" + id, runTestRootEnv + "=" + root,
		}},
		Sleep: func(time.Duration) {},
	}
}

type runFixture struct {
	root, genPath string
	cfg           runConfig
}

func newRunFixture(t *testing.T, mode string, generation int64) runFixture {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locate the test binary: %v", err)
	}
	root := t.TempDir()
	genPath := filepath.Join(t.TempDir(), "generation")
	if generation >= 0 {
		if err := os.WriteFile(genPath, wire.EncodeBoot(generation), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := runFixture{root: root, genPath: genPath, cfg: runTestConfig(exe, root, genPath, mode, runTestID)}
	t.Cleanup(func() { runTestKillSupervisor(t, root, runTestID) })
	return f
}

// runTestKillSupervisor ends the stand-in supervisor's session, if it started one, and
// reports a process that is still alive when the wait for it runs out.
func runTestKillSupervisor(t *testing.T, root, id string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, id+runTestPidFile))
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil {
		return
	}
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for {
		members := startLiveMembers(pid)
		if len(members) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("session %d still has processes %v after cleanup", pid, members)
			return
		}
		for _, m := range members {
			_ = syscall.Kill(m, syscall.SIGKILL)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func runTestRequest(t *testing.T, req wire.RunRequest, end bool) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	p, err := wire.EncodeHeader(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := wire.WriteFrame(&buf, wire.Frame{Kind: wire.KindHeader, Payload: p}); err != nil {
		t.Fatal(err)
	}
	if end {
		if err := wire.WriteFrame(&buf, wire.Frame{Kind: wire.KindEnd}); err != nil {
			t.Fatal(err)
		}
	}
	return &buf
}

func runTestValidRequest(generation int64) wire.RunRequest {
	return wire.RunRequest{
		Generation:  generation,
		Argv:        []string{"/bin/true"},
		CancelGrace: time.Second,
		RecordLimit: 1 << 20,
	}
}

type runResult struct {
	code           int
	stdout, stderr string
}

func (f runFixture) run(t *testing.T, stdin io.Reader) runResult {
	t.Helper()
	var out, errb bytes.Buffer
	code := runExecute(context.Background(), f.cfg, invocation{
		Root: f.root, CommandID: runTestID, Stdin: stdin, Stdout: &out, Stderr: &errb,
	})
	return runResult{code, out.String(), errb.String()}
}

// runTestCode decodes a response written by run: a header, then an end frame.
func runTestCode(t *testing.T, stdout string) wire.Code {
	t.Helper()
	r := strings.NewReader(stdout)
	h, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || h.Kind != wire.KindHeader {
		t.Fatalf("response header: %v, kind %q", err, h.Kind)
	}
	var resp wire.RunResponse
	if err := wire.DecodeMessage(h.Payload, &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if e, err := wire.ReadFrame(r, wire.MaxHeaderPayload); err != nil || e.Kind != wire.KindEnd {
		t.Fatalf("response end frame: %v, kind %q", err, e.Kind)
	}
	if r.Len() != 0 {
		t.Fatalf("%d bytes after the end frame", r.Len())
	}
	return resp.Code
}

func runTestPlan(t *testing.T, root string) runSupervisorPlan {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, runTestID+runTestPlanFile))
	if err != nil {
		t.Fatalf("the supervisor wrote no plan: %v", err)
	}
	var plan runSupervisorPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

func runTestSpawned(root string) bool {
	_, err := os.Stat(filepath.Join(root, runTestID+runTestPlanFile))
	return err == nil
}

// TestRunRejectsStaleGeneration checks that a run call carrying a boot generation older than the
// current one is answered stale-generation without creating anything or starting a supervisor,
// while the current or a newer generation is accepted.
func TestRunRejectsStaleGeneration(t *testing.T) {
	f := newRunFixture(t, runTestStarted, 5)
	res := f.run(t, runTestRequest(t, runTestValidRequest(4), true))
	if res.code != 0 || runTestCode(t, res.stdout) != wire.CodeStaleGeneration {
		t.Fatalf("exit %d, stdout %q, stderr %q: want stale-generation", res.code, res.stdout, res.stderr)
	}
	if _, err := os.Lstat(filepath.Join(f.root, wire.CommandsDir)); !os.IsNotExist(err) {
		t.Fatalf("a stale call created the commands directory: %v", err)
	}
	if runTestSpawned(f.root) {
		t.Fatal("a stale call started a supervisor")
	}
	for _, generation := range []int64{5, 6} {
		f := newRunFixture(t, runTestStarted, 5)
		res := f.run(t, runTestRequest(t, runTestValidRequest(generation), true))
		if res.code != 0 || runTestCode(t, res.stdout) != wire.CodeOK || !runTestSpawned(f.root) {
			t.Fatalf("generation %d: exit %d, stdout %q, stderr %q", generation, res.code, res.stdout, res.stderr)
		}
	}
}

// TestRunExistingDirectoryIsNoop checks that a run call for a command whose directory already
// exists answers ok without starting a supervisor or changing the directory.
func TestRunExistingDirectoryIsNoop(t *testing.T) {
	f := newRunFixture(t, runTestStarted, 1)
	if err := os.MkdirAll(wire.CommandDir(f.root, runTestID), 0o750); err != nil {
		t.Fatal(err)
	}
	res := f.run(t, runTestRequest(t, runTestValidRequest(1), true))
	if res.code != 0 || runTestCode(t, res.stdout) != wire.CodeOK {
		t.Fatalf("exit %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
	}
	if runTestSpawned(f.root) {
		t.Fatal("run started a supervisor for a command whose directory existed")
	}
	entries, err := os.ReadDir(wire.CommandDir(f.root, runTestID))
	if err != nil || len(entries) != 0 {
		t.Fatalf("the existing directory was changed: %v, %v", entries, err)
	}
}

// TestRunCreatesStreamDirectoriesAndBoot checks that a run call creates the stdout and stderr
// directories and a boot record with the generation read from the file, with or without a terminal,
// and leaves the claim to the supervisor.
func TestRunCreatesStreamDirectoriesAndBoot(t *testing.T) {
	for _, tty := range []*wire.TTYSize{nil, {Rows: 24, Cols: 80}} {
		f := newRunFixture(t, runTestAbandon, 7)
		req := runTestValidRequest(9)
		req.TTY = tty
		res := f.run(t, runTestRequest(t, req, true))
		if res.code != 0 || runTestCode(t, res.stdout) != wire.CodeOK {
			t.Fatalf("exit %d, stdout %q, stderr %q", res.code, res.stdout, res.stderr)
		}
		dir := wire.CommandDir(f.root, runTestID)
		for _, name := range []string{wire.StdoutDir, wire.StderrDir} {
			info, err := os.Lstat(filepath.Join(dir, name))
			if err != nil || !info.IsDir() {
				t.Fatalf("tty %v: stream directory %s: %v", tty, name, err)
			}
		}
		boot, err := os.ReadFile(filepath.Join(dir, wire.BootFile))
		if err != nil {
			t.Fatal(err)
		}
		if g, ok := wire.DecodeBoot(boot); !ok || g != 7 {
			t.Fatalf("boot = %q, want the generation read from the file (7)", boot)
		}
		if _, err := os.Lstat(filepath.Join(dir, wire.ClaimFile)); !os.IsNotExist(err) {
			t.Fatalf("run made the claim: %v", err)
		}
	}
}

// TestRunResolvesWorkDir checks that the command's working directory is the one in the request,
// else the one recorded in the workdir file, else the root directory when that record is not an
// absolute path.
func TestRunResolvesWorkDir(t *testing.T) {
	tests := []struct {
		name, dir, workdir, want string
		write                    bool
	}{
		{"request dir wins", "/given", "/mirror", "/given", true},
		{"workdir file", "", "/mirror", "/mirror", true},
		{"relative content", "", "mirror", "/", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunFixture(t, runTestAbandon, 1)
			if tc.write {
				if err := os.WriteFile(filepath.Join(f.root, wire.WorkDirFile), []byte(tc.workdir), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			req := runTestValidRequest(1)
			req.Dir = tc.dir
			res := f.run(t, runTestRequest(t, req, true))
			if res.code != 0 {
				t.Fatalf("exit %d, stderr %q", res.code, res.stderr)
			}
			if got := runTestPlan(t, f.root).Dir; got != tc.want {
				t.Fatalf("dir = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRunWaitsForWorkDir checks that a run call without a working directory polls for the workdir
// file for a bounded time, uses it when it appears and falls back to the root directory when it
// does not.
func TestRunWaitsForWorkDir(t *testing.T) {
	for _, appearsAfter := range []int{3, 0} {
		f := newRunFixture(t, runTestAbandon, 1)
		sleeps := 0
		var slept time.Duration
		f.cfg.Sleep = func(d time.Duration) {
			sleeps++
			slept += d
			if appearsAfter > 0 && sleeps == appearsAfter {
				_ = os.WriteFile(filepath.Join(f.root, wire.WorkDirFile), []byte("/late"), 0o600)
			}
		}
		res := f.run(t, runTestRequest(t, runTestValidRequest(1), true))
		if res.code != 0 {
			t.Fatalf("exit %d, stderr %q", res.code, res.stderr)
		}
		plan := runTestPlan(t, f.root)
		if appearsAfter > 0 {
			if plan.Dir != "/late" || sleeps != appearsAfter {
				t.Fatalf("dir %q after %d polls, want /late after %d", plan.Dir, sleeps, appearsAfter)
			}
			continue
		}
		if plan.Dir != "/" || slept != runWorkDirWait {
			t.Fatalf("dir %q after waiting %v, want / after %v", plan.Dir, slept, runWorkDirWait)
		}
	}
}

// TestRunAnswersOKOnReport checks that a run call answers ok once the supervisor reports that it
// started or abandoned the command.
func TestRunAnswersOKOnReport(t *testing.T) {
	for _, mode := range []string{runTestStarted, runTestAbandon} {
		f := newRunFixture(t, mode, 1)
		res := f.run(t, runTestRequest(t, runTestValidRequest(1), true))
		if res.code != 0 || runTestCode(t, res.stdout) != wire.CodeOK {
			t.Fatalf("mode %s: exit %d, stdout %q, stderr %q", mode, res.code, res.stdout, res.stderr)
		}
	}
}

// TestRunMissingReportIsCallFailure checks that a supervisor that exits without reporting fails the
// run call with no frames, leaving the boot record and no claim.
func TestRunMissingReportIsCallFailure(t *testing.T) {
	f := newRunFixture(t, runTestSilent, 1)
	res := f.run(t, runTestRequest(t, runTestValidRequest(1), true))
	if res.code != 1 || res.stdout != "" {
		t.Fatalf("exit %d, stdout %q: want 1 and no frames", res.code, res.stdout)
	}
	if _, err := os.Lstat(filepath.Join(wire.CommandDir(f.root, runTestID), wire.BootFile)); err != nil {
		t.Fatalf("boot is missing: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(wire.CommandDir(f.root, runTestID), wire.ClaimFile)); !os.IsNotExist(err) {
		t.Fatalf("a claim exists: %v", err)
	}
}

// TestRunCallFailuresHideRequest checks that every way a run call can fail leaves standard error
// with one line that holds no request content and starts no supervisor.
func TestRunCallFailuresHideRequest(t *testing.T) {
	secretReq := runTestValidRequest(1)
	secretReq.Argv = []string{"/bin/" + runTestSecret, runTestSecret}
	secretReq.Dir = "/" + runTestSecret
	secretReq.Env = map[string]string{"NAME": runTestSecret}

	badEnv := secretReq
	badEnv.Env = map[string]string{"A=" + runTestSecret: "v"}

	garbage := &bytes.Buffer{}
	_ = wire.WriteFrame(garbage, wire.Frame{Kind: wire.KindHeader, Payload: []byte(`{"argv":["` + runTestSecret + `"],`)})

	tests := []struct {
		name       string
		generation int64
		stdin      io.Reader
	}{
		{"generation unreadable", -1, runTestRequest(t, secretReq, true)},
		{"header undecodable", 1, garbage},
		{"no end frame", 1, runTestRequest(t, secretReq, false)},
		{"validation failure", 1, runTestRequest(t, badEnv, true)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunFixture(t, runTestStarted, tc.generation)
			res := f.run(t, tc.stdin)
			if res.code != 1 || res.stdout != "" {
				t.Fatalf("exit %d, stdout %q: want 1 and no frames", res.code, res.stdout)
			}
			if res.stderr == "" || strings.Contains(res.stderr, runTestSecret) {
				t.Fatalf("stderr %q: want a line without request content", res.stderr)
			}
			if runTestSpawned(f.root) {
				t.Fatal("a failed call started a supervisor")
			}
		})
	}
	t.Run("supervisor silent", func(t *testing.T) {
		f := newRunFixture(t, runTestSilent, 1)
		res := f.run(t, runTestRequest(t, secretReq, true))
		if res.code != 1 || strings.Contains(res.stderr, runTestSecret) || res.stderr == "" {
			t.Fatalf("exit %d, stderr %q", res.code, res.stderr)
		}
	})
}

// TestRunRequestStaysOffArgsAndEnv checks that the request reaches the supervisor through its plan
// and never through its command line or environment, where other processes could read it.
func TestRunRequestStaysOffArgsAndEnv(t *testing.T) {
	f := newRunFixture(t, runTestStarted, 1)
	req := runTestValidRequest(1)
	req.Argv = []string{"/opt/" + runTestSecret + "/prog", "--flag=" + runTestSecret}
	req.Dir = "/work/" + runTestSecret
	req.Env = map[string]string{"SECRET_NAME_" + runTestSecret: "value-" + runTestSecret}
	res := f.run(t, runTestRequest(t, req, true))
	if res.code != 0 {
		t.Fatalf("exit %d, stderr %q", res.code, res.stderr)
	}
	plan := runTestPlan(t, f.root)
	if plan.Dir != req.Dir || len(plan.Request.Argv) != 2 || plan.Request.Env["SECRET_NAME_"+runTestSecret] == "" {
		t.Fatalf("the plan did not carry the request: %+v", plan)
	}
	data, err := os.ReadFile(filepath.Join(f.root, runTestID+runTestPidFile))
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(string(data))
	for _, name := range []string{"cmdline", "environ"} {
		content, err := os.ReadFile("/proc/" + pid + "/" + name)
		if err != nil {
			t.Fatalf("read %s of the supervisor: %v", name, err)
		}
		if strings.Contains(string(content), runTestSecret) {
			t.Fatalf("/proc/%s/%s holds request content: %q", pid, name, content)
		}
	}
}

// TestRunDetachesFromCaller checks that the supervisor started by a run call does not hold the
// caller's pipes, so the caller can finish, and that it keeps running in a session of its own.
func TestRunDetachesFromCaller(t *testing.T) {
	f := newRunFixture(t, runTestStarted, 1)
	var out, errb bytes.Buffer
	p := startHelper(t, runTestCaller, startHelperOptions{
		Env: []string{
			runTestModeEnv + "=" + runTestStarted, runTestIDEnv + "=" + runTestID,
			runTestRootEnv + "=" + f.root, runTestGenEnv + "=" + f.genPath,
		},
		Stdin:  runTestRequest(t, runTestValidRequest(1), true),
		Stdout: &out,
		Stderr: &errb,
	})
	// The caller's Wait returns only once its standard output reached the end, which
	// holds only if the supervisor did not inherit the pipe.
	select {
	case <-p.done:
	case <-time.After(coretest.Scale(20 * time.Second)):
		t.Fatalf("the caller did not finish with its output closed; stderr %q", errb.String())
	}
	if code := p.Cmd.ProcessState.ExitCode(); code != 0 {
		t.Fatalf("caller exit %d, stderr %q", code, errb.String())
	}
	if c := runTestCode(t, out.String()); c != wire.CodeOK {
		t.Fatalf("code %q", c)
	}

	data, err := os.ReadFile(filepath.Join(f.root, runTestID+runTestPidFile))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil {
		t.Fatal(err)
	}
	if err = syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the supervisor is gone after the caller exited: %v", err)
	}
	sid, err := unix.Getsid(pid)
	own, _ := unix.Getsid(0)
	if err != nil || sid != pid || sid == own {
		t.Fatalf("supervisor session %d (err %v), pid %d, test session %d: want its own session", sid, err, pid, own)
	}
}

// TestRunSupervisorEntryReports checks that the supervisor entry point decodes its plan, hands it
// to the body, passes the body's first report on to the caller and returns the body's exit code,
// and that an unusable plan fails without running the body.
func TestRunSupervisorEntryReports(t *testing.T) {
	plan := runSupervisorPlan{Root: "/r", CommandID: "c", Dir: "/d", Request: runTestValidRequest(1)}
	payload, err := wire.EncodeHeader(plan)
	if err != nil {
		t.Fatal(err)
	}
	var reportBuf bytes.Buffer
	var got runSupervisorPlan
	code := runSupervisorMain(context.Background(), func(_ context.Context, p runSupervisorPlan, report func(runReport)) int {
		got = p
		report(runReportStarted)
		report(runReportAbandoned)
		return 7
	}, io.NopCloser(bytes.NewReader(payload)), runTestNopWriteCloser{&reportBuf}, io.Discard)
	if code != 7 || got.Dir != "/d" || got.CommandID != "c" || reportBuf.String() != "S" {
		t.Fatalf("code %d, plan %+v, report %q", code, got, reportBuf.String())
	}

	called := false
	reportBuf.Reset()
	code = runSupervisorMain(context.Background(), func(context.Context, runSupervisorPlan, func(runReport)) int {
		called = true
		return 0
	}, io.NopCloser(strings.NewReader(`{"bad":1}`)), runTestNopWriteCloser{&reportBuf}, io.Discard)
	if code != 1 || called || reportBuf.Len() != 0 {
		t.Fatalf("an unusable plan: code %d, body called %v, report %q", code, called, reportBuf.String())
	}
}

// TestRunLeaderEntryWaitsForRelease checks that the leader entry point runs the command only after
// the release byte arrives and fails without running it when the input ends before that.
func TestRunLeaderEntryWaitsForRelease(t *testing.T) {
	spec := runLeaderSpec{Argv: []string{"a", "b"}, Env: []string{"K=V"}, Dir: "/w"}
	var released bytes.Buffer
	if err := runSendLeaderSpec(&released, spec); err != nil {
		t.Fatal(err)
	}
	withoutRelease := bytes.NewReader(released.Bytes())
	if err := runReleaseLeader(&released); err != nil {
		t.Fatal(err)
	}

	var got runLeaderSpec
	code := runLeaderMain(func(s runLeaderSpec) int { got = s; return 126 }, io.NopCloser(&released), io.Discard)
	if code != 126 || len(got.Argv) != 2 || got.Env[0] != "K=V" || got.Dir != "/w" {
		t.Fatalf("code %d, spec %+v", code, got)
	}

	called := false
	code = runLeaderMain(func(runLeaderSpec) int { called = true; return 0 }, io.NopCloser(withoutRelease), io.Discard)
	if code != 1 || called {
		t.Fatalf("without a release: code %d, body called %v", code, called)
	}
}

type runTestNopWriteCloser struct{ io.Writer }

func (runTestNopWriteCloser) Close() error { return nil }
