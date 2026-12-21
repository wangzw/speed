package authntest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
)

type probeConfig struct {
	Greeting string `config:"greeting"`
}

var probeDefaults = probeConfig{Greeting: "default"}

func probeModule(name, namespace string) core.Module {
	return core.Module{
		Name: name,
		Resources: []any{config.Schema{
			Namespace: namespace,
			Mounts:    []config.Mount{{Value: &probeDefaults}},
			Items:     map[string]config.Item{"greeting": {Description: "what the probe says"}},
		}},
	}
}

// TestConfigReaderServesTheLoadersValues checks that the reader serves the real
// loader's values: a value in the body reaches its module, an absent one the default.
func TestConfigReaderServesTheLoadersValues(t *testing.T) {
	reader := authntest.ConfigReader(t, probeModule("probe", "probe"), `{"probe": {"greeting": "hello"}}`)
	var got probeConfig
	if err := reader.Decode("probe", &got); err != nil {
		t.Fatalf("decoding: %v", err)
	}
	if got.Greeting != "hello" {
		t.Errorf("the reader serves %q, want the body's %q", got.Greeting, "hello")
	}

	empty := authntest.ConfigReader(t, probeModule("probe", "probe"), `{}`)
	var def probeConfig
	if err := empty.Decode("probe", &def); err != nil {
		t.Fatalf("decoding: %v", err)
	}
	if def.Greeting != "default" {
		t.Errorf("the reader serves %q for an absent item, want the declared default", def.Greeting)
	}
}

// TestConfigReaderAllServesEachModuleItsOwnSection checks that two modules read
// two sections of one body.
func TestConfigReaderAllServesEachModuleItsOwnSection(t *testing.T) {
	reader := authntest.ConfigReaderAll(t,
		`{"one": {"greeting": "a"}, "two": {"greeting": "b"}}`,
		probeModule("one", "one"), probeModule("two", "two"))
	for path, want := range map[string]string{"one": "a", "two": "b"} {
		var got probeConfig
		if err := reader.Decode(path, &got); err != nil {
			t.Fatalf("decoding %s: %v", path, err)
		}
		if got.Greeting != want {
			t.Errorf("%s reads %q, want %q", path, got.Greeting, want)
		}
	}
}

// loadFailure is a testing.TB whose Fatalf records the failure instead of
// ending the test, so a refused body can be observed.
type loadFailure struct {
	testing.TB
	failed bool
}

func (l *loadFailure) Helper() {}

func (l *loadFailure) Fatalf(string, ...any) { l.failed = true }

// TestConfigReaderFailsTheCaseOnABodyTheLoaderRefuses checks that a malformed body
// fails the case rather than silently serving defaults.
func TestConfigReaderFailsTheCaseOnABodyTheLoaderRefuses(t *testing.T) {
	l := &loadFailure{TB: t}
	authntest.ConfigReader(l, probeModule("probe", "probe"), `{not json`)
	if !l.failed {
		t.Error("ConfigReader accepted a body that is not JSON")
	}
}

// queryTempDir is a testing.TB whose TempDir returns a directory whose name
// carries a question mark, which t.TempDir strips from a test name.
type queryTempDir struct {
	testing.TB
	dir string
}

func (q queryTempDir) TempDir() string { return q.dir }

// TestConfigReaderAllSpecialTempPaths checks that a temporary path carrying a
// URI delimiter still reaches the file transport as the exact path.
func TestConfigReaderAllSpecialTempPaths(t *testing.T) {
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
			reader := authntest.ConfigReaderAll(t, `{"probe": {"greeting": "hello"}}`, probeModule("probe", "probe"))
			var got probeConfig
			if err := reader.Decode("probe", &got); err != nil {
				t.Fatalf("decoding: %v", err)
			}
			if got.Greeting != "hello" {
				t.Errorf("the reader serves %q, want the body's %q", got.Greeting, "hello")
			}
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
		reader := authntest.ConfigReaderAll(tb, `{"probe": {"greeting": "hello"}}`, probeModule("probe", "probe"))
		var got probeConfig
		if err := reader.Decode("probe", &got); err != nil {
			t.Fatalf("decoding: %v", err)
		}
		if got.Greeting != "hello" {
			t.Errorf("the reader serves %q, want the body's %q", got.Greeting, "hello")
		}
	})
}
