package delivery

import (
	"errors"
	"reflect"
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestTenantOf checks that tenantOf returns the tenant of a context that has
// one and answers an error wrapping ErrNotFound, and no sentinel of the root
// package, for one that has none.
func TestTenantOf(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openDeliveryDatabase(t, e)

		got, err := tenantOf(database.enter(t, string(tablesTestTenant)))
		if err != nil || got != string(tablesTestTenant) {
			t.Errorf("tenantOf(a tenant context) = %q, %v, want %q", got, err, tablesTestTenant)
		}

		got, err = tenantOf(t.Context())
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("tenantOf(a context without a tenant) = %q, %v, want an error wrapping ErrNotFound", got, err)
		}
		if errors.Is(err, credential.ErrNotFound) {
			t.Errorf("the error %v wraps the root package's ErrNotFound", err)
		}
	})
}

// TestReadPlan checks readPlan against a database: no row and a row that never
// held a plan are not found, a written plan is returned decoded with its row,
// another tenant's row is never read, and a plan column that does not decode is
// an internal error.
func TestReadPlan(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openDeliveryDatabase(t, e)
		d, err := newDelivery(deps{DB: database.DB(), Dialect: database.Dialect()})
		if err != nil {
			t.Fatalf("newDelivery: %v", err)
		}
		tx := database.session(t)
		acme, globex := string(tablesTestTenant), string(tablesOtherTenant)
		env := credential.Holder{Kind: "sandbox", ID: "env-1"}

		row, p, found, err := d.readPlan(tx, acme, env)
		if err != nil || found || row.PlanVersion != 0 || row.ID != "" || !reflect.DeepEqual(p, Plan{}) {
			t.Errorf("no row: readPlan = %+v, %+v, %v, %v, want nothing found", row, p, found, err)
		}

		bare := tablesBarePlanRow(tablesTestTenant, env.Kind, env.ID)
		tablesMustCreate(t, database, "a row that never held a plan", &bare)
		row, p, found, err = d.readPlan(tx, acme, env)
		if err != nil || found || !reflect.DeepEqual(p, Plan{}) {
			t.Errorf("plan_version zero: readPlan = %+v, %v, %v, want not found", p, found, err)
		}
		if row.ID != env.ID {
			t.Errorf("plan_version zero: the row read is %+v, want the environment's row", row)
		}

		want := Plan{OnBehalfOf: "u1", Items: []Item{{Env: "TOKEN", Value: "${gh.token}"}}}
		text, err := encodePlan(want)
		if err != nil {
			t.Fatalf("encodePlan: %v", err)
		}
		written := tablesPlanRow(t, tablesTestTenant, "sandbox", "env-2")
		written.Plan, written.PlanVersion = text, 3
		tablesMustCreate(t, database, "a row with a plan", &written)
		row, p, found, err = d.readPlan(tx, acme, credential.Holder{Kind: "sandbox", ID: "env-2"})
		if err != nil || !found {
			t.Fatalf("a written plan: readPlan = %v, %v, want it found", found, err)
		}
		if !reflect.DeepEqual(p, want) {
			t.Errorf("plan = %+v, want %+v", p, want)
		}
		if row.PlanVersion != 3 || row.Kind != "sandbox" || row.LeaseHolder != "lease-1" {
			t.Errorf("row = %+v, want the row that holds the plan", row)
		}

		_, _, found, err = d.readPlan(tx, globex, credential.Holder{Kind: "sandbox", ID: "env-2"})
		if err != nil || found {
			t.Errorf("another tenant's environment: readPlan = %v, %v, want not found", found, err)
		}
		_, _, found, err = d.readPlan(database.DB().WithContext(database.enter(t, acme)),
			acme, credential.Holder{Kind: "sandbox", ID: "env-2"})
		if err != nil || !found {
			t.Errorf("inside the tenant: readPlan = %v, %v, want found", found, err)
		}

		broken := tablesPlanRow(t, tablesTestTenant, "sandbox", "env-3")
		broken.Plan, broken.PlanVersion = "not a plan", 1
		tablesMustCreate(t, database, "a row whose plan does not decode", &broken)
		_, _, found, err = d.readPlan(tx, acme, credential.Holder{Kind: "sandbox", ID: "env-3"})
		if err == nil || found {
			t.Fatalf("a plan that does not decode: readPlan = %v, %v, want an error", found, err)
		}
		for name, sentinel := range allSentinels() {
			if errors.Is(err, sentinel) {
				t.Errorf("the decode error wraps %s", name)
			}
		}
	})
}
