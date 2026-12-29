package configtest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

// recordingTB records the failures a fixture reports instead of failing the test, and ends the
// calling goroutine on Fatalf as testing.T does.
type recordingTB struct {
	testing.TB
	mu       sync.Mutex
	fatals   []string
	failures []string
}

func (*recordingTB) Helper() {}

func (r *recordingTB) Fatalf(format string, args ...any) {
	r.mu.Lock()
	r.fatals = append(r.fatals, fmt.Sprintf(format, args...))
	r.mu.Unlock()
	runtime.Goexit()
}

func (r *recordingTB) Errorf(format string, args ...any) {
	r.mu.Lock()
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
	r.mu.Unlock()
}

// readerRecording runs Reader on its own goroutine, so that a Fatalf ends only that goroutine,
// and returns what the fixture reported.
func readerRecording(t *testing.T, body string, modules ...core.Module) *recordingTB {
	t.Helper()
	recorder := &recordingTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		configtest.Reader(recorder, body, modules...)
	}()
	<-done
	return recorder
}

func sensitiveModule() core.Module {
	return core.Module{
		Name: "vault",
		Resources: []any{config.Schema{
			Namespace: "vault",
			Mounts:    []config.Mount{{Value: &vaultConfig{}}},
			Items:     map[string]config.Item{"token": {Description: "the access token", Sensitive: true}},
		}},
	}
}

type vaultConfig struct {
	Token string `config:"token"`
}

// TestReaderFailsOnAnUnexpectedDiagnostic checks that a diagnostic other than a sensitive item
// notice fails the calling test and is listed, instead of going to the process's stderr.
func TestReaderFailsOnAnUnexpectedDiagnostic(t *testing.T) {
	t.Setenv("SPEEDCONFIGTEST_STRAY", "1")
	recorder := readerRecording(t, `{"probe": {"greeting": "hello"}}`, probeModule())
	if len(recorder.fatals) != 0 {
		t.Fatalf("the reader failed fatally: %q", recorder.fatals)
	}
	if len(recorder.failures) != 1 || !strings.Contains(recorder.failures[0], "SPEEDCONFIGTEST_STRAY") {
		t.Errorf("the reader reported %q, want one failure naming SPEEDCONFIGTEST_STRAY", recorder.failures)
	}
}

// TestReaderStaysQuietOnSensitiveItems checks that the notice a sensitive item draws is expected
// and fails nothing.
func TestReaderStaysQuietOnSensitiveItems(t *testing.T) {
	recorder := readerRecording(t, `{"vault": {"token": "s3cret"}}`, sensitiveModule())
	if len(recorder.fatals) != 0 || len(recorder.failures) != 0 {
		t.Errorf("the reader failed fatally with %q and reported %q, want neither", recorder.fatals, recorder.failures)
	}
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
