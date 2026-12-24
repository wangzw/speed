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

// TestTheRecordViewCarriesTheActorKind holds the record view's actor_kind field,
// empty until a later unit fills it, and its presence in the JSON as an empty
// string rather than an absent key.
func TestTheRecordViewCarriesTheActorKind(t *testing.T) {
	view := recordViewOf(journal.Row{Actor: "alice", Action: "a.update"}, "acme")
	if view.ActorKind != "" {
		t.Errorf("ActorKind = %q, want empty", view.ActorKind)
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
	if string(value) != `""` {
		t.Errorf("actor_kind = %s, want an empty string", value)
	}
}
