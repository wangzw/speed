package manifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// tasksFixture reads the hand-written fragment the tool tests share.
func tasksFixture(t *testing.T) ([]fragmentOperation, map[string]json.RawMessage) {
	t.Helper()
	document, err := os.ReadFile(filepath.Join("testdata", "tasks.json"))
	if err != nil {
		t.Fatalf("reading the fragment fixture: %v", err)
	}
	operations, components, err := parseFragment(document)
	if err != nil {
		t.Fatalf("parsing the fragment fixture: %v", err)
	}
	return operations, components
}

func operationByID(t *testing.T, operations []fragmentOperation, id string) fragmentOperation {
	t.Helper()
	for _, op := range operations {
		if op.OperationID == id {
			return op
		}
	}
	t.Fatalf("the fragment has no operation %q", id)
	return fragmentOperation{}
}

// canonicalJSON marshals value so two schemas compare byte for byte regardless
// of how their objects were built.
func canonicalJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshaling %v: %v", value, err)
	}
	return string(raw)
}

// TestInputSchemaMatchesTheTenantScopedExample checks the input schema of a
// tenants-scope operation: the tenant path parameter is dropped, both remaining
// parameters are required, and the body schema is moved into $defs.
func TestInputSchemaMatchesTheTenantScopedExample(t *testing.T) {
	operations, components := tasksFixture(t)
	op := operationByID(t, operations, "tasks.patch")

	got, err := op.inputSchema(components, true)
	if err != nil {
		t.Fatalf("building the input schema: %v", err)
	}
	want := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"task": map[string]any{"type": "string", "description": "任务的标识"},
			"body": map[string]any{"$ref": "#/$defs/TaskPatch"},
		},
		"required":             []string{"task", "body"},
		"additionalProperties": false,
		"$defs": map[string]any{
			"TaskPatch": map[string]any{
				"type":       "object",
				"properties": map[string]any{"title": map[string]any{"type": "string"}},
			},
		},
	}
	if got, want := canonicalJSON(t, got), canonicalJSON(t, want); got != want {
		t.Errorf("the input schema is\n%s\nwant\n%s", got, want)
	}
}

// TestInputSchemaHonoursQueryRequiredAndDescriptions checks that a query
// parameter is required only when the fragment says so, and that both parameter
// descriptions reach the property.
func TestInputSchemaHonoursQueryRequiredAndDescriptions(t *testing.T) {
	operations, components := tasksFixture(t)
	op := operationByID(t, operations, "tasks.get")

	got, err := op.inputSchema(components, true)
	if err != nil {
		t.Fatalf("building the input schema: %v", err)
	}
	want := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"task": map[string]any{"type": "string", "description": "任务的标识"},
			"fields": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Fields to return.",
			},
		},
		"required":             []string{"task"},
		"additionalProperties": false,
	}
	if got, want := canonicalJSON(t, got), canonicalJSON(t, want); got != want {
		t.Errorf("the input schema is\n%s\nwant\n%s", got, want)
	}
}

// TestInputSchemaKeepsATenantPathParameterWhenNotTenanted checks that only a
// tenants-scope operation drops the tenant path parameter.
func TestInputSchemaKeepsATenantPathParameterWhenNotTenanted(t *testing.T) {
	op := fragmentOperation{
		Path: "/{tenant}/tasks/{task}",
		Parameters: []fragmentParameter{
			{Name: "tenant", In: "path", Required: true, Schema: json.RawMessage(`{"type":"string"}`)},
			{Name: "task", In: "path", Required: true, Schema: json.RawMessage(`{"type":"string"}`)},
		},
	}
	got, err := op.inputSchema(nil, false)
	if err != nil {
		t.Fatalf("building the input schema: %v", err)
	}
	properties, ok := got["properties"].(map[string]any)
	if !ok {
		t.Fatalf("the input schema carries no properties: %v", got)
	}
	if _, kept := properties["tenant"]; !kept {
		t.Error("a system-scope operation dropped its tenant path parameter")
	}
	if _, kept := properties["task"]; !kept {
		t.Error("the input schema dropped the task property")
	}
	required, _ := got["required"].([]string)
	if !slices.Contains(required, "tenant") {
		t.Errorf("the tenant path parameter is not required: %v", required)
	}
}

