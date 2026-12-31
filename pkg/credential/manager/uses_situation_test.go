package manager

import (
	"testing"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// TestSituationOfTenantStates checks that the catalog's answer for a served,
// a disabled, a deleted and an unknown tenant becomes the tenant state, and
// that the tenant state takes its place in the order of the situations.
func TestSituationOfTenantStates(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm := newTestManager(t, e, withKinds(holdValidationKinds(newTestSigner())...))
		roster := tm.database.roster
		for _, id := range []string{"t-served", "t-disabled", "t-deleted"} {
			tm.enter(t, id)
		}
		if err := roster.SetStatus(t.Context(), "t-disabled", tenant.StatusDisabled); err != nil {
			t.Fatalf("disabling the tenant: %v", err)
		}
		if err := roster.Delete(t.Context(), "t-deleted"); err != nil {
			t.Fatalf("deleting the tenant: %v", err)
		}
		states := map[string]situationTenant{
			"t-served":   situationTenantServed,
			"t-disabled": situationTenantDisabled,
			"t-deleted":  situationTenantDeleted,
		}
		for id, want := range states {
			got, err := tm.m.situationTenantOf(t.Context(), id)
			if err != nil || got != want {
				t.Errorf("situationTenantOf(%s) = %v, %v, want %v, nil", id, got, err, want)
			}
		}
		if _, err := tm.m.situationTenantOf(t.Context(), "t-unknown"); err == nil {
			t.Error("situationTenantOf(an unknown tenant) = nil error, want an error")
		}

		valid := useCredentialRow("t-served", "c-1", "per-holder", credential.FormValue)
		invalid := useCredentialRow("t-served", "c-2", "per-holder", credential.FormValue)
		invalid.State = string(credential.StateInvalid)
		deleting := useCredentialRow("t-served", "c-3", "per-holder", credential.FormValue)
		deleting.Deleting = true
		disabled := useCredentialRow("t-served", "c-4", "per-holder", credential.FormValue)
		disabled.Disabled = true
		cases := []struct {
			name  string
			state situationTenant
			row   *credentialRow
			want  situation
		}{
			{"served valid", situationTenantServed, valid, situation{kind: situationIsValid}},
			{"served invalid", situationTenantServed, invalid, situation{kind: situationIsInvalid, reason: credential.ReasonInvalid}},
			{
				"disabled valid", situationTenantDisabled, valid,
				situation{kind: situationIsTenantDisabled, reason: credential.ReasonTenantDisabled},
			},
			{
				"disabled invalid", situationTenantDisabled, invalid,
				situation{kind: situationIsTenantDisabled, reason: credential.ReasonTenantDisabled},
			},
			{
				"disabled tenant, disabled credential", situationTenantDisabled, disabled,
				situation{kind: situationIsDisabled, reason: credential.ReasonDisabled},
			},
			{
				"disabled tenant, deleting credential", situationTenantDisabled, deleting,
				situation{kind: situationIsDeleting, reason: credential.ReasonDeleted},
			},
			{"deleted valid", situationTenantDeleted, valid, situation{kind: situationIsTenantDeleted}},
			{"deleted tenant, deleting credential", situationTenantDeleted, deleting, situation{kind: situationIsTenantDeleted}},
			{"deleted tenant, gone credential", situationTenantDeleted, nil, situation{kind: situationIsTenantDeleted}},
		}
		for _, c := range cases {
			if got := tm.m.situationOf(t.Context(), c.state, c.row, nil); got != c.want {
				t.Errorf("%s: situationOf = %+v, want %+v", c.name, got, c.want)
			}
		}
	})
}
