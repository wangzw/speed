package admin

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// viewFieldOf names, for every field of credential.Credential, the member of
// the view it is shown as; a new Credential field fails the tests below until
// someone decides where it goes.
var viewFieldOf = map[string]string{
	"ID":            "id",
	"Name":          "name",
	"Description":   "description",
	"Owner":         "owner",
	"Kind":          "kind",
	"Form":          "form",
	"Provider":      "provider",
	"Version":       "version",
	"State":         "state",
	"Unattended":    "unattended",
	"Account":       "account",
	"ExpiresAt":     "expires_at",
	"CreatedBy":     "created_by",
	"CreatedAt":     "created_at",
	"UpdatedAt":     "updated_at",
	"RenewedAt":     "renewed_at",
	"LastError":     "last_error",
	"InvalidReason": "invalid_reason",
	"Unavailable":   "unavailable",
}

func viewMarkedCredential() credential.Credential {
	at := time.Date(2031, 5, 6, 12, 0, 0, 0, time.UTC)
	c := credential.Credential{}
	v := reflect.ValueOf(&c).Elem()
	for i := range v.NumField() {
		field := v.Field(i)
		name := v.Type().Field(i).Name
		switch field.Kind() {
		case reflect.String:
			field.SetString("marker-" + name)
		case reflect.Int64:
			field.SetInt(41)
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Pointer:
			field.Set(reflect.ValueOf(&at))
		case reflect.Struct:
			if field.Type() == reflect.TypeFor[time.Time]() {
				field.Set(reflect.ValueOf(at))
			} else {
				field.Field(0).SetString("marker-" + name)
			}
		}
	}
	return c
}

func viewJSON(t *testing.T, v any) string {
	t.Helper()
	encoded, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encoding the view: %v", err)
	}
	return string(encoded)
}

// TestViewHasNoSecret checks that every field of a credential, once set, shows
// up in the view only as the members the view declares, and that no member is
// added that no credential field feeds.
func TestViewHasNoSecret(t *testing.T) {
	credentialFields := map[string]bool{}
	for field := range reflect.TypeFor[credential.Credential]().Fields() {
		credentialFields[field.Name] = true
	}
	for name := range credentialFields {
		if _, known := viewFieldOf[name]; !known {
			t.Errorf("credential.Credential has the field %s and no decision where the view shows it", name)
		}
	}
	for name := range viewFieldOf {
		if !credentialFields[name] {
			t.Errorf("the view table names %s, which credential.Credential no longer has", name)
		}
	}

	marked := viewMarkedCredential()
	encoded := viewJSON(t, credentialViewOf(marked))
	var members map[string]json.RawMessage
	if err := json.Unmarshal([]byte(encoded), &members); err != nil {
		t.Fatalf("decoding the view: %v", err)
	}
	got := slices.Sorted(maps.Keys(members))
	want := slices.Sorted(maps.Values(viewFieldOf))
	if !slices.Equal(got, want) {
		t.Errorf("view members = %v, want %v", got, want)
	}
	if strings.Contains(encoded, "marker-Owner") {
		t.Errorf("the view shows the owning user's identifier instead of the owner class: %s", encoded)
	}
	for name := range credentialFields {
		if name == "Owner" {
			continue
		}
		reflected := reflect.ValueOf(marked).FieldByName(name)
		if reflected.Kind() == reflect.String && !strings.Contains(encoded, "marker-"+name) {
			t.Errorf("the view drops the value of %s: %s", name, encoded)
		}
	}
	for _, secretMember := range []string{"fields", "secret", "value", "token", "password", "state_bytes"} {
		if _, found := members[secretMember]; found {
			t.Errorf("the view carries the member %q", secretMember)
		}
	}
}

