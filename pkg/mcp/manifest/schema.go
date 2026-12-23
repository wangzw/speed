package manifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// fragmentOperation is one operation read out of a Spec's OpenAPI fragment.
// Extension is nil when the operation carries no x-speed-mcp extension.
// PathItemParameters reports that the operation's path item declared
// parameters of its own.
type fragmentOperation struct {
	Path               string
	Method             string
	OperationID        string                      `json:"operationId"`
	Summary            string                      `json:"summary"`
	Description        string                      `json:"description"`
	Parameters         []fragmentParameter         `json:"parameters"`
	RequestBody        *fragmentRequestBody        `json:"requestBody"`
	Responses          map[string]fragmentResponse `json:"responses"`
	Extension          json.RawMessage             `json:"-"`
	PathItemParameters bool                        `json:"-"`
}

type fragmentParameter struct {
	Ref           string          `json:"$ref"`
	Name          string          `json:"name"`
	In            string          `json:"in"`
	Required      bool            `json:"required"`
	Description   string          `json:"description"`
	Schema        json.RawMessage `json:"schema"`
	PathRemainder json.RawMessage `json:"x-speed-path-remainder"`
}

type fragmentRequestBody struct {
	Ref      string                       `json:"$ref"`
	Required bool                         `json:"required"`
	Content  map[string]fragmentMediaType `json:"content"`
}

type fragmentMediaType struct {
	Schema json.RawMessage `json:"schema"`
}

type fragmentResponse struct {
	Ref     string                       `json:"$ref"`
	Content map[string]fragmentMediaType `json:"content"`
}

// parseFragment reads every operation of document in path order and method
// order, together with the fragment's component schemas by name.
func parseFragment(document []byte) ([]fragmentOperation, map[string]json.RawMessage, error) {
	var top struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(document, &top); err != nil {
		return nil, nil, fmt.Errorf("reading the fragment: %w", err)
	}
	// The order operations of one path are read in, matching the order the
	// contract generator writes them.
	methods := [...]string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}
	var operations []fragmentOperation
	for _, path := range slices.Sorted(maps.Keys(top.Paths)) {
		item := top.Paths[path]
		_, pathItemParameters := item["parameters"]
		for _, method := range methods {
			raw, ok := item[method]
			if !ok {
				continue
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				return nil, nil, fmt.Errorf("reading the %s %s operation: %w",
					strings.ToUpper(method), path, err)
			}
			var op fragmentOperation
			if err := json.Unmarshal(raw, &op); err != nil {
				return nil, nil, fmt.Errorf("reading the %s %s operation: %w",
					strings.ToUpper(method), path, err)
			}
			op.Extension = fields[speedhttp.ToolExtensionKey]
			op.Path = path
			op.Method = method
			op.PathItemParameters = pathItemParameters
			operations = append(operations, op)
		}
	}
	return operations, top.Components.Schemas, nil
}

