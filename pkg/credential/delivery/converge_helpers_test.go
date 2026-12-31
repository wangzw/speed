package delivery

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/helperwire"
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
	f.td.uses.setAlias(string(tablesTestTenant), convergeEnv, alias, fakeAlias{State: state})
}

// convergeValue builds a credential value.
func convergeValue(fields map[string]string, version int64, expiresAt *time.Time) credential.Value {
	v := credential.Value{Fields: make(map[string][]byte, len(fields)), Version: version, ExpiresAt: expiresAt}
	for k, s := range fields {
		v.Fields[k] = []byte(s)
	}
	return v
}

// stopAtWrites makes every carrier call that changes the environment answer
// ErrBusy, so that a convergence stops at its first write and leaves the table
// as step 4 made it.
func (f *convergeFixture) stopAtWrites() {
	busy := fmt.Errorf("%w: held by the test", ErrBusy)
	c := f.td.carrier
	c.writeFileFn = func(context.Context, string, string, fs.FileMode, []byte) error { return busy }
	c.removeFileFn = func(context.Context, string, string) error { return busy }
	c.placeDirFn = func(context.Context, string, credential.DirRef, string) error { return busy }
	c.placeSocketFn = func(context.Context, string, HelperTarget) error { return busy }
	c.removeSocketFn = func(context.Context, string, HelperTarget) error { return busy }
}

// fileDigest is the desired digest of a file of the default mode holding
// content.
func fileDigest(content string) string { return contentDigest(defaultFileMode, []byte(content)) }

// setRow writes values into the delivery row of convergeEnv at class and path.
func (f *convergeFixture) setRow(t *testing.T, class, path string, values map[string]any) {
	t.Helper()
	if err := f.td.database.session(t).Model(&deliveryRow{}).
		Where("tenant_id = ? AND kind = ? AND id = ? AND class = ? AND path = ?",
			tablesTestTenant, convergeEnv.Kind, convergeEnv.ID, class, path).
		Updates(values).Error; err != nil {
		t.Fatalf("updating the %s row at %s: %v", class, path, err)
	}
}

// setPlan writes values into the plan row of convergeEnv.
func (f *convergeFixture) setPlan(t *testing.T, values map[string]any) {
	t.Helper()
	if err := f.td.database.session(t).Model(&planRow{}).
		Where("tenant_id = ? AND kind = ? AND id = ?", tablesTestTenant, convergeEnv.Kind, convergeEnv.ID).
		Updates(values).Error; err != nil {
		t.Fatalf("updating the plan row: %v", err)
	}
}

// writtenPaths lists the paths of the default carrier's WriteFile calls in
// order.
func (f *convergeFixture) writtenPaths() []string {
	var out []string
	for _, call := range f.td.carrier.writeFileCalls.all() {
		out = append(out, call.Path)
	}
	return out
}

// removedPaths lists the paths of the default carrier's RemoveFile calls in
// order.
func (f *convergeFixture) removedPaths() []string {
	var out []string
	for _, call := range f.td.carrier.removeFileCalls.all() {
		out = append(out, call.Path)
	}
	return out
}

// failWrites makes WriteFile answer cause for the paths given and succeed for
// every other.
func (f *convergeFixture) failWrites(cause error, paths ...string) {
	f.td.carrier.writeFileFn = func(_ context.Context, _ string, path string, _ fs.FileMode, _ []byte) error {
		if slices.Contains(paths, path) {
			return cause
		}
		return nil
	}
}

// filesPlan is a plan of one file item per path, each rendering the token
// field of alias gh.
func filesPlan(paths ...string) Plan {
	var p Plan
	for _, path := range paths {
		p.Items = append(p.Items, Item{File: &FileTarget{Path: path}, Value: "${gh.token}"})
	}
	return p
}

// carrierCalls counts every call the default carrier recorded.
func (f *convergeFixture) carrierCalls() int { return carrierCallCount(f.td.carrier) }

