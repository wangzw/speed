package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/tenant"
)

// TestTheListAnswersEveryTenantInRosterOrder checks that List answers every tenant in
// the roster's order.
func TestTheListAnswersEveryTenantInRosterOrder(t *testing.T) {
	r := newRig(t)
	r.catalog.list = []tenant.Tenant{
		{ID: "t_acme", Name: "acme", Status: tenant.StatusActive},
		{ID: "t_globex", Name: "globex", Status: tenant.StatusDisabled},
	}

	w := r.do(http.MethodGet, pathTenants, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
	}
	var got struct {
		Tenants []tenantView `json:"tenants"`
	}
	decode(t, w, &got)
	if len(got.Tenants) != 2 ||
		got.Tenants[0].Name != "acme" || got.Tenants[1].Name != "globex" {
		t.Fatalf("tenants = %+v, want acme then globex, in the roster's order", got.Tenants)
	}
	if got.Tenants[0].Status != "active" || got.Tenants[1].Status != "disabled" {
		t.Errorf("statuses = %q, %q; want active, disabled", got.Tenants[0].Status, got.Tenants[1].Status)
	}
}

// TestTheGetAnswersOneTenant checks that Get answers the one tenant with the given
// identifier.
func TestTheGetAnswersOneTenant(t *testing.T) {
	r := newRig(t)
	r.catalog.held = tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive}
	r.catalog.found = true

	w := r.do(http.MethodGet, pathTenants+"/t_acme", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
	}
	var got struct {
		Tenant tenantView `json:"tenant"`
	}
	decode(t, w, &got)
	if got.Tenant.Name != "acme" || got.Tenant.Status != "active" || got.Tenant.Kind != "business" {
		t.Errorf("tenant = %+v, want acme active and business", got.Tenant)
	}
	calls := r.catalog.recorded()
	if len(calls) != 1 || calls[0].op != "Get" || calls[0].id != "t_acme" {
		t.Fatalf("roster calls = %+v, want one Get of t_acme", calls)
	}
}

// A tenant the roster does not hold is a bare 404: no problem type, so the
// answer says something is not there and not which refusal it was.
func TestTheGetOfAnUnknownTenantIs404(t *testing.T) {
	r := newRig(t)
	w := r.do(http.MethodGet, pathTenants+"/t_ghost", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body %s)", w.Code, w.Body.String())
	}
	if w.Body.Len() != 0 {
		t.Errorf("a 404 carried a body %q, want a bare status", w.Body.String())
	}
}

// Names are immutable after creation: a PATCH on a tenant path reaches no
// handler, so the request is a bare 404 and nothing reaches the roster or audit.
func TestTheNameChangeRouteIsGone(t *testing.T) {
	r := newRig(t)
	w := r.do(http.MethodPatch, pathTenants+"/t_acme", map[string]string{"name": "acme-labs"})
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body %s)", w.Code, w.Body.String())
	}
	if calls := r.catalog.recorded(); len(calls) != 0 {
		t.Errorf("roster calls = %+v, want none: no route reads the roster", calls)
	}
	if rows := r.audit.entries(); len(rows) != 0 {
		t.Errorf("audit rows = %+v, want none", rows)
	}
}

// TestTheCreateAnswersCreatedAndPassesTheRowOn checks that Create answers 201 and
// passes the row on to the roster.
func TestTheCreateAnswersCreatedAndPassesTheRowOn(t *testing.T) {
	r := newRig(t)
	w := r.do(http.MethodPost, pathTenants, createBody{Name: "acme"})
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body %s)", w.Code, w.Body.String())
	}
	var got struct {
		Tenant tenantView `json:"tenant"`
	}
	decode(t, w, &got)
	if got.Tenant.Name != "acme" || got.Tenant.Status != "active" {
		t.Errorf("tenant = %+v, want the registration, active", got.Tenant)
	}
	if !got.Tenant.CreatedAt.Equal(provisionedAt) {
		t.Errorf("created_at = %v, want the roster's %v", got.Tenant.CreatedAt, provisionedAt)
	}
	calls := r.provisioner.recorded()
	if len(calls) != 1 {
		t.Fatalf("the provisioner was asked %+v, want one registration", calls)
	}
	want := tenant.Tenant{
		Name: "acme", Status: tenant.StatusActive,
		OwnerAccount: authntest.DefaultAccount.String(),
	}
	if calls[0].tenant.Name != want.Name || calls[0].tenant.Status != want.Status ||
		calls[0].tenant.OwnerAccount != want.OwnerAccount {
		t.Errorf("the row passed on = %+v, want name, state and owner from %+v", calls[0].tenant, want)
	}
	if !strings.HasPrefix(string(calls[0].tenant.ID), "org-") {
		t.Errorf("the generated identifier is %q, want the org- prefix", calls[0].tenant.ID)
	}
}

// TestTheStatusChangePassesTheTargetOn checks that a status change passes the target
// tenant on to the roster.
func TestTheStatusChangePassesTheTargetOn(t *testing.T) {
	r := newRig(t)
	w := r.do(http.MethodPost, pathTenants+"/t_acme/status", statusBody{Status: "disabled"})
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204 (body %s)", w.Code, w.Body.String())
	}
	calls := r.catalog.recorded()
	if len(calls) != 1 || calls[0].op != "SetStatus" ||
		calls[0].id != "t_acme" || calls[0].status != tenant.StatusDisabled {
		t.Fatalf("roster calls = %+v, want one SetStatus(t_acme, disabled)", calls)
	}
}

