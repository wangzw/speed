package delivery

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	hostconfig "github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
)

// loadConfigQuietly loads the configuration of reg and fails the case on any
// diagnostic other than the line naming the source of a sensitive item, so the
// lines a load writes stay out of the test log without hiding a warning.
func loadConfigQuietly(t *testing.T, reg *core.Registry) hostconfig.Reader {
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

// configReader loads the module's schema against a primary source holding
// section and returns the reader a module would be handed.
func configReader(t *testing.T, section map[string]any) hostconfig.Reader {
	t.Helper()
	body, err := json.Marshal(map[string]any{"credential": map[string]any{"delivery": section}})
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
			Prefix:         "SPEEDDELIVERYCONFIGTEST",
			DefaultLocator: "file://" + locator,
		}},
	})
	reg.Register(core.Module{Name: ModuleName, Resources: []any{schema()}})
	return loadConfigQuietly(t, reg)
}

// writeHelperFile writes content to a file of the case's temporary directory
// and returns its path.
func writeHelperFile(t *testing.T, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("writing %s: %v", name, err)
	}
	return path
}

// TestHelperConfig checks that the helper map is read into the contents and
// the SHA-256 digests of the files, per architecture, and that an empty or
// absent map means no helper programs and no error.
func TestHelperConfig(t *testing.T) {
	amd64 := []byte("the helper for amd64")
	arm64 := []byte("the helper for arm64")
	section := map[string]any{"helper": map[string]string{
		"amd64": writeHelperFile(t, "helper-amd64", amd64),
		"arm64": writeHelperFile(t, "helper-arm64", arm64),
	}}
	cfg, err := readConfig(configReader(t, section))
	if err != nil {
		t.Fatalf("readConfig: %v", err)
	}
	if len(cfg.helpers) != 2 || !bytes.Equal(cfg.helpers["amd64"], amd64) || !bytes.Equal(cfg.helpers["arm64"], arm64) {
		t.Errorf("helpers = %q, want the contents of the two files", cfg.helpers)
	}
	for arch, content := range map[string][]byte{"amd64": amd64, "arm64": arm64} {
		sum := sha256.Sum256(content)
		if want := hex.EncodeToString(sum[:]); cfg.helperDigests[arch] != want {
			t.Errorf("the digest for %s is %q, want %q", arch, cfg.helperDigests[arch], want)
		}
	}
	if len(cfg.helperDigests) != 2 {
		t.Errorf("helperDigests holds %d entries, want 2", len(cfg.helperDigests))
	}

	for name, empty := range map[string]map[string]any{
		"empty map": {"helper": map[string]string{}},
		"absent":    {},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := readConfig(configReader(t, empty))
			if err != nil {
				t.Fatalf("readConfig: %v", err)
			}
			if len(cfg.helpers) != 0 || len(cfg.helperDigests) != 0 {
				t.Errorf("config = %+v, want no helper programs", cfg)
			}
		})
	}
}

// TestHelperConfigRejects checks that an architecture Go does not know, a file
// that cannot be read and an empty file each make readConfig fail, and the
// error names the configuration key, the architecture and the file.
func TestHelperConfigRejects(t *testing.T) {
	good := writeHelperFile(t, "helper", []byte("a helper"))
	empty := writeHelperFile(t, "empty", nil)
	missing := filepath.Join(t.TempDir(), "absent")
	cases := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"unknown architecture", map[string]string{"sparc": good}, []string{helperKey, `"sparc"`}},
		{"unreadable", map[string]string{"amd64": missing}, []string{helperKey, "[amd64]", missing}},
		{"empty", map[string]string{"arm64": empty}, []string{helperKey, "[arm64]", empty, "empty"}},
		{"one bad among good", map[string]string{"amd64": good, "arm64": empty}, []string{"[arm64]", empty}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readConfig(configReader(t, map[string]any{"helper": tc.files}))
			if err == nil {
				t.Fatal("readConfig accepted the configuration")
			}
			for _, part := range tc.want {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not name %q", err, part)
				}
			}
			if !strings.HasPrefix(err.Error(), ModuleName+": ") {
				t.Errorf("error %q does not start with %q", err, ModuleName+": ")
			}
		})
	}
}

// TestHelperArchitectures checks that the accepted architectures are those of
// Go on Linux, the same list the sandbox's supervisor map takes.
func TestHelperArchitectures(t *testing.T) {
	want := "386 amd64 arm arm64 loong64 mips mips64 mips64le mipsle ppc64 ppc64le riscv64 s390x"
	if got := strings.Join(helperArchitectures, " "); got != want {
		t.Errorf("helperArchitectures = %q, want %q", got, want)
	}
}
