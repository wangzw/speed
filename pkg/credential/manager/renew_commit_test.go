package manager

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
)

// renewOtherHolder is a second holder for the cases with two holders.
var renewOtherHolder = credential.Holder{Kind: "sandbox", ID: "sbx-2"}

// renewDecoded decodes an encoded value or original into strings.
func renewDecoded(t *testing.T, text string) map[string]string {
	t.Helper()
	decoded, err := decodeObject[[]byte]("case", "column", text)
	if err != nil {
		t.Fatalf("decoding %q: %v", text, err)
	}
	if decoded == nil {
		return nil
	}
	out := make(map[string]string, len(decoded))
	for k, v := range decoded {
		out[k] = string(v)
	}
	return out
}

// useOf reads holder's use of alias in renewTenant.
func (r *renewRig) useOf(t *testing.T, holder credential.Holder, alias string) useRow {
	t.Helper()
	var row useRow
	err := r.database.session(t).Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?",
		renewTenant, holder.Kind, holder.ID, alias).Take(&row).Error
	if err != nil {
		t.Fatalf("reading the use %s of %s: %v", alias, holder.ID, err)
	}
	return row
}

// revocations reads the revocation rows of renewTenant ordered by holder.
func (r *renewRig) revocations(t *testing.T) []revocationRow {
	t.Helper()
	var rows []revocationRow
	if err := r.database.session(t).Where("tenant_id = ?", renewTenant).Order("holder_id").Find(&rows).Error; err != nil {
		t.Fatalf("reading the revocations: %v", err)
	}
	return rows
}

// seedHolder inserts the holder row of h in renewTenant.
func (r *renewRig) seedHolder(t *testing.T, h credential.Holder) {
	t.Helper()
	row := holderRow{TenantID: renewTenant, Kind: h.Kind, ID: h.ID}
	tablesMustCreate(t, r.database, "holder "+h.ID, &row)
}

// updateUse writes columns on holder's use of alias.
func (r *renewRig) updateUse(t *testing.T, holder credential.Holder, alias string, columns map[string]any) {
	t.Helper()
	err := r.database.session(t).Model(&useRow{}).Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?",
		renewTenant, holder.Kind, holder.ID, alias).Updates(columns).Error
	if err != nil {
		t.Fatalf("updating the use %s of %s: %v", alias, holder.ID, err)
	}
}

// stagedOf returns the events staged so far of type typ.
func (r *renewRig) stagedOf(typ string) []event.Event {
	return slices.DeleteFunc(r.changes.stageCalls.all(), func(e event.Event) bool { return e.Type != typ })
}

// renewIdentityAudit is an audit double that also records the account of the
// identity each entry's context carries, empty for none, and runs onRecord
// before recording.
type renewIdentityAudit struct {
	auditSink
	onRecord func(e audit.Entry)

	accounts fakeCalls[string]
}

func (a *renewIdentityAudit) Record(ctx context.Context, e audit.Entry) error {
	account := ""
	if id, ok := authn.FromContext(ctx); ok {
		account = string(id.Account())
	}
	a.accounts.record(account)
	if a.onRecord != nil {
		a.onRecord(e)
	}
	return a.auditSink.Record(ctx, e)
}

// TestRenewCommitWritesSharedValue checks that a shared value is written on
// the credential row with its instants, the failure columns and the lease
// cleared, the uses stamped and their holders bumped, and the original, account
// and deadline left alone when the renewer hands none back.
func TestRenewCommitWritesSharedValue(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		deadline := new(testEpoch.Add(48 * time.Hour).UnixMilli())
		r.seedCredential(t, renewTenant, "c1", renewSharedKind, func(c *credentialRow) {
			c.Value, c.ValueIssuedAt, c.ValueExpiresAt = renewValueColumns(t, testEpoch, time.Hour)
			c.Account, c.ExpiresAt = "octocat", deadline
			c.Attempts, c.LastError, c.NextAttemptAt, c.FailureNotified = 2, renewCauseUpstream, new(testEpoch.UnixMilli()), true
		})
		r.seedUse(t, renewTenant, renewOtherHolder, "git", "c1", nil)
		r.seedUse(t, renewTenant, renewHolder, "git", "c1", nil)
		r.manual.Advance(50 * time.Minute)
		now := r.manual.Now()
		r.shared.setScript(renewSucceeds(credential.Renewed{
			Fields: map[string][]byte{"token": []byte("fresh")}, ExpiresAt: now.Add(time.Hour),
		}))

		if err := r.m.renewer.renew(t.Context(), renewTargetOf("c1"), renewBackground); err != nil {
			t.Fatalf("renew = %v, want nil", err)
		}
		row := r.credential(t, "c1")
		if got := renewDecoded(t, row.Value); !maps.Equal(got, map[string]string{"token": "fresh"}) {
			t.Errorf("the value is %v, want the issued fields", got)
		}
		if row.ValueIssuedAt == nil || *row.ValueIssuedAt != now.UnixMilli() ||
			row.ValueExpiresAt == nil || *row.ValueExpiresAt != now.Add(time.Hour).UnixMilli() ||
			row.RenewedAt == nil || *row.RenewedAt != now.UnixMilli() {
			t.Errorf("the value was issued at %v until %v and renewed at %v, want %d, %d and %d", row.ValueIssuedAt,
				row.ValueExpiresAt, row.RenewedAt, now.UnixMilli(), now.Add(time.Hour).UnixMilli(), now.UnixMilli())
		}
		if row.Attempts != 0 || row.LastError != "" || row.NextAttemptAt != nil || row.FailureNotified {
			t.Errorf("the failure columns are %d, %q, %v, %t, want them cleared",
				row.Attempts, row.LastError, row.NextAttemptAt, row.FailureNotified)
		}
		if row.LeaseHolder != "" || row.LeaseUntil != nil {
			t.Errorf("the lease is %q until %v, want it released", row.LeaseHolder, row.LeaseUntil)
		}
		if row.Version != 1 || !maps.Equal(renewDecoded(t, row.Fields), map[string]string{"refresh": "c1"}) ||
			row.Account != "octocat" || row.ExpiresAt == nil || *row.ExpiresAt != *deadline {
			t.Errorf("the original is version %d %v, account %q, deadline %v; want them untouched",
				row.Version, renewDecoded(t, row.Fields), row.Account, row.ExpiresAt)
		}
		for _, h := range []credential.Holder{renewHolder, renewOtherHolder} {
			use := r.useOf(t, h, "git")
			if use.RenewedAt == nil || *use.RenewedAt != now.UnixMilli() || use.Version != 1 || use.Value != "" {
				t.Errorf("the use of %s was renewed at %v with version %d and value %t, want %d, 1 and none",
					h.ID, use.RenewedAt, use.Version, use.Value != "", now.UnixMilli())
			}
		}
		bumps := r.changes.bumpCalls.all()
		if len(bumps) != 1 || bumps[0].Tenant != renewTenant ||
			!slices.Equal(bumps[0].Holders, []credential.Holder{renewHolder, renewOtherHolder}) {
			t.Errorf("bump calls = %+v, want one for both holders", bumps)
		}
		if rows := r.revocations(t); len(rows) != 0 {
			t.Errorf("a shared value left %d revocation rows, want none", len(rows))
		}
	})
}

