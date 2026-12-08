package admin

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/tenant"
)

// TestADeletedTenantRefusesEveryPolicyWrite checks that a deleted tenant refuses every policy write.
func TestADeletedTenantRefusesEveryPolicyWrite(t *testing.T) {
	for _, c := range writeRouteCases() {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, authz.PermissionAccountRead).withRoster(&stubRoster{})
			r.roster.answer("t1", tenant.StatusDeleted)
			w := r.serve(c.route(r.p), c.method, c.target, c.params, c.body)
			if w.Code != http.StatusConflict {
				t.Fatalf("a write on a deleted tenant answered %d, want 409; the body was %q", w.Code, w.Body.String())
			}
			if p := decodeProblem(t, w.Body.String()); p.Type != "urn:speed:authz:conflict" {
				t.Fatalf("the refusal's type = %q, want urn:speed:authz:conflict", p.Type)
			}
			if got := r.audit.entries(); len(got) != 0 {
				t.Fatalf("the refused write landed audit rows %+v, want none", got)
			}
			if got := r.manager.recorded(); len(got) != 0 {
				t.Fatalf("the refused write reached the manager %+v, want no call", got)
			}
			if got := r.roster.asked(); len(got) != 1 || got[0] != "t1" {
				t.Fatalf("the roster was asked %v, want exactly the path tenant t1", got)
			}
		})
	}
}

// TestAnUnreadableRosterIsA503 checks that an unreadable roster is a 503.
func TestAnUnreadableRosterIsA503(t *testing.T) {
	r := newRig(t).withRoster(&stubRoster{})
	logs := newCapturedLogs()
	r.p.logger = slog.New(logs)
	r.roster.fail(errors.New("the roster's store is down"))
	w := r.serve(rolePutRoute(r.p), http.MethodPut, "/api/v1/system/tenants/t1/roles/r1",
		params("tenant", "t1", "role", "r1"), roleBody{Description: "Runs it."})
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("a write with an unreadable roster answered %d, want 503; the body was %q", w.Code, w.Body.String())
	}
	if p := decodeProblem(t, w.Body.String()); strings.HasPrefix(p.Type, "urn:speed:") {
		t.Fatalf("the 503 carries the problem type %q, want none of this surface's", p.Type)
	}
	if got := r.audit.entries(); len(got) != 0 {
		t.Fatalf("the write landed audit rows %+v, want none", got)
	}
	if got := r.manager.recorded(); len(got) != 0 {
		t.Fatalf("the write reached the manager %+v, want no call", got)
	}
	carried := false
	for _, record := range logs.entries() {
		if record.level == slog.LevelError && strings.Contains(record.attrs["cause"], "the roster's store is down") {
			carried = true
		}
	}
	if !carried {
		t.Fatalf("no ERROR line carries the cause: %+v", logs.entries())
	}
}

// TestReadsNeverAskTheRoster checks that the reads never ask the roster and answer the same on a deleted tenant.
func TestReadsNeverAskTheRoster(t *testing.T) {
	r := newRig(t).withRoster(&stubRoster{})
	r.roster.answer("t1", tenant.StatusDeleted)
	reads := []struct {
		name   string
		route  gin.HandlerFunc
		target string
		params gin.Params
	}{
		{"the catalog", readRoute(r.p, permissionListOperation.Handle(r.p.handlePermissionList)), "/api/v1/system/permissions", nil},
		{"the roles", readRoute(r.p, roleListOperation.Handle(r.p.handleRoleList)), "/api/v1/system/tenants/t1/roles", params("tenant", "t1")},
		{"the grants", readRoute(r.p, grantListOperation.Handle(r.p.handleGrantList)), "/api/v1/system/tenants/t1/roles/r1/grants", params("tenant", "t1", "role", "r1")},
		{"the bindings", readRoute(r.p, bindingListOperation.Handle(r.p.handleBindingList)), "/api/v1/system/tenants/t1/bindings", params("tenant", "t1")},
		{"the account's bindings", readRoute(r.p, bindingOfOperation.Handle(r.p.handleBindingOf)), "/api/v1/system/tenants/t1/bindings/acct-1", params("tenant", "t1", "account", "acct-1")},
	}
	for _, c := range reads {
		t.Run(c.name, func(t *testing.T) {
			if w := r.serve(c.route, http.MethodGet, c.target, c.params, nil); w.Code != http.StatusOK {
				t.Fatalf("the read answered %d, want 200; the body was %q", w.Code, w.Body.String())
			}
		})
	}
	if got := r.roster.asked(); len(got) != 0 {
		t.Fatalf("a read asked the roster %v, want no question", got)
	}
}

