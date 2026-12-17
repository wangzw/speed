package mcp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
)

// readThrough drives a real configuration load over a JSON document, so the
// tests exercise the schema this module declares rather than a stub.
func readThrough(t *testing.T, document string) (moduleConfig, error, error) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("writing the config document: %v", err)
	}

	reg := core.New()
	reg.Register(jsonformat.Module())
	reg.Register(filesource.Module())
	reg.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: "MCPTEST", DefaultLocator: "file:" + path}},
	})
	reg.Register(core.Module{Name: "reader", Resources: []any{schema()}})

	reader, err := config.Load(t.Context(), reg, nil)
	if err != nil {
		return moduleConfig{}, nil, err
	}

	var got moduleConfig
	decodeErr := reader.Decode(configPath, &got)
	return got, decodeErr, nil
}

// resolveDocument decodes and resolves one document, and fails the test when the
// run or the decode broke for a reason the case does not assert.
func resolveDocument(t *testing.T, document string) (map[string]*server, limits, error) {
	t.Helper()
	got, decodeErr, runErr := readThrough(t, document)
	if runErr != nil {
		t.Fatalf("the run failed: %v", runErr)
	}
	if decodeErr != nil {
		t.Fatalf("decoding this module's section: %v", decodeErr)
	}
	return got.resolve()
}

func oneServer(name string, endpoint string, path string) string {
	return `{"mcp":{"servers":{` + quote(name) + `:{"endpoint":` + quote(endpoint) +
		`,"path":` + quote(path) + `}}}}`
}

func quote(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `\"`) + `"`
}

// TestTheSchemaDeclaresItsOrigins pins the primary-source-only declaration.
func TestTheSchemaDeclaresItsOrigins(t *testing.T) {
	want := map[string]config.Origin{
		maxResultBytesItem: config.OriginPrimary,
		maxEventBytesItem:  config.OriginPrimary,
		serversItem:        config.OriginPrimary,
	}
	for item, origins := range want {
		declared, ok := schema().Items[item]
		if !ok {
			t.Fatalf("the schema declares no %q item", item)
		}
		if declared.Origins != origins {
			t.Errorf("the %s item declares the origins %v, want %v", item, declared.Origins, origins)
		}
	}
	for item, field := range map[string]string{
		maxResultBytesItem: "MaxResultBytes",
		maxEventBytesItem:  "MaxEventBytes",
		serversItem:        "Servers",
	} {
		got, ok := reflect.TypeFor[moduleConfig]().FieldByName(field)
		if !ok {
			t.Fatalf("moduleConfig has no %s field", field)
		}
		if got.Type.Kind() != reflect.Map && got.Type.Kind() != reflect.Pointer {
			t.Errorf("the %s item is a %s, and the declaration expects a container leaf or a pointer", item, got.Type.Kind())
		}
	}
}

// TestTheDefaultResultCapIsOneMiB checks that leaving the cap unset takes one mebibyte.
func TestTheDefaultResultCapIsOneMiB(t *testing.T) {
	servers, got, err := resolveDocument(t, oneServer("agent", "mcp", "/mcp/agent"))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.resultBytes != 1<<20 {
		t.Errorf("the result cap is %d, want %d", got.resultBytes, 1<<20)
	}
	server := servers["agent"]
	if server == nil {
		t.Fatal("resolve returned no agent server")
	}
	if server.maxEventBytes != 1<<20 {
		t.Errorf("the server's event cap is %d, want %d", server.maxEventBytes, int64(1<<20))
	}
}

// TestServersResolveTheGuardIntervalAndEventCap checks that each resolved server takes five minutes between guard runs and the configured or default event cap.
func TestServersResolveTheGuardIntervalAndEventCap(t *testing.T) {
	t.Run("configured cap", func(t *testing.T) {
		servers, _, err := resolveDocument(t,
			`{"mcp":{"max-event-bytes":2048,"servers":{"agent":{"endpoint":"mcp",`+
				`"path":"/mcp/agent"},"worker":{"endpoint":"mcp","path":"/mcp/worker"}}}}`)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if len(servers) != 2 {
			t.Fatalf("resolve returned %d servers, want 2", len(servers))
		}
		for name, server := range servers {
			if server.maxEventBytes != 2048 {
				t.Errorf("server %q takes the event cap %d, want 2048",
					name, server.maxEventBytes)
			}
			if server.guardEvery != 5*time.Minute {
				t.Errorf("server %q runs its guard every %v, want 5m",
					name, server.guardEvery)
			}
		}
	})
	t.Run("default cap", func(t *testing.T) {
		servers, _, err := resolveDocument(t, oneServer("agent", "mcp", "/mcp/agent"))
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		server := servers["agent"]
		if server == nil {
			t.Fatal("resolve returned no agent server")
		}
		if server.maxEventBytes != 1<<20 {
			t.Errorf("the server takes the event cap %d, want %d",
				server.maxEventBytes, 1<<20)
		}
		if server.guardEvery != 5*time.Minute {
			t.Errorf("the server runs its guard every %v, want 5m", server.guardEvery)
		}
	})
}

