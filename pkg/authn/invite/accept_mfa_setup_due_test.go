package invite

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

// mfaFactorsStub answers the account's factor list for the acceptance answer.
type mfaFactorsStub struct {
	authn.MFA
	factors []authn.FactorRecord
	err     error
	asked   []authn.AccountID
}

func (s *mfaFactorsStub) Factors(_ context.Context, id authn.AccountID) ([]authn.FactorRecord, error) {
	s.asked = append(s.asked, id)
	if s.err != nil {
		return nil, s.err
	}
	return s.factors, nil
}

// tenantMFAStub answers which tenants require multi-factor for the acceptance answer.
type tenantMFAStub struct {
	platform bool
	tenants  []string
	err      error
	asked    []authn.AccountID
}

func (s *tenantMFAStub) RequiresMFA(context.Context, authn.AccountID) (bool, error) {
	if s.err != nil {
		return false, s.err
	}
	return len(s.tenants) > 0, nil
}

func (s *tenantMFAStub) TenantsRequiringMFA(_ context.Context, id authn.AccountID) (authn.MFARequiringTenants, error) {
	s.asked = append(s.asked, id)
	if s.err != nil {
		return authn.MFARequiringTenants{}, s.err
	}
	return authn.MFARequiringTenants{Platform: s.platform, Tenants: s.tenants}, nil
}

// displayNames answers a tenant's display name different from its identifier.
type displayNames map[string]string

func (d displayNames) TenantNameOf(_ context.Context, id string) (string, error) {
	if name, ok := d[id]; ok {
		return name, nil
	}
	return id, nil
}

func acceptInvitation(t *testing.T, h *harness, token string) AuthnInviteAccept {
	t.Helper()
	w := h.request(http.MethodPost, "/api/v1/auth/invitations/"+token, map[string]any{})
	if w.Code != http.StatusCreated {
		t.Fatalf("accepting answered %d: %s", w.Code, w.Body.String())
	}
	var body AuthnInviteAccept
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decoding the acceptance answer: %v", err)
	}
	return body
}

// TestAcceptingIntoATenantRequiringMFATellsTheNextSignInToEnroll holds that
// an account with no active factor joining a tenant that requires multi-factor
// learns that its next sign-in will ask it to set one up. The tenant is compared
// by identifier while the answer carries the display name.
func TestAcceptingIntoATenantRequiringMFATellsTheNextSignInToEnroll(t *testing.T) {
	h := newHarness(t)
	issued := h.issue(tenant, "alice@example.com")
	h.acceptAsHTTP("acct-alice", "alice@example.com")
	factors := &mfaFactorsStub{factors: []authn.FactorRecord{
		{ID: "f-pending", Kind: authn.FactorTOTP, Status: authn.FactorPending},
		{ID: "f-disabled", Kind: authn.FactorTOTP, Status: authn.FactorDisabled},
	}}
	tenantMFA := &tenantMFAStub{tenants: []string{tenant}}
	h.p.mfa = factors
	h.p.tenantMFA = tenantMFA
	h.p.tenantNames = displayNames{tenant: "Acme Org"}

	body := acceptInvitation(t, h, issued.Token)
	if !body.MFASetupDue {
		t.Error("mfa_setup_due = false, want true when the accepted tenant requires multi-factor and the account has no active factor")
	}
	if body.Tenant != "Acme Org" {
		t.Errorf("tenant = %q, want the organization's display name copied from the tenant name resolver", body.Tenant)
	}
	if len(factors.asked) != 1 || factors.asked[0] != "acct-alice" {
		t.Errorf("the factor read asked %v, want the accepting account acct-alice once", factors.asked)
	}
	if len(tenantMFA.asked) != 1 || tenantMFA.asked[0] != "acct-alice" {
		t.Errorf("the tenant requirement read asked %v, want the accepting account acct-alice once", tenantMFA.asked)
	}
}

// TestAcceptingWithAnActiveFactorDoesNotAnnounceEnrollment holds that an
// account that already has an active factor gets no notice.
func TestAcceptingWithAnActiveFactorDoesNotAnnounceEnrollment(t *testing.T) {
	h := newHarness(t)
	issued := h.issue(tenant, "alice@example.com")
	h.acceptAsHTTP("acct-alice", "alice@example.com")
	h.p.mfa = &mfaFactorsStub{factors: []authn.FactorRecord{
		{ID: "f1", Kind: authn.FactorTOTP, Status: authn.FactorActive},
	}}
	h.p.tenantMFA = &tenantMFAStub{tenants: []string{tenant}}

	body := acceptInvitation(t, h, issued.Token)
	if body.MFASetupDue {
		t.Error("mfa_setup_due = true, want false when the account already has an active factor")
	}
}

