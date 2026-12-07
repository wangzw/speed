package http

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
)

func boolPtr(value bool) *bool { return &value }

// TestToolExtensionResolvesTheHintDefaults holds the method table: the hints a
// nil field resolves to, per method, with the method matched case-insensitively.
func TestToolExtensionResolvesTheHintDefaults(t *testing.T) {
	cases := []struct {
		method      string
		readOnly    bool
		destructive bool
		idempotent  bool
	}{
		{http.MethodGet, true, false, true},
		{http.MethodPut, false, false, true},
		{http.MethodDelete, false, true, true},
		{http.MethodPost, false, false, false},
		{http.MethodPatch, false, false, false},
		{http.MethodHead, false, false, false},
		{http.MethodOptions, false, false, false},
		{http.MethodTrace, false, false, false},
		{"get", true, false, true},
	}
	tool := Tool{Servers: []string{"agent"}}
	for _, testCase := range cases {
		t.Run(testCase.method, func(t *testing.T) {
			extension := tool.Extension(testCase.method)
			if extension.ReadOnly != testCase.readOnly {
				t.Errorf("%s read_only reads %v, want %v", testCase.method, extension.ReadOnly, testCase.readOnly)
			}
			if extension.Destructive != testCase.destructive {
				t.Errorf("%s destructive reads %v, want %v", testCase.method, extension.Destructive, testCase.destructive)
			}
			if extension.Idempotent != testCase.idempotent {
				t.Errorf("%s idempotent reads %v, want %v", testCase.method, extension.Idempotent, testCase.idempotent)
			}
		})
	}
}

// TestToolExtensionLetsAnExplicitHintWin holds that a declared pointer overrides
// the method default for every hint.
func TestToolExtensionLetsAnExplicitHintWin(t *testing.T) {
	tool := Tool{
		Servers:     []string{"agent"},
		Description: "read one item",
		ReadOnly:    boolPtr(false),
		Destructive: boolPtr(true),
		Idempotent:  boolPtr(false),
		OpenWorld:   boolPtr(true),
	}
	extension := tool.Extension(http.MethodGet)
	if extension.ReadOnly {
		t.Error("read_only keeps the GET default instead of the declared false")
	}
	if !extension.Destructive {
		t.Error("destructive keeps its default instead of the declared true")
	}
	if extension.Idempotent {
		t.Error("idempotent keeps the GET default instead of the declared false")
	}
	if extension.OpenWorld == nil || !*extension.OpenWorld {
		t.Errorf("open_world reads %v, want the declared true", extension.OpenWorld)
	}
	if extension.Description != "read one item" {
		t.Errorf("description reads %q, want the declared one", extension.Description)
	}
}

// TestToolExtensionOmitsAnUndeclaredOpenWorld holds that an unset OpenWorld
// stays nil rather than defaulting.
func TestToolExtensionOmitsAnUndeclaredOpenWorld(t *testing.T) {
	extension := Tool{Servers: []string{"agent"}}.Extension(http.MethodGet)
	if extension.OpenWorld != nil {
		t.Errorf("open_world reads %v, want it undeclared", extension.OpenWorld)
	}
}

// TestToolExtensionJSONCarriesTheResolvedHints holds the wire shape: the three
// resolved hints and servers are always present, and description and open_world
// appear only when set.
func TestToolExtensionJSONCarriesTheResolvedHints(t *testing.T) {
	full, marshalErr := json.Marshal(Tool{
		Servers:     []string{"agent", "admin"},
		Description: "read one item",
		OpenWorld:   boolPtr(true),
	}.Extension(http.MethodGet))
	if marshalErr != nil {
		t.Fatalf("marshalling the extension: %v", marshalErr)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(full, &fields); err != nil {
		t.Fatalf("reading the extension's JSON: %v", err)
	}
	for _, key := range []string{"servers", "description", "read_only", "destructive", "idempotent", "open_world"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("the extension carries no %q: %s", key, full)
		}
	}
	var servers []string
	if err := json.Unmarshal(fields["servers"], &servers); err != nil || !slices.Equal(servers, []string{"agent", "admin"}) {
		t.Errorf("servers reads %s, want both names in declared order", fields["servers"])
	}

	bare, bareErr := json.Marshal(Tool{Servers: []string{"agent"}}.Extension(http.MethodDelete))
	if bareErr != nil {
		t.Fatalf("marshalling the bare extension: %v", bareErr)
	}
	var bareFields map[string]json.RawMessage
	if err := json.Unmarshal(bare, &bareFields); err != nil {
		t.Fatalf("reading the bare extension's JSON: %v", err)
	}
	for _, key := range []string{"servers", "read_only", "destructive", "idempotent"} {
		if _, ok := bareFields[key]; !ok {
			t.Errorf("the bare extension carries no %q: %s", key, bare)
		}
	}
	for _, key := range []string{"description", "open_world"} {
		if _, ok := bareFields[key]; ok {
			t.Errorf("the bare extension carries %q: %s", key, bare)
		}
	}

	post, postErr := json.Marshal(Tool{Servers: []string{"agent"}}.Extension(http.MethodPost))
	if postErr != nil {
		t.Fatalf("marshalling the POST extension: %v", postErr)
	}
	var postFields map[string]json.RawMessage
	if err := json.Unmarshal(post, &postFields); err != nil {
		t.Fatalf("reading the POST extension's JSON: %v", err)
	}
	value, present := postFields["idempotent"]
	if !present {
		t.Errorf("a POST extension omits idempotent: %s", post)
	} else if string(value) != "false" {
		t.Errorf("a POST extension's idempotent reads %s, want false", value)
	}
}

// TestExportToolRefusesAnUnresolvableServer holds the construction panics: no
// server and a name outside the server-name spelling.
func TestExportToolRefusesAnUnresolvableServer(t *testing.T) {
	cases := []struct {
		name    string
		servers []string
	}{
		{"no servers", nil},
		{"an empty name", []string{""}},
		{"an uppercase name", []string{"Agent"}},
		{"a leading digit", []string{"1agent"}},
		{"a leading hyphen", []string{"-agent"}},
		{"an underscore", []string{"agent_servers"}},
		{"a valid and a malformed name", []string{"agent", "Bad"}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			assertPanics(t, func() {
				NewOperation[struct{}, struct{}](
					"the.module.read", http.MethodGet, "/items", "", "", nil,
					[]Response{{Status: http.StatusNoContent, Description: "No content"}},
					ExportTool(Tool{Servers: testCase.servers}),
				)
			})
		})
	}
}

func assertPanics(t *testing.T, action func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("the declaration was accepted instead of panicking")
		}
	}()
	action()
}
