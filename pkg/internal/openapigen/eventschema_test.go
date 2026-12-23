package openapigen

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/swaggest/jsonschema-go"

	"github.com/vislake/speed/pkg/internal/openapigen/testdata/schemabilling"
	"github.com/vislake/speed/pkg/internal/openapigen/testdata/schemaorders"
	eventtypes "github.com/vislake/speed/pkg/mcp/events"
)

type eventSchemaOrder struct {
	_       struct{}  `description:"An order was shipped."`
	OrderID string    `json:"order_id" required:"true" description:"The order that shipped."`
	Note    string    `json:"note" description:"A free-form note."`
	At      time.Time `json:"at" required:"true" description:"When the event occurred."`
}

type eventSchemaAddress struct {
	_    struct{} `description:"A postal address."`
	City string   `json:"city" required:"true" description:"The city."`
}

type eventSchemaCustomer struct {
	_       struct{}            `description:"A customer record."`
	Address eventSchemaAddress  `json:"address" required:"true" description:"Where the customer is."`
	Billing *eventSchemaAddress `json:"billing,omitempty"`
}

type eventSchemaNullable struct {
	Marked *time.Time `json:"marked" nullable:"true" description:"An explicitly nullable instant."`
	Plain  *time.Time `json:"plain,omitempty" description:"An instant the tag omits when nil."`
}

type eventSchemaUnmarkedPointer struct {
	Count *int `json:"count" description:"A count with no declaration for its absent state."`
}

type eventSchemaEscaping struct {
	_    struct{} `description:"A description with <angle brackets> & ampersand."`
	Note string   `json:"note" description:"A note with < and &."`
}

type Type struct {
	Value string `json:"value" required:"true" description:"A value of the local Type."`
}

type eventSchemaCollision struct {
	Own   Type            `json:"own" required:"true"`
	Other eventtypes.Type `json:"other" required:"true"`
}

type eventSchemaScalars struct {
	Order   schemaorders.Status  `json:"order" required:"true"`
	Billing schemabilling.Status `json:"billing" required:"true"`
}

type eventSchemaRecursive struct {
	Name string                `json:"name" required:"true"`
	Next *eventSchemaRecursive `json:"next,omitempty"`
}

type eventSchemaExposer struct {
	Value string `json:"value" required:"true"`
}

type eventSchemaExposerHolder struct {
	Exposed eventSchemaExposer `json:"exposed" required:"true"`
}

var _ jsonschema.Exposer = eventSchemaExposer{}

func (eventSchemaExposer) JSONSchema() (jsonschema.Schema, error) {
	var schema jsonschema.Schema
	schema.AddType(jsonschema.Object)
	schema.WithID("https://example.test/schemas/event.json")
	schema.WithSchema("https://json-schema.org/draft/2020-12/schema")
	schema.WithDescription("An exposed schema.")
	schema.Properties = map[string]jsonschema.SchemaOrBool{
		"value": jsonschema.String.ToSchemaOrBool(),
	}
	return schema, nil
}

