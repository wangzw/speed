package manifest

import (
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"slices"
	"strings"

	speedhttp "github.com/vislake/speed/pkg/http"
)

// baseMediaType returns the lower-case base type of a media type, so parameters
// and case do not take part in a comparison.
func baseMediaType(value string) string {
	if parsed, _, err := mime.ParseMediaType(value); err == nil {
		return strings.ToLower(parsed)
	}
	return strings.ToLower(strings.TrimSpace(value))
}

// unsupportedReason returns why op cannot be built as a tool, or "" when it
// can. The shape of the export extension is judged where it is decoded.
func unsupportedReason(op fragmentOperation, components map[string]json.RawMessage) string {
	if op.PathItemParameters {
		return "the path item carries parameters of its own, and a tool reads the " +
			"parameters the operation declares"
	}
	for _, parameter := range op.Parameters {
		if parameter.Ref != "" {
			return "a parameter is a $ref, and a tool does not resolve one"
		}
	}
	if op.RequestBody != nil && op.RequestBody.Ref != "" {
		return "the request body is a $ref, and a tool does not resolve one"
	}
	for _, status := range slices.Sorted(maps.Keys(op.Responses)) {
		if op.Responses[status].Ref != "" {
			return fmt.Sprintf("the %s response is a $ref, and a tool does not resolve one", status)
		}
	}

	for _, parameter := range op.Parameters {
		if parameter.In == "header" || parameter.In == "cookie" {
			return fmt.Sprintf("the parameter %q is read from the %s, and a tool takes "+
				"parameters only from the path, the query and the request body",
				parameter.Name, parameter.In)
		}
		if parameter.In != "path" && parameter.In != "query" {
			return fmt.Sprintf("the parameter %q is read from %q, which is not the path, "+
				"the query, a header or a cookie", parameter.Name, parameter.In)
		}
	}

	if op.RequestBody != nil {
		if len(op.RequestBody.Content) == 0 {
			return "the request body declares no media type"
		}
		for mediaType := range op.RequestBody.Content {
			if baseMediaType(mediaType) != jsonMediaType {
				return fmt.Sprintf("the request body is %s, and a tool sends %s",
					mediaType, jsonMediaType)
			}
		}
	}

	statuses := successStatuses(op.Responses)
	for _, status := range statuses {
		for mediaType := range op.Responses[status].Content {
			if baseMediaType(mediaType) == "text/event-stream" {
				return fmt.Sprintf("the %s response is text/event-stream, and a tool reads %s "+
					"or no body; a module offers events to agents through pkg/mcp/events",
					status, jsonMediaType)
			}
		}
	}
	if reason := successShape(op); reason != "" {
		return reason
	}

	for _, parameter := range op.Parameters {
		if parameter.In != "query" {
			continue
		}
		schema, err := schemaObject(parameter.Schema)
		if err != nil || !scalarOrScalarArray(schema, components) {
			return fmt.Sprintf("the query parameter %q is not a scalar or an array of scalars",
				parameter.Name)
		}
	}

	if reason := schemaShapesReason(op, statuses, components); reason != "" {
		return reason
	}

	if reason := pathParametersReason(op.Parameters, op.Path); reason != "" {
		return reason
	}
	if reason := pathRemainderReason(op); reason != "" {
		return reason
	}

	paths := make(map[string]bool)
	for _, parameter := range op.Parameters {
		if parameter.Name == "body" {
			return `a parameter is named "body", which the tool keeps for the request body`
		}
		if parameter.In == "path" {
			paths[parameter.Name] = true
		}
	}
	for _, parameter := range op.Parameters {
		if parameter.In == "query" && paths[parameter.Name] {
			return fmt.Sprintf("the name %q is both a path parameter and a query parameter",
				parameter.Name)
		}
	}

	if !validToolName(op.OperationID) {
		return fmt.Sprintf("the operation identifier %q is not a tool name: 1 to 128 "+
			"characters of letters, digits, \"_\", \"-\" and \".\"", op.OperationID)
	}
	return ""
}

// successShape reports why the operation's success responses cannot back a
// tool, or "" when every 2xx response is JSON or bodiless. Media types compare
// by their lower-case base type, so parameters and case do not take part.
func successShape(op fragmentOperation) string {
	statuses := successStatuses(op.Responses)
	if len(statuses) == 0 {
		return "the operation declares no 2xx response"
	}
	for _, status := range statuses {
		for mediaType := range op.Responses[status].Content {
			if baseMediaType(mediaType) != jsonMediaType {
				return fmt.Sprintf("the %s response is %s, and a tool reads %s or no body",
					status, mediaType, jsonMediaType)
			}
		}
	}
	return ""
}

// successMediaType classifies the built tool's success response family: a
// family with any declared 2xx body answers application/json, and a bodiless
// family answers "".
func successMediaType(op fragmentOperation) string {
	for _, status := range successStatuses(op.Responses) {
		if len(op.Responses[status].Content) > 0 {
			return jsonMediaType
		}
	}
	return ""
}