// The decision is asked per method, tenant.read for a read and tenant.manage for a
// write, always in the platform domain, so the request's own tenant never steers it.
func TestTheDecisionIsAskedPerMethodInThePlatformDomain(t *testing.T) {
	cases := map[string]struct {
		method string
		target string
		body   any
		want   authz.Permission
	}{
		"list":             {http.MethodGet, pathTenants, nil, PermissionTenantRead},
		"get":              {http.MethodGet, pathTenants + "/t", nil, PermissionTenantRead},
		"create":           {http.MethodPost, pathTenants, createBody{Name: "abc"}, PermissionTenantManage},
		"request transfer": {http.MethodPost, pathTenants + "/t/owner/requests", map[string]any{"account": "acc-2"}, PermissionTenantManage},
		"pending transfer": {http.MethodGet, pathTenants + "/t/owner/requests/pending", nil, PermissionTenantRead},
		"delete":           {http.MethodDelete, pathTenants + "/t", nil, PermissionTenantManage},
		"status":           {http.MethodPost, pathTenants + "/t/status", statusBody{Status: "active"}, PermissionTenantManage},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			g := newRig(t)
			g.do(tc.method, tc.target, tc.body)
			asked := g.guard.askedFor()
			if len(asked) == 0 {
				t.Fatalf("the guard was not asked, want [%q]", tc.want)
			}
			for _, perm := range asked {
				if perm != tc.want {
					t.Fatalf("the guard was asked %v, want only %q", asked, tc.want)
				}
			}
			domains := g.guard.domainsAsked()
			if len(domains) == 0 {
				t.Fatalf("the decision named no domain, want %q", authz.PlatformDomain)
			}
			for _, domain := range domains {
				if domain != authz.PlatformDomain {
					t.Fatalf("the decision was made in %v, want only %q", domains, authz.PlatformDomain)
				}
			}
		})
	}
}

// A request with no identity is a 401 with the realm challenge and reaches neither
// the guard nor the roster nor the audit.
func TestARequestWithNoIdentityIsA401(t *testing.T) {
	for name, tc := range map[string]struct {
		method string
		target string
		body   any
	}{
		"list":   {http.MethodGet, pathTenants, nil},
		"get":    {http.MethodGet, pathTenants + "/t", nil},
		"create": {http.MethodPost, pathTenants, createBody{Name: "abc"}},
		"status": {http.MethodPost, pathTenants + "/t/status", statusBody{Status: "active"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			w := r.doAnonymous(tc.method, tc.target)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", w.Code)
			}
			if got := w.Header().Get("WWW-Authenticate"); got != `Bearer realm="public", Cookie realm="public"` {
				t.Errorf("WWW-Authenticate = %q, want the realm challenge", got)
			}
			if len(r.catalog.recorded()) != 0 {
				t.Error("an anonymous request reached the roster")
			}
			if len(r.audit.entries()) != 0 {
				t.Error("an anonymous request wrote an audit row")
			}
			if len(r.guard.askedFor()) != 0 {
				t.Error("an anonymous request asked the guard")
			}
		})
	}
}

// A guard refusal is answered by the guard — a 403 for a denial and a 503 for an
// outage — and reaches no roster and no audit.
func TestAGuardRefusalReachesNoRoster(t *testing.T) {
	t.Run("denial", func(t *testing.T) {
		r := newRig(t)
		r.guard.allow = false
		w := r.do(http.MethodPost, pathTenants, createBody{Name: "abc"})
		if w.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", w.Code)
		}
		if len(r.catalog.recorded()) != 0 || len(r.audit.entries()) != 0 {
			t.Error("a denied request reached the roster or wrote an audit row")
		}
	})
	t.Run("outage", func(t *testing.T) {
		r := newRig(t)
		r.guard.err = errors.New("engine down")
		w := r.do(http.MethodPost, pathTenants, createBody{Name: "abc"})
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", w.Code)
		}
		if len(r.catalog.recorded()) != 0 {
			t.Error("a request whose decision failed reached the roster")
		}
	})
}

// A write whose mandatory audit row does not land is a 503 and is not carried
// out: the roster is not reached and no failed row is written.
func TestTheMandatoryAuditLandingIsRequired(t *testing.T) {
	writes := map[string]struct {
		method string
		target string
		body   any
	}{
		"create": {http.MethodPost, pathTenants, createBody{Name: "abc"}},
		"status": {http.MethodPost, pathTenants + "/t/status", statusBody{Status: "disabled"}},
	}
	for name, tc := range writes {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.catalog.found = true
			r.audit.fail(errors.New("audit store down"))
			w := r.do(tc.method, tc.target, tc.body)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503 (body %s)", w.Code, w.Body.String())
			}
			for _, call := range r.catalog.recorded() {
				if call.op != "Get" {
					t.Fatalf("the action ran though its mandatory audit row did not land: %+v", r.catalog.recorded())
				}
			}
			if calls := r.provisioner.recorded(); len(calls) != 0 {
				t.Fatalf("the registration ran though its mandatory audit row did not land: %+v", calls)
			}
			if len(r.audit.entries()) != 0 {
				t.Errorf("a failed row was written beside a mandatory row that never landed: %+v", r.audit.entries())
			}
		})
	}
}

