//go:build linux

package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestGateExitCodeForErrno checks that a program that cannot be found maps to exit code 127 and
// every other failure to start it maps to 126.
func TestGateExitCodeForErrno(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"missing file", syscall.ENOENT, 127},
		{"missing path component", syscall.ENOTDIR, 127},
		{"missing file in a path error", &os.PathError{Op: "exec", Path: "/x", Err: syscall.ENOENT}, 127},
		{"permission", syscall.EACCES, 126},
		{"not an executable format", syscall.ENOEXEC, 126},
		{"directory", syscall.EISDIR, 126},
		{"too many links", syscall.ELOOP, 126},
		{"argument list too long", syscall.E2BIG, 126},
		{"not permitted", syscall.EPERM, 126},
		{"text busy", syscall.ETXTBSY, 126},
		{"not an errno", errors.New("other"), 126},
		{"missing interpreter", errGateNoInterpreter, 126},
	}
	for _, c := range cases {
		if got := gateExitCodeForErrno(c.err); got != c.want {
			t.Errorf("%s: exit code %d, want %d", c.name, got, c.want)
		}
	}
}

// TestGateExecReportsCause checks that a failed exec gives exit code 126 or 127 and a one-line
// message naming the cause, whether a missing working directory, a missing program, a missing
// interpreter or a permission error.
func TestGateExecReportsCause(t *testing.T) {
	// gateExec changes the process's directory; t.Chdir restores it afterwards.
	t.Chdir(t.TempDir())
	missing := filepath.Join(t.TempDir(), "absent")
	run := func(spec runLeaderSpec, execErr error) (code int, stderr string, execCalled bool) {
		var buf bytes.Buffer
		code = gateExec(spec, &buf, func(string, []string, []string) error {
			execCalled = true
			return execErr
		})
		return code, buf.String(), execCalled
	}

	code, msg, called := run(runLeaderSpec{Argv: []string{"/bin/prog"}, Dir: missing}, nil)
	if code != 126 || called || !strings.Contains(msg, "working directory") || strings.Count(msg, "\n") != 1 {
		t.Errorf("missing directory: code %d, exec called %v, stderr %q; want 126, not called, one line", code, called, msg)
	}

	code, msg, called = run(runLeaderSpec{Argv: []string{"/bin/prog"}, Dir: "/"}, syscall.ENOENT)
	if code != 127 || !called || !strings.Contains(msg, "/bin/prog") || strings.Count(msg, "\n") != 1 {
		t.Errorf("missing program: code %d, exec called %v, stderr %q; want 127 and one line naming it", code, called, msg)
	}

	// execve reports ENOENT for a file that is there when its interpreter or loader is not.
	present := filepath.Join(t.TempDir(), "script")
	if err := os.WriteFile(present, []byte("#!/nonexistent/interp\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, msg, called = run(runLeaderSpec{Argv: []string{present}, Dir: "/"}, syscall.ENOENT)
	if code != 126 || !called || !strings.Contains(msg, "interpreter") || strings.Count(msg, "\n") != 1 {
		t.Errorf("missing interpreter: code %d, exec called %v, stderr %q; want 126 and one line naming the interpreter", code, called, msg)
	}

	code, msg, _ = run(runLeaderSpec{Argv: []string{"/bin/prog"}, Dir: "/"}, syscall.EACCES)
	if code != 126 || !strings.Contains(msg, "permission denied") {
		t.Errorf("not runnable: code %d, stderr %q; want 126 and the cause", code, msg)
	}

	code, _, called = run(runLeaderSpec{Argv: []string{"definitely-not-a-program"}, Dir: "/", Env: []string{"PATH=" + t.TempDir()}}, nil)
	if code != 127 || called {
		t.Errorf("program missing from PATH: code %d, exec called %v; want 127, not called", code, called)
	}
}

// TestGatePathLookup checks that the program is looked up on the PATH of the command's own
// environment, taking the first runnable file, skipping directories, reporting a permission error
// only when nothing runnable exists, and not searching a name that contains a slash.
func TestGatePathLookup(t *testing.T) {
	plain, runnable, runnable2 := t.TempDir(), t.TempDir(), t.TempDir()
	write := func(dir, name string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/true\n"), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write(plain, "tool", 0o644)
	want := write(runnable, "tool", 0o755)
	write(runnable2, "tool", 0o755)
	if err := os.Mkdir(filepath.Join(plain, "dirtool"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(runnable, "dirtool", 0o755)

	env := func(path string) []string { return []string{"OTHER=1", "PATH=" + path} }

	t.Run("first runnable entry wins over a file that is not runnable", func(t *testing.T) {
		got, err := gateLookPath("tool", env(plain+":"+runnable+":"+runnable2))
		if err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	})
	t.Run("a directory of that name is skipped", func(t *testing.T) {
		got, err := gateLookPath("dirtool", env(plain+":"+runnable))
		if err != nil || got != filepath.Join(runnable, "dirtool") {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("only a file that is not runnable is a permission error", func(t *testing.T) {
		if _, err := gateLookPath("tool", env(plain)); !errors.Is(err, syscall.EACCES) {
			t.Fatalf("error %v, want EACCES", err)
		}
	})
	t.Run("nothing found", func(t *testing.T) {
		if _, err := gateLookPath("absent", env(plain+":"+runnable)); !errors.Is(err, syscall.ENOENT) {
			t.Fatalf("error %v, want ENOENT", err)
		}
	})
	t.Run("a name with a slash is not searched", func(t *testing.T) {
		got, err := gateLookPath("sub/tool", env(runnable))
		if err != nil || got != "sub/tool" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("the last PATH entry of the environment is the one used", func(t *testing.T) {
		got, err := gateLookPath("tool", []string{"PATH=" + plain, "PATH=" + runnable})
		if err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	})
	t.Run("an environment without PATH uses the default, not the caller's PATH", func(t *testing.T) {
		own := t.TempDir()
		name := "gate-" + rand.Text()
		write(own, name, 0o755)
		t.Setenv("PATH", own)
		if got, err := gateLookPath(name, []string{"OTHER=1"}); !errors.Is(err, syscall.ENOENT) {
			t.Fatalf("got %q, %v; want ENOENT", got, err)
		}
	})
}
