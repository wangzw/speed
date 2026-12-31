package manager

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// The causes a failed renewal records in last_error.
const (
	renewCauseUpstream  = "upstream"
	renewCauseBadParams = "bad-params"
)

// renewEntry is the renewer over the credential and use rows.
type renewEntry struct{ m *manager }

func newRenewer(m *manager) renewer { return renewEntry{m: m} }

// renewAttempt is one renewal of one target: the rows read for it and, once
// taken, the lease on them.
type renewAttempt struct {
	target renewTarget
	mode   renewMode
	kind   credential.Kind
	cred   credentialRow
	// use is the row of the target's use when the kind issues per holder, and
	// then the row the lease is on; nil otherwise.
	use *useRow
	// ratio is the renew-before ratio the value was judged against, zero for a
	// directory credential.
	ratio float64
	// token is the lease holder this attempt wrote, empty until it holds the
	// lease.
	token string
}

// renewResult is what the call under the lease answered: the renewer's result
// or the directory refresh's error, and the clock's readings around the call.
type renewResult struct {
	renewed  credential.Renewed
	err      error
	started  time.Time
	returned time.Time
}

// renewValue is the value a renewal judges. issuedAt and expiresAt are epoch
// milliseconds of the manager's clock; a nil expiresAt is a value that does not
// expire.
type renewValue struct {
	present   bool
	issuedAt  *int64
	expiresAt *int64
}

// value is the attempt's value: the use row's when the kind issues per holder,
// the credential row's otherwise.
func (a *renewAttempt) value() renewValue {
	if a.use != nil {
		return renewValue{present: a.use.Value != "", issuedAt: a.use.ValueIssuedAt, expiresAt: a.use.ValueExpiresAt}
	}
	return renewValue{present: a.cred.Value != "", issuedAt: a.cred.ValueIssuedAt, expiresAt: a.cred.ValueExpiresAt}
}

// unexpired reports whether there is a value and it has not expired at now.
func (v renewValue) unexpired(now time.Time) bool {
	return v.present && (v.expiresAt == nil || *v.expiresAt > now.UnixMilli())
}

// renewDue reports whether v must be issued or renewed at now. A missing value
// is due. A value without an expiry, or one that expires no earlier than
// deadline, the credential's own expiry, is never due. Otherwise it is due
// when its remaining lifetime is below ratio of its whole lifetime; a value
// whose lifetime cannot be told is due.
func renewDue(v renewValue, deadline *int64, ratio float64, now time.Time) bool {
	if !v.present {
		return true
	}
	if v.expiresAt == nil {
		return false
	}
	if deadline != nil && *v.expiresAt >= *deadline {
		return false
	}
	if v.issuedAt == nil || *v.expiresAt <= *v.issuedAt {
		return true
	}
	remaining := *v.expiresAt - now.UnixMilli()
	return float64(remaining)/float64(*v.expiresAt-*v.issuedAt) < ratio
}

// renewRatio returns the ratio a value referenced by uses with these
// renew-before ratios is judged against: the largest, a zero taking fallback
// first. It reports false when there is none.
func renewRatio(ratios []float64, fallback float64) (float64, bool) {
	if len(ratios) == 0 {
		return 0, false
	}
	largest := 0.0
	for _, r := range ratios {
		if r == 0 {
			r = fallback
		}
		largest = max(largest, r)
	}
	return largest, true
}

// renewFailure is what a foreground renewal answers while the last failure's
// backoff runs and there is no unexpired value.
func renewFailure(lastError string) error {
	if lastError == renewCauseBadParams {
		return fmt.Errorf("credential.manager: the third party refused the params of the last renewal: %w",
			credential.ErrBadParams)
	}
	return fmt.Errorf("credential.manager: the last renewal failed and the next attempt is not due: %w",
		credential.ErrUpstream)
}

// renew judges the target and, when its value is due, renews it under a lease.
// A judgment that finds nothing to do takes no lease and writes nothing. A
// target without a holder names no value of a kind that issues per holder, so
// there is nothing to do for it. It answers nil when it has done its work or
// there was none; the errors are listed with the renewer seam.
func (r renewEntry) renew(ctx context.Context, t renewTarget, mode renewMode) error {
	entered, err := r.m.catalog.Enter(ctx, tenant.ID(t.tenant))
	if errors.Is(err, tenant.ErrTenantDisabled) || errors.Is(err, tenant.ErrTenantDeleted) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("credential.manager: renewing credential %s: entering tenant %s: %w",
			t.credentialID, t.tenant, err)
	}
	a, err := r.decide(entered, t, mode)
	if a == nil || err != nil {
		return err
	}
	if a, err = r.acquire(entered, a); a == nil || err != nil {
		return err
	}
	token := a.token
	reread, err := r.decide(entered, t, mode)
	if reread == nil || err != nil {
		return errors.Join(err, r.releaseLease(r.session(context.WithoutCancel(entered)), a))
	}
	reread.token = token
	return r.call(entered, reread)
}

