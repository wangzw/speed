package manager

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
)

// newSnapshotCaseManager builds a test manager with holdValidationKinds over
// signer, whose logger writes into the returned buffer, and returns it with a
// context in valueCaseTenant.
func newSnapshotCaseManager(t *testing.T, e engine, signer *testSigner, opts ...testOption) (*testManager, context.Context,
	*bytes.Buffer,
) {
	t.Helper()
	tm := newTestManager(t, e, append([]testOption{withKinds(holdValidationKinds(signer)...)}, opts...)...)
	var logs bytes.Buffer
	tm.m.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return tm, tm.enter(t, valueCaseTenant), &logs
}

// snapshotCaseTake runs Snapshot for valueCaseHolder and fails the case on an
// error or on a sequence other than sequence.
func snapshotCaseTake(t *testing.T, tm *testManager, ctx context.Context, sequence int64) credential.Snapshot {
	t.Helper()
	got, err := tm.m.Snapshot(ctx, valueCaseHolder)
	if err != nil {
		t.Fatalf("Snapshot = %v, want a snapshot", err)
	}
	if got.Sequence != sequence {
		t.Fatalf("Snapshot.Sequence = %d, want %d", got.Sequence, sequence)
	}
	return got
}

// snapshotCaseValue is the value valueCaseToken of version expiring at
// expiresAt, as a state that hands it out carries it.
func snapshotCaseValue(version, expiresAt int64) credential.Value {
	return credential.Value{Fields: valueCaseToken(), Version: version, ExpiresAt: instantOf(new(expiresAt))}
}

// snapshotSituationCase is one situation Snapshot is asked about: the
// credential c-1 and the use a of valueCaseHolder, as edit leaves them. For a
// value credential the use holds valueCaseToken with version 2.
type snapshotSituationCase struct {
	name string
	// noRow leaves the credential row out.
	noRow     bool
	handedOut bool
	// expired makes the value expire at the clock's start.
	expired bool
	// unavailable makes the signer report that the credential cannot sign.
	unavailable bool
	edit        func(row *credentialRow, use *useRow)
	// tenant is "", "disabled" or "deleted".
	tenant string
	// outcome and reason are the state Snapshot gives the alias; a state that
	// hands out a value carries valueCaseToken.
	outcome credential.Outcome
	reason  credential.Reason
}

// snapshotCaseSituations runs Snapshot for each case on every engine, with c-1
// of kind and form. It checks the state of the alias, that the sequence is
// the holder's, that handed_out is set only by a state that hands out a value
// and that nothing is renewed.
func snapshotCaseSituations(t *testing.T, kind string, form credential.Form, cases []snapshotSituationCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				signer := newTestSigner()
				if c.unavailable {
					signer.availableFn = func(context.Context, credential.Support, map[string][]byte) (credential.Reason, bool) {
						return "", false
					}
				}
				tm, ctx, logs := newSnapshotCaseManager(t, e, signer)
				row := valueCaseCredential("c-1", kind, form)
				expiresAt := valueCaseLive
				if c.expired {
					expiresAt = tablesNow
				}
				var use *useRow
				if form == credential.FormValue {
					use = valueCaseUse(t, "a", "c-1", expiresAt)
					use.Version = 2
				} else {
					use = valueCaseUse(t, "a", "c-1", 0)
				}
				use.HandedOut = c.handedOut
				if c.edit != nil {
					c.edit(row, use)
				}
				rows := []any{use}
				if !c.noRow {
					rows = append(rows, row)
				}
				valueCaseSeed(t, tm, rows...)
				valueCaseSetTenant(t, tm, c.tenant)

				got, err := tm.m.Snapshot(ctx, valueCaseHolder)
				valueCaseNoSecret(t, err, logs)
				if err != nil {
					t.Fatalf("Snapshot = %v, want a snapshot", err)
				}
				want := credential.UseState{Outcome: c.outcome, Reason: c.reason}
				handsOut := c.outcome == credential.OutcomeValue || c.outcome == credential.OutcomeKeep
				if handsOut {
					want.Value = snapshotCaseValue(2, expiresAt)
				}
				wantSnapshot := credential.Snapshot{Sequence: 1, Uses: map[string]credential.UseState{"a": want}}
				if !reflect.DeepEqual(got, wantSnapshot) {
					t.Fatalf("Snapshot = %+v, want %+v", got, wantSnapshot)
				}
				if after := valueCaseReadUse(t, tm, "a"); after.HandedOut != (c.handedOut || handsOut) {
					t.Errorf("handed_out = %v, want %v", after.HandedOut, c.handedOut || handsOut)
				}
				if n := tm.renewer.renewCalls.count(); n != 0 {
					t.Errorf("Snapshot called renew %d times, want none", n)
				}
			})
		})
	}
}