// TestARowThatIsNotDeletedWritesAsBefore checks that a row that is not deleted writes as before.
func TestARowThatIsNotDeletedWritesAsBefore(t *testing.T) {
	cases := []struct {
		name    string
		status  tenant.Status
		present bool
	}{
		{"an active row", tenant.StatusActive, true},
		{"a disabled row", tenant.StatusDisabled, true},
		{"an unknown-status row", tenant.Status(99), true},
		{"a row the roster does not hold", tenant.StatusActive, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, authz.PermissionAccountRead).withRoster(&stubRoster{})
			if c.present {
				r.roster.answer("t1", c.status)
			}
			w := r.serve(rolePutRoute(r.p), http.MethodPut, "/api/v1/system/tenants/t1/roles/r1",
				params("tenant", "t1", "role", "r1"), roleBody{Description: "Runs it."})
			if w.Code != http.StatusNoContent {
				t.Fatalf("the write answered %d, want 204; the body was %q", w.Code, w.Body.String())
			}
			if got := r.manager.recorded(); len(got) != 1 {
				t.Fatalf("the manager calls = %+v, want the write to land", got)
			}
			if got := r.roster.asked(); len(got) != 1 {
				t.Fatalf("the roster was asked %v, want one question", got)
			}
		})
	}
}

// TestTheRefusalsBeforeTheDeletedTenantCheckStillWin checks that the refusals before the deleted-tenant check still win.
func TestTheRefusalsBeforeTheDeletedTenantCheckStillWin(t *testing.T) {
	t.Run("the registration gate", func(t *testing.T) {
		r := newRig(t).withRoster(&stubRoster{})
		r.roster.answer("t1", tenant.StatusDeleted)
		r.signup.answer(authn.SignupPending, nil)
		w := r.serve(rolePutRoute(r.p), http.MethodPut, "/api/v1/system/tenants/t1/roles/r1",
			params("tenant", "t1", "role", "r1"), roleBody{Description: "Runs it."})
		if w.Code != http.StatusForbidden {
			t.Fatalf("an unverified write answered %d, want 403", w.Code)
		}
		if p := decodeProblem(t, w.Body.String()); p.Type != authn.ContactRequiredProblemType {
			t.Fatalf("the refusal's type = %q, want %q", p.Type, authn.ContactRequiredProblemType)
		}
		if got := r.roster.asked(); len(got) != 0 {
			t.Fatalf("the registration gate passed the roster question %v", got)
		}
	})

	t.Run("the permission decision", func(t *testing.T) {
		r := newRig(t).withRoster(&stubRoster{})
		r.roster.answer("t1", tenant.StatusDeleted)
		r.guard.allow = false
		w := r.serve(rolePutRoute(r.p), http.MethodPut, "/api/v1/system/tenants/t1/roles/r1",
			params("tenant", "t1", "role", "r1"), roleBody{Description: "Runs it."})
		if w.Code != http.StatusForbidden {
			t.Fatalf("a denied write answered %d, want 403", w.Code)
		}
		if got := r.roster.asked(); len(got) != 0 {
			t.Fatalf("the permission decision passed the roster question %v", got)
		}
	})

	t.Run("the shape checks", func(t *testing.T) {
		r := newRig(t).withRoster(&stubRoster{})
		r.roster.answer("t1", tenant.StatusDeleted)
		w := r.serve(writeRoute(r.p, grantPutOperation.Handle(r.p.handleGrantPut)), http.MethodPut,
			"/api/v1/system/tenants/t1/roles/r1/grants/authn.account.read",
			params("tenant", "t1", "role", "r1", "permission", string(authz.PermissionAccountRead)), nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("a grant on an undeclared permission answered %d, want 400", w.Code)
		}
		if got := r.roster.asked(); len(got) != 0 {
			t.Fatalf("the shape check passed the roster question %v", got)
		}
	})

	t.Run("the caller's own tenant-admin binding", func(t *testing.T) {
		r := newRig(t).withRoster(&stubRoster{})
		r.roster.answer("t1", tenant.StatusDeleted)
		w := r.serve(writeRoute(r.p, bindingDeleteOperation.Handle(r.p.handleBindingDelete)), http.MethodDelete,
			"/api/v1/system/tenants/t1/bindings/test-account/tenant-admin",
			params("tenant", "t1", "account", "test-account", "role", string(authz.TenantAdminRole)), nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("removing the caller's own tenant-admin binding answered %d, want 403", w.Code)
		}
		if p := decodeProblem(t, w.Body.String()); p.Type != "urn:speed:authz:protected" {
			t.Fatalf("the refusal's type = %q, want urn:speed:authz:protected", p.Type)
		}
		if got := r.roster.asked(); len(got) != 0 {
			t.Fatalf("the own-binding refusal passed the roster question %v", got)
		}
	})

	for _, c := range writeRouteCases() {
		t.Run("a denying write guard on "+c.name, func(t *testing.T) {
			r := newRig(t, authz.PermissionAccountRead).withRoster(&stubRoster{})
			r.roster.answer("t1", tenant.StatusDeleted)
			r.writeGuard.refuse()
			w := r.serve(c.route(r.p), c.method, c.target, c.params, c.body)
			if w.Code != http.StatusForbidden {
				t.Fatalf("a write guard's denial answered %d, want 403", w.Code)
			}
			if p := decodeProblem(t, w.Body.String()); p.Type != "urn:speed:authz:protected" {
				t.Fatalf("the refusal's type = %q, want urn:speed:authz:protected", p.Type)
			}
			if got := r.writeGuard.asked(); len(got) != 1 {
				t.Fatalf("the write guard was asked %+v, want one question", got)
			}
			if got := r.roster.asked(); len(got) != 0 {
				t.Fatalf("the write guard's denial passed the roster question %v", got)
			}
		})
	}
}

