package delivery

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
)

// applyTenant is the tenant the Apply cases enter, and applyEnv the
// environment they apply to, of the default fake carrier's kind.
const applyTenant = "tenant-one"

var applyEnv = Environment{Kind: fakeCarrierKind, ID: "env-apply"}

// applyDeliveries builds a delivery on engine e like prepareDeliveries, with a
// running environment that can host helpers of the configured architecture,
// and enters applyTenant.
func applyDeliveries(t *testing.T, e engine, opts ...testOption) (*testDeliveries, context.Context) {
	t.Helper()
	opts = append([]testOption{withConfig(prepareHelperConfig())}, opts...)
	td := newTestDeliveries(t, e, opts...)
	scriptPlanCredentials(td.creds)
	td.uses.previewFn = previewDirs
	td.carrier.Info = CarrierInfo{Running: true, Arch: "amd64", Helper: true, Root: fakeCarrierRoot}
	return td, td.enter(t, applyTenant)
}

// applyRow reads the plan row of env in applyTenant; found is false when there
// is none.
func applyRow(t *testing.T, td *testDeliveries, env Environment) (row planRow, found bool) {
	t.Helper()
	var rows []planRow
	if err := td.database.session(t).
		Where("tenant_id = ? AND kind = ? AND id = ?", applyTenant, env.Kind, env.ID).
		Find(&rows).Error; err != nil {
		t.Fatalf("reading the plan row of %s:%s: %v", env.Kind, env.ID, err)
	}
	if len(rows) == 0 {
		return planRow{}, false
	}
	return rows[0], true
}

// applyStored returns the plan, the directories and the run identity the plan
// row of env holds, failing the case when there is no row.
func applyStored(t *testing.T, td *testDeliveries, env Environment) (planRow, Plan, []dirRecord) {
	t.Helper()
	row, found := applyRow(t, td, env)
	if !found {
		t.Fatalf("%s:%s has no plan row", env.Kind, env.ID)
	}
	p, err := decodePlan(row.Plan)
	if err != nil {
		t.Fatalf("decoding the stored plan: %v", err)
	}
	dirs, err := decodeDirs("test", row.Dirs)
	if err != nil {
		t.Fatalf("decoding the stored directories: %v", err)
	}
	return row, p, dirs
}

// applyMark is what a refused Apply must leave as it was: the plan version, -1
// without a row, and how often the core, the leaser and the converger were
// reached.
type applyMark struct {
	version   int64
	holds     int
	refreshes int
	acquires  int
	converges int
}

func applyMarkOf(t *testing.T, td *testDeliveries, env Environment) applyMark {
	t.Helper()
	m := applyMark{
		version:   -1,
		holds:     td.uses.holdCalls.count(),
		refreshes: td.uses.refreshCalls.count(),
		acquires:  td.leases.acquireCalls.count(),
		converges: td.converger.convergeCalls.count(),
	}
	if row, found := applyRow(t, td, env); found {
		m.version = row.PlanVersion
	}
	return m
}

// wantUnchanged fails the case unless env's mark is still before.
func wantUnchanged(t *testing.T, what string, td *testDeliveries, env Environment, before applyMark) {
	t.Helper()
	if after := applyMarkOf(t, td, env); after != before {
		t.Errorf("%s: %+v after the refused Apply, want %+v", what, after, before)
	}
}

// mustApply applies p to applyEnv and fails the case on an error.
func mustApply(t *testing.T, td *testDeliveries, ctx context.Context, p Plan) {
	t.Helper()
	if err := td.d.Apply(ctx, applyEnv, p); err != nil {
		t.Fatalf("Apply: %v", err)
	}
}

// applyWithin runs apply and returns its error, failing the case when it does
// not return in time.
func applyWithin(t *testing.T, apply func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- apply() }()
	limit := coretest.Scale(10 * time.Second)
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		t.Fatalf("Apply did not return within %v", limit)
		return nil
	}
}

// validHoldSet is the set Apply registers for validPlan: its uses, among them
// the directory alias.
func validHoldSet() map[string]credential.Use { return planUses() }