// snapshotCaseWithheld are the edits that make c-1 withheld, by reason.
var snapshotCaseWithheld = []struct {
	reason credential.Reason
	edit   func(row *credentialRow, use *useRow)
}{
	{credential.ReasonAccountDisabled, func(row *credentialRow, _ *useRow) { row.AccountDisabled = true }},
	{credential.ReasonMembershipSuspended, func(row *credentialRow, _ *useRow) { row.MembershipSuspended = true }},
	{credential.ReasonKindMissing, func(row *credentialRow, _ *useRow) { row.Kind = "gone" }},
	{credential.ReasonProviderMissing, func(row *credentialRow, _ *useRow) { row.Provider = "nowhere" }},
}

// snapshotCaseDeletedUse marks the use as pointing at a deleted credential.
func snapshotCaseDeletedUse(_ *credentialRow, use *useRow) { use.CredentialDeleted = true }

// snapshotCaseDeleting marks the credential as being deleted.
func snapshotCaseDeleting(row *credentialRow, _ *useRow) { row.Deleting = true }

// snapshotCaseDisabled marks the credential as disabled.
func snapshotCaseDisabled(row *credentialRow, _ *useRow) { row.Disabled = true }

// snapshotCaseInvalid marks the credential as invalid.
func snapshotCaseInvalid(row *credentialRow, _ *useRow) { row.State = string(credential.StateInvalid) }

// TestSnapshotValueOutcomes checks the state of a value alias in every row of
// the table of situations other than the withheld ones.
func TestSnapshotValueOutcomes(t *testing.T) {
	none := credential.OutcomeNone
	snapshotCaseSituations(t, "per-holder", credential.FormValue, []snapshotSituationCase{
		{name: "tenant deleted", handedOut: true, tenant: "deleted", outcome: none},
		{
			name: "credential deleted", noRow: true, handedOut: true, edit: snapshotCaseDeletedUse,
			outcome: none, reason: credential.ReasonDeleted,
		},
		{name: "credential row gone", noRow: true, handedOut: true, outcome: none, reason: credential.ReasonDeleted},
		{name: "deleting", handedOut: true, edit: snapshotCaseDeleting, outcome: none, reason: credential.ReasonDeleted},
		{name: "disabled", handedOut: true, edit: snapshotCaseDisabled, outcome: none, reason: credential.ReasonDisabled},
		{name: "tenant disabled unexpired", tenant: "disabled", outcome: credential.OutcomeValue},
		{name: "tenant disabled expired", expired: true, tenant: "disabled", outcome: none, reason: credential.ReasonTenantDisabled},
		{name: "invalid unexpired", edit: snapshotCaseInvalid, outcome: credential.OutcomeValue},
		{name: "invalid expired", expired: true, edit: snapshotCaseInvalid, outcome: none, reason: credential.ReasonInvalid},
		{name: "valid", outcome: credential.OutcomeValue},
		{name: "valid expired", expired: true, outcome: none, reason: credential.ReasonPending},
		{
			name: "tenant deleted before deleting and disabled", handedOut: true, tenant: "deleted", outcome: none,
			edit: func(row *credentialRow, _ *useRow) { row.Deleting, row.Disabled = true, true },
		},
		{
			name: "disabled before withheld and tenant disabled", handedOut: true, tenant: "disabled",
			outcome: none, reason: credential.ReasonDisabled,
			edit: func(row *credentialRow, _ *useRow) { row.Disabled, row.AccountDisabled = true, true },
		},
	})
}

