package delivery

import (
	"bytes"
	"context"
	"errors"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// answerEnv is the environment the Answer cases call for, on the default
// fakeCarrier.
var answerEnv = credential.Holder{Kind: fakeCarrierKind, ID: "env-1"}

// errAnswerBackend is a failure of the core that is not one of its sentinels.
var errAnswerBackend = errors.New("answer test: backend failure")

// answerRig is a delivery built by newTestDeliveries with a readable meter and
// a context in tablesTestTenant.
type answerRig struct {
	td     *testDeliveries
	ctx    context.Context
	reader *sdkmetric.ManualReader
}

func newAnswerRig(t *testing.T, e engine, opts ...testOption) answerRig {
	t.Helper()
	reader, meter := readerFor(t)
	td := newTestDeliveries(t, e, append([]testOption{withMeter(meter)}, opts...)...)
	return answerRig{td: td, ctx: td.enter(t, string(tablesTestTenant)), reader: reader}
}

// plan writes the plan of env in tablesTestTenant with items.
func (r answerRig) plan(t *testing.T, env Environment, withdrawn bool, items ...Item) {
	t.Helper()
	answerWritePlan(t, r.td.database, tablesTestTenant, env, Plan{Items: items}, withdrawn)
}

// expectQuiet fails the case if the core was asked for a value, or an answer
// was audited or counted.
func (r answerRig) expectQuiet(t *testing.T, name string) {
	t.Helper()
	if n := r.td.uses.snapshotCalls.count() + r.td.uses.valueCalls.count(); n != 0 {
		t.Errorf("%s: the core was called %d times", name, n)
	}
	if rows := answerEntries(r.td.audit); len(rows) != 0 {
		t.Errorf("%s: %d answer audit rows were written", name, len(rows))
	}
	if got := answerRequestCounts(t, r.reader); len(got) != 0 {
		t.Errorf("%s: helper requests were counted: %v", name, got)
	}
}

// answerWritePlan writes the plan row of env in tenantID holding p, marked
// withdrawn when withdrawn is set.
func answerWritePlan(t *testing.T, database deliveryDatabase, tenantID tenant.ID, env Environment, p Plan, withdrawn bool) {
	t.Helper()
	text, err := encodePlan(p)
	if err != nil {
		t.Fatalf("encodePlan: %v", err)
	}
	row := tablesBarePlanRow(tenantID, env.Kind, env.ID)
	row.Plan, row.PlanVersion, row.Withdrawn = text, 1, withdrawn
	if err = database.session(t).Create(&row).Error; err != nil {
		t.Fatalf("writing the plan row of %s:%s in %s: %v", env.Kind, env.ID, tenantID, err)
	}
}

// answerHelperItem returns a helper item at path under protocol with routes.
func answerHelperItem(path, protocol string, routes ...Route) Item {
	return Item{Helper: &HelperTarget{Path: path, Protocol: protocol, Routes: routes}}
}

// answerFields returns a value whose fields are the name and content pairs of
// kv.
func answerFields(kv ...string) credential.Value {
	v := credential.Value{Fields: map[string][]byte{}}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Fields[kv[i]] = []byte(kv[i+1])
	}
	return v
}

// answerSnapshotValue scripts u so that Snapshot reports v for env's alias.
func answerSnapshotValue(u *fakeUses, env Environment, alias string, v credential.Value) {
	u.setAlias(string(tablesTestTenant), env, alias, fakeAlias{State: credential.UseState{Outcome: credential.OutcomeValue, Value: v}, Value: v})
}

// answerFetchValue scripts u so that Snapshot reports state for env's alias
// and Value answers v and err.
func answerFetchValue(u *fakeUses, env Environment, alias string, state credential.UseState, v credential.Value, err error) {
	u.setAlias(string(tablesTestTenant), env, alias, fakeAlias{State: state, Value: v, ValueErr: err})
}

// answerExpectReply fails the case unless got has the standard output and the
// exit code of want; the message carries lengths only, never the content.
func answerExpectReply(t *testing.T, name string, got, want HelperReply) {
	t.Helper()
	if !bytes.Equal(got.Stdout, want.Stdout) || got.ExitCode != want.ExitCode {
		t.Errorf("%s: a reply of %d bytes with exit %d, want the expected %d bytes with exit %d",
			name, len(got.Stdout), got.ExitCode, len(want.Stdout), want.ExitCode)
	}
}

// answerEntries returns the answer audit rows the double has taken.
func answerEntries(a *fakeAudit) []audit.Entry {
	var out []audit.Entry
	for _, e := range a.taken() {
		if e.Action == auditHelperAnswered {
			out = append(out, e)
		}
	}
	return out
}

// answerRequestCounts returns the credential.helper.requests counts keyed by
// protocol/outcome, empty when nothing was counted.
func answerRequestCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("collecting metrics: %v", err)
	}
	got := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != helperRequestsInstrument {
				continue
			}
			for _, p := range sumPoints(t, m) {
				l := labelsOf(p.Attributes)
				if p.Value != 0 {
					got[l[protocolAttribute]+"/"+l[outcomeAttribute]] = p.Value
				}
			}
		}
	}
	return got
}
