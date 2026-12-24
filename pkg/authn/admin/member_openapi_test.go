package admin

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestTheMemberRoutesDeclareTheServiceAccountMembershipRefusal(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Description string `json:"description"`
			Responses   map[string]struct {
				Description string `json:"description"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(adminTenantsFragment, &doc); err != nil {
		t.Fatalf("the tenant fragment is not JSON: %v", err)
	}
	list, ok := doc.Paths["/{tenant}/members"]["get"]
	if !ok {
		t.Fatal("the fragment declares no GET /{tenant}/members")
	}
	if !strings.Contains(list.Description, "user accounts only") {
		t.Errorf("the member list description reads %q, want it to say user accounts only", list.Description)
	}
	for _, c := range []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/{tenant}/members/{account}"},
		{http.MethodDelete, "/{tenant}/members/{account}"},
		{http.MethodPut, "/{tenant}/members/{account}/sso-exempt"},
	} {
		op, ok := doc.Paths[c.path][strings.ToLower(c.method)]
		if !ok {
			t.Errorf("the fragment declares no %s %s", c.method, c.path)
			continue
		}
		conflict, ok := op.Responses["409"]
		if !ok {
			t.Errorf("%s %s declares no 409", c.method, c.path)
			continue
		}
		if !strings.Contains(conflict.Description, "service-account-membership") {
			t.Errorf("the 409 of %s %s reads %q, want it to name service-account-membership", c.method, c.path, conflict.Description)
		}
	}
}