// TestSnapshotKeepOutcomes checks that a value alias of a withheld credential
// keeps the value it was handed while that value is unexpired and otherwise
// yields none with the reason.
func TestSnapshotKeepOutcomes(t *testing.T) {
	var cases []snapshotSituationCase
	for _, w := range snapshotCaseWithheld {
		r := string(w.reason)
		cases = append(cases,
			snapshotSituationCase{name: r + " handed out", handedOut: true, edit: w.edit, outcome: credential.OutcomeKeep},
			snapshotSituationCase{name: r + " not handed out", edit: w.edit, outcome: credential.OutcomeNone, reason: w.reason},
			snapshotSituationCase{
				name: r + " handed out expired", handedOut: true, expired: true, edit: w.edit,
				outcome: credential.OutcomeNone, reason: w.reason,
			},
		)
	}
	cases = append(cases, snapshotSituationCase{
		name: "withheld before tenant disabled", handedOut: true, tenant: "disabled",
		edit: snapshotCaseWithheld[0].edit, outcome: credential.OutcomeKeep,
	})
	snapshotCaseSituations(t, "per-holder", credential.FormValue, cases)
}

// TestSnapshotDirectoryOutcomes checks the state of a directory alias in every
// row of the table of situations.
func TestSnapshotDirectoryOutcomes(t *testing.T) {
	none, dir := credential.OutcomeNone, credential.OutcomeDirectory
	cases := []snapshotSituationCase{
		{name: "tenant deleted", tenant: "deleted", outcome: none},
		{name: "credential deleted", noRow: true, edit: snapshotCaseDeletedUse, outcome: none, reason: credential.ReasonDeleted},
		{name: "credential row gone", noRow: true, outcome: none, reason: credential.ReasonDeleted},
		{name: "deleting", edit: snapshotCaseDeleting, outcome: none, reason: credential.ReasonDeleted},
		{name: "disabled", edit: snapshotCaseDisabled, outcome: none, reason: credential.ReasonDisabled},
	}
	for _, w := range snapshotCaseWithheld {
		cases = append(cases, snapshotSituationCase{name: string(w.reason), edit: w.edit, outcome: dir, reason: w.reason})
	}
	cases = append(cases,
		snapshotSituationCase{name: "tenant disabled", tenant: "disabled", outcome: dir},
		snapshotSituationCase{name: "tenant disabled invalid", tenant: "disabled", edit: snapshotCaseInvalid, outcome: dir},
		snapshotSituationCase{name: "invalid", edit: snapshotCaseInvalid, outcome: dir, reason: credential.ReasonInvalid},
		snapshotSituationCase{
			name: "empty", outcome: dir,
			edit: func(row *credentialRow, _ *useRow) { row.State = string(credential.StateEmpty) },
		},
		snapshotSituationCase{name: "valid", outcome: dir},
	)
	snapshotCaseSituations(t, "dir", credential.FormDirectory, cases)
}

// TestSnapshotSigningOutcomes checks that a signing alias is a signer while the
// credential can sign and otherwise none with the reason it cannot.
func TestSnapshotSigningOutcomes(t *testing.T) {
	none := credential.OutcomeNone
	cases := []snapshotSituationCase{
		{name: "can sign", outcome: credential.OutcomeSigner},
		{name: "signer unavailable", unavailable: true, outcome: none, reason: credential.ReasonProviderMissing},
		{name: "disabled", edit: snapshotCaseDisabled, outcome: none, reason: credential.ReasonDisabled},
		{name: "tenant disabled", tenant: "disabled", outcome: none, reason: credential.ReasonTenantDisabled},
		{name: "deleting", edit: snapshotCaseDeleting, outcome: none, reason: credential.ReasonDeleted},
		{name: "credential deleted", noRow: true, edit: snapshotCaseDeletedUse, outcome: none, reason: credential.ReasonDeleted},
		{name: "tenant deleted", tenant: "deleted", outcome: none},
	}
	for _, w := range snapshotCaseWithheld {
		cases = append(cases, snapshotSituationCase{name: string(w.reason), edit: w.edit, outcome: none, reason: w.reason})
	}
	snapshotCaseSituations(t, "signing", credential.FormSigning, cases)
}