// schemaShapesReason checks the schemas a tool moves into $defs: one that
// carries its own $defs, or a $ref outside the fragment's component schemas,
// cannot be relocated.
func schemaShapesReason(op fragmentOperation, statuses []string,
	components map[string]json.RawMessage,
) string {
	visited := make(map[string]bool)
	for _, parameter := range op.Parameters {
		schema, err := schemaObject(parameter.Schema)
		if err != nil {
			continue
		}
		if reason := schemaShapeReason(schema, components, visited); reason != "" {
			return fmt.Sprintf("the schema of the %s parameter %q: %s",
				parameter.In, parameter.Name, reason)
		}
	}
	if op.RequestBody != nil {
		for _, media := range op.RequestBody.Content {
			schema, err := schemaObject(media.Schema)
			if err != nil {
				continue
			}
			if reason := schemaShapeReason(schema, components, visited); reason != "" {
				return fmt.Sprintf("the schema of the request body: %s", reason)
			}
		}
	}
	for _, status := range statuses {
		for _, media := range op.Responses[status].Content {
			schema, err := schemaObject(media.Schema)
			if err != nil {
				continue
			}
			if reason := schemaShapeReason(schema, components, visited); reason != "" {
				return fmt.Sprintf("the schema of the %s response: %s", status, reason)
			}
		}
	}
	return ""
}

// schemaShapeReason walks one schema, following the fragment's component
// references, and reports what relocation cannot keep.
func schemaShapeReason(schema map[string]any, components map[string]json.RawMessage,
	visited map[string]bool,
) string {
	if _, own := schema["$defs"]; own {
		return "it carries its own $defs"
	}
	if ref, ok := schema["$ref"].(string); ok {
		name, local := strings.CutPrefix(ref, "#/components/schemas/")
		if !local {
			return fmt.Sprintf("it has a $ref to %q, outside #/components/schemas/", ref)
		}
		if !visited[name] {
			visited[name] = true
			raw, declared := components[name]
			if !declared {
				return fmt.Sprintf("it has a $ref to %q, which the fragment does not declare", ref)
			}
			component, err := schemaObject(raw)
			if err != nil {
				return fmt.Sprintf("the component schema %q: %v", name, err)
			}
			if reason := schemaShapeReason(component, components, visited); reason != "" {
				return reason
			}
		}
	}
	for _, child := range schema {
		if reason := schemaShapeReasonValue(child, components, visited); reason != "" {
			return reason
		}
	}
	return ""
}

func schemaShapeReasonValue(value any, components map[string]json.RawMessage,
	visited map[string]bool,
) string {
	switch node := value.(type) {
	case map[string]any:
		return schemaShapeReason(node, components, visited)
	case []any:
		for _, child := range node {
			if reason := schemaShapeReasonValue(child, components, visited); reason != "" {
				return reason
			}
		}
	}
	return ""
}

// pathParametersReason checks that the path parameters are exactly the names
// the path template declares, each once.
func pathParametersReason(parameters []fragmentParameter, path string) string {
	declared := make([]string, 0, len(parameters))
	for _, parameter := range parameters {
		if parameter.In == "path" {
			declared = append(declared, parameter.Name)
		}
	}
	template := pathParameterNames(path)
	for _, names := range [][]string{declared, template} {
		if reason := repeatedNameReason(names); reason != "" {
			return reason
		}
	}
	if !sameNames(declared, template) {
		return fmt.Sprintf("the path parameters %s are not the template's parameters %s",
			quotedList(declared), quotedList(template))
	}
	return ""
}

func repeatedNameReason(names []string) string {
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] {
			return fmt.Sprintf("the name %q is repeated", name)
		}
		seen[name] = true
	}
	return ""
}

func sameNames(names, want []string) bool {
	if len(names) != len(want) {
		return false
	}
	present := make(map[string]bool, len(names))
	for _, name := range names {
		present[name] = true
	}
	for _, name := range want {
		if !present[name] {
			return false
		}
	}
	return true
}

// pathRemainderReason checks the x-speed-path-remainder marker: at most one
// parameter carries it, on a path parameter that is the template's last segment
// and has the JSON value true.
func pathRemainderReason(op fragmentOperation) string {
	var marked []fragmentParameter
	for _, parameter := range op.Parameters {
		if len(parameter.PathRemainder) > 0 {
			marked = append(marked, parameter)
		}
	}
	if len(marked) == 0 {
		return ""
	}
	if len(marked) > 1 {
		names := make([]string, len(marked))
		for i, parameter := range marked {
			names[i] = parameter.Name
		}
		return fmt.Sprintf("more than one parameter carries the %s extension: %s",
			speedhttp.PathRemainderExtensionKey, quotedList(names))
	}
	parameter := marked[0]
	if parameter.In != "path" {
		return fmt.Sprintf("the parameter %q carries the %s extension, and it is not a path "+
			"parameter", parameter.Name, speedhttp.PathRemainderExtensionKey)
	}
	if strings.TrimSpace(string(parameter.PathRemainder)) != "true" {
		return fmt.Sprintf("the path parameter %q has the %s extension with a value other than "+
			"true", parameter.Name, speedhttp.PathRemainderExtensionKey)
	}
	if !strings.HasSuffix(op.Path, "/{"+parameter.Name+"}") {
		return fmt.Sprintf("the path parameter %q carries the %s extension, and it is not the "+
			"last segment of the path %q", parameter.Name,
			speedhttp.PathRemainderExtensionKey, op.Path)
	}
	return ""
}

// scalarOrScalarArray reports whether schema is a scalar or an array whose
// items are scalars.
func scalarOrScalarArray(schema map[string]any, components map[string]json.RawMessage) bool {
	if scalarSchema(schema, components) {
		return true
	}
	if schema["type"] != "array" {
		return false
	}
	items, ok := schema["items"].(map[string]any)
	if !ok {
		return false
	}
	return scalarSchema(items, components)
}

// validToolName reports whether name is an MCP tool name: 1 to 128 characters
// of letters, digits, "_", "-" and ".".
func validToolName(name string) bool {
	if len(name) == 0 || len(name) > 128 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '-' || r == '.':
		default:
			return false
		}
	}
	return true
}
