package sandbox

import (
	"bytes"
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

// moduleTestBody is the configuration file body that holds mountSource under
// the module's namespace; with set false it holds the section with no item.
func moduleTestBody(t *testing.T, mountSource string, set bool) string {
	t.Helper()
	section := map[string]any{}
	if set {
		section["mount-source"] = mountSource
	}
	body, err := json.Marshal(map[string]any{"credential": map[string]any{"sandbox": section}})
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	return string(body)
}

// moduleTestReader loads the module's schema against a primary source holding
// body and returns the reader a module would be handed. The loader must write
// no diagnostic: the module has no sensitive item.
func moduleTestReader(t *testing.T, body string) hostconfig.Reader {
	t.Helper()
	locator := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(locator, []byte(body), 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}
	reg := core.New()
	reg.Register(jsonformat.Module())
	reg.Register(filesource.Module())
	reg.Register(core.Module{
		Name: "host",
		Resources: []any{hostconfig.HostIdentity{
			Prefix:         "SPEEDCREDENTIALSANDBOXTEST",
			DefaultLocator: "file://" + locator,
		}},
	})
	reg.Register(core.Module{Name: ModuleName, Resources: []any{moduleSchema()}})
	var diagnostics bytes.Buffer
	reader, err := hostconfig.LoadWith(t.Context(), reg, nil, hostconfig.LoadOptions{Stderr: &diagnostics})
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}
	if diagnostics.Len() != 0 {
		t.Errorf("loading the configuration wrote the diagnostic %q", diagnostics.String())
	}
	return reader
}

// TestConfigMountSource checks that a configured mount source reaches the
// module's configuration unchanged.
func TestConfigMountSource(t *testing.T) {
	cfg, err := moduleReadConfig(moduleTestReader(t, moduleTestBody(t, "credential-dirs", true)))
	if err != nil {
		t.Fatalf("moduleReadConfig = %v, want nil", err)
	}
	if cfg.MountSource != "credential-dirs" {
		t.Errorf("MountSource = %q, want credential-dirs", cfg.MountSource)
	}
}

// TestConfigMountSourceOptional checks that the item may be left out, or
// given empty, and then the mount source is empty.
func TestConfigMountSourceOptional(t *testing.T) {
	for name, body := range map[string]string{
		"item absent":   moduleTestBody(t, "", false),
		"item empty":    moduleTestBody(t, "", true),
		"section empty": `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := moduleReadConfig(moduleTestReader(t, body))
			if err != nil {
				t.Fatalf("moduleReadConfig = %v, want nil", err)
			}
			if cfg.MountSource != "" {
				t.Errorf("MountSource = %q, want empty", cfg.MountSource)
			}
		})
	}
}

// TestConfigRejectsBlankMountSource checks that a mount source made of white
// space, or with white space at either end, fails with an error naming the
// configuration key, both when read and when the module prepares itself.
func TestConfigRejectsBlankMountSource(t *testing.T) {
	for name, value := range map[string]string{
		"spaces only":    "   ",
		"tab only":       "\t",
		"leading space":  " creds",
		"trailing space": "creds ",
		"trailing break": "creds\n",
	} {
		t.Run(name, func(t *testing.T) {
			reader := moduleTestReader(t, moduleTestBody(t, value, true))
			_, err := moduleReadConfig(reader)
			if err == nil {
				t.Fatalf("moduleReadConfig accepted %q", value)
			}
			if !strings.Contains(err.Error(), "credential.sandbox.mount-source") {
				t.Errorf("error %q does not name the configuration key", err)
			}

			reg := core.New()
			reg.Register(hostconfig.Module())
			reg.Supply(reader, hostconfig.ModuleName)
			reg.Register(Module())
			if _, err := Module().Prepare(t.Context(), reg); err == nil {
				t.Errorf("Prepare accepted %q", value)
			} else if !strings.Contains(err.Error(), "credential.sandbox.mount-source") {
				t.Errorf("the error of Prepare, %q, does not name the configuration key", err)
			}
		})
	}
}
