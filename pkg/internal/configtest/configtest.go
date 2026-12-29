// Package configtest builds the real configuration reader a carrier case hands a module under test.
package configtest

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
)

// sensitiveNoticePrefix starts the line the loader writes for each sensitive item it knows.
const sensitiveNoticePrefix = "config: sensitive item "

// Reader builds the real configuration loader over a JSON primary source holding body, with the
// given modules registered so their declared items are known. The loader's diagnostics are
// checked rather than printed: a sensitive item notice is expected, and any other line fails t.
func Reader(t testing.TB, body string, modules ...core.Module) config.Reader {
	t.Helper()

	locator := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(locator, []byte(body), 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}

	reg := core.New()
	reg.Register(jsonformat.Module())
	reg.Register(filesource.Module())
	reg.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: "SPEEDCONFIGTEST", DefaultLocator: (&url.URL{Scheme: "file", Path: locator}).String()}},
	})
	for _, module := range modules {
		reg.Register(module)
	}

	var diagnostics bytes.Buffer
	reader, err := config.LoadWith(t.Context(), reg, nil, config.LoadOptions{Stderr: &diagnostics})
	for line := range strings.SplitSeq(diagnostics.String(), "\n") {
		if line != "" && !strings.HasPrefix(line, sensitiveNoticePrefix) {
			t.Errorf("loading the configuration wrote the diagnostic %q", line)
		}
	}
	if err != nil {
		t.Fatalf("loading the configuration for this case: %v", err)
	}
	return reader
}
