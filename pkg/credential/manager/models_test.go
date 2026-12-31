package manager

import (
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	tablesTestTenant  tenant.ID = "acme"
	tablesOtherTenant tenant.ID = "globex"
)

const (
	tablesSecretField    = "tables-secret-field"
	tablesSecretValue    = "tables-secret-value"
	tablesSecretFile     = "tables-secret-file"
	tablesSecretParam    = "tables-secret-param"
	tablesSecretState    = "tables-secret-state"
	tablesSecretVerifier = "tables-secret-verifier"
	tablesSecretDevice   = "tables-secret-device"
	tablesSecretUserCode = "tables-secret-usercode"
)

var tablesSentinels = []error{
	credential.ErrNotFound, credential.ErrInvalidUse, credential.ErrInvalidSpec, credential.ErrNameTaken,
	credential.ErrUnknownKind, credential.ErrNotPermitted, credential.ErrUnavailable, credential.ErrInUse,
	credential.ErrQuotaExceeded, credential.ErrAccountChange, credential.ErrUnsupported, credential.ErrPending,
	credential.ErrAuthFailed, credential.ErrUpstream, credential.ErrAddressNotAllowed, credential.ErrUnknownKey,
	credential.ErrRejected, credential.ErrBadParams,
}

const tablesNow int64 = 1_700_000_000_123

func tablesMustEncode(t *testing.T, text string, err error) string {
	t.Helper()
	if err != nil {
		t.Fatalf("encoding a column: %v", err)
	}
	return text
}

// tablesCredentialRow builds a credential row that fills every column,
// including the three encrypted ones.
func tablesCredentialRow(t *testing.T, tenantID tenant.ID, id, owner, name string) credentialRow {
	t.Helper()
	fields, err := encodeObject("fields", map[string][]byte{"token": []byte(tablesSecretField)})
	value, valueErr := encodeObject("value", map[string][]byte{"access_token": []byte(tablesSecretValue)})
	snapshot, snapshotErr := encodeSnapshot([]snapshotFile{{Path: "auth.json", Mode: 0o600, Content: []byte(tablesSecretFile)}})
	return credentialRow{
		TenantID:            tenantID,
		ID:                  id,
		OwnerUser:           owner,
		Name:                name,
		Kind:                "static",
		Form:                string(credential.FormValue),
		Provider:            "github",
		Version:             3,
		State:               string(credential.StateValid),
		InvalidReason:       "",
		Account:             "octocat",
		ExpiresAt:           new(tablesNow + 1000),
		Unattended:          true,
		Description:         "a credential",
		CreatedBy:           "admin",
		CreatedAt:           tablesNow,
		UpdatedAt:           tablesNow + 1,
		Disabled:            true,
		AccountDisabled:     true,
		MembershipSuspended: true,
		Deleting:            true,
		Fields:              tablesMustEncode(t, fields, err),
		Value:               tablesMustEncode(t, value, valueErr),
		ValueIssuedAt:       new(tablesNow + 2),
		ValueExpiresAt:      new(tablesNow + 3),
		Snapshot:            tablesMustEncode(t, snapshot, snapshotErr),
		ContentDigest:       "sha256:abc",
		ContentChangedAt:    new(tablesNow + 4),
		RunUID:              new(int64(1000)),
		RunGID:              new(int64(1001)),
		LeaseHolder:         "lease-1",
		LeaseUntil:          new(tablesNow + 5),
		RenewedAt:           new(tablesNow + 6),
		LastError:           "upstream",
		Attempts:            2,
		NextAttemptAt:       new(tablesNow + 7),
		FailureNotified:     true,
		ExpiryNotified:      new(tablesNow + 8),
	}
}

// tablesBareCredentialRow builds a credential row of only the required
// columns: every nullable column NULL and every encrypted column empty.
func tablesBareCredentialRow(tenantID tenant.ID, id, owner, name string) credentialRow {
	return credentialRow{
		TenantID: tenantID, ID: id, OwnerUser: owner, Name: name, Kind: "static",
		Form: string(credential.FormValue), State: string(credential.StateEmpty), Version: 1,
		CreatedAt: tablesNow, UpdatedAt: tablesNow,
	}
}

func tablesHolderRow() holderRow {
	return holderRow{
		TenantID: tablesTestTenant, Kind: "sandbox", ID: "sbx-1", Sequence: 9,
		OnBehalfOf: "alice", IdleAfter: -1, RunUID: new(int64(1000)), RunGID: new(int64(1001)),
	}
}