// TestApplyFirstWritesPlanAndHolds checks that a first Apply writes the plan
// row and the directory records with plan_version 1 and no convergence
// recorded, registers the uses with the directory alias, and then converges
// once in the foreground.
func TestApplyFirstWritesPlanAndHolds(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		mustApply(t, td, ctx, validPlan())

		row, _, dirs := applyStored(t, td, applyEnv)
		if row.PlanVersion != 1 || row.Converged != nil || row.Withdrawn {
			t.Errorf("plan_version, converged, withdrawn = %d, %v, %v, want 1, NULL, false",
				row.PlanVersion, row.Converged, row.Withdrawn)
		}
		wantDirs(t, "recorded directories", dirs, []dirRecord{{Alias: "dir", Credential: planDirID, Target: "/mnt/data"}})
		if row.RunUID == nil || row.RunGID == nil || *row.RunUID != 1000 || *row.RunGID != 1000 {
			t.Errorf("run_uid, run_gid = %v, %v, want 1000, 1000", row.RunUID, row.RunGID)
		}

		holds := td.uses.holdCalls.all()
		if len(holds) != 1 {
			t.Fatalf("Hold was called %d times, want once", len(holds))
		}
		if holds[0].Holder != applyEnv || !reflect.DeepEqual(holds[0].Uses, validHoldSet()) {
			t.Errorf("Hold(%+v, %v), want the environment and the plan's uses", holds[0].Holder, holds[0].Uses)
		}
		if n := td.uses.refreshCalls.count(); n != 1 {
			t.Errorf("Refresh was called %d times, want once", n)
		}
		want := []fakeConvergeCall{{Tenant: applyTenant, Env: applyEnv, FG: true}}
		if calls := td.converger.convergeCalls.all(); !reflect.DeepEqual(calls, want) {
			t.Errorf("converge calls = %+v, want %+v", calls, want)
		}
		var deliveries int64
		if err := td.database.session(t).Model(&deliveryRow{}).Count(&deliveries).Error; err != nil {
			t.Fatalf("counting the delivery rows: %v", err)
		}
		if deliveries != 0 {
			t.Errorf("Apply wrote %d delivery rows, want none", deliveries)
		}
	})
}

// TestApplyHoldOptions checks that Hold receives OnBehalfOf, the run identity
// and NeverIdle, and that a plan without User registers the recorded identity.
func TestApplyHoldOptions(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	mustApply(t, td, ctx, validPlan())

	again := validPlan()
	again.OnBehalfOf = ""
	again.User = nil
	again.Dirs = nil
	mustApply(t, td, ctx, again)

	user := &credential.User{UID: 1000, GID: 1000}
	want := []credential.HoldOptions{
		{OnBehalfOf: "user-1", User: user, IdleAfter: credential.NeverIdle},
		{User: user, IdleAfter: credential.NeverIdle},
	}
	holds := td.uses.holdCalls.all()
	if len(holds) != len(want) {
		t.Fatalf("Hold was called %d times, want %d", len(holds), len(want))
	}
	for i, h := range holds {
		if !reflect.DeepEqual(h.Options, want[i]) {
			t.Errorf("Hold %d options = %+v (user %+v), want %+v", i, h.Options, h.Options.User, want[i])
		}
	}
}

// TestApplyRejectsBeforeAnyWrite checks that a context without a tenant, an
// invalid plan and an unregistered carrier kind answer their sentinel without
// writing, taking the lease, holding or converging.
func TestApplyRejectsBeforeAnyWrite(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	mustApply(t, td, ctx, validPlan())
	before := applyMarkOf(t, td, applyEnv)

	err := td.d.Apply(t.Context(), applyEnv, validPlan())
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("Apply without a tenant: err = %v, want ErrNotFound", err)
	}
	wantUnchanged(t, "without a tenant", td, applyEnv, before)

	for _, c := range planCasesInvalid() {
		wantInvalidPlan(t, c.name, td.d.Apply(ctx, applyEnv, c.plan))
		wantUnchanged(t, c.name, td, applyEnv, before)
	}

	fresh := Environment{Kind: fakeCarrierKind, ID: "env-fresh"}
	wantInvalidPlan(t, "an invalid plan for a new environment",
		td.d.Apply(ctx, fresh, withItems(validPlan(), envItem("A=B", marked("x")))))
	if _, found := applyRow(t, td, fresh); found {
		t.Error("an invalid plan for a new environment inserted a plan row")
	}

	nowhere := Environment{Kind: "nowhere", ID: applyEnv.ID}
	if err = td.d.Apply(ctx, nowhere, validPlan()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Apply to an unregistered kind: err = %v, want ErrUnsupported", err)
	}
	if _, found := applyRow(t, td, nowhere); found {
		t.Error("Apply to an unregistered kind inserted a plan row")
	}
	wantUnchanged(t, "an unregistered kind", td, applyEnv, before)
}