// A write the roster refuses is closed with a failed row linked to the mandatory
// one by the action identifier, and the answer is the mapped one.
func TestAFailedWriteClosesWithALinkedRow(t *testing.T) {
	r := newRig(t)
	r.provisioner.fail(tenant.ErrTenantExists)
	w := r.do(http.MethodPost, pathTenants, createBody{Name: "acme"})
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (body %s)", w.Code, w.Body.String())
	}
	rows := r.audit.entries()
	if len(rows) != 2 {
		t.Fatalf("audit rows = %+v, want a mandatory row and a failed row", rows)
	}
	if rows[0].Outcome != outcomeSuccess || rows[1].Outcome != outcomeFailed {
		t.Fatalf("outcomes = %q, %q; want success then failed", rows[0].Outcome, rows[1].Outcome)
	}
	first, second := rows[0].Detail[detailActionID], rows[1].Detail[detailActionID]
	if first == "" || first != second {
		t.Errorf("action ids = %q, %q; want one non-empty value shared by both rows", first, second)
	}
	if rows[0].Action != actionTenantCreate || rows[1].Action != actionTenantCreate {
		t.Errorf("actions = %q, %q; want %q", rows[0].Action, rows[1].Action, actionTenantCreate)
	}
	if rows[0].Object != "acme" {
		t.Errorf("object = %q, want the tenant name acme", rows[0].Object)
	}
}

// Each write route carries its own audit action, one per route, and a read
// writes no audit row at all.
func TestEachWriteCarriesItsOwnAuditAction(t *testing.T) {
	cases := map[string]struct {
		method string
		target string
		body   any
		want   string
	}{
		"create": {http.MethodPost, pathTenants, createBody{Name: "abc"}, actionTenantCreate},
		"status": {http.MethodPost, pathTenants + "/t/status", statusBody{Status: "disabled"}, actionTenantStatus},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.catalog.found = true
			r.do(tc.method, tc.target, tc.body)
			rows := r.audit.entries()
			if len(rows) != 1 || rows[0].Action != tc.want {
				t.Fatalf("audit rows = %+v, want one row with action %q", rows, tc.want)
			}
		})
	}

	for name, target := range map[string]string{
		"list": pathTenants,
		"get":  pathTenants + "/t",
	} {
		t.Run(name+" writes none", func(t *testing.T) {
			r := newRig(t)
			r.do(http.MethodGet, target, nil)
			if len(r.audit.entries()) != 0 {
				t.Errorf("a read wrote an audit row: %+v", r.audit.entries())
			}
		})
	}
}

// The refusal mapping is closed and fail-closed: each sentinel reaches its
// status, and a failure no sentinel names is a 503 whose cause stays in the log.
func TestTheFailureMappingIsClosed(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		for name, tc := range map[string]struct {
			err    error
			status int
			typ    string
		}{
			"an identifier the table holds": {tenant.ErrTenantExists, http.StatusConflict, typePrefix + conflictCode},
			"a name another holds":          {tenant.ErrNameConflict, http.StatusConflict, typePrefix + conflictCode},
			"an unknown failure":            {errors.New("boom"), http.StatusServiceUnavailable, ""},
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				r.provisioner.fail(tc.err)
				w := r.do(http.MethodPost, pathTenants, createBody{Name: "abc"})
				if w.Code != tc.status {
					t.Fatalf("status = %d, want %d (body %s)", w.Code, tc.status, w.Body.String())
				}
				if tc.typ != "" {
					if got := problemOf(t, w); got.Type != tc.typ {
						t.Errorf("problem type = %q, want %q", got.Type, tc.typ)
					}
				}
			})
		}
	})

	t.Run("status", func(t *testing.T) {
		for name, tc := range map[string]struct {
			err    error
			status int
			typ    string
		}{
			"an unknown tenant":  {tenant.ErrInvalidTenant, http.StatusNotFound, ""},
			"a tombstone":        {tenant.ErrTenantDeleted, http.StatusConflict, typePrefix + conflictCode},
			"an unknown failure": {errors.New("boom"), http.StatusServiceUnavailable, ""},
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				r.catalog.setStatusErr = tc.err
				w := r.do(http.MethodPost, pathTenants+"/t/status", statusBody{Status: "disabled"})
				if w.Code != tc.status {
					t.Fatalf("status = %d, want %d (body %s)", w.Code, tc.status, w.Body.String())
				}
				if tc.typ != "" {
					if got := problemOf(t, w); got.Type != tc.typ {
						t.Errorf("problem type = %q, want %q", got.Type, tc.typ)
					}
				}
			})
		}
	})

	t.Run("transfer request", func(t *testing.T) {
		r := newRig(t)
		r.catalog.held = tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive}
		r.catalog.found = true
		r.organization.fail(errors.New("boom"))
		w := r.do(http.MethodPost, pathTenants+"/t_acme/owner/requests", map[string]any{"account": "acc-2"})
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503 (body %s)", w.Code, w.Body.String())
		}
		if !strings.Contains(r.logs.String(), "boom") {
			t.Error("the cause of the 503 did not reach the log")
		}
	})

	t.Run("list", func(t *testing.T) {
		r := newRig(t)
		r.catalog.fail(errors.New("store down"))
		w := r.do(http.MethodGet, pathTenants, nil)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", w.Code)
		}
		if !strings.Contains(r.logs.String(), "store down") {
			t.Error("the cause of the 503 did not reach the log")
		}
	})
}