// TestTheResultCapIsReadFromTheValue checks that the cap is read from max-result-bytes.
func TestTheResultCapIsReadFromTheValue(t *testing.T) {
	_, got, err := resolveDocument(t,
		`{"mcp":{"max-result-bytes":4096,"servers":{"agent":{"endpoint":"mcp","path":"/mcp/agent"}}}}`)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.resultBytes != 4096 {
		t.Errorf("the result cap is %d, want 4096", got.resultBytes)
	}
}

// TestTheEventCapIsReadFromTheValue checks that the cap is read from
// max-event-bytes.
func TestTheEventCapIsReadFromTheValue(t *testing.T) {
	servers, _, err := resolveDocument(t,
		`{"mcp":{"max-event-bytes":2048,"servers":{"agent":{"endpoint":"mcp","path":"/mcp/agent"}}}}`)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	server := servers["agent"]
	if server == nil {
		t.Fatal("resolve returned no agent server")
	}
	if server.maxEventBytes != 2048 {
		t.Errorf("the server's event cap is %d, want 2048", server.maxEventBytes)
	}
}

// TestANonPositiveEventCapIsRefused checks that a zero or negative event cap is
// refused, naming the key and the value.
func TestANonPositiveEventCapIsRefused(t *testing.T) {
	for _, value := range []string{"0", "-1"} {
		t.Run(value, func(t *testing.T) {
			document := `{"mcp":{"max-event-bytes":` + value +
				`,"servers":{"agent":{"endpoint":"mcp","path":"/mcp/agent"}}}}`
			_, _, err := resolveDocument(t, document)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("resolve returned %v, want ErrInvalidConfig", err)
			}
			want := fmt.Sprintf("%v: mcp.max-event-bytes is %s; it has to be positive, because it "+
				"bounds the payload of one event of a subscription, and leaving the key out "+
				"takes the default of %d bytes", ErrInvalidConfig, value, defaultMaxEventBytes)
			if err.Error() != want {
				t.Errorf("the error is\n%s\nwant\n%s", err.Error(), want)
			}
		})
	}
}

// TestANonPositiveResultCapIsRefused checks that a zero or negative cap is refused.
func TestANonPositiveResultCapIsRefused(t *testing.T) {
	for _, value := range []string{"0", "-1"} {
		t.Run(value, func(t *testing.T) {
			document := `{"mcp":{"max-result-bytes":` + value +
				`,"servers":{"agent":{"endpoint":"mcp","path":"/mcp/agent"}}}}`
			_, _, err := resolveDocument(t, document)
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("resolve returned %v, want ErrInvalidConfig", err)
			}
			for _, want := range []string{"mcp.max-result-bytes", value} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error does not name %q: %v", want, err)
				}
			}
		})
	}
}

// TestABadServerNameIsRefused checks that a name outside the server-name domain is refused.
func TestABadServerNameIsRefused(t *testing.T) {
	for _, name := range []string{"Agent", "1agent", "agent_x", "agent ", "-agent", ""} {
		label := name
		if label == "" {
			label = "empty"
		}
		t.Run(label, func(t *testing.T) {
			_, _, err := resolveDocument(t, oneServer(name, "mcp", "/mcp/agent"))
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("resolve returned %v, want ErrInvalidConfig", err)
			}
			for _, want := range []string{"mcp.servers", name} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error does not name %q: %v", want, err)
				}
			}
		})
	}
}

// TestAMissingEndpointIsRefused checks that an entry without an endpoint is refused.
func TestAMissingEndpointIsRefused(t *testing.T) {
	_, _, err := resolveDocument(t,
		`{"mcp":{"servers":{"agent":{"path":"/mcp/agent"}}}}`)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("resolve returned %v, want ErrInvalidConfig", err)
	}
	if !strings.Contains(err.Error(), "mcp.servers.agent.endpoint") {
		t.Errorf("the error does not name the key path: %v", err)
	}
}

// TestAMissingPathIsRefused checks that an entry without a path is refused.
func TestAMissingPathIsRefused(t *testing.T) {
	_, _, err := resolveDocument(t,
		`{"mcp":{"servers":{"agent":{"endpoint":"mcp"}}}}`)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("resolve returned %v, want ErrInvalidConfig", err)
	}
	if !strings.Contains(err.Error(), "mcp.servers.agent.path") {
		t.Errorf("the error does not name the key path: %v", err)
	}
}

