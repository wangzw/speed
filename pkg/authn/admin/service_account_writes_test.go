package admin

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/vislake/speed/pkg/authn"
)

const serviceAccountNoLoginProblemType = "urn:speed:authn:service-account-no-login"

type serviceAccountWriteCase struct {
	name        string
	method      string
	path        func(authn.AccountID) string
	body        any
	successCode int
	strong      bool
	writes      func(*rig) int
}

func serviceAccountWriteCases() []serviceAccountWriteCase {
	path := func(id authn.AccountID, suffix string) string {
		return "/api/v1/system/auth/accounts/" + string(id) + suffix
	}
	return []serviceAccountWriteCase{
		{
			name:        "identifier add",
			method:      http.MethodPost,
			path:        func(id authn.AccountID) string { return path(id, "/identifiers") },
			body:        map[string]any{"kind": "email", "value": "svc@example.com"},
			successCode: http.StatusNoContent,
			writes:      func(r *rig) int { return r.accountAdm.count("add-identifier") },
		},
		{
			name:        "identifier remove",
			method:      http.MethodDelete,
			path:        func(id authn.AccountID) string { return path(id, "/identifiers/"+identifier) },
			successCode: http.StatusNoContent,
			writes:      func(r *rig) int { return r.accountAdm.count("remove-identifier") },
		},
		{
			name:        "password reset",
			method:      http.MethodPost,
			path:        func(id authn.AccountID) string { return path(id, "/password") },
			body:        map[string]any{"password": "a-long-temporary-one"},
			successCode: http.StatusNoContent,
			strong:      true,
			writes:      func(r *rig) int { return r.passwords.calls },
		},
		{
			name:        "mfa required",
			method:      http.MethodPost,
			path:        func(id authn.AccountID) string { return path(id, "/mfa-required") },
			body:        map[string]any{"required": true},
			successCode: http.StatusNoContent,
			writes:      func(r *rig) int { return r.accountAdm.count("set-mfa-required") },
		},
		{
			name:        "mfa reset",
			method:      http.MethodPost,
			path:        func(id authn.AccountID) string { return path(id, "/mfa-reset") },
			successCode: http.StatusOK,
			strong:      true,
			writes:      func(r *rig) int { return r.mfa.resets },
		},
	}
}

// TestAdminWritesRefuseAServiceAccount checks that each admin account write refuses a
// service-account target with 409 service-account-no-login without auditing or writing.
func TestAdminWritesRefuseAServiceAccount(t *testing.T) {
	const svcID = authn.AccountID("acct-service")
	for _, tc := range serviceAccountWriteCases() {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.accounts.put(svcID, authn.Account{Kind: authn.KindService, Status: authn.StatusActive})
			rec := r.do(tc.method, tc.path(svcID), tc.body, fresh()...)
			if rec.Code != http.StatusConflict {
				t.Errorf("status = %d, want 409; body %s", rec.Code, rec.Body.String())
			}
			var p struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
				t.Errorf("decoding the problem body %q: %v", rec.Body.String(), err)
			} else if p.Type != serviceAccountNoLoginProblemType {
				t.Errorf("problem type = %q, want %q", p.Type, serviceAccountNoLoginProblemType)
			}
			if n := tc.writes(r); n != 0 {
				t.Errorf("the write ran %d times, want none", n)
			}
			if n := len(r.audit.entries()); n != 0 {
				t.Errorf("%d audit rows were written, want none", n)
			}
			if n := r.sessions.revoked + r.sessions.revokedAcct; n != 0 {
				t.Errorf("sessions were revoked %d times, want none", n)
			}
		})
	}
}

// TestAdminWritesChangeAUserAccount checks that the five admin account writes against a user
// account answer their success status with one write and one mandatory audit row.
func TestAdminWritesChangeAUserAccount(t *testing.T) {
	for _, tc := range serviceAccountWriteCases() {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			rec := r.do(tc.method, tc.path(userID), tc.body, fresh()...)
			if rec.Code != tc.successCode {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tc.successCode, rec.Body.String())
			}
			if n := tc.writes(r); n != 1 {
				t.Errorf("the write ran %d times, want once", n)
			}
			if n := len(r.audit.entries()); n != 1 {
				t.Errorf("%d audit rows were written, want one", n)
			}
		})
	}
}

