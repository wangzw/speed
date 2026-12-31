package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// TestFetchPlaceholder checks that the fetch placeholder writes exactly one line to standard
// error, nothing to standard output, and returns exitFailure.
func TestFetchPlaceholder(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := fetchMain(context.Background(), []string{"get"}, invocation{
		ConfPath: "/opt/helper.conf",
		Stdin:    strings.NewReader("host=example.com\n"),
		Stdout:   &stdout,
		Stderr:   &stderr,
	})
	if code != exitFailure {
		t.Errorf("exit code = %d, want %d", code, exitFailure)
	}
	if stdout.Len() != 0 {
		t.Errorf("standard output = %q, want empty", stdout.String())
	}
	if strings.Count(stderr.String(), "\n") != 1 || !strings.HasSuffix(stderr.String(), "\n") {
		t.Errorf("standard error = %q, want exactly one line", stderr.String())
	}
}
