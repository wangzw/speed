package manager

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	hostconfig "github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/sandbox"
)

// loadHostConfig loads the configuration of reg and fails the case on any
// diagnostic other than the line naming the source of a sensitive item, so the
// lines a load writes stay out of the test log without hiding a warning.
func loadHostConfig(t *testing.T, reg *core.Registry) hostconfig.Reader {
	t.Helper()
	var diagnostics bytes.Buffer
	reader, err := hostconfig.LoadWith(t.Context(), reg, nil, hostconfig.LoadOptions{Stderr: &diagnostics})
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	for line := range strings.SplitSeq(diagnostics.String(), "\n") {
		if line != "" && !strings.HasPrefix(line, "config: sensitive item ") {
			t.Errorf("loading the configuration wrote the diagnostic %q", line)
		}
	}
	return reader
}

// configReader loads the manager's schema against a primary source holding
// section and returns the reader a module would be handed.
func configReader(t *testing.T, section map[string]any) hostconfig.Reader {
	t.Helper()
	body, err := json.Marshal(map[string]any{"sandbox": map[string]any{"manager": section}})
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	locator := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(locator, body, 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}
	reg := core.New()
	reg.Register(jsonformat.Module())
	reg.Register(filesource.Module())
	reg.Register(core.Module{
		Name: "host",
		Resources: []any{hostconfig.HostIdentity{
			Prefix:         "SPEEDSANDBOXCONFIGTEST",
			DefaultLocator: "file://" + locator,
		}},
	})
	reg.Register(core.Module{Name: ModuleName, Resources: []any{schema()}})
	return loadHostConfig(t, reg)
}

func writeSupervisor(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "supervisor")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writing a supervisor file: %v", err)
	}
	return path
}

func validSection(t *testing.T) map[string]any {
	t.Helper()
	return map[string]any{
		"images":     []string{"*"},
		"supervisor": map[string]any{"amd64": writeSupervisor(t, "amd64 program")},
	}
}

func assertInvalidConfig(t *testing.T, err error, key string) {
	t.Helper()
	if !errors.Is(err, sandbox.ErrInvalidConfig) {
		t.Fatalf("error = %v, want one wrapping ErrInvalidConfig", err)
	}
	if !strings.Contains(err.Error(), key) {
		t.Fatalf("error %q does not name %q", err, key)
	}
}

// TestConfigDefaults checks that a section with only the required items
// leaves root users disallowed, reconciles every minute and allows every
// image.
func TestConfigDefaults(t *testing.T) {
	t.Parallel()
	got, err := readConfig(configReader(t, validSection(t)))
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	if got.AllowRoot {
		t.Error("AllowRoot defaults to true, want false")
	}
	if got.ReconcileInterval != time.Minute {
		t.Errorf("ReconcileInterval = %s, want 1m", got.ReconcileInterval)
	}
	if allowed, err := got.Images.Allows("docker.io/library/anything:latest"); err != nil || !allowed {
		t.Errorf("images \"*\" does not allow an image: %v, %v", allowed, err)
	}
}

// TestConfigRejectsInvalid checks that a missing or empty image list, an
// absent, empty or unreadable supervisor program, an unknown architecture or
// a too-short reconcile interval fails as invalid configuration.
func TestConfigRejectsInvalid(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "absent")
	unreadable := t.TempDir()
	cases := []struct {
		name   string
		mutate func(s map[string]any)
		key    string
	}{
		{"images absent", func(s map[string]any) { delete(s, "images") }, "sandbox.manager.images"},
		{"images empty", func(s map[string]any) { s["images"] = []string{} }, "sandbox.manager.images"},
		{"supervisor absent", func(s map[string]any) { delete(s, "supervisor") }, "sandbox.manager.supervisor"},
		{"supervisor empty", func(s map[string]any) { s["supervisor"] = map[string]any{} }, "sandbox.manager.supervisor"},
		{"unknown architecture", func(s map[string]any) {
			s["supervisor"] = map[string]any{"x86": writeSupervisor(t, "p")}
		}, "sandbox.manager.supervisor"},
		{"file missing", func(s map[string]any) {
			s["supervisor"] = map[string]any{"amd64": missing}
		}, "sandbox.manager.supervisor"},
		{"file empty", func(s map[string]any) {
			s["supervisor"] = map[string]any{"amd64": writeSupervisor(t, "")}
		}, "sandbox.manager.supervisor"},
		{"file unreadable", func(s map[string]any) {
			s["supervisor"] = map[string]any{"amd64": unreadable}
		}, "sandbox.manager.supervisor"},
		{"interval below minimum", func(s map[string]any) { s["reconcile-interval"] = "500ms" }, "sandbox.manager.reconcile-interval"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			section := validSection(t)
			tc.mutate(section)
			_, err := readConfig(configReader(t, section))
			assertInvalidConfig(t, err, tc.key)
		})
	}
}

// TestConfigReconcileIntervalOffIsValid checks that a zero or negative
// reconcile interval is accepted and kept, which turns periodic
// reconciliation off.
func TestConfigReconcileIntervalOffIsValid(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"0s", "-1s"} {
		section := validSection(t)
		section["reconcile-interval"] = value
		got, err := readConfig(configReader(t, section))
		if err != nil {
			t.Fatalf("interval %q: %v", value, err)
		}
		want, _ := time.ParseDuration(value)
		if got.ReconcileInterval != want {
			t.Errorf("interval %q kept as %s", value, got.ReconcileInterval)
		}
	}
}

// TestConfigReadsSupervisorFiles checks that the supervisor program of each
// architecture is read from its file and paired with the SHA-256 digest of
// its content.
func TestConfigReadsSupervisorFiles(t *testing.T) {
	t.Parallel()
	contents := map[string]string{"amd64": "program for amd64", "arm64": "another program for arm64"}
	files := map[string]any{}
	for arch, content := range contents {
		files[arch] = writeSupervisor(t, content)
	}
	section := validSection(t)
	section["supervisor"] = files
	got, err := readConfig(configReader(t, section))
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	if len(got.Supervisors) != len(contents) || len(got.SupervisorDigests) != len(contents) {
		t.Fatalf("read %d programs and %d digests, want %d each",
			len(got.Supervisors), len(got.SupervisorDigests), len(contents))
	}
	for arch, content := range contents {
		if string(got.Supervisors[arch]) != content {
			t.Errorf("Supervisors[%s] = %q, want %q", arch, got.Supervisors[arch], content)
		}
		sum := sha256.Sum256([]byte(content))
		if want := hex.EncodeToString(sum[:]); got.SupervisorDigests[arch] != want {
			t.Errorf("SupervisorDigests[%s] = %q, want %q", arch, got.SupervisorDigests[arch], want)
		}
	}
}

// TestConfigImagesDelegatesToPolicy checks that malformed image patterns fail
// the configuration with the image policy parser's error, every malformed
// entry included, under the name of the images item.
func TestConfigImagesDelegatesToPolicy(t *testing.T) {
	t.Parallel()
	entries := []string{"alpine:*foo", "*", "alpine"}
	section := validSection(t)
	section["images"] = entries
	_, got := readConfig(configReader(t, section))
	_, want := sandbox.ParseImagePolicy(entries)
	if want == nil {
		t.Fatal("ParseImagePolicy accepted the malformed entries")
	}
	assertInvalidConfig(t, got, "sandbox.manager.images")
	if wantText := "sandbox.manager.images: " + want.Error(); got.Error() != wantText {
		t.Errorf("error = %q, want %q", got, wantText)
	}
}
