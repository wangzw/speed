package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

// TestTheAccountListFiltersByMemberOf checks that member_of resolves the organization name and narrows the page to its members.
func TestTheAccountListFiltersByMemberOf(t *testing.T) {
	r := newRig(t)
	r.directory.put("acme", "tenant-acme-id")
	r.accounts.addMember("tenant-acme-id", userID)

	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts?member_of=acme&kind=user&status=active", nil, fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if q := r.accounts.lastList(); q.MemberOf != "tenant-acme-id" {
		t.Errorf("the account query member filter = %q, want the resolved identifier", q.MemberOf)
	}
	var page struct {
		Accounts []struct {
			ID string `json:"id"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("the response %q is not a page: %v", rec.Body.String(), err)
	}
	if len(page.Accounts) != 1 || page.Accounts[0].ID != string(userID) {
		t.Errorf("the page holds %+v, want only the member %s", page.Accounts, userID)
	}
}

// TestTheAccountListAnswersAnEmptyPageForAnUnknownMemberOrganization checks that a name no organization carries is an empty 200 page without a list read.
func TestTheAccountListAnswersAnEmptyPageForAnUnknownMemberOrganization(t *testing.T) {
	r := newRig(t)
	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts?member_of=ghost", nil, fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("the response %q is not JSON: %v", rec.Body.String(), err)
	}
	if got := string(raw["accounts"]); got != "[]" {
		t.Errorf("accounts = %s, want an empty array", got)
	}
	if r.accounts.listCalls != 0 {
		t.Errorf("the account list read ran %d time(s), want none", r.accounts.listCalls)
	}
}

// TestTheAccountListRefusesAMalformedMemberOrganization checks that a member_of name with whitespace is a 400 before any lookup.
func TestTheAccountListRefusesAMalformedMemberOrganization(t *testing.T) {
	r := newRig(t)
	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts?member_of=a%20b", nil, fresh()...)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if got := problemCode(t, rec.Body.String()); got != "bad-request" {
		t.Errorf("problem code = %q, want bad-request", got)
	}
	if r.accounts.listCalls != 0 {
		t.Errorf("the account list read ran %d time(s), want none", r.accounts.listCalls)
	}
	if got := r.directory.count(); got != 0 {
		t.Errorf("the tenant directory was called %d time(s), want none", got)
	}
}

// TestTheAccountListRefusesMemberOfWithoutATenantDirectory checks that an assembly with no directory answers 503.
func TestTheAccountListRefusesMemberOfWithoutATenantDirectory(t *testing.T) {
	r := newRig(t)
	r.p.tenantDirectory = nil
	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts?member_of=acme", nil, fresh()...)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	if got := problemCode(t, rec.Body.String()); got != "unavailable" {
		t.Errorf("problem code = %q, want unavailable", got)
	}
	if r.accounts.listCalls != 0 {
		t.Errorf("the account list read ran %d time(s), want none", r.accounts.listCalls)
	}
}

// TestTheAccountListAnswers503WhenTheTenantDirectoryFails checks that a directory read failure is a 503.
func TestTheAccountListAnswers503WhenTheTenantDirectoryFails(t *testing.T) {
	r := newRig(t)
	r.directory.fail(errors.New("the roster is down"))
	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts?member_of=acme", nil, fresh()...)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	if got := problemCode(t, rec.Body.String()); got != "unavailable" {
		t.Errorf("problem code = %q, want unavailable", got)
	}
	if r.accounts.listCalls != 0 {
		t.Errorf("the account list read ran %d time(s), want none", r.accounts.listCalls)
	}
}

// TestTheAccountListDoesNotResolveMemberOfWithoutReadPermission checks that the account.read decision precedes the directory lookup.
func TestTheAccountListDoesNotResolveMemberOfWithoutReadPermission(t *testing.T) {
	r := newRig(t)
	r.directory.put("acme", "tenant-acme-id")
	r.decider.allow = false
	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts?member_of=acme", nil, fresh()...)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if got := r.directory.count(); got != 0 {
		t.Errorf("the tenant directory was called %d time(s), want none", got)
	}
	if r.accounts.listCalls != 0 {
		t.Errorf("the account list read ran %d time(s), want none", r.accounts.listCalls)
	}
	if got := r.decider.count(); got == 0 {
		t.Error("the account.read decision was never asked")
	}
	decision, _ := r.decider.last()
	if decision.Action != authn.ActionAccountRead {
		t.Errorf("the decision asked for %q, want account.read", decision.Action)
	}
}
