package delivery

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestItemExactlyOneTarget checks that itemForm accepts an item with exactly
// one target and returns its form, and rejects none, two or three targets.
func TestItemExactlyOneTarget(t *testing.T) {
	file := &FileTarget{Path: "/home/u/.netrc"}
	helper := &HelperTarget{Path: "/usr/local/bin/helper", Protocol: protocolGit}
	cases := []struct {
		name string
		item Item
		want form
		ok   bool
	}{
		{"none", Item{Value: "x"}, "", false},
		{"env", Item{Env: "TOKEN"}, formEnv, true},
		{"file", Item{File: file}, formFile, true},
		{"helper", Item{Helper: helper}, formHelper, true},
		{"env and file", Item{Env: "TOKEN", File: file}, "", false},
		{"env and helper", Item{Env: "TOKEN", Helper: helper}, "", false},
		{"file and helper", Item{File: file, Helper: helper}, "", false},
		{"all three", Item{Env: "TOKEN", File: file, Helper: helper}, "", false},
	}
	for _, c := range cases {
		got, ok := itemForm(c.item)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: itemForm = %q, %v, want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
	if string(formFile) != "file" || string(formHelper) != "helper" || string(formEnv) != "env" {
		t.Errorf("forms = %q, %q, %q, want env, file, helper", formEnv, formFile, formHelper)
	}
}

// TestProtocolTable checks the slots and host flag of the five calling
// conventions and that an unknown name is not found.
func TestProtocolTable(t *testing.T) {
	want := map[string]protocolSpec{
		"git-credential":         {slots: []string{"username", "password"}, host: true},
		"aws-credential-process": {slots: []string{"AccessKeyId", "SecretAccessKey", "SessionToken"}},
		"docker-credential":      {slots: []string{"Username", "Secret"}, host: true},
		"ssh-agent":              {slots: []string{"key"}},
		"plain":                  {slots: []string{"value"}},
	}
	if len(protocols) != len(want) {
		t.Errorf("protocols has %d entries, want %d", len(protocols), len(want))
	}
	for name, w := range want {
		got, ok := lookupProtocol(name)
		if !ok {
			t.Errorf("lookupProtocol(%q) not found", name)
			continue
		}
		if !slices.Equal(slices.Sorted(slices.Values(got.slots)), slices.Sorted(slices.Values(w.slots))) || got.host != w.host {
			t.Errorf("lookupProtocol(%q) = %+v, want %+v", name, got, w)
		}
		for _, s := range w.slots {
			if !got.hasSlot(s) {
				t.Errorf("%s: hasSlot(%q) = false", name, s)
			}
		}
		if got.hasSlot("host") {
			t.Errorf("%s: hasSlot(%q) = true", name, "host")
		}
	}
	for _, name := range []string{"", "Plain", "git", "ssh_agent"} {
		if _, ok := lookupProtocol(name); ok {
			t.Errorf("lookupProtocol(%q) found", name)
		}
	}
}

// TestPlanCodecRoundTrip checks that encodePlan and decodePlan keep every
// field, tell nil from empty Dirs and User, and reject bad JSON with an error
// that wraps no sentinel.
func TestPlanCodecRoundTrip(t *testing.T) {
	full := Plan{
		OnBehalfOf: "u-1",
		User:       &credential.User{UID: 1000, GID: 1001},
		Use: map[string]credential.Use{
			"gh": {Credential: "c-1", Params: map[string]string{"scope": "repo"}, RenewBefore: 0.25},
		},
		Items: []Item{
			{Env: "GH_TOKEN", Value: "${gh.token}"},
			{File: &FileTarget{Path: "/home/u/.netrc", Mode: 0o640}, Value: "machine x"},
			{Helper: &HelperTarget{
				Path:     "/usr/local/bin/agent",
				Protocol: protocolSSHAgent,
				Socket:   "/run/agent.sock",
				Routes:   []Route{{Host: "github.com", Slots: map[string]string{"key": "${gh.key}"}}},
			}},
		},
		Dirs: []DirMount{{Alias: "kube", Target: "/home/u/.kube"}},
	}
	cases := []struct {
		name string
		plan Plan
	}{
		{"full", full},
		{"zero", Plan{}},
		{"empty collections", Plan{User: &credential.User{}, Use: map[string]credential.Use{}, Items: []Item{}, Dirs: []DirMount{}}},
	}
	for _, c := range cases {
		s, err := encodePlan(c.plan)
		if err != nil {
			t.Fatalf("%s: encodePlan: %v", c.name, err)
		}
		got, err := decodePlan(s)
		if err != nil {
			t.Fatalf("%s: decodePlan: %v", c.name, err)
		}
		if !reflect.DeepEqual(got, c.plan) {
			t.Errorf("%s: round trip = %+v, want %+v", c.name, got, c.plan)
		}
	}

	nilDirs, _ := decodePlan(mustEncodePlan(t, Plan{}))
	emptyDirs, _ := decodePlan(mustEncodePlan(t, Plan{Dirs: []DirMount{}, User: &credential.User{}}))
	if nilDirs.Dirs != nil || emptyDirs.Dirs == nil {
		t.Errorf("Dirs after round trip: nil -> %#v, empty -> %#v", nilDirs.Dirs, emptyDirs.Dirs)
	}
	if nilDirs.User != nil || emptyDirs.User == nil {
		t.Errorf("User after round trip: nil -> %#v, zero -> %#v", nilDirs.User, emptyDirs.User)
	}

	for _, bad := range []string{"", "{", "[]", `{"Items":"x"}`, `{} {}`} {
		_, err := decodePlan(bad)
		if err == nil {
			t.Errorf("decodePlan(%q) = nil error", bad)
			continue
		}
		for _, s := range []error{ErrInvalidPlan, ErrUnsupported, ErrNotFound, ErrNotRunning, ErrBusy, ErrGone, errMissingField} {
			if errors.Is(err, s) {
				t.Errorf("decodePlan(%q) = %v, matches %v", bad, err, s)
			}
		}
	}
}

func mustEncodePlan(t *testing.T, p Plan) string {
	t.Helper()
	s, err := encodePlan(p)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