// TestRenewCommitWritesPerHolderValue checks that each holder gets a value of
// its own that carries nothing of the original, and that a previous unexpired
// value moves into the revocations table unmarked.
func TestRenewCommitWritesPerHolderValue(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "gh", "c1", func(u *useRow) {
			u.Value, u.ValueIssuedAt, u.ValueExpiresAt = renewValueColumns(t, testEpoch.Add(-50*time.Minute), time.Hour)
			u.Attempts, u.LastError = 1, renewCauseUpstream
		})
		r.seedUse(t, renewTenant, renewOtherHolder, "gh", "c1", nil)
		previous := r.use(t, "gh")

		for _, h := range []credential.Holder{renewHolder, renewOtherHolder} {
			target := renewTarget{tenant: renewTenant, credentialID: "c1", holder: h, alias: "gh"}
			if err := r.m.renewer.renew(t.Context(), target, renewForeground); err != nil {
				t.Fatalf("renew for %s = %v, want nil", h.ID, err)
			}
		}
		mine, other := r.use(t, "gh"), r.useOf(t, renewOtherHolder, "gh")
		mineValue, otherValue := renewDecoded(t, mine.Value), renewDecoded(t, other.Value)
		if mineValue["token"] == "" || otherValue["token"] == "" || mineValue["token"] == otherValue["token"] {
			t.Errorf("the holders got values %v and %v, want two different ones", mineValue, otherValue)
		}
		for _, v := range []map[string]string{mineValue, otherValue} {
			if _, leaked := v["refresh"]; leaked {
				t.Errorf("a value issued per holder carries a field of the original: %v", v)
			}
		}
		if mine.Attempts != 0 || mine.LastError != "" || mine.LeaseHolder != "" || mine.Version != 1 {
			t.Errorf("the use has attempts %d, last_error %q, lease %q, version %d; want 0, none, none, 1",
				mine.Attempts, mine.LastError, mine.LeaseHolder, mine.Version)
		}
		if row := r.credential(t, "c1"); row.Value != "" || row.RenewedAt == nil {
			t.Errorf("the credential row has a value %t and renewed_at %v, want no value and the instant",
				row.Value != "", row.RenewedAt)
		}

		rows := r.revocations(t)
		if len(rows) != 1 {
			t.Fatalf("there are %d revocation rows, want the previous value of %s only", len(rows), renewHolder.ID)
		}
		got := rows[0]
		if got.MustRevoke || got.CredentialID != "c1" || got.HolderKind != renewHolder.Kind ||
			got.HolderID != renewHolder.ID || got.Alias != "gh" || got.Kind != renewPerHolderKind ||
			got.ValueExpiresAt == nil || *got.ValueExpiresAt != *previous.ValueExpiresAt {
			t.Errorf("the revocation row is %+v, want the previous value of %s unmarked until %d",
				got, renewHolder.ID, *previous.ValueExpiresAt)
		}
		if !maps.Equal(renewDecoded(t, got.State), map[string]string{"refresh": "c1"}) ||
			!maps.Equal(renewDecoded(t, got.Value), renewDecoded(t, previous.Value)) {
			t.Errorf("the revocation row holds state %v and value %v, want the original and the previous value",
				renewDecoded(t, got.State), renewDecoded(t, got.Value))
		}
		bumps := r.changes.bumpCalls.all()
		if len(bumps) != 2 || !slices.Equal(bumps[0].Holders, []credential.Holder{renewHolder}) ||
			!slices.Equal(bumps[1].Holders, []credential.Holder{renewOtherHolder}) {
			t.Errorf("bump calls = %+v, want one per holder", bumps)
		}
	})
}

// TestRenewCommitStoresStateAndKeepsItOutOfTheValue checks that a new original
// replaces the credential's fields and raises its version for the uses too,
// stays out of the value, and that an account and a deadline are written only
// when handed back.
func TestRenewCommitStoresStateAndKeepsItOutOfTheValue(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		deadline := new(testEpoch.Add(48 * time.Hour).UnixMilli())
		for _, id := range []string{"shared", "accounted"} {
			r.seedCredential(t, renewTenant, id, renewSharedKind, func(c *credentialRow) {
				c.Account, c.ExpiresAt = "octocat", deadline
			})
			r.seedUse(t, renewTenant, renewHolder, id, id, nil)
		}
		r.seedCredential(t, renewTenant, "per-holder", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "gh", "per-holder", nil)
		state := map[string][]byte{"refresh": []byte("rotated")}

		r.shared.setScript(renewSucceeds(credential.Renewed{Fields: map[string][]byte{"token": []byte("t")}, State: state}))
		if err := r.m.renewer.renew(t.Context(), renewTargetOf("shared"), renewForeground); err != nil {
			t.Fatalf("renew shared = %v, want nil", err)
		}
		row := r.credential(t, "shared")
		if !maps.Equal(renewDecoded(t, row.Fields), map[string]string{"refresh": "rotated"}) || row.Version != 2 {
			t.Errorf("the original is %v at version %d, want the new state at version 2", renewDecoded(t, row.Fields), row.Version)
		}
		if got := renewDecoded(t, row.Value); !maps.Equal(got, map[string]string{"token": "t"}) {
			t.Errorf("the shared value is %v, want the fields without the state", got)
		}
		if row.Account != "octocat" || row.ExpiresAt == nil || *row.ExpiresAt != *deadline {
			t.Errorf("account %q and deadline %v changed without being handed back", row.Account, row.ExpiresAt)
		}
		if use := r.use(t, "shared"); use.Version != 2 {
			t.Errorf("the use's version is %d, want the credential's 2", use.Version)
		}

		newDeadline := testEpoch.Add(24 * time.Hour)
		r.shared.setScript(renewSucceeds(credential.Renewed{
			Fields: map[string][]byte{"token": []byte("t")}, Account: "hubot", Deadline: &newDeadline,
		}))
		if err := r.m.renewer.renew(t.Context(), renewTargetOf("accounted"), renewForeground); err != nil {
			t.Fatalf("renew accounted = %v, want nil", err)
		}
		if row = r.credential(t, "accounted"); row.Account != "hubot" || row.ExpiresAt == nil ||
			*row.ExpiresAt != newDeadline.UnixMilli() || row.Version != 1 {
			t.Errorf("account %q, deadline %v, version %d; want hubot, %d, 1",
				row.Account, row.ExpiresAt, row.Version, newDeadline.UnixMilli())
		}

		r.perHolder.renewFn = func(context.Context, credential.Support, map[string][]byte, map[string]string) (credential.Renewed, error) {
			return credential.Renewed{Fields: map[string][]byte{"token": []byte("mine")}, State: state}, nil
		}
		if err := r.m.renewer.renew(t.Context(), renewHolderTarget("per-holder", "gh"), renewForeground); err != nil {
			t.Fatalf("renew per-holder = %v, want nil", err)
		}
		use := r.use(t, "gh")
		if got := renewDecoded(t, use.Value); !maps.Equal(got, map[string]string{"token": "mine"}) || use.Version != 2 {
			t.Errorf("the use holds %v at version %d, want the fields without the state at version 2", got, use.Version)
		}
		if row = r.credential(t, "per-holder"); row.Version != 2 ||
			!maps.Equal(renewDecoded(t, row.Fields), map[string]string{"refresh": "rotated"}) {
			t.Errorf("the per-holder original is %v at version %d, want the new state at 2", renewDecoded(t, row.Fields), row.Version)
		}
	})
}

// renewOrphanResult is what the renewer of the orphan cases hands back.
var renewOrphanResult = credential.Renewed{
	Fields: map[string][]byte{"token": []byte("orphan")},
	State:  map[string][]byte{"refresh": []byte("new-state")},
}

// TestRenewCommitDiscardsWhenCredentialGone checks that a result for a
// credential deleted or being deleted during the call writes nothing and goes
// to Discard and Revoke as its sort of value requires.
func TestRenewCommitDiscardsWhenCredentialGone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		gone := map[string]func(r *renewRig){
			"deleted": func(r *renewRig) {
				if err := r.database.session(t).Where("tenant_id = ? AND id = ?", renewTenant, "c1").
					Delete(&credentialRow{}).Error; err != nil {
					t.Errorf("deleting the credential: %v", err)
				}
			},
			"deleting": func(r *renewRig) { r.updateCredential(t, "c1", map[string]any{"deleting": true}) },
		}
		for name, change := range gone {
			for _, perHolder := range []bool{true, false} {
				sort := map[bool]string{true: "per-holder", false: "shared"}[perHolder]
				t.Run(name+"/"+sort, func(t *testing.T) {
					r := newRenewRig(t, e)
					kind, renewer, target := renewSharedKind, r.shared, renewTargetOf("c1")
					if perHolder {
						kind, renewer, target = renewPerHolderKind, r.perHolder, renewHolderTarget("c1", "gh")
					}
					r.seedCredential(t, renewTenant, "c1", kind, nil)
					r.seedUse(t, renewTenant, renewHolder, "gh", "c1", nil)
					renewer.renewFn = func(context.Context, credential.Support, map[string][]byte, map[string]string) (credential.Renewed, error) {
						change(r)
						return renewOrphanResult, nil
					}
					if err := r.m.renewer.renew(t.Context(), target, renewForeground); err != nil {
						t.Fatalf("renew = %v, want nil", err)
					}
					if use := r.use(t, "gh"); use.Value != "" || use.RenewedAt != nil {
						t.Error("a result for a gone credential was written on the use")
					}
					if name == "deleting" {
						if row := r.credential(t, "c1"); row.Value != "" || row.Version != 1 || row.RenewedAt != nil {
							t.Error("a result for a credential being deleted was written on it")
						}
					}
					if n := r.changes.bumpCalls.count(); n != 0 {
						t.Errorf("bump was called %d times, want none", n)
					}

					discards, revokes := renewer.discardCalls.all(), renewer.revokeCalls.all()
					newState := map[string]string{"refresh": "new-state"}
					orphan := map[string]string{"token": "orphan"}
					if perHolder {
						if len(discards) != 1 || !maps.Equal(renewBytes(discards[0].State), newState) || discards[0].Value != nil {
							t.Errorf("Discard calls = %+v, want one with the new state and no value", discards)
						}
						if len(revokes) != 1 || !maps.Equal(renewBytes(revokes[0].Fields), orphan) {
							t.Errorf("Revoke calls = %+v, want one with the new value", revokes)
						}
					} else {
						if len(discards) != 1 || !maps.Equal(renewBytes(discards[0].State), newState) ||
							!maps.Equal(renewBytes(discards[0].Value), orphan) {
							t.Errorf("Discard calls = %+v, want one with the new state and the new value", discards)
						}
						if len(revokes) != 0 {
							t.Errorf("Revoke was called %d times for a shared value, want never", len(revokes))
						}
					}
				})
			}
		}
	})
}

