package manager

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// The kinds the Update, Disable and Enable cases add to the Create kinds.
const (
	withdrawKindPerHolder = "withdraw-per-holder"
	withdrawKindShared    = "withdraw-shared"
	withdrawKindGone      = "withdraw-gone"
	withdrawSecretValue   = "withdraw-issued-value"
	withdrawSecretState   = "withdraw-original"
)

// withdrawTenant scopes the rows the cases write to tenant "acme".
var withdrawTenant = tenant.Model{TenantID: "acme"}

// withdrawManager builds a test manager that also declares a per-holder
// renewer kind and a shared-value renewer kind, and enters tenant "acme".
func withdrawManager(t *testing.T, e engine, opts ...testOption) (*testManager, context.Context) {
	t.Helper()
	all := append([]testOption{withKinds(
		renewerResource(withdrawKindPerHolder, newPerHolderRenewer()),
		renewerResource(withdrawKindShared, newSharedRenewer()),
	)}, opts...)
	tm, _ := createManager(t, e, all...)
	return tm, tm.enter(t, "acme")
}

// withdrawCreate stores a credential of kind through Create. The static kind
// takes its own fields, the others any.
func withdrawCreate(t *testing.T, tm *testManager, ctx context.Context, kind, name string) credential.Credential {
	t.Helper()
	spec := createStaticSpec(name)
	if kind != createKindStatic {
		spec = credential.Spec{
			Name: name, Kind: kind, Fields: map[string][]byte{"token": []byte(withdrawSecretState)},
		}
	}
	got, err := tm.m.Create(ctx, spec)
	if err != nil {
		t.Fatalf("Create %s: %v", name, err)
	}
	return got
}

// withdrawGoneRow stores a credential row whose kind no enabled module
// declares.
func withdrawGoneRow(t *testing.T, tm *testManager, id, name string) {
	t.Helper()
	fields, err := credentialEncodeFields(map[string][]byte{"token": []byte(withdrawSecretState)})
	if err != nil {
		t.Fatal(err)
	}
	row := tablesBareCredentialRow("acme", id, "", name)
	row.Kind, row.State, row.Fields = withdrawKindGone, string(credential.StateValid), fields
	tablesMustCreate(t, tm.database, "the row of a kind nobody declares", &row)
}

// withdrawUse stores a use of the credential by the holder under alias that
// holds a lease and, when value is not empty, the value issued to the holder.
func withdrawUse(t *testing.T, tm *testManager, h credential.Holder, alias, credentialID, value string) {
	t.Helper()
	withdrawUseIn(t, tm, withdrawTenant.TenantID, h, alias, credentialID, value)
}

// withdrawUseIn stores such a use in the tenant.
func withdrawUseIn(t *testing.T, tm *testManager, tenantID tenant.ID, h credential.Holder, alias, credentialID,
	value string,
) {
	t.Helper()
	row := useRow{
		TenantID:   tenantID,
		HolderKind: h.Kind, HolderID: h.ID, Alias: alias, CredentialID: credentialID, Version: 1,
		LeaseHolder: "lease-" + alias, LeaseUntil: new(tablesNow + 1000), Attempts: 2,
		NextAttemptAt: new(tablesNow + 50), LastError: "transient",
	}
	if value != "" {
		encoded, err := encodeObject("value", map[string][]byte{"access_token": []byte(value)})
		if err != nil {
			t.Fatal(err)
		}
		row.Value, row.ValueIssuedAt, row.ValueExpiresAt = encoded, new(tablesNow), new(tablesNow+60_000)
	}
	tablesMustCreate(t, tm.database, "the use "+alias+" of "+h.ID, &row)
}

// withdrawPriorRevocation stores a revocation row that a renewal left behind:
// a value that only waits to expire.
func withdrawPriorRevocation(t *testing.T, tm *testManager, id, credentialID string, h credential.Holder, alias string) {
	t.Helper()
	row := tablesRevocationRow(t)
	row.TenantID, row.ID, row.CredentialID = "acme", id, credentialID
	row.HolderKind, row.HolderID, row.Alias, row.MustRevoke = h.Kind, h.ID, alias, false
	tablesMustCreate(t, tm.database, "the revocation row "+id, &row)
}

