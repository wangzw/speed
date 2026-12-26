package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/vislake/speed/pkg/authz"
)

// TestTheSystemTenantIsRefusedItsLifecycleWrites holds that the demo assembly refuses deleting,
// disabling and transferring the platform's own tenant as a protected organization, and leaves
// the tenant active.
func TestTheSystemTenantIsRefusedItsLifecycleWrites(t *testing.T) {
	t.Parallel()
	dsn := filepath.Join(t.TempDir(), "demo.db")
	config := writeConfigWith(t, freePorts(t, listenerCount), dsn)
	if res := runCommand(t, config, "sqlite", seedCommand); res.err != nil {
		t.Fatalf("seed failed: %v\n%s", res.err, res.combined())
	}
	_, ports := startServing(t, func(ports []int) *process {
		return start(t, writeConfigWith(t, ports, dsn), "sqlite", serveCommand)
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
	client := &http.Client{Timeout: probeTimeout()}
	token := signIn(t, base, seedIdentifier, seedPassword)
	auth := map[string]string{"Authorization": "Bearer " + token}

	profile := send(t, client, http.MethodGet, base+"/api/v1/auth/me", nil, auth)
	if profile.status != http.StatusOK {
		t.Fatalf("reading the operator's profile answered %d:\n%s", profile.status, profile.body)
	}
	var who struct {
		AccountID string `json:"account_id"`
	}
	if err := json.Unmarshal(profile.body, &who); err != nil || who.AccountID == "" {
		t.Fatalf("reading the operator's account identifier: %v\n%s", err, profile.body)
	}

	const system = string(authz.PlatformDomain)
	writes := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"delete", http.MethodDelete, "/api/v1/system/tenants/" + system, nil},
		{
			"disable", http.MethodPost, "/api/v1/system/tenants/" + system + "/status",
			map[string]any{"status": "disabled"},
		},
		{
			"request transfer", http.MethodPost, "/api/v1/system/tenants/" + system + "/owner/requests",
			map[string]any{"account": who.AccountID},
		},
	}
	for _, write := range writes {
		t.Run(write.name, func(t *testing.T) {
			got := send(t, client, write.method, base+write.path, write.body, auth)
			if got.status != http.StatusForbidden {
				t.Fatalf("%s on the system tenant answered %d, want 403:\n%s",
					write.name, got.status, got.body)
			}
			var problem struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(got.body, &problem); err != nil {
				t.Fatalf("reading the refusal's problem details: %v\n%s", err, got.body)
			}
			if problem.Type != "urn:speed:tenant:protected" {
				t.Errorf("the refusal's problem type = %q, want urn:speed:tenant:protected", problem.Type)
			}
		})
	}

	read := send(t, client, http.MethodGet, base+"/api/v1/system/tenants/"+system, nil, auth)
	if read.status != http.StatusOK {
		t.Fatalf("reading the system tenant answered %d:\n%s", read.status, read.body)
	}
	var current struct {
		Tenant struct {
			Status string `json:"status"`
		} `json:"tenant"`
	}
	if err := json.Unmarshal(read.body, &current); err != nil {
		t.Fatalf("reading the system tenant: %v\n%s", err, read.body)
	}
	if current.Tenant.Status != "active" {
		t.Errorf("the system tenant's status = %q, want active", current.Tenant.Status)
	}
}

// TestTheSystemTenantIsMarkedInTheRoster holds that the demo roster marks the platform tenant
// with the system field and leaves the business tenant unmarked.
func TestTheSystemTenantIsMarkedInTheRoster(t *testing.T) {
	t.Parallel()
	dsn := filepath.Join(t.TempDir(), "demo.db")
	config := writeConfigWith(t, freePorts(t, listenerCount), dsn)
	if res := runCommand(t, config, "sqlite", seedCommand); res.err != nil {
		t.Fatalf("seed failed: %v\n%s", res.err, res.combined())
	}
	_, ports := startServing(t, func(ports []int) *process {
		return start(t, writeConfigWith(t, ports, dsn), "sqlite", serveCommand)
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
	client := &http.Client{Timeout: probeTimeout()}
	token := signIn(t, base, seedIdentifier, seedPassword)
	auth := map[string]string{"Authorization": "Bearer " + token}

	roster := send(t, client, http.MethodGet, base+"/api/v1/system/tenants", nil, auth)
	if roster.status != http.StatusOK {
		t.Fatalf("reading the roster answered %d:\n%s", roster.status, roster.body)
	}
	var listed struct {
		Tenants []struct {
			Name   string `json:"name"`
			System bool   `json:"system"`
		} `json:"tenants"`
	}
	if err := json.Unmarshal(roster.body, &listed); err != nil {
		t.Fatalf("reading the roster: %v\n%s", err, roster.body)
	}
	marked := map[string]bool{}
	seen := map[string]bool{}
	for _, row := range listed.Tenants {
		marked[row.Name] = row.System
		seen[row.Name] = true
	}
	if !seen[string(authz.PlatformDomain)] {
		t.Errorf("the roster does not carry the platform tenant: %s", roster.body)
	}
	if !marked[string(authz.PlatformDomain)] {
		t.Errorf("the roster does not mark the platform tenant: %s", roster.body)
	}
	if !seen[demoTenant] {
		t.Fatalf("the roster does not carry the business tenant %s: %s", demoTenant, roster.body)
	}
	if marked[demoTenant] {
		t.Errorf("the roster marks the business tenant %s as the platform tenant: %s", demoTenant, roster.body)
	}
}