// A shape refusal after the decision and before the action is a 400 that
// reaches neither the roster nor the audit.
func TestAShapeRefusalReachesNeitherTheRosterNorTheAudit(t *testing.T) {
	cases := map[string]struct {
		method string
		target string
		body   any
	}{
		"create carrying an identifier":            {http.MethodPost, pathTenants, map[string]any{"name": "acme", "id": "t_acme"}},
		"create with a blank name":                 {http.MethodPost, pathTenants, createBody{Name: "a b"}},
		"create with a short name":                 {http.MethodPost, pathTenants, createBody{Name: "ab"}},
		"create with an underscored name":          {http.MethodPost, pathTenants, createBody{Name: "a_b"}},
		"create with a body it cannot read":        {http.MethodPost, pathTenants, "not-an-object"},
		"delete with a blank identifier":           {http.MethodDelete, pathTenants + "/t%20acme", nil},
		"transfer request with an invalid account": {http.MethodPost, pathTenants + "/t_acme/owner/requests", map[string]any{"account": "not an account"}},
		"status outside the closed set":            {http.MethodPost, pathTenants + "/t_acme/status", statusBody{Status: "pending"}},
		"status the closed set keeps for deletion": {
			http.MethodPost, pathTenants + "/t_acme/status", statusBody{Status: "deleted"},
		},
		"status with a blank identifier": {http.MethodPost, pathTenants + "/t%20acme/status", statusBody{Status: "active"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.catalog.found = true
			w := r.do(tc.method, tc.target, tc.body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", w.Code, w.Body.String())
			}
			if got := problemOf(t, w); got.Type != typePrefix+badRequestCode {
				t.Errorf("problem type = %q, want %q (body %s)", got.Type, typePrefix+badRequestCode, w.Body.String())
			}
			for _, call := range r.catalog.recorded() {
				if call.op != "Get" {
					t.Errorf("a shape-refused request reached the roster: %+v", call)
				}
			}
			if calls := r.provisioner.recorded(); len(calls) != 0 {
				t.Errorf("a shape-refused registration reached the provisioner: %+v", calls)
			}
			if len(r.audit.entries()) != 0 {
				t.Error("a shape-refused request wrote an audit row")
			}
		})
	}

	t.Run("create with a body that is not JSON", func(t *testing.T) {
		r := newRig(t)
		w := r.doRaw(http.MethodPost, pathTenants, "{not json")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body %s)", w.Code, w.Body.String())
		}
		if len(r.catalog.recorded()) != 0 || len(r.audit.entries()) != 0 {
			t.Error("a request whose body could not be read reached the roster or the audit")
		}
	})
}

// The view carries the named fields per state, spelled the way tenant.Status and
// tenant.DisabledBy spell them, disabled_by only when disabled.
func TestTheViewCarriesTheNamedFieldsPerState(t *testing.T) {
	createdAt := time.Date(2026, 7, 8, 9, 10, 11, 0, time.UTC)
	deletedAt := time.Date(2026, 7, 9, 9, 10, 11, 0, time.UTC)
	cases := map[string]struct {
		row        tenant.Tenant
		wantStatus string
		wantKeys   []string
		disabledBy string
	}{
		"active": {
			row: tenant.Tenant{
				ID: "t_acme", Name: "acme", Status: tenant.StatusActive,
				OwnerAccount: "acct-owner", CreatedAt: createdAt,
			},
			wantStatus: "active",
			wantKeys: []string{
				"name", "kind", "system", "display_name", "description", "contact_email", "website",
				"owner_account", "owner_display_name", "owner_username", "status", "created_at",
			},
		},
		"disabled by an operator": {
			row: tenant.Tenant{
				ID: "t_acme", Name: "acme", Status: tenant.StatusDisabled,
				OwnerAccount: "acct-owner", DisabledBy: tenant.DisabledByOperator,
			},
			wantStatus: "disabled",
			wantKeys: []string{
				"name", "kind", "system", "display_name", "description", "contact_email", "website",
				"owner_account", "owner_display_name", "owner_username", "status", "created_at", "disabled_by",
			},
			disabledBy: "operator",
		},
		"disabled by an account": {
			row: tenant.Tenant{
				ID: "t_acme", Name: "acme", Status: tenant.StatusDisabled,
				OwnerAccount: "acct-owner", DisabledBy: tenant.DisabledByAccount,
			},
			wantStatus: "disabled",
			wantKeys: []string{
				"name", "kind", "system", "display_name", "description", "contact_email", "website",
				"owner_account", "owner_display_name", "owner_username", "status", "created_at", "disabled_by",
			},
			disabledBy: "account",
		},
		"deleted": {
			row: tenant.Tenant{
				ID: "t_acme", Name: "acme", Status: tenant.StatusDeleted,
				OwnerAccount: "acct-owner", DeletedAt: &deletedAt,
			},
			wantStatus: "deleted",
			wantKeys: []string{
				"name", "kind", "system", "display_name", "description", "contact_email", "website",
				"owner_account", "owner_display_name", "owner_username", "status", "created_at", "deleted_at",
			},
		},
		"a tenant with no owner": {
			row:        tenant.Tenant{ID: "t_system", Name: "system", Status: tenant.StatusActive},
			wantStatus: "active",
			wantKeys: []string{
				"name", "kind", "system", "display_name", "description", "contact_email", "website",
				"owner_account", "owner_display_name", "owner_username", "status", "created_at",
			},
		},
		"a status this build does not know": {
			row: tenant.Tenant{
				ID: "t_acme", Name: "acme", Status: tenant.Status(7),
				OwnerAccount: "acct-owner", DisabledBy: tenant.DisabledByOperator,
			},
			wantStatus: "disabled",
			wantKeys: []string{
				"name", "kind", "system", "display_name", "description", "contact_email", "website",
				"owner_account", "owner_display_name", "owner_username", "status", "created_at", "disabled_by",
			},
			disabledBy: "operator",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.catalog.list = []tenant.Tenant{tc.row}
			w := r.do(http.MethodGet, pathTenants, nil)
			var raw struct {
				Tenants []map[string]any `json:"tenants"`
			}
			decode(t, w, &raw)
			if len(raw.Tenants) != 1 {
				t.Fatalf("tenants = %+v, want one", raw.Tenants)
			}
			got := raw.Tenants[0]
			if len(got) != len(tc.wantKeys) {
				t.Errorf("the view carries %d fields (%v), want exactly %v", len(got), got, tc.wantKeys)
			}
			for _, want := range tc.wantKeys {
				if _, ok := got[want]; !ok {
					t.Errorf("the view is missing %q", want)
				}
			}
			if owner, _ := got["owner_account"].(string); owner != tc.row.OwnerAccount {
				t.Errorf("owner_account = %q, want %q", owner, tc.row.OwnerAccount)
			}
			if status, _ := got["status"].(string); status != tc.wantStatus {
				t.Errorf("status = %q, want %q", status, tc.wantStatus)
			}
			if kind, _ := got["kind"].(string); kind != "business" {
				t.Errorf("kind = %q, want business with no kind resolver assembled", kind)
			}
			if tc.disabledBy == "" {
				if _, ok := got["disabled_by"]; ok {
					t.Errorf("disabled_by is on a row whose state is %q: %v", tc.wantStatus, got)
				}
			} else if source, _ := got["disabled_by"].(string); source != tc.disabledBy {
				t.Errorf("disabled_by = %q, want %q", source, tc.disabledBy)
			}
		})
	}
}

