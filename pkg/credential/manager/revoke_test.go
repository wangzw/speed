package manager

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// revokeOtherHolder is a second holder of the revocation cases.
var revokeOtherHolder = credential.Holder{Kind: "sandbox", ID: "sbx-2"}

// newRevokeRig returns a renewRig that also keeps the real revoker.
func newRevokeRig(t *testing.T, e engine, opts ...testOption) *renewRig {
	t.Helper()
	return newRenewRig(t, e, append([]testOption{withRealConstructors("newRevoker")}, opts...)...)
}

// revokeSeed inserts the revocation id of credentialID in tenantID, issued to
// holder's use "git" under a per-holder kind and marked must-revoke, whose
// state is {"refresh": credentialID} and whose value is {"token": id}, after
// change adjusts it.
func revokeSeed(t *testing.T, r *renewRig, tenantID, id, credentialID string, holder credential.Holder, change func(*revocationRow)) {
	t.Helper()
	state, err := encodeObject("state", map[string][]byte{"refresh": []byte(credentialID)})
	stateText := tablesMustEncode(t, state, err)
	value, err := encodeObject("value", map[string][]byte{"token": []byte(id)})
	row := revocationRow{
		TenantID: tenant.ID(tenantID), ID: id, CredentialID: credentialID,
		HolderKind: holder.Kind, HolderID: holder.ID, Alias: "git", Kind: renewPerHolderKind,
		State: stateText, Value: tablesMustEncode(t, value, err),
		ValueExpiresAt: new(testEpoch.Add(time.Hour).UnixMilli()), MustRevoke: true,
	}
	if change != nil {
		change(&row)
	}
	tablesMustCreate(t, r.database, "revocation "+id, &row)
}

// revokeRows reads the revocation rows of tenantID, keyed by ID.
func revokeRows(t *testing.T, r *renewRig, tenantID string) map[string]revocationRow {
	t.Helper()
	var rows []revocationRow
	if err := r.database.session(t).Where("tenant_id = ?", tenantID).Find(&rows).Error; err != nil {
		t.Fatalf("reading the revocations of %s: %v", tenantID, err)
	}
	out := make(map[string]revocationRow, len(rows))
	for _, row := range rows {
		out[row.ID] = row
	}
	return out
}

// revokeTokens returns the "token" field of each Revoke call of renewer,
// sorted.
func revokeTokens(renewer *testRenewer) []string {
	var out []string
	for _, c := range renewer.revokeCalls.all() {
		out = append(out, string(c.Fields["token"]))
	}
	slices.Sort(out)
	return out
}

