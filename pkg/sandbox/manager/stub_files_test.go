package manager

import (
	"errors"
	"io"
	"testing"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// stubFilesInternal fails t unless err is an internal error: not nil, wrapping
// no sentinel and counted as internal by outcomeOf.
func stubFilesInternal(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s answered nil, want an internal error", what)
		return
	}
	for _, s := range sentinelOutcomes {
		if errors.Is(err, s.err) {
			t.Errorf("%s = %v, which wraps %s", what, err, s.name)
		}
	}
	if got := outcomeOf(err); got != outcomeInternal {
		t.Errorf("%s: outcomeOf = %q, want %q", what, got, outcomeInternal)
	}
}

// stubFilesReader fails the test when the content is read.
type stubFilesReader struct{ t *testing.T }

func (r stubFilesReader) Read([]byte) (int, error) {
	r.t.Helper()
	r.t.Error("WriteFile read the content")
	return 0, io.EOF
}

// TestWriteFileOptionsPlaceholder checks that WriteFile with any non-zero
// option answers an internal error that wraps no sentinel, before it reads the
// content, looks the sandbox up or calls the supervisor.
func TestWriteFileOptionsPlaceholder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 100, nil, ioPeerWriteFile(wire.CodeOK))
		options := []struct {
			name string
			opts sandbox.WriteOptions
		}{
			{"mode", sandbox.WriteOptions{Mode: 0o600}},
			{"parents", sandbox.WriteOptions{Parents: true}},
			{"both", sandbox.WriteOptions{Mode: 0o755, Parents: true}},
		}
		for _, id := range []string{"sbx-run", "sbx-sus", "sbx-none"} {
			for _, c := range options {
				err := env.m.WriteFile(env.ctx, id, "/f", stubFilesReader{t}, 5, c.opts)
				stubFilesInternal(t, "WriteFile on "+id+" with "+c.name, err)
			}
		}
		if subs := ioFileSubs(env.peer); len(subs) != 0 {
			t.Errorf("the placeholder called the supervisor: %v", subs)
		}
	})
}

// TestRemoveFilePlaceholder checks that RemoveFile answers an internal error
// that wraps no sentinel and calls no supervisor, whether or not the sandbox
// exists or runs.
func TestRemoveFilePlaceholder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		env := ioNewFileEnv(t, e, 100, nil, ioPeerWriteFile(wire.CodeOK))
		for _, id := range []string{"sbx-run", "sbx-sus", "sbx-none"} {
			stubFilesInternal(t, "RemoveFile on "+id, env.m.RemoveFile(env.ctx, id, "/f"))
		}
		stubFilesInternal(t, "RemoveFile of another tenant", env.m.RemoveFile(env.other, "sbx-run", "/f"))
		if subs := ioFileSubs(env.peer); len(subs) != 0 {
			t.Errorf("the placeholder called the supervisor: %v", subs)
		}
	})
}