// TestThePlatformDetailCarriesTheOwner holds the one place the platform surface names
// the organization's owner: the single-tenant detail.
func TestThePlatformDetailCarriesTheOwner(t *testing.T) {
	r := newRig(t)
	r.catalog.held = tenant.Tenant{
		ID: "t_acme", Name: "acme", Status: tenant.StatusActive, OwnerAccount: "acct-owner",
	}
	r.catalog.found = true

	w := r.do(http.MethodGet, pathTenants+"/t_acme", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
	}
	var got struct {
		Tenant map[string]any `json:"tenant"`
	}
	decode(t, w, &got)
	if owner, _ := got.Tenant["owner_account"].(string); owner != "acct-owner" {
		t.Errorf("owner_account = %q, want acct-owner", owner)
	}
}

var _ authn.Accounts = (*stubAccounts)(nil)

type stubAccounts struct {
	accounts        map[authn.AccountID]authn.Account
	identifiers     map[authn.AccountID][]authn.Identifier
	getErr          error
	identifiersErr  error
	got             []authn.AccountID
	identifiersMany [][]authn.AccountID
}

func (a *stubAccounts) Get(_ context.Context, id authn.AccountID) (authn.Account, error) {
	a.got = append(a.got, id)
	if a.getErr != nil {
		return authn.Account{}, a.getErr
	}
	account, ok := a.accounts[id]
	if !ok {
		return authn.Account{}, authn.ErrAccountNotFound
	}
	return account, nil
}

func (a *stubAccounts) IdentifiersMany(_ context.Context, ids []authn.AccountID) (map[authn.AccountID][]authn.Identifier, error) {
	a.identifiersMany = append(a.identifiersMany, append([]authn.AccountID(nil), ids...))
	if a.identifiersErr != nil {
		return nil, a.identifiersErr
	}
	out := make(map[authn.AccountID][]authn.Identifier, len(ids))
	for _, id := range ids {
		if held, ok := a.identifiers[id]; ok {
			out[id] = append([]authn.Identifier(nil), held...)
		}
	}
	return out, nil
}

func (*stubAccounts) Lookup(context.Context, authn.IdentifierKind, string) (authn.AccountID, error) {
	return "", errors.New("tenant.admin: the owner read does not look up an identifier")
}

func (*stubAccounts) ByExternal(context.Context, string, string) (authn.AccountID, error) {
	return "", errors.New("tenant.admin: the owner read does not look up an external identity")
}

func (*stubAccounts) Identifiers(context.Context, authn.AccountID) ([]authn.Identifier, error) {
	return nil, errors.New("tenant.admin: the owner read lists several identifiers at once")
}

func (*stubAccounts) Externals(context.Context, authn.AccountID) ([]authn.ExternalBinding, error) {
	return nil, errors.New("tenant.admin: the owner read does not list external identities")
}

func (*stubAccounts) List(context.Context, authn.AccountQuery) ([]authn.Account, string, error) {
	return nil, "", errors.New("tenant.admin: the owner read does not list accounts")
}

const (
	ownerAlexAccount = "owner-alex"
	ownerAlexName    = "Alex Morgan"
	ownerAlexUser    = "alex.morgan"
	ownerSamAccount  = "owner-sam"
	ownerSamName     = "Sam Chen"
	ownerSamUser     = "sam.chen"
	ownerUnknown     = "owner-ghost"
)