// revokeRowIDs returns the keys of rows, sorted.
func revokeRowIDs(rows map[string]revocationRow) []string {
	out := make([]string, 0, len(rows))
	for id := range rows {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// revokeMust fails the case unless revokeMarked answers nil.
func revokeMust(t *testing.T, r *renewRig, tenantID string, sel revokeSelector) {
	t.Helper()
	if err := r.m.revoker.revokeMarked(t.Context(), tenantID, sel); err != nil {
		t.Fatalf("revokeMarked(%s, %+v) = %v, want nil", tenantID, sel, err)
	}
}

// revokeFailing makes every Revoke of renewer fail as a third party out of
// reach does.
func revokeFailing(renewer *testRenewer) {
	renewer.revokeFn = func(context.Context, credential.Support, map[string][]byte, map[string][]byte) error {
		return errTransient
	}
}

// TestRevokeMarkedRevokesByCredential checks that selecting a credential
// revokes and deletes the marked rows of that credential only, and that a row
// that does not decode is an internal error that does not stop the others.
func TestRevokeMarkedRevokesByCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		for _, id := range []string{"c1", "c2", "c3"} {
			r.seedCredential(t, renewTenant, id, renewPerHolderKind, nil)
		}
		revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, nil)
		revokeSeed(t, r, renewTenant, "r2", "c1", revokeOtherHolder, nil)
		revokeSeed(t, r, renewTenant, "r3", "c2", renewHolder, nil)

		revokeMust(t, r, renewTenant, revokeSelector{credentialID: "c1"})
		if got := revokeTokens(r.perHolder); !slices.Equal(got, []string{"r1", "r2"}) {
			t.Errorf("Revoke got the values %v, want those of r1 and r2", got)
		}
		for _, c := range r.perHolder.revokeCalls.all() {
			if len(c.State) != 1 || string(c.State["refresh"]) != "c1" {
				t.Errorf("Revoke got the state %q, want the row's {refresh: c1}", c.State)
			}
		}
		if got := revokeRowIDs(revokeRows(t, r, renewTenant)); !slices.Equal(got, []string{"r3"}) {
			t.Errorf("the revocations left are %v, want only r3 of the other credential", got)
		}

		t.Run("a row that does not decode", func(t *testing.T) {
			revokeSeed(t, r, renewTenant, "r4", "c3", renewHolder, func(row *revocationRow) { row.State = "not-json" })
			revokeSeed(t, r, renewTenant, "r5", "c3", revokeOtherHolder, nil)
			err := r.m.revoker.revokeMarked(t.Context(), renewTenant, revokeSelector{credentialID: "c3"})
			if err == nil || !strings.Contains(err.Error(), "does not decode") {
				t.Fatalf("revokeMarked = %v, want the internal error of the undecodable state", err)
			}
			if errors.Is(err, credential.ErrUpstream) || errors.Is(err, credential.ErrNotFound) {
				t.Errorf("the internal error %v wraps a sentinel", err)
			}
			rows := revokeRows(t, r, renewTenant)
			if got := revokeRowIDs(rows); !slices.Equal(got, []string{"r3", "r4"}) {
				t.Errorf("the revocations left are %v, want r3 and the undecodable r4", got)
			}
			if rows["r4"].Attempts != 0 || rows["r4"].NextAttemptAt != nil {
				t.Errorf("the undecodable row was counted as a failure: attempts %d, next %v",
					rows["r4"].Attempts, rows["r4"].NextAttemptAt)
			}
		})
	})
}

// TestRevokeMarkedRevokesByHolder checks that selecting a holder revokes the
// marked rows of that holder, across its credentials, and no other holder's.
func TestRevokeMarkedRevokesByHolder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
		r.seedCredential(t, renewTenant, "c2", renewPerHolderKind, nil)
		revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, nil)
		revokeSeed(t, r, renewTenant, "r2", "c2", renewHolder, nil)
		revokeSeed(t, r, renewTenant, "r3", "c1", revokeOtherHolder, nil)
		revokeSeed(t, r, renewTenant, "r4", "c1", credential.Holder{Kind: "agent", ID: renewHolder.ID}, nil)

		revokeMust(t, r, renewTenant, revokeSelector{holder: renewHolder})
		if got := revokeTokens(r.perHolder); !slices.Equal(got, []string{"r1", "r2"}) {
			t.Errorf("Revoke got the values %v, want those of r1 and r2", got)
		}
		if got := revokeRowIDs(revokeRows(t, r, renewTenant)); !slices.Equal(got, []string{"r3", "r4"}) {
			t.Errorf("the revocations left are %v, want r3 and r4 of the other holders", got)
		}
	})
}