// TestApplyEnvironmentGone checks that an environment the carrier reports gone
// answers ErrNotFound, that another error of Stat is wrapped, and that neither
// changes the plan row or reaches the core.
func TestApplyEnvironmentGone(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	mustApply(t, td, ctx, validPlan())
	before := applyMarkOf(t, td, applyEnv)

	td.carrier.statFn = func(context.Context, string) (CarrierInfo, error) {
		return CarrierInfo{}, fmt.Errorf("%w: scripted", ErrGone)
	}
	if err := td.d.Apply(ctx, applyEnv, validPlan()); !errors.Is(err, ErrNotFound) {
		t.Errorf("Apply to a gone environment: err = %v, want ErrNotFound", err)
	}
	wantUnchanged(t, "a gone environment", td, applyEnv, before)

	td.carrier.statFn = func(context.Context, string) (CarrierInfo, error) { return CarrierInfo{}, errFake }
	err := td.d.Apply(ctx, applyEnv, validPlan())
	if !errors.Is(err, errFake) || errors.Is(err, ErrNotFound) {
		t.Errorf("Apply when Stat fails: err = %v, want the failure wrapped and not ErrNotFound", err)
	}
	wantUnchanged(t, "a failing Stat", td, applyEnv, before)
	if calls := td.carrier.statCalls.all(); calls[len(calls)-1] != applyEnv.ID {
		t.Errorf("Stat was asked about %q, want %q", calls[len(calls)-1], applyEnv.ID)
	}
}

// TestApplyHelperSupport checks the helper conditions: an environment that
// cannot host helpers, a running one of an architecture without a helper
// program and an assembly without any answer ErrUnsupported, a stopped
// environment or an unknown architecture is not judged, a plan without a
// helper item needs none of it, and the carrier's answer for a signing socket
// is returned as it is.
func TestApplyHelperSupport(t *testing.T) {
	refused := []struct {
		name   string
		info   CarrierInfo
		config config
	}{
		{"an environment that cannot host helpers", CarrierInfo{Running: true, Arch: "amd64"}, prepareHelperConfig()},
		{"an architecture without a helper program", CarrierInfo{Running: true, Arch: "arm64", Helper: true}, prepareHelperConfig()},
		{"no helper program configured", CarrierInfo{Running: true, Arch: "amd64", Helper: true}, config{}},
	}
	for _, c := range refused {
		td, ctx := applyDeliveries(t, engines[0], withConfig(c.config))
		td.carrier.Info = c.info
		before := applyMarkOf(t, td, applyEnv)
		if err := td.d.Apply(ctx, applyEnv, validPlan()); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v, want ErrUnsupported", c.name, err)
		}
		wantUnchanged(t, c.name, td, applyEnv, before)
	}

	accepted := []struct {
		name   string
		info   CarrierInfo
		config config
		plan   Plan
	}{
		{"a stopped environment of another architecture", CarrierInfo{Arch: "arm64", Helper: true}, prepareHelperConfig(), validPlan()},
		{"a running environment of an unknown architecture", CarrierInfo{Running: true, Helper: true}, prepareHelperConfig(), validPlan()},
		{
			"a plan without a helper item",
			CarrierInfo{Running: true, Arch: "arm64"},
			config{},
			withItems(validPlan(), envItem("TOKEN", marked("${tok.token}"))),
		},
	}
	for _, c := range accepted {
		td, ctx := applyDeliveries(t, engines[0], withConfig(c.config))
		td.carrier.Info = c.info
		if err := td.d.Apply(ctx, applyEnv, c.plan); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}

	td, ctx := applyDeliveries(t, engines[0])
	refusal := fmt.Errorf("%w: no socket directory is configured", ErrUnsupported)
	td.carrier.socketAddressFn = func(context.Context, string, HelperTarget) (string, error) { return "", refusal }
	before := applyMarkOf(t, td, applyEnv)
	if err := td.d.Apply(ctx, applyEnv, validPlan()); !returnedAsIs(err, refusal) {
		t.Errorf("Apply when SocketAddress refuses: err = %v, want it as it is", err)
	}
	wantUnchanged(t, "a refused socket", td, applyEnv, before)
	want := []fakeSocketCall{{ID: applyEnv.ID, Helper: *validPlan().Items[6].Helper}}
	if calls := td.carrier.socketAddressCalls.all(); !reflect.DeepEqual(calls, want) {
		t.Errorf("SocketAddress calls = %+v, want %+v", calls, want)
	}
}