func tablesUseRow(t *testing.T) useRow {
	t.Helper()
	params, err := encodeObject("params", map[string]string{"scope": tablesSecretParam})
	value, valueErr := encodeObject("value", map[string][]byte{"access_token": []byte(tablesSecretValue)})
	return useRow{
		TenantID: tablesTestTenant, HolderKind: "sandbox", HolderID: "sbx-1", Alias: "git",
		CredentialID: "c1", CredentialDeleted: true, Version: 4, Params: tablesMustEncode(t, params, err),
		ParamsDigest: "sha256:p", RenewBefore: 0.25, HandedOut: true, RequestedAt: new(tablesNow),
		RenewedAt: new(tablesNow + 1), Value: tablesMustEncode(t, value, valueErr),
		ValueIssuedAt: new(tablesNow + 2), ValueExpiresAt: new(tablesNow + 3),
		LeaseHolder: "lease-2", LeaseUntil: new(tablesNow + 4), Attempts: 1,
		NextAttemptAt: new(tablesNow + 5), LastError: "bad-params", FailureNotified: true,
	}
}

func tablesRevocationRow(t *testing.T) revocationRow {
	t.Helper()
	state, err := encodeObject("state", map[string][]byte{"refresh_token": []byte(tablesSecretState)})
	value, valueErr := encodeObject("value", map[string][]byte{"access_token": []byte(tablesSecretValue)})
	return revocationRow{
		TenantID: tablesTestTenant, ID: "rev-1", CredentialID: "c1", HolderKind: "sandbox",
		HolderID: "sbx-1", Alias: "git", Kind: "oauth", State: tablesMustEncode(t, state, err),
		Value: tablesMustEncode(t, value, valueErr), ValueExpiresAt: new(tablesNow + 1),
		MustRevoke: true, Attempts: 3, NextAttemptAt: new(tablesNow + 2),
	}
}

func tablesAuthSessionRow(t *testing.T, tenantID tenant.ID, id string, digest *string) authSessionRow {
	t.Helper()
	scopes, err := encodeScopes([]string{"repo", "user"})
	return authSessionRow{
		TenantID: tenantID, ID: id, StateDigest: digest, Provider: "github",
		Flow: string(credential.FlowDevice), OwnerUser: "alice", Name: "login", Description: "d", CreatedBy: "alice",
		Scopes: tablesMustEncode(t, scopes, err), Unattended: true, NewID: "new-1", TargetCredential: "c9",
		Verifier: tablesSecretVerifier, DeviceCode: tablesSecretDevice, UserCode: tablesSecretUserCode,
		VerificationURL: "https://example.test/device", Status: string(credential.AuthPending), CredentialID: "c1",
		Reason: "", PollInterval: 5000, LastPolledAt: new(tablesNow), ClaimHolder: "claim-1",
		ClaimUntil: new(tablesNow + 1), ExpiresAt: tablesNow + 600_000,
	}
}

// tablesTake reads the one row of type T the handle's table holds.
func tablesTake[T any](tx *gorm.DB) (any, error) {
	var row T
	err := tx.Take(&row).Error
	return row, err
}

func tablesCreate(t *testing.T, database credentialDatabase, value any) error {
	t.Helper()
	return database.session(t).Create(value).Error
}

// tablesCreateRecorded inserts value and returns the errors of the statements
// that failed on the way together with the insert's own error.
func tablesCreateRecorded(t *testing.T, database credentialDatabase, value any) ([]error, error) {
	t.Helper()
	rec := &sqlErrorRecorder{}
	err := database.session(t).Session(&gorm.Session{Logger: rec}).Create(value).Error
	return rec.failures(), err
}

func tablesExpectDuplicate(t *testing.T, database credentialDatabase, what string, value any) {
	t.Helper()
	failed, err := tablesCreateRecorded(t, database, value)
	if !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Errorf("%s: %v, want a duplicate key", what, err)
	}
	if len(failed) != 1 || !errors.Is(failed[0], gorm.ErrDuplicatedKey) {
		t.Errorf("%s: the refused row failed %v, want one statement failing with gorm.ErrDuplicatedKey", what, failed)
	}
}

func tablesExpectCheckViolation(t *testing.T, database credentialDatabase, what string, value any) {
	t.Helper()
	failed, err := tablesCreateRecorded(t, database, value)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "check") {
		t.Errorf("%s: %v, want a check constraint violation", what, err)
	}
	if len(failed) != 1 {
		t.Errorf("%s: %d statements failed, want exactly the insert", what, len(failed))
	}
}

func tablesMustCreate(t *testing.T, database credentialDatabase, what string, value any) {
	t.Helper()
	if err := tablesCreate(t, database, value); err != nil {
		t.Fatalf("inserting %s: %v", what, err)
	}
}

