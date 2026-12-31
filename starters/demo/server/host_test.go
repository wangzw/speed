package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
)

// TestTheDevServerVariablesAreNotReportedUnclaimed holds that the two variables
// the frontend dev server reads from the shared environment draw no
// "no input item reads it" diagnostic from the program, while a variable under
// the prefix that nothing reads still does.
func TestTheDevServerVariablesAreNotReportedUnclaimed(t *testing.T) {
	clearHostEnvironment(t)
	t.Setenv("DEMO_WEB_PORT", "8090")
	t.Setenv("DEMO_WEB_BACKEND_PROXY", "http://127.0.0.1:8091")
	t.Setenv("DEMO_STRAY", "1")

	var diagnostics strings.Builder
	if _, err := config.LoadWith(t.Context(), core.ProcessRegistry, nil,
		config.LoadOptions{Stderr: &diagnostics}); err != nil {
		t.Fatalf("loading the configuration with the dev server's variables set: %v", err)
	}

	got := diagnostics.String()
	for _, name := range []string{"DEMO_WEB_PORT", "DEMO_WEB_BACKEND_PROXY"} {
		if strings.Contains(got, name) {
			t.Errorf("the load reports %s, which the dev server reads:\n%s", name, got)
		}
	}
	if !strings.Contains(got, "DEMO_STRAY") {
		t.Errorf("the load does not report the stray variable DEMO_STRAY:\n%s", got)
	}
}

// TestTheDevServerItemsRefuseAPrimarySourceValue holds that a configuration file
// giving a dev server item fails the load: the two items take their value from
// the environment alone, and the dev server reads them, not this program.
func TestTheDevServerItemsRefuseAPrimarySourceValue(t *testing.T) {
	clearHostEnvironment(t)
	locator := writeConfigFile(t, "devserver:\n  port: \"8090\"\n")

	var diagnostics strings.Builder
	_, err := config.LoadWith(t.Context(), core.ProcessRegistry, []string{"--config", locator},
		config.LoadOptions{Stderr: &diagnostics})
	if err == nil {
		t.Fatalf("the load accepted devserver.port from the primary source:\n%s", diagnostics.String())
	}
	if !errors.Is(err, config.ErrUnknownKey) {
		t.Errorf("the load failed with %v, want an error wrapping config.ErrUnknownKey", err)
	}
	if want := "does not accept from the primary source"; !strings.Contains(err.Error(), want) {
		t.Errorf("the load failed with %q, want it to say %q", err, want)
	}
}
