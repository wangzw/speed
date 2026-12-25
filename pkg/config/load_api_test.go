package config_test

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
)

const (
	loadChildMode    = "SPEED_CONFIG_LOAD_TEST_CHILD"
	loadPrefix       = "SPDLOADDIAG"
	loadTokenEnv     = loadPrefix + "_TOKEN"
	loadStrayEnv     = loadPrefix + "_STRAY"
	loadTokenValue   = "token-value-7c41"
	loadStrayValue   = "stray-value-3d92"
	loadTokenPath    = "svc.token"
	loadModeLoad     = "load"
	loadModeLoadWith = "loadwith-nil"
	loadModeBuffer   = "loadwith-buffer"
)

type loadDiagOptions struct {
	Token string `config:"token"`
}

func loadDiagRegistry() *core.Registry {
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: loadPrefix}},
	})
	reg.Register(core.Module{
		Name: "svc",
		Resources: []any{config.Schema{
			Namespace: "svc",
			Mounts:    []config.Mount{{Value: &loadDiagOptions{}}},
			Items: map[string]config.Item{
				"token": {Origins: config.OriginEnv, EnvName: loadTokenEnv, Sensitive: true, Description: "a secret token"},
			},
		}},
	})
	return reg
}

func loadDiagEnv() []string {
	return []string{loadTokenEnv + "=" + loadTokenValue, loadStrayEnv + "=" + loadStrayValue}
}

// loadChild must be called only after the caller has checked for child mode
// and returned, or the child starts children of its own without end.
func loadChild(t *testing.T, mode string) (stdout, stderr string) {
	t.Helper()
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
	child.Env = append(append(os.Environ(), loadDiagEnv()...), loadChildMode+"="+mode)
	var out, errOut bytes.Buffer
	child.Stdout, child.Stderr = &out, &errOut
	if err := child.Run(); err != nil {
		t.Fatalf("the copy of the test binary failed: %v\nstdout:\n%s\nstderr:\n%s", err, &out, &errOut)
	}
	return out.String(), errOut.String()
}

// TestLoadWithWritesBothDiagnosticsToTheGivenWriter checks that the unclaimed
// variable warning and the sensitive source line both reach LoadOptions.Stderr
// and that neither carries a value.
func TestLoadWithWritesBothDiagnosticsToTheGivenWriter(t *testing.T) {
	t.Setenv(loadTokenEnv, loadTokenValue)
	t.Setenv(loadStrayEnv, loadStrayValue)

	var diag strings.Builder
	if _, err := config.LoadWith(t.Context(), loadDiagRegistry(), nil, config.LoadOptions{Stderr: &diag}); err != nil {
		t.Fatalf("LoadWith failed: %v", err)
	}
	got := diag.String()
	unclaimed := "config: environment variable " + loadStrayEnv + " is set under the \"" + loadPrefix +
		"\" prefix and no input item reads it, so it is ignored\n"
	if !strings.Contains(got, unclaimed) {
		t.Errorf("the writer reads %q, which lacks the line %q", got, unclaimed)
	}
	source := "config: sensitive item \"" + loadTokenPath + "\" takes its value from the environment variable " +
		loadTokenEnv + "\n"
	if !strings.Contains(got, source) {
		t.Errorf("the writer reads %q, which lacks the line %q", got, source)
	}
	for _, value := range []string{loadTokenValue, loadStrayValue} {
		if strings.Contains(got, value) {
			t.Errorf("the writer carries the value %q: %s", value, got)
		}
	}
}

// TestLoadWithLeavesTheProcessStderrEmpty checks that a load given a writer
// writes nothing to the process's own standard error.
func TestLoadWithLeavesTheProcessStderrEmpty(t *testing.T) {
	if os.Getenv(loadChildMode) == loadModeBuffer {
		var diag strings.Builder
		if _, err := config.LoadWith(t.Context(), loadDiagRegistry(), nil, config.LoadOptions{Stderr: &diag}); err != nil {
			t.Fatalf("LoadWith failed: %v", err)
		}
		if diag.Len() == 0 {
			t.Fatal("the given writer received nothing, so the check of the process stderr proves nothing")
		}
		return
	}

	_, stderr := loadChild(t, loadModeBuffer)
	if stderr != "" {
		t.Errorf("the process standard error holds %q, want nothing", stderr)
	}
}

// TestLoadWithWithoutAWriterMatchesLoad checks that a nil LoadOptions.Stderr
// writes the same bytes to the process standard error as Load does.
func TestLoadWithWithoutAWriterMatchesLoad(t *testing.T) {
	switch os.Getenv(loadChildMode) {
	case loadModeLoad:
		if _, err := config.Load(t.Context(), loadDiagRegistry(), nil); err != nil {
			t.Fatalf("Load failed: %v", err)
		}
		return
	case loadModeLoadWith:
		if _, err := config.LoadWith(t.Context(), loadDiagRegistry(), nil, config.LoadOptions{}); err != nil {
			t.Fatalf("LoadWith failed: %v", err)
		}
		return
	}

	_, viaLoad := loadChild(t, loadModeLoad)
	_, viaLoadWith := loadChild(t, loadModeLoadWith)
	if viaLoad == "" {
		t.Fatal("Load wrote nothing to the process standard error, so the comparison proves nothing")
	}
	for _, value := range []string{loadTokenValue, loadStrayValue} {
		if strings.Contains(viaLoad, value) {
			t.Errorf("Load wrote the value %q to the process standard error: %s", value, viaLoad)
		}
	}
	if viaLoadWith != viaLoad {
		t.Errorf("LoadWith with a nil writer wrote %q, Load wrote %q", viaLoadWith, viaLoad)
	}
}