// TestViewFields checks the wire form of a view: member names, UTC times with a
// Z, null for what has no value, and the three forms.
func TestViewFields(t *testing.T) {
	eight := time.FixedZone("UTC+8", 8*3600)
	full := credentialViewOf(credential.Credential{
		ID:            "c-1",
		Name:          "ci",
		Description:   "for ci",
		Owner:         credential.Owner{User: "u-1"},
		Kind:          "oauth-github",
		Form:          credential.FormValue,
		Provider:      "github",
		Version:       3,
		State:         credential.StateInvalid,
		Unattended:    true,
		Account:       "octo",
		ExpiresAt:     new(time.Date(2031, 5, 6, 20, 0, 0, 0, eight)),
		CreatedBy:     "u-1",
		CreatedAt:     time.Date(2031, 1, 2, 11, 4, 5, 0, eight),
		UpdatedAt:     time.Date(2031, 1, 3, 3, 4, 5, 0, time.UTC),
		RenewedAt:     new(time.Date(2031, 2, 1, 0, 0, 0, 0, time.UTC)),
		LastError:     "upstream",
		InvalidReason: "revoked",
		Unavailable:   credential.UnavailableDisabled,
	})
	const wantFull = `{"id":"c-1","name":"ci","description":"for ci","owner":"user","kind":"oauth-github",` +
		`"form":"value","provider":"github","state":"invalid","invalid_reason":"revoked","unavailable":"disabled",` +
		`"account":"octo","expires_at":"2031-05-06T12:00:00Z","unattended":true,"version":3,"created_by":"u-1",` +
		`"created_at":"2031-01-02T03:04:05Z","updated_at":"2031-01-03T03:04:05Z","renewed_at":"2031-02-01T00:00:00Z",` +
		`"last_error":"upstream"}`
	if got := viewJSON(t, full); got != wantFull {
		t.Errorf("full view =\n%s\nwant\n%s", got, wantFull)
	}

	bare := credentialViewOf(credential.Credential{
		ID:        "c-2",
		Name:      "dir",
		Kind:      "claude-code",
		Form:      credential.FormDirectory,
		State:     credential.StateEmpty,
		CreatedAt: time.Date(2031, 1, 2, 3, 4, 5, 0, time.UTC),
		UpdatedAt: time.Date(2031, 1, 2, 3, 4, 5, 0, time.UTC),
	})
	const wantBare = `{"id":"c-2","name":"dir","description":"","owner":"tenant","kind":"claude-code",` +
		`"form":"directory","provider":null,"state":"empty","invalid_reason":null,"unavailable":null,` +
		`"account":null,"expires_at":null,"unattended":true,"version":0,"created_by":null,` +
		`"created_at":"2031-01-02T03:04:05Z","updated_at":"2031-01-02T03:04:05Z","renewed_at":null,"last_error":null}`
	if got := viewJSON(t, bare); got != wantBare {
		t.Errorf("bare view =\n%s\nwant\n%s", got, wantBare)
	}

	for _, form := range []credential.Form{credential.FormValue, credential.FormDirectory, credential.FormSigning} {
		if got := credentialViewOf(credential.Credential{Form: form}).Form; got != string(form) {
			t.Errorf("form %q is shown as %q", form, got)
		}
	}

	if got := viewJSON(t, credentialListOf(nil)); got != `{"credentials":[]}` {
		t.Errorf("an empty list = %s, want an empty array", got)
	}
	if got := viewJSON(t, holderListOf(nil)); got != `{"holders":[]}` {
		t.Errorf("no holders = %s, want an empty array", got)
	}
	holders := holderListOf([]credential.Holder{{Kind: "sandbox", ID: "s-1"}})
	if got := viewJSON(t, holders); got != `{"holders":[{"kind":"sandbox","id":"s-1"}]}` {
		t.Errorf("holders = %s", got)
	}
}

// TestTenantCredentialIsAlwaysUnattended checks that a tenant-level credential
// is shown as unattended whatever the stored value says, and a user's own keeps
// its stored value.
func TestTenantCredentialIsAlwaysUnattended(t *testing.T) {
	for _, stored := range []bool{false, true} {
		tenantView := credentialViewOf(credential.Credential{Unattended: stored})
		if tenantView.Owner != "tenant" || !tenantView.Unattended {
			t.Errorf("tenant credential stored unattended=%v is shown owner=%q unattended=%v, want tenant and true",
				stored, tenantView.Owner, tenantView.Unattended)
		}
		userView := credentialViewOf(credential.Credential{Owner: credential.Owner{User: "u-1"}, Unattended: stored})
		if userView.Owner != "user" || userView.Unattended != stored {
			t.Errorf("user credential stored unattended=%v is shown owner=%q unattended=%v",
				stored, userView.Owner, userView.Unattended)
		}
	}
}

// TestKindsView checks the kinds listing: creatable is the opposite of Auth,
// the optional inputs travel, and absent lists are empty arrays.
func TestKindsView(t *testing.T) {
	body := kindListOf([]credential.KindInfo{
		{Name: "ssh-key", Form: credential.FormSigning, Inputs: []string{"private_key"}, OptionalInputs: []string{"passphrase"}},
		{Name: "oauth-github", Form: credential.FormValue, Auth: true},
		{Name: "static", Form: credential.FormValue, FreeForm: true},
		{Name: "claude-code", Form: credential.FormDirectory},
	}, []string{"github"})
	const want = `{"kinds":[` +
		`{"name":"ssh-key","form":"signing","creatable":true,"free_form":false,"inputs":["private_key"],"optional_inputs":["passphrase"]},` +
		`{"name":"oauth-github","form":"value","creatable":false,"free_form":false,"inputs":[],"optional_inputs":[]},` +
		`{"name":"static","form":"value","creatable":true,"free_form":true,"inputs":[],"optional_inputs":[]},` +
		`{"name":"claude-code","form":"directory","creatable":true,"free_form":false,"inputs":[],"optional_inputs":[]}` +
		`],"providers":["github"]}`
	if got := viewJSON(t, body); got != want {
		t.Errorf("kinds view =\n%s\nwant\n%s", got, want)
	}
	if got := viewJSON(t, kindListOf(nil, nil)); got != `{"kinds":[],"providers":[]}` {
		t.Errorf("an empty kinds view = %s, want empty arrays", got)
	}
}
