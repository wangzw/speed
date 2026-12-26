package authorize

import (
	"reflect"
	"testing"
)

// TestAuthnAuthorizeDecisionMatchesTheDecideBody ties the exported body type to
// the type the fragment's decide body is generated from.
func TestAuthnAuthorizeDecisionMatchesTheDecideBody(t *testing.T) {
	exported := jsonBodyFieldsOf(reflect.TypeFor[AuthnAuthorizeDecision]())
	input := jsonBodyFieldsOf(reflect.TypeFor[decideInput]())
	if !reflect.DeepEqual(input, exported) {
		t.Fatalf("the decide input's JSON body is %+v, want the exported decision type's %+v", input, exported)
	}
}

type jsonBodyField struct {
	name     string
	typ      reflect.Type
	tag      string
	required string
	enum     string
}

func jsonBodyFieldsOf(t reflect.Type) []jsonBodyField {
	var fields []jsonBodyField
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if field.Tag.Get("json") == "" {
			continue
		}
		fields = append(fields, jsonBodyField{
			name:     field.Name,
			typ:      field.Type,
			tag:      field.Tag.Get("json"),
			required: field.Tag.Get("required"),
			enum:     field.Tag.Get("enum"),
		})
	}
	return fields
}
