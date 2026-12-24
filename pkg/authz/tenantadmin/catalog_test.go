package tenantadmin

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/authz/internal/translation"
	"github.com/vislake/speed/pkg/authz/policy"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/i18n"
	"github.com/vislake/speed/pkg/internal/dbtest"
)

// TestTheCatalogRouteListsOnlyTheGovernedSet checks that the catalog route lists only the governed set.
func TestTheCatalogRouteListsOnlyTheGovernedSet(t *testing.T) {
	governed := []authz.Permission{authz.PermissionTenantRoleRead, authz.PermissionTenantRoleManage}
	declared := append(append([]authz.Permission(nil), governed...), authz.PermissionAccountRead)
	r := newRig(t, declared...)
	w := r.serve(readRoute(r.p, permissionListOperation.Handle(r.p.handlePermissionList)), http.MethodGet,
		"/api/v1/tenants/t1/permissions", params("tenant", "t1"), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("the catalog route answered %d, want 200", w.Code)
	}
	var got struct {
		Permissions []map[string]json.RawMessage `json:"permissions"`
	}
	decodeInto(t, w.Body.String(), &got)
	if len(got.Permissions) != len(governed) {
		t.Fatalf("the answer lists %d permissions, want the %d governed", len(got.Permissions), len(governed))
	}
	for i, want := range governed {
		var named string
		decodeInto(t, string(got.Permissions[i]["permission"]), &named)
		if named != string(want) {
			t.Errorf("view %d names %q, want %q", i, named, want)
		}
		if _, ok := got.Permissions[i]["description"]; !ok {
			t.Errorf("view %d carries no description field", i)
		}
		if len(got.Permissions[i]) != 5 {
			t.Errorf("view %d carries %d fields, want the five the route declares", i, len(got.Permissions[i]))
		}
	}
	for _, view := range got.Permissions {
		var named string
		decodeInto(t, string(view["permission"]), &named)
		if named == string(authz.PermissionAccountRead) {
			t.Fatalf("the answer carries the ungoverned permission %q", named)
		}
	}
}

func realPolicyCatalog(t *testing.T) authz.Catalog {
	t.Helper()
	database := dbtest.SQLite(t, filepath.Join(t.TempDir(), "authz.db"), nil)
	policyModule := policy.Module()
	reader := authntest.ConfigReaderAll(t, `{}`, policyModule)
	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	reg.Register(policyModule)
	reg.Register(core.Module{
		Name:     "stand-in.database",
		Provides: []core.Provision{{Token: (*db.Database)(nil)}},
		New:      func(context.Context, *core.Registry) (any, error) { return database, nil },
	})
	var catalog authz.Catalog
	err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageNew,
		Participants: []string{policy.ModuleName, "stand-in.database"},
		Action: func(_ context.Context, reg *core.Registry) error {
			var err error
			catalog, err = core.Resolve[authz.Catalog](reg)
			return err
		},
	})
	if err != nil {
		t.Fatalf("driving the policy module: %v", err)
	}
	return catalog
}

// TestTheCatalogListsAndGrantsServiceAccountManagement checks that the catalog lists and grants service account management.
func TestTheCatalogListsAndGrantsServiceAccountManagement(t *testing.T) {
	catalog := realPolicyCatalog(t)
	perms := catalog.Declared()
	perm := authz.PermissionTenantClientManage
	r := newRig(t, perms...)
	r.p.catalog = catalog
	r.manager.catalog = catalog

	w := r.serve(readRoute(r.p, permissionListOperation.Handle(r.p.handlePermissionList)), http.MethodGet,
		"/api/v1/tenants/t1/permissions", params("tenant", "t1"), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("the catalog route answered %d, want 200", w.Code)
	}
	listed := false
	for _, view := range permissionViews(t, w.Body.String()) {
		if viewString(t, view, "permission") == string(perm) {
			listed = true
		}
	}
	if !listed {
		t.Fatalf("the catalog route did not list %q", perm)
	}

	w = r.serve(writeRoute(r.p, grantPutOperation.Handle(r.p.handleGrantPut)), http.MethodPut,
		"/api/v1/tenants/t1/roles/editor/grants/"+string(perm),
		params("tenant", "t1", "role", "editor", "permission", string(perm)), nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("granting %q to a non-builtin role answered %d, want 204; body = %q", perm, w.Code, w.Body.String())
	}
	object, action, ok := translation.Lookup(perm)
	if !ok {
		t.Fatalf("%q has no translation row", perm)
	}
	calls := writes(r.manager.recorded())
	if len(calls) != 1 || calls[0].op != "PutGrant" || calls[0].grant.Tenant != "t1" ||
		calls[0].grant.Role != "editor" || calls[0].grant.Resource != object || calls[0].grant.Action != action {
		t.Fatalf("the manager calls = %+v, want one PutGrant(t1, editor, %q, %q)", calls, object, action)
	}
}