// TestRevokeMarkedLeavesUnmarkedRows checks that a row not marked must-revoke
// is neither revoked nor changed by either selector, and that a selector that
// names neither or both selects nothing and answers an error.
func TestRevokeMarkedLeavesUnmarkedRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
		revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, func(row *revocationRow) { row.MustRevoke = false })
		revokeSeed(t, r, renewTenant, "r2", "c1", renewHolder, nil)

		for _, sel := range []revokeSelector{{}, {credentialID: "c1", holder: renewHolder}} {
			if err := r.m.revoker.revokeMarked(t.Context(), renewTenant, sel); !errors.Is(err, errRevokeSelector) {
				t.Errorf("revokeMarked(%+v) = %v, want errRevokeSelector", sel, err)
			}
		}
		if n := r.perHolder.revokeCalls.count(); n != 0 {
			t.Fatalf("an invalid selector made %d Revoke calls, want none", n)
		}

		revokeMust(t, r, renewTenant, revokeSelector{credentialID: "c1"})
		revokeMust(t, r, renewTenant, revokeSelector{holder: renewHolder})
		if got := revokeTokens(r.perHolder); !slices.Equal(got, []string{"r2"}) {
			t.Errorf("Revoke got the values %v, want only that of the marked r2", got)
		}
		rows := revokeRows(t, r, renewTenant)
		unmarked, kept := rows["r1"]
		if !kept || len(rows) != 1 {
			t.Fatalf("the revocations left are %v, want only the unmarked r1", revokeRowIDs(rows))
		}
		if unmarked.Attempts != 0 || unmarked.NextAttemptAt != nil || unmarked.MustRevoke {
			t.Errorf("the unmarked row changed: %+v", unmarked)
		}
	})
}

// TestRevokeMarkedBacksOffOnFailure checks that a failed revocation is not
// answered as an error, is counted on the row and backs off from 10 seconds,
// doubling to at most 5 minutes, that a row not yet due is left alone, and
// that a failure another replica counted first is not counted again.
func TestRevokeMarkedBacksOffOnFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.tunables.RevokeAttempts = 100
		revokeFailing(r.perHolder)
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
		revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, nil)
		sel := revokeSelector{credentialID: "c1"}

		waits := []time.Duration{
			10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second,
			160 * time.Second, 5 * time.Minute, 5 * time.Minute,
		}
		for i, wait := range waits {
			revokeMust(t, r, renewTenant, sel)
			calls := r.perHolder.revokeCalls.count()
			if calls != i+1 {
				t.Fatalf("failure %d: %d Revoke calls, want %d", i+1, calls, i+1)
			}
			row := revokeRows(t, r, renewTenant)["r1"]
			if row.Attempts != int64(i+1) {
				t.Errorf("failure %d: attempts = %d", i+1, row.Attempts)
			}
			if want := r.manual.Now().Add(wait).UnixMilli(); row.NextAttemptAt == nil || *row.NextAttemptAt != want {
				t.Fatalf("failure %d: next_attempt_at = %v, want %d, %s from now", i+1, row.NextAttemptAt, want, wait)
			}
			r.manual.Advance(wait - time.Millisecond)
			revokeMust(t, r, renewTenant, sel)
			if n := r.perHolder.revokeCalls.count(); n != calls {
				t.Fatalf("failure %d: a row not yet due was revoked again", i+1)
			}
			r.manual.Advance(time.Millisecond)
		}
		warns := r.logs.lines(slog.LevelWarn, "a revocation failed")
		if len(warns) != len(waits) {
			t.Errorf("logged %d Warn lines for the failures, want %d", len(warns), len(waits))
		}
		for _, line := range warns {
			if !strings.Contains(line, "credential_id=c1") || !strings.Contains(line, "cause=upstream") {
				t.Errorf("the Warn line %q lacks the credential or the cause", line)
			}
		}
		if lines := r.logs.lines(slog.LevelError, ""); len(lines) != 0 {
			t.Errorf("logged Error lines below the attempt limit: %q", lines)
		}

		t.Run("another replica counted first", func(t *testing.T) {
			r.seedCredential(t, renewTenant, "c2", renewPerHolderKind, nil)
			revokeSeed(t, r, renewTenant, "r2", "c2", renewHolder, nil)
			r.perHolder.revokeFn = func(context.Context, credential.Support, map[string][]byte, map[string][]byte) error {
				err := r.database.session(t).Model(&revocationRow{}).Where("tenant_id = ? AND id = ?", renewTenant, "r2").
					Update("attempts", 1).Error
				if err != nil {
					t.Errorf("counting the failure as another replica: %v", err)
				}
				return errTransient
			}
			before := len(r.logs.lines(slog.LevelWarn, "a revocation failed"))
			revokeMust(t, r, renewTenant, revokeSelector{credentialID: "c2"})
			row := revokeRows(t, r, renewTenant)["r2"]
			if row.Attempts != 1 || row.NextAttemptAt != nil {
				t.Errorf("the row reads attempts %d, next %v; want the other replica's count alone", row.Attempts, row.NextAttemptAt)
			}
			if after := len(r.logs.lines(slog.LevelWarn, "a revocation failed")); after != before {
				t.Errorf("a failure another replica counted was logged again")
			}
		})
	})
}