// renewBytes turns a map of byte slices into strings.
func renewBytes(in map[string][]byte) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = string(v)
	}
	return out
}

// TestRenewCommitDiscardsWhenLeaseLost checks that a result whose lease was
// cleared or taken over during the call writes nothing: a value issued per
// holder is revoked and a shared one only dropped.
func TestRenewCommitDiscardsWhenLeaseLost(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, takenBy := range []string{"", "other"} {
			for _, perHolder := range []bool{true, false} {
				sort := map[bool]string{true: "per-holder", false: "shared"}[perHolder]
				name := map[string]string{"": "cleared", "other": "taken over"}[takenBy]
				t.Run(name+"/"+sort, func(t *testing.T) {
					r := newRenewRig(t, e)
					kind, renewer, target := renewSharedKind, r.shared, renewTargetOf("c1")
					if perHolder {
						kind, renewer, target = renewPerHolderKind, r.perHolder, renewHolderTarget("c1", "gh")
					}
					r.seedCredential(t, renewTenant, "c1", kind, nil)
					r.seedUse(t, renewTenant, renewHolder, "gh", "c1", nil)
					renewer.renewFn = func(context.Context, credential.Support, map[string][]byte, map[string]string) (credential.Renewed, error) {
						switch {
						case perHolder && takenBy == "":
							r.updateUse(t, renewHolder, "gh", map[string]any{"lease_holder": "", "lease_until": nil})
						case perHolder:
							r.leaseUse(t, "gh", takenBy, time.Hour)
						case takenBy == "":
							r.updateCredential(t, "c1", map[string]any{"lease_holder": "", "lease_until": nil})
						default:
							r.leaseCredential(t, "c1", takenBy, time.Hour)
						}
						return renewOrphanResult, nil
					}
					if err := r.m.renewer.renew(t.Context(), target, renewForeground); err != nil {
						t.Fatalf("renew = %v, want nil", err)
					}
					row, use := r.credential(t, "c1"), r.use(t, "gh")
					if row.Value != "" || use.Value != "" || row.Version != 1 || row.RenewedAt != nil {
						t.Error("a result whose lease was lost was written")
					}
					leaseHolder := row.LeaseHolder
					if perHolder {
						leaseHolder = use.LeaseHolder
					}
					if leaseHolder != takenBy {
						t.Errorf("the lease row's holder is %q, want %q untouched", leaseHolder, takenBy)
					}
					if n := r.changes.bumpCalls.count(); n != 0 {
						t.Errorf("bump was called %d times, want none", n)
					}
					revokes := renewer.revokeCalls.all()
					wantRevokes := 0
					if perHolder {
						wantRevokes = 1
					}
					if len(revokes) != wantRevokes ||
						(perHolder && !maps.Equal(renewBytes(revokes[0].Fields), map[string]string{"token": "orphan"})) {
						t.Errorf("Revoke calls = %+v, want %d with the new value", revokes, wantRevokes)
					}
					if n := renewer.discardCalls.count(); n != 0 {
						t.Errorf("Discard was called %d times, want never", n)
					}
				})
			}
		}
	})
}

// TestRenewCommitWritesForDisabledCredential checks that a credential
// disabled, of a disabled account or of a suspended membership during the call
// still gets the new original and value.
func TestRenewCommitWritesForDisabledCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, column := range []string{"disabled", "account_disabled", "membership_suspended"} {
			t.Run(column, func(t *testing.T) {
				r := newRenewRig(t, e)
				r.seedCredential(t, renewTenant, "c1", renewSharedKind, nil)
				r.seedUse(t, renewTenant, renewHolder, "git", "c1", nil)
				r.shared.renewFn = func(context.Context, credential.Support, map[string][]byte, map[string]string) (credential.Renewed, error) {
					r.updateCredential(t, "c1", map[string]any{column: true})
					return renewOrphanResult, nil
				}
				if err := r.m.renewer.renew(t.Context(), renewTargetOf("c1"), renewForeground); err != nil {
					t.Fatalf("renew = %v, want nil", err)
				}
				row := r.credential(t, "c1")
				if !maps.Equal(renewDecoded(t, row.Fields), map[string]string{"refresh": "new-state"}) || row.Version != 2 ||
					!maps.Equal(renewDecoded(t, row.Value), map[string]string{"token": "orphan"}) || row.LeaseHolder != "" {
					t.Errorf("the credential holds %v at version %d with value %v and lease %q; want the result written",
						renewDecoded(t, row.Fields), row.Version, renewDecoded(t, row.Value), row.LeaseHolder)
				}
			})
		}
	})
}

// TestRenewRejectedInvalidatesCredential checks that a rejected original makes
// the credential invalid, stages the invalidated event, bumps every holder of
// the credential, writes the audit row and logs a Warn, and answers nil.
func TestRenewRejectedInvalidatesCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, perHolder := range []bool{true, false} {
			t.Run(map[bool]string{true: "per-holder", false: "shared"}[perHolder], func(t *testing.T) {
				sink := &auditSink{}
				r := newRenewRig(t, e, withAudit(sink))
				kind, renewer, target := renewSharedKind, r.shared, renewTargetOf("c1")
				if perHolder {
					kind, renewer, target = renewPerHolderKind, r.perHolder, renewHolderTarget("c1", "gh")
				}
				r.seedCredential(t, renewTenant, "c1", kind, nil)
				r.seedUse(t, renewTenant, renewHolder, "gh", "c1", nil)
				r.seedUse(t, renewTenant, renewOtherHolder, "gh", "c1", nil)
				renewer.setScript(renewRejected())

				if err := r.m.renewer.renew(t.Context(), target, renewForeground); err != nil {
					t.Fatalf("renew = %v, want nil once the credential is invalid", err)
				}
				row := r.credential(t, "c1")
				if row.State != string(credential.StateInvalid) || row.InvalidReason != renewReasonRejected {
					t.Errorf("the credential is %q for %q, want invalid for rejected", row.State, row.InvalidReason)
				}
				invalidated := r.stagedOf(credential.EventCredentialInvalidated)
				want := credential.CredentialInvalidated{CredentialID: "c1", Reason: "rejected"}
				if len(invalidated) != 1 || invalidated[0].TenantID != renewTenant || invalidated[0].Payload != want {
					t.Errorf("staged invalidations = %+v, want one %+v in %s", invalidated, want, renewTenant)
				}
				bumps := r.changes.bumpCalls.all()
				if len(bumps) != 1 || !slices.Equal(bumps[0].Holders, []credential.Holder{renewHolder, renewOtherHolder}) {
					t.Errorf("bump calls = %+v, want one for every holder of the credential", bumps)
				}
				leaseHolder := row.LeaseHolder
				if perHolder {
					leaseHolder = r.use(t, "gh").LeaseHolder
				}
				if leaseHolder != "" {
					t.Errorf("the lease is held by %q, want it released", leaseHolder)
				}
				r.changes.runPending()
				if rows := sink.forAction(auditInvalidated); len(rows) != 1 || rows[0].Detail[auditCredentialIDKey] != "c1" {
					t.Errorf("invalidation audit rows = %+v, want one for c1", rows)
				}
				warns := r.logs.lines(slog.LevelWarn, "a credential became invalid")
				if len(warns) != 1 || !strings.Contains(warns[0], "credential_id=c1") ||
					!strings.Contains(warns[0], "tenant_id="+renewTenant) || !strings.Contains(warns[0], "reason=rejected") {
					t.Errorf("invalidation warnings = %q, want one naming c1, its tenant and the reason", warns)
				}
			})
		}
	})
}

