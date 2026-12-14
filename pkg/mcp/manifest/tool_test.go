package manifest

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// TestDecodeToolExtensionRejectsMalformedShapes checks that a missing hint, an
// unknown member, a null extension or a member of the wrong type is refused
// rather than read as a zero value.
func TestDecodeToolExtensionRejectsMalformedShapes(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"null extension", `null`, "null"},
		{"not an object", `[]`, "not a JSON object"},
		{"unknown member", `{"servers":["agent"],"read_only":true,"destructive":false,"idempotent":true,"color":"red"}`, `"color"`},
		{"missing servers", `{"read_only":true,"destructive":false,"idempotent":true}`, `"servers"`},
		{"missing read_only", `{"servers":["agent"],"destructive":false,"idempotent":true}`, `"read_only"`},
		{"missing destructive", `{"servers":["agent"],"read_only":true,"idempotent":true}`, `"destructive"`},
		{"missing idempotent", `{"servers":["agent"],"read_only":true,"destructive":false}`, `"idempotent"`},
		{"empty servers", `{"servers":[],"read_only":true,"destructive":false,"idempotent":true}`, "no server"},
		{"server name off the domain", `{"servers":["Agent"],"read_only":true,"destructive":false,"idempotent":true}`, `"Agent"`},
		{"servers not a list", `{"servers":"agent","read_only":true,"destructive":false,"idempotent":true}`, `"servers"`},
		{"servers null", `{"servers":null,"read_only":true,"destructive":false,"idempotent":true}`, `"servers"`},
		{"a repeated member", `{"servers":["agent"],"read_only":true,"read_only":false,"destructive":false,"idempotent":true}`, `"read_only"`},
		{"a repeated server name", `{"servers":["agent","agent"],"read_only":true,"destructive":false,"idempotent":true}`, `"agent"`},
		{"read_only not a boolean", `{"servers":["agent"],"read_only":"yes","destructive":false,"idempotent":true}`, `"read_only"`},
		{"destructive null", `{"servers":["agent"],"read_only":true,"destructive":null,"idempotent":true}`, `"destructive"`},
		{"idempotent not a boolean", `{"servers":["agent"],"read_only":true,"destructive":false,"idempotent":1}`, `"idempotent"`},
		{"description not a string", `{"servers":["agent"],"description":3,"read_only":true,"destructive":false,"idempotent":true}`, `"description"`},
		{"open_world null", `{"servers":["agent"],"read_only":true,"destructive":false,"idempotent":true,"open_world":null}`, `"open_world"`},
		{"open_world not a boolean", `{"servers":["agent"],"read_only":true,"destructive":false,"idempotent":true,"open_world":"no"}`, `"open_world"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, reason := decodeToolExtension(json.RawMessage(c.raw))
			if reason == "" {
				t.Fatal("the extension was accepted, want a refusal")
			}
			if !strings.Contains(reason, c.want) {
				t.Errorf("the reason %q does not name %q", reason, c.want)
			}
		})
	}
}

// TestDecodeToolExtensionReadsEveryMember checks a usable extension, with the
// optional members present and absent.
func TestDecodeToolExtensionReadsEveryMember(t *testing.T) {
	got, reason := decodeToolExtension(json.RawMessage(
		`{"servers":["agent","user"],"description":"Read","read_only":true,` +
			`"destructive":false,"idempotent":true,"open_world":true}`))
	if reason != "" {
		t.Fatalf("the extension was refused: %s", reason)
	}
	if len(got.Servers) != 2 || got.Servers[0] != "agent" || got.Servers[1] != "user" {
		t.Errorf("the servers are %v", got.Servers)
	}
	if got.Description != "Read" || !got.ReadOnly || got.Destructive || !got.Idempotent {
		t.Errorf("the extension reads %+v", got)
	}
	if got.OpenWorld == nil || !*got.OpenWorld {
		t.Errorf("open_world reads %v, want true", got.OpenWorld)
	}

	absent, reason := decodeToolExtension(json.RawMessage(
		`{"servers":["agent"],"read_only":false,"destructive":true,"idempotent":false}`))
	if reason != "" {
		t.Fatalf("the extension was refused: %s", reason)
	}
	if absent.OpenWorld != nil {
		t.Errorf("an absent open_world reads %v, want nil", absent.OpenWorld)
	}
}

// TestBuildToolFillsTheDefinitionAndTarget checks the name, title, description
// precedence, annotations and target of a built tool.
func TestBuildToolFillsTheDefinitionAndTarget(t *testing.T) {
	operations, components := tasksFixture(t)
	spec := speedhttp.Spec{Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeTenants}

	t.Run("the export's description wins", func(t *testing.T) {
		op := operationByID(t, operations, "tasks.get")
		extension, reason := decodeToolExtension(op.Extension)
		if reason != "" {
			t.Fatalf("decoding the extension: %s", reason)
		}
		built, err := buildTool(op, spec, "test.tasks", components, extension)
		if err != nil {
			t.Fatalf("building the tool: %v", err)
		}
		if built.Definition.Name != "tasks.get" {
			t.Errorf("the name is %q", built.Definition.Name)
		}
		if built.Definition.Title != "Read a task" {
			t.Errorf("the title is %q", built.Definition.Title)
		}
		if built.Definition.Description != "Read a task by its identifier" {
			t.Errorf("the description is %q", built.Definition.Description)
		}
		annotations := built.Definition.Annotations
		if annotations == nil || !annotations.ReadOnlyHint || !annotations.IdempotentHint {
			t.Errorf("the annotations are %+v", annotations)
		}
		if annotations.DestructiveHint == nil || *annotations.DestructiveHint {
			t.Errorf("destructiveHint is %v, want false", annotations.DestructiveHint)
		}
		if annotations.OpenWorldHint != nil {
			t.Errorf("openWorldHint is %v, and the extension declares none", annotations.OpenWorldHint)
		}
		if built.Module != "test.tasks" || built.Endpoint != "api" ||
			built.Method != "GET" ||
			built.Path != "/api/v1/tenants/{tenant}/tasks/{task}" {
			t.Errorf("the target facts are %+v", built)
		}
		if !slices.Equal(built.PathParams, []string{"tenant", "task"}) {
			t.Errorf("the path parameters are %v", built.PathParams)
		}
		if !slices.Equal(built.Query, []string{"fields"}) {
			t.Errorf("the query parameters are %v", built.Query)
		}
		if built.Body {
			t.Error("the GET tool takes a body")
		}
		if !built.Tenanted {
			t.Error("the tenants-scope tool is not marked tenanted")
		}
		if built.SuccessMediaType != "application/json" || built.Stream {
			t.Errorf("success media type is %q and stream is %v", built.SuccessMediaType, built.Stream)
		}
	})

	t.Run("the operation's description is the fallback", func(t *testing.T) {
		op := operationByID(t, operations, "tasks.patch")
		extension, _ := decodeToolExtension(op.Extension)
		built, err := buildTool(op, spec, "test.tasks", components, extension)
		if err != nil {
			t.Fatalf("building the tool: %v", err)
		}
		if built.Definition.Description != "Updates one task." {
			t.Errorf("the description is %q", built.Definition.Description)
		}
		if built.Definition.Annotations.OpenWorldHint == nil || *built.Definition.Annotations.OpenWorldHint {
			t.Errorf("openWorldHint is %v, want false", built.Definition.Annotations.OpenWorldHint)
		}
		if !built.Body {
			t.Error("the PATCH tool takes no body")
		}
	})

	t.Run("the summary is the last fallback", func(t *testing.T) {
		op := fragmentOperation{
			OperationID: "tasks.summary",
			Method:      "get",
			Summary:     "The summary",
			Responses: map[string]fragmentResponse{
				"204": {},
			},
		}
		built, err := buildTool(op, speedhttp.Spec{Endpoint: "api", Scope: speedhttp.ScopeSystem},
			"test.tasks", nil, speedhttp.ToolExtension{Servers: []string{"agent"}})
		if err != nil {
			t.Fatalf("building the tool: %v", err)
		}
		if built.Definition.Description != "The summary" {
			t.Errorf("the description is %q", built.Definition.Description)
		}
		if built.Tenanted {
			t.Error("a system-scope tool is marked tenanted")
		}
		if built.SuccessMediaType != "" || built.Stream {
			t.Errorf("success media type is %q and stream is %v", built.SuccessMediaType, built.Stream)
		}
	})
}

// TestAnnotationsFollowTheExtension checks that each annotation reads its own
// hint, so swapping two of them is caught, and that a destructive export says so.
func TestAnnotationsFollowTheExtension(t *testing.T) {
	operations, components := tasksFixture(t)
	spec := speedhttp.Spec{Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeTenants}

	patch := operationByID(t, operations, "tasks.patch")
	extension, reason := decodeToolExtension(patch.Extension)
	if reason != "" {
		t.Fatalf("decoding the extension: %s", reason)
	}
	built, err := buildTool(patch, spec, "test.tasks", components, extension)
	if err != nil {
		t.Fatalf("building the tool: %v", err)
	}
	annotations := built.Definition.Annotations
	if annotations.ReadOnlyHint {
		t.Error("tasks.patch reports readOnlyHint true")
	}
	if !annotations.IdempotentHint {
		t.Error("tasks.patch reports idempotentHint false")
	}
	if annotations.DestructiveHint == nil || *annotations.DestructiveHint {
		t.Errorf("tasks.patch reports destructiveHint %v, want false", annotations.DestructiveHint)
	}

	destructive := operationByID(t, operations, "tasks.get")
	builtDestructive, err := buildTool(destructive, spec, "test.tasks", components, speedhttp.ToolExtension{
		Servers:     []string{"agent"},
		ReadOnly:    true,
		Destructive: true,
		Idempotent:  true,
	})
	if err != nil {
		t.Fatalf("building the destructive tool: %v", err)
	}
	destructiveAnnotations := builtDestructive.Definition.Annotations
	if destructiveAnnotations.DestructiveHint == nil || !*destructiveAnnotations.DestructiveHint {
		t.Errorf("a destructive export reports destructiveHint %v, want true",
			destructiveAnnotations.DestructiveHint)
	}
}

// TestEveryBuiltToolRegistersWithoutPanicOrLogLine checks that the definitions
// the rules produce are accepted by the SDK at registration time.
func TestEveryBuiltToolRegistersWithoutPanicOrLogLine(t *testing.T) {
	operations, components := tasksFixture(t)
	spec := speedhttp.Spec{Endpoint: "api", Prefix: "api", Version: "v1", Scope: speedhttp.ScopeTenants}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	sdkServer := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "test", Version: "1"},
		&mcpsdk.ServerOptions{Logger: logger})
	for _, op := range operations {
		if op.Extension == nil {
			continue
		}
		extension, reason := decodeToolExtension(op.Extension)
		if reason != "" {
			t.Fatalf("decoding the extension of %q: %s", op.OperationID, reason)
		}
		built, err := buildTool(op, spec, "test.tasks", components, extension)
		if err != nil {
			t.Fatalf("building the tool %q: %v", op.OperationID, err)
		}
		if recovered := registerTool(sdkServer, built.Definition); recovered != nil {
			t.Errorf("registering the tool %q panicked: %v", op.OperationID, recovered)
		}
	}
	for _, record := range logRecords(t, logs.String()) {
		t.Errorf("registering the tools logged %v", record)
	}
}

// registerTool adds the tool to server and reports a panic instead of letting
// the test crash.
func registerTool(server *mcpsdk.Server, def *mcpsdk.Tool) (recovered any) {
	defer func() { recovered = recover() }()
	server.AddTool(def, func(context.Context, *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		return nil, nil
	})
	return nil
}

func logRecords(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decoding the log line %q: %v", line, err)
		}
		out = append(out, record)
	}
	return out
}