// TestMigrationsApply checks that the migrations create the seven tables with
// exactly the expected columns and the named indexes, that each row model
// matches its table, and that the closed sets of form, state, flow and status
// are enforced.
func TestMigrationsApply(t *testing.T) {
	want := map[string][]string{
		credentialsTable: {
			"tenant_id", "id", "owner_user", "name", "kind", "form", "provider", "version", "state",
			"invalid_reason", "account", "expires_at", "unattended", "description", "created_by", "created_at",
			"updated_at", "disabled", "account_disabled", "membership_suspended", "deleting", "fields", "value",
			"value_issued_at", "value_expires_at", "snapshot", "content_digest", "content_changed_at", "run_uid",
			"run_gid", "lease_holder", "lease_until", "renewed_at", "last_error", "attempts", "next_attempt_at",
			"failure_notified", "expiry_notified",
		},
		holdersTable: {"tenant_id", "kind", "id", "sequence", "on_behalf_of", "idle_after", "run_uid", "run_gid"},
		usesTable: {
			"tenant_id", "holder_kind", "holder_id", "alias", "credential_id", "credential_deleted", "version",
			"params", "params_digest", "renew_before", "handed_out", "requested_at", "renewed_at", "value",
			"value_issued_at", "value_expires_at", "lease_holder", "lease_until", "attempts", "next_attempt_at",
			"last_error", "failure_notified",
		},
		revocationsTable: {
			"tenant_id", "id", "credential_id", "holder_kind", "holder_id", "alias", "kind", "state", "value",
			"value_expires_at", "must_revoke", "attempts", "next_attempt_at",
		},
		reclaimsTable: {"tenant_id", "credential_id", "recorded_at"},
		rootsTable:    {"singleton", "marker", "marker_written"},
		authSessionsTable: {
			"tenant_id", "id", "state_digest", "provider", "flow", "owner_user", "name", "description",
			"created_by", "scopes", "unattended", "new_id", "target_credential", "verifier", "device_code",
			"user_code", "verification_url", "status", "credential_id", "reason", "poll_interval",
			"last_polled_at", "claim_holder", "claim_until", "expires_at",
		},
	}
	models := map[string]any{
		credentialsTable: &credentialRow{}, holdersTable: &holderRow{}, usesTable: &useRow{},
		revocationsTable: &revocationRow{}, reclaimsTable: &reclaimRow{}, rootsTable: &rootRow{},
		authSessionsTable: &authSessionRow{},
	}
	indexes := map[string][]string{
		credentialsTable: {
			"credential_credentials_owner_name_idx", "credential_credentials_next_attempt_idx",
			"credential_credentials_expires_idx", "credential_credentials_deleting_idx",
		},
		usesTable: {
			"credential_uses_credential_idx", "credential_uses_next_attempt_idx", "credential_uses_requested_idx",
		},
		revocationsTable: {
			"credential_revocations_credential_idx", "credential_revocations_holder_idx",
			"credential_revocations_next_attempt_idx", "credential_revocations_must_revoke_idx",
		},
		authSessionsTable: {"credential_auth_sessions_state_digest_idx", "credential_auth_sessions_expires_idx"},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openCredentialDatabase(t, e)
		for table, columns := range want {
			got := columnNamesOf(t, database, table)
			slices.Sort(got)
			expected := slices.Clone(columns)
			slices.Sort(expected)
			if !slices.Equal(got, expected) {
				t.Errorf("table %s has the columns %v, want %v", table, got, expected)
			}

			stmt := &gorm.Statement{DB: database.DB()}
			if err := stmt.Parse(models[table]); err != nil {
				t.Fatalf("parsing the model of %s: %v", table, err)
			}
			modelColumns := slices.Clone(stmt.Schema.DBNames)
			slices.Sort(modelColumns)
			if !slices.Equal(modelColumns, expected) {
				t.Errorf("the model of %s maps the columns %v, want %v", table, modelColumns, expected)
			}
		}
		for table, names := range indexes {
			for _, name := range names {
				if !database.DB().Migrator().HasIndex(models[table], name) {
					t.Errorf("table %s has no index %s", table, name)
				}
			}
		}

		t.Run("closed sets", func(t *testing.T) {
			form := tablesBareCredentialRow(tablesTestTenant, "bad-form", "", "bad-form")
			form.Form = "file"
			tablesExpectCheckViolation(t, database, "a credential with an unknown form", &form)
			state := tablesBareCredentialRow(tablesTestTenant, "bad-state", "", "bad-state")
			state.State = "revoked"
			tablesExpectCheckViolation(t, database, "a credential with an unknown state", &state)
			flow := tablesAuthSessionRow(t, tablesTestTenant, "bad-flow", nil)
			flow.Flow = "implicit"
			tablesExpectCheckViolation(t, database, "a session with an unknown flow", &flow)
			status := tablesAuthSessionRow(t, tablesTestTenant, "bad-status", nil)
			status.Status = "cancelled"
			tablesExpectCheckViolation(t, database, "a session with an unknown status", &status)

			for _, f := range []credential.Form{credential.FormValue, credential.FormDirectory, credential.FormSigning} {
				for _, s := range []credential.State{credential.StateEmpty, credential.StateValid, credential.StateInvalid} {
					id := string(f) + "-" + string(s)
					row := tablesBareCredentialRow(tablesTestTenant, id, "", id)
					row.Form, row.State = string(f), string(s)
					tablesMustCreate(t, database, id, &row)
				}
			}
			for i, f := range []credential.Flow{credential.FlowCode, credential.FlowDevice} {
				for j, s := range []credential.AuthStatus{credential.AuthPending, credential.AuthCompleted, credential.AuthFailed} {
					row := tablesAuthSessionRow(t, tablesTestTenant, fmt.Sprintf("s-%d-%d", i, j), nil)
					row.Flow, row.Status = string(f), string(s)
					tablesMustCreate(t, database, row.ID, &row)
				}
			}
		})
	})
}

