package admin

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
)

// TestAuditVocabulary checks that the vocabulary is exactly the nine actions
// under their title keys, that the detail keys are the closed set of eight, and
// that the outcomes are success and failed.
func TestAuditVocabulary(t *testing.T) {
	want := []audit.ActionTerm{
		{Name: "credential.admin.credential.create", TitleKey: "credential.admin.credential.create.title"},
		{Name: "credential.admin.credential.replace", TitleKey: "credential.admin.credential.replace.title"},
		{Name: "credential.admin.credential.update", TitleKey: "credential.admin.credential.update.title"},
		{Name: "credential.admin.credential.disable", TitleKey: "credential.admin.credential.disable.title"},
		{Name: "credential.admin.credential.enable", TitleKey: "credential.admin.credential.enable.title"},
		{Name: "credential.admin.credential.delete", TitleKey: "credential.admin.credential.delete.title"},
		{Name: "credential.admin.authorization.begin", TitleKey: "credential.admin.authorization.begin.title"},
		{Name: "credential.admin.authorization.complete", TitleKey: "credential.admin.authorization.complete.title"},
		{Name: "credential.admin.authorization.cancel", TitleKey: "credential.admin.authorization.cancel.title"},
	}
	var vocabularies []audit.Vocabulary
	for _, r := range Module().Resources {
		if v, ok := r.(audit.Vocabulary); ok {
			vocabularies = append(vocabularies, v)
		}
	}
	if len(vocabularies) != 1 {
		t.Fatalf("the descriptor carries %d vocabularies, want 1", len(vocabularies))
	}
	if !reflect.DeepEqual(vocabularies[0].Actions, want) {
		t.Fatalf("actions = %+v, want %+v", vocabularies[0].Actions, want)
	}
	if len(vocabularies[0].Outcomes) != 0 {
		t.Errorf("outcomes = %+v, want none", vocabularies[0].Outcomes)
	}
	if audit.OutcomeSuccess != "success" || audit.OutcomeFailed != "failed" {
		t.Errorf("the outcomes are %q and %q, want success and failed", audit.OutcomeSuccess, audit.OutcomeFailed)
	}

	wantKeys := map[string]string{
		detailActionID: "action_id", detailRecordID: "credential_id", detailSessionID: "session_id",
		detailKind: "kind", detailOwner: "owner", detailProvider: "provider", detailFlow: "flow",
		detailForce: "force",
	}
	for got, literal := range wantKeys {
		if got != literal {
			t.Errorf("the detail key %q, want %q", got, literal)
		}
	}

	full := auditDetail{
		credentialID: "c1", sessionID: "s1", kind: "static", owner: ownerUser,
		provider: "github", flow: "code", force: forceText(true),
	}.entries("a1")
	if len(full) != len(wantKeys) {
		t.Errorf("a full detail has %d keys (%v), want the closed set of %d", len(full), full, len(wantKeys))
	}
	for key := range full {
		if _, ok := wantKeys[key]; !ok {
			t.Errorf("the detail carries %q, outside the closed set", key)
		}
	}
	if got := (auditDetail{}).entries("a1"); len(got) != 1 || got[detailActionID] != "a1" {
		t.Errorf("an empty detail = %v, want the action_id alone", got)
	}

	if ownerClass(credential.Owner{}) != "tenant" || ownerClass(credential.Owner{User: "u1"}) != "user" {
		t.Errorf("owner classes are %q and %q, want tenant and user",
			ownerClass(credential.Owner{}), ownerClass(credential.Owner{User: "u1"}))
	}
	if forceText(true) != "true" || forceText(false) != "false" {
		t.Errorf("force texts are %q and %q, want true and false", forceText(true), forceText(false))
	}
	if a, b := newActionID(), newActionID(); a == "" || a == b {
		t.Errorf("action ids %q and %q, want two distinct non-empty ids", a, b)
	}
}

func testRow() auditRow {
	return auditRow{
		action: actionDelete, object: "credential:c1", actionID: "a1",
		detail: auditDetail{credentialID: "c1", kind: "static", owner: ownerTenant, force: forceText(false)},
	}
}

