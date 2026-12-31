package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
)

func requestKinds() []credential.KindInfo {
	return []credential.KindInfo{
		{Name: "static", Form: credential.FormValue, FreeForm: true},
		{Name: "ssh-key", Form: credential.FormSigning, Inputs: []string{"private_key"}, OptionalInputs: []string{"passphrase"}},
		{Name: "claude-code", Form: credential.FormDirectory},
		{Name: "oauth-github", Form: credential.FormValue, Auth: true},
	}
}

func isInvalidRequest(err error) bool {
	var fault speedhttp.Fault
	return errors.As(err, &fault) && fault.Status == http.StatusBadRequest && fault.Type == "urn:speed:credential:invalid"
}

// TestRequestRejectsAuthOnlyKind checks that a kind only an authorization can
// obtain, and a kind no enabled module declares, are refused by the create and
// replace decoding with the invalid error.
func TestRequestRejectsAuthOnlyKind(t *testing.T) {
	fields := map[string]string{"token": "t"}
	for _, kind := range []string{"oauth-github", "not-declared"} {
		if _, err := (tenantCreateInput{Name: "n", Kind: kind, Fields: fields}).spec(requestKinds()); !isInvalidRequest(err) {
			t.Errorf("tenant create of kind %q: err = %v, want the invalid error", kind, err)
		}
		if _, err := (selfCreateInput{Name: "n", Kind: kind, Fields: fields}).spec(requestKinds()); !isInvalidRequest(err) {
			t.Errorf("self create of kind %q: err = %v, want the invalid error", kind, err)
		}
		if _, err := (tenantReplaceInput{Fields: fields}).replacement(requestKinds(), kind); !isInvalidRequest(err) {
			t.Errorf("replace of kind %q: err = %v, want the invalid error", kind, err)
		}
	}
	if _, err := (tenantCreateInput{Name: "n", Kind: "static", Fields: fields}).spec(requestKinds()); err != nil {
		t.Errorf("a creatable kind is refused: %v", err)
	}
	if _, err := (tenantCreateInput{Name: "n", Kind: "static", Fields: fields}).spec(nil); !isInvalidRequest(err) {
		t.Errorf("with no kinds declared: err = %v, want the invalid error", err)
	}
}