// TestRenewBadParamsRecordsOnUse checks that refused params are recorded on
// the use alone, leaving the credential valid, and that the foreground answers
// ErrBadParams only while there is no unexpired value.
func TestRenewBadParamsRecordsOnUse(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		r.seedCredential(t, renewTenant, "c1", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "empty", "c1", nil)
		r.seedUse(t, renewTenant, renewHolder, "kept", "c1", func(u *useRow) {
			u.Value, u.ValueIssuedAt, u.ValueExpiresAt = renewValueColumns(t, testEpoch.Add(-50*time.Minute), time.Hour)
		})
		r.seedCredential(t, renewTenant, "shared", renewSharedKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "git", "shared", nil)
		r.perHolder.setScript(renewBadParams())
		r.shared.setScript(renewBadParams())
		now := r.manual.Now()

		if err := r.m.renewer.renew(t.Context(), renewHolderTarget("c1", "empty"), renewForeground); !errors.Is(err, credential.ErrBadParams) {
			t.Errorf("renew without a value = %v, want ErrBadParams", err)
		}
		if err := r.m.renewer.renew(t.Context(), renewHolderTarget("c1", "kept"), renewForeground); err != nil {
			t.Errorf("renew with an unexpired value = %v, want nil", err)
		}
		for _, alias := range []string{"empty", "kept"} {
			use := r.use(t, alias)
			if use.LastError != renewCauseBadParams || use.Attempts != 1 || use.NextAttemptAt == nil ||
				*use.NextAttemptAt != now.Add(renewBackoffFirst).UnixMilli() || use.LeaseHolder != "" {
				t.Errorf("the use %s has last_error %q, attempts %d, next attempt %v, lease %q; want bad-params, 1, %d, none",
					alias, use.LastError, use.Attempts, use.NextAttemptAt, use.LeaseHolder, now.Add(renewBackoffFirst).UnixMilli())
			}
		}
		if row := r.credential(t, "c1"); row.State != string(credential.StateValid) || row.LastError != "" || row.Attempts != 0 {
			t.Errorf("the credential is %q with last_error %q and attempts %d, want it valid and untouched",
				row.State, row.LastError, row.Attempts)
		}

		if err := r.m.renewer.renew(t.Context(), renewTargetOf("shared"), renewBackground); err != nil {
			t.Errorf("a background renewal with refused params = %v, want nil", err)
		}
		if row := r.credential(t, "shared"); row.LastError != renewCauseBadParams || row.State != string(credential.StateValid) {
			t.Errorf("the shared credential has last_error %q in state %q, want bad-params and valid", row.LastError, row.State)
		}
		if n := r.changes.bumpCalls.count(); n != 0 {
			t.Errorf("refused params bumped holders %d times, want never", n)
		}
	})
}

// TestRenewTransientFailureBacksOff checks that consecutive transient failures
// wait 10 seconds, then twice as long each time up to 5 minutes, counting and
// recording the cause on the lease row and the cause on the credential row.
func TestRenewTransientFailureBacksOff(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		waits := []time.Duration{
			10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second,
			160 * time.Second, 5 * time.Minute, 5 * time.Minute,
		}
		for _, perHolder := range []bool{true, false} {
			t.Run(map[bool]string{true: "per-holder", false: "shared"}[perHolder], func(t *testing.T) {
				r := newRenewRig(t, e)
				kind, renewer, target := renewSharedKind, r.shared, renewTargetOf("c1")
				if perHolder {
					kind, renewer, target = renewPerHolderKind, r.perHolder, renewHolderTarget("c1", "gh")
				}
				r.seedCredential(t, renewTenant, "c1", kind, nil)
				r.seedUse(t, renewTenant, renewHolder, "gh", "c1", nil)
				renewer.setScript(renewTransient())

				for i, wait := range waits {
					now := r.manual.Now()
					if err := r.m.renewer.renew(t.Context(), target, renewForeground); !errors.Is(err, credential.ErrUpstream) {
						t.Fatalf("failure %d: renew = %v, want ErrUpstream", i+1, err)
					}
					row := r.credential(t, "c1")
					attempts, lastError, next, lease := row.Attempts, row.LastError, row.NextAttemptAt, row.LeaseHolder
					if perHolder {
						use := r.use(t, "gh")
						attempts, lastError, next, lease = use.Attempts, use.LastError, use.NextAttemptAt, use.LeaseHolder
						if row.Attempts != 0 || row.NextAttemptAt != nil {
							t.Errorf("failure %d: the credential row counted %d attempts until %v, want the use to", i+1, row.Attempts, row.NextAttemptAt)
						}
					}
					if attempts != int64(i+1) || lastError != renewCauseUpstream || next == nil ||
						*next != now.Add(wait).UnixMilli() || lease != "" {
						t.Fatalf("failure %d: the lease row has attempts %d, cause %q, next attempt %v, lease %q; want %d, upstream, %v later, none",
							i+1, attempts, lastError, next, lease, i+1, wait)
					}
					if row.LastError != renewCauseUpstream || row.State != string(credential.StateValid) {
						t.Errorf("failure %d: the credential has last_error %q in state %q, want upstream and valid", i+1, row.LastError, row.State)
					}
					r.manual.Advance(wait)
				}
				if n := len(renewer.renewCalls.all()); n != len(waits) {
					t.Errorf("the renewer was called %d times, want once per backoff", n)
				}
				warns := r.logs.lines(slog.LevelWarn, "a renewal failed")
				if len(warns) != len(waits) || !strings.Contains(warns[0], "credential_id=c1") ||
					!strings.Contains(warns[0], "cause=upstream") || !strings.Contains(warns[0], "attempts=1") {
					t.Errorf("failure warnings = %q, want one per failure naming the credential, the cause and the count", warns)
				}
			})
		}
	})
}

// TestRenewFailureIgnoredWhenLeaseLost checks that no failure is recorded when
// the lease was taken over during the call.
func TestRenewFailureIgnoredWhenLeaseLost(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		outcomes := map[string]renewOutcome{
			"transient": renewTransient(), "rejected": renewRejected(), "bad params": renewBadParams(),
		}
		for name, outcome := range outcomes {
			for _, perHolder := range []bool{true, false} {
				t.Run(name+"/"+map[bool]string{true: "per-holder", false: "shared"}[perHolder], func(t *testing.T) {
					r := newRenewRig(t, e)
					kind, renewer, target := renewSharedKind, r.shared, renewTargetOf("c1")
					if perHolder {
						kind, renewer, target = renewPerHolderKind, r.perHolder, renewHolderTarget("c1", "gh")
					}
					r.seedCredential(t, renewTenant, "c1", kind, nil)
					r.seedUse(t, renewTenant, renewHolder, "gh", "c1", nil)
					renewer.renewFn = func(context.Context, credential.Support, map[string][]byte, map[string]string) (credential.Renewed, error) {
						if perHolder {
							r.leaseUse(t, "gh", "other", time.Hour)
						} else {
							r.leaseCredential(t, "c1", "other", time.Hour)
						}
						return outcome.renewed, outcome.err
					}
					if err := r.m.renewer.renew(t.Context(), target, renewBackground); err != nil {
						t.Fatalf("renew = %v, want nil in the background", err)
					}
					row, use := r.credential(t, "c1"), r.use(t, "gh")
					if row.State != string(credential.StateValid) || row.Attempts != 0 || row.LastError != "" ||
						row.NextAttemptAt != nil || use.Attempts != 0 || use.LastError != "" || use.NextAttemptAt != nil {
						t.Errorf("a failure was recorded under another holder's lease: credential %+v, use %+v", row, use)
					}
					leaseHolder := row.LeaseHolder
					if perHolder {
						leaseHolder = use.LeaseHolder
					}
					if leaseHolder != "other" {
						t.Errorf("the lease is held by %q, want other's untouched", leaseHolder)
					}
					if n := r.changes.stageCalls.count() + r.changes.bumpCalls.count(); n != 0 {
						t.Errorf("the ignored failure staged or bumped %d times, want none", n)
					}
				})
			}
		}
	})
}