// TestSnapshotPendingAndUpstreamReasons checks the reason a value alias of a
// valid credential gives when it has no value to hand out, read from the use
// row for a kind that issues per holder and from the credential row for a
// shared value.
func TestSnapshotPendingAndUpstreamReasons(t *testing.T) {
	cases := []struct {
		name string
		kind string
		// value is the expiry of the value the use or the credential holds; 0
		// is none.
		value int64
		// useError and credentialError are the last_error of the use row and
		// of the credential row; a non-empty one also sets next_attempt_at.
		useError, credentialError string
		// backoff sets next_attempt_at on the use row without a last_error.
		backoff bool
		want    credential.Reason
	}{
		{name: "per holder, no value", kind: "per-holder", want: credential.ReasonPending},
		{name: "per holder, no value, params rejected", kind: "per-holder", useError: "bad-params", want: credential.ReasonBadParams},
		{name: "per holder, no value, upstream failed", kind: "per-holder", useError: "upstream", want: credential.ReasonPending},
		{name: "per holder, expired, no failure", kind: "per-holder", value: tablesNow, want: credential.ReasonPending},
		{
			name: "per holder, expired, upstream failed", kind: "per-holder", value: tablesNow, useError: "upstream",
			want: credential.ReasonUpstream,
		},
		{
			name: "per holder, expired, params rejected", kind: "per-holder", value: tablesNow, useError: "bad-params",
			want: credential.ReasonBadParams,
		},
		{name: "per holder, expired, backing off", kind: "per-holder", value: tablesNow, backoff: true, want: credential.ReasonUpstream},
		{
			name: "per holder, expired, failure only on the credential", kind: "per-holder", value: tablesNow,
			credentialError: "upstream", want: credential.ReasonPending,
		},
		{name: "shared, no value", kind: "shared", want: credential.ReasonPending},
		{name: "shared, no value, params rejected", kind: "shared", credentialError: "bad-params", want: credential.ReasonBadParams},
		{
			name: "shared, expired, upstream failed", kind: "shared", value: tablesNow, credentialError: "upstream",
			want: credential.ReasonUpstream,
		},
		{
			name: "shared, expired, failure only on the use", kind: "shared", value: tablesNow, useError: "upstream",
			want: credential.ReasonPending,
		},
		{name: "static, no fields", kind: "static", want: credential.ReasonPending},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				tm, ctx, _ := newSnapshotCaseManager(t, e, newTestSigner())
				row := valueCaseCredential("c-1", c.kind, credential.FormValue)
				use := valueCaseUse(t, "a", "c-1", 0)
				if c.value != 0 {
					text := valueCaseEncoded(t, valueCaseToken())
					if c.kind == "shared" {
						row.Value, row.ValueIssuedAt, row.ValueExpiresAt = text, new(tablesNow-1000), new(c.value)
					} else {
						use.Value, use.ValueIssuedAt, use.ValueExpiresAt = text, new(tablesNow-1000), new(c.value)
					}
				}
				if c.useError != "" {
					use.LastError, use.NextAttemptAt = c.useError, new(tablesNow+10_000)
				}
				if c.backoff {
					use.NextAttemptAt = new(tablesNow + 10_000)
				}
				if c.credentialError != "" {
					row.LastError, row.NextAttemptAt = c.credentialError, new(tablesNow+10_000)
				}
				valueCaseSeed(t, tm, row, use)

				got := snapshotCaseTake(t, tm, ctx, 1)
				want := credential.UseState{Outcome: credential.OutcomeNone, Reason: c.want}
				if !reflect.DeepEqual(got.Uses["a"], want) {
					t.Fatalf("state of a = %+v, want %+v", got.Uses["a"], want)
				}
			})
		})
	}
}

// snapshotCaseAfterFirstRead registers fn to run once, right after the first
// query of the holder rows or the use rows, whichever comes first.
func snapshotCaseAfterFirstRead(t *testing.T, tm *testManager, fn func() error) {
	t.Helper()
	var fired atomic.Bool
	run := func(tx *gorm.DB) {
		table := tx.Statement.Table
		if (table != holdersTable && table != usesTable) || !fired.CompareAndSwap(false, true) {
			return
		}
		if err := fn(); err != nil {
			_ = tx.AddError(err)
		}
	}
	if err := tm.m.db.Callback().Query().After("gorm:query").Register("test:snapshot-case-after-read", run); err != nil {
		t.Fatalf("registering the query callback: %v", err)
	}
}