// TestApplyChecksNewDirs checks that a directory the plan records for the first
// time is located through Preview and checked with the carrier, that a refusal
// of either changes nothing, and that a recorded directory is not checked
// again.
func TestApplyChecksNewDirs(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	refusal := fmt.Errorf("%w: the environment cannot mount it", ErrUnsupported)
	td.carrier.checkDirFn = func(context.Context, string, credential.DirRef, string) error { return refusal }
	before := applyMarkOf(t, td, applyEnv)
	if err := td.d.Apply(ctx, applyEnv, validPlan()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Apply when CheckDir refuses: err = %v, want ErrUnsupported", err)
	}
	wantUnchanged(t, "a refused directory", td, applyEnv, before)

	td.carrier.checkDirFn = nil
	mustApply(t, td, ctx, validPlan())
	wantChecked := []fakeDirCall{
		{ID: applyEnv.ID, Ref: credential.DirRef{Tenant: applyTenant, Credential: planDirID, Path: "/srv/dirs/dir"}, Target: "/mnt/data"},
	}
	if calls := td.carrier.checkDirCalls.all(); !reflect.DeepEqual(calls, append(wantChecked, wantChecked...)) {
		t.Errorf("CheckDir calls = %+v, want the directory checked once per Apply", calls)
	}
	wantPreview := fakePreviewCall{
		Options: credential.HoldOptions{OnBehalfOf: "user-1", User: &credential.User{UID: 1000, GID: 1000}},
		Uses:    map[string]credential.Use{"dir": {Credential: planDirID}},
	}
	if calls := td.uses.previewCalls.all(); len(calls) != 2 || !reflect.DeepEqual(calls[1], wantPreview) {
		t.Errorf("Preview calls = %+v, want two of %+v", calls, wantPreview)
	}

	mustApply(t, td, ctx, validPlan())
	if n := td.carrier.checkDirCalls.count(); n != 2 {
		t.Errorf("CheckDir was called %d times after the directory was recorded, want 2", n)
	}
	if n := td.uses.previewCalls.count(); n != 2 {
		t.Errorf("Preview was called %d times after the directory was recorded, want 2", n)
	}

	td, ctx = applyDeliveries(t, engines[0])
	td.uses.previewFn = func(context.Context, credential.HoldOptions, map[string]credential.Use) (map[string]credential.DirRef, error) {
		return nil, nil
	}
	wantInvalidPlan(t, "a directory Preview does not locate", td.d.Apply(ctx, applyEnv, validPlan()))

	td, ctx = applyDeliveries(t, engines[0])
	coreRefusal := fmt.Errorf("%w: scripted", credential.ErrNotPermitted)
	td.uses.previewFn = func(context.Context, credential.HoldOptions, map[string]credential.Use) (map[string]credential.DirRef, error) {
		return nil, coreRefusal
	}
	before = applyMarkOf(t, td, applyEnv)
	if err := td.d.Apply(ctx, applyEnv, validPlan()); !returnedAsIs(err, coreRefusal) {
		t.Errorf("Apply when Preview refuses: err = %v, want it as it is", err)
	}
	wantUnchanged(t, "a refused Preview", td, applyEnv, before)
}

// TestApplyCoreErrorLeavesPlan checks that what Hold answers is returned as it
// is, the plan row keeps the previous plan and nothing converges.
func TestApplyCoreErrorLeavesPlan(t *testing.T) {
	for _, sentinel := range []error{credential.ErrNotPermitted, credential.ErrInvalidUse} {
		td, ctx := applyDeliveries(t, engines[0])
		mustApply(t, td, ctx, validPlan())
		refusal := fmt.Errorf("%w: scripted", sentinel)
		td.uses.holdFn = func(context.Context, credential.Holder, credential.HoldOptions, map[string]credential.Use) error {
			return refusal
		}
		next := validPlan()
		next.OnBehalfOf = "user-2"
		if err := td.d.Apply(ctx, applyEnv, next); !returnedAsIs(err, refusal) {
			t.Errorf("Apply when Hold answers %v: err = %v, want it as it is", sentinel, err)
		}
		row, stored, _ := applyStored(t, td, applyEnv)
		if row.PlanVersion != 1 || stored.OnBehalfOf != "user-1" {
			t.Errorf("after a refused Hold: plan_version %d, OnBehalfOf %q, want 1 and the previous plan's",
				row.PlanVersion, stored.OnBehalfOf)
		}
		if n := td.converger.convergeCalls.count(); n != 1 {
			t.Errorf("converge was called %d times, want once, for the first Apply", n)
		}
		leases := td.leases.handed()
		if n := leases[len(leases)-1].releaseCalls.count(); n != 1 {
			t.Errorf("the lease of the refused Apply was released %d times, want once", n)
		}
	}
}