func eventSchemaDecode(t *testing.T, v any) (map[string]interface{}, []byte) {
	t.Helper()
	raw, err := EventSchema(v)
	if err != nil {
		t.Fatalf("generating the event schema: %v", err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("the event schema is not JSON: %v\n%s", err, raw)
	}
	return doc, raw
}

// TestEventSchemaPublishesTheRootStructurePropertiesAndDescriptions checks that
// the root is the structure itself, with required fields, descriptions and
// time.Time as a date-time string.
func TestEventSchemaPublishesTheRootStructurePropertiesAndDescriptions(t *testing.T) {
	doc, raw := eventSchemaDecode(t, eventSchemaOrder{})
	if doc["type"] != "object" {
		t.Errorf("the root type is %v, want object", doc["type"])
	}
	if doc["description"] != "An order was shipped." {
		t.Errorf("the root description is %v, want the blank field's description", doc["description"])
	}
	required := eventSchemaRequired(t, doc)
	if !slices.Contains(required, "order_id") || !slices.Contains(required, "at") {
		t.Errorf("the required list is %v, want order_id and at", required)
	}
	if slices.Contains(required, "note") {
		t.Errorf("the required list is %v, want no note", required)
	}
	properties := eventSchemaProperties(t, doc)
	descriptions := map[string]string{
		"order_id": "The order that shipped.",
		"note":     "A free-form note.",
	}
	for name, want := range descriptions {
		property := properties[name].(map[string]interface{})
		if property["description"] != want {
			t.Errorf("the %s property's description is %v, want %q", name, property["description"], want)
		}
	}
	at := properties["at"].(map[string]interface{})
	if at["type"] != "string" || at["format"] != "date-time" {
		t.Errorf("the time property is %v, want a string with format date-time", at)
	}
	for _, forbidden := range []string{"$schema", "$id", "definitions"} {
		if _, found := doc[forbidden]; found {
			t.Errorf("the event schema carries %s:\n%s", forbidden, raw)
		}
	}
}

// TestEventSchemaPlacesNamedNestedStructuresInDefs checks that named nested
// structures move to $defs and are referenced from the root.
func TestEventSchemaPlacesNamedNestedStructuresInDefs(t *testing.T) {
	doc, raw := eventSchemaDecode(t, eventSchemaCustomer{})
	if doc["description"] != "A customer record." {
		t.Errorf("the root description is %v", doc["description"])
	}
	properties := eventSchemaProperties(t, doc)
	address := properties["address"].(map[string]interface{})
	if address["$ref"] != "#/$defs/eventSchemaAddress" {
		t.Errorf("the address property's $ref is %v, want #/$defs/eventSchemaAddress", address["$ref"])
	}
	billing := properties["billing"].(map[string]interface{})
	if billing["$ref"] != "#/$defs/eventSchemaAddress" {
		t.Errorf("the billing property's $ref is %v, want #/$defs/eventSchemaAddress", billing["$ref"])
	}
	defs, ok := doc["$defs"].(map[string]interface{})
	if !ok {
		t.Fatalf("the event schema has no $defs: %v", doc["$defs"])
	}
	nested, ok := defs["eventSchemaAddress"].(map[string]interface{})
	if !ok {
		t.Fatalf("$defs holds no eventSchemaAddress: %v", defs)
	}
	if nested["type"] != "object" || nested["description"] != "A postal address." {
		t.Errorf("the nested schema is type %v and description %v, want an object with its description",
			nested["type"], nested["description"])
	}
	city := nested["properties"].(map[string]interface{})["city"].(map[string]interface{})
	if city["type"] != "string" || city["description"] != "The city." {
		t.Errorf("the nested city property is %v", city)
	}
	if _, found := defs["eventSchemaCustomer"]; found {
		t.Error("the root structure was also placed in $defs, want the root inline")
	}
	refs := eventSchemaRefs(doc)
	if len(refs) == 0 {
		t.Fatal("the nested structure's $ref was not found")
	}
	for _, ref := range refs {
		if !strings.HasPrefix(ref, "#/$defs/") {
			t.Errorf("the event schema references %q, beyond its own $defs:\n%s", ref, raw)
		}
	}
}

// TestEventSchemaPublishesNullablePointers checks that only a pointer marked
// nullable keeps the null union and the private marker reaches no output.
func TestEventSchemaPublishesNullablePointers(t *testing.T) {
	doc, raw := eventSchemaDecode(t, eventSchemaNullable{})
	if bytes.Contains(raw, []byte(nullableMarker)) {
		t.Errorf("the private nullable marker reaches the event schema:\n%s", raw)
	}
	properties := eventSchemaProperties(t, doc)
	marked := properties["marked"].(map[string]interface{})
	types, ok := marked["type"].([]interface{})
	if !ok {
		t.Fatalf("the marked property's type is %v, want the null/string union", marked["type"])
	}
	if !slices.Contains(types, "null") || !slices.Contains(types, "string") {
		t.Errorf("the marked property's type is %v, want null and string", types)
	}
	plain := properties["plain"].(map[string]interface{})
	if plain["type"] != "string" {
		t.Errorf("the unmarked pointer's type is %v, want a single string", plain["type"])
	}
}

// TestEventSchemaRefusesAnUnmarkedPointerNamingTheField checks that the response
// pointer rule applies to the type and to a pointer to it, naming the field.
func TestEventSchemaRefusesAnUnmarkedPointerNamingTheField(t *testing.T) {
	for _, input := range []any{eventSchemaUnmarkedPointer{}, &eventSchemaUnmarkedPointer{}} {
		_, err := EventSchema(input)
		if err == nil {
			t.Errorf("EventSchema accepted %T with an unmarked count pointer", input)
			continue
		}
		if !strings.Contains(err.Error(), "count") {
			t.Errorf("the error reads %v, want it to name the count field", err)
		}
		if !strings.Contains(err.Error(), "eventSchemaUnmarkedPointer") {
			t.Errorf("the error reads %v, want it to name the type", err)
		}
	}
}

// TestEventSchemaRefusesNonStructureInput checks that a map, slice, scalar or
// untyped nil is refused, naming the input.
func TestEventSchemaRefusesNonStructureInput(t *testing.T) {
	cases := []struct {
		name  string
		input any
		want  string
	}{
		{name: "map", input: map[string]string{}, want: "map[string]string"},
		{name: "slice", input: []string{}, want: "[]string"},
		{name: "pointer to slice", input: &[]int{}, want: "*[]int"},
		{name: "scalar", input: 42, want: "int"},
		{name: "untyped nil", input: nil, want: "nil"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := EventSchema(tc.input)
			if err == nil {
				t.Fatalf("EventSchema accepted %T", tc.input)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error reads %v, want it to name %s", err, tc.want)
			}
			if !strings.Contains(err.Error(), "structure") {
				t.Errorf("the error reads %v, want it to name the structure fault", err)
			}
		})
	}
}

