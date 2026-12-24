package serviceaccount

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/authn/internal/mount"
)

const (
	platformBase = "/api/v1/system/auth/service-accounts"
	tenantABase  = "/api/v1/tenants/" + tenantA + "/service-accounts"
)

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decoding %q: %v", rec.Body.String(), err)
	}
	return out
}

func platformPath(id string) string { return platformBase + "/" + id }
func tenantPath(tenant, id string) string {
	return "/api/v1/tenants/" + tenant + "/service-accounts/" + id
}

type routeCase struct {
	name   string
	method string
	// path returns the route path for a group: when platform is true the id is
	// the account; otherwise the path is under tenant.
	path   func(platform bool, tenant, id, secret string) string
	body   map[string]any
	secret bool
}

var routeCases = []routeCase{
	{"list", http.MethodGet, func(platform bool, tenant, _, _ string) string {
		if platform {
			return platformBase
		}
		return "/api/v1/tenants/" + tenant + "/service-accounts"
	}, nil, false},
	{"create", http.MethodPost, func(platform bool, tenant, _, _ string) string {
		if platform {
			return platformBase
		}
		return "/api/v1/tenants/" + tenant + "/service-accounts"
	}, map[string]any{"display_name": "New"}, false},
	{"get", http.MethodGet, func(platform bool, tenant, id, _ string) string {
		if platform {
			return platformPath(id)
		}
		return tenantPath(tenant, id)
	}, nil, false},
	{"patch", http.MethodPatch, func(platform bool, tenant, id, _ string) string {
		if platform {
			return platformPath(id)
		}
		return tenantPath(tenant, id)
	}, map[string]any{"display_name": "Renamed"}, false},
	{"delete", http.MethodDelete, func(platform bool, tenant, id, _ string) string {
		if platform {
			return platformPath(id)
		}
		return tenantPath(tenant, id)
	}, nil, false},
	{"status", http.MethodPost, func(platform bool, tenant, id, _ string) string {
		if platform {
			return platformPath(id) + "/status"
		}
		return tenantPath(tenant, id) + "/status"
	}, map[string]any{"status": "disabled"}, false},
	{"secrets list", http.MethodGet, func(platform bool, tenant, id, _ string) string {
		if platform {
			return platformPath(id) + "/secrets"
		}
		return tenantPath(tenant, id) + "/secrets"
	}, nil, false},
	{"secrets create", http.MethodPost, func(platform bool, tenant, id, _ string) string {
		if platform {
			return platformPath(id) + "/secrets"
		}
		return tenantPath(tenant, id) + "/secrets"
	}, map[string]any{"label": "key"}, false},
	{"secrets revoke", http.MethodDelete, func(platform bool, tenant, id, secret string) string {
		if platform {
			return platformPath(id) + "/secrets/" + secret
		}
		return tenantPath(tenant, id) + "/secrets/" + secret
	}, nil, true},
}

// TestManagementRoutesCreateReadRenameAndStatusBothGroups checks create, read, rename and status through both route groups.
func TestManagementRoutesCreateReadRenameAndStatusBothGroups(t *testing.T) {
	for _, tc := range []struct {
		name     string
		platform bool
		base     string
		tenant   string
		existing authn.AccountID
		viewName string
	}{
		{"platform", true, platformBase, authn.SystemTenant, "svc-sys", "Platform"},
		{"tenant", false, tenantABase, tenantA, "svc-a", "Acme"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRouteRig(t)
			rec := r.do(http.MethodPost, tc.base, map[string]any{"display_name": "  Robot  "}, r.fresh()...)
			if rec.Code != http.StatusCreated {
				t.Fatalf("create status = %d, want 201: %s", rec.Code, rec.Body.String())
			}
			created := decodeBody[AuthnServiceAccount](t, rec)
			if created.ID == "" || created.DisplayName != "Robot" || created.Status != "active" ||
				created.Tenant != tc.viewName || created.CreatedAt.IsZero() {
				t.Errorf("created view = %+v, want Robot active in %s", created, tc.viewName)
			}
			entries := r.audit.list()
			if len(entries) != 1 {
				t.Fatalf("create wrote %d audit rows, want 1", len(entries))
			}
			e := entries[0]
			if e.Action != actionAccountCreate || e.Outcome != outcomeSuccess ||
				e.Object != audit.AccountObject(created.ID) || e.Detail[detailActionID] == "" {
				t.Errorf("create audit row = %+v, want account.create for %s", e, created.ID)
			}
			if tc.platform && e.Detail[detailTenant] != authn.SystemTenant {
				t.Errorf("platform create audit tenant = %q, want system", e.Detail[detailTenant])
			}
			if len(r.admin.creates) != 1 || r.admin.creates[0].ID != authn.AccountID(created.ID) {
				t.Errorf("AccountAdmin.Create inputs = %+v, want the pre-generated id %s", r.admin.creates, created.ID)
			}

			rec = r.do(http.MethodGet, platformPathFor(tc.platform, tc.tenant, created.ID), nil, r.fresh()...)
			if rec.Code != http.StatusOK {
				t.Fatalf("get status = %d: %s", rec.Code, rec.Body.String())
			}
			got := decodeBody[AuthnServiceAccount](t, rec)
			if got.ID != created.ID || got.DisplayName != "Robot" {
				t.Errorf("get view = %+v", got)
			}

			r.decider.reset()
			rec = r.do(http.MethodGet, listPathFor(tc.platform, tc.tenant), nil, r.fresh()...)
			if rec.Code != http.StatusOK {
				t.Fatalf("list status = %d: %s", rec.Code, rec.Body.String())
			}
			page := decodeBody[AuthnServiceAccountPage](t, rec)
			if len(page.Entries) < 2 || page.NextCursor != "" {
				t.Errorf("list page = %+v, want at least the existing and created accounts", page)
			}
			decisions := r.decider.decisions
			if len(decisions) != 1 || decisions[0].Action != expectedReadAction(tc.platform) ||
				decisions[0].Tenant != tc.tenant {
				t.Errorf("list decisions = %+v, want one read action in %q", decisions, tc.tenant)
			}

			rec = r.do(http.MethodPatch, platformPathFor(tc.platform, tc.tenant, created.ID),
				map[string]any{"display_name": "  Renamed  "}, r.fresh()...)
			if rec.Code != http.StatusOK {
				t.Fatalf("patch status = %d: %s", rec.Code, rec.Body.String())
			}
			patched := decodeBody[AuthnServiceAccount](t, rec)
			if patched.DisplayName != "Renamed" {
				t.Errorf("patch view = %+v, want Renamed", patched)
			}
			rec = r.do(http.MethodPost, platformPathFor(tc.platform, tc.tenant, created.ID)+"/status",
				map[string]any{"status": "disabled"}, r.fresh()...)
			if rec.Code != http.StatusOK {
				t.Fatalf("status disable = %d: %s", rec.Code, rec.Body.String())
			}
			disabled := decodeBody[AuthnServiceAccount](t, rec)
			if disabled.Status != "disabled" {
				t.Errorf("status view = %+v, want disabled", disabled)
			}
			rec = r.do(http.MethodPost, platformPathFor(tc.platform, tc.tenant, created.ID)+"/status",
				map[string]any{"status": "active"}, r.fresh()...)
			if rec.Code != http.StatusOK {
				t.Fatalf("status active = %d: %s", rec.Code, rec.Body.String())
			}
			if active := decodeBody[AuthnServiceAccount](t, rec); active.Status != "active" || active.DisplayName != "Renamed" {
				t.Errorf("status active view = %+v", active)
			}

			rec = r.do(http.MethodDelete, platformPathFor(tc.platform, tc.tenant, created.ID), nil, r.fresh()...)
			if rec.Code != http.StatusNoContent {
				t.Fatalf("delete status = %d: %s", rec.Code, rec.Body.String())
			}
			if len(r.admin.deletes) != 1 || r.admin.deletes[0] != authn.AccountID(created.ID) {
				t.Errorf("AccountAdmin.Delete calls = %v", r.admin.deletes)
			}
			rec = r.do(http.MethodGet, platformPathFor(tc.platform, tc.tenant, created.ID), nil, r.fresh()...)
			if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
				t.Errorf("deleted account get = %d %q, want empty 404", rec.Code, rec.Body.String())
			}

			for _, row := range r.audit.list() {
				if tc.platform {
					if row.Detail[detailTenant] != authn.SystemTenant {
						t.Errorf("platform audit row %+v lacks detail tenant system", row)
					}
				} else if _, present := row.Detail[detailTenant]; present {
					t.Errorf("tenant-group audit row %+v carries detail tenant %q", row, row.Detail[detailTenant])
				}
			}
		})
	}
}