// TestRenewFailurePublishesRenewalFailedOnce checks that renewal.failed is
// staged once the previous value has expired without a new one, for the
// holders of the value, not again on the next failure, and again only after a
// success cleared the flag and the next value expired too.
func TestRenewFailurePublishesRenewalFailedOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, perHolder := range []bool{true, false} {
			t.Run(map[bool]string{true: "per-holder", false: "shared"}[perHolder], func(t *testing.T) {
				r := newRenewRig(t, e)
				kind, renewer, target := renewSharedKind, r.shared, renewTargetOf("c1")
				holders := []credential.Holder{renewHolder, renewOtherHolder}
				if perHolder {
					kind, renewer, target = renewPerHolderKind, r.perHolder, renewHolderTarget("c1", "gh")
					holders = []credential.Holder{renewHolder}
				}
				valued := func(issued time.Time) (string, *int64, *int64) {
					return renewValueColumns(t, issued, time.Hour)
				}
				r.seedCredential(t, renewTenant, "c1", kind, func(c *credentialRow) {
					if !perHolder {
						c.Value, c.ValueIssuedAt, c.ValueExpiresAt = valued(testEpoch)
					}
				})
				r.seedUse(t, renewTenant, renewHolder, "gh", "c1", func(u *useRow) {
					if perHolder {
						u.Value, u.ValueIssuedAt, u.ValueExpiresAt = valued(testEpoch)
					}
				})
				r.seedUse(t, renewTenant, renewOtherHolder, "gh", "c1", nil)
				renewer.setScript(renewTransient())
				failed := func() []event.Event { return r.stagedOf(credential.EventRenewalFailed) }
				notified := func() bool {
					if perHolder {
						return r.use(t, "gh").FailureNotified
					}
					return r.credential(t, "c1").FailureNotified
				}
				fail := func(when string) {
					t.Helper()
					if err := r.m.renewer.renew(t.Context(), target, renewBackground); err != nil {
						t.Fatalf("%s: renew = %v, want nil", when, err)
					}
				}
				before := r.use(t, "gh").Value + r.credential(t, "c1").Value

				r.manual.Advance(50 * time.Minute)
				fail("before expiry")
				if n := len(failed()); n != 0 || notified() {
					t.Fatalf("a failure with an unexpired value staged %d renewal failures, notified %t; want none", n, notified())
				}
				if after := r.use(t, "gh").Value + r.credential(t, "c1").Value; after != before {
					t.Error("a failure with an unexpired value changed the value")
				}

				r.manual.Advance(11 * time.Minute)
				fail("after expiry")
				events := failed()
				want := credential.RenewalFailed{CredentialID: "c1", Holders: holders}
				if len(events) != 1 || events[0].TenantID != renewTenant || !renewFailedEqual(events[0].Payload, want) || !notified() {
					t.Fatalf("after expiry the renewal failures are %+v, notified %t; want one %+v", events, notified(), want)
				}
				expiry := r.logs.lines(slog.LevelError, "a value expired and could not be renewed")
				if len(expiry) != 1 || !strings.Contains(expiry[0], "credential_id=c1") {
					t.Errorf("expiry errors = %q, want one naming c1", expiry)
				}

				r.manual.Advance(5 * time.Minute)
				fail("again")
				if n := len(failed()); n != 1 {
					t.Fatalf("a further failure staged %d renewal failures in all, want still 1", n)
				}

				r.manual.Advance(5 * time.Minute)
				renewer.setScript(renewSucceeds(credential.Renewed{
					Fields: map[string][]byte{"token": []byte("back")}, ExpiresAt: r.manual.Now().Add(time.Hour),
				}))
				fail("success")
				if notified() {
					t.Fatal("a success left the failure flag set")
				}

				r.manual.Advance(61 * time.Minute)
				renewer.setScript(renewTransient())
				fail("after the next expiry")
				if n := len(failed()); n != 2 {
					t.Errorf("after the next value expired there are %d renewal failures in all, want 2", n)
				}
			})
		}
	})
}

// renewFailedEqual reports whether payload is want.
func renewFailedEqual(payload any, want credential.RenewalFailed) bool {
	got, ok := payload.(credential.RenewalFailed)
	return ok && got.CredentialID == want.CredentialID && slices.Equal(got.Holders, want.Holders)
}

// TestRenewReleasesLease checks that the lease is released after a success and
// after a failure, and that a lease another holder took is left to it.
func TestRenewReleasesLease(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		r.seedCredential(t, renewTenant, "ok", renewSharedKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "ok", "ok", nil)
		r.seedCredential(t, renewTenant, "failing", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "failing", "failing", nil)
		r.seedCredential(t, renewTenant, "stolen", renewSharedKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "stolen", "stolen", nil)
		r.perHolder.setScript(renewTransient())
		r.shared.renewFn = func(_ context.Context, _ credential.Support, state map[string][]byte, _ map[string]string) (credential.Renewed, error) {
			if string(state["refresh"]) == "stolen" {
				r.leaseCredential(t, "stolen", "other", time.Hour)
			}
			return credential.Renewed{Fields: map[string][]byte{"token": []byte("t")}}, nil
		}

		if err := r.m.renewer.renew(t.Context(), renewTargetOf("ok"), renewBackground); err != nil {
			t.Fatalf("renew ok = %v", err)
		}
		if row := r.credential(t, "ok"); row.LeaseHolder != "" || row.LeaseUntil != nil {
			t.Errorf("after a success the lease is %q until %v, want none", row.LeaseHolder, row.LeaseUntil)
		}
		if err := r.m.renewer.renew(t.Context(), renewHolderTarget("failing", "failing"), renewBackground); err != nil {
			t.Fatalf("renew failing = %v", err)
		}
		if use := r.use(t, "failing"); use.LeaseHolder != "" || use.LeaseUntil != nil {
			t.Errorf("after a failure the lease is %q until %v, want none", use.LeaseHolder, use.LeaseUntil)
		}
		if err := r.m.renewer.renew(t.Context(), renewTargetOf("stolen"), renewBackground); err != nil {
			t.Fatalf("renew stolen = %v", err)
		}
		if row := r.credential(t, "stolen"); row.LeaseHolder != "other" || row.LeaseUntil == nil {
			t.Errorf("another holder's lease became %q until %v, want it kept", row.LeaseHolder, row.LeaseUntil)
		}
	})
}

// TestRenewDirectoryRefreshClearsTheFailure checks that a directory refresh
// that succeeds after failures clears the failure count, the cause and the next
// attempt along with the lease.
func TestRenewDirectoryRefreshClearsTheFailure(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		r.seedCredential(t, renewTenant, "dir", renewDirKind, func(c *credentialRow) {
			c.Attempts, c.LastError, c.NextAttemptAt = 2, renewCauseUpstream, new(testEpoch.Add(-time.Second).UnixMilli())
		})

		if err := r.m.renewer.renew(t.Context(), renewTargetOf("dir"), renewForeground); err != nil {
			t.Fatalf("renew = %v, want nil", err)
		}
		if n := r.dirs.refreshCalls.count(); n != 1 {
			t.Fatalf("the directory store was refreshed %d times, want once", n)
		}
		row := r.credential(t, "dir")
		if row.Attempts != 0 || row.LastError != "" || row.NextAttemptAt != nil || row.LeaseHolder != "" || row.LeaseUntil != nil {
			t.Errorf("after the refresh the row has attempts %d, last_error %q, next attempt %v, lease %q until %v; want all cleared",
				row.Attempts, row.LastError, row.NextAttemptAt, row.LeaseHolder, row.LeaseUntil)
		}
	})
}

// TestRenewDirectoryRefreshFailureLogsItsCause checks the cause of the Warn a
// failed directory refresh logs: record-failed when the refresh answers an
// error wrapping errRefreshRecord, upstream for any other error.
func TestRenewDirectoryRefreshFailureLogsItsCause(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cases := []struct {
			name  string
			err   error
			cause string
		}{
			{"failure not recorded", fmt.Errorf("writing the refresh failure: %w", errRefreshRecord), renewCauseRecordFailed},
			{"upstream", errors.New("the directory is unreachable"), renewCauseUpstream},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				r := newRenewRig(t, e)
				r.seedCredential(t, renewTenant, "dir", renewDirKind, nil)
				r.dirs.refreshFn = func(context.Context, credentialRow, renewMode) error { return tc.err }

				if err := r.m.renewer.renew(t.Context(), renewTargetOf("dir"), renewForeground); err != nil {
					t.Fatalf("renew = %v, want nil", err)
				}
				lines := r.logs.lines(slog.LevelWarn, "a directory credential could not be refreshed")
				if len(lines) != 1 || !strings.Contains(lines[0], " cause="+tc.cause) {
					t.Errorf("the refresh failure Warns are %q, want one with cause %s", lines, tc.cause)
				}
			})
		}
	})
}