// TestApplyRepeated checks that each Apply increments plan_version and holds
// the uses again, and that the delivery rows are left alone.
func TestApplyRepeated(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		seeded := deliveryRow{
			TenantID: applyTenant, Kind: applyEnv.Kind, ID: applyEnv.ID,
			Class: classFile, Path: "/home/user/.config/tool.json", DesiredDigest: "digest", WrittenDigest: "digest",
		}
		session := td.database.session(t)
		if err := session.Create(&seeded).Error; err != nil {
			t.Fatalf("seeding a delivery row: %v", err)
		}
		for want := int64(1); want <= 3; want++ {
			mustApply(t, td, ctx, validPlan())
			if row, _ := applyRow(t, td, applyEnv); row.PlanVersion != want {
				t.Errorf("plan_version = %d after Apply %d, want %d", row.PlanVersion, want, want)
			}
			if n := td.uses.holdCalls.count(); int64(n) != want {
				t.Errorf("Hold was called %d times after Apply %d, want %d", n, want, want)
			}
		}
		var rows []deliveryRow
		if err := session.Find(&rows).Error; err != nil {
			t.Fatalf("reading the delivery rows: %v", err)
		}
		if len(rows) != 1 || !reflect.DeepEqual(rows[0], seeded) {
			t.Errorf("delivery rows = %+v, want only %+v", rows, seeded)
		}
	})
}

// TestApplyNilDirsKeepsRecorded checks that a plan without Dirs and User keeps
// the recorded directories and run identity, and registers a recorded
// directory alias the plan's uses lack under its recorded credential.
func TestApplyNilDirsKeepsRecorded(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	mustApply(t, td, ctx, validPlan())
	_, _, recorded := applyStored(t, td, applyEnv)

	next := validPlan()
	next.Dirs = nil
	next.User = nil
	delete(next.Use, "dir")
	mustApply(t, td, ctx, next)

	row, _, dirs := applyStored(t, td, applyEnv)
	wantDirs(t, "directories after a plan without Dirs", dirs, recorded)
	if row.RunUID == nil || row.RunGID == nil || *row.RunUID != 1000 || *row.RunGID != 1000 {
		t.Errorf("run_uid, run_gid = %v, %v, want the recorded 1000, 1000", row.RunUID, row.RunGID)
	}
	holds := td.uses.holdCalls.all()
	last := holds[len(holds)-1]
	wantSet := maps.Clone(next.Use)
	wantSet["dir"] = credential.Use{Credential: planDirID}
	if !reflect.DeepEqual(last.Uses, wantSet) {
		t.Errorf("Hold set = %v, want the plan's uses and the recorded directory", last.Uses)
	}
	if want := (credential.User{UID: 1000, GID: 1000}); last.Options.User == nil || *last.Options.User != want {
		t.Errorf("Hold user = %+v, want the recorded %+v", last.Options.User, want)
	}
}

// TestApplyDirsMismatch checks that Dirs that differ from the recorded ones
// answer ErrInvalidPlan without holding or changing the plan row.
func TestApplyDirsMismatch(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	mustApply(t, td, ctx, validPlan())
	before := applyMarkOf(t, td, applyEnv)

	next := validPlan()
	next.Dirs = []DirMount{{Alias: "dir", Target: "/mnt/elsewhere"}}
	wantInvalidPlan(t, "Dirs that differ from the recorded ones", td.d.Apply(ctx, applyEnv, next))
	after := applyMarkOf(t, td, applyEnv)
	if after.version != before.version || after.holds != before.holds || after.converges != before.converges {
		t.Errorf("after a mismatch: %+v, want version, holds and converges of %+v", after, before)
	}
	_, _, dirs := applyStored(t, td, applyEnv)
	wantDirs(t, "directories after a mismatch", dirs, []dirRecord{{Alias: "dir", Credential: planDirID, Target: "/mnt/data"}})
}

// TestApplyEmptyPlanKeepsDirs checks that a plan whose Use and Items are both
// empty is stored empty, holds only the directory aliases and still converges.
func TestApplyEmptyPlanKeepsDirs(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	mustApply(t, td, ctx, validPlan())
	mustApply(t, td, ctx, Plan{})

	row, stored, dirs := applyStored(t, td, applyEnv)
	if row.PlanVersion != 2 || stored.Use != nil || stored.Items != nil || stored.OnBehalfOf != "" {
		t.Errorf("plan_version %d, stored plan %+v, want 2 and an empty plan", row.PlanVersion, stored)
	}
	wantDirs(t, "directories after an empty plan", dirs, []dirRecord{{Alias: "dir", Credential: planDirID, Target: "/mnt/data"}})
	holds := td.uses.holdCalls.all()
	if got, want := holds[len(holds)-1].Uses, map[string]credential.Use{"dir": {Credential: planDirID}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Hold set of an empty plan = %v, want %v", got, want)
	}
	if n := td.converger.convergeCalls.count(); n != 2 {
		t.Errorf("converge was called %d times, want twice", n)
	}
}