// TestAdminReadsAnswerForAServiceAccount checks that the account read and the factor list
// answer for a service account.
func TestAdminReadsAnswerForAServiceAccount(t *testing.T) {
	const svcID = authn.AccountID("acct-service")
	r := newRig(t)
	r.accounts.put(svcID, authn.Account{Kind: authn.KindService, Status: authn.StatusActive})
	r.mfa.factors = []authn.FactorRecord{{Kind: authn.FactorTOTP, Label: "phone", Status: authn.FactorActive}}

	rec := r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(svcID), nil, fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET account: status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Account struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"account"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decoding the account body: %v", err)
	}
	if envelope.Account.ID != string(svcID) || envelope.Account.Kind != string(authn.KindService) {
		t.Errorf("the account view = %+v, want id %q and kind %q", envelope.Account, svcID, authn.KindService)
	}

	rec = r.do(http.MethodGet, "/api/v1/system/auth/accounts/"+string(svcID)+"/factors", nil, fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET factors: status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	var factors struct {
		Factors []struct {
			Kind   string `json:"kind"`
			Label  string `json:"label"`
			Status string `json:"status"`
		} `json:"factors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &factors); err != nil {
		t.Fatalf("decoding the factor list: %v", err)
	}
	if len(factors.Factors) != 1 || factors.Factors[0].Kind != "totp" ||
		factors.Factors[0].Label != "phone" || factors.Factors[0].Status != "active" {
		t.Errorf("the factor list = %+v, want one active totp factor labelled phone", factors.Factors)
	}
}

// TestADeciderRefusalOnAServiceAccountIsForbidden checks that a Decider refusal on a
// service-account target answers 403 forbidden rather than the service-account refusal.
func TestADeciderRefusalOnAServiceAccountIsForbidden(t *testing.T) {
	const svcID = authn.AccountID("acct-service")
	for _, tc := range serviceAccountWriteCases() {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.accounts.put(svcID, authn.Account{Kind: authn.KindService, Status: authn.StatusActive})
			r.decider.allow = false
			rec := r.do(tc.method, tc.path(svcID), tc.body, fresh()...)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body %s", rec.Code, rec.Body.String())
			}
			if got := problemCode(t, rec.Body.String()); got != "forbidden" {
				t.Errorf("problem code = %q, want forbidden", got)
			}
			if n := r.decider.count(); n != 1 {
				t.Errorf("the Decider was asked %d times, want once", n)
			}
			if n := tc.writes(r); n != 0 {
				t.Errorf("the write ran %d times, want none", n)
			}
			if n := len(r.audit.entries()); n != 0 {
				t.Errorf("%d audit rows were written, want none", n)
			}
		})
	}
}

// TestTheServiceAccountRefusalFollowsTheStrengthCheck checks that the two strong admin
// writes answer a caller without a seasoned factor before refusing a service account.
func TestTheServiceAccountRefusalFollowsTheStrengthCheck(t *testing.T) {
	const svcID = authn.AccountID("acct-service")
	for _, tc := range serviceAccountWriteCases() {
		if !tc.strong {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.accounts.put(svcID, authn.Account{Kind: authn.KindService, Status: authn.StatusActive})
			r.mfa.seasoned = false
			rec := r.do(tc.method, tc.path(svcID), tc.body, fresh()...)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body %s", rec.Code, rec.Body.String())
			}
			if got := problemCode(t, rec.Body.String()); got != "factor-not-seasoned" {
				t.Errorf("problem code = %q, want factor-not-seasoned", got)
			}
			if n := tc.writes(r); n != 0 {
				t.Errorf("the write ran %d times, want none", n)
			}
			if n := len(r.audit.entries()); n != 0 {
				t.Errorf("%d audit rows were written, want none", n)
			}
		})
	}
}