func ownerAccounts() *stubAccounts {
	return &stubAccounts{
		accounts: map[authn.AccountID]authn.Account{
			ownerAlexAccount: {ID: ownerAlexAccount, DisplayName: ownerAlexName},
			ownerSamAccount:  {ID: ownerSamAccount, DisplayName: ownerSamName},
		},
		identifiers: map[authn.AccountID][]authn.Identifier{
			ownerAlexAccount: {
				{Kind: authn.IdentifierEmail, Value: "alex@acme.test"},
				{Kind: authn.IdentifierUsername, Value: ownerAlexUser},
			},
			ownerSamAccount: {
				{Kind: authn.IdentifierUsername, Value: ownerSamUser},
			},
		},
	}
}

// TestTheViewMarksTheSystemTenant holds that the platform marker follows the roster
// identifier, never the name, on the list and on the single read.
func TestTheViewMarksTheSystemTenant(t *testing.T) {
	t.Run("list", func(t *testing.T) {
		r := newRig(t)
		r.p.kind = stubKind{"personal-acc-1": tenant.KindPersonal}
		r.catalog.list = []tenant.Tenant{
			{ID: tenant.ID(authz.PlatformDomain), Name: string(authz.PlatformDomain), Status: tenant.StatusActive},
			{ID: "t_acme", Name: "acme", Status: tenant.StatusActive},
			{ID: "personal-acc-1", Name: "alice", Status: tenant.StatusActive},
			{ID: "t_other", Name: "other", Status: tenant.StatusActive},
		}

		w := r.do(http.MethodGet, pathTenants, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
		}
		var got struct {
			Tenants []tenantView `json:"tenants"`
		}
		decode(t, w, &got)
		want := []bool{true, false, false, false}
		if len(got.Tenants) != len(want) {
			t.Fatalf("tenants = %+v, want %d", got.Tenants, len(want))
		}
		for i, view := range got.Tenants {
			if view.System != want[i] {
				t.Errorf("%s system = %v, want %v", view.Name, view.System, want[i])
			}
		}
	})

	for name, tc := range map[string]struct {
		row        tenant.Tenant
		kind       tenant.Kind
		wantSystem bool
	}{
		"the platform tenant": {
			row: tenant.Tenant{
				ID: tenant.ID(authz.PlatformDomain), Name: string(authz.PlatformDomain),
				Status: tenant.StatusActive,
			},
			kind:       tenant.KindBusiness,
			wantSystem: true,
		},
		"a business tenant": {
			row:        tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive},
			kind:       tenant.KindBusiness,
			wantSystem: false,
		},
		"a personal tenant": {
			row:        tenant.Tenant{ID: "personal-acc-1", Name: "alice", Status: tenant.StatusActive},
			kind:       tenant.KindPersonal,
			wantSystem: false,
		},
		"a tenant named like the platform domain": {
			row:        tenant.Tenant{ID: "t_other", Name: string(authz.PlatformDomain), Status: tenant.StatusActive},
			kind:       tenant.KindBusiness,
			wantSystem: false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.p.kind = stubKind{tc.row.ID: tc.kind}
			r.catalog.held = tc.row
			r.catalog.found = true

			w := r.do(http.MethodGet, pathTenants+"/"+string(tc.row.ID), nil)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
			}
			var got struct {
				Tenant tenantView `json:"tenant"`
			}
			decode(t, w, &got)
			if got.Tenant.System != tc.wantSystem {
				t.Errorf("system = %v, want %v", got.Tenant.System, tc.wantSystem)
			}
		})
	}
}

// TestTheViewCarriesTheDeletionTimeOnlyOnATombstone holds that a tombstone carries
// the roster's deletion time in UTC and a live tenant carries no deleted_at key.
func TestTheViewCarriesTheDeletionTimeOnlyOnATombstone(t *testing.T) {
	deletedAt := time.Date(2026, 7, 8, 11, 10, 11, 0, time.FixedZone("UTC+2", 2*60*60))
	tombstone := tenant.Tenant{
		ID: "t_old", Name: "old", Status: tenant.StatusDeleted, DeletedAt: &deletedAt,
	}
	live := tenant.Tenant{
		ID: "t_live", Name: "live", Status: tenant.StatusActive, DeletedAt: &deletedAt,
	}
	const want = "2026-07-08T09:10:11Z"

	t.Run("list", func(t *testing.T) {
		r := newRig(t)
		r.catalog.list = []tenant.Tenant{tombstone, live}

		w := r.do(http.MethodGet, pathTenants, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
		}
		var raw struct {
			Tenants []map[string]any `json:"tenants"`
		}
		decode(t, w, &raw)
		if len(raw.Tenants) != 2 {
			t.Fatalf("tenants = %+v, want two", raw.Tenants)
		}
		if got, _ := raw.Tenants[0]["deleted_at"].(string); got != want {
			t.Errorf("the tombstone's deleted_at = %q, want %q", got, want)
		}
		if _, ok := raw.Tenants[1]["deleted_at"]; ok {
			t.Errorf("a live tenant carries deleted_at: %v", raw.Tenants[1])
		}
	})

	t.Run("single read", func(t *testing.T) {
		r := newRig(t)
		r.catalog.held = tombstone
		r.catalog.found = true

		w := r.do(http.MethodGet, pathTenants+"/t_old", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
		}
		var raw struct {
			Tenant map[string]any `json:"tenant"`
		}
		decode(t, w, &raw)
		if got, _ := raw.Tenant["deleted_at"].(string); got != want {
			t.Errorf("deleted_at = %q, want %q", got, want)
		}
	})
}