// TestRowCodecs checks that every row type round-trips through its table, that
// an absent value and an empty collection stay distinct after encoding, that
// byte values encode as base64 text, and that undecodable columns are internal
// errors.
func TestRowCodecs(t *testing.T) {
	t.Run("credential round trip", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			database := openCredentialDatabase(t, e)
			row := tablesCredentialRow(t, tablesTestTenant, "c1", "alice", "main")
			tablesMustCreate(t, database, "the credential row", &row)

			var stored credentialRow
			if err := database.session(t).Where("tenant_id = ? AND id = ?", tablesTestTenant, "c1").Take(&stored).Error; err != nil {
				t.Fatalf("reading the credential row: %v", err)
			}
			if !reflect.DeepEqual(stored, row) {
				t.Errorf("the credential row reads back as\n%+v\nwant\n%+v", stored, row)
			}

			fields, err := decodeObject[[]byte]("c1", "fields", stored.Fields)
			if err != nil || !reflect.DeepEqual(fields, map[string][]byte{"token": []byte(tablesSecretField)}) {
				t.Errorf("fields decode to %v, %v", fields, err)
			}
			value, err := decodeObject[[]byte]("c1", "value", stored.Value)
			if err != nil || !reflect.DeepEqual(value, map[string][]byte{"access_token": []byte(tablesSecretValue)}) {
				t.Errorf("value decodes to %v, %v", value, err)
			}
			files, err := decodeSnapshot("c1", stored.Snapshot)
			wantFiles := []snapshotFile{{Path: "auth.json", Mode: 0o600, Content: []byte(tablesSecretFile)}}
			if err != nil || !reflect.DeepEqual(files, wantFiles) {
				t.Errorf("snapshot decodes to %+v, %v", files, err)
			}

			bound := database.DB().WithContext(database.enter(t, string(tablesTestTenant)))
			var inTenant credentialRow
			if err = bound.Where("id = ?", "c1").Take(&inTenant).Error; err != nil {
				t.Errorf("reading the row from inside its tenant: %v", err)
			}
			other := database.DB().WithContext(database.enter(t, string(tablesOtherTenant)))
			var elsewhere credentialRow
			if err = other.Where("id = ?", "c1").Take(&elsewhere).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Errorf("reading the row from another tenant: %v, want gorm.ErrRecordNotFound", err)
			}
		})
	})

	t.Run("other rows round trip", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			database := openCredentialDatabase(t, e)
			holder := tablesHolderRow()
			use := tablesUseRow(t)
			revocation := tablesRevocationRow(t)
			reclaim := reclaimRow{TenantID: tablesTestTenant, CredentialID: "c1", RecordedAt: tablesNow}
			root := newRootRow("marker-1")
			session := tablesAuthSessionRow(t, tablesTestTenant, "as-1", new("digest-1"))
			bare := tablesBareCredentialRow(tablesTestTenant, "bare", "", "bare")
			roundTrips := []struct {
				name string
				row  any
				read func(tx *gorm.DB) (any, error)
			}{
				{"holder", &holder, tablesTake[holderRow]},
				{"use", &use, tablesTake[useRow]},
				{"revocation", &revocation, tablesTake[revocationRow]},
				{"reclaim", &reclaim, tablesTake[reclaimRow]},
				{"root", &root, tablesTake[rootRow]},
				{"auth session", &session, tablesTake[authSessionRow]},
				{"bare credential", &bare, tablesTake[credentialRow]},
			}
			for _, c := range roundTrips {
				tablesMustCreate(t, database, c.name, c.row)
				got, err := c.read(database.session(t))
				if err != nil {
					t.Errorf("reading the %s row: %v", c.name, err)
					continue
				}
				if want := reflect.ValueOf(c.row).Elem().Interface(); !reflect.DeepEqual(got, want) {
					t.Errorf("the %s row reads back as\n%+v\nwant\n%+v", c.name, got, want)
				}
			}

			var storedUse useRow
			if err := database.session(t).Take(&storedUse).Error; err != nil {
				t.Fatal(err)
			}
			params, err := decodeObject[string]("use", "params", storedUse.Params)
			if err != nil || !reflect.DeepEqual(params, map[string]string{"scope": tablesSecretParam}) {
				t.Errorf("params decode to %v, %v", params, err)
			}
			var storedSession authSessionRow
			if err = database.session(t).Take(&storedSession).Error; err != nil {
				t.Fatal(err)
			}
			scopes, err := decodeScopes("as-1", storedSession.Scopes)
			if err != nil || !slices.Equal(scopes, []string{"repo", "user"}) {
				t.Errorf("scopes decode to %v, %v", scopes, err)
			}
		})
	})

	t.Run("an absent value and an empty collection stay distinct", func(t *testing.T) {
		if text, err := encodeObject[[]byte]("fields", nil); err != nil || text != "" {
			t.Errorf("a nil map encodes as %q, %v; want the empty string", text, err)
		}
		empty, err := encodeObject("fields", map[string][]byte{})
		if err != nil || empty != "{}" {
			t.Errorf("an empty map encodes as %q, %v; want {}", empty, err)
		}
		if got, decodeErr := decodeObject[[]byte]("c", "fields", ""); decodeErr != nil || got != nil {
			t.Errorf("the empty string decodes to %#v, %v; want nil", got, decodeErr)
		}
		if got, decodeErr := decodeObject[[]byte]("c", "fields", empty); decodeErr != nil || got == nil || len(got) != 0 {
			t.Errorf("{} decodes to %#v, %v; want a non-nil empty map", got, decodeErr)
		}

		if text, snapshotErr := encodeSnapshot(nil); snapshotErr != nil || text != "" {
			t.Errorf("no snapshot encodes as %q, %v; want the empty string", text, snapshotErr)
		}
		emptySnapshot, err := encodeSnapshot([]snapshotFile{})
		if err != nil || emptySnapshot != "[]" {
			t.Errorf("the snapshot of an empty directory encodes as %q, %v; want []", emptySnapshot, err)
		}
		if got, decodeErr := decodeSnapshot("c", ""); decodeErr != nil || got != nil {
			t.Errorf("no snapshot decodes to %#v, %v; want nil", got, decodeErr)
		}
		if got, decodeErr := decodeSnapshot("c", emptySnapshot); decodeErr != nil || got == nil || len(got) != 0 {
			t.Errorf("[] decodes to %#v, %v; want a non-nil empty list", got, decodeErr)
		}

		forEachEngine(t, func(t *testing.T, e engine) {
			database := openCredentialDatabase(t, e)
			absent := tablesBareCredentialRow(tablesTestTenant, "absent", "", "absent")
			present := tablesBareCredentialRow(tablesTestTenant, "present", "", "present")
			present.Fields, present.Value, present.Snapshot = empty, empty, emptySnapshot
			tablesMustCreate(t, database, "the row without values", &absent)
			tablesMustCreate(t, database, "the row with empty collections", &present)

			read := func(id string) credentialRow {
				t.Helper()
				var stored credentialRow
				if takeErr := database.session(t).Where("tenant_id = ? AND id = ?", tablesTestTenant, id).Take(&stored).Error; takeErr != nil {
					t.Fatalf("reading %s: %v", id, takeErr)
				}
				return stored
			}
			if got := read("absent"); got.Fields != "" || got.Value != "" || got.Snapshot != "" {
				t.Errorf("the absent values read back as %q, %q and %q, want empty strings", got.Fields, got.Value, got.Snapshot)
			}
			if got := read("present"); got.Fields != "{}" || got.Value != "{}" || got.Snapshot != "[]" {
				t.Errorf("the empty collections read back as %q, %q and %q, want {}, {} and []", got.Fields, got.Value, got.Snapshot)
			}
		})
	})

	t.Run("byte values are base64 text", func(t *testing.T) {
		text, err := encodeObject("fields", map[string][]byte{"k": []byte("abc")})
		if err != nil || text != `{"k":"YWJj"}` {
			t.Errorf("a byte value encodes as %q, %v; want {\"k\":\"YWJj\"}", text, err)
		}
	})

	t.Run("scopes spell empty one way", func(t *testing.T) {
		nilText, nilErr := encodeScopes(nil)
		emptyText, emptyErr := encodeScopes([]string{})
		if nilErr != nil || emptyErr != nil || nilText != "[]" || emptyText != "[]" {
			t.Errorf("nil and empty scopes encode as %q and %q, %v, %v; want []", nilText, emptyText, nilErr, emptyErr)
		}
		if got, err := decodeScopes("s", "[]"); err != nil || got != nil {
			t.Errorf("[] decodes to %#v, %v; want nil", got, err)
		}
	})

	t.Run("a column that does not decode is an internal error", func(t *testing.T) {
		damaged := map[string]error{}
		_, damaged["fields: not json"] = decodeObject[[]byte]("c1", "fields", "{not json")
		_, damaged["fields: a list"] = decodeObject[[]byte]("c1", "fields", `["a"]`)
		_, damaged["fields: a number as bytes"] = decodeObject[[]byte]("c1", "fields", `{"k":1}`)
		_, damaged["params: a number as text"] = decodeObject[string]("u1", "params", `{"k":1}`)
		_, damaged["snapshot: not json"] = decodeSnapshot("c1", "{")
		_, damaged["snapshot: a path that is a number"] = decodeSnapshot("c1", `[{"path":1}]`)
		_, damaged["scopes: not a list"] = decodeScopes("as-1", `{}`)
		_, damaged["scopes: not json"] = decodeScopes("as-1", "x")
		for name, err := range damaged {
			if err == nil {
				t.Errorf("%s: the damaged column decoded", name)
				continue
			}
			for _, sentinel := range tablesSentinels {
				if errors.Is(err, sentinel) {
					t.Errorf("%s: the decode failure wraps the sentinel %v", name, sentinel)
				}
			}
		}
		if err := damaged["snapshot: not json"]; err == nil || !strings.Contains(err.Error(), "c1") || !strings.Contains(err.Error(), "snapshot") {
			t.Errorf("the decode failure does not name the row and column: %v", err)
		}
	})
}