// TestRenewDirectoryRefreshRecordFailureWarnsOnce checks that a directory
// refresh that cannot write down its own failure, whichever of its three
// database steps fails, is logged once, as a Warn from the renewal entry with
// the cause record-failed.
func TestRenewDirectoryRefreshRecordFailureWarnsOnce(t *testing.T) {
	errInjected := errors.New("injected database failure")
	failQuery := func(t *testing.T, r *renewRig, match func(selects []string) bool) {
		t.Helper()
		err := r.m.db.Callback().Query().Before("gorm:query").Register("renew-test:fail-query", func(tx *gorm.DB) {
			if match(tx.Statement.Selects) {
				_ = tx.AddError(errInjected)
			}
		})
		if err != nil {
			t.Fatalf("registering the failing query: %v", err)
		}
	}
	cases := []struct {
		name   string
		inject func(t *testing.T, r *renewRig)
	}{
		{"inspection", func(t *testing.T, r *renewRig) {
			failQuery(t, r, func(selects []string) bool { return slices.Contains(selects, "invalid_reason") })
		}},
		{"read of the state", func(t *testing.T, r *renewRig) {
			failQuery(t, r, func(selects []string) bool { return slices.Equal(selects, []string{"id", "state"}) })
		}},
		{"write of renewed_at", func(t *testing.T, r *renewRig) {
			err := r.m.db.Callback().Update().Before("gorm:update").Register("renew-test:fail-update", func(tx *gorm.DB) {
				if set, ok := tx.Statement.Dest.(map[string]any); ok {
					if _, has := set["renewed_at"]; has {
						_ = tx.AddError(errInjected)
					}
				}
			})
			if err != nil {
				t.Fatalf("registering the failing update: %v", err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				r := newRenewRig(t, e, withConfig(config{directoryRoot: t.TempDir()}), withRealConstructors("newDirStore"))
				r.seedCredential(t, renewTenant, "dir", renewDirKind, nil)
				r.dir.inspectFn = func(credential.Dir) (credential.DirState, error) {
					return credential.DirState{Login: credential.LoginUsable, Stale: true}, nil
				}
				tc.inject(t, r)

				if err := r.m.renewer.renew(t.Context(), renewTargetOf("dir"), renewForeground); err != nil {
					t.Fatalf("renew = %v, want nil", err)
				}
				if n := r.dir.refreshCalls.count(); n != 1 {
					t.Fatalf("the directory kind was refreshed %d times, want once", n)
				}
				lines := r.logs.lines(slog.LevelWarn, "")
				if len(lines) != 1 || !strings.Contains(lines[0], "a directory credential could not be refreshed") ||
					!strings.Contains(lines[0], " cause="+renewCauseRecordFailed) {
					t.Errorf("the Warn lines are %q, want one from the renewal entry with cause %s", lines, renewCauseRecordFailed)
				}
			})
		})
	}
}

// TestRenewRecordsRenewalMetrics checks that each leased call to the third
// party counts once under its outcome, and that a backoff or a lease held
// elsewhere counts nothing.
func TestRenewRecordsRenewalMetrics(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		r := newRenewRig(t, e)
		reader, meter := readerFor(t)
		inst, err := newInstruments(meter)
		if err != nil {
			t.Fatalf("newInstruments: %v", err)
		}
		r.m.inst = inst
		outcomes := map[string]renewOutcome{
			renewalOK:        renewSucceeds(credential.Renewed{Fields: map[string][]byte{"token": []byte("t")}}),
			renewalRetry:     renewTransient(),
			renewalRejected:  renewRejected(),
			renewalBadParams: renewBadParams(),
		}
		for id := range outcomes {
			r.seedCredential(t, renewTenant, id, renewSharedKind, nil)
			r.seedUse(t, renewTenant, renewHolder, id, id, nil)
		}
		r.seedCredential(t, renewTenant, "backoff", renewSharedKind, func(c *credentialRow) {
			c.NextAttemptAt, c.LastError = new(testEpoch.Add(time.Minute).UnixMilli()), renewCauseUpstream
		})
		r.seedUse(t, renewTenant, renewHolder, "backoff", "backoff", nil)
		r.seedCredential(t, renewTenant, "leased", renewSharedKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "leased", "leased", nil)
		r.leaseCredential(t, "leased", "other", time.Hour)
		r.shared.renewFn = func(_ context.Context, _ credential.Support, state map[string][]byte, _ map[string]string) (credential.Renewed, error) {
			out := outcomes[string(state["refresh"])]
			return out.renewed, out.err
		}

		for id := range outcomes {
			_ = r.m.renewer.renew(t.Context(), renewTargetOf(id), renewBackground)
		}
		if err := r.m.renewer.renew(t.Context(), renewTargetOf("backoff"), renewForeground); !errors.Is(err, credential.ErrUpstream) {
			t.Errorf("renew during the backoff = %v, want ErrUpstream", err)
		}
		if err := r.m.renewer.renew(t.Context(), renewTargetOf("leased"), renewBackground); err != nil {
			t.Errorf("renew under another lease = %v, want nil", err)
		}

		points := counterPoints(t, reader, renewalsInstrument)
		got := map[string]int64{}
		for _, p := range points {
			if kind, _ := p.Attributes.Value(attribute.Key(kindAttribute)); kind.AsString() != renewSharedKind {
				t.Errorf("a renewal was counted under kind %q, want %q", kind.AsString(), renewSharedKind)
			}
			outcome, _ := p.Attributes.Value(attribute.Key(outcomeAttribute))
			got[outcome.AsString()] += p.Value
		}
		want := map[string]int64{renewalOK: 1, renewalRetry: 1, renewalRejected: 1, renewalBadParams: 1}
		if !maps.Equal(got, want) {
			t.Errorf("renewals by outcome = %v, want %v", got, want)
		}
		hist, ok := collected(t, reader, renewalDurationInstrument).Data.(metricdata.Histogram[float64])
		if !ok {
			t.Fatalf("%s is not a float64 histogram", renewalDurationInstrument)
		}
		var count uint64
		for _, p := range hist.DataPoints {
			count += p.Count
		}
		if count != 4 {
			t.Errorf("%d renewal durations were recorded, want 4", count)
		}
	})
}

// TestRenewWritesBackgroundAuditRows checks the audit rows of renewals: issued
// for a first value and renewed after, written only after the commit, without
// an identity in the background and with the caller's in the foreground, with
// identifiers only, and that a row that cannot be written only logs an Error.
func TestRenewWritesBackgroundAuditRows(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &renewIdentityAudit{}
		r := newRenewRig(t, e, withAudit(sink))
		r.seedCredential(t, renewTenant, "shared", renewSharedKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "git", "shared", nil)
		r.seedCredential(t, renewTenant, "per-holder", renewPerHolderKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "gh", "per-holder", nil)
		r.shared.setScript(renewSucceeds(credential.Renewed{
			Fields: map[string][]byte{"token": []byte("value-shared")}, ExpiresAt: testEpoch.Add(2 * time.Hour),
		}))

		if err := r.m.renewer.renew(t.Context(), renewTargetOf("shared"), renewBackground); err != nil {
			t.Fatalf("renew shared = %v", err)
		}
		if n := len(sink.taken()); n != 0 || r.changes.pending() != 1 {
			t.Fatalf("before the commit actions ran there are %d audit rows and %d pending actions, want 0 and 1",
				n, r.changes.pending())
		}
		r.changes.runPending()
		r.manual.Advance(90 * time.Minute)
		if err := r.m.renewer.renew(t.Context(), renewTargetOf("shared"), renewBackground); err != nil {
			t.Fatalf("renew shared again = %v", err)
		}
		r.changes.runPending()
		caller := authntest.Context(t, t.Context(), authntest.WithAccount("acct-1"))
		if err := r.m.renewer.renew(caller, renewHolderTarget("per-holder", "gh"), renewForeground); err != nil {
			t.Fatalf("renew per-holder = %v", err)
		}
		r.changes.runPending()

		entries, accounts := sink.taken(), sink.accounts.all()
		wantActions := []string{auditValueIssued, auditValueRenewed, auditValueIssued}
		wantAccounts := []string{"", "", "acct-1"}
		wantDetails := []map[string]string{
			{auditCredentialIDKey: "shared"},
			{auditCredentialIDKey: "shared"},
			{auditCredentialIDKey: "per-holder", "holder_kind": renewHolder.Kind, "holder_id": renewHolder.ID},
		}
		if len(entries) != len(wantActions) {
			t.Fatalf("audit rows = %+v, want %d", entries, len(wantActions))
		}
		for i, entry := range entries {
			if entry.Action != wantActions[i] || accounts[i] != wantAccounts[i] || !maps.Equal(entry.Detail, wantDetails[i]) {
				t.Errorf("audit row %d is %s by %q with %v, want %s by %q with %v",
					i, entry.Action, accounts[i], entry.Detail, wantActions[i], wantAccounts[i], wantDetails[i])
			}
			for _, v := range entry.Detail {
				if strings.Contains(v, "value-") {
					t.Errorf("audit row %d carries a value in its detail: %v", i, entry.Detail)
				}
			}
		}

		sink.err = errors.New("the audit trail is down")
		r.seedCredential(t, renewTenant, "unaudited", renewSharedKind, nil)
		r.seedUse(t, renewTenant, renewHolder, "unaudited", "unaudited", nil)
		if err := r.m.renewer.renew(t.Context(), renewTargetOf("unaudited"), renewBackground); err != nil {
			t.Fatalf("renew with a failing audit trail = %v, want nil", err)
		}
		r.changes.runPending()
		if row := r.credential(t, "unaudited"); row.Value == "" {
			t.Error("a failing audit trail kept the value from being written")
		}
		if lines := r.logs.lines(slog.LevelError, "an audit row could not be written"); len(lines) != 1 {
			t.Errorf("audit failure errors = %q, want one", lines)
		}
	})
}