// TestTheListViewResolvesTheOwnerNames holds that the list resolves every owner's
// display name and username from one batched identifier read and one read per
// distinct owner, and leaves unresolvable owners' names empty.
func TestTheListViewResolvesTheOwnerNames(t *testing.T) {
	r := newRig(t)
	accounts := ownerAccounts()
	r.p.accounts = accounts
	r.catalog.list = []tenant.Tenant{
		{ID: "t_acme", Name: "acme", Status: tenant.StatusActive, OwnerAccount: ownerAlexAccount},
		{ID: "t_acme_two", Name: "acme-two", Status: tenant.StatusActive, OwnerAccount: ownerAlexAccount},
		{ID: "t_globex", Name: "globex", Status: tenant.StatusActive, OwnerAccount: ownerSamAccount},
		{ID: "t_system", Name: "system", Status: tenant.StatusActive},
		{ID: "t_static", Name: "static", Status: tenant.StatusActive, OwnerAccount: authn.StaticPrefix + "ops"},
		{ID: "t_ghost", Name: "ghost", Status: tenant.StatusActive, OwnerAccount: ownerUnknown},
		{ID: "t_bad", Name: "bad", Status: tenant.StatusActive, OwnerAccount: "not an account"},
	}

	w := r.do(http.MethodGet, pathTenants, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
	}
	var got struct {
		Tenants []tenantView `json:"tenants"`
	}
	decode(t, w, &got)
	want := map[string][2]string{
		"acme":     {ownerAlexName, ownerAlexUser},
		"acme-two": {ownerAlexName, ownerAlexUser},
		"globex":   {ownerSamName, ownerSamUser},
		"system":   {"", ""},
		"static":   {"", ""},
		"ghost":    {"", ""},
		"bad":      {"", ""},
	}
	for _, view := range got.Tenants {
		wantNames := want[view.Name]
		if view.OwnerDisplayName != wantNames[0] || view.OwnerUsername != wantNames[1] {
			t.Errorf("%s owner names = (%q, %q), want (%q, %q)",
				view.Name, view.OwnerDisplayName, view.OwnerUsername, wantNames[0], wantNames[1])
		}
		if view.OwnerAccount != "" &&
			(view.OwnerDisplayName == view.OwnerAccount || view.OwnerUsername == view.OwnerAccount) {
			t.Errorf("%s leaked its owner account as a name: %+v", view.Name, view)
		}
	}
	if len(accounts.identifiersMany) != 1 {
		t.Fatalf("IdentifiersMany was called %d time(s), want once", len(accounts.identifiersMany))
	}
	if ids := accounts.identifiersMany[0]; len(ids) != 3 {
		t.Errorf("IdentifiersMany asked for %v, want the three distinct parseable owners", ids)
	}
	if len(accounts.got) != 3 {
		t.Errorf("Get was called for %v, want the three distinct parseable owners", accounts.got)
	}
}

