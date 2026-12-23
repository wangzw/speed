package coretest

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const (
	earlyCallEnv            = "SPEED_CORETEST_EARLY_CALL"
	earlyCallVarPrefix      = "var:"
	earlyCallInitPrefix     = "init:"
	earlyCallTestMainPrefix = "testmain:"
	earlyCallParsedPrefix   = "parsed:"
)

// earlyCallBound is the probe hook for a bound computed during package-level variable
// initialisation, selected only in a child process.
var earlyCallBound = runEarlyCall(os.Getenv(earlyCallEnv), earlyCallVarPrefix)

func runEarlyCall(selection, positionPrefix string) time.Duration {
	if !strings.HasPrefix(selection, positionPrefix) {
		return 0
	}
	return callEarly(strings.TrimPrefix(selection, positionPrefix))
}

// init is the probe hook for a bound computed inside an init function, selected only in a child
// process.
func init() {
	selection := os.Getenv(earlyCallEnv)
	if strings.HasPrefix(selection, earlyCallInitPrefix) {
		callEarly(strings.TrimPrefix(selection, earlyCallInitPrefix))
	}
}

func callEarly(fn string) time.Duration {
	switch fn {
	case "Scale":
		return Scale(time.Second)
	case "Declared":
		return Declared(time.Second)
	case "DeclaredAgainst":
		return DeclaredAgainst(nil, 0, time.Second, time.Hour)
	default:
		return 0
	}
}

// TestMain runs the suite, or the child probe that calls a bound at the position and function
// the probe's environment selects.
func TestMain(m *testing.M) {
	selection := os.Getenv(earlyCallEnv)
	switch {
	case strings.HasPrefix(selection, earlyCallVarPrefix),
		strings.HasPrefix(selection, earlyCallInitPrefix):
		fmt.Printf("bound=%v\n", earlyCallBound)
		os.Exit(0)
	case strings.HasPrefix(selection, earlyCallTestMainPrefix):
		callEarly(strings.TrimPrefix(selection, earlyCallTestMainPrefix))
	case strings.HasPrefix(selection, earlyCallParsedPrefix):
		flag.Parse()
		bound := callEarly(strings.TrimPrefix(selection, earlyCallParsedPrefix))
		if bound <= 0 {
			fmt.Fprintf(os.Stderr, "bound=%v is not positive\n", bound)
			os.Exit(1)
		}
		fmt.Printf("bound=%v\n", bound)
		os.Exit(0)
	default:
		os.Exit(m.Run())
	}
	os.Exit(0)
}

func runEarlyCallChild(t *testing.T, selection string) (string, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), Scale(30*time.Second))
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), earlyCallEnv+"="+selection)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("the child selected %q was still running after the bound and was killed: %v", selection, ctx.Err())
	}
	return stdout.String(), stderr.String(), err
}

// TestBoundsCalledBeforeTheLogOpensAreRefused checks that each of Scale, Declared and
// DeclaredAgainst panics, naming the function, the rule and the cache-key reason, when called
// during package-level variable initialisation, in init or in TestMain before m.Run.
func TestBoundsCalledBeforeTheLogOpensAreRefused(t *testing.T) {
	positions := []struct {
		name   string
		prefix string
	}{
		{"package-level variable", earlyCallVarPrefix},
		{"init", earlyCallInitPrefix},
		{"TestMain before m.Run", earlyCallTestMainPrefix},
	}
	functions := []string{"Scale", "Declared", "DeclaredAgainst"}
	for _, position := range positions {
		for _, fn := range functions {
			t.Run(position.name+"/"+fn, func(t *testing.T) {
				_, stderr, err := runEarlyCallChild(t, position.prefix+fn)
				if err == nil {
					t.Fatalf("calling %s in %s exited successfully; stderr:\n%s", fn, position.name, stderr)
				}
				for _, want := range []string{
					"panic: coretest: " + fn + " called before the test log opened",
					envVar,
					"does not reach go test's cache key",
					"cached pass can replay under another scale",
					"package-level variable, an init function or TestMain before m.Run",
				} {
					if !strings.Contains(stderr, want) {
						t.Errorf("the child's stderr does not name %q:\n%s", want, stderr)
					}
				}
			})
		}
	}
}

// TestTheDocumentedBlindSpotForBoundsBeforeTheLogOpens checks that a TestMain which calls
// flag.Parse itself and then computes a bound reaches the bound and exits without a panic.
// This is the documented blind spot of the run-time check, not a wanted feature;
// tools/check_test_limits.py catches such a TestMain statically in this repository.
func TestTheDocumentedBlindSpotForBoundsBeforeTheLogOpens(t *testing.T) {
	stdout, stderr, err := runEarlyCallChild(t, earlyCallParsedPrefix+"Scale")
	if err != nil {
		t.Fatalf("the child that parses the flags before computing a bound failed: %v\nstdout:\n%s\nstderr:\n%s",
			err, stdout, stderr)
	}
	if !strings.Contains(stdout, "bound=") {
		t.Errorf("the child did not report a bound; stdout:\n%s", stdout)
	}
	if strings.Contains(stdout+stderr, "panic") {
		t.Errorf("the child panicked; stdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
}

// TestEarlyCallHooksAreInertWithoutASelection checks that a re-entered test binary with no probe
// selection runs a case and passes, so the hooks are inert unless selected.
func TestEarlyCallHooksAreInertWithoutASelection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), Scale(30*time.Second))
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEarlyCallControl$")
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("the control child was still running after the bound and was killed: %v", ctx.Err())
	}
	if err != nil {
		t.Fatalf("the control child failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "PASS") {
		t.Errorf("the control child did not report a passing run:\n%s", out)
	}
}

// TestEarlyCallControl checks that a bound computed when its case runs returns a positive
// duration, as the control child of TestEarlyCallHooksAreInertWithoutASelection.
func TestEarlyCallControl(t *testing.T) {
	if got := Scale(time.Second); got < time.Second {
		t.Fatalf("Scale(time.Second) = %v, want at least 1s", got)
	}
}