// TestEventSchemaAllowsSameNamedScalarTypesFromDifferentPackages checks that
// two distinct named scalar types that are inlined rather than placed in $defs
// generate without a conflict.
func TestEventSchemaAllowsSameNamedScalarTypesFromDifferentPackages(t *testing.T) {
	doc, raw := eventSchemaDecode(t, eventSchemaScalars{})
	if _, found := doc["$defs"]; found {
		t.Errorf("the event schema places inlined scalars in $defs:\n%s", raw)
	}
	properties := eventSchemaProperties(t, doc)
	for _, name := range []string{"order", "billing"} {
		property := properties[name].(map[string]interface{})
		if property["type"] != "string" {
			t.Errorf("the %s property type is %v, want string", name, property["type"])
		}
	}
}

// TestEventSchemaRefusesTwoTypesSharingADefinitionName checks that two distinct
// types with the same name stop generation instead of sharing a $defs entry.
func TestEventSchemaRefusesTwoTypesSharingADefinitionName(t *testing.T) {
	_, err := EventSchema(eventSchemaCollision{})
	if err == nil {
		t.Fatal("EventSchema accepted two distinct types named Type")
	}
	for _, want := range []string{"Type", "share"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error reads %v, want it to mention %q", err, want)
		}
	}
}

// TestEventSchemaDoesNotEscapeHTML checks that descriptions containing <, > and
// & are written literally.
func TestEventSchemaDoesNotEscapeHTML(t *testing.T) {
	_, raw := eventSchemaDecode(t, eventSchemaEscaping{})
	for _, escaped := range []string{`\u003c`, `\u003e`, `\u0026`} {
		if bytes.Contains(raw, []byte(escaped)) {
			t.Errorf("the event schema escapes HTML as %s:\n%s", escaped, raw)
		}
	}
	for _, want := range []string{
		"A description with <angle brackets> & ampersand.",
		"A note with < and &.",
	} {
		if !bytes.Contains(raw, []byte(want)) {
			t.Errorf("the event schema does not contain %q:\n%s", want, raw)
		}
	}
}

// TestEventSchemaRefersToTheRootForARecursiveType checks that a self-referencing
// type points at the root with "#".
func TestEventSchemaRefersToTheRootForARecursiveType(t *testing.T) {
	doc, raw := eventSchemaDecode(t, eventSchemaRecursive{})
	properties := eventSchemaProperties(t, doc)
	next, ok := properties["next"].(map[string]interface{})
	if !ok {
		t.Fatalf("the next property is %v, want an object", properties["next"])
	}
	if next["$ref"] != "#" {
		t.Errorf("the next property's $ref is %v, want #:\n%s", next["$ref"], raw)
	}
	if _, found := doc["$defs"]; found {
		t.Errorf("the recursive type placed a definition in $defs:\n%s", raw)
	}
}