// TestTheSingleReadRegistrationAndProfileWriteResolveTheOwnerNames holds that
// the single read, the registration answer and the profile write answer carry
// the owner's names, and an owner that cannot be resolved leaves them empty.
func TestTheSingleReadRegistrationAndProfileWriteResolveTheOwnerNames(t *testing.T) {
	t.Run("single read", func(t *testing.T) {
		r := newRig(t)
		r.p.accounts = ownerAccounts()
		r.catalog.held = tenant.Tenant{
			ID: "t_acme", Name: "acme", Status: tenant.StatusActive, OwnerAccount: ownerAlexAccount,
		}
		r.catalog.found = true

		w := r.do(http.MethodGet, pathTenants+"/t_acme", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
		}
		var got struct {
			Tenant tenantView `json:"tenant"`
		}
		decode(t, w, &got)
		if got.Tenant.OwnerDisplayName != ownerAlexName || got.Tenant.OwnerUsername != ownerAlexUser {
			t.Errorf("owner names = (%q, %q), want (%q, %q)", got.Tenant.OwnerDisplayName,
				got.Tenant.OwnerUsername, ownerAlexName, ownerAlexUser)
		}
	})

	t.Run("single read of a tenant with no owner", func(t *testing.T) {
		r := newRig(t)
		accounts := ownerAccounts()
		r.p.accounts = accounts
		r.catalog.held = tenant.Tenant{ID: "t_system", Name: "system", Status: tenant.StatusActive}
		r.catalog.found = true

		w := r.do(http.MethodGet, pathTenants+"/t_system", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
		}
		var got struct {
			Tenant tenantView `json:"tenant"`
		}
		decode(t, w, &got)
		if got.Tenant.OwnerDisplayName != "" || got.Tenant.OwnerUsername != "" {
			t.Errorf("owner names = (%q, %q), want both empty", got.Tenant.OwnerDisplayName, got.Tenant.OwnerUsername)
		}
		if len(accounts.identifiersMany) != 0 || len(accounts.got) != 0 {
			t.Errorf("accounts were read for a tenant with no owner: %v %v", accounts.identifiersMany, accounts.got)
		}
	})

	t.Run("registration", func(t *testing.T) {
		r := newRig(t)
		accounts := ownerAccounts()
		accounts.accounts[authntest.DefaultAccount] = authn.Account{
			ID: authntest.DefaultAccount, DisplayName: "Demo Operator",
		}
		accounts.identifiers[authntest.DefaultAccount] = []authn.Identifier{
			{Kind: authn.IdentifierUsername, Value: "operator"},
		}
		r.p.accounts = accounts

		w := r.do(http.MethodPost, pathTenants, createBody{Name: "acme"})
		if w.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body %s)", w.Code, w.Body.String())
		}
		var got struct {
			Tenant tenantView `json:"tenant"`
		}
		decode(t, w, &got)
		if got.Tenant.OwnerDisplayName != "Demo Operator" || got.Tenant.OwnerUsername != "operator" {
			t.Errorf("owner names = (%q, %q), want (Demo Operator, operator)",
				got.Tenant.OwnerDisplayName, got.Tenant.OwnerUsername)
		}
	})

	t.Run("profile write", func(t *testing.T) {
		r := newRig(t)
		r.p.accounts = ownerAccounts()
		r.catalog.held = tenant.Tenant{
			ID: "t_acme", Name: "acme", Status: tenant.StatusActive, OwnerAccount: ownerSamAccount,
		}
		r.catalog.found = true

		w := r.do(http.MethodPatch, pathTenants+"/t_acme/profile", fullProfile())
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
		}
		var got struct {
			Tenant tenantView `json:"tenant"`
		}
		decode(t, w, &got)
		if got.Tenant.OwnerDisplayName != ownerSamName || got.Tenant.OwnerUsername != ownerSamUser {
			t.Errorf("owner names = (%q, %q), want (%q, %q)", got.Tenant.OwnerDisplayName,
				got.Tenant.OwnerUsername, ownerSamName, ownerSamUser)
		}
	})

	t.Run("an unknown owner leaves the names empty", func(t *testing.T) {
		r := newRig(t)
		r.p.accounts = &stubAccounts{}
		r.catalog.held = tenant.Tenant{
			ID: "t_acme", Name: "acme", Status: tenant.StatusActive, OwnerAccount: ownerUnknown,
		}
		r.catalog.found = true

		w := r.do(http.MethodGet, pathTenants+"/t_acme", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body.String())
		}
		var got struct {
			Tenant tenantView `json:"tenant"`
		}
		decode(t, w, &got)
		if got.Tenant.OwnerDisplayName != "" || got.Tenant.OwnerUsername != "" {
			t.Errorf("owner names = (%q, %q), want both empty", got.Tenant.OwnerDisplayName, got.Tenant.OwnerUsername)
		}
	})
}

// TestAnOwnerAccountReadFailureIs503OnTheList holds that a failed account read on
// the list answers 503 and logs the cause.
func TestAnOwnerAccountReadFailureIs503OnTheList(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(*stubAccounts)
		cause string
	}{
		"the identifiers read": {
			setup: func(a *stubAccounts) { a.identifiersErr = errors.New("identifier store down") },
			cause: "identifier store down",
		},
		"the account read": {
			setup: func(a *stubAccounts) { a.getErr = errors.New("account store down") },
			cause: "account store down",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			accounts := ownerAccounts()
			tc.setup(accounts)
			r.p.accounts = accounts
			r.catalog.list = []tenant.Tenant{
				{ID: "t_acme", Name: "acme", Status: tenant.StatusActive, OwnerAccount: ownerAlexAccount},
			}

			w := r.do(http.MethodGet, pathTenants, nil)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503 (body %s)", w.Code, w.Body.String())
			}
			if !strings.Contains(r.logs.String(), tc.cause) {
				t.Errorf("the cause %q did not reach the log: %s", tc.cause, r.logs.String())
			}
		})
	}
}

// TestAnOwnerNameReadFailureLeavesTheWriteViewsEmpty holds that a registration
// or profile write whose owner-name read fails still answers its success with
// both names empty and logs the cause.
func TestAnOwnerNameReadFailureLeavesTheWriteViewsEmpty(t *testing.T) {
	for name, tc := range map[string]struct {
		method string
		target string
		body   any
		status int
	}{
		"registration": {http.MethodPost, pathTenants, createBody{Name: "acme"}, http.StatusCreated},
		"profile write": {
			http.MethodPatch, pathTenants + "/t_acme/profile", fullProfile(), http.StatusOK,
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			accounts := ownerAccounts()
			accounts.getErr = errors.New("account store down")
			if tc.method == http.MethodPost {
				accounts.accounts[authntest.DefaultAccount] = authn.Account{
					ID: authntest.DefaultAccount, DisplayName: "Demo Operator",
				}
			} else {
				r.catalog.held = tenant.Tenant{
					ID: "t_acme", Name: "acme", Status: tenant.StatusActive, OwnerAccount: ownerAlexAccount,
				}
				r.catalog.found = true
			}
			r.p.accounts = accounts

			w := r.do(tc.method, tc.target, tc.body)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d (body %s)", w.Code, tc.status, w.Body.String())
			}
			var got struct {
				Tenant tenantView `json:"tenant"`
			}
			decode(t, w, &got)
			if got.Tenant.OwnerDisplayName != "" || got.Tenant.OwnerUsername != "" {
				t.Errorf("owner names = (%q, %q), want both empty after a failed account read",
					got.Tenant.OwnerDisplayName, got.Tenant.OwnerUsername)
			}
			if !strings.Contains(r.logs.String(), "account store down") {
				t.Errorf("the cause did not reach the log: %s", r.logs.String())
			}
		})
	}
}
