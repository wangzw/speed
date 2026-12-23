package http

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestProblemDocumentImplementsJSONCoding checks that the document implements both JSON coding
// interfaces.
func TestProblemDocumentImplementsJSONCoding(t *testing.T) {
	if _, ok := any(ProblemDocument{}).(json.Marshaler); !ok {
		t.Error("ProblemDocument does not implement json.Marshaler")
	}
	if _, ok := any(&ProblemDocument{}).(json.Unmarshaler); !ok {
		t.Error("*ProblemDocument does not implement json.Unmarshaler")
	}
}

// TestProblemDocumentUnmarshalDecodesReservedAndExtensionMembers checks that the five reserved
// members fill the fields and every other top-level member lands raw in Extensions, compared
// case-sensitively.
func TestProblemDocumentUnmarshalDecodesReservedAndExtensionMembers(t *testing.T) {
	input := `{"type":"urn:speed:items:conflict","title":"Conflict","status":409,"detail":"the item already exists","instance":"/items/7","balance":12345678901234567890,"Type":"upper","tags":["a","b"]}`
	var document ProblemDocument
	if err := json.Unmarshal([]byte(input), &document); err != nil {
		t.Fatalf("unmarshaling the problem document: %v", err)
	}
	if document.Type != "urn:speed:items:conflict" || document.Title != "Conflict" ||
		document.Status != 409 || document.Detail != "the item already exists" || document.Instance != "/items/7" {
		t.Errorf("the reserved fields decoded to %+v", document)
	}
	want := map[string]json.RawMessage{
		"balance": json.RawMessage(`12345678901234567890`),
		"Type":    json.RawMessage(`"upper"`),
		"tags":    json.RawMessage(`["a","b"]`),
	}
	if !reflect.DeepEqual(document.Extensions, want) {
		t.Errorf("Extensions decoded to %v, want %v", document.Extensions, want)
	}
}

// TestProblemDocumentUnmarshalComparesReservedNamesCaseSensitively checks a member whose name
// differs only in case stays an extension member and does not fill the reserved field.
func TestProblemDocumentUnmarshalComparesReservedNamesCaseSensitively(t *testing.T) {
	var document ProblemDocument
	if err := json.Unmarshal([]byte(`{"Type":"upper","STATUS":409}`), &document); err != nil {
		t.Fatalf("unmarshaling the problem document: %v", err)
	}
	if document.Type != "" || document.Status != 0 {
		t.Errorf("the reserved fields decoded to Type=%q Status=%d, want the zero values", document.Type, document.Status)
	}
	want := map[string]json.RawMessage{
		"Type":   json.RawMessage(`"upper"`),
		"STATUS": json.RawMessage(`409`),
	}
	if !reflect.DeepEqual(document.Extensions, want) {
		t.Errorf("Extensions decoded to %v, want %v", document.Extensions, want)
	}
}

// TestProblemDocumentUnmarshalWithoutExtensionsLeavesExtensionsNil checks that a document carrying
// only the reserved members leaves Extensions nil.
func TestProblemDocumentUnmarshalWithoutExtensionsLeavesExtensionsNil(t *testing.T) {
	var document ProblemDocument
	if err := json.Unmarshal([]byte(`{"type":"about:blank","status":400}`), &document); err != nil {
		t.Fatalf("unmarshaling the problem document: %v", err)
	}
	if document.Extensions != nil {
		t.Errorf("Extensions decoded to %v, want nil", document.Extensions)
	}
}

// TestProblemDocumentUnmarshalLastDuplicateWins checks that the last duplicate key sets the
// reserved field and the raw extension member.
func TestProblemDocumentUnmarshalLastDuplicateWins(t *testing.T) {
	var document ProblemDocument
	if err := json.Unmarshal([]byte(`{"type":"first","type":"second","balance":1,"balance":2}`), &document); err != nil {
		t.Fatalf("unmarshaling the problem document: %v", err)
	}
	if document.Type != "second" {
		t.Errorf("Type decoded to %q, want second", document.Type)
	}
	if got := string(document.Extensions["balance"]); got != "2" {
		t.Errorf("the balance extension reads %q, want 2", got)
	}
}

// TestProblemDocumentUnmarshalRejectsWrongTypesAndNonObjects checks that a reserved member of the
// wrong JSON type and any non-object top-level value are errors.
func TestProblemDocumentUnmarshalRejectsWrongTypesAndNonObjects(t *testing.T) {
	for _, input := range []string{`{"status":"409"}`, `{"type":123}`, `{"title":true}`, `{"instance":[]}`} {
		var document ProblemDocument
		if err := json.Unmarshal([]byte(input), &document); err == nil {
			t.Errorf("unmarshaling %s succeeded, want a type error", input)
		}
	}
	for _, input := range []string{`[]`, `["a"]`, `"text"`, `42`, `true`} {
		var document ProblemDocument
		if err := json.Unmarshal([]byte(input), &document); err == nil {
			t.Errorf("unmarshaling %s succeeded, want an error", input)
		}
	}
	var nullMember ProblemDocument
	if err := json.Unmarshal([]byte(`{"detail":null,"status":400}`), &nullMember); err != nil {
		t.Errorf("unmarshaling a null reserved member returned %v, want the zero value", err)
	}
	if nullMember.Detail != "" || nullMember.Status != 400 {
		t.Errorf("the null reserved member decoded to %+v, want an empty detail and status 400", nullMember)
	}
}

