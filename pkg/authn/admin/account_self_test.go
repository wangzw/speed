package admin

import (
	"net/http"
	"testing"

	"github.com/vislake/speed/pkg/authn/authntest"
)

// TestTheAccountDeleteRefusesDeletingTheCaller checks that an operator cannot delete their own account.
func TestTheAccountDeleteRefusesDeletingTheCaller(t *testing.T) {
	r := newRig(t)
	rec := r.do(http.MethodDelete, "/api/v1/system/auth/accounts/"+string(adminID), nil, fresh()...)
	if rec.Code != http.StatusConflict {
		t.Fatalf("deleting the caller: status = %d, want 409; body %s", rec.Code, rec.Body.String())
	}
	if got, want := problemType(t, rec.Body.String()), "urn:speed:authn:cannot-delete-self"; got != want {
		t.Errorf("problem type = %q, want %q", got, want)
	}
	if n := r.accountAdm.count("delete"); n != 0 {
		t.Errorf("Delete was called %d time(s), want none", n)
	}
	if rows := r.audit.entries(); len(rows) != 0 {
		t.Errorf("the refusal wrote %d audit row(s), want none: %+v", len(rows), rows)
	}
}

// TestTheAccountStatusRefusesDisablingTheCaller checks that an operator cannot disable their own account.
func TestTheAccountStatusRefusesDisablingTheCaller(t *testing.T) {
	r := newRig(t)
	rec := r.do(http.MethodPost, "/api/v1/system/auth/accounts/"+string(adminID)+"/status",
		map[string]any{"status": "disabled"}, fresh()...)
	if rec.Code != http.StatusConflict {
		t.Fatalf("disabling the caller: status = %d, want 409; body %s", rec.Code, rec.Body.String())
	}
	if got, want := problemType(t, rec.Body.String()), "urn:speed:authn:cannot-disable-self"; got != want {
		t.Errorf("problem type = %q, want %q", got, want)
	}
	if n := r.accountAdm.count("set-status"); n != 0 {
		t.Errorf("SetStatus was called %d time(s), want none", n)
	}
	if rows := r.audit.entries(); len(rows) != 0 {
		t.Errorf("the refusal wrote %d audit row(s), want none: %+v", len(rows), rows)
	}
}

// TestTheAccountStatusAllowsActivatingTheCaller checks that setting one's own status to active is not refused.
func TestTheAccountStatusAllowsActivatingTheCaller(t *testing.T) {
	r := newRig(t)
	rec := r.do(http.MethodPost, "/api/v1/system/auth/accounts/"+string(adminID)+"/status",
		map[string]any{"status": "active"}, fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("activating the caller: status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	if n := r.accountAdm.count("set-status"); n != 1 {
		t.Errorf("SetStatus was called %d time(s), want once", n)
	}
}

// TestTheAccountWritesOnAnotherAccountSucceed checks that the refusal concerns the caller alone.
func TestTheAccountWritesOnAnotherAccountSucceed(t *testing.T) {
	r := newRig(t)
	rec := r.do(http.MethodDelete, "/api/v1/system/auth/accounts/"+string(userID), nil, fresh()...)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("deleting another account: status = %d, want 204; body %s", rec.Code, rec.Body.String())
	}
	if n := r.accountAdm.count("delete"); n != 1 {
		t.Errorf("Delete was called %d time(s), want once", n)
	}

	r = newRig(t)
	rec = r.do(http.MethodPost, "/api/v1/system/auth/accounts/"+string(userID)+"/status",
		map[string]any{"status": "disabled"}, fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("disabling another account: status = %d, want 200; body %s", rec.Code, rec.Body.String())
	}
	if n := r.accountAdm.count("set-status"); n != 1 {
		t.Errorf("SetStatus was called %d time(s), want once", n)
	}
}

// TestTheSelfRefusalComesBeforeTheStrengthCheck checks that a caller without fresh multi-factor authentication is refused for the self-deletion rather than for the authentication.
func TestTheSelfRefusalComesBeforeTheStrengthCheck(t *testing.T) {
	r := newRig(t)
	rec := r.do(http.MethodDelete, "/api/v1/system/auth/accounts/"+string(adminID), nil,
		authntest.WithAccount(adminID))
	if rec.Code != http.StatusConflict {
		t.Fatalf("deleting the caller without fresh authentication: status = %d, want 409; body %s", rec.Code, rec.Body.String())
	}
	if got, want := problemType(t, rec.Body.String()), "urn:speed:authn:cannot-delete-self"; got != want {
		t.Errorf("problem type = %q, want %q", got, want)
	}
	if n := r.accountAdm.count("delete"); n != 0 {
		t.Errorf("Delete was called %d time(s), want none", n)
	}
}
