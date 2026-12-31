package manager

import (
	"testing"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// useHolderKey names one holder row across tenants.
type useHolderKey struct {
	Tenant string
	Kind   string
	ID     string
}

// useSeedHolder writes a holder row of tenantID with the given sequence. The
// tenant need not be registered.
func useSeedHolder(t *testing.T, tm *testManager, tenantID string, h credential.Holder, sequence int64) {
	t.Helper()
	row := holderRow{TenantID: tenant.ID(tenantID), Kind: h.Kind, ID: h.ID, Sequence: sequence}
	if err := tm.m.db.WithContext(tm.seeded(t)).Create(&row).Error; err != nil {
		t.Fatalf("seeding holder %s/%s of %s: %v", h.Kind, h.ID, tenantID, err)
	}
}

// useSeed writes each row as it is, across tenants.
func useSeed(t *testing.T, tm *testManager, rows ...any) {
	t.Helper()
	for _, row := range rows {
		if err := tm.m.db.WithContext(tm.seeded(t)).Create(row).Error; err != nil {
			t.Fatalf("seeding %T: %v", row, err)
		}
	}
}

// useCredentialRow builds a valid tenant-level credential row of tenantID,
// named after its ID, with no original and no value.
func useCredentialRow(tenantID, id, kind string, form credential.Form) *credentialRow {
	return &credentialRow{
		TenantID: tenant.ID(tenantID), ID: id, Name: id, Kind: kind, Form: string(form),
		Version: 1, State: string(credential.StateValid), CreatedAt: tablesNow, UpdatedAt: tablesNow,
	}
}

// useUseRow builds the use row of h in tenantID that points alias at
// credentialID, with no params and no value.
func useUseRow(tenantID string, h credential.Holder, alias, credentialID string) *useRow {
	return &useRow{
		TenantID: tenant.ID(tenantID), HolderKind: h.Kind, HolderID: h.ID, Alias: alias,
		CredentialID: credentialID, Version: 1,
	}
}

// useHolderSequences returns the sequence of every holder row of every tenant.
func useHolderSequences(t *testing.T, tm *testManager) map[useHolderKey]int64 {
	t.Helper()
	var rows []holderRow
	if err := tm.m.db.WithContext(tm.seeded(t)).Find(&rows).Error; err != nil {
		t.Fatalf("reading the holder rows: %v", err)
	}
	sequences := make(map[useHolderKey]int64, len(rows))
	for _, r := range rows {
		sequences[useHolderKey{Tenant: string(r.TenantID), Kind: r.Kind, ID: r.ID}] = r.Sequence
	}
	return sequences
}