// carrierCallCount counts every call c recorded.
func carrierCallCount(c *fakeCarrier) int {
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

// helperPrograms are the helper programs the helper fixtures configure. Their
// digests are not the programs' SHA-256, so a digest computed from the program
// instead of taken from the configuration shows.
var helperPrograms = map[string]string{"amd64": "program-amd64", "arm64": "program-arm64"}

// helperProgramDigest is the configured digest of the helper program of arch.
func helperProgramDigest(arch string) string { return "digest-" + arch }

// helperConfig configures a helper program for each architecture of
// helperPrograms.
func helperConfig() config {
	cfg := config{helpers: map[string][]byte{}, helperDigests: map[string]string{}}
	for arch, program := range helperPrograms {
		cfg.helpers[arch] = []byte(program)
		cfg.helperDigests[arch] = helperProgramDigest(arch)
	}
	return cfg
}

// convergeChannel is the channel the helper fixtures' carrier gives.
var convergeChannel = helperwire.Channel{Kind: "unix", Path: "/run/credential/channel.sock"}

// encodedChannel is the form in which a carrier gives ch.
func encodedChannel(t *testing.T, ch helperwire.Channel) []byte {
	t.Helper()
	b, err := helperwire.EncodeChannel(ch)
	if err != nil {
		t.Fatalf("encoding the channel %+v: %v", ch, err)
	}
	return b
}

// newHelperFixture is a convergence fixture configured with helperPrograms
// whose carrier reports the amd64 architecture and gives convergeChannel.
func newHelperFixture(t *testing.T, e engine, opts ...testOption) *convergeFixture {
	t.Helper()
	f := newConvergeFixture(t, e, append([]testOption{withConfig(helperConfig())}, opts...)...)
	f.td.carrier.Info.Arch = "amd64"
	f.td.carrier.Channel = encodedChannel(t, convergeChannel)
	return f
}

// helperTargetOf is a helper item at path of the protocol whose routes, one per
// alias, answer from that alias's token field; an ssh-agent item listens at
// /run/agent.sock.
func helperTargetOf(protocol, path string, aliases ...string) HelperTarget {
	h := HelperTarget{Path: path, Protocol: protocol}
	if protocol == protocolSSHAgent {
		h.Socket = "/run/agent.sock"
	}
	for i, alias := range aliases {
		h.Routes = append(h.Routes, Route{
			Host:  fmt.Sprintf("host-%d", i),
			Slots: map[string]string{protocols[protocol].slots[0]: "${" + alias + ".token}"},
		})
	}
	return h
}

// helperPlan is a plan of the helper items.
func helperPlan(helpers ...HelperTarget) Plan {
	var p Plan
	for _, h := range helpers {
		p.Items = append(p.Items, Item{Helper: &h})
	}
	return p
}

// tokenState is a value outcome whose only field, token, is s.
func tokenState(s string, version int64) credential.UseState {
	return credential.UseState{Outcome: credential.OutcomeValue, Value: convergeValue(map[string]string{"token": s}, version, nil)}
}

// noValueState is an outcome without a value, for the reason.
func noValueState(reason credential.Reason) credential.UseState {
	return credential.UseState{Outcome: credential.OutcomeNone, Reason: reason}
}

// setStates makes the core report states for the aliases of convergeEnv.
func (f *convergeFixture) setStates(states map[string]credential.UseState) {
	for alias, state := range states {
		f.setState(alias, state)
	}
}

// helperRows runs desiredHelpers over p and states with the fixture's carrier,
// as the convergence does under its lease.
func (f *convergeFixture) helperRows(p Plan, states map[string]credential.UseState) (map[rowKey]desiredRow, error) {
	c := &convergence{
		env: convergeEnv, carrier: f.td.carrier, info: f.td.carrier.Info,
		plan: p, snapshot: snapshotOf(states),
	}
	rows, err := f.engine.desiredHelpers(f.ctx, c)
	if err != nil {
		return nil, err
	}
	out := make(map[rowKey]desiredRow, len(rows))
	for _, r := range rows {
		out[rowKey{r.class, r.path}] = r
	}
	return out, nil
}

// desiredHelperRows is helperRows for a case that expects no error.
func (f *convergeFixture) desiredHelperRows(t *testing.T, p Plan, states map[string]credential.UseState) map[rowKey]desiredRow {
	t.Helper()
	rows, err := f.helperRows(p, states)
	if err != nil {
		t.Fatalf("desiredHelpers = %v", err)
	}
	return rows
}

// seedSocketRow inserts the signing socket row of the helper item at path.
func (f *convergeFixture) seedSocketRow(t *testing.T, path, socket, desired, written string) deliveryRow {
	t.Helper()
	row := tablesBareDeliveryRow(tablesTestTenant, convergeEnv.Kind, convergeEnv.ID, classSocket, path)
	row.Socket, row.DesiredDigest, row.WrittenDigest = socket, desired, written
	tablesMustCreate(t, f.td.database, "the socket row "+path, &row)
	return row
}