func expectedReadAction(platform bool) authn.Action {
	if platform {
		return authn.ActionAccountRead
	}
	return authn.ActionTenantClientManage
}

func platformPathFor(platform bool, tenant, id string) string {
	if platform {
		return platformPath(id)
	}
	return tenantPath(tenant, id)
}

func listPathFor(platform bool, tenant string) string {
	if platform {
		return platformBase
	}
	return "/api/v1/tenants/" + tenant + "/service-accounts"
}

// TestOwnershipFailsWithEmpty404BeforeDecider checks that ownership refusals answer an empty 404 before the Decider.
func TestOwnershipFailsWithEmpty404BeforeDecider(t *testing.T) {
	r := newRouteRig(t)
	r.accounts.put(authn.Account{ID: "svc-deleted", Kind: authn.KindService, Status: authn.StatusDeleted})
	r.accounts.put(authn.Account{ID: "acct-user-only", Kind: authn.KindUser, Status: authn.StatusActive})
	if _, _, err := r.p.CreateServiceSecret(context.Background(), "svc-sys", "", "other", nil); err != nil {
		t.Fatalf("creating another account's secret: %v", err)
	}
	if _, _, err := r.p.CreateServiceSecret(context.Background(), "svc-a", "", "own", nil); err != nil {
		t.Fatalf("creating svc-a secret: %v", err)
	}
	if _, _, err := r.p.CreateServiceSecret(context.Background(), "svc-b", "", "b", nil); err != nil {
		t.Fatalf("creating svc-b secret: %v", err)
	}
	var sysSecret, ownSecret, bSecret string
	for _, row := range r.loadSecretRows() {
		switch row.AccountID {
		case "svc-sys":
			sysSecret = row.ID
		case "svc-a":
			ownSecret = row.ID
		case "svc-b":
			bSecret = row.ID
		}
	}
	if sysSecret == "" || ownSecret == "" || bSecret == "" {
		t.Fatalf("missing fixtures: sys=%q own=%q b=%q", sysSecret, ownSecret, bSecret)
	}
	cases := []struct {
		name     string
		platform bool
		tenant   string
		id       string
		secret   string
	}{
		{"platform another tenant's account", true, authn.SystemTenant, "svc-a", ownSecret},
		{"platform user account", true, authn.SystemTenant, "acct-user-only", ownSecret},
		{"platform absent", true, authn.SystemTenant, "svc-absent", ownSecret},
		{"platform deleted", true, authn.SystemTenant, "svc-deleted", ownSecret},
		{"platform another account's secret", true, authn.SystemTenant, "svc-sys", ownSecret},
		{"platform absent secret", true, authn.SystemTenant, "svc-sys", "secret-absent"},
		{"tenant another tenant's account", false, tenantA, "svc-b", bSecret},
		{"tenant user account", false, tenantA, "acct-user-only", ownSecret},
		{"tenant absent", false, tenantA, "svc-absent", ownSecret},
		{"tenant deleted", false, tenantA, "svc-deleted", ownSecret},
		{"tenant another account's secret", false, tenantA, "svc-a", sysSecret},
		{"tenant absent secret", false, tenantA, "svc-a", "secret-absent"},
	}
	for _, tc := range cases {
		for _, route := range routeCases {
			if route.name == "list" || route.name == "create" {
				continue
			}
			if strings.Contains(tc.name, "secret") && route.name != "secrets revoke" {
				continue
			}
			secret := tc.secret
			t.Run(tc.name+" "+route.name, func(t *testing.T) {
				r.decider.reset()
				r.audit.reset()
				path := route.path(tc.platform, tc.tenant, tc.id, secret)
				rec := r.do(route.method, path, route.body, r.fresh()...)
				if rec.Code != http.StatusNotFound {
					t.Fatalf("%s %s = %d, want 404: %s", route.method, path, rec.Code, rec.Body.String())
				}
				if rec.Body.Len() != 0 {
					t.Errorf("404 carries a body %q, want empty", rec.Body.String())
				}
				if r.decider.count() != 0 {
					t.Errorf("the Decider was called %d times, want zero", r.decider.count())
				}
				if r.audit.calls != 0 {
					t.Errorf("a 404 wrote an audit row")
				}
				if route.name == "secrets revoke" {
					var row secretRow
					if err := r.handle.Where("id = ?", secret).Take(&row).Error; err == nil && row.RevokedAt != nil {
						t.Errorf("a 404 revoked secret %s", secret)
					}
				}
			})
		}
	}
}

func (r *routeRig) loadSecretRows() []secretRow {
	r.t.Helper()
	var rows []secretRow
	if err := r.handle.Where("1 = 1").Find(&rows).Error; err != nil {
		r.t.Fatalf("loading secret rows: %v", err)
	}
	return rows
}

// TestTenantGroupRefusesTheSystemTenantWithEmpty404 checks that the tenant group refuses the system tenant with an empty 404.
func TestTenantGroupRefusesTheSystemTenantWithEmpty404(t *testing.T) {
	r := newRouteRig(t)
	secretID, _, err := r.p.CreateServiceSecret(context.Background(), "svc-sys", "", "sys", nil)
	if err != nil {
		t.Fatalf("creating svc-sys secret: %v", err)
	}
	for _, route := range routeCases {
		t.Run(route.name, func(t *testing.T) {
			r.decider.reset()
			r.audit.reset()
			secret := "x"
			if route.secret {
				secret = secretID
			}
			path := route.path(false, authn.SystemTenant, "svc-sys", secret)
			rec := r.do(route.method, path, route.body, r.fresh()...)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s = %d, want 404: %s", route.method, path, rec.Code, rec.Body.String())
			}
			if rec.Body.Len() != 0 {
				t.Errorf("system tenant 404 carries body %q, want empty", rec.Body.String())
			}
			if r.decider.count() != 0 {
				t.Errorf("Decider was called %d times for the system tenant", r.decider.count())
			}
			if r.audit.calls != 0 || len(r.audit.list()) != 0 {
				t.Errorf("a system tenant refusal wrote audit")
			}
		})
	}
}

