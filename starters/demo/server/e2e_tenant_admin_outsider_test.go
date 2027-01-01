package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const (
	e2eUnknownTenant  = "no-such-org"
	e2eAuthzForbidden = "urn:speed:authz:forbidden"
	e2eAuthnForbidden = "urn:speed:authn:forbidden"
)

// TestE2EAPlatformAdministratorOutsideTheTenantIsForbiddenItsManagement holds that a platform
// administrator who is not a member enters the tenant by the platform grant and is answered 403
// forbidden by the management routes of each module, while an outsider holding no platform grant gets
// the answer of a tenant that does not exist and the tenant's administrator is served.
func TestE2EAPlatformAdministratorOutsideTheTenantIsForbiddenItsManagement(t *testing.T) {
	t.Parallel()
	s := e2eOutsidersServer(t)
	for _, route := range []struct {
		method    string
		path      string
		body      any
		forbidden string
	}{
		{http.MethodGet, "/roles", nil, e2eAuthzForbidden},
		{http.MethodGet, "/permissions", nil, e2eAuthzForbidden},
		{http.MethodGet, "/bindings", nil, e2eAuthzForbidden},
		{http.MethodPut, "/roles/auditor", map[string]any{"description": "reads the books"}, e2eAuthzForbidden},
		{http.MethodGet, "/settings", nil, e2eAuthzForbidden},
		{http.MethodGet, "/profile", nil, e2eAuthzForbidden},
		{http.MethodGet, "/members", nil, e2eAuthnForbidden},
		{http.MethodGet, "/invitations", nil, e2eAuthnForbidden},
		{http.MethodGet, "/sso/providers", nil, e2eAuthnForbidden},
		{http.MethodGet, "/service-accounts", nil, e2eAuthnForbidden},
	} {
		t.Run(route.method+strings.ReplaceAll(route.path, "/", "_"), func(t *testing.T) {
			what := route.method + " " + route.path
			e2eAssertForbidden(t, s.call(t, s.operator, route.method, e2eTargetTenant, route.path, route.body),
				route.forbidden, what+" by the platform administrator outside "+e2eTargetTenant)
			s.assertInaccessible(t, route.method, route.path, route.body,
				what+" by an outsider holding no platform grant")
			if route.method != http.MethodGet {
				return
			}
			if served := s.call(t, s.member, route.method, e2eTargetTenant, route.path, route.body); served.status != http.StatusOK {
				t.Errorf("%s by the tenant's administrator answered %d, want 200:\n%s", what, served.status, served.body)
			}
		})
	}
}

// TestE2EAPlatformAdministratorOutsideTheTenantIsForbiddenAMemberRemoval holds that removing a member
// is answered 403 forbidden to a platform administrator outside the tenant and the tenant-inaccessible
// answer to an outsider holding no platform grant, both leaving the membership in place, while the
// tenant's administrator removes it from the member list.
func TestE2EAPlatformAdministratorOutsideTheTenantIsForbiddenAMemberRemoval(t *testing.T) {
	t.Parallel()
	s := e2eOutsidersServer(t)
	colleague := e2eCreateAccount(t, s.base, s.operator, "colleague")
	path := "/members/" + colleague
	if joined := s.call(t, s.member, http.MethodPut, e2eTargetTenant, path, map[string]any{"active": true}); joined.status != http.StatusNoContent {
		t.Fatalf("the tenant's administrator could not add the colleague: %d\n%s", joined.status, joined.body)
	}

	e2eAssertForbidden(t, s.call(t, s.operator, http.MethodDelete, e2eTargetTenant, path, nil),
		e2eAuthnForbidden, "the removal by the platform administrator outside "+e2eTargetTenant)
	s.assertInaccessible(t, http.MethodDelete, path, nil, "the removal by an outsider holding no platform grant")
	if listed, active := s.memberState(t, colleague); !listed || !active {
		t.Fatalf("after the refused removals the colleague is listed %v and active %v in %s, want an "+
			"active member", listed, active, e2eTargetTenant)
	}

	if removed := s.call(t, s.member, http.MethodDelete, e2eTargetTenant, path, nil); removed.status != http.StatusNoContent {
		t.Fatalf("the removal by the tenant's administrator answered %d, want 204:\n%s", removed.status, removed.body)
	}
	if listed, active := s.memberState(t, colleague); listed {
		t.Errorf("the member list of %s still holds the colleague (active %v) after its administrator "+
			"removed it", e2eTargetTenant, active)
	}
}

type e2eOutsiders struct {
	base                       string
	client                     *http.Client
	operator, member, stranger map[string]string
}

func e2eOutsidersServer(t *testing.T) e2eOutsiders {
	t.Helper()
	base, operator := e2eRecordsServer(t)
	s := e2eOutsiders{
		base:     base,
		client:   &http.Client{Timeout: probeTimeout()},
		operator: map[string]string{"Authorization": "Bearer " + operator},
		member:   map[string]string{"Authorization": "Bearer " + signIn(t, base, e2eTargetIdentifier, e2eTargetPassword)},
	}
	e2eCreateAccount(t, base, s.operator, "stranger")
	s.stranger = map[string]string{"Authorization": "Bearer " + signIn(t, base, "stranger", "outsider-dev-secret")}
	return s
}

func (s e2eOutsiders) call(t *testing.T, headers map[string]string, method, tenant, path string, body any) rawResponse {
	t.Helper()
	url := s.base + "/api/v1/tenants/" + tenant + path
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encoding the body of %s %s: %v", method, url, err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("building %s %s: %v", method, url, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range withTenant(headers, tenant) {
		req.Header.Set(name, value)
	}
	res, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = res.Body.Close() }()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading the body of %s %s: %v", method, url, err)
	}
	return rawResponse{status: res.StatusCode, header: res.Header, body: answer}
}

func (s e2eOutsiders) assertInaccessible(t *testing.T, method, path string, body any, what string) {
	t.Helper()
	absent := s.call(t, s.stranger, method, e2eUnknownTenant, path, body)
	if absent.status != http.StatusNotFound {
		t.Fatalf("%s on a tenant that does not exist answered %d, want 404:\n%s", what, absent.status, absent.body)
	}
	sameExceptDate(t, what+", against the same request on a tenant that does not exist",
		absent, s.call(t, s.stranger, method, e2eTargetTenant, path, body))
}

func (s e2eOutsiders) memberState(t *testing.T, account string) (listed, active bool) {
	t.Helper()
	page := s.call(t, s.member, http.MethodGet, e2eTargetTenant, "/members", nil)
	if page.status != http.StatusOK {
		t.Fatalf("listing the members of %s answered %d:\n%s", e2eTargetTenant, page.status, page.body)
	}
	var decoded struct {
		Members []struct {
			Account string `json:"account"`
			Active  bool   `json:"active"`
		} `json:"members"`
	}
	if err := json.Unmarshal(page.body, &decoded); err != nil {
		t.Fatalf("the member page is not JSON: %v\n%s", err, page.body)
	}
	for _, member := range decoded.Members {
		if member.Account == account {
			return true, member.Active
		}
	}
	return false, false
}

func e2eAssertForbidden(t *testing.T, got rawResponse, problemType, what string) {
	t.Helper()
	var problem struct {
		Type   string `json:"type"`
		Status int    `json:"status"`
	}
	if got.status != http.StatusForbidden || json.Unmarshal(got.body, &problem) != nil ||
		problem.Type != problemType || problem.Status != http.StatusForbidden {
		t.Errorf("%s answered %d:\n%s\nwant 403 %s", what, got.status, got.body, problemType)
	}
}