// TestANonCanonicalPathIsRefused checks that a path gin would rewrite is refused.
func TestANonCanonicalPathIsRefused(t *testing.T) {
	for _, path := range []string{"/mcp//agent", "/mcp/./agent", "mcp/agent"} {
		t.Run(path, func(t *testing.T) {
			_, _, err := resolveDocument(t, oneServer("agent", "mcp", path))
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("resolve returned %v, want ErrInvalidConfig", err)
			}
			for _, want := range []string{"mcp.servers.agent.path", path} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error does not name %q: %v", want, err)
				}
			}
		})
	}
}

// TestADynamicPathIsRefused checks that a path with a colon or star in a segment is refused.
func TestADynamicPathIsRefused(t *testing.T) {
	for _, path := range []string{"/mcp/:agent", "/mcp/*rest"} {
		t.Run(path, func(t *testing.T) {
			_, _, err := resolveDocument(t, oneServer("agent", "mcp", path))
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("resolve returned %v, want ErrInvalidConfig", err)
			}
			if !strings.Contains(err.Error(), "mcp.servers.agent.path") {
				t.Errorf("the error does not name the key path: %v", err)
			}
		})
	}
}

// TestAnUnknownServerKeyIsRefused checks that an unknown key inside an entry is
// refused, naming the keys a server takes.
func TestAnUnknownServerKeyIsRefused(t *testing.T) {
	_, _, err := resolveDocument(t,
		`{"mcp":{"servers":{"agent":{"endpoint":"mcp","path":"/mcp/agent","toools":[]}}}}`)
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("resolve returned %v, want ErrInvalidConfig", err)
	}
	for _, want := range []string{"mcp.servers.agent", "toools", "endpoint", "path"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not name %q: %v", want, err)
		}
	}
}

// TestAValueFromANonPrimarySourceIsIgnored checks that only the primary configuration
// source is read.
func TestAValueFromANonPrimarySourceIsIgnored(t *testing.T) {
	t.Setenv("MCPTEST_MCP__MAX_RESULT_BYTES", "999")
	t.Setenv("MCPTEST_MCP__SERVERS",
		`{"from-env":{"endpoint":"mcp","path":"/mcp/env"}}`)

	servers, got, err := resolveDocument(t,
		`{"mcp":{"max-result-bytes":4096,"servers":{"agent":{"endpoint":"mcp","path":"/mcp/agent"}}}}`)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.resultBytes != 4096 {
		t.Errorf("the result cap is %d, want the primary source's 4096; a value from the "+
			"environment is ignored", got.resultBytes)
	}
	if _, ok := servers["agent"]; !ok {
		t.Errorf("the primary source's server is missing: %v", servers)
	}
	if _, ok := servers["from-env"]; ok {
		t.Errorf("the server set decoded as %v, and the environment's value was applied; "+
			"a primary-source-only item ignores the environment", servers)
	}
}

// TestNoConfiguredServerResolvesToAnEmptySet checks that an absent or empty servers
// map resolves to no servers.
func TestNoConfiguredServerResolvesToAnEmptySet(t *testing.T) {
	for name, document := range map[string]string{
		"absent": `{}`,
		"empty":  `{"mcp":{"servers":{}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			servers, _, err := resolveDocument(t, document)
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if len(servers) != 0 {
				t.Errorf("resolve returned %d servers, want none", len(servers))
			}
		})
	}
}

// TestAPathWithARefusedCharacterIsRefused checks that a colon, a star, a
// character outside RFC 3986 pchar or a percent-encoding anywhere in a segment
// is refused.
func TestAPathWithARefusedCharacterIsRefused(t *testing.T) {
	for i, path := range []string{
		"/mcp/a:b", "/mcp/a*b", "/mcp/a?x=1", "/mcp/a#f", "/mcp/a b",
		"/mcp/a%2Fb", "/mcp/a%3Ab", "/mcp/%61gent",
	} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			_, _, err := resolveDocument(t, oneServer("agent", "mcp", path))
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("resolve returned %v, want ErrInvalidConfig", err)
			}
			if !strings.Contains(err.Error(), "mcp.servers.agent.path") {
				t.Errorf("the error does not name the key path: %v", err)
			}
		})
	}
}

// TestATrailingSlashPathIsAccepted checks that a trailing slash is accepted and
// kept in the server's path.
func TestATrailingSlashPathIsAccepted(t *testing.T) {
	servers, _, err := resolveDocument(t, oneServer("agent", "mcp", "/mcp/agent/"))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got := servers["agent"].path; got != "/mcp/agent/" {
		t.Errorf("the server's path is %q, want the trailing slash kept", got)
	}
}