// TestApplyMarksLostDirs checks that a recorded directory whose credential the
// core reports deleted is marked lost under the lease, left out when Dirs is
// compared with the records, written back lost with the plan row and still
// registered with the core; and that a failing Snapshot is returned as it is
// with nothing held or written.
func TestApplyMarksLostDirs(t *testing.T) {
	withoutDir := func() Plan {
		p := validPlan()
		delete(p.Use, "dir")
		p.Dirs = []DirMount{}
		return p
	}

	t.Run("a deleted credential", func(t *testing.T) {
		td, ctx := applyDeliveries(t, engines[0])
		mustApply(t, td, ctx, validPlan())
		td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
			return credential.Snapshot{Uses: map[string]credential.UseState{
				"dir": {Outcome: credential.OutcomeNone, Reason: credential.ReasonDeleted},
			}}, nil
		}
		mustApply(t, td, ctx, withoutDir())

		row, _, dirs := applyStored(t, td, applyEnv)
		if row.PlanVersion != 2 {
			t.Errorf("plan_version = %d, want 2", row.PlanVersion)
		}
		wantDirs(t, "directories after the credential was deleted", dirs,
			[]dirRecord{{Alias: "dir", Credential: planDirID, Target: "/mnt/data", Deleted: true}})
		holds := td.uses.holdCalls.all()
		if use, ok := holds[len(holds)-1].Uses["dir"]; !ok || use.Credential != planDirID {
			t.Errorf("Hold set = %v, want the lost directory alias under its recorded credential", holds[len(holds)-1].Uses)
		}
	})

	t.Run("a failing snapshot", func(t *testing.T) {
		td, ctx := applyDeliveries(t, engines[0])
		mustApply(t, td, ctx, validPlan())
		before := applyMarkOf(t, td, applyEnv)
		td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
			return credential.Snapshot{}, errFake
		}
		if err := td.d.Apply(ctx, applyEnv, withoutDir()); !returnedAsIs(err, errFake) {
			t.Errorf("Apply when Snapshot fails: err = %v, want it as it is", err)
		}
		after := applyMarkOf(t, td, applyEnv)
		if after.version != before.version || after.holds != before.holds {
			t.Errorf("after a failing Snapshot: %+v, want the version and holds of %+v", after, before)
		}
	})
}

// TestApplyClearsWithdrawn checks that Apply clears the withdrawn mark.
func TestApplyClearsWithdrawn(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	mustApply(t, td, ctx, validPlan())
	if err := td.database.session(t).Model(&planRow{}).
		Where("tenant_id = ? AND kind = ? AND id = ?", applyTenant, applyEnv.Kind, applyEnv.ID).
		Update("withdrawn", true).Error; err != nil {
		t.Fatalf("marking the environment withdrawn: %v", err)
	}
	mustApply(t, td, ctx, validPlan())
	if row, _ := applyRow(t, td, applyEnv); row.Withdrawn {
		t.Error("the environment is still withdrawn after Apply")
	}
}

// TestApplyRefreshErrorStillConverges checks that a failing Refresh does not
// stop the convergence, that Apply answers an error wrapping it, and that it
// takes precedence over a failing convergence.
func TestApplyRefreshErrorStillConverges(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	refusal := fmt.Errorf("%w: scripted", credential.ErrUpstream)
	td.uses.refreshFn = func(context.Context, credential.Holder) error { return refusal }

	if err := td.d.Apply(ctx, applyEnv, validPlan()); !errors.Is(err, refusal) {
		t.Errorf("Apply when Refresh fails: err = %v, want it wrapped", err)
	}
	if n := td.converger.convergeCalls.count(); n != 1 {
		t.Errorf("converge was called %d times, want once", n)
	}
	if row, _ := applyRow(t, td, applyEnv); row.PlanVersion != 1 {
		t.Errorf("plan_version = %d, want 1: the plan is applied", row.PlanVersion)
	}

	td.converger.convergeFn = func(context.Context, Environment, bool) error { return errFake }
	err := td.d.Apply(ctx, applyEnv, validPlan())
	if !errors.Is(err, refusal) || errors.Is(err, errFake) {
		t.Errorf("Apply when Refresh and converge fail: err = %v, want Refresh's error", err)
	}
}

