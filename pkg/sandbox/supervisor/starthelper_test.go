//go:build linux

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// startHelperEnv selects the role a re-executed test binary plays. When it is unset,
// TestStartHelperProcess returns at once and the test run goes on as usual.
const startHelperEnv = "SPEED_SUPERVISOR_START_HELPER_ROLE"

// startHelperRoles maps a role name to its body, which returns the exit code. Test files
// add their roles in an init function; this table is not the production dispatch table.
var startHelperRoles = map[string]func() int{
	"start-sleep": func() int {
		time.Sleep(time.Hour)
		return 0
	},
}

// TestStartHelperProcess is the entry point of a re-executed test binary. It never returns
// to the test framework when the role variable is set, so the framework prints nothing
// onto the child's standard streams.
func TestStartHelperProcess(t *testing.T) {
	role := os.Getenv(startHelperEnv)
	if role == "" {
		return
	}
	body, ok := startHelperRoles[role]
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown helper role %q\n", role)
		os.Exit(2)
	}
	os.Exit(body())
}

// startHelperOptions describes one helper process.
type startHelperOptions struct {
	// NewSession starts the process as the leader of a new session.
	NewSession bool
	// Marker is a whole NAME=value environment entry added to the process.
	Marker string
	// Env holds further NAME=value entries.
	Env []string
	// ExtraFiles become descriptors 3 and up in the process.
	ExtraFiles []*os.File
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
}

// startHelperProc is a running helper process.
type startHelperProc struct {
	Cmd  *exec.Cmd
	Pid  int
	opts startHelperOptions
	done chan struct{}
	once sync.Once
}

// startHelper starts the helper process with the given role and registers its cleanup.
func startHelper(t *testing.T, role string, opts startHelperOptions) *startHelperProc {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locate the test binary: %v", err)
	}
	cmd := exec.Command(exe, "-test.run=^TestStartHelperProcess$")
	cmd.Env = append(os.Environ(), startHelperEnv+"="+role)
	if opts.Marker != "" {
		cmd.Env = append(cmd.Env, opts.Marker)
	}
	cmd.Env = append(cmd.Env, opts.Env...)
	cmd.ExtraFiles = opts.ExtraFiles
	cmd.Stdin = opts.Stdin
	cmd.Stdout = opts.Stdout
	cmd.Stderr = opts.Stderr
	if opts.NewSession {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper %q: %v", role, err)
	}
	p := &startHelperProc{Cmd: cmd, Pid: cmd.Process.Pid, opts: opts, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() { p.Stop(t) })
	return p
}

// Stop kills the process and, when it leads a session, every process left in that
// session, then checks that none remains. It is safe to call more than once.
func (p *startHelperProc) Stop(t *testing.T) {
	t.Helper()
	p.once.Do(func() {
		deadline := time.Now().Add(coretest.Scale(10 * time.Second))
		for {
			if p.opts.NewSession {
				for _, pid := range startLiveMembers(p.Pid) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}
			_ = p.Cmd.Process.Kill()
			if p.opts.NewSession && len(startLiveMembers(p.Pid)) > 0 {
				if time.Now().After(deadline) {
					t.Errorf("session %d still has processes after cleanup", p.Pid)
					return
				}
				time.Sleep(10 * time.Millisecond)
				continue
			}
			break
		}
		select {
		case <-p.done:
		case <-time.After(coretest.Scale(10 * time.Second)):
			t.Errorf("helper process %d did not exit after being killed", p.Pid)
		}
	})
}

// startLiveMembers returns the processes of session sid that are not zombies.
func startLiveMembers(sid int) []int {
	all, err := wire.SessionMembers(sid, "")
	if err != nil {
		return nil
	}
	var live []int
	for _, pid := range all {
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			continue
		}
		end := strings.LastIndexByte(string(stat), ')')
		if end < 0 {
			continue
		}
		fields := strings.Fields(string(stat[end+1:]))
		if len(fields) > 0 && fields[0] == "Z" {
			continue
		}
		live = append(live, pid)
	}
	return live
}

// TestStartHelperRunsInNewSession checks that the test helper starts a process in a session of its
// own, makes its marker visible to session scans, and leaves no process of that session behind once
// stopped.
func TestStartHelperRunsInNewSession(t *testing.T) {
	marker := "SPEED_START_MARKER=" + t.Name()
	p := startHelper(t, "start-sleep", startHelperOptions{NewSession: true, Marker: marker})

	sid, err := unix.Getsid(p.Pid)
	if err != nil {
		t.Fatalf("getsid(%d): %v", p.Pid, err)
	}
	if sid != p.Pid {
		t.Fatalf("helper session = %d, want its own pid %d", sid, p.Pid)
	}
	if own, err := unix.Getsid(0); err != nil || own == sid {
		t.Fatalf("helper shares the test's session: own %d, helper %d, err %v", own, sid, err)
	}

	// The role is entered only after the process has started, so wait for the marker
	// to be visible instead of assuming the environment is already in place.
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for {
		members, err := wire.SessionMembers(p.Pid, marker)
		if err != nil {
			t.Fatalf("scan session members: %v", err)
		}
		if len(members) == 1 && members[0] == p.Pid {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("members of session %d with the marker = %v, want [%d]", p.Pid, members, p.Pid)
		}
		time.Sleep(10 * time.Millisecond)
	}

	p.Stop(t)
	if left := startLiveMembers(p.Pid); len(left) != 0 {
		t.Fatalf("processes left in session %d after cleanup: %v", p.Pid, left)
	}
	if err := syscall.Kill(p.Pid, 0); err == nil {
		t.Fatalf("helper process %d is still there after cleanup", p.Pid)
	}
}