// TestInputSchemaKeepsAQueryParameterNamedTenant checks that dropping the
// tenant drops the path parameter only.
func TestInputSchemaKeepsAQueryParameterNamedTenant(t *testing.T) {
	op := fragmentOperation{Parameters: []fragmentParameter{
		{Name: "tenant", In: "query", Schema: json.RawMessage(`{"type":"string"}`)},
	}}
	got, err := op.inputSchema(nil, true)
	if err != nil {
		t.Fatalf("building the input schema: %v", err)
	}
	properties, ok := got["properties"].(map[string]any)
	if !ok {
		t.Fatalf("the input schema carries no properties: %v", got)
	}
	if _, kept := properties["tenant"]; !kept {
		t.Error("the query parameter named tenant was dropped too")
	}
}

// TestInputSchemaHonoursBodyRequired checks that the body property is required
// only when the request body is.
func TestInputSchemaHonoursBodyRequired(t *testing.T) {
	for _, required := range []bool{true, false} {
		op := fragmentOperation{
			Method: "post",
			RequestBody: &fragmentRequestBody{
				Required: required,
				Content: map[string]fragmentMediaType{
					jsonMediaType: {Schema: json.RawMessage(`{"type":"object"}`)},
				},
			},
		}
		got, err := op.inputSchema(nil, false)
		if err != nil {
			t.Fatalf("building the input schema: %v", err)
		}
		requiredNames, _ := got["required"].([]string)
		hasBody := false
		for _, name := range requiredNames {
			if name == "body" {
				hasBody = true
			}
		}
		if hasBody != required {
			t.Errorf("with the body required=%v the required list is %v", required, requiredNames)
		}
		if _, declared := got["properties"].(map[string]any)["body"]; !declared {
			t.Error("the input schema carries no body property")
		}
	}
}

// TestOutputSchemaDereferencesTheRootAndMovesTransitiveReferences checks the
// output schema of an object response: the root $ref is dereferenced in place,
// so the referenced component is the root, and that component's own reference
// moves into $defs.
func TestOutputSchemaDereferencesTheRootAndMovesTransitiveReferences(t *testing.T) {
	operations, components := tasksFixture(t)
	op := operationByID(t, operations, "tasks.get")

	got, err := op.outputSchema(components)
	if err != nil {
		t.Fatalf("building the output schema: %v", err)
	}
	want := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":    map[string]any{"type": "string"},
			"patch": map[string]any{"$ref": "#/$defs/TaskPatch"},
		},
		"required": []any{"id"},
		"$defs": map[string]any{
			"TaskPatch": map[string]any{
				"type":       "object",
				"properties": map[string]any{"title": map[string]any{"type": "string"}},
			},
		},
	}
	if got, want := canonicalJSON(t, got), canonicalJSON(t, want); got != want {
		t.Errorf("the output schema is\n%s\nwant\n%s", got, want)
	}
}

// TestOutputSchemaFindsTheJSONMediaTypeByBaseType checks that a success JSON
// media type with parameters or different case is found by its base type, in
// the output schema and the request body schema alike.
func TestOutputSchemaFindsTheJSONMediaTypeByBaseType(t *testing.T) {
	op := fragmentOperation{
		OperationID: "items.create",
		Summary:     "Create an item",
		Method:      "post",
		Path:        "/items",
		RequestBody: &fragmentRequestBody{Content: map[string]fragmentMediaType{
			"Application/JSON; Charset=UTF-8": {Schema: json.RawMessage(
				`{"type":"object","properties":{"name":{"type":"string"}}}`)},
		}},
		Responses: map[string]fragmentResponse{
			"200": {Content: map[string]fragmentMediaType{
				"application/json; charset=utf-8": {Schema: json.RawMessage(
					`{"type":"object","properties":{"id":{"type":"string"}}}`)},
			}},
		},
	}
	output, err := op.outputSchema(nil)
	if err != nil {
		t.Fatalf("building the output schema: %v", err)
	}
	if output == nil {
		t.Fatal("the output schema was dropped although the success media type is JSON with a parameter")
	}
	if output["type"] != "object" {
		t.Errorf("the output schema root type is %v, want object", output["type"])
	}
	input, err := op.inputSchema(nil, false)
	if err != nil {
		t.Fatalf("building the input schema: %v", err)
	}
	properties, _ := input["properties"].(map[string]any)
	if _, ok := properties["body"]; !ok {
		t.Errorf("the request body schema was dropped although its media type is JSON in another case: %v", input)
	}
	built, err := buildToolFor(op, speedhttp.Spec{Endpoint: "api", Scope: speedhttp.ScopeSystem},
		"test.items", nil, speedhttp.ToolExtension{Servers: []string{"agent"}, ReadOnly: true, Idempotent: true}, false)
	if err != nil {
		t.Fatalf("building the tool: %v", err)
	}
	if built.Definition.OutputSchema == nil {
		t.Error("the built tool has no output schema although its success media type is JSON with a parameter")
	}
}