// TestAcceptingIntoATenantWithoutTheRequirementDoesNotAnnounceEnrollment holds
// that a tenant that does not require multi-factor gets no notice.
func TestAcceptingIntoATenantWithoutTheRequirementDoesNotAnnounceEnrollment(t *testing.T) {
	h := newHarness(t)
	issued := h.issue(tenant, "alice@example.com")
	h.acceptAsHTTP("acct-alice", "alice@example.com")
	h.p.mfa = &mfaFactorsStub{}
	h.p.tenantMFA = &tenantMFAStub{}

	body := acceptInvitation(t, h, issued.Token)
	if body.MFASetupDue {
		t.Error("mfa_setup_due = true, want false when no accepted tenant is in the requiring list")
	}
}

// TestAcceptingWhenOnlyAnotherTenantRequiresMFADoesNotAnnounceEnrollment holds
// that the notice checks the accepted tenant against the list rather than the
// list's emptiness.
func TestAcceptingWhenOnlyAnotherTenantRequiresMFADoesNotAnnounceEnrollment(t *testing.T) {
	h := newHarness(t)
	issued := h.issue(tenant, "alice@example.com")
	h.acceptAsHTTP("acct-alice", "alice@example.com")
	h.p.mfa = &mfaFactorsStub{}
	h.p.tenantMFA = &tenantMFAStub{tenants: []string{"t-other"}}

	body := acceptInvitation(t, h, issued.Token)
	if body.MFASetupDue {
		t.Error("mfa_setup_due = true, want false when only another tenant requires multi-factor")
	}
}

// TestAcceptingWithoutEitherOptionalCapabilityReportsNoEnrollment holds that
// an absent dependency answers false rather than failing the acceptance.
func TestAcceptingWithoutEitherOptionalCapabilityReportsNoEnrollment(t *testing.T) {
	for name, wire := range map[string]func(*product){
		"no MFA":             func(p *product) { p.mfa = nil; p.tenantMFA = &tenantMFAStub{tenants: []string{tenant}} },
		"no tenant MFA seam": func(p *product) { p.mfa = &mfaFactorsStub{}; p.tenantMFA = nil },
		"neither capability": func(p *product) { p.mfa = nil; p.tenantMFA = nil },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			issued := h.issue(tenant, "alice@example.com")
			h.acceptAsHTTP("acct-alice", "alice@example.com")
			wire(h.p)

			body := acceptInvitation(t, h, issued.Token)
			if body.MFASetupDue {
				t.Error("mfa_setup_due = true, want false when a dependency is absent")
			}
		})
	}
}

// TestAnUnreadableFactorOrTenantListStillAccepts holds that a failed read logs
// a Warn and answers false while the acceptance commits.
func TestAnUnreadableFactorOrTenantListStillAccepts(t *testing.T) {
	cases := []struct {
		name  string
		wire  func(*product)
		inLog string
	}{
		{
			name: "a failed factor read",
			wire: func(p *product) {
				p.mfa = &mfaFactorsStub{err: errors.New("factor store down")}
				p.tenantMFA = &tenantMFAStub{tenants: []string{tenant}}
			},
			inLog: "factor store down",
		},
		{
			name: "a failed tenant requirement read",
			wire: func(p *product) {
				p.mfa = &mfaFactorsStub{}
				p.tenantMFA = &tenantMFAStub{err: errors.New("settings down")}
			},
			inLog: "settings down",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			issued := h.issue(tenant, "alice@example.com")
			h.acceptAsHTTP("acct-alice", "alice@example.com")
			c.wire(h.p)

			body := acceptInvitation(t, h, issued.Token)
			if body.MFASetupDue {
				t.Error("mfa_setup_due = true, want false on a failed read")
			}
			if row := h.row(issued.Invitation.ID); row.Status != statusAccepted {
				t.Errorf("invitation status = %d, want accepted: the acceptance must commit despite the notice failure", row.Status)
			}
			logs := h.logs.String()
			if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, c.inLog) {
				t.Errorf("the failed read logged %q, want a Warn naming %q", logs, c.inLog)
			}
		})
	}
}