// TestTheDeletedTenantCheckPrecedesTheTenantNameRead checks that the deleted-tenant check precedes the
// tenant-name read on every write route.
func TestTheDeletedTenantCheckPrecedesTheTenantNameRead(t *testing.T) {
	for _, c := range writeRouteCases() {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, authz.PermissionAccountRead).withRoster(&stubRoster{})
			r.roster.answer("t1", tenant.StatusDeleted)
			names := &countingNames{}
			r.withNames(names)
			w := r.serve(c.route(r.p), c.method, c.target, c.params, c.body)
			if w.Code != http.StatusConflict {
				t.Fatalf("a write on a deleted tenant answered %d, want 409", w.Code)
			}
			if got := names.asked(); len(got) != 0 {
				t.Fatalf("the tenant name was read %v before the deleted-tenant refusal", got)
			}
		})
	}
}

// TestTheRosterIsTakenUpFromTheAssembly checks that the roster is taken up from the assembly.
func TestTheRosterIsTakenUpFromTheAssembly(t *testing.T) {
	t.Run("a delivered roster is taken up", func(t *testing.T) {
		roster := &stubRoster{}
		var instance any
		if err := (managementAssembly{roster: roster, record: &instance}).drive(t, core.StageInit, nil); err != nil {
			t.Fatalf("the drive failed: %v", err)
		}
		p := productOfAssembly(t, instance)
		if p.roster == nil || any(p.roster) != any(roster) {
			t.Fatalf("Init took up roster %v, want the delivered %v", p.roster, roster)
		}
	})

	t.Run("an absent roster is legal", func(t *testing.T) {
		var instance any
		if err := (managementAssembly{record: &instance}).drive(t, core.StageInit, nil); err != nil {
			t.Fatalf("the drive failed without a roster: %v", err)
		}
		if p := productOfAssembly(t, instance); p.roster != nil {
			t.Fatalf("Init took up roster %v from an assembly that delivered none", p.roster)
		}
	})
}
