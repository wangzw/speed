package admin

import (
	"encoding/json"
	"testing"

	"github.com/vislake/speed/pkg/audit/journal"
)

// TestTheRecordViewNamesTheTenantName holds the read surface to the same
// rule the write side follows.
func TestTheRecordViewNamesTheTenantName(t *testing.T) {
	view := recordViewOf(journal.Row{Tenant: "t1", Action: "a.update"}, "acme")
	if view.Tenant != "acme" {
		t.Errorf("the record view names %q, want the name acme", view.Tenant)
	}
	if blank := recordViewOf(journal.Row{}, ""); blank.Tenant != "" {
		t.Errorf("a row belonging to no tenant names %q, want empty", blank.Tenant)
	}
}

// TestTheRecordViewCarriesTheActorKind checks that the record view copies the
// row's actor kind and keeps actor_kind present even when empty.
func TestTheRecordViewCarriesTheActorKind(t *testing.T) {
	for _, c := range []struct {
		name string
		kind string
	}{
		{"service", "service"},
		{"user", "user"},
		{"empty", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			view := recordViewOf(journal.Row{Actor: "alice", ActorKind: c.kind, Action: "a.update"}, "acme")
			if view.ActorKind != c.kind {
				t.Errorf("ActorKind = %q, want %q", view.ActorKind, c.kind)
			}
			raw, err := json.Marshal(view)
			if err != nil {
				t.Fatalf("marshaling the view: %v", err)
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("decoding the view: %v", err)
			}
			value, ok := got["actor_kind"]
			if !ok {
				t.Fatalf("the record view carries no actor_kind member: %s", raw)
			}
			if want := `"` + c.kind + `"`; string(value) != want {
				t.Errorf("actor_kind = %s, want %s", value, want)
			}
		})
	}
}
