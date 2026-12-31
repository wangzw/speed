package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"testing"
)

// modeCall records one call of a stand-in mode.
type modeCall struct {
	called bool
	args   []string
	inv    invocation
}

func (c *modeCall) handler(code int) handler {
	return func(_ context.Context, args []string, inv invocation) int {
		c.called = true
		c.args = args
		c.inv = inv
		return code
	}
}

// TestRunDispatchesServe checks that a first argument of "serve" calls the serve mode with the
// arguments after it and the same invocation, and returns its exit code.
func TestRunDispatchesServe(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want []string
	}{
		"bare":           {[]string{"serve"}, []string{}},
		"with arguments": {[]string{"serve", "-v", "serve"}, []string{"-v", "serve"}},
	} {
		var fetch, serve modeCall
		inv := invocation{ConfPath: "/opt/helper.conf", Stdin: bytes.NewReader(nil), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
		code := run(context.Background(), tc.args, inv, fetch.handler(11), serve.handler(22))
		if code != 22 {
			t.Errorf("%s: exit code = %d, want the serve mode's 22", name, code)
		}
		if fetch.called {
			t.Errorf("%s: the fetch mode was called", name)
		}
		if !serve.called {
			t.Fatalf("%s: the serve mode was not called", name)
		}
		if !slices.Equal(serve.args, tc.want) {
			t.Errorf("%s: serve arguments = %q, want %q", name, serve.args, tc.want)
		}
		if serve.inv != inv {
			t.Errorf("%s: serve invocation = %+v, want %+v", name, serve.inv, inv)
		}
	}
}

// TestRunDispatchesFetch checks that every other argument list, including an empty one and one
// with "serve" in second place, calls the fetch mode with all the arguments and returns its exit
// code.
func TestRunDispatchesFetch(t *testing.T) {
	for name, args := range map[string][]string{
		"no arguments":     nil,
		"empty list":       {},
		"empty argument":   {""},
		"get":              {"get"},
		"serve second":     {"get", "serve"},
		"serve upper case": {"Serve"},
		"serve prefix":     {"server"},
	} {
		var fetch, serve modeCall
		inv := invocation{ConfPath: "/opt/helper.conf", Stdin: bytes.NewReader(nil), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
		code := run(context.Background(), args, inv, fetch.handler(11), serve.handler(22))
		if code != 11 {
			t.Errorf("%s: exit code = %d, want the fetch mode's 11", name, code)
		}
		if serve.called {
			t.Errorf("%s: the serve mode was called", name)
		}
		if !fetch.called {
			t.Fatalf("%s: the fetch mode was not called", name)
		}
		if !slices.Equal(fetch.args, args) {
			t.Errorf("%s: fetch arguments = %q, want %q", name, fetch.args, args)
		}
		if fetch.inv != inv {
			t.Errorf("%s: fetch invocation = %+v, want %+v", name, fetch.inv, inv)
		}
	}
}

// TestConfPathBesideExecutable checks that the configuration file's path is the executable's
// path followed by ".conf", for a stand-in and for the running test binary, and that a failure to
// locate the executable is returned.
func TestConfPathBesideExecutable(t *testing.T) {
	got, err := confPath(func() (string, error) { return "/usr/local/bin/helper", nil })
	if err != nil || got != "/usr/local/bin/helper.conf" {
		t.Errorf("confPath = %q, %v; want /usr/local/bin/helper.conf", got, err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	got, err = confPath(os.Executable)
	if err != nil || got != exe+".conf" {
		t.Errorf("confPath(os.Executable) = %q, %v; want %q", got, err, exe+".conf")
	}

	failure := errors.New("no executable")
	if got, err = confPath(func() (string, error) { return "", failure }); !errors.Is(err, failure) || got != "" {
		t.Errorf("confPath on failure = %q, %v; want an empty path and %v", got, err, failure)
	}
}

// TestExitCodes checks the two exit codes the helper's callers rely on.
func TestExitCodes(t *testing.T) {
	if exitFailure != 1 || exitUnreachable != 75 {
		t.Errorf("exitFailure = %d and exitUnreachable = %d, want 1 and 75", exitFailure, exitUnreachable)
	}
}
