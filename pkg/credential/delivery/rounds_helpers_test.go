package delivery

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// roundForgetCall is one call of the forget function of a roundFixture.
type roundForgetCall struct {
	Tenant string
	Env    Environment
}

// roundFixture is a delivery for the cases of the loop bodies. A fixture made
// by newRoundFixture converges through a fakeConverger; one made by
// newLivenessFixture keeps the real convergence engine, whose forget records
// into forgot. Both capture the log.
type roundFixture struct {
	td     *testDeliveries
	logs   *lockedLog
	forgot fakeCalls[roundForgetCall]
	// pageSize is how many holders serve returns per Sequences page.
	pageSize int
	entries  []credential.HolderSequence
	// pages counts the pages asked for.
	pages atomic.Int64
}

// roundFixturePageBound is how many pages a fixture serves before it answers
// an error instead, far more than any case reads, so that a round that never
// stops paging fails rather than hangs.
const roundFixturePageBound = 1000

func newRoundFixture(t *testing.T, e engine, opts ...testOption) *roundFixture {
	t.Helper()
	return buildRoundFixture(t, e, false, opts)
}

func newLivenessFixture(t *testing.T, e engine, opts ...testOption) *roundFixture {
	t.Helper()
	return buildRoundFixture(t, e, true, opts)
}

func buildRoundFixture(t *testing.T, e engine, realEngine bool, opts []testOption) *roundFixture {
	t.Helper()
	logger, logs := newLockedLogger()
	base := []testOption{withLogger(logger)}
	if realEngine {
		base = append(base, withRealConstructors("newConverger"))
	}
	td := newTestDeliveries(t, e, append(base, opts...)...)
	f := &roundFixture{td: td, logs: logs, pageSize: 2}
	if realEngine {
		engine, ok := td.d.converger.(*convergeEngine)
		if !ok {
			t.Fatalf("the converger is %T, want *convergeEngine", td.d.converger)
		}
		engine.forget = func(ctx context.Context, env Environment) error {
			f.forgot.record(roundForgetCall{Tenant: ctxTenant(ctx), Env: env})
			return nil
		}
	}
	if td.uses != nil {
		td.uses.sequencesFn = f.page
	}
	return f
}

// page answers Sequences from the entries served, f.pageSize of them at a
// time whatever limit asks for. As credential.manager does, a page with
// entries hands back a cursor past its last entry, the index of the next one,
// and the empty page past the last entry hands back the cursor it was given.
// Past roundFixturePageBound pages it answers an error.
func (f *roundFixture) page(_ context.Context, kind string, after credential.Cursor, _ int) ([]credential.HolderSequence, credential.Cursor, error) {
	if n := f.pages.Add(1); n > roundFixturePageBound {
		return nil, "", fmt.Errorf("page %d of %s asked for after %q, past the %d the double serves",
			n, kind, after, roundFixturePageBound)
	}
	var all []credential.HolderSequence
	for _, h := range f.entries {
		if h.Holder.Kind == kind {
			all = append(all, h)
		}
	}
	start := 0
	if after != "" {
		n, err := strconv.Atoi(string(after))
		if err != nil {
			return nil, "", fmt.Errorf("the cursor %q is not one the double handed out", after)
		}
		start = n
	}
	end := min(start+f.pageSize, len(all))
	if start == end {
		return []credential.HolderSequence{}, after, nil
	}
	return all[start:end], credential.Cursor(strconv.Itoa(end)), nil
}

// serve makes Sequences list entries.
func (f *roundFixture) serve(entries ...credential.HolderSequence) {
	f.entries = append(f.entries, entries...)
}

// holder is a Sequences entry of the environment id of kind in tenantID.
func holder(tenantID tenant.ID, kind, id string, sequence int64) credential.HolderSequence {
	return credential.HolderSequence{
		Tenant:   string(tenantID),
		Holder:   credential.Holder{Kind: kind, ID: id},
		Sequence: sequence,
	}
}

// register registers the tenant ids as active tenants.
func (f *roundFixture) register(t *testing.T, ids ...tenant.ID) {
	t.Helper()
	for _, id := range ids {
		f.td.enter(t, string(id))
	}
}