// TestRequestFormatChecks checks the format rules of the create, replace and
// update bodies and what they decode to.
func TestRequestFormatChecks(t *testing.T) {
	kinds := requestKinds()
	creates := []struct {
		name    string
		request selfCreateInput
		invalid bool
	}{
		{"value", selfCreateInput{Name: "n", Kind: "static", Fields: map[string]string{"k": "v"}}, false},
		{"signing", selfCreateInput{Name: "n", Kind: "ssh-key", Fields: map[string]string{"private_key": "k"}}, false},
		{"directory", selfCreateInput{Name: "n", Kind: "claude-code"}, false},
		{"empty name", selfCreateInput{Kind: "static", Fields: map[string]string{"k": "v"}}, true},
		{"blank name", selfCreateInput{Name: " \t", Kind: "static", Fields: map[string]string{"k": "v"}}, true},
		{"empty kind", selfCreateInput{Name: "n", Fields: map[string]string{"k": "v"}}, true},
		{"value without fields", selfCreateInput{Name: "n", Kind: "static"}, true},
		{"value with empty fields", selfCreateInput{Name: "n", Kind: "static", Fields: map[string]string{}}, true},
		{"signing without fields", selfCreateInput{Name: "n", Kind: "ssh-key"}, true},
		{"directory with fields", selfCreateInput{Name: "n", Kind: "claude-code", Fields: map[string]string{"k": "v"}}, true},
	}
	for _, c := range creates {
		spec, err := c.request.spec(kinds)
		if c.invalid {
			if !isInvalidRequest(err) {
				t.Errorf("%s: err = %v, want the invalid error", c.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: err = %v, want none", c.name, err)
			continue
		}
		if spec.ID != "" || spec.CreatedBy != "" || spec.Owner != (credential.Owner{}) {
			t.Errorf("%s: the decoded spec sets ID, CreatedBy or Owner, which are the handler's: %+v", c.name, spec)
		}
	}

	spec, err := (selfCreateInput{
		Name: "n", Description: "d", Kind: "static", Unattended: true,
		Fields: map[string]string{"pass": "p\u00e4ss"},
	}).spec(kinds)
	if err != nil {
		t.Fatalf("a well-formed create: %v", err)
	}
	if spec.Name != "n" || spec.Description != "d" || spec.Kind != "static" || !spec.Unattended {
		t.Errorf("decoded spec = %+v", spec)
	}
	if !reflect.DeepEqual(spec.Fields, map[string][]byte{"pass": []byte("p\u00e4ss")}) {
		t.Errorf("fields = %q, want the UTF-8 bytes of the values", spec.Fields)
	}
	directory, err := (selfCreateInput{Name: "n", Kind: "claude-code"}).spec(kinds)
	if err != nil || directory.Fields != nil {
		t.Errorf("a directory create: spec fields = %v, err = %v, want none", directory.Fields, err)
	}

	replace, err := (tenantReplaceInput{Fields: map[string]string{"k": "v"}}).replacement(kinds, "static")
	if err != nil || !reflect.DeepEqual(replace, map[string][]byte{"k": []byte("v")}) {
		t.Errorf("a replace: fields = %q, err = %v", replace, err)
	}
	for _, c := range []struct {
		name   string
		fields map[string]string
		kind   string
	}{
		{"no fields", nil, "static"},
		{"empty fields", map[string]string{}, "static"},
		{"directory kind", map[string]string{"k": "v"}, "claude-code"},
	} {
		if _, replaceErr := (tenantReplaceInput{Fields: c.fields}).replacement(kinds, c.kind); !isInvalidRequest(replaceErr) {
			t.Errorf("replace with %s: err = %v, want the invalid error", c.name, replaceErr)
		}
	}

	empty, newName, cleared := "", "renamed", ""
	if _, emptyErr := (tenantUpdateInput{Name: &empty}).patch(); !isInvalidRequest(emptyErr) {
		t.Errorf("an update to an empty name: err = %v, want the invalid error", emptyErr)
	}
	blank := "  "
	if _, blankErr := (selfUpdateInput{Name: &blank}).patch(); !isInvalidRequest(blankErr) {
		t.Errorf("an update to a blank name: err = %v, want the invalid error", blankErr)
	}
	patch, err := (tenantUpdateInput{Name: &newName, Description: &cleared}).patch()
	if err != nil || patch.Name != &newName || patch.Description != &cleared || patch.Unattended != nil {
		t.Errorf("tenant patch = %+v, err = %v", patch, err)
	}
	unattended := true
	patch, err = (selfUpdateInput{Unattended: &unattended}).patch()
	if err != nil || patch.Name != nil || patch.Description != nil || patch.Unattended != &unattended {
		t.Errorf("self patch = %+v, err = %v, want only unattended set", patch, err)
	}
}

// TestTenantRequestsTakeNoUnattended checks that the inputs the tenant group's
// create, update and replace routes bind, and the self-service replace input,
// have no unattended member while the self-service create and update inputs
// have one, and that a tenant create body naming it decodes to a spec that is
// not unattended.
func TestTenantRequestsTakeNoUnattended(t *testing.T) {
	jsonNames := func(v any) map[string]bool {
		names := map[string]bool{}
		for field := range reflect.TypeOf(v).Fields() {
			if name, _, _ := strings.Cut(field.Tag.Get("json"), ","); name != "" {
				names[name] = true
			}
		}
		return names
	}
	for _, v := range []any{tenantCreateInput{}, tenantUpdateInput{}, tenantReplaceInput{}, selfReplaceInput{}} {
		if jsonNames(v)["unattended"] {
			t.Errorf("%T has an unattended member", v)
		}
	}
	for _, v := range []any{selfCreateInput{}, selfUpdateInput{}} {
		if !jsonNames(v)["unattended"] {
			t.Errorf("%T has no unattended member", v)
		}
	}

	var body tenantCreateInput
	if err := json.Unmarshal([]byte(`{"name":"n","kind":"static","fields":{"k":"v"},"unattended":true}`), &body); err != nil {
		t.Fatalf("decoding the body: %v", err)
	}
	spec, err := body.spec(requestKinds())
	if err != nil {
		t.Fatalf("decoding the spec: %v", err)
	}
	if spec.Unattended {
		t.Error("a tenant create body set the spec's unattended")
	}
}