// TestSecretColumnsEncrypted checks that the ten secret columns are stored as
// ciphertext that holds neither the plaintext nor its base64 form, read back
// intact, and refuse NULL, while the control columns stay plain.
func TestSecretColumnsEncrypted(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	cases := []struct {
		table, column string
		plain         []string
	}{
		{credentialsTable, "fields", []string{tablesSecretField, b64(tablesSecretField)}},
		{credentialsTable, "value", []string{tablesSecretValue, b64(tablesSecretValue)}},
		{credentialsTable, "snapshot", []string{tablesSecretFile, b64(tablesSecretFile)}},
		{usesTable, "params", []string{tablesSecretParam}},
		{usesTable, "value", []string{tablesSecretValue, b64(tablesSecretValue)}},
		{revocationsTable, "state", []string{tablesSecretState, b64(tablesSecretState)}},
		{revocationsTable, "value", []string{tablesSecretValue, b64(tablesSecretValue)}},
		{authSessionsTable, "verifier", []string{tablesSecretVerifier}},
		{authSessionsTable, "device_code", []string{tablesSecretDevice}},
		{authSessionsTable, "user_code", []string{tablesSecretUserCode}},
	}
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openCredentialDatabase(t, e)
		cred := tablesCredentialRow(t, tablesTestTenant, "c1", "alice", "main")
		use := tablesUseRow(t)
		revocation := tablesRevocationRow(t)
		session := tablesAuthSessionRow(t, tablesTestTenant, "as-1", new("digest-1"))
		for _, row := range []struct {
			name  string
			value any
		}{{"credential", &cred}, {"use", &use}, {"revocation", &revocation}, {"session", &session}} {
			tablesMustCreate(t, database, row.name, row.value)
		}

		raw := func(table, column string) string {
			t.Helper()
			var text string
			if err := database.session(t).Raw("SELECT " + column + " FROM " + table).Row().Scan(&text); err != nil {
				t.Fatalf("reading %s.%s raw: %v", table, column, err)
			}
			return text
		}
		for _, c := range cases {
			stored := raw(c.table, c.column)
			if stored == "" {
				t.Errorf("%s.%s holds an empty string, want ciphertext", c.table, c.column)
			}
			for _, plain := range c.plain {
				if strings.Contains(stored, plain) {
					t.Errorf("%s.%s holds the plaintext %q: %q", c.table, c.column, plain, stored)
				}
			}
			rec := &sqlErrorRecorder{}
			err := database.session(t).Session(&gorm.Session{Logger: rec}).
				Exec("UPDATE " + c.table + " SET " + c.column + " = NULL").Error
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), "null") || len(rec.failures()) != 1 {
				t.Errorf("%s.%s did not refuse NULL as a not-null violation: %v, %d failed statements", c.table, c.column, err, len(rec.failures()))
			}
		}
		if got := raw(credentialsTable, "name"); got != "main" {
			t.Errorf("credential_credentials.name holds %q, want the plain value", got)
		}
		if got := raw(usesTable, "credential_id"); got != "c1" {
			t.Errorf("credential_uses.credential_id holds %q, want the plain value", got)
		}

		var back authSessionRow
		if err := database.session(t).Take(&back).Error; err != nil {
			t.Fatal(err)
		}
		if back.Verifier != tablesSecretVerifier || back.DeviceCode != tablesSecretDevice || back.UserCode != tablesSecretUserCode {
			t.Errorf("the sealed session columns read back as %q, %q and %q", back.Verifier, back.DeviceCode, back.UserCode)
		}
		var backUse useRow
		if err := database.session(t).Take(&backUse).Error; err != nil {
			t.Fatal(err)
		}
		if got, err := decodeObject[string]("use", "params", backUse.Params); err != nil || got["scope"] != tablesSecretParam {
			t.Errorf("the sealed params read back as %v, %v", got, err)
		}
	})
}