// withdrawUses returns every use row of tenant "acme" ordered by holder and
// alias.
func withdrawUses(t *testing.T, tm *testManager) []useRow {
	t.Helper()
	var rows []useRow
	err := tm.database.session(t).Where("tenant_id = ?", "acme").Order("holder_kind, holder_id, alias").Find(&rows).Error
	if err != nil {
		t.Fatalf("reading the use rows: %v", err)
	}
	return rows
}

// withdrawRevocations returns every revocation row of tenant "acme" ordered by
// holder and alias.
func withdrawRevocations(t *testing.T, tm *testManager) []revocationRow {
	t.Helper()
	var rows []revocationRow
	err := tm.database.session(t).Where("tenant_id = ?", "acme").Order("holder_kind, holder_id, alias, id").Find(&rows).Error
	if err != nil {
		t.Fatalf("reading the revocation rows: %v", err)
	}
	return rows
}

// withdrawRow returns the credential row of tenant "acme" with the ID.
func withdrawRow(t *testing.T, tm *testManager, id string) credentialRow {
	t.Helper()
	row, ok := createRow(t, tm, "acme", id)
	if !ok {
		t.Fatalf("the credential %s has no row", id)
	}
	return row
}

var (
	withdrawHolderA = credential.Holder{Kind: "sandbox", ID: "sbx-a"}
	withdrawHolderB = credential.Holder{Kind: "sandbox", ID: "sbx-b"}
)

// TestWithdrawMovesValuesAndMarksAll checks, through Disable, that the value
// issued to each holder moves to the revocations table together with the
// original's state and is cleared from the use row, that no other column of
// the use row changes, and that every revocation row of the credential, one
// a renewal left behind included, is marked to be revoked while a row of
// another credential is not.
func TestWithdrawMovesValuesAndMarksAll(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		target := withdrawCreate(t, tm, ctx, withdrawKindPerHolder, "target")
		other := withdrawCreate(t, tm, ctx, withdrawKindPerHolder, "other")
		withdrawUse(t, tm, withdrawHolderA, "git", target.ID, withdrawSecretValue)
		withdrawUse(t, tm, withdrawHolderB, "git", target.ID, "")
		withdrawUse(t, tm, withdrawHolderB, "pull", other.ID, withdrawSecretValue)
		withdrawPriorRevocation(t, tm, "prior", target.ID, withdrawHolderA, "git")
		withdrawPriorRevocation(t, tm, "elsewhere", other.ID, withdrawHolderB, "pull")
		before := withdrawUses(t, tm)

		if err := tm.m.Disable(ctx, target.ID); err != nil {
			t.Fatalf("Disable: %v", err)
		}

		revocations := withdrawRevocations(t, tm)
		byID := map[string]revocationRow{}
		var moved []revocationRow
		for _, r := range revocations {
			byID[r.ID] = r
			if r.ID != "prior" && r.ID != "elsewhere" {
				moved = append(moved, r)
			}
		}
		if len(revocations) != 3 || len(moved) != 1 {
			t.Fatalf("the revocation rows are %+v, want the two stored and one moved value", revocations)
		}
		got := moved[0]
		if got.CredentialID != target.ID || got.HolderKind != withdrawHolderA.Kind || got.HolderID != withdrawHolderA.ID ||
			got.Alias != "git" || got.Kind != withdrawKindPerHolder || !got.MustRevoke || got.Attempts != 0 ||
			got.NextAttemptAt != nil || got.ID == "" {
			t.Errorf("the moved row is %+v, want holder %v alias git of %s, to be revoked", got, withdrawHolderA, target.ID)
		}
		if got.ValueExpiresAt == nil || *got.ValueExpiresAt != tablesNow+60_000 {
			t.Errorf("the moved row expires at %v, want the value's own deadline", got.ValueExpiresAt)
		}
		if !strings.Contains(got.Value, "access_token") || strings.Contains(got.Value, withdrawSecretState) {
			t.Errorf("the moved row carries the value %q, want the value issued to the holder", got.Value)
		}
		if !strings.Contains(got.State, "token") || strings.Contains(got.State, withdrawSecretValue) {
			t.Errorf("the moved row carries the state %q, want the original's fields", got.State)
		}
		if !byID["prior"].MustRevoke {
			t.Errorf("the value a renewal left behind is %+v, want it marked to be revoked", byID["prior"])
		}
		if byID["elsewhere"].MustRevoke {
			t.Errorf("the row of another credential is %+v, want it untouched", byID["elsewhere"])
		}

		after := withdrawUses(t, tm)
		if len(after) != len(before) {
			t.Fatalf("the use rows went from %d to %d", len(before), len(after))
		}
		for i, row := range after {
			want := before[i]
			if row.CredentialID == target.ID {
				want.Value, want.ValueIssuedAt, want.ValueExpiresAt = "", nil, nil
				want.LeaseHolder, want.LeaseUntil = "", nil
			}
			if !withdrawEqualUses(row, want) {
				t.Errorf("the use row %s/%s/%s is %+v, want %+v", row.HolderKind, row.HolderID, row.Alias, row, want)
			}
		}
	})
}