// TestEventSchemaOmitsSchemaAndIDFromAnExposer checks that an Exposer's $schema
// and $id are dropped from the event schema, at the root and in $defs.
func TestEventSchemaOmitsSchemaAndIDFromAnExposer(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input any
	}{
		{name: "root", input: eventSchemaExposer{}},
		{name: "nested", input: eventSchemaExposerHolder{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, raw := eventSchemaDecode(t, tc.input)
			for _, forbidden := range []string{`"$schema"`, `"$id"`} {
				if bytes.Contains(raw, []byte(forbidden)) {
					t.Errorf("the event schema carries %s:\n%s", forbidden, raw)
				}
			}
		})
	}
	doc, _ := eventSchemaDecode(t, eventSchemaExposer{})
	if doc["description"] != "An exposed schema." {
		t.Errorf("the root description is %v, want the Exposer's description", doc["description"])
	}
}

const eventSchemaCustomerExpected = `{
  "$defs": {
    "eventSchemaAddress": {
      "description": "A postal address.",
      "properties": {
        "city": {
          "description": "The city.",
          "type": "string"
        }
      },
      "required": [
        "city"
      ],
      "type": "object"
    }
  },
  "description": "A customer record.",
  "properties": {
    "address": {
      "$ref": "#/$defs/eventSchemaAddress",
      "description": "Where the customer is."
    },
    "billing": {
      "$ref": "#/$defs/eventSchemaAddress"
    }
  },
  "required": [
    "address"
  ],
  "type": "object"
}
`

// TestEventSchemaIsDeterministicAndEndsInANewline checks that repeated calls
// for a type with nested $defs return the same two-space indented bytes with a
// trailing newline.
func TestEventSchemaIsDeterministicAndEndsInANewline(t *testing.T) {
	first, err := EventSchema(eventSchemaCustomer{})
	if err != nil {
		t.Fatalf("generating the event schema: %v", err)
	}
	second, err := EventSchema(&eventSchemaCustomer{})
	if err != nil {
		t.Fatalf("generating the event schema from a pointer: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Errorf("two calls returned different bytes:\n%s\nand\n%s", first, second)
	}
	if string(first) != eventSchemaCustomerExpected {
		t.Errorf("the event schema is\n%s\nwant\n%s", first, eventSchemaCustomerExpected)
	}
	if !bytes.HasSuffix(first, []byte("\n")) {
		t.Errorf("the event schema does not end in a newline: %q", first)
	}
	if bytes.HasSuffix(first, []byte("\n\n")) {
		t.Errorf("the event schema ends in a blank line: %q", first)
	}
	for i, line := range strings.Split(strings.TrimSuffix(string(first), "\n"), "\n") {
		if strings.ContainsRune(line, '\t') {
			t.Errorf("line %d uses a tab for indentation: %q", i+1, line)
		}
		if i == 0 {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent%2 != 0 {
			t.Errorf("line %d is indented by %d spaces, want a multiple of two: %q", i+1, indent, line)
		}
	}
}

func eventSchemaProperties(t *testing.T, doc map[string]interface{}) map[string]interface{} {
	t.Helper()
	properties, ok := doc["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("the event schema carries no properties: %v", doc)
	}
	return properties
}

func eventSchemaRequired(t *testing.T, doc map[string]interface{}) []string {
	t.Helper()
	raw, ok := doc["required"].([]interface{})
	if !ok {
		t.Fatalf("the event schema carries no required list: %v", doc)
	}
	required := make([]string, len(raw))
	for i, item := range raw {
		required[i] = item.(string)
	}
	return required
}

func eventSchemaRefs(value interface{}) []string {
	var refs []string
	switch node := value.(type) {
	case map[string]interface{}:
		if ref, ok := node["$ref"].(string); ok {
			refs = append(refs, ref)
		}
		for _, child := range node {
			refs = append(refs, eventSchemaRefs(child)...)
		}
	case []interface{}:
		for _, child := range node {
			refs = append(refs, eventSchemaRefs(child)...)
		}
	}
	return refs
}