// TestTenantAccountListAndCreateRefuseSystemTenantInHandlers checks that the
// list and create handlers behind the system-tenant guard answer an empty 404
// themselves.
func TestTenantAccountListAndCreateRefuseSystemTenantInHandlers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name   string
		h      gin.HandlerFunc
		method string
		body   string
	}{
		{"list", tenantAccountListOperation.Handle(nil), http.MethodGet, ""},
		{"create", nil, http.MethodPost, `{"display_name":"New"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRouteRig(t)
			if tc.name == "list" {
				tc.h = tenantAccountListOperation.Handle(r.p.handleTenantAccountList)
			} else {
				tc.h = tenantAccountCreateOperation.Handle(r.p.handleTenantAccountCreate)
			}
			ctx := authntest.Context(t, context.Background(), r.fresh()...)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			req := httptest.NewRequest(tc.method, "/api/v1/tenants/"+authn.SystemTenant+"/service-accounts",
				strings.NewReader(tc.body))
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			c.Request = req.WithContext(ctx)
			c.Params = gin.Params{{Key: "tenant", Value: authn.SystemTenant}}
			tc.h(c)
			if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
				t.Fatalf("status = %d body = %q, want empty 404", rec.Code, rec.Body.String())
			}
			if r.decider.count() != 0 {
				t.Errorf("the Decider was called %d times, want zero", r.decider.count())
			}
			if r.audit.calls != 0 || len(r.audit.list()) != 0 {
				t.Errorf("a system tenant refusal wrote audit")
			}
		})
	}
}

// TestNoDeciderRefusesEveryRouteBeforeAnyLookup checks that a missing Decider refuses every route before any lookup.
func TestNoDeciderRefusesEveryRouteBeforeAnyLookup(t *testing.T) {
	r := newRouteRig(t, func(r *routeRig) { r.p.decider = nil })
	for _, platform := range []bool{true, false} {
		tenant := tenantA
		if platform {
			tenant = authn.SystemTenant
		}
		for _, route := range routeCases {
			t.Run(map[bool]string{true: "platform ", false: "tenant "}[platform]+route.name, func(t *testing.T) {
				r.audit.reset()
				path := route.path(platform, tenant, "svc-a", "secret-x")
				if platform {
					path = route.path(true, "", "svc-sys", "secret-x")
				}
				rec := r.do(route.method, path, route.body, r.fresh()...)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("%s %s = %d, want 403: %s", route.method, path, rec.Code, rec.Body.String())
				}
				if _, typ := problemDocument(t, rec); typ != typePrefix+mount.CodeForbidden {
					t.Errorf("problem type = %q, want forbidden", typ)
				}
				if r.audit.calls != 0 {
					t.Errorf("route called audit %d times with no Decider", r.audit.calls)
				}
			})
		}
	}
}

// TestImpersonatedIssueAndRevokeAreRestrictedBeforeDecider checks that impersonation is refused before the Decider on issue and revoke.
func TestImpersonatedIssueAndRevokeAreRestrictedBeforeDecider(t *testing.T) {
	r := newRouteRig(t)
	secretID, _, err := r.p.CreateServiceSecret(context.Background(), "svc-a", "", "existing", nil)
	if err != nil {
		t.Fatalf("creating svc-a secret: %v", err)
	}
	before := len(r.loadSecretRows())
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"issue", http.MethodPost, tenantABase + "/svc-a/secrets", map[string]any{"label": "new"}},
		{"revoke", http.MethodDelete, tenantABase + "/svc-a/secrets/" + secretID, nil},
	} {
		t.Run("tenant "+tc.name, func(t *testing.T) {
			r.decider.reset()
			r.audit.reset()
			rec := r.do(tc.method, tc.path, tc.body, r.impersonating()...)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
			}
			if _, typ := problemDocument(t, rec); typ != typePrefix+mount.CodeImpersonationRestricted {
				t.Errorf("problem type = %q, want impersonation-restricted", typ)
			}
			if r.decider.count() != 0 {
				t.Errorf("Decider called %d times, want zero", r.decider.count())
			}
			if r.audit.calls != 0 {
				t.Errorf("audit called %d times, want zero", r.audit.calls)
			}
		})
	}
	if got := len(r.loadSecretRows()); got != before {
		t.Errorf("secret rows changed from %d to %d", before, got)
	}
	row, found, err := r.p.secretRowByID(context.Background(), "svc-a", secretID)
	if err != nil || !found || row.RevokedAt != nil {
		t.Errorf("revoked row changed: found=%v err=%v revoked=%v", found, err, row.RevokedAt)
	}

	// Platform issue and revoke refuse an impersonating identity in the handler
	// itself, which admin tests reach without the gateway's own refusal.
	ctx := authntest.Context(t, context.Background(), r.impersonating()...)
	r.decider.reset()
	if _, err := r.p.handleSecretCreate(ctx, AuthnServiceAccountSecretCreate{ID: "svc-sys", Label: "x"}, nil); err == nil {
		t.Error("platform secret issue accepted an impersonating identity")
	} else if fault := faultDetails(t, err); fault.Status != http.StatusForbidden ||
		fault.Type != typePrefix+mount.CodeImpersonationRestricted {
		t.Errorf("platform issue under impersonation = %+v, want 403 impersonation-restricted", fault)
	}
	if _, err := r.p.handleSecretRevoke(ctx, serviceAccountSecretInput{ID: "svc-sys", Secret: "x"}, nil); err == nil {
		t.Error("platform secret revoke accepted an impersonating identity")
	} else if fault := faultDetails(t, err); fault.Status != http.StatusForbidden ||
		fault.Type != typePrefix+mount.CodeImpersonationRestricted {
		t.Errorf("platform revoke under impersonation = %+v, want 403 impersonation-restricted", fault)
	}
	if r.decider.count() != 0 {
		t.Errorf("platform handler called the Decider %d times, want zero", r.decider.count())
	}
}

// TestStepUpIsRequiredForDeleteStatusIssueAndRevoke checks the fresh local factor requirement of delete, status, issue and revoke.
func TestStepUpIsRequiredForDeleteStatusIssueAndRevoke(t *testing.T) {
	for _, tc := range []struct {
		name     string
		platform bool
	}{
		{"platform", true},
		{"tenant", false},
	} {
		for _, idp := range []bool{false, true} {
			staleName := "stale"
			if idp {
				staleName = "idp-only"
			}
			t.Run(tc.name+" "+staleName, func(t *testing.T) {
				r := newRouteRig(t)
				r.policy.err = authn.ErrSecretEscalation
				id := "svc-a"
				if tc.platform {
					id = "svc-sys"
				}
				secretID, _, err := r.p.CreateServiceSecret(context.Background(), authn.AccountID(id), "", "key", nil)
				if err != nil {
					t.Fatalf("creating secret: %v", err)
				}
				base := platformBase + "/" + id
				if !tc.platform {
					base = tenantABase + "/" + id
				}
				routes := []struct {
					method, path string
					body         any
				}{
					{http.MethodDelete, base, nil},
					{http.MethodPost, base + "/status", map[string]any{"status": "disabled"}},
					{http.MethodPost, base + "/secrets", map[string]any{"label": "new"}},
					{http.MethodDelete, base + "/secrets/" + secretID, nil},
				}
				opts := r.fresh()
				if idp {
					opts = append(opts, authntest.WithIDPAssured(true), authntest.WithProvider("11111111-1111-1111-1111-111111111111"))
				} else {
					opts = []authntest.Option{
						authntest.WithAccount(routeAdminID),
						authntest.WithMethods(authn.MethodPassword, authn.MethodTOTP),
						authntest.WithAssurance(authn.AssuranceMulti),
						authntest.WithAuthTime(r.clock.read().Add(-11 * time.Minute)),
					}
				}
				for _, route := range routes {
					r.audit.reset()
					r.admin.deletes = nil
					r.admin.statuses = nil
					rec := r.do(route.method, route.path, route.body, opts...)
					if rec.Code != http.StatusUnauthorized {
						t.Fatalf("%s %s = %d, want 401: %s", route.method, route.path, rec.Code, rec.Body.String())
					}
					if _, typ := problemDocument(t, rec); typ != typePrefix+mount.CodeInsufficientUserAuthentication {
						t.Errorf("problem type = %q, want insufficient_user_authentication", typ)
					}
					if !strings.Contains(rec.Header().Get("WWW-Authenticate"), `acr_values="2"`) {
						t.Errorf("challenge = %q, want acr_values 2", rec.Header().Get("WWW-Authenticate"))
					}
					if len(r.audit.list()) != 0 {
						t.Errorf("step-up refusal wrote audit: %+v", r.audit.list())
					}
					if len(r.admin.deletes) != 0 || len(r.admin.statuses) != 0 {
						t.Errorf("step-up refusal acted: deletes=%v statuses=%v", r.admin.deletes, r.admin.statuses)
					}
					if n := r.rowCount(tableSecrets, "revoked_at IS NOT NULL"); n != 0 {
						t.Errorf("step-up refusal revoked %d secrets", n)
					}
					if n := len(r.policy.calls); n != 0 {
						t.Errorf("step-up refusal called Issuable %d times, want none", n)
					}
				}
			})
		}
	}
}

// TestIssuancePolicyAndPlaintextOnlyInTheAnswer checks issuance policy refusals and that the plaintext appears only in the answer.
func TestIssuancePolicyAndPlaintextOnlyInTheAnswer(t *testing.T) {
	for _, tc := range []struct {
		name     string
		platform bool
		base     string
		tenant   string
		id       string
	}{
		{"platform", true, platformBase, authn.SystemTenant, "svc-sys"},
		{"tenant", false, tenantABase, tenantA, "svc-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRouteRig(t)
			base := tc.base + "/" + tc.id + "/secrets"
			rec := r.do(http.MethodPost, base, map[string]any{"label": "deploy key"}, r.fresh()...)
			if rec.Code != http.StatusCreated {
				t.Fatalf("issue status = %d: %s", rec.Code, rec.Body.String())
			}
			issued := decodeBody[AuthnServiceAccountSecretIssued](t, rec)
			if !strings.HasPrefix(issued.Secret, secretPrefix) || len(issued.Secret) != secretLength ||
				issued.ID == "" || issued.Label != "deploy key" || issued.Status != "active" ||
				issued.IssuedByName != "Ada Admin" || issued.IssuedByUsername != "ada" ||
				issued.ExpiresAt != nil || issued.LastUsedAt != nil {
				t.Errorf("issued view = %+v", issued)
			}
			if len(r.policy.calls) != 1 || r.policy.calls[0].tenant != tc.tenant ||
				r.policy.calls[0].issuer != routeAdminID || r.policy.calls[0].target != authn.AccountID(tc.id) {
				t.Errorf("policy calls = %+v, want tenant %s issuer %s target %s", r.policy.calls, tc.tenant, routeAdminID, tc.id)
			}
			entries := r.audit.list()
			if len(entries) != 1 {
				t.Fatalf("audit rows = %d, want 1", len(entries))
			}
			row := entries[0]
			if row.Action != actionSecretCreate || row.Outcome != outcomeSuccess ||
				row.Object != audit.AccountObject(tc.id) || row.Detail[detailSecretID] != issued.ID ||
				row.Detail[detailActionID] == "" {
				t.Errorf("secret.create audit row = %+v, want secret_id %s", row, issued.ID)
			}
			if tc.platform && row.Detail[detailTenant] != authn.SystemTenant {
				t.Errorf("platform secret.create row tenant detail = %q", row.Detail[detailTenant])
			}
			encodedAudit, _ := json.Marshal(entries)
			if strings.Contains(string(encodedAudit), issued.Secret) {
				t.Error("the audit row carries the secret plaintext")
			}
			if strings.Contains(r.logs.String(), issued.Secret) {
				t.Error("the logs carry the secret plaintext")
			}
			var stored secretRow
			if err := r.handle.Where("id = ?", issued.ID).Take(&stored).Error; err != nil {
				t.Fatalf("reading stored row: %v", err)
			}
			if strings.Contains(stored.SecretHash, issued.Secret) || stored.SecretHash == issued.Secret {
				t.Error("the stored row carries the plaintext")
			}
			if stored.IssuedBy != routeAdminID.String() {
				t.Errorf("stored issued_by = %q, want %s", stored.IssuedBy, routeAdminID)
			}
			listRec := r.do(http.MethodGet, base, nil, r.fresh()...)
			if listRec.Code != http.StatusOK {
				t.Fatalf("list secrets = %d: %s", listRec.Code, listRec.Body.String())
			}
			if strings.Contains(listRec.Body.String(), issued.Secret) {
				t.Error("the secret list carries the plaintext")
			}
			list := decodeBody[AuthnServiceAccountSecretList](t, listRec)
			if len(list.Entries) != 1 || list.Entries[0].ID != issued.ID ||
				list.Entries[0].IssuedByName != "Ada Admin" || list.Entries[0].IssuedByUsername != "ada" {
				t.Errorf("secret list = %+v", list)
			}
		})
	}
}

// TestIssuanceRefusalsBeforeAudit checks that issuance validation refusals happen before any audit row.
func TestIssuanceRefusalsBeforeAudit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		platform bool
		build    func(*routeRig)
		body     map[string]any
		status   int
		code     string
	}{
		{"absent policy", false, func(r *routeRig) { r.p.policy = nil }, map[string]any{"label": "k"}, 403, mount.CodeSecretEscalation},
		{"policy refuses escalation", false, func(r *routeRig) { r.policy.err = authn.ErrSecretEscalation }, map[string]any{"label": "k"}, 403, mount.CodeSecretEscalation},
		{"policy unavailable", false, func(r *routeRig) { r.policy.err = authn.ErrUnavailable }, map[string]any{"label": "k"}, 503, mount.CodeUnavailable},
		{"platform absent policy", true, func(r *routeRig) { r.p.policy = nil }, map[string]any{"label": "k"}, 403, mount.CodeSecretEscalation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRouteRig(t, tc.build)
			base := tenantABase + "/svc-a/secrets"
			if tc.platform {
				base = platformBase + "/svc-sys/secrets"
			}
			rec := r.do(http.MethodPost, base, tc.body, r.fresh()...)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
			if _, typ := problemDocument(t, rec); typ != typePrefix+tc.code {
				t.Errorf("problem type = %q, want %q", typ, tc.code)
			}
			if len(r.audit.list()) != 0 {
				t.Errorf("a policy refusal wrote audit: %+v", r.audit.list())
			}
			if n := r.rowCount(tableSecrets, ""); n != 0 {
				t.Errorf("a policy refusal inserted %d secrets", n)
			}
		})
	}
	r := newRouteRig(t)
	r.settings.set(secretMaxTTLPath, time.Hour)
	rec := r.do(http.MethodPost, tenantABase+"/svc-a/secrets", map[string]any{"label": "k"}, r.fresh()...)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing expiry status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if _, typ := problemDocument(t, rec); typ != typePrefix+mount.CodeSecretExpiryRequired {
		t.Errorf("missing expiry type = %q", typ)
	}
	late := r.clock.read().Add(2 * time.Hour).Format(time.RFC3339)
	rec = r.do(http.MethodPost, tenantABase+"/svc-a/secrets", map[string]any{"label": "k", "expires_at": late}, r.fresh()...)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("long expiry status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if _, typ := problemDocument(t, rec); typ != typePrefix+mount.CodeSecretExpiryTooLong {
		t.Errorf("long expiry type = %q", typ)
	}
	rec = r.do(http.MethodPost, tenantABase+"/svc-a/secrets", map[string]any{"label": strings.Repeat("x", 101)}, r.fresh()...)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("long label status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if _, typ := problemDocument(t, rec); typ != typePrefix+mount.CodeBadRequest {
		t.Errorf("long label type = %q", typ)
	}
	if len(r.audit.list()) != 0 || r.rowCount(tableSecrets, "") != 0 {
		t.Errorf("invalid issuance reached audit or insert")
	}
}

// TestAuditWriteFailureLeavesEveryWriteUnchanged checks that a failing mandatory audit writes nothing.
func TestAuditWriteFailureLeavesEveryWriteUnchanged(t *testing.T) {
	for _, platform := range []bool{true, false} {
		prefix := "tenant "
		if platform {
			prefix = "platform "
		}
		for _, write := range []string{"create", "patch", "status", "delete", "issue", "revoke"} {
			t.Run(prefix+write, func(t *testing.T) {
				r := newRouteRig(t)
				id := "svc-a"
				base := tenantABase + "/svc-a"
				if platform {
					id = "svc-sys"
					base = platformBase + "/svc-sys"
				}
				var secretID string
				if write == "revoke" {
					var err error
					secretID, _, err = r.p.CreateServiceSecret(context.Background(), authn.AccountID(id), "", "existing", nil)
					if err != nil {
						t.Fatalf("creating secret: %v", err)
					}
				}
				accountsBefore := len(r.accounts.items)
				secretsBefore := r.rowCount(tableSecrets, "")
				oldName := r.accounts.items[authn.AccountID(id)].DisplayName
				r.audit.failErr = errors.New("audit store down")
				var rec *httptest.ResponseRecorder
				switch write {
				case "create":
					rec = r.do(http.MethodPost, baseOf(platform), map[string]any{"display_name": "New"}, r.fresh()...)
				case "patch":
					rec = r.do(http.MethodPatch, base, map[string]any{"display_name": "Changed"}, r.fresh()...)
				case "status":
					rec = r.do(http.MethodPost, base+"/status", map[string]any{"status": "disabled"}, r.fresh()...)
				case "delete":
					rec = r.do(http.MethodDelete, base, nil, r.fresh()...)
				case "issue":
					rec = r.do(http.MethodPost, base+"/secrets", map[string]any{"label": "new"}, r.fresh()...)
				case "revoke":
					rec = r.do(http.MethodDelete, base+"/secrets/"+secretID, nil, r.fresh()...)
				}
				if rec.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
				}
				if _, typ := problemDocument(t, rec); typ != typePrefix+mount.CodeUnavailable {
					t.Errorf("problem type = %q, want unavailable", typ)
				}
				if r.audit.calls != 1 || len(r.audit.list()) != 0 {
					t.Errorf("audit calls=%d entries=%d, want one failed call and no row", r.audit.calls, len(r.audit.list()))
				}
				if len(r.accounts.items) != accountsBefore || len(r.admin.creates) != 0 ||
					len(r.admin.renames) != 0 || len(r.admin.statuses) != 0 || len(r.admin.deletes) != 0 {
					t.Errorf("a refused audit still called the account store: %+v", r.admin)
				}
				if r.accounts.items[authn.AccountID(id)].DisplayName != oldName ||
					r.accounts.items[authn.AccountID(id)].Status != authn.StatusActive {
					t.Errorf("a refused audit changed the account: %+v", r.accounts.items[authn.AccountID(id)])
				}
				if r.rowCount(tableSecrets, "") != secretsBefore {
					t.Errorf("a refused audit changed the secret rows")
				}
				if write == "revoke" {
					row, found, err := r.p.secretRowByID(context.Background(), authn.AccountID(id), secretID)
					if err != nil || !found || row.RevokedAt != nil || len(r.sessions.revokes) != 0 {
						t.Errorf("a refused revoke audit touched the secret or session: %+v %v", row, err)
					}
				}
			})
		}
	}
}

func baseOf(platform bool) string {
	if platform {
		return platformBase
	}
	return tenantABase
}

// TestBlankDisplayNameIsRejectedWithoutChange checks that a blank display name is refused without a write.
func TestBlankDisplayNameIsRejectedWithoutChange(t *testing.T) {
	for _, platform := range []bool{true, false} {
		for _, bad := range []string{"   ", strings.Repeat("名", 101)} {
			t.Run(map[bool]string{true: "platform ", false: "tenant "}[platform]+"create", func(t *testing.T) {
				r := newRouteRig(t)
				before := len(r.accounts.items)
				rec := r.do(http.MethodPost, baseOf(platform), map[string]any{"display_name": bad}, r.fresh()...)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("create blank = %d, want 400: %s", rec.Code, rec.Body.String())
				}
				if _, typ := problemDocument(t, rec); typ != typePrefix+mount.CodeBadRequest {
					t.Errorf("problem type = %q, want bad-request", typ)
				}
				if len(r.accounts.items) != before || len(r.admin.creates) != 0 || r.decider.count() != 0 {
					t.Errorf("blank create wrote an account or asked the Decider")
				}
				if len(r.audit.list()) != 0 {
					t.Errorf("blank create wrote audit")
				}
			})
			t.Run(map[bool]string{true: "platform ", false: "tenant "}[platform]+"patch", func(t *testing.T) {
				r := newRouteRig(t)
				id := "svc-a"
				base := tenantABase + "/svc-a"
				if platform {
					id = "svc-sys"
					base = platformBase + "/svc-sys"
				}
				old := r.accounts.items[authn.AccountID(id)].DisplayName
				rec := r.do(http.MethodPatch, base, map[string]any{"display_name": bad}, r.fresh()...)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("patch blank = %d, want 400: %s", rec.Code, rec.Body.String())
				}
				if r.accounts.items[authn.AccountID(id)].DisplayName != old || len(r.admin.renames) != 0 ||
					len(r.audit.list()) != 0 {
					t.Errorf("blank rename changed the account or wrote audit")
				}
			})
		}
	}
}

// TestSecretViewsCarryStatusesIssuerNamesAndAbsentFields checks secret view statuses, issuer names and absent fields.
func TestSecretViewsCarryStatusesIssuerNamesAndAbsentFields(t *testing.T) {
	r := newRouteRig(t)
	now := r.clock.read()
	r.accounts.put(authn.Account{ID: "acct-nouser", Kind: authn.KindUser, Status: authn.StatusActive, DisplayName: "No Username"})
	insert := func(row secretRow) {
		t.Helper()
		if row.CreatedAt.IsZero() {
			row.CreatedAt = now
		}
		if err := r.handle.Create(&row).Error; err != nil {
			t.Fatalf("inserting %s: %v", row.ID, err)
		}
	}
	activeExpiry := now.Add(time.Hour)
	activeLast := now.Add(-time.Minute)
	expired := now.Add(-time.Hour)
	revoked := now.Add(-time.Minute)
	insert(secretRow{
		ID: "sec-active", AccountID: "svc-a", SecretHash: digestSecret("spd_cs_a"), Label: "active",
		IssuedBy: routeAdminID.String(), CreatedAt: now.Add(-2 * time.Hour), ExpiresAt: &activeExpiry, LastUsedAt: &activeLast,
	})
	insert(secretRow{
		ID: "sec-never", AccountID: "svc-a", SecretHash: digestSecret("spd_cs_b"), Label: "never",
		CreatedAt: now.Add(-time.Hour),
	})
	insert(secretRow{
		ID: "sec-expired", AccountID: "svc-a", SecretHash: digestSecret("spd_cs_c"), Label: "expired",
		ExpiresAt: &expired,
	})
	insert(secretRow{
		ID: "sec-revoked", AccountID: "svc-a", SecretHash: digestSecret("spd_cs_d"), Label: "revoked",
		ExpiresAt: &expired, RevokedAt: &revoked,
	})
	insert(secretRow{
		ID: "sec-missing-issuer", AccountID: "svc-a", SecretHash: digestSecret("spd_cs_e"),
		IssuedBy: "acct-gone",
	})
	insert(secretRow{
		ID: "sec-no-username", AccountID: "svc-a", SecretHash: digestSecret("spd_cs_f"),
		IssuedBy: "acct-nouser",
	})

	rec := r.do(http.MethodGet, tenantABase+"/svc-a/secrets", nil, r.fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("secrets list = %d: %s", rec.Code, rec.Body.String())
	}
	if r.audit.calls != 0 {
		t.Errorf("read route wrote audit")
	}
	var raw struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decoding raw view: %v", err)
	}
	byID := map[string]map[string]any{}
	for _, entry := range raw.Entries {
		byID[entry["id"].(string)] = entry
	}
	if len(byID) != 6 {
		t.Fatalf("got %d entries, want 6", len(byID))
	}
	active := byID["sec-active"]
	if active["status"] != "active" || active["issued_by_name"] != "Ada Admin" || active["issued_by_username"] != "ada" ||
		active["expires_at"] == nil || active["last_used_at"] == nil {
		t.Errorf("sec-active = %+v", active)
	}
	for _, field := range []string{"created_at", "expires_at", "last_used_at"} {
		if value, ok := active[field].(string); ok && !strings.HasSuffix(value, "Z") {
			t.Errorf("%s = %q, want UTC Z", field, value)
		}
	}
	never := byID["sec-never"]
	if _, present := never["issued_by_name"]; present {
		t.Errorf("sec-never carries issued_by_name")
	}
	if _, present := never["issued_by_username"]; present {
		t.Errorf("sec-never carries issued_by_username")
	}
	if never["expires_at"] != nil || never["last_used_at"] != nil || never["status"] != "active" {
		t.Errorf("sec-never = %+v, want null instants and active", never)
	}
	if byID["sec-expired"]["status"] != "expired" {
		t.Errorf("sec-expired status = %v", byID["sec-expired"]["status"])
	}
	if byID["sec-revoked"]["status"] != "revoked" {
		t.Errorf("sec-revoked status = %v, want revoked before expired", byID["sec-revoked"]["status"])
	}
	if _, present := byID["sec-missing-issuer"]["issued_by_name"]; present {
		t.Errorf("missing issuer still carries a name")
	}
	noUser := byID["sec-no-username"]
	if noUser["issued_by_name"] != "No Username" {
		t.Errorf("sec-no-username name = %v", noUser["issued_by_name"])
	}
	if _, present := noUser["issued_by_username"]; present {
		t.Errorf("sec-no-username carries a username")
	}

	r.accounts.getErrFor = map[authn.AccountID]error{routeAdminID: errors.New("directory down")}
	rec = r.do(http.MethodGet, tenantABase+"/svc-a/secrets", nil, r.fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("secret list with unreadable issuer = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(r.logs.String(), "issuer's display name could not be read") {
		t.Errorf("the issuer read failure was not logged: %s", r.logs.String())
	}
	if strings.Contains(rec.Body.String(), "Ada Admin") {
		t.Errorf("the view still named an unreadable issuer")
	}
}

// TestDeleteFailureWritesAFailedAuditRow checks that a failed account delete writes a linked failed audit row.
func TestDeleteFailureWritesAFailedAuditRow(t *testing.T) {
	r := newRouteRig(t)
	r.admin.deleteErr = errors.New("delete failed")
	rec := r.do(http.MethodDelete, tenantABase+"/svc-a", nil, r.fresh()...)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	entries := r.audit.list()
	if len(entries) != 2 {
		t.Fatalf("audit rows = %d, want success and failed: %+v", len(entries), entries)
	}
	if entries[0].Outcome != outcomeSuccess || entries[1].Outcome != outcomeFailed ||
		entries[0].Detail[detailActionID] == "" ||
		entries[0].Detail[detailActionID] != entries[1].Detail[detailActionID] ||
		entries[0].Object != audit.AccountObject("svc-a") || entries[1].Object != audit.AccountObject("svc-a") {
		t.Errorf("delete audit rows = %+v, want linked success and failed rows", entries)
	}
	rec = r.do(http.MethodGet, tenantABase+"/svc-a", nil, r.fresh()...)
	if rec.Code != http.StatusOK {
		t.Errorf("the account disappeared after a failed delete: %d", rec.Code)
	}
}

// TestFailedAuditRowsCarryTheGroupTenant checks that failed audit rows carry
// detail tenant system on the platform group and no tenant detail on the tenant
// group.
func TestFailedAuditRowsCarryTheGroupTenant(t *testing.T) {
	for _, platform := range []bool{true, false} {
		groupName := "tenant"
		if platform {
			groupName = "platform"
		}
		for _, tc := range []struct {
			name  string
			setup func(*routeRig, authn.AccountID) (string, string, any)
		}{
			{"create", func(r *routeRig, _ authn.AccountID) (string, string, any) {
				r.admin.createErr = errors.New("create failed")
				base := tenantABase
				if platform {
					base = platformBase
				}
				return http.MethodPost, base, map[string]any{"display_name": "New"}
			}},
			{"patch", func(r *routeRig, id authn.AccountID) (string, string, any) {
				r.admin.renameErr = errors.New("rename failed")
				path := tenantABase + "/" + string(id)
				if platform {
					path = platformBase + "/" + string(id)
				}
				return http.MethodPatch, path, map[string]any{"display_name": "Renamed"}
			}},
			{"status", func(r *routeRig, id authn.AccountID) (string, string, any) {
				r.admin.statusErr = errors.New("status failed")
				path := tenantABase + "/" + string(id) + "/status"
				if platform {
					path = platformBase + "/" + string(id) + "/status"
				}
				return http.MethodPost, path, map[string]any{"status": "disabled"}
			}},
			{"delete", func(r *routeRig, id authn.AccountID) (string, string, any) {
				r.admin.deleteErr = errors.New("delete failed")
				path := tenantABase + "/" + string(id)
				if platform {
					path = platformBase + "/" + string(id)
				}
				return http.MethodDelete, path, nil
			}},
			{"issue", func(r *routeRig, id authn.AccountID) (string, string, any) {
				if err := r.handle.Exec("DROP TABLE " + tableSecrets).Error; err != nil {
					r.t.Fatalf("dropping the secret table: %v", err)
				}
				path := tenantABase + "/" + string(id) + "/secrets"
				if platform {
					path = platformBase + "/" + string(id) + "/secrets"
				}
				return http.MethodPost, path, map[string]any{"label": "k"}
			}},
			{"revoke", func(r *routeRig, id authn.AccountID) (string, string, any) {
				secretID, _, err := r.p.CreateServiceSecret(context.Background(), id, "", "k", nil)
				if err != nil {
					r.t.Fatalf("creating the secret fixture: %v", err)
				}
				r.sessions.revokeErr = errors.New("session store down")
				path := tenantABase + "/" + string(id) + "/secrets/" + secretID
				if platform {
					path = platformBase + "/" + string(id) + "/secrets/" + secretID
				}
				return http.MethodDelete, path, nil
			}},
		} {
			t.Run(groupName+"/"+tc.name, func(t *testing.T) {
				r := newRouteRig(t)
				id := authn.AccountID("svc-a")
				if platform {
					id = "svc-sys"
				}
				method, path, body := tc.setup(r, id)
				rec := r.do(method, path, body, r.fresh()...)
				if rec.Code != http.StatusServiceUnavailable {
					t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
				}
				entries := r.audit.list()
				if len(entries) != 2 || entries[0].Outcome != outcomeSuccess || entries[1].Outcome != outcomeFailed {
					t.Fatalf("audit rows = %+v, want linked success and failed rows", entries)
				}
				for i, entry := range entries {
					if platform {
						if entry.Detail[detailTenant] != authn.SystemTenant {
							t.Errorf("row %d tenant detail = %q, want %q", i, entry.Detail[detailTenant], authn.SystemTenant)
						}
					} else if _, present := entry.Detail[detailTenant]; present {
						t.Errorf("row %d carries tenant detail %q on the tenant group", i, entry.Detail[detailTenant])
					}
				}
			})
		}
	}
}

// TestRouteAuditFailureCounter checks that failed route audit writes increment
// authn.audit.write-failures with the right mandatory value.
func TestRouteAuditFailureCounter(t *testing.T) {
	t.Run("mandatory failure", func(t *testing.T) {
		r := newRouteRig(t)
		reader := installPresentationMeter(t, r.p)
		r.audit.failErr = errors.New("audit store down")
		rec := r.do(http.MethodPost, tenantABase, map[string]any{"display_name": "New"}, r.fresh()...)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
		}
		points := auditFailurePointsForTest(t, reader)
		if points[true] != 1 || points[false] != 0 {
			t.Errorf("audit failure points = %v, want mandatory=true 1 and false 0", points)
		}
	})
	t.Run("best-effort failure", func(t *testing.T) {
		r := newRouteRig(t)
		reader := installPresentationMeter(t, r.p)
		r.admin.createErr = errors.New("create failed")
		r.audit.failErr = errors.New("audit store down")
		r.audit.failAt = 2
		rec := r.do(http.MethodPost, tenantABase, map[string]any{"display_name": "New"}, r.fresh()...)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
		}
		points := auditFailurePointsForTest(t, reader)
		if points[true] != 0 || points[false] != 1 {
			t.Errorf("audit failure points = %v, want mandatory=false 1 and true 0", points)
		}
	})
}

type authRoute struct {
	name   string
	method string
	path   string
	body   any
	action authn.Action
	tenant string
	write  bool
	target string
}

func authorizationRoutes(t *testing.T, r *routeRig, platform bool) []authRoute {
	t.Helper()
	tenant := tenantA
	target := "svc-a"
	base := tenantABase
	action := authn.ActionTenantClientManage
	if platform {
		tenant = authn.SystemTenant
		target = "svc-sys"
		base = platformBase
	}
	secretID, _, err := r.p.CreateServiceSecret(context.Background(), authn.AccountID(target), "", "fixture", nil)
	if err != nil {
		t.Fatalf("creating a fixture secret: %v", err)
	}
	accountAction := action
	if platform {
		accountAction = authn.ActionClientManage
	}
	readAction := action
	if platform {
		readAction = authn.ActionAccountRead
	}
	accountBase := base + "/" + target
	return []authRoute{
		{"list", http.MethodGet, base, nil, readAction, tenant, false, ""},
		{"create", http.MethodPost, base, map[string]any{"display_name": "New"}, accountAction, tenant, true, ""},
		{"get", http.MethodGet, accountBase, nil, readAction, tenant, false, target},
		{"patch", http.MethodPatch, accountBase, map[string]any{"display_name": "Renamed"}, accountAction, tenant, true, target},
		{"delete", http.MethodDelete, accountBase, nil, accountAction, tenant, true, target},
		{"status", http.MethodPost, accountBase + "/status", map[string]any{"status": "disabled"}, accountAction, tenant, true, target},
		{"secrets list", http.MethodGet, accountBase + "/secrets", nil, readAction, tenant, false, target},
		{"secrets create", http.MethodPost, accountBase + "/secrets", map[string]any{"label": "new"}, accountAction, tenant, true, target},
		{"secrets revoke", http.MethodDelete, accountBase + "/secrets/" + secretID, nil, accountAction, tenant, true, target},
	}
}

func (r *routeRig) writeCounts() [6]int {
	r.t.Helper()
	var revoked int
	var n int64
	if err := r.handle.Table(tableSecrets).Where("revoked_at IS NOT NULL").Count(&n).Error; err != nil {
		r.t.Fatalf("counting revoked secrets: %v", err)
	}
	revoked = int(n)
	return [6]int{
		len(r.admin.creates), len(r.admin.renames), len(r.admin.statuses), len(r.admin.deletes),
		r.rowCount(tableSecrets, ""), revoked,
	}
}

func (r *routeRig) requireNoWrites(t *testing.T, before [6]int, what string) {
	t.Helper()
	after := r.writeCounts()
	if after != before {
		t.Errorf("%s changed writes from %v to %v", what, before, after)
	}
}

// TestAuthorizedDecisionsAndFields checks each group's route asks the Decider
// with the designed action and tenant and succeeds for an authorized caller.
func TestAuthorizedDecisionsAndFields(t *testing.T) {
	for _, platform := range []bool{true, false} {
		t.Run(map[bool]string{true: "platform", false: "tenant"}[platform], func(t *testing.T) {
			r := newRouteRig(t)
			for _, route := range authorizationRoutes(t, r, platform) {
				t.Run(route.name, func(t *testing.T) {
					fresh := newRouteRig(t)
					routes := authorizationRoutes(t, fresh, platform)
					var chosen authRoute
					for _, rt := range routes {
						if rt.name == route.name {
							chosen = rt
						}
					}
					fresh.decider.reset()
					fresh.audit.reset()
					rec := fresh.do(chosen.method, chosen.path, chosen.body, fresh.fresh()...)
					if rec.Code < 200 || rec.Code >= 300 {
						t.Fatalf("%s %s = %d, want success: %s", chosen.method, chosen.path, rec.Code, rec.Body.String())
					}
					if fresh.decider.count() != 1 {
						t.Fatalf("Decider called %d times, want 1", fresh.decider.count())
					}
					got := fresh.decider.decisions[0]
					if got.Action != chosen.action || got.Tenant != chosen.tenant {
						t.Errorf("Decision = action %q tenant %q, want %q and %q", got.Action, got.Tenant, chosen.action, chosen.tenant)
					}
				})
			}
		})
	}
}

// TestDeciderAndSignupDenialsCoverEveryRoute checks Decider false, error and
// panic refusals, the signup gate and signup-state failures over every route.
func TestDeciderAndSignupDenialsCoverEveryRoute(t *testing.T) {
	for _, platform := range []bool{true, false} {
		r := newRouteRig(t)
		routes := authorizationRoutes(t, r, platform)
		group := map[bool]string{true: "platform", false: "tenant"}[platform]
		for _, route := range routes {
			t.Run(group+" "+route.name+" decider false", func(t *testing.T) {
				r.decider.reset()
				r.decider.allow = false
				r.decider.err = nil
				r.decider.panics = false
				r.audit.reset()
				before := r.writeCounts()
				rec := r.do(route.method, route.path, route.body, r.fresh()...)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
				}
				assertProblem(t, rec, http.StatusForbidden, mount.CodeForbidden)
				if r.decider.count() != 1 {
					t.Errorf("Decider called %d times, want 1", r.decider.count())
				}
				if r.audit.calls != 0 {
					t.Errorf("a Decider refusal wrote audit")
				}
				r.requireNoWrites(t, before, "Decider false")
				r.decider.allow = true
			})
			for _, mode := range []string{"error", "panic"} {
				t.Run(group+" "+route.name+" decider "+mode, func(t *testing.T) {
					r.decider.reset()
					r.decider.allow = true
					r.decider.err = nil
					r.decider.panics = false
					if mode == "error" {
						r.decider.err = errors.New("decider down")
					} else {
						r.decider.panics = true
					}
					r.audit.reset()
					before := r.writeCounts()
					rec := r.do(route.method, route.path, route.body, r.fresh()...)
					if rec.Code != http.StatusServiceUnavailable {
						t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
					}
					assertProblem(t, rec, http.StatusServiceUnavailable, mount.CodeUnavailable)
					if r.decider.count() != 1 {
						t.Errorf("Decider called %d times, want 1", r.decider.count())
					}
					if r.audit.calls != 0 {
						t.Errorf("a Decider failure wrote audit")
					}
					r.requireNoWrites(t, before, "Decider "+mode)
					r.decider.err = nil
					r.decider.panics = false
				})
			}
			t.Run(group+" "+route.name+" signup pending", func(t *testing.T) {
				r.decider.reset()
				r.verifyPending()
				r.audit.reset()
				before := r.writeCounts()
				rec := r.do(route.method, route.path, route.body, r.fresh()...)
				if route.write {
					if rec.Code != http.StatusForbidden {
						t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
					}
					assertProblem(t, rec, http.StatusForbidden, mount.CodeContactRequired)
					if r.decider.count() != 0 {
						t.Errorf("Decider called %d times before the signup gate", r.decider.count())
					}
					r.requireNoWrites(t, before, "signup pending write")
				} else if rec.Code != http.StatusOK {
					t.Fatalf("read route status = %d, want 200: %s", rec.Code, rec.Body.String())
				}
				if r.audit.calls != 0 {
					t.Errorf("a refused signup write wrote audit")
				}
				r.verification.mu.Lock()
				delete(r.verification.states, routeAdminID)
				r.verification.mu.Unlock()
			})
			t.Run(group+" "+route.name+" signup state unavailable", func(t *testing.T) {
				r.decider.reset()
				r.verification.mu.Lock()
				r.verification.err = errors.New("directory down")
				r.verification.mu.Unlock()
				r.audit.reset()
				before := r.writeCounts()
				rec := r.do(route.method, route.path, route.body, r.fresh()...)
				if route.write {
					if rec.Code != http.StatusServiceUnavailable {
						t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
					}
					assertProblem(t, rec, http.StatusServiceUnavailable, mount.CodeUnavailable)
					if r.decider.count() != 0 {
						t.Errorf("Decider called %d times with unavailable signup state", r.decider.count())
					}
					r.requireNoWrites(t, before, "unavailable signup state")
				} else if rec.Code != http.StatusOK {
					t.Fatalf("read route status = %d, want 200: %s", rec.Code, rec.Body.String())
				}
				r.verification.mu.Lock()
				r.verification.err = nil
				r.verification.mu.Unlock()
			})
		}
	}
}

func (r *routeRig) verifyPending() {
	r.verification.mu.Lock()
	defer r.verification.mu.Unlock()
	if r.verification.states == nil {
		r.verification.states = map[authn.AccountID]authn.SignupStatus{}
	}
	r.verification.states[routeAdminID] = authn.SignupStatus{State: authn.SignupPending}
}

func assertProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	gotStatus, typ := problemDocument(t, rec)
	if gotStatus != status || typ != typePrefix+code {
		t.Errorf("problem = %d %q, want %d %q", gotStatus, typ, status, typePrefix+code)
	}
}

// TestPlatformHandlersRefuseImpersonationDirectly checks each platform account
// handler's own impersonation refusal without the gateway.
func TestPlatformHandlersRefuseImpersonationDirectly(t *testing.T) {
	r := newRouteRig(t)
	ctx := authntest.Context(t, context.Background(), r.impersonating()...)
	before := r.writeCounts()
	r.decider.reset()
	r.audit.reset()
	if _, err := r.p.handleAccountCreate(ctx, AuthnServiceAccountCreate{DisplayName: "x"}); err == nil || !isImpersonationFault(t, err) {
		t.Errorf("create under impersonation = %v, want 403 impersonation-restricted", err)
	}
	if _, err := r.p.handleAccountPatch(ctx, AuthnServiceAccountPatch{ID: "svc-sys", DisplayName: "x"}, nil); err == nil || !isImpersonationFault(t, err) {
		t.Errorf("patch under impersonation = %v, want 403 impersonation-restricted", err)
	}
	if _, err := r.p.handleAccountDelete(ctx, serviceAccountIDInput{ID: "svc-sys"}, nil); err == nil || !isImpersonationFault(t, err) {
		t.Errorf("delete under impersonation = %v, want 403 impersonation-restricted", err)
	}
	if _, err := r.p.handleAccountStatus(ctx, AuthnServiceAccountStatus{ID: "svc-sys", Status: "disabled"}, nil); err == nil || !isImpersonationFault(t, err) {
		t.Errorf("status under impersonation = %v, want 403 impersonation-restricted", err)
	}
	if r.decider.count() != 0 || r.audit.calls != 0 {
		t.Errorf("impersonation refusals called decider %d times and audit %d times", r.decider.count(), r.audit.calls)
	}
	r.requireNoWrites(t, before, "platform impersonation refusals")
}

func isImpersonationFault(t *testing.T, err error) bool {
	t.Helper()
	fault := faultDetails(t, err)
	return fault.Status == http.StatusForbidden && fault.Type == typePrefix+mount.CodeImpersonationRestricted
}

// TestIssuanceChecksExpiryAfterOwnershipDeciderAndStepUp checks the expiry and
// max-ttl checks run after ownership, the Decider and step-up, and step-up runs
// before the anti-escalation policy.
func TestIssuanceChecksExpiryAfterOwnershipDeciderAndStepUp(t *testing.T) {
	t.Run("absent account answers 404 before expiry", func(t *testing.T) {
		r := newRouteRig(t)
		r.settings.set(secretMaxTTLPath, time.Hour)
		r.decider.reset()
		rec := r.do(http.MethodPost, tenantABase+"/svc-absent/secrets", map[string]any{"label": "k"}, r.fresh()...)
		if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
			t.Fatalf("absent account = %d %q, want empty 404", rec.Code, rec.Body.String())
		}
		if r.decider.count() != 0 || r.audit.calls != 0 {
			t.Errorf("an absent account reached decider or audit")
		}
	})
	t.Run("decider refusal precedes expiry", func(t *testing.T) {
		r := newRouteRig(t)
		r.settings.set(secretMaxTTLPath, time.Hour)
		r.decider.allow = false
		r.decider.reset()
		rec := r.do(http.MethodPost, tenantABase+"/svc-a/secrets", map[string]any{"label": "k"}, r.fresh()...)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
		}
		if r.decider.count() != 1 || r.audit.calls != 0 {
			t.Errorf("decider calls=%d audit=%d, want one decider call and no audit", r.decider.count(), r.audit.calls)
		}
	})
	t.Run("step-up precedes policy and expiry", func(t *testing.T) {
		r := newRouteRig(t)
		r.settings.set(secretMaxTTLPath, time.Hour)
		r.policy.err = authn.ErrSecretEscalation
		opts := []authntest.Option{
			authntest.WithAccount(routeAdminID),
			authntest.WithMethods(authn.MethodPassword, authn.MethodTOTP),
			authntest.WithAssurance(authn.AssuranceMulti),
			authntest.WithAuthTime(r.clock.read().Add(-11 * time.Minute)),
		}
		rec := r.do(http.MethodPost, tenantABase+"/svc-a/secrets", map[string]any{"label": "k"}, opts...)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("stale issuance = %d, want 401: %s", rec.Code, rec.Body.String())
		}
		if len(r.policy.calls) != 0 || r.audit.calls != 0 {
			t.Errorf("stale issuance called policy %d times and audit %d times", len(r.policy.calls), r.audit.calls)
		}
	})
	t.Run("expiry refusal precedes policy", func(t *testing.T) {
		r := newRouteRig(t)
		r.settings.set(secretMaxTTLPath, time.Hour)
		rec := r.do(http.MethodPost, tenantABase+"/svc-a/secrets", map[string]any{"label": "k"}, r.fresh()...)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("missing expiry = %d, want 400: %s", rec.Code, rec.Body.String())
		}
		assertProblem(t, rec, http.StatusBadRequest, mount.CodeSecretExpiryRequired)
		if len(r.policy.calls) != 0 || r.audit.calls != 0 {
			t.Errorf("missing expiry called policy %d times and audit %d times", len(r.policy.calls), r.audit.calls)
		}
	})
}

// TestRevokeCleanupIncompleteAndStatusRefusals checks the revoke cleanup failure
// answer and retry, and that the status route refuses deleted and other values.
func TestRevokeCleanupIncompleteAndStatusRefusals(t *testing.T) {
	r := newRouteRig(t)
	secretID, _, err := r.p.CreateServiceSecret(context.Background(), "svc-a", "", "fixture", nil)
	if err != nil {
		t.Fatalf("creating fixture secret: %v", err)
	}
	r.sessions.revokeErr = errors.New("session store down")
	path := tenantABase + "/svc-a/secrets/" + secretID
	rec := r.do(http.MethodDelete, path, nil, r.fresh()...)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("cleanup failure status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	assertProblem(t, rec, http.StatusServiceUnavailable, mount.CodeUnavailable)
	entries := r.audit.list()
	if len(entries) != 2 || entries[0].Outcome != outcomeSuccess || entries[1].Outcome != outcomeFailed ||
		entries[0].Detail[detailActionID] == "" || entries[0].Detail[detailActionID] != entries[1].Detail[detailActionID] ||
		entries[0].Detail[detailSecretID] != secretID {
		t.Errorf("cleanup failure audits = %+v, want linked success and failed rows", entries)
	}
	row, found, err := r.p.secretRowByID(context.Background(), "svc-a", secretID)
	if err != nil || !found || row.RevokedAt == nil {
		t.Errorf("revoked row after cleanup failure: found=%v err=%v revoked=%v", found, err, row.RevokedAt)
	}
	r.sessions.revokeErr = nil
	rec = r.do(http.MethodDelete, path, nil, r.fresh()...)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("retry status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if len(r.sessions.revokes) < 2 {
		t.Errorf("RevokeCredential calls = %d, want the retry to call it again", len(r.sessions.revokes))
	}

	r.audit.reset()
	r.admin.statuses = nil
	rec = r.do(http.MethodPost, tenantABase+"/svc-a/status", map[string]any{"status": "deleted"}, r.fresh()...)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status deleted = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	assertProblem(t, rec, http.StatusBadRequest, mount.CodeBadRequest)
	if r.audit.calls != 0 || len(r.admin.statuses) != 0 {
		t.Errorf("status deleted wrote audit %d or status %d", r.audit.calls, len(r.admin.statuses))
	}
	if got := r.accounts.items["svc-a"].Status; got != authn.StatusActive {
		t.Errorf("status deleted changed the account to %v", got)
	}
}

// TestTenantNameFailureAfterWritesKeepsSuccessWithEmptyTenant checks that an
// unreadable tenant name after a committed write yields an empty tenant and a
// successful answer.
func TestTenantNameFailureAfterWritesKeepsSuccessWithEmptyTenant(t *testing.T) {
	r := newRouteRig(t)
	r.names.err = errors.New("roster down")
	rec := r.do(http.MethodPost, platformBase, map[string]any{"display_name": "Robot"}, r.fresh()...)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create with unreadable tenant name = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	created := decodeBody[AuthnServiceAccount](t, rec)
	if created.Tenant != "" {
		t.Errorf("created tenant = %q, want empty", created.Tenant)
	}
	if len(r.admin.creates) != 1 {
		t.Errorf("AccountAdmin.Create calls = %d, want 1", len(r.admin.creates))
	}
	rec = r.do(http.MethodPost, tenantABase+"/svc-a/status", map[string]any{"status": "disabled"}, r.fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("status with unreadable tenant name = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if view := decodeBody[AuthnServiceAccount](t, rec); view.Tenant != "" || view.Status != "disabled" {
		t.Errorf("status view = %+v, want empty tenant and disabled", view)
	}
	rec = r.do(http.MethodPatch, tenantABase+"/svc-a", map[string]any{"display_name": "Renamed"}, r.fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch with unreadable tenant name = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if view := decodeBody[AuthnServiceAccount](t, rec); view.Tenant != "" || view.DisplayName != "Renamed" {
		t.Errorf("patch view = %+v, want empty tenant and new name", view)
	}
	rec = r.do(http.MethodGet, tenantABase, nil, r.fresh()...)
	if rec.Code != http.StatusOK {
		t.Fatalf("list with unreadable tenant name = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	for _, entry := range decodeBody[AuthnServiceAccountPage](t, rec).Entries {
		if entry.Tenant != "" {
			t.Errorf("list entry %+v has tenant %q, want empty", entry, entry.Tenant)
		}
	}
}