// TestOutputSchemaRootCarriesTheObjectType checks that every populated output
// schema states type "object" at its root, as MCP requires.
func TestOutputSchemaRootCarriesTheObjectType(t *testing.T) {
	operations, components := tasksFixture(t)
	for _, id := range []string{"tasks.get", "tasks.patch"} {
		op := operationByID(t, operations, id)
		got, err := op.outputSchema(components)
		if err != nil {
			t.Fatalf("building the output schema of %q: %v", id, err)
		}
		if got["type"] != "object" {
			t.Errorf("the output schema of %q has root type %v, want object", id, got["type"])
		}
	}
}

// TestNoOutputSchemaForANonObjectOrEmptyBody checks that only an object success
// body produces an output schema.
func TestNoOutputSchemaForANonObjectOrEmptyBody(t *testing.T) {
	for name, responses := range map[string]map[string]fragmentResponse{
		"no body": {
			"204": {},
		},
		"array body": {
			"200": {Content: map[string]fragmentMediaType{
				jsonMediaType: {Schema: json.RawMessage(`{"type":"array","items":{"type":"string"}}`)},
			}},
		},
		"empty schema": {
			"200": {Content: map[string]fragmentMediaType{
				jsonMediaType: {Schema: json.RawMessage(`{}`)},
			}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			op := fragmentOperation{Responses: responses}
			got, err := op.outputSchema(nil)
			if err != nil {
				t.Fatalf("building the output schema: %v", err)
			}
			if got != nil {
				t.Errorf("the output schema is %v, want none", got)
			}
		})
	}
}

// TestOutputSchemaGivesATypelessRootTheObjectType checks that an object success
// body that states no type gets type "object" at its root.
func TestOutputSchemaGivesATypelessRootTheObjectType(t *testing.T) {
	op := fragmentOperation{Responses: map[string]fragmentResponse{
		"200": {Content: map[string]fragmentMediaType{
			jsonMediaType: {Schema: json.RawMessage(
				`{"properties":{"id":{"type":"string"}}}`)},
		}},
	}}
	got, err := op.outputSchema(nil)
	if err != nil {
		t.Fatalf("building the output schema: %v", err)
	}
	if got == nil {
		t.Fatal("the typeless object body produced no output schema")
	}
	if got["type"] != "object" {
		t.Errorf("the output schema root type is %v, want object", got["type"])
	}
}

// TestNoOutputSchemaForARootReferenceToANonObject checks that a root $ref
// resolving to a non-object component produces no output schema.
func TestNoOutputSchemaForARootReferenceToANonObject(t *testing.T) {
	op := fragmentOperation{Responses: map[string]fragmentResponse{
		"200": {Content: map[string]fragmentMediaType{
			jsonMediaType: {Schema: json.RawMessage(`{"$ref":"#/components/schemas/Tags"}`)},
		}},
	}}
	components := map[string]json.RawMessage{
		"Tags": json.RawMessage(`{"type":"array","items":{"type":"string"}}`),
	}
	got, err := op.outputSchema(components)
	if err != nil {
		t.Fatalf("building the output schema: %v", err)
	}
	if got != nil {
		t.Errorf("the output schema is %v, want none", got)
	}
}

// TestParseFragmentReadsEveryOperation checks path order, method order, and the
// extension of an operation without one being nil.
func TestParseFragmentReadsEveryOperation(t *testing.T) {
	operations, components := tasksFixture(t)
	byID := make(map[string]int, len(operations))
	for i, op := range operations {
		byID[op.OperationID] = i
	}
	if len(operations) != 3 {
		t.Fatalf("the fragment yielded %d operations, want 3: %v", len(operations), byID)
	}
	get, hasGet := byID["tasks.get"]
	patch, hasPatch := byID["tasks.patch"]
	unexported, hasUnexported := byID["tasks.unexported"]
	if !hasGet || !hasPatch || !hasUnexported {
		t.Fatalf("the fragment is missing an operation: %v", byID)
	}
	if get > patch {
		t.Errorf("tasks.get is read after tasks.patch, and the method order is get then patch")
	}
	if operations[get].Extension == nil {
		t.Error("the exported operation carries no extension")
	}
	if operations[unexported].Extension != nil {
		t.Error("the unexported operation carries an extension")
	}
	if _, declared := components["Task"]; !declared {
		t.Error("the fragment's components were not read")
	}
	if operations[get].Method != "get" || operations[get].Path != "/{tenant}/tasks/{task}" {
		t.Errorf("tasks.get is %s %s", operations[get].Method, operations[get].Path)
	}
}