// TestRevokeMarkedGivesUpAtTheAttemptLimit checks that the failure that brings
// the count to revoke-attempts deletes the row and logs an Error.
func TestRevokeMarkedGivesUpAtTheAttemptLimit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.tunables.RevokeAttempts = 3
		revokeFailing(r.perHolder)
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
		revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, nil)
		sel := revokeSelector{credentialID: "c1"}

		for failure := int64(1); failure < 3; failure++ {
			revokeMust(t, r, renewTenant, sel)
			row, kept := revokeRows(t, r, renewTenant)["r1"]
			if !kept || row.Attempts != failure {
				t.Fatalf("after failure %d the row is kept %v with attempts %d", failure, kept, row.Attempts)
			}
			r.manual.Advance(renewBackoff(failure))
		}
		if lines := r.logs.lines(slog.LevelError, ""); len(lines) != 0 {
			t.Fatalf("logged Error lines before the limit: %q", lines)
		}
		revokeMust(t, r, renewTenant, sel)
		if rows := revokeRows(t, r, renewTenant); len(rows) != 0 {
			t.Errorf("the revocations left are %v, want none once the limit is reached", revokeRowIDs(rows))
		}
		errs := r.logs.lines(slog.LevelError, "given up")
		if len(errs) != 1 || !strings.Contains(errs[0], "credential_id=c1") {
			t.Errorf("logged the Error lines %q, want one naming credential c1", errs)
		}
		if n := r.perHolder.revokeCalls.count(); n != 3 {
			t.Errorf("Revoke was called %d times, want 3", n)
		}
	})
}

// TestRevokeMarkedCountsMissingKindAsFailure checks that a row whose kind is
// not enabled, or has no renewer, is counted as a failure without a call and
// deleted only at the attempt limit.
func TestRevokeMarkedCountsMissingKindAsFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.tunables.RevokeAttempts = 2
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
		revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, func(row *revocationRow) { row.Kind = "retired-kind" })
		revokeSeed(t, r, renewTenant, "r2", "c1", revokeOtherHolder, func(row *revocationRow) { row.Kind = renewStaticKind })
		sel := revokeSelector{credentialID: "c1"}

		revokeMust(t, r, renewTenant, sel)
		rows := revokeRows(t, r, renewTenant)
		for _, id := range []string{"r1", "r2"} {
			row, kept := rows[id]
			if !kept || row.Attempts != 1 || row.NextAttemptAt == nil ||
				*row.NextAttemptAt != r.manual.Now().Add(renewBackoff(1)).UnixMilli() {
				t.Errorf("row %s after one failure: kept %v, %+v", id, kept, row)
			}
		}
		for cause, want := range map[string]int{"cause=kind-missing": 1, "cause=no-renewer": 1} {
			got := 0
			for _, line := range r.logs.lines(slog.LevelWarn, "a revocation failed") {
				if strings.Contains(line, cause) {
					got++
				}
			}
			if got != want {
				t.Errorf("logged %d Warn lines with %s, want %d", got, cause, want)
			}
		}
		if lines := r.logs.lines(slog.LevelError, ""); len(lines) != 0 {
			t.Fatalf("logged Error lines before the limit: %q", lines)
		}

		r.manual.Advance(renewBackoff(1))
		revokeMust(t, r, renewTenant, sel)
		if rows = revokeRows(t, r, renewTenant); len(rows) != 0 {
			t.Errorf("the revocations left are %v, want none at the limit", revokeRowIDs(rows))
		}
		if n := len(r.logs.lines(slog.LevelError, "given up")); n != 2 {
			t.Errorf("logged %d Error lines at the limit, want 2", n)
		}
		if n := r.perHolder.revokeCalls.count() + r.shared.revokeCalls.count(); n != 0 {
			t.Errorf("a renewer was called %d times for a row without a usable kind", n)
		}
	})
}

