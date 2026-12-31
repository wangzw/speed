//go:build linux

package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// TestCallPlaceholder checks that callMain writes exactly one line to standard error, nothing to
// standard output, and exits with the code call uses when nobody serves its requests.
func TestCallPlaceholder(t *testing.T) {
	for _, args := range [][]string{nil, {"svc"}, {"a", "b"}} {
		var out, errOut bytes.Buffer
		code := callMain(context.Background(), args, invocation{Root: wire.RecordDir, Stdout: &out, Stderr: &errOut})
		if code != 69 {
			t.Errorf("args %q: exit code = %d, want 69", args, code)
		}
		entryOneLine(t, errOut.String())
		if out.Len() != 0 {
			t.Errorf("args %q: standard output = %q, want nothing", args, out.String())
		}
	}
}
