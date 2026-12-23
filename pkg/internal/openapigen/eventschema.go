package openapigen

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/swaggest/jsonschema-go"
)

const eventSchemaDefinitionsPrefix = "#/$defs/"

// EventSchema returns the JSON Schema an MCP event type carries as Arguments or
// Payload, generated from the structure v or a pointer to one. The root is the
// structure itself and named nested structures sit in $defs. It returns an error
// when v is not a structure or a pointer to one, when a type reaches a pointer
// the response rules reject, or when two distinct types that are placed in $defs
// would share a definition name. Named types that are inlined, such as named
// scalars and string enums, take no part in the conflict check.
func EventSchema(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, fmt.Errorf("openapigen: the event schema needs a structure, not nil")
	}
	root := reflect.TypeOf(v)
	if root.Kind() == reflect.Pointer {
		root = root.Elem()
	}
	if root.Kind() != reflect.Struct {
		return nil, fmt.Errorf("openapigen: the event schema of %s needs a structure or a pointer to one",
			reflect.TypeOf(v))
	}
	if err := checkResponsePointers(root, "", map[reflect.Type]bool{}); err != nil {
		return nil, fmt.Errorf("openapigen: the event schema of %s: %w", reflect.TypeOf(v), err)
	}

	byName := map[string]*definitionCandidate{}
	var candidates []*definitionCandidate
	r := newReflector()
	r.DefaultOptions = append(r.DefaultOptions, jsonschema.InterceptDefName(func(t reflect.Type, name string) string {
		recorded, found := byName[name]
		if !found {
			recorded = &definitionCandidate{name: name}
			byName[name] = recorded
			candidates = append(candidates, recorded)
		}
		if !containsType(recorded.types, t) {
			recorded.types = append(recorded.types, t)
		}
		return name
	}))
	schema, err := r.Reflect(instance(root), jsonschema.DefinitionsPrefix(eventSchemaDefinitionsPrefix))
	if err != nil {
		return nil, fmt.Errorf("openapigen: generating the event schema of %s: %w", reflect.TypeOf(v), err)
	}
	if err = checkDefinitionNames(reflect.TypeOf(v), schema, candidates); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil, fmt.Errorf("openapigen: writing the event schema of %s: %w", reflect.TypeOf(v), err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("openapigen: reading the generated event schema of %s: %w", reflect.TypeOf(v), err)
	}
	if definitions, ok := doc["definitions"]; ok {
		delete(doc, "definitions")
		doc["$defs"] = definitions
	}
	dropSchemaMetadata(doc)
	walk(doc)
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(doc); err != nil {
		return nil, fmt.Errorf("openapigen: writing the event schema of %s: %w", reflect.TypeOf(v), err)
	}
	return json.RawMessage(out.String()), nil
}

// dropSchemaMetadata removes $schema and $id from every schema node in doc.
func dropSchemaMetadata(schema map[string]interface{}) {
	delete(schema, "$schema")
	delete(schema, "$id")
	for _, key := range []string{
		"additionalItems", "additionalProperties", "contains", "propertyNames",
		"not", "if", "then", "else", "unevaluatedItems", "unevaluatedProperties",
	} {
		dropSchemaMetadataChild(schema[key])
	}
	switch items := schema["items"].(type) {
	case map[string]interface{}:
		dropSchemaMetadata(items)
	case []interface{}:
		for _, item := range items {
			dropSchemaMetadataChild(item)
		}
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf", "prefixItems"} {
		children, _ := schema[key].([]interface{})
		for _, child := range children {
			dropSchemaMetadataChild(child)
		}
	}
	for _, key := range []string{
		"$defs", "definitions", "properties", "patternProperties", "dependentSchemas", "dependencies",
	} {
		children, _ := schema[key].(map[string]interface{})
		for _, child := range children {
			dropSchemaMetadataChild(child)
		}
	}
}

func dropSchemaMetadataChild(value interface{}) {
	if schema, ok := value.(map[string]interface{}); ok {
		dropSchemaMetadata(schema)
	}
}

type definitionCandidate struct {
	name  string
	types []reflect.Type
}

func containsType(types []reflect.Type, want reflect.Type) bool {
	for _, candidate := range types {
		if candidate == want {
			return true
		}
	}
	return false
}

func checkDefinitionNames(source reflect.Type, schema jsonschema.Schema, candidates []*definitionCandidate) error {
	defined := map[reflect.Type]bool{}
	for _, definition := range schema.Definitions {
		if definition.TypeObject != nil && definition.TypeObject.ReflectType != nil {
			defined[definition.TypeObject.ReflectType] = true
		}
	}
	for _, candidate := range candidates {
		var sharing []reflect.Type
		for _, t := range candidate.types {
			if defined[t] {
				sharing = append(sharing, t)
			}
		}
		if len(sharing) > 1 {
			return fmt.Errorf("openapigen: the event schema of %s: the types %s and %s share the definition name %q",
				source, sharing[0], sharing[1], candidate.name)
		}
	}
	return nil
}