// TestMandatoryAuditRefusesWhenUnwritable checks that an allowed row that
// cannot be written answers 503 without the cause, logs the cause, and keeps
// the action from running.
func TestMandatoryAuditRefusesWhenUnwritable(t *testing.T) {
	const cause = "the audit store is down"

	t.Run("a landed row precedes the action", func(t *testing.T) {
		r := newProductRig()
		var seenRows int
		err := r.p.audited(t.Context(), testRow(), func() error {
			seenRows = len(r.audit.entries())
			return nil
		})
		if err != nil {
			t.Fatalf("audited = %v, want success", err)
		}
		if seenRows != 1 {
			t.Fatalf("the action saw %d rows, want the allowed row already written", seenRows)
		}
		rows := r.audit.entries()
		if len(rows) != 1 || rows[0].Outcome != audit.OutcomeSuccess || rows[0].Action != actionDelete ||
			rows[0].Object != "credential:c1" {
			t.Fatalf("the rows = %+v, want one success row for the action and its object", rows)
		}
	})

	t.Run("an unwritable row refuses the action", func(t *testing.T) {
		r := newProductRig()
		r.audit.fail(errors.New(cause))
		called := false
		err := r.p.audited(t.Context(), testRow(), func() error { called = true; return nil })
		var fault speedhttp.Fault
		if !errors.As(err, &fault) || fault.Status != http.StatusServiceUnavailable {
			t.Fatalf("audited = %v, want a 503 fault", err)
		}
		if called {
			t.Error("the action ran although the allowed row did not land")
		}
		if strings.Contains(err.Error(), cause) || fault.Detail != "" || fault.Type != "" {
			t.Errorf("the fault %+v exposes the cause or carries a class", fault)
		}
		if !strings.Contains(r.logs.String(), cause) {
			t.Errorf("the log %q does not hold the cause", r.logs.String())
		}
		if got := r.audit.entries(); len(got) != 0 {
			t.Errorf("the rows = %+v, want none", got)
		}
	})
}

// TestFailedAuditLinksByActionID checks that a refused action leaves the
// allowed row and a failed row with the same action_id, and that a failed row
// that cannot be written is only logged.
func TestFailedAuditLinksByActionID(t *testing.T) {
	t.Run("a refused action adds a linked failed row", func(t *testing.T) {
		r := newProductRig()
		refusal := credential.ErrInUse
		err := r.p.audited(t.Context(), testRow(), func() error { return refusal })
		if !errors.Is(err, refusal) {
			t.Fatalf("audited = %v, want the action's own error", err)
		}
		rows := r.audit.entries()
		if len(rows) != 2 {
			t.Fatalf("the rows = %+v, want the allowed row and the failed one", rows)
		}
		if rows[0].Outcome != audit.OutcomeSuccess || rows[1].Outcome != audit.OutcomeFailed {
			t.Errorf("the outcomes are %q then %q, want success then failed", rows[0].Outcome, rows[1].Outcome)
		}
		if rows[0].Detail[detailActionID] != "a1" || rows[1].Detail[detailActionID] != "a1" {
			t.Errorf("the action ids are %q and %q, want the one id a1",
				rows[0].Detail[detailActionID], rows[1].Detail[detailActionID])
		}
		if rows[1].Action != rows[0].Action || rows[1].Object != rows[0].Object {
			t.Errorf("the failed row names %q on %q, want the allowed row's %q on %q",
				rows[1].Action, rows[1].Object, rows[0].Action, rows[0].Object)
		}
	})

	t.Run("a failed row that cannot be written is logged and changes no answer", func(t *testing.T) {
		const cause = "the audit store went away"
		r := newProductRig()
		refusal := credential.ErrNotFound
		err := r.p.audited(t.Context(), testRow(), func() error {
			r.audit.fail(errors.New(cause))
			return refusal
		})
		if !errors.Is(err, refusal) {
			t.Fatalf("audited = %v, want the action's own error", err)
		}
		if !strings.Contains(r.logs.String(), cause) || !strings.Contains(r.logs.String(), "level=ERROR") {
			t.Errorf("the log %q does not hold the cause at Error", r.logs.String())
		}
		if got := r.audit.entries(); len(got) != 1 {
			t.Errorf("the rows = %+v, want the allowed row alone", got)
		}
	})

	t.Run("a successful action adds no failed row", func(t *testing.T) {
		r := newProductRig()
		if err := r.p.audited(t.Context(), testRow(), func() error { return nil }); err != nil {
			t.Fatalf("audited = %v", err)
		}
		if got := r.audit.entries(); len(got) != 1 {
			t.Errorf("the rows = %+v, want the allowed row alone", got)
		}
	})
}
