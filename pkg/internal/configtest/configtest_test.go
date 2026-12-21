package configtest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/internal/configtest"
)

type probeConfig struct {
	Greeting string `config:"greeting"`
}

var probeDefaults = probeConfig{Greeting: "default"}

func probeModule() core.Module {
	return core.Module{
		Name: "probe",
		Resources: []any{config.Schema{
			Namespace: "probe",
			Mounts:    []config.Mount{{Value: &probeDefaults}},
			Items:     map[string]config.Item{"greeting": {Description: "what the probe says"}},
		}},
	}
}

// queryTempDir is a testing.TB whose TempDir returns a directory whose name
// carries a question mark, which t.TempDir strips from a test name.
type queryTempDir struct {
	testing.TB
	dir string
}

func (q queryTempDir) TempDir() string { return q.dir }

// TestReaderSpecialTempPaths checks that a temporary path carrying a URI
// delimiter still reaches the file transport as the exact path.
func TestReaderSpecialTempPaths(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
	}{
		{name: "hash #", want: "#"},
		{name: "percent %zz", want: "%"},
		{name: "escape %23", want: "%"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if !strings.Contains(path, tc.want) {
				t.Fatalf("the temporary path %q does not contain %q", path, tc.want)
			}
			reader := configtest.Reader(t, `{"probe": {"greeting": "hello"}}`, probeModule())
			assertProbeGreeting(t, reader, "hello")
		})
	}

	t.Run("query ?", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "query?dir")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("creating the directory: %v", err)
		}
		tb := queryTempDir{TB: t, dir: dir}
		path := filepath.Join(tb.TempDir(), "config.json")
		if !strings.Contains(path, "?") {
			t.Fatalf("the temporary path %q does not contain %q", path, "?")
		}
		reader := configtest.Reader(tb, `{"probe": {"greeting": "hello"}}`, probeModule())
		assertProbeGreeting(t, reader, "hello")
	})
}

func assertProbeGreeting(t *testing.T, reader config.Reader, want string) {
	t.Helper()
	var got probeConfig
	if err := reader.Decode("probe", &got); err != nil {
		t.Fatalf("decoding: %v", err)
	}
	if got.Greeting != want {
		t.Errorf("the reader serves %q, want %q", got.Greeting, want)
	}
}