// TestRenewStagesEventsInTheCommitTransaction checks that an event is staged
// in the transaction that changes the state, that the actions registered for
// after the commit run once it has committed, and that a rollback leaves
// neither the staged write nor the actions.
func TestRenewStagesEventsInTheCommitTransaction(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		setup := func(t *testing.T) (*renewRig, *renewIdentityAudit, *[]string) {
			sink := &renewIdentityAudit{}
			r := newRenewRig(t, e, withAudit(sink))
			r.seedCredential(t, renewTenant, "c1", renewSharedKind, nil)
			r.seedUse(t, renewTenant, renewHolder, "git", "c1", nil)
			r.shared.setScript(renewRejected())
			r.changes.afterCommitFn = func(tx *gorm.DB, fn func()) error { return registerCommitAction(tx, fn) }
			var statesInTx []string
			r.changes.stageFn = func(tx *gorm.DB, evt event.Event) error {
				if evt.Type != credential.EventCredentialInvalidated {
					return nil
				}
				var state string
				if err := tx.Raw(`SELECT state FROM `+credentialsTable+` WHERE tenant_id = ? AND id = ?`, renewTenant, "c1").
					Scan(&state).Error; err != nil {
					return err
				}
				statesInTx = append(statesInTx, state)
				return tx.Exec(`UPDATE `+credentialsTable+` SET description = ? WHERE tenant_id = ? AND id = ?`,
					"staged", renewTenant, "c1").Error
			}
			return r, sink, &statesInTx
		}

		t.Run("commit", func(t *testing.T) {
			r, sink, statesInTx := setup(t)
			var committed []string
			sink.onRecord = func(audit.Entry) { committed = append(committed, r.credential(t, "c1").State) }
			if err := r.m.renewer.renew(t.Context(), renewTargetOf("c1"), renewForeground); err != nil {
				t.Fatalf("renew = %v, want nil", err)
			}
			if !slices.Equal(*statesInTx, []string{string(credential.StateInvalid)}) {
				t.Errorf("the invalidation was staged seeing states %v, want the invalid state of its own transaction", *statesInTx)
			}
			if row := r.credential(t, "c1"); row.Description != "staged" {
				t.Errorf("the staged write is %q after the commit, want it kept", row.Description)
			}
			if len(sink.forAction(auditInvalidated)) != 1 || !slices.Equal(committed, []string{string(credential.StateInvalid)}) {
				t.Errorf("the audit action ran seeing committed states %v, want once after the commit", committed)
			}
		})

		t.Run("rollback", func(t *testing.T) {
			r, sink, statesInTx := setup(t)
			r.changes.bumpFn = func(*gorm.DB, string, []credential.Holder) error { return errors.New("bump failed") }
			if err := r.m.renewer.renew(t.Context(), renewTargetOf("c1"), renewForeground); err == nil {
				t.Fatal("renew = nil, want the internal error of the rolled-back transaction")
			}
			if len(*statesInTx) != 1 {
				t.Fatalf("the invalidation was staged %d times, want once before the rollback", len(*statesInTx))
			}
			row := r.credential(t, "c1")
			if row.State != string(credential.StateValid) || row.Description != "" {
				t.Errorf("after the rollback the credential is %q with description %q, want valid and no staged write",
					row.State, row.Description)
			}
			if n := len(sink.taken()); n != 0 {
				t.Errorf("a rolled-back transaction ran %d audit actions, want none", n)
			}
			if row.LeaseHolder != "" {
				t.Errorf("the lease is held by %q after the internal error, want it released", row.LeaseHolder)
			}
		})
	})
}

// TestRenewCommitDoesNotDeadlockWithHold checks on PostgreSQL that a renewal
// commit and a Hold that repoints the alias to another credential both
// complete, whichever takes the holder row first. The Hold locks, as the real
// one does, only the credential rows its new set points at, then the holder row,
// then writes the use row; the commit locks the old credential row, then the
// holder row through the changes seam's bump, then writes the use row.
func TestRenewCommitDoesNotDeadlockWithHold(t *testing.T) {
	for _, e := range engines {
		if e.name != "postgres" {
			continue
		}
		t.Run(e.name, func(t *testing.T) {
			setup := func(t *testing.T) *renewRig {
				r := newRenewRig(t, e)
				r.changes.bumpFn = renewBumpInByteOrder
				r.seedCredential(t, renewTenant, "a", renewPerHolderKind, nil)
				r.seedCredential(t, renewTenant, "b", renewPerHolderKind, nil)
				r.seedHolder(t, renewHolder)
				r.seedUse(t, renewTenant, renewHolder, "gh", "a", nil)
				return r
			}
			// hold runs the Hold; it reports its connection's process on pid
			// when pid is not nil, and once it holds the holder row it closes
			// locked and waits for proceed when locked is not nil.
			hold := func(r *renewRig, pid chan<- int64, locked chan<- struct{}, proceed <-chan struct{}) error {
				return r.database.session(t).Transaction(func(tx *gorm.DB) error {
					if pid != nil {
						var own int64
						if err := tx.Raw(`SELECT pg_backend_pid()`).Scan(&own).Error; err != nil {
							return err
						}
						pid <- own
					}
					var ids []string
					if err := tx.Raw(`SELECT id FROM `+credentialsTable+` WHERE tenant_id = ? AND id IN (?) ORDER BY id`+
						r.m.stmts.Lock, renewTenant, "b").Scan(&ids).Error; err != nil {
						return err
					}
					var kinds []string
					if err := tx.Raw(`SELECT kind FROM `+holdersTable+` WHERE tenant_id = ? AND kind = ? AND id = ?`+
						r.m.stmts.Lock, renewTenant, renewHolder.Kind, renewHolder.ID).Scan(&kinds).Error; err != nil {
						return err
					}
					if locked != nil {
						close(locked)
						<-proceed
					}
					if err := tx.Exec(`UPDATE `+usesTable+` SET credential_id = ?, lease_holder = '', lease_until = NULL`+
						` WHERE tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?`,
						"b", renewTenant, renewHolder.Kind, renewHolder.ID, "gh").Error; err != nil {
						return err
					}
					return tx.Exec(`UPDATE `+holdersTable+` SET sequence = sequence + 1 WHERE tenant_id = ? AND kind = ? AND id = ?`,
						renewTenant, renewHolder.Kind, renewHolder.ID).Error
				})
			}

			t.Run("hold locks first", func(t *testing.T) {
				r := setup(t)
				locked, proceed := make(chan struct{}), make(chan struct{})
				held := make(chan error, 1)
				go func() { held <- hold(r, nil, locked, proceed) }()
				renewAwait(t, locked, "the hold's locks")
				commitPID := renewCommitPID(t, r)
				done := r.renewAsync(t.Context(), renewHolderTarget("a", "gh"), renewForeground)
				if err := renewWaitForLockWaiter(t, r, renewAwait(t, commitPID, "the commit's lock of the old credential row")); err != nil {
					t.Fatalf("waiting for the commit to wait on the hold: %v", err)
				}
				close(proceed)
				if err := renewAwait(t, held, "the hold"); err != nil {
					t.Fatalf("the hold = %v, want it to complete", err)
				}
				if err := renewAwait(t, done, "renew's answer"); err != nil {
					t.Fatalf("renew = %v, want it to complete", err)
				}
				use := r.use(t, "gh")
				if use.CredentialID != "b" || use.Value != "" || use.LeaseHolder != "" {
					t.Errorf("the use points at %s with value %t and lease %q, want the hold's repointing alone",
						use.CredentialID, use.Value != "", use.LeaseHolder)
				}
				if n := r.perHolder.revokeCalls.count(); n != 1 {
					t.Errorf("the value issued for the repointed alias was revoked %d times, want once", n)
				}
			})

			t.Run("commit locks first", func(t *testing.T) {
				r := setup(t)
				held := make(chan error, 1)
				var once sync.Once
				var waitErr error
				r.changes.bumpFn = func(tx *gorm.DB, tenantID string, holders []credential.Holder) error {
					if err := renewBumpInByteOrder(tx, tenantID, holders); err != nil {
						return err
					}
					once.Do(func() {
						holdPID := make(chan int64, 1)
						go func() { held <- hold(r, holdPID, nil, nil) }()
						waitErr = renewWaitForLockWaiter(t, r, renewAwait(t, holdPID, "the hold's backend process"))
					})
					return nil
				}
				if err := r.m.renewer.renew(t.Context(), renewHolderTarget("a", "gh"), renewForeground); err != nil {
					t.Fatalf("renew = %v, want it to complete", err)
				}
				if waitErr != nil {
					t.Fatalf("waiting for the hold to wait on the commit: %v", waitErr)
				}
				if err := renewAwait(t, held, "the hold"); err != nil {
					t.Fatalf("the hold = %v, want it to complete", err)
				}
				use := r.use(t, "gh")
				if use.CredentialID != "b" || use.Value == "" || use.LeaseHolder != "" {
					t.Errorf("the use points at %s with value %t and lease %q, want the renewal written then repointed",
						use.CredentialID, use.Value != "", use.LeaseHolder)
				}
				var sequence int64
				if err := r.database.session(t).Raw(`SELECT sequence FROM `+holdersTable+` WHERE tenant_id = ? AND kind = ? AND id = ?`,
					renewTenant, renewHolder.Kind, renewHolder.ID).Scan(&sequence).Error; err != nil || sequence != 2 {
					t.Errorf("the holder's sequence is %d (%v), want 2, one from the commit's bump and one from the hold", sequence, err)
				}
			})
		})
	}
}