// TestSnapshotReadsSequenceFirst checks that a change committed between
// Snapshot's two reads shows in the states while the sequence is the one read
// before it, never a sequence newer than the states. The change issues a value
// to the use and raises the sequence through the real changes seam.
func TestSnapshotReadsSequenceFirst(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newSnapshotCaseManager(t, e, newTestSigner(), withRealConstructors("newChanges"))
		valueCaseSeed(t, tm,
			valueCaseCredential("c-1", "per-holder", credential.FormValue),
			valueCaseUse(t, "a", "c-1", 0),
		)
		issued := valueCaseUse(t, "a", "c-1", valueCaseLive)
		snapshotCaseAfterFirstRead(t, tm, func() error {
			return tm.m.transact(ctx, func(tx *gorm.DB) error {
				err := tx.Model(issued).Select("value", "value_issued_at", "value_expires_at").Updates(issued).Error
				if err != nil {
					return err
				}
				return tm.m.changes.bump(tx, valueCaseTenant, []credential.Holder{valueCaseHolder})
			})
		})

		got, err := tm.m.Snapshot(ctx, valueCaseHolder)
		if err != nil {
			t.Fatalf("Snapshot = %v, want a snapshot", err)
		}
		want := credential.Snapshot{Sequence: 1, Uses: map[string]credential.UseState{
			"a": {Outcome: credential.OutcomeValue, Value: snapshotCaseValue(1, valueCaseLive)},
		}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Snapshot with a change between its reads = %+v, want %+v", got, want)
		}
		key := useHolderKey{Tenant: valueCaseTenant, Kind: valueCaseHolder.Kind, ID: valueCaseHolder.ID}
		if seq := useHolderSequences(t, tm)[key]; seq != 2 {
			t.Fatalf("sequence after the change = %d, want 2", seq)
		}
		if again := snapshotCaseTake(t, tm, ctx, 2); !reflect.DeepEqual(again.Uses, want.Uses) {
			t.Errorf("the next Snapshot = %+v, want the same states with sequence 2", again)
		}
	})
}

// TestSnapshotNeverReturnsExpired checks that a value handed out while
// unexpired is no longer handed out once the clock reaches its expiry, in each
// situation that hands out values.
func TestSnapshotNeverReturnsExpired(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newSnapshotCaseManager(t, e, newTestSigner())
		valid := valueCaseCredential("c-v", "per-holder", credential.FormValue)
		invalid := valueCaseCredential("c-i", "per-holder", credential.FormValue)
		invalid.State = string(credential.StateInvalid)
		withheld := valueCaseCredential("c-w", "per-holder", credential.FormValue)
		withheld.AccountDisabled = true
		shared := valueCaseCredential("c-s", "shared", credential.FormValue)
		shared.Value = valueCaseEncoded(t, valueCaseToken())
		shared.ValueIssuedAt, shared.ValueExpiresAt = new(tablesNow-1000), new(valueCaseLive)
		kept := valueCaseUse(t, "w", "c-w", valueCaseLive)
		kept.HandedOut = true
		valueCaseSeed(t, tm, valid, invalid, withheld, shared,
			valueCaseUse(t, "v", "c-v", valueCaseLive), valueCaseUse(t, "i", "c-i", valueCaseLive), kept,
			valueCaseUse(t, "s", "c-s", 0),
		)

		before := snapshotCaseTake(t, tm, ctx, 1)
		wantBefore := map[string]credential.Outcome{
			"v": credential.OutcomeValue, "i": credential.OutcomeValue, "w": credential.OutcomeKeep, "s": credential.OutcomeValue,
		}
		for alias, outcome := range wantBefore {
			if got := before.Uses[alias]; got.Outcome != outcome || got.Value.Fields == nil {
				t.Errorf("state of %s before the expiry = %+v, want %s with the value", alias, got, outcome)
			}
		}

		tm.manual.Advance(time.Duration(valueCaseLive-tablesNow) * time.Millisecond)
		after := snapshotCaseTake(t, tm, ctx, 1)
		wantAfter := map[string]credential.UseState{
			"v": {Outcome: credential.OutcomeNone, Reason: credential.ReasonPending},
			"i": {Outcome: credential.OutcomeNone, Reason: credential.ReasonInvalid},
			"w": {Outcome: credential.OutcomeNone, Reason: credential.ReasonAccountDisabled},
			"s": {Outcome: credential.OutcomeNone, Reason: credential.ReasonPending},
		}
		if !reflect.DeepEqual(after.Uses, wantAfter) {
			t.Errorf("states at the expiry = %+v, want %+v", after.Uses, wantAfter)
		}
	})
}