// TestUniqueNamePerOwner checks that a credential name is unique within its
// tenant and owner, that the tenant-level owner, the empty string, is
// constrained the same way, and that another owner or another tenant may reuse
// the name.
func TestUniqueNamePerOwner(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openCredentialDatabase(t, e)
		insert := tablesBareCredentialRow
		first := insert(tablesTestTenant, "c1", "alice", "main")
		tablesMustCreate(t, database, "a user's credential", &first)
		tenantLevel := insert(tablesTestTenant, "c2", "", "main")
		tablesMustCreate(t, database, "a tenant-level credential of the same name", &tenantLevel)

		sameUser := insert(tablesTestTenant, "c3", "alice", "main")
		tablesExpectDuplicate(t, database, "a second credential of one user with one name", &sameUser)
		sameTenantLevel := insert(tablesTestTenant, "c4", "", "main")
		tablesExpectDuplicate(t, database, "a second tenant-level credential with one name", &sameTenantLevel)
		sameID := insert(tablesTestTenant, "c1", "bob", "other")
		tablesExpectDuplicate(t, database, "a second credential with one identifier", &sameID)

		for _, row := range []credentialRow{
			insert(tablesTestTenant, "c5", "bob", "main"),
			insert(tablesTestTenant, "c6", "alice", "second"),
			insert(tablesOtherTenant, "c1", "alice", "main"),
			insert(tablesOtherTenant, "c7", "", "main"),
		} {
			if err := tablesCreate(t, database, &row); err != nil {
				t.Errorf("%s/%s owned by %q named %q was refused: %v", row.TenantID, row.ID, row.OwnerUser, row.Name, err)
			}
		}
	})
}