// TestRevokeMarkedUsesTheCredentialsProvider checks what Revoke receives: the
// row's state and value, the row's tenant, the outbound client of the
// credential's provider, and a context that renew-timeout bounds.
func TestRevokeMarkedUsesTheCredentialsProvider(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e, withConfig(config{providers: map[string]provider{"github": {name: "github"}}}))
		github := &http.Client{Timeout: time.Second}
		registryOf(t, r.m).providers = map[string]*http.Client{"github": github}
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, func(row *credentialRow) { row.Provider = "github" })
		r.seedCredential(t, renewTenant, "c2", renewPerHolderKind, nil)
		revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, nil)
		revokeSeed(t, r, renewTenant, "r2", "c2", renewHolder, func(row *revocationRow) { row.Value = "" })

		revokeMust(t, r, renewTenant, revokeSelector{holder: renewHolder})
		calls := map[string]testRevokeCall{}
		for _, c := range r.perHolder.revokeCalls.all() {
			calls[string(c.State["refresh"])] = c
		}
		if len(calls) != 2 {
			t.Fatalf("Revoke was called for %v, want c1 and c2", calls)
		}
		if c := calls["c1"]; c.Support.HTTP != github || string(c.Fields["token"]) != "r1" || len(c.Fields) != 1 {
			t.Errorf("the revocation of c1 got HTTP %p and fields %q, want the github client and {token: r1}",
				c.Support.HTTP, c.Fields)
		}
		if c := calls["c2"]; c.Support.HTTP != r.m.kinds.providerClient("") || c.Fields != nil {
			t.Errorf("the revocation of c2 got HTTP %p and fields %q, want the public client and nil",
				c.Support.HTTP, c.Fields)
		}
		for id, c := range calls {
			if c.Support.Tenant != renewTenant || len(c.State) != 1 {
				t.Errorf("the revocation of %s got tenant %q and state %q", id, c.Support.Tenant, c.State)
			}
		}

		t.Run("renew-timeout bounds the call", func(t *testing.T) {
			r.seedCredential(t, renewTenant, "c3", renewPerHolderKind, nil)
			revokeSeed(t, r, renewTenant, "r3", "c3", renewHolder, nil)
			started := make(chan context.Context, 1)
			r.perHolder.revokeFn = func(ctx context.Context, _ credential.Support, _, _ map[string][]byte) error {
				started <- ctx
				<-ctx.Done()
				return ctx.Err()
			}
			done := make(chan error, 1)
			go func() { done <- r.m.revoker.revokeMarked(t.Context(), renewTenant, revokeSelector{credentialID: "c3"}) }()
			callCtx := renewAwait(t, started, "the Revoke call")
			r.manual.Advance(r.tunables.RenewTimeout - time.Millisecond)
			if err := callCtx.Err(); err != nil {
				t.Fatalf("the call ended before renew-timeout: %v", err)
			}
			r.manual.Advance(time.Millisecond)
			if err := renewAwait(t, done, "the end of revokeMarked"); err != nil {
				t.Errorf("revokeMarked = %v, want nil for a call that timed out", err)
			}
			if row := revokeRows(t, r, renewTenant)["r3"]; row.Attempts != 1 {
				t.Errorf("the timed-out revocation reads attempts %d, want 1", row.Attempts)
			}
		})
	})
}

