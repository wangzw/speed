package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/db/sqlite"
)

// TestE2EServiceAccountBoundToItsTenantGets404InAnotherTenant checks through
// the real gate and admission layer that an exchanged token and a directly
// presented secret of a service account bound to one tenant get 404 in another
// tenant, while an operator who may act there gets 200.
func TestE2EServiceAccountBoundToItsTenantGets404InAnotherTenant(t *testing.T) {
	t.Parallel()
	binary := e2eBinary(t)
	var operatorToken, serviceID, secret, configPath string
	_, ports := startServing(t, func(ports []int) *process {
		root := t.TempDir()
		configPath = filepath.Join(root, "e2e.yaml")
		config := "file://" + configPath
		base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
		body := e2eConfigBody(t, root, fmt.Sprintf("127.0.0.1:%d", ports[backendListener]),
			filepath.Join(root, "e2e.db"))
		body = replaceWorkloadBlock(t, body, e2eWorkloadAcmeSeedBlock, `    - name: acme
      admins:
        - member
    - name: globex
      admins:
        - operator@demo.test`)
		body = replaceWorkloadBlock(t, body,
			"    - key: \"authn.mfa.sensitive-min-age\"\n      value: \"1h\"",
			"    - key: \"authn.mfa.sensitive-min-age\"\n      value: \"1h\"\n"+
				"    - key: \"authn.session.check-ttl\"\n      value: \"60s\"")
		if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
			t.Fatalf("writing the case's configuration: %v", err)
		}
		seedE2E(t, binary, config)
		seedSecret := seedE2EOperatorFactors(t, configPath)
		first := startE2E(t, binary, config)
		if err := first.waitReadyErr(startLimit()); err != nil {
			if first.bindFailure() {
				return first
			}
			first.stop(t)
			t.Fatalf("starting the process: %v\n%s\n%s", err, first.output(), first.stderr())
		}
		operatorToken = signInWithTOTP(t, base, e2eOperatorUsername, e2eOperatorPassword, seedSecret)
		operatorHeaders := map[string]string{"Authorization": "Bearer " + operatorToken}
		serviceID = e2eCreatePlatformServiceAccount(t, base, operatorHeaders, "bound-service")
		secret = createRawServiceSecret(t, configPath, serviceID)
		return first
	})

	base := fmt.Sprintf("http://127.0.0.1:%d", ports[backendListener])
	operator := map[string]string{"Authorization": "Bearer " + operatorToken}
	client := &http.Client{Timeout: probeTimeout()}

	exchanged := exchangeServiceSecret(t, base, serviceID, secret)
	direct := send(t, client, http.MethodGet, base+"/api/v1/auth/me", nil,
		map[string]string{"Authorization": "Bearer " + secret})
	if direct.status != http.StatusOK {
		t.Fatalf("the presented secret answered %d:\n%s", direct.status, direct.body)
	}

	// The design allows one membership per service account and the membership API
	// refuses a second one. Write the forbidden second membership directly so the
	// admission layer's membership check passes and only the bound-tenant check
	// can answer 404.
	addRawMembership(t, configPath, "globex", serviceID)

	for name, token := range map[string]string{"exchanged token": exchanged, "presented secret": secret} {
		got := send(t, client, http.MethodGet, base+"/api/v1/tenants/globex/profile", nil,
			withTenant(map[string]string{"Authorization": "Bearer " + token}, "globex"))
		if got.status != http.StatusNotFound {
			t.Errorf("%s in globex answered %d, want 404:\n%s", name, got.status, got.body)
		}
	}
	allowed := send(t, client, http.MethodGet, base+"/api/v1/tenants/globex/profile", nil,
		withTenant(operator, "globex"))
	if allowed.status != http.StatusOK {
		t.Errorf("the operator in globex answered %d, want 200:\n%s", allowed.status, allowed.body)
	}
}

func createRawServiceSecret(t *testing.T, configPath, serviceID string) string {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("drawing the secret bytes: %v", err)
	}
	secret := "spd_cs_" + base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(secret))
	secretIDBytes := make([]byte, 16)
	if _, err := rand.Read(secretIDBytes); err != nil {
		t.Fatalf("drawing the secret identifier: %v", err)
	}
	secretID := "secret-" + hex.EncodeToString(secretIDBytes)
	dsn := filepath.Join(filepath.Dir(configPath), "e2e.db") + "?_pragma=busy_timeout(5000)"
	database, err := gorm.Open(sqlite.Dialector(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("opening the seeded database: %v", err)
	}
	if sqlDB, dbErr := database.DB(); dbErr == nil {
		defer func() { _ = sqlDB.Close() }()
	}
	err = database.WithContext(context.Background()).Exec(
		`INSERT INTO authn_service_secrets `+
			`(id, account_id, secret_hash, label, issued_by, created_at, expires_at, revoked_at, last_used_at) `+
			`VALUES (?, ?, ?, ?, ?, ?, NULL, NULL, NULL)`,
		secretID, serviceID, hex.EncodeToString(sum[:]), "bound-check", "", time.Now().UTC(),
	).Error
	if err != nil {
		t.Fatalf("storing the service secret: %v", err)
	}
	return secret
}

func addRawMembership(t *testing.T, configPath, tenantName, accountID string) {
	t.Helper()
	dsn := filepath.Join(filepath.Dir(configPath), "e2e.db") + "?_pragma=busy_timeout(5000)"
	database, err := gorm.Open(sqlite.Dialector(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("opening the seeded database: %v", err)
	}
	if sqlDB, dbErr := database.DB(); dbErr == nil {
		defer func() { _ = sqlDB.Close() }()
	}
	var tenantID string
	if lookupErr := database.WithContext(context.Background()).
		Raw(`SELECT id FROM tenants WHERE name = ?`, tenantName).Scan(&tenantID).Error; lookupErr != nil || tenantID == "" {
		t.Fatalf("reading the %q tenant identifier: %v", tenantName, lookupErr)
	}
	now := time.Now().UTC()
	err = database.WithContext(context.Background()).Exec(
		`INSERT INTO authn_memberships `+
			`(tenant_id, account_id, status, source, sso_exempt, created_at, updated_at) `+
			`VALUES (?, ?, 1, ?, 0, ?, ?)`,
		tenantID, accountID, "admin", now, now,
	).Error
	if err != nil {
		t.Fatalf("writing the raw %q membership for %s: %v", tenantName, accountID, err)
	}
}

func exchangeServiceSecret(t *testing.T, base, serviceID, secret string) string {
	t.Helper()
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {serviceID},
		"client_secret": {secret},
	}
	req, err := http.NewRequest(http.MethodPost, base+"/api/v1/auth/token", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("building the exchange request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := (&http.Client{Timeout: probeTimeout()}).Do(req)
	if err != nil {
		t.Fatalf("posting the exchange form: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("reading the exchange answer: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("the exchange answered %d:\n%s", res.StatusCode, body)
	}
	reply := decodeWorkloadReply(t, body)
	access, _ := reply["access_token"].(string)
	if access == "" {
		t.Fatalf("the exchange handed out no access token:\n%s", body)
	}
	return access
}
