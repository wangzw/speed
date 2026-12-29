package wire

import (
	"bufio"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
)

const (
	sessionHelperRole   = "SPEED_WIRE_SESSION_HELPER"
	sessionHelperMarker = "SPEED_WIRE_SESSION_MARKER"
)

// TestMain runs the suite, or one of the two roles a re-executed test binary plays in
// TestSessionMembers: "leader" starts a "member" without the marker and reports its pid,
// and both wait for standard input to close.
func TestMain(m *testing.M) {
	switch os.Getenv(sessionHelperRole) {
	case "leader":
		env := slices.DeleteFunc(os.Environ(), func(e string) bool {
			return strings.HasPrefix(e, sessionHelperMarker+"=") || strings.HasPrefix(e, sessionHelperRole+"=")
		})
		member := exec.Command(os.Args[0], "-test.run=^$")
		member.Env = append(env, sessionHelperRole+"=member")
		member.Stdin = os.Stdin
		if err := member.Start(); err != nil {
			os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Stdout.WriteString(strconv.Itoa(member.Process.Pid) + "\n")
		_, _ = os.Stdin.Read(make([]byte, 1))
		_ = member.Wait()
		os.Exit(0)
	case "member":
		_, _ = os.Stdin.Read(make([]byte, 1))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestSessionMembers checks that the members of a process session are found by session leader,
// optionally narrowed to processes whose environment holds an exact marker, and that the test
// process is not among them.
func TestSessionMembers(t *testing.T) {
	const marker = sessionHelperMarker + "=alpha"
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), sessionHelperRole+"=leader", marker)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatalf("starting a process in a new session: %v", err)
	}
	leader := cmd.Process.Pid
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	line := make(chan string, 1)
	go func() {
		s, _ := bufio.NewReader(stdout).ReadString('\n')
		line <- s
	}()
	var member int
	select {
	case s := <-line:
		member, err = strconv.Atoi(strings.TrimSpace(s))
		if err != nil {
			t.Fatalf("member pid %q: %v", s, err)
		}
	case <-time.After(coretest.Scale(20 * time.Second)):
		t.Fatal("the helper did not report the member's pid")
	}

	all, err := SessionMembers(leader, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []int{leader, member}
	slices.Sort(all)
	slices.Sort(want)
	if !slices.Equal(all, want) {
		t.Fatalf("members without marker = %v, want %v", all, want)
	}

	marked, err := SessionMembers(leader, marker)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(marked, []int{leader}) {
		t.Fatalf("members with marker = %v, want [%d]", marked, leader)
	}

	for _, other := range []string{sessionHelperMarker + "=alph", sessionHelperMarker + "=alphab", "X" + marker} {
		got, err := SessionMembers(leader, other)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("marker %q matched %v, want none", other, got)
		}
	}

	if slices.Contains(all, os.Getpid()) {
		t.Fatalf("the test process %d is in the new session's members %v", os.Getpid(), all)
	}
}

// TestParseStatSession checks that the session number is read from a process stat line whatever the
// process name holds, and that a malformed line is an error.
func TestParseStatSession(t *testing.T) {
	cases := []struct {
		name, stat string
		want       int
		wantErr    bool
	}{
		{"plain", "12 (sleep) S 1 12 12 0 -1 4194560", 12, false},
		{"name with space and parenthesis", "34 (a b) c) S 1 34 77 0 -1 0", 77, false},
		{"name that looks like fields", "5 (x) S 1 1 1 1) R 9 9 99 0", 99, false},
		{"no parenthesis", "12 sleep S 1 12 12", 0, true},
		{"too few fields", "12 (sleep) S 1 12", 0, true},
		{"session not a number", "12 (sleep) S 1 12 zz 0", 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseStatSession([]byte(c.stat))
			if (err != nil) != c.wantErr || got != c.want {
				t.Fatalf("parseStatSession(%q) = %d, %v; want %d, error=%v", c.stat, got, err, c.want, c.wantErr)
			}
		})
	}
}
