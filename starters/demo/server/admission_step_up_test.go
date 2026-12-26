package main

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"
)

// TestAPasswordStepUpKeepsTheSessionExemptFromTheTenantMFARequirement holds that a session established
// before a tenant turned its multi-factor requirement on stays exempt after a step-up that proves the
// password alone.
func TestAPasswordStepUpKeepsTheSessionExemptFromTheTenantMFARequirement(t *testing.T) {
	t.Parallel()
	base, _ := seededServe(t, "")
	client := &http.Client{Timeout: probeTimeout()}
	operator := signIn(t, base, seedIdentifier, seedPassword)

	// The layer compares at whole seconds and holds a session of the write's own second to the requirement.
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))

	write := send(t, client, http.MethodPut,
		base+"/api/v1/tenants/"+demoTenant+"/settings/tenant.admission/require-mfa",
		map[string]any{"value": true},
		withTenant(map[string]string{"Authorization": "Bearer " + operator}, demoTenant))
	if write.status != http.StatusNoContent {
		t.Fatalf("turning the tenant's multi-factor requirement on answered %d, want 204:\n%s",
			write.status, write.body)
	}

	permissions := func(token string) response {
		return send(t, client, http.MethodGet, base+"/api/v1/authz/me/permissions", nil,
			withTenant(map[string]string{"Authorization": "Bearer " + token}, demoTenant))
	}
	if before := permissions(operator); before.status != http.StatusOK {
		t.Fatalf("the session established before the requirement was refused before any step-up: "+
			"the permission read answered %d, want 200:\n%s", before.status, before.body)
	}

	elevated := passwordStepUp(t, base, operator, seedIdentifier, seedPassword)

	if after := permissions(elevated); after.status != http.StatusOK {
		t.Fatalf("after a step-up that proved the password alone the permission read answered %d, want 200: "+
			"the step-up took a session established before the requirement out of its exemption:\n%s",
			after.status, after.body)
	}
}

// passwordStepUp runs a step-up of an account that holds no factor to the end, proving the password
// again, and answers with the access token the elevated session is issued.
func passwordStepUp(t *testing.T, base, token, identifier, password string) string {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("building a cookie jar: %v", err)
	}
	client := &http.Client{Timeout: probeTimeout(), Jar: jar}
	auth := map[string]string{"Authorization": "Bearer " + token}

	start := send(t, client, http.MethodPost, base+"/api/v1/auth/flows/authenticated",
		map[string]any{"purpose": "step-up", "method": "password"}, auth)
	if start.status != http.StatusOK {
		t.Fatalf("starting the step-up answered %d:\n%s", start.status, start.body)
	}
	flow := decodeE2EFlow(t, start.body)
	if flow.Next.Kind != "challenge" {
		t.Fatalf("the step-up started at kind %q, want the password prompt:\n%s", flow.Next.Kind, start.body)
	}

	proven := send(t, client, http.MethodPost, base+"/api/v1/auth/flows/answer", map[string]any{
		"seq":   flow.Seq,
		"step":  "answer",
		"input": map[string]string{"identifier": identifier, "password": password},
	}, auth)
	if proven.status != http.StatusOK {
		t.Fatalf("answering the step-up's password prompt answered %d:\n%s", proven.status, proven.body)
	}
	flow = decodeE2EFlow(t, proven.body)
	if flow.Next.Kind != "complete" {
		t.Fatalf("the password answer moved the step-up to kind %q, want a complete step:\n%s",
			flow.Next.Kind, proven.body)
	}

	done := send(t, client, http.MethodPost, base+"/api/v1/auth/flows/answer", map[string]any{
		"seq":  flow.Seq,
		"step": "complete",
	}, auth)
	if done.status != http.StatusOK {
		t.Fatalf("completing the step-up answered %d:\n%s", done.status, done.body)
	}
	var reply struct {
		State       string `json:"state"`
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(done.body, &reply); err != nil {
		t.Fatalf("the step-up's completion is not JSON: %v\n%s", err, done.body)
	}
	if reply.State != "elevated" || reply.AccessToken == "" {
		t.Fatalf("the step-up completed in state %q with no access token, want elevated with one:\n%s",
			reply.State, done.body)
	}
	return reply.AccessToken
}