// TestApplyBusyIsSuccess checks that a convergence the environment cannot take
// now is a success and that any other failure is wrapped.
func TestApplyBusyIsSuccess(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	for _, sentinel := range []error{ErrBusy, ErrNotRunning} {
		td.converger.convergeFn = func(context.Context, Environment, bool) error {
			return fmt.Errorf("%w: scripted", sentinel)
		}
		if err := td.d.Apply(ctx, applyEnv, validPlan()); err != nil {
			t.Errorf("Apply when converge answers %v: %v, want success", sentinel, err)
		}
	}
	td.converger.convergeFn = func(context.Context, Environment, bool) error { return errFake }
	if err := td.d.Apply(ctx, applyEnv, validPlan()); !errors.Is(err, errFake) {
		t.Errorf("Apply when converge fails: err = %v, want it wrapped", err)
	}
	if row, _ := applyRow(t, td, applyEnv); row.PlanVersion != 3 {
		t.Errorf("plan_version = %d, want 3", row.PlanVersion)
	}
}

// TestApplyLeaseLost checks that Apply waits for a lease it cannot take yet,
// and that a lease lost after Hold makes the write give up with an error
// wrapping errLeaseLost and the plan row unchanged.
func TestApplyLeaseLost(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	entered := make(chan struct{})
	gate := make(chan struct{})
	td.leases.acquireFn = func(ctx context.Context, _ Environment, fg bool) (heldLease, error) {
		if !fg {
			t.Error("Apply took the lease in the background way")
		}
		close(entered)
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return newFakeLease(ctx), nil
	}
	done := make(chan error, 1)
	go func() { done <- td.d.Apply(ctx, applyEnv, validPlan()) }()
	limit := coretest.Scale(10 * time.Second)
	select {
	case <-entered:
	case <-time.After(limit):
		t.Fatalf("Apply did not ask for the lease within %v", limit)
	}
	select {
	case err := <-done:
		t.Fatalf("Apply returned %v before it had the lease", err)
	default:
	}
	if n := td.uses.holdCalls.count(); n != 0 {
		t.Errorf("Hold was called %d times before the lease was taken, want never", n)
	}
	close(gate)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Apply after the lease was taken: %v", err)
		}
	case <-time.After(limit):
		t.Fatalf("Apply did not return within %v of taking the lease", limit)
	}

	td.leases.acquireFn = nil
	before := applyMarkOf(t, td, applyEnv)
	td.uses.holdFn = func(context.Context, credential.Holder, credential.HoldOptions, map[string]credential.Use) error {
		leases := td.leases.handed()
		leases[len(leases)-1].failChecks(errLeaseLost)
		return nil
	}
	err := td.d.Apply(ctx, applyEnv, validPlan())
	if !errors.Is(err, errLeaseLost) {
		t.Errorf("Apply when the lease is lost after Hold: err = %v, want errLeaseLost wrapped", err)
	}
	for name, sentinel := range allSentinels() {
		if errors.Is(err, sentinel) {
			t.Errorf("the error of a lost lease matches %s", name)
		}
	}
	after := applyMarkOf(t, td, applyEnv)
	if after.version != before.version || after.converges != before.converges || after.refreshes != before.refreshes {
		t.Errorf("after a lost lease: %+v, want version, refreshes and converges of %+v", after, before)
	}

	td.uses.holdFn = func(context.Context, credential.Holder, credential.HoldOptions, map[string]credential.Use) error {
		leases := td.leases.handed()
		leases[len(leases)-1].lose()
		return nil
	}
	if err = td.d.Apply(ctx, applyEnv, validPlan()); !errors.Is(err, errLeaseLost) {
		t.Errorf("Apply when the lease context ends after Hold: err = %v, want errLeaseLost wrapped", err)
	}
	if row, _ := applyRow(t, td, applyEnv); row.PlanVersion != before.version {
		t.Errorf("plan_version = %d after a lost lease, want %d", row.PlanVersion, before.version)
	}
}

