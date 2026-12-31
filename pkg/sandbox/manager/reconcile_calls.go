package manager

import "context"

// serveCalls is step 12: it starts serve-calls for every running sandbox that
// takes outbound calls, has no valid calls mark and has a running compute
// instance. The lease is irrelevant here, since the mark and the lease are
// independent. start does not block and does not report whether the mark was
// taken, so the step counts the calls to start.
func (r *reconcileRound) serveCalls(ctx context.Context, rows []reconcileRow, observed reconcileObserved) {
	var started int64
	for _, row := range rows {
		if row.State != rowStateRunning || !row.Calls || !row.CallsExpired || !observed.running[row.ID] {
			continue
		}
		r.m.calls.start(row.TenantID, row.ID)
		started++
	}
	r.did(ctx, reconcileStepServeCalls, started)
}