// withdrawEqualUses compares two use rows column by column.
func withdrawEqualUses(a, b useRow) bool {
	return a.TenantID == b.TenantID && a.HolderKind == b.HolderKind && a.HolderID == b.HolderID &&
		a.Alias == b.Alias && a.CredentialID == b.CredentialID && a.CredentialDeleted == b.CredentialDeleted &&
		a.Version == b.Version && a.Params == b.Params && a.HandedOut == b.HandedOut && a.Value == b.Value &&
		withdrawEqualInstants(a.ValueIssuedAt, b.ValueIssuedAt) && withdrawEqualInstants(a.ValueExpiresAt, b.ValueExpiresAt) &&
		a.LeaseHolder == b.LeaseHolder && withdrawEqualInstants(a.LeaseUntil, b.LeaseUntil) && a.Attempts == b.Attempts &&
		withdrawEqualInstants(a.NextAttemptAt, b.NextAttemptAt) && a.LastError == b.LastError &&
		a.FailureNotified == b.FailureNotified
}

func withdrawEqualInstants(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// TestWithdrawKindMissingFollowsValue checks that a credential whose kind no
// enabled module declares moves the values its use rows hold, and only those,
// because without the kind there is no telling whether it has a renewer.
func TestWithdrawKindMissingFollowsValue(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := withdrawManager(t, e)
		withdrawGoneRow(t, tm, "gone", "gone")
		withdrawUse(t, tm, withdrawHolderA, "git", "gone", withdrawSecretValue)
		withdrawUse(t, tm, withdrawHolderB, "git", "gone", "")

		if err := tm.m.Disable(ctx, "gone"); err != nil {
			t.Fatalf("Disable: %v", err)
		}

		revocations := withdrawRevocations(t, tm)
		if len(revocations) != 1 {
			t.Fatalf("the revocation rows are %+v, want one, for the use that held a value", revocations)
		}
		got := revocations[0]
		if got.HolderID != withdrawHolderA.ID || got.Kind != withdrawKindGone || !got.MustRevoke ||
			!strings.Contains(got.State, "token") {
			t.Errorf("the revocation row is %+v, want holder %s of kind %s to be revoked with the original's state",
				got, withdrawHolderA.ID, withdrawKindGone)
		}
		for _, row := range withdrawUses(t, tm) {
			if row.Value != "" || row.ValueIssuedAt != nil || row.ValueExpiresAt != nil || row.LeaseHolder != "" {
				t.Errorf("the use row %s is %+v, want its value and lease cleared", row.HolderID, row)
			}
		}
		if !slices.Equal(tm.revoker.revokeMarkedCalls.all(), []fakeRevokeCall{
			{Tenant: "acme", Selector: revokeSelector{credentialID: "gone"}},
		}) {
			t.Errorf("revokeMarked was called %+v, want once for the credential", tm.revoker.revokeMarkedCalls.all())
		}
	})
}
