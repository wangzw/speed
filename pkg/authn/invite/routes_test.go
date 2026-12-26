package invite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/mount"
	"github.com/vislake/speed/pkg/authn/internal/mount/mounttest"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const pathAdmin = "/api/v1/tenants/tenant-a/invitations"

func (h *harness) request(method, path string, body any) *httptest.ResponseRecorder {
	h.t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			h.t.Fatalf("encoding the body: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return h.mounter.Do(req)
}

func (h *harness) asAdmin() { h.mounter.As(authntest.WithAccount(adminID)) }

func (h *harness) rowCount() int64 {
	h.t.Helper()
	var n int64
	if err := h.handle.Model(&invitationRow{}).Count(&n).Error; err != nil {
		h.t.Fatalf("counting rows: %v", err)
	}
	return n
}

func (h *harness) publicRead(token string) (string, map[string]any, string) {
	h.t.Helper()
	w := h.request(http.MethodGet, "/api/v1/auth/invitations/"+token, nil)
	if w.Code != http.StatusOK {
		h.t.Fatalf("view status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var body struct {
		State      string         `json:"state"`
		Invitation map[string]any `json:"invitation"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		h.t.Fatalf("the body %q is not JSON: %v", w.Body.String(), err)
	}
	return body.State, body.Invitation, w.Body.String()
}

func (h *harness) eligibilityReadState(token string) string {
	h.t.Helper()
	w := h.request(http.MethodGet, eligibilityPathPrefix+token+"/eligibility", nil)
	if w.Code != http.StatusOK {
		h.t.Fatalf("eligibility status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var body struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		h.t.Fatalf("the eligibility body %q is not JSON: %v", w.Body.String(), err)
	}
	return body.State
}

// TestTheAcceptanceRoutesKeepTheirDeclaredAccessLevels checks that the acceptance read is Public, the write Optional and the eligibility read Guarded.
func TestTheAcceptanceRoutesKeepTheirDeclaredAccessLevels(t *testing.T) {
	h := newHarness(t)
	cases := []struct {
		method string
		path   string
		want   mounttest.Kind
	}{
		{http.MethodGet, "/api/v1/auth/invitations/:token", mounttest.Public},
		{http.MethodPost, "/api/v1/auth/invitations/:token", mounttest.Optional},
		{http.MethodGet, "/api/v1/auth/invitations/:token/eligibility", mounttest.Guarded},
	}
	for _, c := range cases {
		reg, ok := h.mounter.Registered(c.method, c.path)
		if !ok {
			t.Errorf("%s %s is not registered", c.method, c.path)
			continue
		}
		if reg.Kind != c.want {
			t.Errorf("%s %s is %s, want %s", c.method, c.path, reg.Kind, c.want)
		}
	}
}

// TestIssueRouteAnswers201AndAuditsBeforeTheAction checks that the issue route answers 201 and audits before the action.
func TestIssueRouteAnswers201AndAuditsBeforeTheAction(t *testing.T) {
	h := newHarness(t)
	h.asAdmin()
	w := h.request(http.MethodPost, pathAdmin, map[string]string{"email": "alice@example.com"})

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", w.Code, w.Body.String())
	}
	var answered struct {
		Invitation AuthnInviteInvitation `json:"invitation"`
		Token      string                `json:"token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &answered); err != nil {
		t.Fatalf("decoding the answer: %v", err)
	}
	if answered.Token == "" || answered.Invitation.Status != "pending" {
		t.Errorf("answer = %+v, want a pending invitation and a token", answered)
	}
	rows := h.audit.entries()
	if len(rows) == 0 {
		t.Fatal("no audit row was written for a write")
	}
	if rows[0].Action != actionIssue {
		t.Errorf("audit action = %q, want %q", rows[0].Action, actionIssue)
	}
	dec, ok := h.decider.last()
	if !ok || dec.Action != authn.ActionMembershipManage || dec.Tenant != "tenant-a" {
		t.Errorf("decision = %+v, want membership.manage in tenant-a", dec)
	}
}

// TestIssueRouteWithoutAnIdentityIs401 checks that the issue route answers 401 without an identity.
func TestIssueRouteWithoutAnIdentityIs401(t *testing.T) {
	h := newHarness(t)
	h.mounter.AsAnonymous()
	w := h.request(http.MethodPost, pathAdmin, map[string]string{"email": "alice@example.com"})

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	if h.decider.count() != 0 {
		t.Errorf("the Decider was asked %d times for a request with no identity, want none", h.decider.count())
	}
	if h.rowCount() != 0 {
		t.Errorf("a row was written for a request with no identity")
	}
}

// TestAnImpersonatingCallerCannotIssue checks that an impersonating identity is refused issuance with impersonation-restricted before any read, decision, audit, row, notice or budget charge.
func TestAnImpersonatingCallerCannotIssue(t *testing.T) {
	h := newHarness(t)
	notifier := &fakeNotifier{delivery: authn.InviteSent}
	h.p.notifier = notifier
	h.accounts.named("acct-target", "Target Person")
	h.mounter.As(
		authntest.WithAccount("acct-target"),
		authntest.WithActor(adminID),
		authntest.WithSession("session-1"),
		authntest.WithScope("tenant-a"),
	)
	w := h.request(http.MethodPost, pathAdmin, map[string]string{"email": "alice@example.com"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", w.Code, w.Body.String())
	}
	var problem struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decoding the problem: %v", err)
	}
	if want := typePrefix + mount.CodeImpersonationRestricted; problem.Type != want {
		t.Errorf("problem type = %q, want %q", problem.Type, want)
	}
	if h.decider.count() != 0 {
		t.Errorf("the Decider was asked %d times, want none", h.decider.count())
	}
	if h.rowCount() != 0 {
		t.Errorf("an invitation row was written for a refused issuance")
	}
	if len(h.audit.entries()) != 0 {
		t.Errorf("an audit row was written for a refused issuance")
	}
	if notifier.count() != 0 {
		t.Errorf("the notifier was called %d times, want none", notifier.count())
	}
	for _, budget := range []struct{ kind, subject string }{
		{budgetIssueIssuer, string(adminID)},
		{budgetIssueAddress, "alice@example.com"},
		{budgetIssueGlobal, ""},
	} {
		if got := h.budgetCount(budget.kind, budget.subject); got != 0 {
			t.Errorf("the %s budget of %q = %v, want none charged", budget.kind, budget.subject, got)
		}
	}
	if got := h.accounts.getCountOf(adminID); got != 0 {
		t.Errorf("the acting account was read %d time(s), want none", got)
	}
	if got := h.verification.readCount(); got != 0 {
		t.Errorf("the signup verification was read %d time(s), want none", got)
	}
}

// TestIssueRouteRefusedByTheDeciderWritesNothing checks that an issue refused by the Decider writes nothing.
func TestIssueRouteRefusedByTheDeciderWritesNothing(t *testing.T) {
	h := newHarness(t)
	h.decider.allow = false
	h.asAdmin()
	w := h.request(http.MethodPost, pathAdmin, map[string]string{"email": "alice@example.com"})

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
	if h.rowCount() != 0 {
		t.Errorf("a row was written for a refused request")
	}
	if len(h.audit.entries()) != 0 {
		t.Errorf("an audit row was written for a refused request")
	}
}

// TestIssueRouteWithoutADeciderIs403 checks that the issue route answers 403 without a Decider.
func TestIssueRouteWithoutADeciderIs403(t *testing.T) {
	h := newHarness(t)
	h.p.decider = nil
	h.asAdmin()
	w := h.request(http.MethodPost, pathAdmin, map[string]string{"email": "alice@example.com"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 when no Decider is present", w.Code)
	}
	if h.rowCount() != 0 {
		t.Errorf("a row was written with no Decider present")
	}
}

// TestIssueRouteWithAFailedAuditDoesNotAct checks that a failed audit stops the issue route from acting.
func TestIssueRouteWithAFailedAuditDoesNotAct(t *testing.T) {
	h := newHarness(t)
	h.audit.fails(errors.New("the audit store is down"))
	h.asAdmin()
	w := h.request(http.MethodPost, pathAdmin, map[string]string{"email": "alice@example.com"})

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 when the mandatory audit does not land", w.Code)
	}
	if h.rowCount() != 0 {
		t.Errorf("a row was written although the mandatory audit did not land")
	}
}

// TestIssueRouteRefusesAMalformedAddress checks that the issue route refuses a malformed address.
func TestIssueRouteRefusesAMalformedAddress(t *testing.T) {
	h := newHarness(t)
	h.asAdmin()
	w := h.request(http.MethodPost, pathAdmin, map[string]string{"email": "not-an-address"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an address that is not well formed", w.Code)
	}
	if h.rowCount() != 0 {
		t.Errorf("a row was written for a refused address")
	}
}

// TestIssueRouteAnswersAnUnreadableBodyAsBadRequest checks the problem type of the binding refusal.
func TestIssueRouteAnswersAnUnreadableBodyAsBadRequest(t *testing.T) {
	for _, tc := range []struct {
		name string
		body io.Reader
	}{
		{name: "no body", body: nil},
		{name: "not a JSON object", body: strings.NewReader("not json")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.asAdmin()
			req := httptest.NewRequest(http.MethodPost, pathAdmin, tc.body)
			req.Header.Set("Content-Type", "application/json")
			w := h.mounter.Do(req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
			}
			var problem struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
				t.Fatalf("decoding the problem: %v", err)
			}
			if want := typePrefix + "bad-request"; problem.Type != want {
				t.Errorf("problem type = %q, want %q", problem.Type, want)
			}
			if h.rowCount() != 0 {
				t.Errorf("a row was written for a body that could not be read")
			}
		})
	}
}

// TestListAndRevokeRoutes checks that listing writes no audit row and that revoking answers 204 and marks the row revoked.
func TestListAndRevokeRoutes(t *testing.T) {
	h := newHarness(t)
	issued := h.issue("tenant-a", "alice@example.com")
	h.asAdmin()

	w := h.request(http.MethodGet, pathAdmin, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if len(h.audit.entries()) != 0 {
		t.Errorf("a read wrote %d audit rows, want none", len(h.audit.entries()))
	}

	w = h.request(http.MethodDelete, "/api/v1/tenants/tenant-a/invitations/"+issued.Invitation.ID, nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("revoke status = %d, want 204: %s", w.Code, w.Body.String())
	}
	if got := h.row(issued.Invitation.ID).Status; got != statusRevoked {
		t.Errorf("status after revoke = %d, want revoked", got)
	}
}

// TestRevokingAnAcceptedRouteAnswers409 checks that revoking an accepted invitation answers 409.
func TestRevokingAnAcceptedRouteAnswers409(t *testing.T) {
	h := newHarness(t)
	issued := h.issue("tenant-a", "alice@example.com")
	if _, err := h.p.Accept(h.acceptCtx("acct-alice", "alice@example.com"), AcceptInvite{Token: issued.Token}); err != nil {
		t.Fatalf("accepting: %v", err)
	}
	h.asAdmin()
	w := h.request(http.MethodDelete, "/api/v1/tenants/tenant-a/invitations/"+issued.Invitation.ID, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 revoking an accepted invitation", w.Code)
	}
	if !strings.Contains(w.Body.String(), "urn:speed:authn:invitation-terminal") {
		t.Errorf("body %s does not carry invitation-terminal", w.Body.String())
	}
}

// TestAcceptFaceReadIsPublicAndWriteNeedsAnIdentity checks that an anonymous read is 200, an anonymous accept 401 and an authenticated accept 201.
func TestAcceptFaceReadIsPublicAndWriteNeedsAnIdentity(t *testing.T) {
	h := newHarness(t)
	issued := h.issue("tenant-a", "alice@example.com")

	h.mounter.AsAnonymous()
	w := h.request(http.MethodGet, "/api/v1/auth/invitations/"+issued.Token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("accept view status = %d, want 200: %s", w.Code, w.Body.String())
	}

	w = h.request(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, map[string]string{})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous accept status = %d, want 401: %s", w.Code, w.Body.String())
	}
	if h.members.count != 0 {
		t.Errorf("an anonymous acceptance wrote %d membership(s)", h.members.count)
	}

	h.acceptAsHTTP("acct-alice", "alice@example.com")
	w = h.request(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, map[string]string{})
	if w.Code != http.StatusCreated {
		t.Fatalf("accept status = %d, want 201: %s", w.Code, w.Body.String())
	}
	if h.members.count != 1 {
		t.Errorf("memberships written = %d, want one", h.members.count)
	}

	w = h.request(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, map[string]string{})
	if w.Code != http.StatusConflict {
		t.Fatalf("second accept status = %d, want 409", w.Code)
	}
}

// TestTheAcceptViewShowsTheMaskedLinkAndThenTheOrganization checks the public read's shape: a pending link names the organization and inviter and masks the address; accepted and dead links show less.
func TestTheAcceptViewShowsTheMaskedLinkAndThenTheOrganization(t *testing.T) {
	h := newHarness(t)
	h.tenantDescs.byID["tenant-a"] = authn.TenantDescription{Name: "acme", DisplayName: "Acme Org"}
	h.accounts.named(adminID, "Demo Operator")

	read := func(token string) (string, map[string]any, string) {
		t.Helper()
		w := h.request(http.MethodGet, "/api/v1/auth/invitations/"+token, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("view status = %d, want 200: %s", w.Code, w.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("the body %q is not JSON: %v", w.Body.String(), err)
		}
		state, _ := body["state"].(string)
		link, _ := body["invitation"].(map[string]any)
		return state, link, w.Body.String()
	}

	h.mounter.AsAnonymous()
	pending := h.issue("tenant-a", "alice@example.com")
	state, link, raw := read(pending.Token)
	if state != viewStatePending {
		t.Fatalf("pending state = %q, want %q", state, viewStatePending)
	}
	if got, _ := link["tenant_display_name"].(string); got != "Acme Org" {
		t.Errorf("tenant_display_name = %q, want the organization's display name", got)
	}
	if got, _ := link["tenant"].(string); got != "acme" {
		t.Errorf("tenant = %q, want the organization's name beside the display name", got)
	}
	if got, _ := link["invited_by_name"].(string); got != "Demo Operator" {
		t.Errorf("invited_by_name = %q, want the inviter's display name", got)
	}
	if got, _ := link["email"].(string); got != "a***@example.com" {
		t.Errorf("email = %q, want the server-masked a***@example.com", got)
	}
	if _, ok := link["expires_at"]; !ok {
		t.Error("a pending link carries no deadline")
	}
	if _, ok := link["invited_by"]; ok {
		t.Error("the public read carries the issuer's account identifier")
	}
	for _, leaked := range []string{"alice@example.com", string(adminID)} {
		if strings.Contains(raw, leaked) {
			t.Errorf("the public read carries %q: %s", leaked, raw)
		}
	}

	h.acceptAsHTTP("acct-alice", "alice@example.com")
	w := h.request(http.MethodPost, "/api/v1/auth/invitations/"+pending.Token, map[string]string{})
	if w.Code != http.StatusCreated {
		t.Fatalf("accepting: %d: %s", w.Code, w.Body.String())
	}
	h.mounter.AsAnonymous()
	state, link, raw = read(pending.Token)
	if state != viewStateAccepted {
		t.Fatalf("accepted state = %q, want %q", state, viewStateAccepted)
	}
	if got, _ := link["tenant"].(string); got != "acme" {
		t.Errorf("accepted tenant = %q, want the organization's name", got)
	}
	if got, _ := link["tenant_display_name"].(string); got != "Acme Org" {
		t.Errorf("accepted tenant_display_name = %q, want the organization's display name", got)
	}
	for _, absent := range []string{"email", "invited_by_name", "expires_at"} {
		if _, ok := link[absent]; ok {
			t.Errorf("an accepted link carries %q", absent)
		}
	}
	if strings.Contains(raw, "alice@example.com") {
		t.Errorf("the accepted read carries the invited address: %s", raw)
	}

	for _, held := range []struct {
		name  string
		setup func(Issued)
	}{
		{
			name: "revoked",
			setup: func(issued Issued) {
				h.asAdmin()
				if revoked := h.request(http.MethodDelete,
					"/api/v1/tenants/tenant-a/invitations/"+issued.Invitation.ID, nil); revoked.Code != http.StatusNoContent {
					t.Fatalf("revoking: %d: %s", revoked.Code, revoked.Body.String())
				}
				h.mounter.AsAnonymous()
			},
		},
		{
			name: "expired",
			setup: func(Issued) {
				h.clock.advance(DefaultTTL + time.Hour)
			},
		},
	} {
		t.Run(held.name, func(t *testing.T) {
			issued := h.issue("tenant-a", held.name+"@example.com")
			h.mounter.AsAnonymous()
			held.setup(issued)

			state, link, raw := read(issued.Token)
			if state != held.name {
				t.Errorf("state = %q, want %q", state, held.name)
			}
			if link != nil {
				t.Error("a dead token's answer carries an invitation summary")
			}
			for _, member := range []string{`"email"`, `"tenant"`, `"expires_at"`, `"invited_by_name"`} {
				if strings.Contains(raw, member) {
					t.Errorf("a dead token's answer carries %q: %s", member, raw)
				}
			}
		})
	}
}

// TestTheAcceptViewCarriesTheTenantNameWhenTheDisplayNameIsEmpty checks that a pending link still names a tenant that chose no display name.
func TestTheAcceptViewCarriesTheTenantNameWhenTheDisplayNameIsEmpty(t *testing.T) {
	h := newHarness(t)
	h.tenantDescs.byID["tenant-a"] = authn.TenantDescription{Name: "acme"}

	issued := h.issue("tenant-a", "alice@example.com")
	h.mounter.AsAnonymous()
	w := h.request(http.MethodGet, "/api/v1/auth/invitations/"+issued.Token, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("view status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var body struct {
		State      string `json:"state"`
		Invitation struct {
			Tenant            string `json:"tenant"`
			TenantDisplayName string `json:"tenant_display_name"`
		} `json:"invitation"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("the body %q is not JSON: %v", w.Body.String(), err)
	}
	if body.State != viewStatePending {
		t.Fatalf("state = %q, want %q", body.State, viewStatePending)
	}
	if body.Invitation.Tenant != "acme" {
		t.Errorf("tenant = %q, want the organization's name so the landing can name it", body.Invitation.Tenant)
	}
	if body.Invitation.TenantDisplayName != "" {
		t.Errorf("tenant_display_name = %q, want empty for an organization that chose none", body.Invitation.TenantDisplayName)
	}
}

// TestAnUnprovedCallerOnAcceptanceAnswers403OfItsOwn checks that a caller with another proven address gets 403 invitation-email-unproved and the invitation stays pending.
func TestAnUnprovedCallerOnAcceptanceAnswers403OfItsOwn(t *testing.T) {
	h := newHarness(t)
	h.acceptAsHTTP("acct-alice", "alice@example.com")
	issued := h.issue("tenant-a", "zoe@example.com")

	w := h.request(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, map[string]string{})
	if w.Code != http.StatusForbidden {
		t.Fatalf("accept status = %d, want 403: %s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("the body %q is not JSON: %v", w.Body.String(), err)
	}
	if got, _ := body["type"].(string); got != "urn:speed:authn:invitation-email-unproved" {
		t.Errorf("problem type = %q, want urn:speed:authn:invitation-email-unproved", got)
	}
	if got := h.row(issued.Invitation.ID).Status; got != statusPending {
		t.Errorf("status after the 403 = %d, want pending so the proof step can be shown", got)
	}
	if h.members.count != 0 {
		t.Errorf("the refused acceptance wrote %d membership(s)", h.members.count)
	}
}

// TestASuspendedMemberOnAcceptanceAnswers409OfItsOwn checks that a suspended membership answers 409 membership-inactive and revokes the invitation.
func TestASuspendedMemberOnAcceptanceAnswers409OfItsOwn(t *testing.T) {
	h := newHarness(t)
	h.acceptAsHTTP("acct-alice", "alice@example.com")
	issued := h.issue("tenant-a", "alice@example.com")
	h.members.hold(authn.Membership{Account: "acct-alice", Tenant: "tenant-a", Active: false})

	w := h.request(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, map[string]string{})
	if w.Code != http.StatusConflict {
		t.Fatalf("accept status = %d, want 409: %s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("the body %q is not JSON: %v", w.Body.String(), err)
	}
	if got, _ := body["type"].(string); got != "urn:speed:authn:membership-inactive" {
		t.Errorf("problem type = %q, want urn:speed:authn:membership-inactive", got)
	}
	if h.members.count != 0 {
		t.Errorf("the refused acceptance wrote %d membership(s)", h.members.count)
	}
	if got := h.row(issued.Invitation.ID).Status; got != statusRevoked {
		t.Errorf("status after the 409 = %d, want revoked", got)
	}
}

// TestAFailingMembershipStoreOnAcceptanceAnswers503 checks that a membership store failure answers 503 and returns the invitation to pending.
func TestAFailingMembershipStoreOnAcceptanceAnswers503(t *testing.T) {
	h := newHarness(t)
	h.acceptAsHTTP("acct-zoe", "zoe@example.com")
	h.members.err = errors.New("the membership store is down")
	issued := h.issue("tenant-a", "zoe@example.com")

	w := h.request(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, map[string]string{})
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("accept status = %d, want 503: %s", w.Code, w.Body.String())
	}
	if got := h.row(issued.Invitation.ID).Status; got != statusPending {
		t.Errorf("status after the 503 = %d, want back to pending", got)
	}
}

// TestAcceptanceWithoutItsRequiredCapabilitiesFailsClosed checks that a missing membership writer, role policy or binder answers 503.
func TestAcceptanceWithoutItsRequiredCapabilitiesFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		issue  func(*harness) Issued
		remove func(*product)
	}{
		{
			name:   "the membership writer",
			issue:  func(h *harness) Issued { return h.issue(tenant, "alice@example.com") },
			remove: func(p *product) { p.membershipWriter = nil },
		},
		{
			name:   "the role policy",
			issue:  func(h *harness) Issued { return h.issueRole(tenant, "alice@example.com", "editor") },
			remove: func(p *product) { p.rolePolicy = nil },
		},
		{
			name:   "the role binder",
			issue:  func(h *harness) Issued { return h.issueRole(tenant, "alice@example.com", "editor") },
			remove: func(p *product) { p.roleBinder = nil },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			issued := tc.issue(h)
			h.acceptAsHTTP("acct-alice", "alice@example.com")
			tc.remove(h.p)

			w := h.request(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, map[string]string{})
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("accept status = %d, want 503 without %s: %s", w.Code, tc.name, w.Body.String())
			}
			if got := problemTypeOf(t, w); got != typePrefix+"unavailable" {
				t.Errorf("problem type = %q, want %s", got, typePrefix+"unavailable")
			}
			if got := h.row(issued.Invitation.ID).Status; got != statusPending {
				t.Errorf("status after the 503 = %d, want pending", got)
			}
		})
	}
}

// TestTerminalInvitationsOnAcceptanceAnswerInvitationTerminal checks that an accepted, revoked or expired token answers 409 invitation-terminal.
func TestTerminalInvitationsOnAcceptanceAnswerInvitationTerminal(t *testing.T) {
	redeem := func(h *harness, token string) *httptest.ResponseRecorder {
		h.t.Helper()
		h.acceptAsHTTP("acct-alice", "alice@example.com")
		return h.request(http.MethodPost, "/api/v1/auth/invitations/"+token, map[string]string{})
	}
	for _, tc := range []struct {
		name  string
		setup func(*harness, Issued)
	}{
		{
			name: "already accepted",
			setup: func(h *harness, issued Issued) {
				if w := redeem(h, issued.Token); w.Code != http.StatusCreated {
					h.t.Fatalf("the first acceptance = %d, want 201: %s", w.Code, w.Body.String())
				}
			},
		},
		{
			name: "revoked",
			setup: func(h *harness, issued Issued) {
				h.asAdmin()
				w := h.request(http.MethodDelete, pathAdmin+"/"+issued.Invitation.ID, nil)
				if w.Code != http.StatusNoContent {
					h.t.Fatalf("revoking = %d, want 204: %s", w.Code, w.Body.String())
				}
			},
		},
		{
			name:  "expired",
			setup: func(h *harness, _ Issued) { h.clock.advance(DefaultTTL + time.Hour) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			issued := h.issue(tenant, "alice@example.com")
			tc.setup(h, issued)

			w := redeem(h, issued.Token)
			if w.Code != http.StatusConflict {
				t.Fatalf("accept status = %d, want 409: %s", w.Code, w.Body.String())
			}
			if got := problemTypeOf(t, w); got != typePrefix+"invitation-terminal" {
				t.Errorf("problem type = %q, want %s", got, typePrefix+"invitation-terminal")
			}
		})
	}
}

// TestADisabledTenantOnAcceptanceAnswers409OfItsOwn checks that a disabled tenant answers 409 invitation-tenant-inactive and leaves the invitation pending.
func TestADisabledTenantOnAcceptanceAnswers409OfItsOwn(t *testing.T) {
	h := newHarness(t)
	issued := h.issue(tenant, "alice@example.com")
	h.tenantStates.states[tenant] = authn.TenantDisabled
	h.acceptAsHTTP("acct-alice", "alice@example.com")

	w := h.request(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, map[string]string{})
	if w.Code != http.StatusConflict {
		t.Fatalf("accept status = %d, want 409: %s", w.Code, w.Body.String())
	}
	if got := problemTypeOf(t, w); got != typePrefix+"invitation-tenant-inactive" {
		t.Errorf("problem type = %q, want %s", got, typePrefix+"invitation-tenant-inactive")
	}
	if got := h.row(issued.Invitation.ID).Status; got != statusPending {
		t.Errorf("status after the 409 = %d, want pending so enabling the tenant restores the token", got)
	}
}

// TestAnUnknownObjectIsAnsweredWithABare404 checks that a missing invitation is a bare 404 on both faces.
func TestAnUnknownObjectIsAnsweredWithABare404(t *testing.T) {
	h := newHarness(t)
	h.asAdmin()
	w := h.request(http.MethodDelete, "/api/v1/tenants/tenant-a/invitations/no-such-id", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("revoke status = %d, want 404", w.Code)
	}
	if w.Body.Len() != 0 {
		t.Errorf("the 404 carries the body %q, want none", w.Body.String())
	}

	h.mounter.AsAnonymous()
	w = h.request(http.MethodGet, "/api/v1/auth/invitations/spd_inv_unknown", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("accept view status = %d, want 404", w.Code)
	}
	if w.Body.Len() != 0 {
		t.Errorf("the 404 carries the body %q, want none", w.Body.String())
	}
}

// TestABodyOfAnotherMediaTypeIs415 checks that a body of another media type is a 415.
func TestABodyOfAnotherMediaTypeIs415(t *testing.T) {
	h := newHarness(t)
	h.asAdmin()
	req := httptest.NewRequest(http.MethodPost, pathAdmin,
		strings.NewReader(`{"email":"alice@example.com"}`))
	req.Header.Set("Content-Type", "text/plain")
	w := h.mounter.Do(req)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d, want 415", w.Code)
	}
	if h.rowCount() != 0 {
		t.Errorf("a row was written for a body of another media type")
	}
}

// TestAcceptRefusesAnEmptyBody checks that the route requires a body and accepts a body of {}.
func TestAcceptRefusesAnEmptyBody(t *testing.T) {
	h := newHarness(t)
	issued := h.issue("tenant-a", "alice@example.com")

	h.acceptAsHTTP("acct-alice", "alice@example.com")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, nil)
	req.Header.Set("Content-Type", "application/json")
	w := h.mounter.Do(req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an empty body", w.Code)
	}
	if h.members.count != 0 {
		t.Errorf("a membership was written for an empty body")
	}
}

// TestAcceptBindsAnUnknownLengthBody checks that a chunked body with valid JSON is accepted.
func TestAcceptBindsAnUnknownLengthBody(t *testing.T) {
	h := newHarness(t)
	issued := h.issue("tenant-a", "alice@example.com")

	h.acceptAsHTTP("acct-alice", "alice@example.com")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token,
		strings.NewReader(`{"display_name":"Alice"}`))
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = -1
	req.TransferEncoding = []string{"chunked"}
	w := h.mounter.Do(req)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 for an unknown-length body: %s", w.Code, w.Body.String())
	}
	if h.members.count != 1 {
		t.Errorf("memberships written = %d, want one", h.members.count)
	}
}

// TestRoutesMountUnderAConfiguredBasePath checks that every route mounts under a configured base path.
func TestRoutesMountUnderAConfiguredBasePath(t *testing.T) {
	h := newHarness(t)
	configured := mounttest.New(t, mounttest.WithBase("/identity"))
	h.p.mounter = configured

	var panicked any
	func() {
		defer func() { panicked = recover() }()
		h.p.mountRoutes()
	}()
	if panicked != nil {
		t.Fatalf("mounting under a configured base path panicked: %v", panicked)
	}

	for _, testCase := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/identity/:tenant/invitations"},
		{http.MethodGet, "/identity/:tenant/invitations"},
		{http.MethodDelete, "/identity/:tenant/invitations/:id"},
		{http.MethodGet, "/identity/invitations/:token"},
		{http.MethodPost, "/identity/invitations/:token"},
	} {
		if _, ok := configured.Registered(testCase.method, testCase.path); !ok {
			t.Errorf("%s %s was not mounted", testCase.method, testCase.path)
		}
	}
}

// TestAcceptTakesADeclaredLengthEmptyObjectBody checks that a declared-length body of {} is accepted.
func TestAcceptTakesADeclaredLengthEmptyObjectBody(t *testing.T) {
	h := newHarness(t)
	issued := h.issue("tenant-a", "alice@example.com")

	h.acceptAsHTTP("acct-alice", "alice@example.com")
	w := h.request(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, map[string]string{})
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 for a declared-length {} body: %s", w.Code, w.Body.String())
	}
	if h.members.count != 1 {
		t.Errorf("memberships written = %d, want one", h.members.count)
	}
}

// TestAManagementHandlerAnswersItsOwn401WithTheChallenge checks that a handler under no gateway writes a 401 with the capability's challenge.
func TestAManagementHandlerAnswersItsOwn401WithTheChallenge(t *testing.T) {
	h := newHarness(t)
	_, err := h.p.handleIssue(context.Background(), issueInput{
		Tenant: "tenant-a", Email: "alice@example.com",
	})
	var fault speedhttp.Fault
	if !errors.As(err, &fault) {
		t.Fatalf("error = %v, want a fault", err)
	}
	if fault.Status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", fault.Status)
	}
	want := mount.UnauthorizedChallenge(h.mounter.Endpoint())
	if len(fault.Headers) != 1 || fault.Headers[0].Name != "WWW-Authenticate" ||
		fault.Headers[0].Value != want {
		t.Errorf("headers = %+v, want WWW-Authenticate: %q", fault.Headers, want)
	}
}

// TestManagementRoutesAdmitAnImpersonatingIdentity checks that an impersonating identity reaches the list, resend and revoke management routes and is decided through the effective account.
func TestManagementRoutesAdmitAnImpersonatingIdentity(t *testing.T) {
	h := newHarness(t)
	issued := h.issue("tenant-a", "alice@example.com")
	h.mounter.As(
		authntest.WithAccount("acct-target"),
		authntest.WithActor(adminID),
		authntest.WithSession("session-1"),
		authntest.WithScope("tenant-a"),
	)
	asEffective := func(dec authn.Decision) {
		t.Helper()
		if !dec.Actor.Impersonating() || dec.Actor.Account() != "acct-target" || dec.Actor.Actor() != adminID {
			t.Errorf("Decision.Actor = account %q actor %q impersonating %t; want the impersonated target decided through the operator",
				dec.Actor.Account(), dec.Actor.Actor(), dec.Actor.Impersonating())
		}
	}

	w := h.request(http.MethodGet, pathAdmin, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("an impersonating list answered %d, want 200: %s", w.Code, w.Body.String())
	}
	dec, ok := h.decider.last()
	if !ok {
		t.Fatal("the Decider was not asked for the list")
	}
	if dec.Action != authn.ActionMembershipManage || dec.Tenant != "tenant-a" {
		t.Errorf("list decision = %+v, want membership.manage in tenant-a", dec)
	}
	asEffective(dec)

	if w = h.request(http.MethodPost, pathAdmin+"/"+issued.Invitation.ID+"/resend", nil); w.Code != http.StatusOK {
		t.Fatalf("an impersonating resend answered %d, want 200: %s", w.Code, w.Body.String())
	}
	dec, ok = h.decider.last()
	if !ok {
		t.Fatal("the Decider was not asked for the resend")
	}
	if dec.Action != authn.ActionMembershipManage || dec.Tenant != "tenant-a" || dec.Target != issued.Invitation.ID {
		t.Errorf("resend decision = %+v, want membership.manage in tenant-a on the invitation", dec)
	}
	asEffective(dec)
	records := h.audit.recorded()
	if len(records) != 1 {
		t.Fatalf("the resend wrote %d audit rows, want one", len(records))
	}
	if records[0].entry.Action != actionResend {
		t.Errorf("resend audit action = %q, want %q", records[0].entry.Action, actionResend)
	}
	if records[0].actor != adminID || records[0].account != "acct-target" {
		t.Errorf("resend audit actor = %q account = %q, want operator %q and effective account acct-target",
			records[0].actor, records[0].account, adminID)
	}

	if w = h.request(http.MethodDelete, pathAdmin+"/"+issued.Invitation.ID, nil); w.Code != http.StatusNoContent {
		t.Fatalf("an impersonating revoke answered %d, want 204: %s", w.Code, w.Body.String())
	}
	dec, ok = h.decider.last()
	if !ok {
		t.Fatal("the Decider was not asked for the revoke")
	}
	if dec.Action != authn.ActionMembershipManage || dec.Tenant != "tenant-a" || dec.Target != issued.Invitation.ID {
		t.Errorf("revoke decision = %+v, want membership.manage in tenant-a on the invitation", dec)
	}
	asEffective(dec)
	if got := h.row(issued.Invitation.ID).Status; got != statusRevoked {
		t.Errorf("status after revoke = %d, want revoked", got)
	}
}

// TestThePublicReadReportsADisabledOrganization checks that a pending invitation into a disabled tenant reads tenant_disabled with only the organization's names and returns to pending once the tenant is enabled again.
func TestThePublicReadReportsADisabledOrganization(t *testing.T) {
	h := newHarness(t)
	h.tenantDescs.byID["tenant-a"] = authn.TenantDescription{Name: "acme", DisplayName: "Acme Org"}
	h.accounts.named(adminID, "Demo Operator")
	h.tenantStates.states["tenant-a"] = authn.TenantDisabled
	issued := h.issueRole("tenant-a", "alice@example.com", "editor")
	h.mounter.AsAnonymous()

	state, link, _ := h.publicRead(issued.Token)
	if state != viewStateTenantDisabled {
		t.Fatalf("state = %q, want tenant_disabled", state)
	}
	if len(link) != 2 {
		t.Errorf("a disabled-tenant link carries %d field(s), want only tenant and tenant_display_name: %v", len(link), link)
	}
	if got, _ := link["tenant"].(string); got != "acme" {
		t.Errorf("tenant = %q, want acme", got)
	}
	if got, _ := link["tenant_display_name"].(string); got != "Acme Org" {
		t.Errorf("tenant_display_name = %q, want Acme Org", got)
	}
	for _, absent := range []string{"email", "invited_by_name", "expires_at", "role", "invited_by"} {
		if _, ok := link[absent]; ok {
			t.Errorf("a disabled-tenant link carries %q", absent)
		}
	}

	h.acceptAsHTTP("acct-alice", "alice@example.com")
	if got := h.eligibilityReadState(issued.Token); got != viewStateTenantDisabled {
		t.Errorf("eligibility state = %q, want tenant_disabled", got)
	}
	if got := h.row(issued.Invitation.ID).Status; got != statusPending {
		t.Errorf("status = %d, want the row still pending", got)
	}

	h.tenantStates.states["tenant-a"] = authn.TenantServing
	state, link, _ = h.publicRead(issued.Token)
	if state != viewStatePending || link == nil {
		t.Fatalf("after re-enabling: state = %q, link = %v, want pending with its summary", state, link)
	}
}

// TestAPendingInvitationInADeletedTenantReadsTenantDeleted checks that a pending invitation whose tenant is gone reads tenant_deleted without a summary and is not revoked by the read.
func TestAPendingInvitationInADeletedTenantReadsTenantDeleted(t *testing.T) {
	h := newHarness(t)
	issued := h.issue("tenant-a", "alice@example.com")
	h.tenantStates.states["tenant-a"] = authn.TenantDeleted
	h.mounter.AsAnonymous()

	state, link, raw := h.publicRead(issued.Token)
	if state != viewStateTenantDeleted {
		t.Fatalf("state = %q, want tenant_deleted", state)
	}
	if link != nil {
		t.Errorf("a deleted-tenant link carries a summary: %s", raw)
	}
	if strings.Contains(raw, `"invitation"`) {
		t.Errorf("a deleted-tenant answer contains invitation: %s", raw)
	}

	h.acceptAsHTTP("acct-alice", "alice@example.com")
	if got := h.eligibilityReadState(issued.Token); got != viewStateTenantDeleted {
		t.Errorf("eligibility state = %q, want tenant_deleted", got)
	}
	if got := h.row(issued.Invitation.ID).Status; got != statusPending {
		t.Errorf("status = %d, want the read to leave the row pending", got)
	}
}

// TestARevokedInvitationInADeletedTenantReadsTenantDeleted checks that a revoked invitation whose tenant is gone reads tenant_deleted, not revoked.
func TestARevokedInvitationInADeletedTenantReadsTenantDeleted(t *testing.T) {
	h := newHarness(t)
	issued := h.issue("tenant-a", "alice@example.com")
	h.asAdmin()
	if w := h.request(http.MethodDelete, pathAdmin+"/"+issued.Invitation.ID, nil); w.Code != http.StatusNoContent {
		t.Fatalf("revoking answered %d, want 204: %s", w.Code, w.Body.String())
	}
	h.tenantStates.states["tenant-a"] = authn.TenantDeleted
	h.mounter.AsAnonymous()

	state, link, _ := h.publicRead(issued.Token)
	if state != viewStateTenantDeleted {
		t.Fatalf("state = %q, want tenant_deleted", state)
	}
	if link != nil {
		t.Error("a deleted-tenant link carries a summary")
	}
	h.acceptAsHTTP("acct-alice", "alice@example.com")
	if got := h.eligibilityReadState(issued.Token); got != viewStateTenantDeleted {
		t.Errorf("eligibility state = %q, want tenant_deleted", got)
	}
}

// TestADisabledOrganizationRewritesOnlyPendingAndAccepted checks that an expired or revoked invitation into a disabled tenant keeps its own state while an accepted one reads tenant_disabled.
func TestADisabledOrganizationRewritesOnlyPendingAndAccepted(t *testing.T) {
	for _, tc := range []struct {
		name      string
		setup     func(*harness, Issued)
		wantState string
		wantLink  bool
	}{
		{
			name: "accepted",
			setup: func(h *harness, issued Issued) {
				h.acceptAsHTTP("acct-alice", "alice@example.com")
				if w := h.request(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, map[string]string{}); w.Code != http.StatusCreated {
					h.t.Fatalf("accepting answered %d, want 201: %s", w.Code, w.Body.String())
				}
			},
			wantState: viewStateTenantDisabled,
			wantLink:  true,
		},
		{
			name: "expired",
			setup: func(h *harness, _ Issued) {
				h.clock.advance(DefaultTTL + time.Hour)
			},
			wantState: viewStateExpired,
		},
		{
			name: "revoked",
			setup: func(h *harness, issued Issued) {
				h.asAdmin()
				if w := h.request(http.MethodDelete, pathAdmin+"/"+issued.Invitation.ID, nil); w.Code != http.StatusNoContent {
					h.t.Fatalf("revoking answered %d, want 204: %s", w.Code, w.Body.String())
				}
			},
			wantState: viewStateRevoked,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.tenantDescs.byID["tenant-a"] = authn.TenantDescription{Name: "acme", DisplayName: "Acme Org"}
			issued := h.issue("tenant-a", "alice@example.com")
			tc.setup(h, issued)
			h.tenantStates.states["tenant-a"] = authn.TenantDisabled

			state, link, _ := h.publicRead(issued.Token)
			if state != tc.wantState {
				t.Errorf("state = %q, want %q", state, tc.wantState)
			}
			if (link != nil) != tc.wantLink {
				t.Errorf("link = %v, want present: %t", link, tc.wantLink)
			}
			if tc.wantLink {
				if len(link) != 2 {
					t.Errorf("a disabled-tenant link carries %d field(s), want only tenant and tenant_display_name: %v", len(link), link)
				}
				if got, _ := link["tenant_display_name"].(string); got != "Acme Org" {
					t.Errorf("tenant_display_name = %q, want Acme Org", got)
				}
			}
			h.acceptAsHTTP("acct-alice", "alice@example.com")
			if got := h.eligibilityReadState(issued.Token); got != tc.wantState {
				t.Errorf("eligibility state = %q, want %q", got, tc.wantState)
			}
		})
	}
}

// TestAFailingTenantStateReadAnswers503OnBothReads checks that a tenant state read failure answers 503 on the public and eligibility reads.
func TestAFailingTenantStateReadAnswers503OnBothReads(t *testing.T) {
	h := newHarness(t)
	issued := h.issue("tenant-a", "alice@example.com")
	h.tenantStates.err = errors.New("the tenant state store is down")
	h.mounter.AsAnonymous()

	w := h.request(http.MethodGet, "/api/v1/auth/invitations/"+issued.Token, nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("view status = %d, want 503: %s", w.Code, w.Body.String())
	}
	if got := problemTypeOf(t, w); got != typePrefix+"unavailable" {
		t.Errorf("view problem type = %q, want %s", got, typePrefix+"unavailable")
	}

	h.acceptAsHTTP("acct-alice", "alice@example.com")
	w = h.request(http.MethodGet, eligibilityPathPrefix+issued.Token+"/eligibility", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("eligibility status = %d, want 503: %s", w.Code, w.Body.String())
	}
	if got := problemTypeOf(t, w); got != typePrefix+"unavailable" {
		t.Errorf("eligibility problem type = %q, want %s", got, typePrefix+"unavailable")
	}
}

// TestWithoutATenantStateResolverTheReadStateIsUnchanged checks that an assembly with no resolver reports the stored state alone.
func TestWithoutATenantStateResolverTheReadStateIsUnchanged(t *testing.T) {
	h := newHarness(t)
	issued := h.issue("tenant-a", "alice@example.com")
	h.p.tenantState = nil
	h.tenantStates.states["tenant-a"] = authn.TenantDisabled

	state, link, _ := h.publicRead(issued.Token)
	if state != viewStatePending || link == nil {
		t.Fatalf("state = %q, link = %v, want pending with its summary", state, link)
	}
	h.acceptAsHTTP("acct-alice", "alice@example.com")
	if got := h.eligibilityReadState(issued.Token); got != viewStatePending {
		t.Errorf("eligibility state = %q, want pending", got)
	}
}

// TestBothReadsAgreeOnEveryStateIncludingOrganizationStates checks that the public and eligibility reads give one state for each invitation and organization state.
func TestBothReadsAgreeOnEveryStateIncludingOrganizationStates(t *testing.T) {
	for _, tc := range []struct {
		name      string
		storage   string
		org       authn.TenantState
		wantState string
	}{
		{"pending serving", viewStatePending, authn.TenantServing, viewStatePending},
		{"pending disabled", viewStatePending, authn.TenantDisabled, viewStateTenantDisabled},
		{"pending deleted", viewStatePending, authn.TenantDeleted, viewStateTenantDeleted},
		{"accepted disabled", viewStateAccepted, authn.TenantDisabled, viewStateTenantDisabled},
		{"accepted deleted", viewStateAccepted, authn.TenantDeleted, viewStateTenantDeleted},
		{"expired disabled", viewStateExpired, authn.TenantDisabled, viewStateExpired},
		{"expired deleted", viewStateExpired, authn.TenantDeleted, viewStateTenantDeleted},
		{"revoked disabled", viewStateRevoked, authn.TenantDisabled, viewStateRevoked},
		{"revoked deleted", viewStateRevoked, authn.TenantDeleted, viewStateTenantDeleted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			issued := h.issue("tenant-a", "alice@example.com")
			switch tc.storage {
			case viewStateAccepted:
				h.acceptAsHTTP("acct-alice", "alice@example.com")
				if w := h.request(http.MethodPost, "/api/v1/auth/invitations/"+issued.Token, map[string]string{}); w.Code != http.StatusCreated {
					h.t.Fatalf("accepting answered %d, want 201: %s", w.Code, w.Body.String())
				}
			case viewStateExpired:
				h.clock.advance(DefaultTTL + time.Hour)
			case viewStateRevoked:
				h.asAdmin()
				if w := h.request(http.MethodDelete, pathAdmin+"/"+issued.Invitation.ID, nil); w.Code != http.StatusNoContent {
					h.t.Fatalf("revoking answered %d, want 204: %s", w.Code, w.Body.String())
				}
			}
			h.tenantStates.states["tenant-a"] = tc.org
			h.acceptAsHTTP("acct-alice", "alice@example.com")

			public, _, _ := h.publicRead(issued.Token)
			eligibility := h.eligibilityReadState(issued.Token)
			if public != tc.wantState || eligibility != tc.wantState {
				t.Errorf("public = %q, eligibility = %q, want both %q", public, eligibility, tc.wantState)
			}
		})
	}
}

// TestManagementRoutesAreImpersonable checks that the tenant-scoped routes are Impersonable and the acceptance routes are not.
func TestManagementRoutesAreImpersonable(t *testing.T) {
	h := newHarness(t)
	seen := 0
	for _, reg := range h.mounter.Registrations() {
		management := strings.Contains(reg.Path, "/tenants/")
		if management {
			seen++
		}
		if reg.Impersonable != management {
			t.Errorf("%s (%s): Impersonable = %t, want %t", reg.Path, reg.Kind, reg.Impersonable, management)
		}
	}
	if seen == 0 {
		t.Fatal("no tenant-scoped management route was mounted")
	}
}