// TestRootTableSingleRow checks that the root table holds at most one row: a
// second row and a key other than 1 are refused, and the marker row can be
// marked written.
func TestRootTableSingleRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openCredentialDatabase(t, e)
		root := newRootRow("marker-1")
		if root.Singleton != 1 || root.MarkerWritten {
			t.Fatalf("a new root row is %+v, want key 1 and the marker not written", root)
		}
		tablesMustCreate(t, database, "the root row", &root)

		second := newRootRow("marker-2")
		tablesExpectDuplicate(t, database, "a second root row", &second)
		for _, key := range []int64{0, 2, -1} {
			other := rootRow{Singleton: key, Marker: "marker-3"}
			tablesExpectCheckViolation(t, database, fmt.Sprintf("a root row with the key %d", key), &other)
		}

		if err := database.session(t).Model(&rootRow{}).Where("singleton = ?", 1).Update("marker_written", true).Error; err != nil {
			t.Fatalf("marking the marker written: %v", err)
		}
		var stored []rootRow
		if err := database.session(t).Find(&stored).Error; err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(stored, []rootRow{{Singleton: 1, Marker: "marker-1", MarkerWritten: true}}) {
			t.Errorf("the root table holds %+v, want the first marker, written", stored)
		}
	})
}

// TestAuthSessionStateDigestUnique checks that a state digest is unique within
// a tenant, that sessions without one, the device flow, never collide, and
// that another tenant may reuse a digest.
func TestAuthSessionStateDigestUnique(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openCredentialDatabase(t, e)
		first := tablesAuthSessionRow(t, tablesTestTenant, "s1", new("digest-1"))
		tablesMustCreate(t, database, "a session with a digest", &first)

		same := tablesAuthSessionRow(t, tablesTestTenant, "s2", new("digest-1"))
		tablesExpectDuplicate(t, database, "a second session with one digest", &same)
		sameID := tablesAuthSessionRow(t, tablesTestTenant, "s1", new("digest-9"))
		tablesExpectDuplicate(t, database, "a second session with one identifier", &sameID)

		for _, row := range []authSessionRow{
			tablesAuthSessionRow(t, tablesTestTenant, "s3", new("digest-2")),
			tablesAuthSessionRow(t, tablesTestTenant, "s4", nil),
			tablesAuthSessionRow(t, tablesTestTenant, "s5", nil),
			tablesAuthSessionRow(t, tablesOtherTenant, "s6", new("digest-1")),
			tablesAuthSessionRow(t, tablesOtherTenant, "s7", nil),
		} {
			if err := tablesCreate(t, database, &row); err != nil {
				t.Errorf("session %s/%s was refused: %v", row.TenantID, row.ID, err)
			}
		}

		var nulls int64
		if err := database.session(t).Model(&authSessionRow{}).Where("state_digest IS NULL").Count(&nulls).Error; err != nil || nulls != 3 {
			t.Errorf("%d sessions have no digest, %v; want 3", nulls, err)
		}
	})
}

// TestStatementsFor checks that statements exist only for known dialects, that
// PostgreSQL locks rows and SQLite does not, and that the database's clock
// expression yields epoch milliseconds.
func TestStatementsFor(t *testing.T) {
	t.Run("unknown dialect", func(t *testing.T) {
		if _, err := statementsFor(db.Dialect("mysql")); err == nil {
			t.Error("an unknown dialect got statements")
		}
	})
	t.Run("lock", func(t *testing.T) {
		pg, err := statementsFor(db.Postgres)
		if err != nil || pg.Lock != " FOR UPDATE" {
			t.Errorf("PostgreSQL: lock %q, err %v", pg.Lock, err)
		}
		lite, err := statementsFor(db.SQLite)
		if err != nil || lite.Lock != "" {
			t.Errorf("SQLite: lock %q, err %v", lite.Lock, err)
		}
	})
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openCredentialDatabase(t, e)
		stmts, err := statementsFor(database.Dialect())
		if err != nil {
			t.Fatal(err)
		}
		var now int64
		before := time.Now().UnixMilli()
		if err = database.session(t).Raw("SELECT " + stmts.Now).Row().Scan(&now); err != nil {
			t.Fatalf("evaluating Now: %v", err)
		}
		slack := coretest.Scale(time.Minute).Milliseconds()
		if now < before-slack || now > time.Now().UnixMilli()+slack {
			t.Errorf("Now = %d, which is not near the process clock %d", now, before)
		}
		if now < 1_600_000_000_000 {
			t.Errorf("Now = %d is not epoch milliseconds", now)
		}
	})
}

