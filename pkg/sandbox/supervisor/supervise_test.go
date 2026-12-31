//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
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
	superviseTestEntry   = "start-supervise-entry"
	superviseTestRootEnv = "SPEED_SUPERVISE_TEST_ROOT"
	superviseTestIDEnv   = "SPEED_SUPERVISE_TEST_ID"
	superviseTestHoldEnv = "SPEED_SUPERVISE_TEST_HOLD"
	superviseTestMarkEnv = "SPEED_SUPERVISE_TEST_MARK"
)

// superviseTestSelfExec starts a copy of the test binary in the given helper role.
func superviseTestSelfExec(role string, attr *syscall.SysProcAttr) *exec.Cmd {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestStartHelperProcess$")
	cmd.Env = append(os.Environ(), startHelperEnv+"="+role)
	cmd.SysProcAttr = attr
	return cmd
}

func superviseTestTTYRole() int {
	winch := make(chan os.Signal, 4)
	signal.Notify(winch, syscall.SIGWINCH)
	_, termErr := unix.IoctlGetTermios(0, unix.TCGETS)
	fmt.Printf("isatty=%v\n", termErr == nil)
	pgrp, err := unix.IoctlGetInt(0, unix.TIOCGPGRP)
	fmt.Printf("foreground=%v\n", err == nil && pgrp == unix.Getpgrp())
	ws, _ := unix.IoctlGetWinsize(0, unix.TIOCGWINSZ)
	fmt.Printf("size=%dx%d\n", ws.Row, ws.Col)
	fmt.Fprintln(os.Stderr, "to-stderr")
	fmt.Println("ready")
	select {
	case <-winch:
	case <-time.After(coretest.Scale(time.Minute)):
		return 3
	}
	ws, _ = unix.IoctlGetWinsize(0, unix.TIOCGWINSZ)
	fmt.Printf("winch size=%dx%d\n", ws.Row, ws.Col)
	return 0
}