// TestSnapshotMarksHandedOut checks that Snapshot marks the aliases whose
// value it hands out, and no other, and raises no sequence.
func TestSnapshotMarksHandedOut(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newSnapshotCaseManager(t, e, newTestSigner(), withRealConstructors("newChanges"))
		static := valueCaseCredential("c-2", "static", credential.FormValue)
		static.Fields = valueCaseEncoded(t, valueCaseToken())
		valueCaseSeed(t, tm,
			valueCaseCredential("c-1", "per-holder", credential.FormValue),
			static,
			valueCaseCredential("d-1", "dir", credential.FormDirectory),
			valueCaseUse(t, "given", "c-1", valueCaseLive),
			valueCaseUse(t, "pending", "c-1", 0),
			valueCaseUse(t, "expired", "c-1", tablesNow),
			valueCaseUse(t, "static", "c-2", 0),
			valueCaseUse(t, "dir", "d-1", 0),
		)
		for range 2 {
			got := snapshotCaseTake(t, tm, ctx, 1)
			if got.Uses["static"].Outcome != credential.OutcomeValue || got.Uses["given"].Outcome != credential.OutcomeValue {
				t.Fatalf("states = %+v, want values for given and static", got.Uses)
			}
		}
		want := map[string]bool{"given": true, "static": true, "pending": false, "expired": false, "dir": false}
		for alias, handedOut := range want {
			if got := valueCaseReadUse(t, tm, alias).HandedOut; got != handedOut {
				t.Errorf("handed_out of %s = %v, want %v", alias, got, handedOut)
			}
		}
		key := useHolderKey{Tenant: valueCaseTenant, Kind: valueCaseHolder.Kind, ID: valueCaseHolder.ID}
		if seq := useHolderSequences(t, tm)[key]; seq != 1 {
			t.Errorf("sequence after Snapshot = %d, want 1", seq)
		}
	})
}

// TestSnapshotDoesNotRenew checks that Snapshot calls neither the renewer nor
// the directory store and records no request, whatever its aliases lack.
func TestSnapshotDoesNotRenew(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newSnapshotCaseManager(t, e, newTestSigner())
		valueCaseSeed(t, tm,
			valueCaseCredential("c-1", "per-holder", credential.FormValue),
			valueCaseCredential("c-2", "shared", credential.FormValue),
			valueCaseCredential("d-1", "dir", credential.FormDirectory),
			valueCaseCredential("s-1", "signing", credential.FormSigning),
			valueCaseUse(t, "pending", "c-1", 0),
			valueCaseUse(t, "expired", "c-1", tablesNow),
			valueCaseUse(t, "shared", "c-2", 0),
			valueCaseUse(t, "dir", "d-1", 0),
			valueCaseUse(t, "sign", "s-1", 0),
		)
		snapshotCaseTake(t, tm, ctx, 1)
		if n := tm.renewer.renewCalls.count(); n != 0 {
			t.Errorf("Snapshot called renew %d times, want none", n)
		}
		if n := tm.dirs.ensureCalls.count(); n != 0 {
			t.Errorf("Snapshot called ensure %d times, want none", n)
		}
		for _, alias := range []string{"pending", "expired", "shared", "dir", "sign"} {
			if at := valueCaseReadUse(t, tm, alias).RequestedAt; at != nil {
				t.Errorf("requested_at of %s = %d, want none", alias, *at)
			}
		}
	})
}

// TestSnapshotUnknownHolder checks that Snapshot answers ErrNotFound for a
// holder without a row and for a context without a tenant.
func TestSnapshotUnknownHolder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newSnapshotCaseManager(t, e, newTestSigner())
		valueCaseSeed(t, tm)
		if _, err := tm.m.Snapshot(ctx, credential.Holder{Kind: "agent", ID: "nobody"}); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Snapshot of an unknown holder = %v, want ErrNotFound", err)
		}
		if _, err := tm.m.Snapshot(t.Context(), valueCaseHolder); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Snapshot without a tenant = %v, want ErrNotFound", err)
		}
	})
}