// planRowOf builds the plan row of env in tenantID that holds a plan, at
// plan_version 1, with every other column at its zero value: it needs a
// convergence.
func planRowOf(t *testing.T, tenantID tenant.ID, env Environment) planRow {
	t.Helper()
	row := tablesBarePlanRow(tenantID, env.Kind, env.ID)
	text, err := encodePlan(filePlan("/f", "${gh.token}", 0))
	row.Plan = tablesMustEncode(t, text, err)
	row.PlanVersion = 1
	return row
}

// seedPlan inserts the plan row of env in tenantID with edit applied.
func (f *roundFixture) seedPlan(t *testing.T, tenantID tenant.ID, env Environment, edit func(*planRow)) {
	t.Helper()
	row := planRowOf(t, tenantID, env)
	if edit != nil {
		edit(&row)
	}
	tablesMustCreate(t, f.td.database, "the plan row of "+env.ID, &row)
}

// seedPlans inserts one plan row per id of kind in tenantID.
func (f *roundFixture) seedPlans(t *testing.T, tenantID tenant.ID, kind string, ids ...string) {
	t.Helper()
	rows := make([]planRow, len(ids))
	for i, id := range ids {
		rows[i] = planRowOf(t, tenantID, Environment{Kind: kind, ID: id})
	}
	tablesMustCreate(t, f.td.database, "the plan rows of "+kind, &rows)
}

// upToDate makes a plan row not need a convergence at sequence. The digest is
// computed in the context of tablesTestTenant, as a round computes it for each
// admitted tenant.
func (f *roundFixture) upToDate(t *testing.T, sequence int64) func(*planRow) {
	t.Helper()
	digest, err := f.td.d.configDigest(f.td.enter(t, string(tablesTestTenant)))
	if err != nil {
		t.Fatalf("computing the configuration digest: %v", err)
	}
	return func(r *planRow) { r.Converged, r.ConfigDigest = &sequence, digest }
}

// planOf reads the plan row of env in tenantID.
func (f *roundFixture) planOf(t *testing.T, tenantID tenant.ID, env Environment) planRow {
	t.Helper()
	var row planRow
	if err := f.td.database.session(t).Where("tenant_id = ? AND kind = ? AND id = ?",
		tenantID, env.Kind, env.ID).Take(&row).Error; err != nil {
		t.Fatalf("reading the plan row of %s: %v", env.ID, err)
	}
	return row
}

// converged returns the environments the fake converger was asked to
// converge, as "tenant/kind:id", sorted.
func (f *roundFixture) converged() []string {
	var keys []string
	for _, c := range f.td.converger.convergeCalls.all() {
		keys = append(keys, fmt.Sprintf("%s/%s:%s", c.Tenant, c.Env.Kind, c.Env.ID))
	}
	slices.Sort(keys)
	return keys
}

// forgotten returns the environments forget was asked to release, as
// "tenant/kind:id", sorted.
func (f *roundFixture) forgotten() []string {
	var keys []string
	for _, c := range f.forgot.all() {
		keys = append(keys, fmt.Sprintf("%s/%s:%s", c.Tenant, c.Env.Kind, c.Env.ID))
	}
	slices.Sort(keys)
	return keys
}

// containsAll reports whether s contains every one of parts.
func containsAll(s string, parts ...string) bool {
	return !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(s, p) })
}

// logLines returns the lines of the log that contain every one of parts.
func (f *roundFixture) logLines(parts ...string) []string {
	var out []string
	for line := range strings.SplitSeq(f.logs.String(), "\n") {
		if line != "" && containsAll(line, parts...) {
			out = append(out, line)
		}
	}
	return out
}

// tallyingConverger is a fakeConverger that keeps the tally of the
// convergence rounds, as the real engine does.
type tallyingConverger struct {
	*fakeConverger
	keep pendingTally
}

var _ tallyKeeper = (*tallyingConverger)(nil)

func (c *tallyingConverger) tally() *pendingTally { return &c.keep }

// tallying makes the delivery converge through a tallyingConverger over its
// fakeConverger and returns it.
func (f *roundFixture) tallying() *tallyingConverger {
	c := &tallyingConverger{fakeConverger: f.td.converger}
	f.td.d.converger = c
	return c
}
