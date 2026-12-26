package invite

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// TestAnIssuedInvitationIsAuditedByItsIdentifier checks that the issue audit row
// names the created invitation and carries the acting account.
func TestAnIssuedInvitationIsAuditedByItsIdentifier(t *testing.T) {
	h := newHarness(t)
	h.asAdmin()

	w := h.request(http.MethodPost, pathAdmin, map[string]string{"email": "alice@example.com"})
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", w.Code, w.Body.String())
	}
	var answered struct {
		Invitation AuthnInviteInvitation `json:"invitation"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answered); err != nil {
		t.Fatalf("decoding the answer: %v", err)
	}

	var found bool
	for _, record := range h.audit.recorded() {
		if record.entry.Action != actionIssue || record.entry.Outcome != outcomeSuccess {
			continue
		}
		if record.entry.Object != answered.Invitation.ID {
			continue
		}
		if record.actor != adminID {
			t.Errorf("the issue row's actor = %q, want the acting account %q", record.actor, adminID)
		}
		if record.account != adminID {
			t.Errorf("the issue row's account = %q, want the acting account %q", record.account, adminID)
		}
		found = true
	}
	if !found {
		t.Errorf("no issue audit row names the invitation %q; rows = %+v", answered.Invitation.ID, h.audit.recorded())
	}
}

// TestAFailedIssueIsAuditedByTheSameInvitationAsItsPermittedRow holds the row
// a refused issuance writes.
func TestAFailedIssueIsAuditedByTheSameInvitationAsItsPermittedRow(t *testing.T) {
	h := newHarness(t)
	h.asAdmin()
	body := map[string]any{
		"email":      "alice@example.com",
		"expires_at": h.clock.read().Add(maxExplicitLifetime).Add(time.Minute).Format(time.RFC3339),
	}
	w := h.request(http.MethodPost, pathAdmin, body)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
	}

	var permittedObject, refusedObject string
	var permittedActionID, refusedActionID string
	for _, record := range h.audit.recorded() {
		if record.entry.Action != actionIssue {
			continue
		}
		switch record.entry.Outcome {
		case outcomeSuccess:
			permittedObject = record.entry.Object
			permittedActionID = record.entry.Detail[detailActionID]
		case outcomeFailed:
			refusedObject = record.entry.Object
			refusedActionID = record.entry.Detail[detailActionID]
		}
	}
	if permittedObject == "" {
		t.Fatalf("no permitted issue audit row; rows = %+v", h.audit.recorded())
	}
	if refusedObject == "" {
		t.Fatalf("no failed issue audit row; rows = %+v", h.audit.recorded())
	}
	if refusedObject != permittedObject {
		t.Errorf("the failed issue row's object = %q, want the permitted row's invitation %q", refusedObject, permittedObject)
	}
	if refusedObject == tenant {
		t.Errorf("the failed issue row's object is the tenant %q, want the invitation identifier", refusedObject)
	}
	if refusedActionID != permittedActionID {
		t.Errorf("the failed row's action_id = %q, want the permitted row's %q", refusedActionID, permittedActionID)
	}
}