// TestProblemDocumentUnmarshalNullLeavesDocumentUnchanged checks that unmarshaling null leaves a
// populated document as it is.
func TestProblemDocumentUnmarshalNullLeavesDocumentUnchanged(t *testing.T) {
	original := ProblemDocument{
		Type:       "urn:speed:items:conflict",
		Title:      "Conflict",
		Status:     409,
		Detail:     "the item already exists",
		Instance:   "/items/7",
		Extensions: map[string]json.RawMessage{"balance": json.RawMessage(`7`)},
	}
	document := original
	if err := json.Unmarshal([]byte(` null `), &document); err != nil {
		t.Fatalf("unmarshaling null: %v", err)
	}
	if !reflect.DeepEqual(document, original) {
		t.Errorf("the document changed to %+v, want %+v", document, original)
	}
}

// TestProblemDocumentMarshalWritesReservedThenSortedExtensions checks that marshaling writes the
// five reserved members in declaration order and then the extension members in ascending key order,
// dropping extension members named like a reserved one.
func TestProblemDocumentMarshalWritesReservedThenSortedExtensions(t *testing.T) {
	document := ProblemDocument{
		Type:     "urn:speed:items:conflict",
		Title:    "Conflict",
		Status:   409,
		Detail:   "the item already exists",
		Instance: "/items/7",
		Extensions: map[string]json.RawMessage{
			"zeta":   json.RawMessage(`2`),
			"alpha":  json.RawMessage(`{"x":1}`),
			"status": json.RawMessage(`"shadow"`),
			"Type":   json.RawMessage(`"upper"`),
			"type":   json.RawMessage(`"lower"`),
			"mid":    json.RawMessage(`[1,2]`),
		},
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("marshaling the problem document: %v", err)
	}
	want := `{"type":"urn:speed:items:conflict","title":"Conflict","status":409,"detail":"the item already exists","instance":"/items/7","Type":"upper","alpha":{"x":1},"mid":[1,2],"zeta":2}`
	if string(encoded) != want {
		t.Errorf("the marshaled document reads %s, want %s", encoded, want)
	}
}

// TestProblemDocumentMarshalWritesAllReservedMembers checks that the five reserved members are
// always written, including empty and zero values, whether Extensions is nil or empty.
func TestProblemDocumentMarshalWritesAllReservedMembers(t *testing.T) {
	cases := []struct {
		name       string
		extensions map[string]json.RawMessage
	}{
		{name: "nil"},
		{name: "empty", extensions: map[string]json.RawMessage{}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			encoded, err := json.Marshal(ProblemDocument{Extensions: testCase.extensions})
			if err != nil {
				t.Fatalf("marshaling the problem document: %v", err)
			}
			want := `{"type":"","title":"","status":0,"detail":"","instance":""}`
			if string(encoded) != want {
				t.Errorf("the marshaled document reads %s, want %s", encoded, want)
			}
		})
	}
}

// TestProblemDocumentMarshalRejectsInvalidRawValue checks that an extension value that is not
// valid JSON stops marshaling.
func TestProblemDocumentMarshalRejectsInvalidRawValue(t *testing.T) {
	document := ProblemDocument{
		Status:     400,
		Extensions: map[string]json.RawMessage{"broken": json.RawMessage(`{`)},
	}
	if _, err := json.Marshal(document); err == nil {
		t.Fatal("marshaling an invalid extension value succeeded")
	}
}

// TestProblemDocumentMarshalDoesNotMutateExtensions checks marshaling leaves the caller's
// Extensions map unchanged, including a member named like a reserved one.
func TestProblemDocumentMarshalDoesNotMutateExtensions(t *testing.T) {
	extensions := map[string]json.RawMessage{
		"type":  json.RawMessage(`"reserved"`),
		"extra": json.RawMessage(`1`),
	}
	before := map[string]json.RawMessage{}
	for name, value := range extensions {
		before[name] = value
	}
	if _, err := json.Marshal(ProblemDocument{Status: 409, Extensions: extensions}); err != nil {
		t.Fatalf("marshaling the problem document: %v", err)
	}
	if !reflect.DeepEqual(extensions, before) {
		t.Errorf("the caller's Extensions map changed to %v, want %v", extensions, before)
	}
}

// TestProblemDocumentRoundTripPreservesMembers checks that unmarshaling and marshaling a problem
// document preserves the reserved and extension members, including number precision.
func TestProblemDocumentRoundTripPreservesMembers(t *testing.T) {
	input := `{"type":"urn:speed:items:conflict","title":"Conflict","status":409,"detail":"d","instance":"/items/7","balance":12345678901234567890,"Type":"upper","nested":{"a":[1,2]}}`
	var document ProblemDocument
	if err := json.Unmarshal([]byte(input), &document); err != nil {
		t.Fatalf("unmarshaling the problem document: %v", err)
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("marshaling the problem document: %v", err)
	}
	want := `{"type":"urn:speed:items:conflict","title":"Conflict","status":409,"detail":"d","instance":"/items/7","Type":"upper","balance":12345678901234567890,"nested":{"a":[1,2]}}`
	if string(encoded) != want {
		t.Errorf("the round-tripped document reads %s, want %s", encoded, want)
	}
}
