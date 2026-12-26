package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"path/filepath"
	"testing"
)

const browserUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

// signInWithUserAgent runs a password login to the end, carrying userAgent on
// both requests, and answers with the access token.
func signInWithUserAgent(t *testing.T, accountBase, identifier, password, userAgent string) string {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("building a cookie jar: %v", err)
	}
	client := &http.Client{Timeout: probeTimeout(), Jar: jar}
	headers := map[string]string{"User-Agent": userAgent}
	credentials := map[string]any{
		"method":   "password",
		"delivery": "token",
		"binding":  "cookie",
		"input":    map[string]string{"identifier": identifier, "password": password},
	}
	if res := send(t, client, http.MethodPost, accountBase+"/api/v1/auth/flows", credentials, headers); res.status != http.StatusOK {
		t.Fatalf("starting the login flow answered %d: %s", res.status, res.body)
	}
	answer := send(t, client, http.MethodPost, accountBase+"/api/v1/auth/flows/answer",
		map[string]string{"step": "complete"}, headers)
	if answer.status != http.StatusOK {
		t.Fatalf("completing the login flow answered %d: %s", answer.status, answer.body)
	}
	var token struct {
		AccessToken string `json:"access_token"`
	}
	if err = json.Unmarshal(answer.body, &token); err != nil {
		t.Fatalf("reading the login's answer: %v\n%s", err, answer.body)
	}
	if token.AccessToken == "" {
		t.Fatalf("the login answered no access token: %s", answer.body)
	}
	return token.AccessToken
}

// TestAdminSessionViewCarriesTheDeviceAndAddressOfTheLogin holds that a session
// opened from a known browser reaches the management view with the user agent
// and address that were recorded when it was created.
func TestAdminSessionViewCarriesTheDeviceAndAddressOfTheLogin(t *testing.T) {
	t.Parallel()
	dsn := filepath.Join(t.TempDir(), "admin-sessions.db")
	config := writeConfigWith(t, freePorts(t, listenerCount), dsn)
	if res := runCommand(t, config, "sqlite", seedCommand); res.err != nil {
		t.Fatalf("seed failed: %v\n%s", res.err, res.combined())
	}
	_, ports := startServing(t, func(ports []int) *process {
		return start(t, writeConfigWith(t, ports, dsn), "sqlite", serveCommand)
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
	token := signInWithUserAgent(t, base, seedIdentifier, seedPassword, browserUserAgent)
	auth := map[string]string{"Authorization": "Bearer " + token}
	client := &http.Client{Timeout: probeTimeout()}

	profile := send(t, client, http.MethodGet, base+"/api/v1/auth/me", nil, auth)
	if profile.status != http.StatusOK {
		t.Fatalf("reading the operator's profile answered %d: %s", profile.status, profile.body)
	}
	var who struct {
		AccountID string `json:"account_id"`
	}
	if err := json.Unmarshal(profile.body, &who); err != nil || who.AccountID == "" {
		t.Fatalf("reading the operator's account identifier: %v\n%s", err, profile.body)
	}

	listed := send(t, client, http.MethodGet,
		base+"/api/v1/system/auth/accounts/"+who.AccountID+"/sessions", nil, auth)
	if listed.status != http.StatusOK {
		t.Fatalf("listing the operator's sessions answered %d: %s", listed.status, listed.body)
	}
	var page struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(listed.body, &page); err != nil {
		t.Fatalf("the session list is not JSON: %v\n%s", err, listed.body)
	}
	var current map[string]any
	for _, row := range page.Sessions {
		if mark, _ := row["current"].(bool); mark {
			current = row
			break
		}
	}
	if current == nil {
		t.Fatalf("the management view lists no current session of the caller:\n%s", listed.body)
	}
	if got := current["user_agent"]; got != browserUserAgent {
		t.Errorf("the current session's user_agent = %v, want %q", got, browserUserAgent)
	}
	if got := current["client_ip"]; got != "127.0.0.1" {
		t.Errorf("the current session's client_ip = %v, want 127.0.0.1", got)
	}
}