// The entry role is what the supervisor and the first process re-execute into; the other
// roles are the commands the tests run.
func init() {
	startHelperRoles[superviseTestEntry] = func() int {
		if hold := os.Getenv(superviseTestHoldEnv); hold != "" {
			superviseBeforeClaim = func() {
				for {
					if _, err := os.Lstat(hold); err != nil {
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
		}
		return dispatch(context.Background(), wire.Args(wire.SubRun, os.Getenv(superviseTestIDEnv)), invocation{
			Root: os.Getenv(superviseTestRootEnv), CommandID: os.Getenv(superviseTestIDEnv),
			Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		})
	}
	startHelperRoles["start-cmd-env"] = func() int {
		wd, _ := os.Getwd()
		fmt.Printf("cwd=%s\n", wd)
		for _, k := range []string{"SPEED_T_A", "SPEED_T_B", "SPEED_T_INHERIT", runRoleEnv} {
			fmt.Printf("%s=%s\n", k, os.Getenv(k))
		}
		fmt.Printf("marker=%s\n", os.Getenv(superviseMarkerName))
		return 0
	}
	startHelperRoles["start-cmd-stdin-read"] = func() int {
		link, _ := os.Readlink("/proc/self/fd/0")
		fmt.Printf("stdin=%s\nhello\n", link)
		data, _ := io.ReadAll(os.Stdin)
		fmt.Printf("bytes=%d data=%s\nafter\n", len(data), data)
		return 0
	}
	startHelperRoles["start-cmd-sleep"] = func() int {
		time.Sleep(time.Hour)
		return 0
	}
	startHelperRoles["start-cmd-ignore-term"] = func() int {
		signal.Ignore(syscall.SIGTERM)
		fmt.Println("ready")
		time.Sleep(time.Hour)
		return 0
	}
	startHelperRoles["start-sleep-ignore-term"] = func() int {
		signal.Ignore(syscall.SIGTERM)
		time.Sleep(time.Hour)
		return 0
	}
	startHelperRoles["start-cmd-tty"] = superviseTestTTYRole
	startHelperRoles["start-cmd-background"] = func() int {
		child := superviseTestSelfExec("start-sleep-ignore-term", nil)
		if err := child.Start(); err != nil {
			return 4
		}
		fmt.Printf("bg=%d\n", child.Process.Pid)
		return 0
	}
	startHelperRoles["start-cmd-escape"] = func() int {
		child := superviseTestSelfExec("start-sleep", &syscall.SysProcAttr{Setsid: true})
		if os.Getenv("SPEED_T_HOLD") == "1" {
			child.Stdout, child.Stderr = os.Stdout, os.Stderr
		}
		if err := child.Start(); err != nil {
			return 4
		}
		fmt.Printf("esc=%d\n", child.Process.Pid)
		return 0
	}
	startHelperRoles["start-cmd-flood"] = func() int {
		total, _ := strconv.Atoi(os.Getenv("SPEED_T_BYTES"))
		chunk := bytes.Repeat([]byte("x"), 64<<10)
		for total > 0 {
			n := min(total, len(chunk))
			if _, err := os.Stdout.Write(chunk[:n]); err != nil {
				return 5
			}
			total -= n
		}
		return 7
	}
	startHelperRoles["start-cmd-touch"] = func() int {
		_ = os.WriteFile(os.Getenv("SPEED_T_TOUCH"), nil, 0o600)
		return 0
	}
}

type superviseFixture struct {
	t       *testing.T
	root    string
	genPath string
	mark    string
}

func newSuperviseFixture(t *testing.T) *superviseFixture {
	t.Helper()
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	fx := &superviseFixture{t: t, root: t.TempDir(), genPath: filepath.Join(t.TempDir(), "generation"), mark: hex.EncodeToString(b[:])}
	if err := os.WriteFile(fx.genPath, wire.EncodeBoot(1), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { superviseTestKillMarked(t, fx.mark) })
	return fx
}

// superviseTestMarked returns the processes whose environment holds the mark entry.
func superviseTestMarked(entry string) []int {
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var pids []int
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		environ, err := os.ReadFile("/proc/" + d.Name() + "/environ")
		if err != nil {
			continue
		}
		if slices.Contains(strings.Split(string(environ), "\x00"), entry) {
			pids = append(pids, pid)
		}
	}
	return pids
}

// superviseTestKillMarked ends every process the test started, whichever session it is in,
// and checks that none remains.
func superviseTestKillMarked(t *testing.T, mark string) {
	t.Helper()
	entry := superviseTestMarkEnv + "=" + mark
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for {
		pids := superviseTestMarked(entry)
		if len(pids) == 0 {
			return
		}
		for _, pid := range pids {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if time.Now().After(deadline) {
			t.Errorf("processes %v of the test are still there after being killed", pids)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (fx *superviseFixture) cmdDir(id string) string { return wire.CommandDir(fx.root, id) }

func (fx *superviseFixture) config(id string) runConfig {
	exe, err := os.Executable()
	if err != nil {
		fx.t.Fatalf("locate the test binary: %v", err)
	}
	return runConfig{
		Root:           fx.root,
		GenerationPath: fx.genPath,
		Self: runSelf{Path: exe, Args: []string{"-test.run=^TestStartHelperProcess$"}, Env: []string{
			startHelperEnv + "=" + superviseTestEntry,
			superviseTestRootEnv + "=" + fx.root,
			superviseTestIDEnv + "=" + id,
			superviseTestMarkEnv + "=" + fx.mark,
		}},
		Sleep: func(time.Duration) {},
	}
}

// superviseTestRequest returns a request to run the test binary in the given helper role.
func superviseTestRequest(role string, env map[string]string) wire.RunRequest {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	e := map[string]string{startHelperEnv: role}
	maps.Copy(e, env)
	return wire.RunRequest{
		Generation:  1,
		Argv:        []string{exe, "-test.run=^TestStartHelperProcess$"},
		Env:         e,
		CancelGrace: coretest.Scale(300 * time.Millisecond),
		RecordLimit: 8 << 20,
	}
}

// run makes the call the manager makes and returns the response code.
func (fx *superviseFixture) run(id string, req wire.RunRequest) wire.Code {
	fx.t.Helper()
	var out, errb bytes.Buffer
	code := runExecute(context.Background(), fx.config(id), invocation{
		Root: fx.root, CommandID: id, Stdin: runTestRequest(fx.t, req, true), Stdout: &out, Stderr: &errb,
	})
	if code != 0 {
		fx.t.Fatalf("run exited %d, stderr %q", code, errb.String())
	}
	return runTestCode(fx.t, out.String())
}

func (fx *superviseFixture) start(id string, req wire.RunRequest) {
	fx.t.Helper()
	if code := fx.run(id, req); code != wire.CodeOK {
		fx.t.Fatalf("run answered %q", code)
	}
}

func (fx *superviseFixture) waitStatus(id string) wire.Status {
	fx.t.Helper()
	deadline := time.Now().Add(coretest.Scale(30 * time.Second))
	for {
		data, err := os.ReadFile(filepath.Join(fx.cmdDir(id), wire.StatusFile))
		if err == nil {
			st, err := wire.DecodeStatus(data)
			if err != nil {
				fx.t.Fatalf("decode status: %v", err)
			}
			return st
		}
		if time.Now().After(deadline) {
			fx.t.Fatalf("command %s wrote no status", id)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// stream returns what the command's segments of the named stream hold.
func (fx *superviseFixture) stream(id, name string) string {
	fx.t.Helper()
	dir := filepath.Join(fx.cmdDir(id), name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		fx.t.Fatalf("read %s: %v", name, err)
	}
	var out strings.Builder
	for _, e := range entries {
		if data, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
			out.Write(data)
		}
	}
	return out.String()
}

func (fx *superviseFixture) waitStream(id, name, want string) {
	fx.t.Helper()
	deadline := time.Now().Add(coretest.Scale(30 * time.Second))
	for !strings.Contains(fx.stream(id, name), want) {
		if time.Now().After(deadline) {
			fx.t.Fatalf("%s of %s never held %q; it holds %q", name, id, want, fx.stream(id, name))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (fx *superviseFixture) ctl(id string, req wire.CtlRequest) wire.CtlResponse {
	fx.t.Helper()
	return ctlServeCall(fx.t, fx.cmdDir(id), req)
}

func (fx *superviseFixture) proc(id string) wire.Proc {
	fx.t.Helper()
	data, err := os.ReadFile(filepath.Join(fx.cmdDir(id), wire.ProcFile))
	if err != nil {
		fx.t.Fatalf("read proc: %v", err)
	}
	p, err := wire.DecodeProc(data)
	if err != nil {
		fx.t.Fatalf("decode proc: %v", err)
	}
	return p
}

func superviseTestValue(output, name string) string {
	for line := range strings.SplitSeq(output, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), name+"="); ok {
			return v
		}
	}
	return ""
}

func superviseTestAlive(pid int) bool { return !finishProcessGone(pid) }

// TestSuperviseEnvAndDir checks that a supervised command runs in the requested working directory,
// or else the recorded one, with the inherited environment overridden by the request's, without the
// supervisor's role variable, and with a marker variable that the request cannot forge.
func TestSuperviseEnvAndDir(t *testing.T) {
	fx := newSuperviseFixture(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPEED_T_INHERIT", "inherited")
	t.Setenv("SPEED_T_A", "inherited")

	req := superviseTestRequest("start-cmd-env", map[string]string{
		"SPEED_T_A": "request", "SPEED_T_B": "b", superviseMarkerName: "forged",
	})
	req.Dir = dir
	fx.start("env-dir", req)
	st := fx.waitStatus("env-dir")
	if st.Reason != "exited" || st.ExitCode != 0 {
		t.Fatalf("status %+v", st)
	}
	out := fx.stream("env-dir", wire.StdoutDir)
	if got := superviseTestValue(out, "cwd"); got != dir {
		t.Errorf("working directory %q, want %q", got, dir)
	}
	if got := superviseTestValue(out, "SPEED_T_A"); got != "request" {
		t.Errorf("SPEED_T_A = %q, want the request's value", got)
	}
	if got := superviseTestValue(out, "SPEED_T_B"); got != "b" {
		t.Errorf("SPEED_T_B = %q", got)
	}
	if got := superviseTestValue(out, "SPEED_T_INHERIT"); got != "inherited" {
		t.Errorf("SPEED_T_INHERIT = %q, want the inherited value", got)
	}
	if got := superviseTestValue(out, runRoleEnv); got != "" {
		t.Errorf("the role variable reached the command: %q", got)
	}
	marker := fx.proc("env-dir").Marker
	if want := superviseMarkerName + "=" + superviseTestValue(out, "marker"); want != marker || strings.HasSuffix(marker, "=forged") {
		t.Errorf("marker in the environment %q, proc holds %q", want, marker)
	}

	workdir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fx.root, wire.WorkDirFile), []byte(workdir), 0o600); err != nil {
		t.Fatal(err)
	}
	fx.start("env-workdir", superviseTestRequest("start-cmd-env", nil))
	fx.waitStatus("env-workdir")
	if got := superviseTestValue(fx.stream("env-workdir", wire.StdoutDir), "cwd"); got != workdir {
		t.Errorf("working directory %q, want the one in workdir, %q", got, workdir)
	}
}

// TestSuperviseProcFindsLeader checks that the process record names the command's first process as
// the leader of its own session, and that scanning that session for the recorded marker finds
// exactly that process.
func TestSuperviseProcFindsLeader(t *testing.T) {
	fx := newSuperviseFixture(t)
	fx.start("proc", superviseTestRequest("start-cmd-sleep", nil))

	p := fx.proc("proc")
	sid, err := unix.Getsid(p.SessionID)
	if err != nil || sid != p.SessionID {
		t.Fatalf("session of %d is %d, %v; the first process should lead its own session", p.SessionID, sid, err)
	}
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for {
		members, err := wire.SessionMembers(p.SessionID, p.Marker)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Equal(members, []int{p.SessionID}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("members of session %d carrying the marker: %v, want only the first process", p.SessionID, members)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestSuperviseNullStdin checks that a command started without a standard input pipe reads end of
// file from /dev/null.
func TestSuperviseNullStdin(t *testing.T) {
	fx := newSuperviseFixture(t)
	fx.start("nullin", superviseTestRequest("start-cmd-stdin-read", nil))
	st := fx.waitStatus("nullin")
	out := fx.stream("nullin", wire.StdoutDir)
	if st.Reason != "exited" || st.ExitCode != 0 || superviseTestValue(out, "stdin") != "/dev/null" || !strings.Contains(out, "bytes=0 ") {
		t.Fatalf("status %+v, output %q; want a command that reads end of file from /dev/null", st, out)
	}
}

// TestSuperviseStdinPipe checks that a command started with a standard input pipe receives the
// bytes written through ctl input calls in order and sees end of file after a close.
func TestSuperviseStdinPipe(t *testing.T) {
	fx := newSuperviseFixture(t)
	req := superviseTestRequest("start-cmd-stdin-read", nil)
	req.Stdin = true
	fx.start("pipein", req)
	fx.waitStream("pipein", wire.StdoutDir, "hello")

	for _, chunk := range []string{"first ", "second"} {
		conn := ctlServeDial(t, fx.cmdDir("pipein"))
		ctlServeSendRequest(t, conn, wire.CtlRequest{Op: wire.CtlInput})
		ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindData, Payload: []byte(chunk)})
		ack := ctlServeReadFrame(t, conn)
		if n, err := wire.DecodeAck(ack.Payload); ack.Kind != wire.KindAck || err != nil || n != int64(len(chunk)) {
			t.Fatalf("ack %q %d %v for %q", byte(ack.Kind), n, err, chunk)
		}
		ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindEnd})
		if resp := ctlServeReadReply(t, conn, wire.CtlInput); resp.Code != wire.CodeOK || resp.Written != int64(len(chunk)) {
			t.Fatalf("input reply %+v", resp)
		}
	}
	if resp := fx.ctl("pipein", wire.CtlRequest{Op: wire.CtlClose}); resp.Code != wire.CodeOK {
		t.Fatalf("close answered %q", resp.Code)
	}
	st := fx.waitStatus("pipein")
	out := fx.stream("pipein", wire.StdoutDir)
	if st.Reason != "exited" || st.ExitCode != 0 || !strings.Contains(out, "bytes=12 data=first second") {
		t.Fatalf("status %+v, output %q", st, out)
	}
}

// TestSuperviseTerminal checks that a command started with a terminal runs in the foreground of a
// pseudo-terminal of the requested size that resizes on request, merges its output into stdout and
// refuses a close of the input.
func TestSuperviseTerminal(t *testing.T) {
	fx := newSuperviseFixture(t)
	req := superviseTestRequest("start-cmd-tty", nil)
	req.TTY = &wire.TTYSize{Rows: 24, Cols: 80}
	fx.start("tty", req)
	fx.waitStream("tty", wire.StdoutDir, "ready")

	if resp := fx.ctl("tty", wire.CtlRequest{Op: wire.CtlClose}); resp.Code != wire.CodeInvalid {
		t.Fatalf("close on a terminal answered %q, want invalid", resp.Code)
	}
	if resp := fx.ctl("tty", wire.CtlRequest{Op: wire.CtlResize, TTY: wire.TTYSize{Rows: 30, Cols: 100}}); resp.Code != wire.CodeOK {
		t.Fatalf("resize answered %q", resp.Code)
	}
	st := fx.waitStatus("tty")
	out := fx.stream("tty", wire.StdoutDir)
	for _, want := range []string{"isatty=true", "foreground=true", "size=24x80", "winch size=30x100", "to-stderr"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
	if st.Reason != "exited" || st.ExitCode != 0 || st.StderrLength != 0 || st.StdoutLength == 0 {
		t.Errorf("status %+v; want one stream, all in stdout", st)
	}
	if entries, _ := os.ReadDir(filepath.Join(fx.cmdDir("tty"), wire.StderrDir)); len(entries) != 0 {
		t.Errorf("the terminal command left %d stderr segments", len(entries))
	}
}

// TestSuperviseClaimTakenAbandons checks that a start whose claim was already taken is reported as
// abandoned, so its first process is ended and the command never runs, with no ctl socket and no
// status left behind.
func TestSuperviseClaimTakenAbandons(t *testing.T) {
	fx := newSuperviseFixture(t)
	const id = "taken"
	touched := filepath.Join(t.TempDir(), "ran")
	req := superviseTestRequest("start-cmd-touch", map[string]string{"SPEED_T_TOUCH": touched})
	created, err := runCreateCommandDir(fx.root, id, 1)
	if err != nil || !created {
		t.Fatalf("prepare command directory: %v, %v", created, err)
	}
	if outcome, err := persistCreateExclusive(filepath.Join(fx.cmdDir(id), wire.ClaimFile)); outcome != persistCreated || err != nil {
		t.Fatalf("pre-create claim: %v, %v", outcome, err)
	}
	cfg := fx.config(id)
	plan := runSupervisorPlan{Root: fx.root, CommandID: id, Dir: "/", Self: cfg.Self, Request: req}
	if err := runStartSupervisor(context.Background(), cfg.Self, plan); err != nil {
		t.Fatalf("an abandoned start should still be reported: %v", err)
	}

	p := fx.proc(id)
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for len(startLiveMembers(p.SessionID)) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the first process %d is still there after the start was abandoned", p.SessionID)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Lstat(filepath.Join(fx.cmdDir(id), wire.CtlSocket)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ctl socket after abandoning: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(fx.cmdDir(id), wire.StatusFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an abandoned start wrote a status: %v", err)
	}
	time.Sleep(coretest.Scale(200 * time.Millisecond))
	if _, err := os.Lstat(touched); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the command ran: %v", err)
	}
}

// TestSuperviseExitCodes127And126 checks that a command that cannot be executed ends with exit code
// 127 when the program is missing and 126 for every other cause, with the reason on standard error.
func TestSuperviseExitCodes127And126(t *testing.T) {
	fx := newSuperviseFixture(t)
	plain := filepath.Join(t.TempDir(), "plain")
	if err := os.WriteFile(plain, []byte("no interpreter line\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	noexec := filepath.Join(t.TempDir(), "noexec")
	if err := os.WriteFile(noexec, []byte("#!/bin/true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nointerp := filepath.Join(t.TempDir(), "nointerp")
	if err := os.WriteFile(nointerp, []byte("#!/nonexistent/interp\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		id   string
		argv []string
		dir  string
		code int
		text string
	}{
		{"absolute-missing", []string{"/nonexistent/program"}, "/", 127, "no such file"},
		{"path-missing", []string{"definitely-not-a-program"}, "/", 127, "definitely-not-a-program"},
		{"not-executable", []string{noexec}, "/", 126, "permission denied"},
		{"no-format", []string{plain}, "/", 126, "exec format error"},
		{"missing-interpreter", []string{nointerp}, "/", 126, "interpreter"},
		{"directory", []string{"/"}, "/", 126, "permission denied"},
		{"missing-workdir", []string{"/bin/true"}, filepath.Join(t.TempDir(), "absent"), 126, "working directory"},
	}
	for _, c := range cases {
		req := superviseTestRequest("start-cmd-sleep", nil)
		req.Argv, req.Env, req.Dir = c.argv, nil, c.dir
		fx.start(c.id, req)
	}
	for _, c := range cases {
		st := fx.waitStatus(c.id)
		msg := strings.ToLower(fx.stream(c.id, wire.StderrDir))
		if st.Reason != "exited" || st.ExitCode != c.code || !strings.Contains(msg, c.text) {
			t.Errorf("%s: status %+v, stderr %q; want exited with %d and %q", c.id, st, msg, c.code, c.text)
		}
	}
}

// TestSuperviseCancelAndTimeout checks that a cancel and a timeout end a command with the cancelled
// and timeout reasons by SIGTERM, and that a command that ignores SIGTERM is killed after the grace
// period.
func TestSuperviseCancelAndTimeout(t *testing.T) {
	fx := newSuperviseFixture(t)

	// A command that obeys SIGTERM ends long before this grace, so it costs nothing and keeps a
	// signal that reaches a still-starting command on a loaded runner from ending in SIGKILL.
	obeysTermGrace := coretest.Scale(10 * time.Second)

	req := superviseTestRequest("start-cmd-sleep", nil)
	req.CancelGrace = obeysTermGrace
	fx.start("cancel", req)
	if resp := fx.ctl("cancel", wire.CtlRequest{Op: wire.CtlCancel}); resp.Code != wire.CodeOK {
		t.Fatalf("cancel answered %q", resp.Code)
	}
	if st := fx.waitStatus("cancel"); st.Reason != "cancelled" || st.ExitCode != 128+int(syscall.SIGTERM) {
		t.Errorf("cancelled command: %+v", st)
	}

	req = superviseTestRequest("start-cmd-sleep", nil)
	req.Timeout = coretest.Scale(time.Second)
	req.CancelGrace = obeysTermGrace
	fx.start("timeout", req)
	if st := fx.waitStatus("timeout"); st.Reason != "timeout" || st.ExitCode != 128+int(syscall.SIGTERM) {
		t.Errorf("timed out command: %+v", st)
	}

	fx.start("stubborn", superviseTestRequest("start-cmd-ignore-term", nil))
	fx.waitStream("stubborn", wire.StdoutDir, "ready")
	fx.ctl("stubborn", wire.CtlRequest{Op: wire.CtlCancel})
	fx.ctl("stubborn", wire.CtlRequest{Op: wire.CtlCancel})
	if st := fx.waitStatus("stubborn"); st.Reason != "cancelled" || st.ExitCode != 128+int(syscall.SIGKILL) {
		t.Errorf("command that ignores SIGTERM: %+v", st)
	}
}

// TestSuperviseClearsSession checks that a command's status appears only after the processes it
// left in its session have been ended.
func TestSuperviseClearsSession(t *testing.T) {
	fx := newSuperviseFixture(t)
	fx.start("clears", superviseTestRequest("start-cmd-background", nil))
	st := fx.waitStatus("clears")
	if st.Reason != "exited" || st.ExitCode != 0 {
		t.Fatalf("status %+v", st)
	}
	if left := startLiveMembers(fx.proc("clears").SessionID); len(left) != 0 {
		t.Errorf("status exists while processes %v are still in the session", left)
	}
	bg, err := strconv.Atoi(superviseTestValue(fx.stream("clears", wire.StdoutDir), "bg"))
	if err != nil {
		t.Fatalf("background pid: %v", err)
	}
	if superviseTestAlive(bg) {
		t.Errorf("background process %d outlived the command", bg)
	}
}

func superviseTestEscape(t *testing.T, fx *superviseFixture, id, hold string) int {
	t.Helper()
	fx.start(id, superviseTestRequest("start-cmd-escape", map[string]string{"SPEED_T_HOLD": hold}))
	st := fx.waitStatus(id)
	if st.Reason != "exited" || st.ExitCode != 0 {
		t.Fatalf("status %+v", st)
	}
	esc, err := strconv.Atoi(superviseTestValue(fx.stream(id, wire.StdoutDir), "esc"))
	if err != nil {
		t.Fatalf("escaped pid: %v", err)
	}
	return esc
}

// TestSuperviseSetsidSurvives checks that a process that has moved to a session of its own outlives
// the command, because only the command's session is cleared.
func TestSuperviseSetsidSurvives(t *testing.T) {
	fx := newSuperviseFixture(t)
	esc := superviseTestEscape(t, fx, "escape", "0")
	if !superviseTestAlive(esc) {
		t.Fatalf("process %d that left the session did not survive the command", esc)
	}
	if sid, err := unix.Getsid(esc); err != nil || sid == fx.proc("escape").SessionID {
		t.Fatalf("escaped process is in session %d (%v), the command's is %d", sid, err, fx.proc("escape").SessionID)
	}
}

// TestSuperviseEscapedWriterDoesNotBlock checks that a process outside the command's session that
// keeps the output pipe open does not stop the command from finishing.
func TestSuperviseEscapedWriterDoesNotBlock(t *testing.T) {
	fx := newSuperviseFixture(t)
	esc := superviseTestEscape(t, fx, "writer", "1")
	if !superviseTestAlive(esc) {
		t.Fatalf("the process holding the output pipe is gone: %d", esc)
	}
}

// TestSuperviseUnreadOutputDoesNotBlock checks that a command that writes more output than the
// record may hold, with nobody reading it, still runs to its end, counts every byte and keeps no
// more than the record limit.
func TestSuperviseUnreadOutputDoesNotBlock(t *testing.T) {
	fx := newSuperviseFixture(t)
	const total = 5 << 20
	req := superviseTestRequest("start-cmd-flood", map[string]string{"SPEED_T_BYTES": strconv.Itoa(total)})
	req.RecordLimit = 2 * wire.SegmentSize
	fx.start("flood", req)
	st := fx.waitStatus("flood")
	if st.Reason != "exited" || st.ExitCode != 7 || st.StdoutLength != total || st.StderrLength != 0 {
		t.Fatalf("status %+v; want exit 7 with %d bytes counted on stdout", st, total)
	}
	var kept int64
	entries, err := os.ReadDir(filepath.Join(fx.cmdDir("flood"), wire.StdoutDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		kept += info.Size()
	}
	if kept > req.RecordLimit {
		t.Errorf("the record holds %d bytes, over its limit of %d", kept, req.RecordLimit)
	}
}

// TestSuperviseNoOutputAndDiscard checks that a command run without output capture stores no
// segments but counts its output, and that discarding a running command's output deletes the stored
// segments, stops storing more and keeps counting.
func TestSuperviseNoOutputAndDiscard(t *testing.T) {
	fx := newSuperviseFixture(t)

	req := superviseTestRequest("start-cmd-flood", map[string]string{"SPEED_T_BYTES": "1000"})
	req.NoOutput = true
	fx.start("quiet", req)
	st := fx.waitStatus("quiet")
	if st.StdoutLength != 1000 || st.ExitCode != 7 {
		t.Errorf("no-output status %+v", st)
	}
	if entries, _ := os.ReadDir(filepath.Join(fx.cmdDir("quiet"), wire.StdoutDir)); len(entries) != 0 {
		t.Errorf("a no-output command left %d segments", len(entries))
	}

	req = superviseTestRequest("start-cmd-stdin-read", nil)
	req.Stdin = true
	fx.start("discard", req)
	fx.waitStream("discard", wire.StdoutDir, "hello")
	before := int64(len(fx.stream("discard", wire.StdoutDir)))
	if resp := fx.ctl("discard", wire.CtlRequest{Op: wire.CtlDiscard}); resp.Code != wire.CodeOK {
		t.Fatalf("discard answered %q", resp.Code)
	}
	if entries, _ := os.ReadDir(filepath.Join(fx.cmdDir("discard"), wire.StdoutDir)); len(entries) != 0 {
		t.Fatalf("%d segments left after discard", len(entries))
	}
	fx.ctl("discard", wire.CtlRequest{Op: wire.CtlClose})
	st = fx.waitStatus("discard")
	if entries, _ := os.ReadDir(filepath.Join(fx.cmdDir("discard"), wire.StdoutDir)); len(entries) != 0 {
		t.Errorf("%d segments written after discard", len(entries))
	}
	if st.StdoutLength <= before {
		t.Errorf("status %+v; the length should still count what was discarded and what came after", st)
	}
}

// TestSuperviseCtlWaitsForClaim checks that a request arriving on the ctl socket before the start
// has taken its claim is held unanswered until the claim exists and is then served, here a cancel
// that ends the command as cancelled.
func TestSuperviseCtlWaitsForClaim(t *testing.T) {
	fx := newSuperviseFixture(t)
	const id = "waits"
	hold := filepath.Join(t.TempDir(), "hold")
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := fx.config(id)
	cfg.Self.Env = append(cfg.Self.Env, superviseTestHoldEnv+"="+hold)
	stdin := runTestRequest(t, superviseTestRequest("start-cmd-sleep", nil), true)
	done := make(chan int, 1)
	go func() {
		var out, errb bytes.Buffer
		done <- runExecute(context.Background(), cfg, invocation{
			Root: fx.root, CommandID: id, Stdin: stdin, Stdout: &out, Stderr: &errb,
		})
	}()

	sock := filepath.Join(fx.cmdDir(id), wire.CtlSocket)
	deadline := time.Now().Add(coretest.Scale(30 * time.Second))
	for {
		if info, err := os.Lstat(sock); err == nil && info.Mode()&os.ModeSocket != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the ctl socket never appeared")
		}
		time.Sleep(5 * time.Millisecond)
	}
	conn := ctlServeDial(t, fx.cmdDir(id))
	ctlServeSendRequest(t, conn, wire.CtlRequest{Op: wire.CtlCancel})
	ctlServeSendFrame(t, conn, wire.Frame{Kind: wire.KindEnd})

	_ = conn.SetReadDeadline(time.Now().Add(coretest.Scale(300 * time.Millisecond)))
	var one [1]byte
	_, err := conn.Read(one[:])
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("the request was answered before the claim: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(fx.cmdDir(id), wire.ClaimFile)); err == nil {
		t.Fatal("claim exists while the start is held")
	}

	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	if resp := ctlServeReadReply(t, conn, wire.CtlCancel); resp.Code != wire.CodeOK {
		t.Fatalf("reply %+v", resp)
	}
	if _, err := os.Lstat(filepath.Join(fx.cmdDir(id), wire.ClaimFile)); err != nil {
		t.Fatalf("claim missing after the reply: %v", err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("run exited %d", code)
		}
	case <-time.After(coretest.Scale(30 * time.Second)):
		t.Fatal("run did not return")
	}
	if st := fx.waitStatus(id); st.Reason != "cancelled" {
		t.Errorf("status %+v, want the cancel that was queued", st)
	}
}
