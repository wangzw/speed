package delivery

import (
	"context"
	"io/fs"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// convergeEnv is the environment the convergence cases converge.
var convergeEnv = credential.Holder{Kind: fakeCarrierKind, ID: "env-1"}

// convergeFixture is a delivery with the real converger and a context of the
// tenant tablesTestTenant. Its forget records the environments it is given.
// When the case ends, Hold must never have been called.
type convergeFixture struct {
	td     *testDeliveries
	ctx    context.Context
	engine *convergeEngine
	forgot fakeCalls[Environment]
}

func newConvergeFixture(t *testing.T, e engine, opts ...testOption) *convergeFixture {
	t.Helper()
	td := newTestDeliveries(t, e, append([]testOption{withRealConstructors("newConverger")}, opts...)...)
	engine, ok := td.d.converger.(*convergeEngine)
	if !ok {
		t.Fatalf("the converger is %T, want *convergeEngine", td.d.converger)
	}
	f := &convergeFixture{td: td, ctx: td.enter(t, string(tablesTestTenant)), engine: engine}
	engine.forget = func(_ context.Context, env Environment) error {
		f.forgot.record(env)
		return nil
	}
	t.Cleanup(func() {
		if td.uses != nil {
			if n := td.uses.holdCalls.count(); n != 0 {
				t.Errorf("the convergence called Hold %d times, want never", n)
			}
		}
	})
	return f
}

// converge runs a convergence of convergeEnv in the fixture's tenant.
func (f *convergeFixture) converge(fg bool) error {
	return f.td.d.converger.converge(f.ctx, convergeEnv, fg)
}

// seedPlan inserts the plan row of convergeEnv holding p at plan_version 1,
// with dirs recorded and edit applied last.
func (f *convergeFixture) seedPlan(t *testing.T, p Plan, dirs []dirRecord, edit func(*planRow)) {
	t.Helper()
	row := tablesBarePlanRow(tablesTestTenant, convergeEnv.Kind, convergeEnv.ID)
	text, err := encodePlan(p)
	row.Plan = tablesMustEncode(t, text, err)
	encoded, err := encodeDirs(dirs)
	row.Dirs = tablesMustEncode(t, encoded, err)
	row.PlanVersion = 1
	if edit != nil {
		edit(&row)
	}
	tablesMustCreate(t, f.td.database, "the plan row", &row)
}

// seedRow inserts a delivery row of convergeEnv with the given digests.
func (f *convergeFixture) seedRow(t *testing.T, class, path, desired, written string, uncertain bool) deliveryRow {
	t.Helper()
	row := tablesBareDeliveryRow(tablesTestTenant, convergeEnv.Kind, convergeEnv.ID, class, path)
	row.DesiredDigest, row.WrittenDigest, row.Uncertain = desired, written, uncertain
	tablesMustCreate(t, f.td.database, "the delivery row "+path, &row)
	return row
}

// planRow reads the plan row of convergeEnv.
func (f *convergeFixture) planRow(t *testing.T) planRow {
	t.Helper()
	var row planRow
	if err := f.td.database.session(t).Where("tenant_id = ? AND kind = ? AND id = ?",
		tablesTestTenant, convergeEnv.Kind, convergeEnv.ID).Take(&row).Error; err != nil {
		t.Fatalf("reading the plan row: %v", err)
	}
	return row
}

// dirs reads the recorded directories of convergeEnv.
func (f *convergeFixture) dirs(t *testing.T) []dirRecord {
	t.Helper()
	dirs, err := decodeDirs("plan", f.planRow(t).Dirs)
	if err != nil {
		t.Fatal(err)
	}
	return dirs
}

// rows reads the delivery rows of env in tenantID, keyed by class and path.
func (f *convergeFixture) rows(t *testing.T, tenantID tenant.ID, env Environment) map[rowKey]deliveryRow {
	t.Helper()
	var rows []deliveryRow
	if err := f.td.database.session(t).Where("tenant_id = ? AND kind = ? AND id = ?", tenantID, env.Kind, env.ID).
		Find(&rows).Error; err != nil {
		t.Fatalf("reading the delivery rows of %s: %v", env.ID, err)
	}
	out := make(map[rowKey]deliveryRow, len(rows))
	for _, r := range rows {
		out[rowKey{r.Class, r.Path}] = r
	}
	return out
}

// fileRow reads the file row of convergeEnv at path, failing the case when
// there is none.
func (f *convergeFixture) fileRow(t *testing.T, path string) deliveryRow {
	t.Helper()
	row, ok := f.rows(t, tablesTestTenant, convergeEnv)[rowKey{classFile, path}]
	if !ok {
		t.Fatalf("there is no file row at %s", path)
	}
	return row
}

// setValue makes the core report a value of alias for convergeEnv.
func (f *convergeFixture) setValue(alias string, fields map[string]string, version int64, expiresAt *time.Time) {
	f.setState(alias, credential.UseState{Outcome: credential.OutcomeValue, Value: convergeValue(fields, version, expiresAt)})
}

// setState makes the core report state for alias of convergeEnv.
func (f *convergeFixture) setState(alias string, state credential.UseState) {
	f.td.uses.setAlias(convergeEnv, alias, fakeAlias{State: state})
}

// convergeValue builds a credential value.
func convergeValue(fields map[string]string, version int64, expiresAt *time.Time) credential.Value {
	v := credential.Value{Fields: make(map[string][]byte, len(fields)), Version: version, ExpiresAt: expiresAt}
	for k, s := range fields {
		v.Fields[k] = []byte(s)
	}
	return v
}

// carrierCalls counts every call the default carrier recorded.
func (f *convergeFixture) carrierCalls() int {
	c := f.td.carrier
	return c.statCalls.count() + c.writeFileCalls.count() + c.removeFileCalls.count() +
		c.declareDirCalls.count() + c.checkDirCalls.count() + c.placeDirCalls.count() +
		c.unplaceDirCalls.count() + c.socketAddressCalls.count() + c.placeSocketCalls.count() +
		c.removeSocketCalls.count() + c.helperChannelCalls.count()
}

// usesCalls counts the calls of the core's methods the convergence may make.
func (f *convergeFixture) usesCalls() int {
	u := f.td.uses
	return u.snapshotCalls.count() + u.refreshCalls.count() + u.directoryCalls.count() +
		u.valueCalls.count() + u.holdCalls.count()
}

// filePlan is a plan of one file item at path with template value.
func filePlan(path, value string, mode fs.FileMode) Plan {
	return Plan{Items: []Item{{File: &FileTarget{Path: path, Mode: mode}, Value: value}}}
}