// TestCredentialViewHasNoSecret checks that a credential row's view carries
// the plain columns and the Unavailable it is given and nothing from the
// encrypted columns, and that the invalid reason shows only while invalid.
func TestCredentialViewHasNoSecret(t *testing.T) {
	row := tablesCredentialRow(t, tablesTestTenant, "c1", "alice", "main")
	row.Form = string(credential.FormSigning)
	row.State = string(credential.StateInvalid)
	row.InvalidReason = "rejected"

	got := row.view(credential.UnavailableKindMissing)
	at := func(ms int64) *time.Time { v := time.UnixMilli(ms).UTC(); return &v }
	want := credential.Credential{
		ID: "c1", Name: "main", Description: "a credential", Owner: credential.Owner{User: "alice"}, Kind: "static",
		Form: credential.FormSigning, Provider: "github", Version: 3, State: credential.StateInvalid, Unattended: true,
		Account: "octocat", ExpiresAt: at(tablesNow + 1000), CreatedBy: "admin", CreatedAt: *at(tablesNow),
		UpdatedAt: *at(tablesNow + 1), RenewedAt: at(tablesNow + 6), LastError: "upstream",
		InvalidReason: "rejected", Unavailable: credential.UnavailableKindMissing,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("view = %+v\nwant %+v", got, want)
	}

	shown := fmt.Sprintf("%#v", got)
	for _, secret := range []string{
		tablesSecretField, tablesSecretValue, tablesSecretFile,
		base64.StdEncoding.EncodeToString([]byte(tablesSecretField)),
		base64.StdEncoding.EncodeToString([]byte(tablesSecretValue)),
		base64.StdEncoding.EncodeToString([]byte(tablesSecretFile)),
		row.Fields, row.Value, row.Snapshot,
	} {
		if strings.Contains(shown, secret) {
			t.Errorf("the view carries the secret %q: %s", secret, shown)
		}
	}

	for _, u := range []credential.Unavailable{
		"", credential.UnavailableDisabled, credential.UnavailableAccountDisabled,
		credential.UnavailableMembershipSuspended, credential.UnavailableKindMissing, credential.UnavailableProviderMissing,
	} {
		if view := row.view(u); view.Unavailable != u {
			t.Errorf("view(%q) has Unavailable %q", u, view.Unavailable)
		}
	}

	row.State = string(credential.StateValid)
	if view := row.view(""); view.InvalidReason != "" {
		t.Errorf("a valid credential shows the stale invalid reason %q", view.InvalidReason)
	}

	bare := tablesBareCredentialRow(tablesTestTenant, "c2", "", "bare").view("")
	if bare.ExpiresAt != nil || bare.RenewedAt != nil || bare.Owner.User != "" {
		t.Errorf("a bare row views with ExpiresAt %v, RenewedAt %v and owner %q, want nil, nil and the tenant", bare.ExpiresAt, bare.RenewedAt, bare.Owner.User)
	}
}

// TestAuthSessionView checks that an authorization session's view carries the
// device-flow details and leaves State and URL empty, and that no verifier or
// device code reaches it.
func TestAuthSessionView(t *testing.T) {
	row := tablesAuthSessionRow(t, tablesTestTenant, "as-1", new("digest-1"))
	row.Status = string(credential.AuthFailed)
	row.Reason = "denied"

	got := row.view()
	want := credential.AuthSession{
		ID: "as-1", Owner: credential.Owner{User: "alice"}, Flow: credential.FlowDevice, Status: credential.AuthFailed,
		Credential: "c1", UserCode: tablesSecretUserCode, VerificationURL: "https://example.test/device",
		Interval: 5 * time.Second, ExpiresAt: time.UnixMilli(tablesNow + 600_000).UTC(), Reason: "denied",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("view = %+v\nwant %+v", got, want)
	}
	if got.State != "" || got.URL != "" {
		t.Errorf("the view has State %q and URL %q, want both empty", got.State, got.URL)
	}
	shown := fmt.Sprintf("%#v", got)
	for _, secret := range []string{tablesSecretVerifier, tablesSecretDevice, "digest-1"} {
		if strings.Contains(shown, secret) {
			t.Errorf("the view carries %q: %s", secret, shown)
		}
	}

	tenantOwned := tablesAuthSessionRow(t, tablesTestTenant, "as-2", nil)
	tenantOwned.OwnerUser = ""
	if view := tenantOwned.view(); view.Owner.User != "" {
		t.Errorf("a tenant-owned session views with the owner %q", view.Owner.User)
	}
}