// TestRevokeMarkedDropsRowsOfRemovedCredentials checks that a row whose
// credential is gone is deleted with a Warn and never revoked.
func TestRevokeMarkedDropsRowsOfRemovedCredentials(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		revokeSeed(t, r, renewTenant, "r1", "gone", renewHolder, nil)

		revokeMust(t, r, renewTenant, revokeSelector{credentialID: "gone"})
		if rows := revokeRows(t, r, renewTenant); len(rows) != 0 {
			t.Errorf("the revocations left are %v, want none", revokeRowIDs(rows))
		}
		if n := r.perHolder.revokeCalls.count(); n != 0 {
			t.Errorf("Revoke was called %d times for a credential that is gone", n)
		}
		warns := r.logs.lines(slog.LevelWarn, "credential that is gone")
		if len(warns) != 1 || !strings.Contains(warns[0], "credential_id=gone") {
			t.Errorf("logged the Warn lines %q, want one naming credential gone", warns)
		}
	})
}

// TestRevokeMarkedStaysInsideTheTenant checks that the rows of another tenant
// with the same credential and holder are not selected.
func TestRevokeMarkedStaysInsideTheTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		const other = "globex"
		r.enter(t, other)
		for _, tenantID := range []string{renewTenant, other} {
			r.seedCredential(t, tenantID, "c1", renewPerHolderKind, nil)
			revokeSeed(t, r, tenantID, "r1", "c1", renewHolder, nil)
		}

		revokeMust(t, r, renewTenant, revokeSelector{credentialID: "c1"})
		revokeMust(t, r, renewTenant, revokeSelector{holder: renewHolder})
		calls := r.perHolder.revokeCalls.all()
		if len(calls) != 1 || calls[0].Support.Tenant != renewTenant {
			t.Fatalf("Revoke calls %+v, want one in %s", calls, renewTenant)
		}
		if rows := revokeRows(t, r, renewTenant); len(rows) != 0 {
			t.Errorf("the revocations left in %s are %v, want none", renewTenant, revokeRowIDs(rows))
		}
		if rows := revokeRows(t, r, other); len(rows) != 1 {
			t.Fatalf("the revocations left in %s are %v, want its own r1", other, revokeRowIDs(rows))
		}

		revokeMust(t, r, other, revokeSelector{credentialID: "c1"})
		calls = r.perHolder.revokeCalls.all()
		if len(calls) != 2 || calls[1].Support.Tenant != other {
			t.Errorf("Revoke calls %+v, want the second in %s", calls, other)
		}
		if rows := revokeRows(t, r, other); len(rows) != 0 {
			t.Errorf("the revocations left in %s are %v, want none", other, revokeRowIDs(rows))
		}
	})
}

// TestRevokeMarkedWorksInDisabledTenant checks that the marked rows of a
// disabled tenant are still revoked.
func TestRevokeMarkedWorksInDisabledTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRevokeRig(t, e)
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
		revokeSeed(t, r, renewTenant, "r1", "c1", renewHolder, nil)
		if err := r.database.roster.SetStatus(t.Context(), renewTenant, tenant.StatusDisabled); err != nil {
			t.Fatalf("disabling the tenant: %v", err)
		}

		revokeMust(t, r, renewTenant, revokeSelector{credentialID: "c1"})
		calls := r.perHolder.revokeCalls.all()
		if len(calls) != 1 || calls[0].Support.Tenant != renewTenant {
			t.Errorf("Revoke calls %+v, want one in the disabled tenant", calls)
		}
		if rows := revokeRows(t, r, renewTenant); len(rows) != 0 {
			t.Errorf("the revocations left are %v, want none", revokeRowIDs(rows))
		}
	})
}