// decide reads the target's rows and judges them before any lease. A nil
// attempt with a nil error is nothing to do; a nil attempt with an error is the
// answer of the call.
func (r renewEntry) decide(ctx context.Context, t renewTarget, mode renewMode) (*renewAttempt, error) {
	cred, found, err := r.readCredential(ctx, t.tenant, t.credentialID)
	if err != nil || !found {
		return nil, err
	}
	kind, ok := r.renewable(ctx, cred)
	if !ok {
		return nil, nil
	}
	a := &renewAttempt{target: t, mode: mode, kind: kind, cred: cred}
	now := r.m.clock.Now()
	if kind.Renewer == nil {
		if cred.NextAttemptAt != nil && *cred.NextAttemptAt > now.UnixMilli() {
			return nil, nil
		}
		return a, nil
	}
	nextAttempt, lastError := cred.NextAttemptAt, cred.LastError
	if kind.Renewer.PerHolder() {
		if t.holder == (credential.Holder{}) || t.alias == "" {
			return nil, nil
		}
		use, useFound, useErr := r.readUse(ctx, t)
		if useErr != nil || !useFound || use.CredentialID != cred.ID || use.CredentialDeleted {
			return nil, useErr
		}
		a.use = &use
		a.ratio, _ = renewRatio([]float64{use.RenewBefore}, r.m.tunables.renewBefore(ctx))
		nextAttempt, lastError = use.NextAttemptAt, use.LastError
	} else {
		ratios, ratiosErr := r.referencingRatios(ctx, t.tenant, cred.ID)
		if ratiosErr != nil {
			return nil, ratiosErr
		}
		if a.ratio, ok = renewRatio(ratios, r.m.tunables.renewBefore(ctx)); !ok {
			return nil, nil
		}
	}
	value := a.value()
	if !renewDue(value, cred.ExpiresAt, a.ratio, now) {
		return nil, nil
	}
	if nextAttempt != nil && *nextAttempt > now.UnixMilli() {
		if mode == renewBackground || value.unexpired(now) {
			return nil, nil
		}
		return nil, renewFailure(lastError)
	}
	return a, nil
}

// renewable returns the kind of a credential that renewal serves: valid, not
// being deleted, available, and of a kind with a renewer or a directory.
func (r renewEntry) renewable(ctx context.Context, cred credentialRow) (credential.Kind, bool) {
	if cred.Deleting || cred.State != string(credential.StateValid) {
		return credential.Kind{}, false
	}
	kind, ok := r.m.kinds.lookup(cred.Kind)
	if !ok || (kind.Renewer == nil && kind.Dir == nil) {
		return credential.Kind{}, false
	}
	if r.m.kinds.unavailable(ctx, cred) != "" {
		return credential.Kind{}, false
	}
	return kind, true
}

// call makes the leased attempt's call within its time limit, renew-timeout
// for a renewer and refresh-timeout for a directory refresh, and hands the
// result to the commit. A row that does not decode releases the lease and is
// an internal error.
func (r renewEntry) call(ctx context.Context, a *renewAttempt) error {
	if a.kind.Renewer == nil {
		callCtx, cancel := clock.WithTimeout(ctx, r.m.clock, r.m.tunables.refreshTimeout(ctx))
		started := r.m.clock.Now()
		err := r.m.dirs.refresh(callCtx, a.cred, a.mode)
		cancel()
		return r.commitRenewal(ctx, a, renewResult{err: err, started: started, returned: r.m.clock.Now()})
	}
	state, err := decodeObject[[]byte](a.cred.ID, "fields", a.cred.Fields)
	var params map[string]string
	if err == nil && a.use != nil {
		params, err = decodeObject[string](a.use.HolderKind+"/"+a.use.HolderID+"/"+a.use.Alias, "params", a.use.Params)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("credential.manager: renewing credential %s: %w", a.cred.ID, err),
			r.releaseLease(r.session(context.WithoutCancel(ctx)), a))
	}
	support := r.m.kinds.support(ctx, a.cred.Kind, a.target.tenant, a.cred.Provider)
	callCtx, cancel := clock.WithTimeout(ctx, r.m.clock, r.m.tunables.renewTimeout(ctx))
	started := r.m.clock.Now()
	renewed, err := a.kind.Renewer.Renew(callCtx, support, state, params)
	cancel()
	return r.commitRenewal(ctx, a, renewResult{renewed: renewed, err: err, started: started, returned: r.m.clock.Now()})
}

// commitRenewal is the commit of a leased attempt's result. It answers
// errNotImplemented and leaves the lease to expire.
func (r renewEntry) commitRenewal(context.Context, *renewAttempt, renewResult) error {
	return errNotImplemented
}