func permissionViews(t *testing.T, body string) []map[string]json.RawMessage {
	t.Helper()
	var got struct {
		Permissions []map[string]json.RawMessage `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("the answer %q is not a permissions object: %v", body, err)
	}
	return got.Permissions
}

// TestTheCatalogRouteRendersTheDescriptionInTheRequestLocale checks that the catalog route renders the description in the request locale.
func TestTheCatalogRouteRendersTheDescriptionInTheRequestLocale(t *testing.T) {
	const (
		readKey   = "authz.permission.authz-tenant-role-read"
		manageKey = "authz.permission.authz-tenant-role-manage"
	)
	en := i18n.Locale("en-US")
	zh := i18n.Locale("zh-CN")
	messages := stubLocalizer{
		defaultLocale: en,
		index: map[i18n.Locale]map[i18n.Key]string{
			en: {readKey: "Read reasons", manageKey: "Manage reasons"},
			zh: {readKey: "读取角色", manageKey: "管理角色"},
		},
	}
	want := map[i18n.Locale][]string{
		en: {"Read reasons", "Manage reasons"},
		zh: {"读取角色", "管理角色"},
	}
	for locale, texts := range want {
		t.Run(string(locale), func(t *testing.T) {
			r := newRig(t, authz.PermissionTenantRoleRead, authz.PermissionTenantRoleManage)
			r.catalog.describe(authz.PermissionTenantRoleRead, readKey)
			r.catalog.describe(authz.PermissionTenantRoleManage, manageKey)
			r.localizeWith(messages, locale)
			w := r.serve(readRoute(r.p, permissionListOperation.Handle(r.p.handlePermissionList)), http.MethodGet,
				"/api/v1/tenants/t1/permissions", params("tenant", "t1"), nil)
			if w.Code != http.StatusOK {
				t.Fatalf("the catalog route answered %d, want 200", w.Code)
			}
			views := permissionViews(t, w.Body.String())
			if len(views) != len(texts) {
				t.Fatalf("the answer lists %d views, want %d", len(views), len(texts))
			}
			for i, text := range texts {
				if got := viewString(t, views[i], "description"); got != text {
					t.Errorf("view %d's description = %q in %s, want %q", i, got, locale, text)
				}
			}
		})
	}
}

// TestTheCatalogRouteAnswersNoDescriptionWhenThereIsNothingToRender checks that the catalog route answers no description when there is nothing to render.
func TestTheCatalogRouteAnswersNoDescriptionWhenThereIsNothingToRender(t *testing.T) {
	t.Run("no localizer assembled", func(t *testing.T) {
		r := newRig(t, authz.PermissionTenantRoleRead)
		r.catalog.describe(authz.PermissionTenantRoleRead, "authz.permission.authz-tenant-role-read")
		w := r.serve(readRoute(r.p, permissionListOperation.Handle(r.p.handlePermissionList)), http.MethodGet,
			"/api/v1/tenants/t1/permissions", params("tenant", "t1"), nil)
		views := permissionViews(t, w.Body.String())
		if len(views) != 1 || viewString(t, views[0], "description") != "" {
			t.Fatalf("the answer = %+v, want one view whose description is the empty string", views)
		}
	})
	t.Run("the declared permission carries no description key", func(t *testing.T) {
		r := newRig(t, authz.PermissionTenantRoleRead)
		r.localizeWith(stubLocalizer{defaultLocale: "en-US"}, "en-US")
		w := r.serve(readRoute(r.p, permissionListOperation.Handle(r.p.handlePermissionList)), http.MethodGet,
			"/api/v1/tenants/t1/permissions", params("tenant", "t1"), nil)
		views := permissionViews(t, w.Body.String())
		if len(views) != 1 || viewString(t, views[0], "description") != "" {
			t.Fatalf("the answer = %+v, want one view whose description is the empty string", views)
		}
	})
}

// TestTheCatalogRouteWritesBackAKeyNoCatalogCarries checks that the catalog route writes back a key no catalog carries.
func TestTheCatalogRouteWritesBackAKeyNoCatalogCarries(t *testing.T) {
	const key = "tenant.permission.untranslated"
	r := newRig(t, authz.PermissionTenantRoleRead)
	r.catalog.describe(authz.PermissionTenantRoleRead, key)
	r.localizeWith(stubLocalizer{defaultLocale: "en-US"}, "en-US")
	w := r.serve(readRoute(r.p, permissionListOperation.Handle(r.p.handlePermissionList)), http.MethodGet,
		"/api/v1/tenants/t1/permissions", params("tenant", "t1"), nil)
	views := permissionViews(t, w.Body.String())
	if len(views) != 1 || viewString(t, views[0], "description") != key {
		t.Fatalf("the description = %+v, want the key itself %q", views, key)
	}
}

// TestTheCatalogRouteRequiresTenantRoleRead checks that the catalog route requires tenant role read.
func TestTheCatalogRouteRequiresTenantRoleRead(t *testing.T) {
	r := newRig(t, authz.PermissionTenantRoleRead)
	w := r.serve(readRoute(r.p, permissionListOperation.Handle(r.p.handlePermissionList)), http.MethodGet,
		"/api/v1/tenants/t1/permissions", params("tenant", "t1"), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("an allowed read answered %d, want 200", w.Code)
	}
	if got := r.guard.askedFor(); len(got) != 1 || got[0] != authz.PermissionTenantRoleRead {
		t.Fatalf("the route asked for %v, want [authz.tenant.role.read]", got)
	}
	if got := r.manager.recorded(); len(got) != 0 {
		t.Errorf("the manager was called %v on a catalog read", got)
	}
	if got := r.audit.entries(); len(got) != 0 {
		t.Errorf("the catalog read wrote %d audit rows, want none", len(got))
	}
}

// TestTheViewsExposeNoOpaqueID checks that the views expose no opaque ID.
func TestTheViewsExposeNoOpaqueID(t *testing.T) {
	cases := map[string]struct {
		view any
		want []string
	}{
		"permission":   {AuthzTenantAdminPermissionView{}, []string{"dangerous", "description", "grantable", "group", "permission"}},
		"role":         {AuthzTenantAdminRoleView{}, []string{"builtin", "can_manage", "created_at", "description", "member_count", "permission_count", "role", "tenant"}},
		"role binding": {AuthzTenantAdminRoleBindingView{}, []string{"account", "active", "display_name", "granted_at", "kind", "username"}},
		"grant":        {AuthzTenantAdminGrantView{}, []string{"action", "created_at", "permission", "resource", "role", "tenant"}},
		"binding":      {AuthzTenantAdminBindingView{}, []string{"account", "granted_at", "role", "tenant"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(tc.view)
			if err != nil {
				t.Fatalf("marshalling the %s view: %v", name, err)
			}
			got := keysOf(object(t, string(raw)))
			if len(got) != len(tc.want) {
				t.Fatalf("the %s view's fields = %v, want %v", name, got, tc.want)
			}
			for _, want := range tc.want {
				found := false
				for _, key := range got {
					if key == want {
						found = true
					}
					if key == "id" || key == "_id" {
						t.Errorf("the %s view exposes the opaque identifier %q", name, key)
					}
				}
				if !found {
					t.Errorf("the %s view's fields = %v, want %q", name, got, want)
				}
			}
		})
	}
}