// TestRenewCommitBumpsHoldersInByteOrder checks on PostgreSQL that a commit of
// a shared value and another transaction that bumps the same holders in byte
// order of kind and ID both complete when the holders table's collation orders
// the holders otherwise.
func TestRenewCommitBumpsHoldersInByteOrder(t *testing.T) {
	for _, e := range engines {
		if e.name != "postgres" {
			continue
		}
		t.Run(e.name, func(t *testing.T) {
			r := newRenewRig(t, e)
			r.changes.bumpFn = renewBumpInByteOrder
			err := r.database.session(t).Exec(`ALTER TABLE ` + holdersTable + ` ALTER COLUMN id TYPE TEXT COLLATE "und-x-icu"`).Error
			if err != nil {
				t.Fatalf("giving the holder IDs a collation unlike byte order: %v", err)
			}
			upper, lower := credential.Holder{Kind: renewHolder.Kind, ID: "Sbx-2"}, renewHolder
			r.seedCredential(t, renewTenant, "s", renewSharedKind, nil)
			for _, h := range []credential.Holder{upper, lower} {
				r.seedHolder(t, h)
				r.seedUse(t, renewTenant, h, "git", "s", nil)
			}
			r.shared.setScript(renewSucceeds(credential.Renewed{Fields: map[string][]byte{"token": []byte("t")}}))
			var first string
			err = r.database.session(t).Raw(`SELECT id FROM `+holdersTable+` WHERE tenant_id = ? ORDER BY id LIMIT 1`,
				renewTenant).Scan(&first).Error
			if err != nil || first != lower.ID {
				t.Fatalf("the collation orders %q first (%v), want %q, which byte order puts last", first, err, lower.ID)
			}

			locked, proceed := make(chan struct{}), make(chan struct{})
			bumped := make(chan error, 1)
			go func() {
				bumped <- r.database.session(t).Transaction(func(tx *gorm.DB) error {
					if err := renewBumpInByteOrder(tx, renewTenant, []credential.Holder{upper}); err != nil {
						return err
					}
					close(locked)
					<-proceed
					return renewBumpInByteOrder(tx, renewTenant, []credential.Holder{lower})
				})
			}()
			renewAwait(t, locked, "the other transaction's lock of the first holder in byte order")
			commitPID := renewCommitPID(t, r)
			done := r.renewAsync(t.Context(), renewTargetOf("s"), renewForeground)
			if err := renewWaitForLockWaiter(t, r, renewAwait(t, commitPID, "the commit's lock of the credential row")); err != nil {
				t.Fatalf("waiting for the commit to wait on the other transaction: %v", err)
			}
			close(proceed)
			if err := renewAwait(t, bumped, "the other transaction"); err != nil {
				t.Errorf("the other transaction = %v, want it to complete", err)
			}
			if err := renewAwait(t, done, "renew's answer"); err != nil {
				t.Errorf("renew = %v, want it to complete", err)
			}
			for _, h := range []credential.Holder{upper, lower} {
				var sequence int64
				err := r.database.session(t).Raw(`SELECT sequence FROM `+holdersTable+` WHERE tenant_id = ? AND kind = ? AND id = ?`,
					renewTenant, h.Kind, h.ID).Scan(&sequence).Error
				if err != nil || sequence != 2 {
					t.Errorf("the sequence of %s is %d (%v), want 2, one from each transaction", h.ID, sequence, err)
				}
			}
		})
	}
}

// renewBumpInByteOrder stands in for the changes seam's bump on PostgreSQL: it
// raises the sequence of each distinct holder in byte order of kind and ID, one
// statement per holder.
func renewBumpInByteOrder(tx *gorm.DB, tenantID string, holders []credential.Holder) error {
	sorted := slices.Clone(holders)
	slices.SortFunc(sorted, func(a, b credential.Holder) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	for _, h := range slices.Compact(sorted) {
		err := tx.Exec(`UPDATE `+holdersTable+` SET sequence = sequence + 1 WHERE tenant_id = ? AND kind = ? AND id = ?`,
			tenantID, h.Kind, h.ID).Error
		if err != nil {
			return err
		}
	}
	return nil
}

// renewWaitForLockWaiter waits until the PostgreSQL backend process pid waits
// for a lock.
func renewWaitForLockWaiter(t *testing.T, r *renewRig, pid int64) error {
	deadline := time.Now().Add(coretest.Scale(10 * time.Second))
	for {
		var waiting int64
		err := r.database.session(t).Raw(`SELECT count(*) FROM pg_stat_activity`+
			` WHERE pid = ? AND wait_event_type = 'Lock'`, pid).Scan(&waiting).Error
		if err != nil {
			return err
		}
		if waiting > 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the backend %d did not come to wait for a lock", pid)
		}
		time.Sleep(time.Millisecond)
	}
}

// renewCommitPID answers the PostgreSQL backend process of the first
// transaction of r's manager that locks a credential row, sent just before the
// locking statement runs.
func renewCommitPID(t *testing.T, r *renewRig) <-chan int64 {
	t.Helper()
	pid := make(chan int64, 1)
	var once sync.Once
	err := r.m.db.Callback().Row().Before("gorm:row").Register("renew-test:commit-pid", func(tx *gorm.DB) {
		sql := tx.Statement.SQL.String()
		if tx.Error != nil || !strings.Contains(sql, "SELECT * FROM "+credentialsTable) || !strings.Contains(sql, "FOR UPDATE") {
			return
		}
		once.Do(func() {
			var own int64
			if err := tx.Statement.ConnPool.QueryRowContext(tx.Statement.Context, `SELECT pg_backend_pid()`).Scan(&own); err != nil {
				t.Errorf("reading the commit's backend process: %v", err)
			}
			pid <- own
		})
	})
	if err != nil {
		t.Fatalf("registering the hook: %v", err)
	}
	return pid
}
