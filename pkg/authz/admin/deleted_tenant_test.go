package admin_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/authztest"
	"github.com/vislake/speed/pkg/tenant"
)

type deletedRoster struct{ tenant.Catalog }

func (deletedRoster) Get(context.Context, tenant.ID) (tenant.Tenant, bool, error) {
	return tenant.Tenant{Status: tenant.StatusDeleted}, true, nil
}

// TestAPolicyWriteOnADeletedTenantIsRefused checks that a policy write on a deleted tenant is refused.
func TestAPolicyWriteOnADeletedTenantIsRefused(t *testing.T) {
	writes := []struct{ name, method, path, body string }{
		{"a role write", http.MethodPut, "/api/v1/system/tenants/acme/roles/editor", "{}"},
		{"a role delete", http.MethodDelete, "/api/v1/system/tenants/acme/roles/editor", ""},
		{
			"a grant write", http.MethodPut,
			"/api/v1/system/tenants/acme/roles/editor/grants/" + string(authz.PermissionRoleRead), "",
		},
		{
			"a grant delete", http.MethodDelete,
			"/api/v1/system/tenants/acme/roles/editor/grants/" + string(authz.PermissionRoleRead), "",
		},
		{"a binding write", http.MethodPut, "/api/v1/system/tenants/acme/bindings/acct-1/editor", ""},
		{"a binding delete", http.MethodDelete, "/api/v1/system/tenants/acme/bindings/acct-1/editor", ""},
	}
	for _, w := range writes {
		t.Run(w.name, func(t *testing.T) {
			enforcer := authztest.NewEnforcer()
			enforcer.Answer(func(authz.Query) bool { return true })
			manager := &managerStub{}
			audit := &auditStub{}
			assembly{enforcer: enforcer, manager: manager, audit: audit, roster: deletedRoster{}}.serve(t,
				func(l *live) {
					got := l.send(publicEndpoint, w.method, w.path, w.body, asAlice)
					if got.status != http.StatusConflict {
						t.Fatalf("%s on a deleted tenant answered %d, want 409; the body was %q",
							w.name, got.status, got.body)
					}
					if doc := decodeProblem(t, got.body); doc.Type != "urn:speed:authz:conflict" {
						t.Errorf("%s answered type %q, want urn:speed:authz:conflict", w.name, doc.Type)
					}
					if calls := manager.recorded(); len(calls) != 0 {
						t.Fatalf("%s reached the manager %+v, want no call", w.name, calls)
					}
					if rows := audit.entries(); len(rows) != 0 {
						t.Fatalf("%s landed audit rows %+v, want none", w.name, rows)
					}
				})
		})
	}
}