// TestApplyConcurrentSerialised checks that two concurrent Applies hold the
// lease one after the other, so plan_version ends at 2 and the stored plan is
// the one that held the lease last.
func TestApplyConcurrentSerialised(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{})
		var exclusive sync.Mutex
		var holding atomic.Int32
		var overlapped atomic.Bool
		td.leases.acquireFn = func(ctx context.Context, _ Environment, _ bool) (heldLease, error) {
			exclusive.Lock()
			holding.Add(1)
			lease := newFakeLease(ctx)
			var once sync.Once
			lease.releaseFn = func(context.Context) error {
				once.Do(func() {
					holding.Add(-1)
					exclusive.Unlock()
				})
				return nil
			}
			return lease, nil
		}
		td.uses.holdFn = func(context.Context, credential.Holder, credential.HoldOptions, map[string]credential.Use) error {
			if holding.Load() != 1 {
				overlapped.Store(true)
			}
			return nil
		}

		start := make(chan struct{})
		errs := make(chan error, 2)
		for _, who := range []string{"user-a", "user-b"} {
			p := validPlan()
			p.OnBehalfOf = who
			go func() {
				<-start
				errs <- td.d.Apply(ctx, applyEnv, p)
			}()
		}
		close(start)
		limit := coretest.Scale(20 * time.Second)
		for range 2 {
			select {
			case err := <-errs:
				if err != nil {
					t.Errorf("a concurrent Apply: %v", err)
				}
			case <-time.After(limit):
				t.Fatalf("the concurrent Applies did not return within %v", limit)
			}
		}
		if overlapped.Load() {
			t.Error("Hold ran while the lease was not held by its Apply alone")
		}
		holds := td.uses.holdCalls.all()
		if len(holds) != 2 {
			t.Fatalf("Hold was called %d times, want twice", len(holds))
		}
		row, stored, _ := applyStored(t, td, applyEnv)
		if row.PlanVersion != 2 || stored.OnBehalfOf != holds[1].Options.OnBehalfOf {
			t.Errorf("plan_version %d, stored plan of %q, want 2 and the plan of %q, which held last",
				row.PlanVersion, stored.OnBehalfOf, holds[1].Options.OnBehalfOf)
		}
	})
}

// TestApplyHoldBumpDoesNotReenter checks that a Hold that notifies the
// listener synchronously before it returns, as the core does, neither blocks
// Apply nor makes it take the lease or converge again, on a first and a
// repeated Apply.
func TestApplyHoldBumpDoesNotReenter(t *testing.T) {
	td, ctx := applyDeliveries(t, engines[0])
	td.uses.setAlias(applyTenant, applyEnv, "tok", fakeAlias{})
	td.uses.holdFn = func(ctx context.Context, h credential.Holder, _ credential.HoldOptions, _ map[string]credential.Use) error {
		td.d.HolderChanged(ctx, ctxTenant(ctx), h)
		return nil
	}
	for round := int64(1); round <= 2; round++ {
		before := applyMarkOf(t, td, applyEnv)
		if err := applyWithin(t, func() error { return td.d.Apply(ctx, applyEnv, validPlan()) }); err != nil {
			t.Fatalf("Apply %d: %v", round, err)
		}
		after := applyMarkOf(t, td, applyEnv)
		if after.acquires-before.acquires != 1 || after.converges-before.converges != 1 || after.holds-before.holds != 1 {
			t.Errorf("Apply %d took the lease %d times, converged %d times and held %d times, want once each",
				round, after.acquires-before.acquires, after.converges-before.converges, after.holds-before.holds)
		}
		if after.version != round {
			t.Errorf("plan_version = %d after Apply %d, want %d", after.version, round, round)
		}
	}
	for _, call := range td.leases.acquireCalls.all() {
		if !call.FG {
			t.Errorf("a lease was taken in the background way: %+v", call)
		}
	}
}

// TestApplyStoresPlanWithoutDirsAndUser checks that the stored plan carries
// neither Dirs nor User and keeps Items, Use and OnBehalfOf as given.
func TestApplyStoresPlanWithoutDirsAndUser(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td, ctx := applyDeliveries(t, e)
		p := validPlan()
		mustApply(t, td, ctx, p)

		_, stored, _ := applyStored(t, td, applyEnv)
		if stored.Dirs != nil || stored.User != nil {
			t.Errorf("the stored plan carries Dirs %+v and User %+v, want neither", stored.Dirs, stored.User)
		}
		if stored.OnBehalfOf != p.OnBehalfOf {
			t.Errorf("stored OnBehalfOf = %q, want %q", stored.OnBehalfOf, p.OnBehalfOf)
		}
		if !reflect.DeepEqual(stored.Use, p.Use) {
			t.Error("the stored Use differs from the plan's")
		}
		if !reflect.DeepEqual(stored.Items, p.Items) {
			t.Error("the stored Items differ from the plan's")
		}
	})
}