// inputSchema returns the tool input schema of op: an object whose properties
// are the path parameters, the query parameters and, when the operation takes a
// JSON request body, a "body" property. A tenanted operation leaves "tenant"
// out, because the tenant comes from the token's bound tenant.
func (op fragmentOperation) inputSchema(components map[string]json.RawMessage, tenanted bool) (map[string]any, error) {
	properties := make(map[string]any, len(op.Parameters)+1)
	defs := make(map[string]any)
	var required []string
	for _, parameter := range op.Parameters {
		if parameter.In != "path" && parameter.In != "query" {
			continue
		}
		if tenanted && parameter.In == "path" && parameter.Name == "tenant" {
			continue
		}
		schema, err := schemaObject(parameter.Schema)
		if err != nil {
			return nil, fmt.Errorf("the schema of the %s parameter %q: %w",
				parameter.In, parameter.Name, err)
		}
		if err := relocate(schema, components, defs, make(map[string]bool)); err != nil {
			return nil, fmt.Errorf("the schema of the %s parameter %q: %w",
				parameter.In, parameter.Name, err)
		}
		if parameter.Description != "" {
			schema["description"] = parameter.Description
		}
		properties[parameter.Name] = schema
		if parameter.In == "path" || parameter.Required {
			required = append(required, parameter.Name)
		}
	}
	if op.RequestBody != nil {
		body, ok := mediaTypeEntry(op.RequestBody.Content, jsonMediaType)
		if !ok {
			return nil, fmt.Errorf("the request body declares no %s schema", jsonMediaType)
		}
		schema, err := schemaObject(body.Schema)
		if err != nil {
			return nil, fmt.Errorf("the schema of the request body: %w", err)
		}
		if err := relocate(schema, components, defs, make(map[string]bool)); err != nil {
			return nil, fmt.Errorf("the schema of the request body: %w", err)
		}
		properties["body"] = schema
		if op.RequestBody.Required {
			required = append(required, "body")
		}
	}
	out := map[string]any{
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	if len(defs) > 0 {
		out["$defs"] = defs
	}
	return out, nil
}

// outputSchema returns the tool output schema of op, or nil when the success
// response has no body or its body schema is not an object.
func (op fragmentOperation) outputSchema(components map[string]json.RawMessage) (map[string]any, error) {
	for _, status := range successStatuses(op.Responses) {
		media, ok := mediaTypeEntry(op.Responses[status].Content, jsonMediaType)
		if !ok || len(bytes.TrimSpace(media.Schema)) == 0 {
			continue
		}
		schema, err := schemaObject(media.Schema)
		if err != nil {
			return nil, fmt.Errorf("the schema of the %s response: %w", status, err)
		}
		root, err := dereferenceRoot(schema, components)
		if err != nil {
			return nil, fmt.Errorf("the schema of the %s response: %w", status, err)
		}
		if !objectSchema(root, components) {
			return nil, nil
		}
		if _, typed := root["type"]; !typed {
			root["type"] = "object"
		}
		defs := make(map[string]any)
		if err := relocate(root, components, defs, make(map[string]bool)); err != nil {
			return nil, fmt.Errorf("the schema of the %s response: %w", status, err)
		}
		if len(defs) > 0 {
			root["$defs"] = defs
		}
		return root, nil
	}
	return nil, nil
}

// dereferenceRoot follows a root $ref into the component it names, so the
// component itself is the output schema and only its other references move into
// $defs.
func dereferenceRoot(schema map[string]any, components map[string]json.RawMessage) (map[string]any, error) {
	for range 8 {
		ref, ok := schema["$ref"].(string)
		if !ok {
			return schema, nil
		}
		name, local := strings.CutPrefix(ref, "#/components/schemas/")
		if !local {
			return nil, fmt.Errorf("the root $ref points at %q, outside #/components/schemas/", ref)
		}
		raw, declared := components[name]
		if !declared {
			return nil, fmt.Errorf("the root $ref points at %q, which the fragment does not declare", ref)
		}
		resolved, err := schemaObject(raw)
		if err != nil {
			return nil, fmt.Errorf("the component schema %q: %w", name, err)
		}
		schema = resolved
	}
	return nil, fmt.Errorf("the root $ref refers to a schema that refers back to it")
}

const jsonMediaType = "application/json"

// mediaTypeEntry returns the entry of content whose media type has base as its
// lower-case base type. Media types compare by base type, so parameters and
// case do not take part.
func mediaTypeEntry(content map[string]fragmentMediaType, base string) (fragmentMediaType, bool) {
	for _, mediaType := range slices.Sorted(maps.Keys(content)) {
		if baseMediaType(mediaType) == base {
			return content[mediaType], true
		}
	}
	return fragmentMediaType{}, false
}

// successStatuses returns the 2xx response statuses in ascending order.
func successStatuses(responses map[string]fragmentResponse) []string {
	var statuses []string
	for status := range responses {
		if len(status) == 3 && status[0] == '2' &&
			status[1] >= '0' && status[1] <= '9' && status[2] >= '0' && status[2] <= '9' {
			statuses = append(statuses, status)
		}
	}
	slices.Sort(statuses)
	return statuses
}

// schemaObject reads one JSON Schema value, which has to be a JSON object.
func schemaObject(raw json.RawMessage) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, fmt.Errorf("it is not a JSON Schema object: %w", err)
	}
	if schema == nil {
		return nil, fmt.Errorf("it is null, not a JSON Schema object")
	}
	return schema, nil
}

// relocate moves every local component schema a schema refers to into defs,
// rewrites the reference to point at #/$defs, and follows the moved schema's own
// references so they are moved too.
func relocate(value any, components map[string]json.RawMessage, defs map[string]any,
	moved map[string]bool,
) error {
	switch node := value.(type) {
	case map[string]any:
		if ref, ok := node["$ref"].(string); ok {
			if name, local := strings.CutPrefix(ref, "#/components/schemas/"); local {
				if !moved[name] {
					raw, ok := components[name]
					if !ok {
						return fmt.Errorf("it refers to %q, which the fragment does not declare",
							name)
					}
					component, err := schemaObject(raw)
					if err != nil {
						return fmt.Errorf("the component schema %q: %w", name, err)
					}
					moved[name] = true
					defs[name] = component
					if err := relocate(component, components, defs, moved); err != nil {
						return err
					}
				}
				node["$ref"] = "#/$defs/" + name
			}
		}
		for _, child := range node {
			if err := relocate(child, components, defs, moved); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range node {
			if err := relocate(child, components, defs, moved); err != nil {
				return err
			}
		}
	}
	return nil
}

// objectSchema reports whether schema is an object schema, following local
// component references and treating a schema that lists properties as an object.
func objectSchema(schema map[string]any, components map[string]json.RawMessage) bool {
	for range 8 {
		ref, ok := schema["$ref"].(string)
		if !ok {
			break
		}
		name, local := strings.CutPrefix(ref, "#/components/schemas/")
		if !local {
			return false
		}
		raw, ok := components[name]
		if !ok {
			return false
		}
		resolved, err := schemaObject(raw)
		if err != nil {
			return false
		}
		schema = resolved
	}
	if schema["type"] == "object" {
		return true
	}
	if _, typed := schema["type"]; !typed {
		_, hasProperties := schema["properties"]
		return hasProperties
	}
	return false
}

// scalarSchema reports whether schema is a scalar schema, following local
// component references.
func scalarSchema(schema map[string]any, components map[string]json.RawMessage) bool {
	for range 8 {
		ref, ok := schema["$ref"].(string)
		if !ok {
			break
		}
		name, local := strings.CutPrefix(ref, "#/components/schemas/")
		if !local {
			return false
		}
		raw, ok := components[name]
		if !ok {
			return false
		}
		resolved, err := schemaObject(raw)
		if err != nil {
			return false
		}
		schema = resolved
	}
	switch schema["type"] {
	case "string", "integer", "number", "boolean":
		return true
	}
	return false
}
