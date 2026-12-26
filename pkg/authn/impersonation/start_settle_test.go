package impersonation

import (
	"context"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
)

const target2 = authn.AccountID("acct-user-2")

// TestStartSettlesALapsedRecordWithItsOwnEvent checks that a start ends a lapsed
// record in its transaction and, after commit, counts, publishes its ended event
// and writes its end audit row under the record's initiator.
func TestStartSettlesALapsedRecordWithItsOwnEvent(t *testing.T) {
	onEachDialect(t, func(t *testing.T, r *rig) {
		ctx := context.Background()
		r.accounts.put(target2, authn.Account{Kind: authn.KindUser, Status: authn.StatusActive})
		r.memberships.set(target2, tenantA, true)
		firstRequest := request()
		firstRequest.Target = target2
		first, err := r.p.Start(ctx, adminIdentity(t), firstRequest)
		if err != nil {
			t.Fatalf("the first Start: %v", err)
		}

		r.accounts.put(otherAdminID, authn.Account{Kind: authn.KindUser, Status: authn.StatusActive})
		r.audit.reset()
		r.memberships.set(target2, tenantA, false)
		secondCtx := authntest.Context(t, context.Background(), adminOpts(authntest.WithAccount(otherAdminID))...)
		second, err := r.p.Start(secondCtx, adminIdentity(t, authntest.WithAccount(otherAdminID)), request())
		if err != nil {
			t.Fatalf("the second Start: %v", err)
		}
		_, endedBy, reason := r.stored(first.ID)
		if reason == nil || *reason != authn.EndMembershipRemoved {
			t.Errorf("the lapsed record's end reason is %q, want membership-removed", reasonText(reason))
		}
		if endedBy != nil {
			t.Errorf("a lapse wrote an initiator %q, want none", *endedBy)
		}
		rows := r.audit.entries()
		actors := r.audit.recordedActors()
		if len(rows) != len(actors) {
			t.Fatalf("the start wrote %d audit rows but recorded %d identities", len(rows), len(actors))
		}
		endRows := 0
		endAt := -1
		for i, row := range rows {
			if row.Action == actionEnd {
				endRows++
				endAt = i
			}
		}
		if endRows != 1 || endAt < 0 {
			t.Fatalf("the start wrote %d end audit rows, want 1: %+v", endRows, rows)
		}
		checkEndAuditRow(t, rows[endAt], actors[endAt], actorID, first.ID, target2, tenantA, authn.EndMembershipRemoved)
		payload := r.endedPayload()
		if payload.GrantID != first.ID || payload.EndedBy != "membership-removed" {
			t.Errorf("the ended payload is %+v, want the lapsed record and its cause category", payload)
		}
		if got := r.counter(outcomeEnded); got != 1 {
			t.Errorf("the ended counter reads %d, want 1", got)
		}
		if second.ID == first.ID {
			t.Error("the second start reused the first record")
		}
	})
}

// TestTheStartEndRowKeepsTheDerivedIdentityToItsRecord checks that a start
// settling a lapsed record writes the end row under the record's initiator,
// while the ended event and the tenant-name query see the starting
// administrator's identity alone.
func TestTheStartEndRowKeepsTheDerivedIdentityToItsRecord(t *testing.T) {
	onEachDialect(t, func(t *testing.T, r *rig) {
		ctx := context.Background()
		r.accounts.put(target2, authn.Account{Kind: authn.KindUser, Status: authn.StatusActive})
		r.memberships.set(target2, tenantA, true)
		firstRequest := request()
		firstRequest.Target = target2
		first, err := r.p.Start(ctx, adminIdentity(t), firstRequest)
		if err != nil {
			t.Fatalf("the first Start: %v", err)
		}

		r.accounts.put(otherAdminID, authn.Account{Kind: authn.KindUser, Status: authn.StatusActive})
		r.audit.reset()
		names := &recordingNames{}
		r.p.tenantNames = names
		r.memberships.set(target2, tenantA, false)
		secondCtx := authntest.Context(t, context.Background(), adminOpts(authntest.WithAccount(otherAdminID))...)
		if _, err := r.p.Start(secondCtx, adminIdentity(t, authntest.WithAccount(otherAdminID)), request()); err != nil {
			t.Fatalf("the second Start: %v", err)
		}

		rows := r.audit.entries()
		actors := r.audit.recordedActors()
		if len(rows) != len(actors) {
			t.Fatalf("the start wrote %d audit rows but recorded %d identities", len(rows), len(actors))
		}
		endRows := 0
		endAt := -1
		for i, row := range rows {
			if row.Action == actionEnd {
				endRows++
				endAt = i
			}
		}
		if endRows != 1 || endAt < 0 {
			t.Fatalf("the start wrote %d end audit rows, want 1: %+v", endRows, rows)
		}
		checkEndAuditRow(t, rows[endAt], actors[endAt], actorID, first.ID, target2, tenantA, authn.EndMembershipRemoved)

		publishers := r.bus.publishedIdentities()
		if len(publishers) != 1 || publishers[0].key != string(otherAdminID) || publishers[0].impersonating {
			t.Errorf("the ended event was published under %+v, want the starting administrator %q", publishers, otherAdminID)
		}
		asked := names.recordedIdentities()
		if len(asked) == 0 {
			t.Fatal("the tenant name was not queried")
		}
		for _, actor := range asked {
			if actor.key != string(otherAdminID) || actor.impersonating {
				t.Errorf("the tenant name query saw identity %+v, want the starting administrator %q", actor, otherAdminID)
			}
		}
	})
}

// TestStartAnnouncesNoLapseWhenItsRecordTransactionRollsBack checks that a rolled-back record transaction leaves neither the lapse nor its count, event and audit row.
func TestStartAnnouncesNoLapseWhenItsRecordTransactionRollsBack(t *testing.T) {
	onEachDialect(t, func(t *testing.T, r *rig) {
		ctx := context.Background()
		first, err := r.p.Start(ctx, adminIdentity(t), request())
		if err != nil {
			t.Fatalf("the first Start: %v", err)
		}
		r.audit.reset()
		r.clock.advance(31 * time.Minute)

		if _, err := r.p.record(ctx, adminIdentity(t), request(), 30*time.Minute, first.ID, r.clock.read()); err == nil {
			t.Fatal("record = nil error, want the insert's failure")
		}
		if endedAt, _, _ := r.stored(first.ID); endedAt != nil {
			t.Errorf("a rolled-back transaction ended the prior record: %v", *endedAt)
		}
		if rows := r.audit.entries(); len(rows) != 0 {
			t.Errorf("a rolled-back transaction wrote audit rows: %+v", rows)
		}
		if events := r.bus.ofType(authn.EventImpersonationEnded); len(events) != 0 {
			t.Errorf("a rolled-back transaction published %d ended events, want none", len(events))
		}
		if got := r.counter(outcomeEnded); got != 0 {
			t.Errorf("a rolled-back transaction counted %d ended sessions, want 0", got)
		}
		if got := r.recordCount(); got != 1 {
			t.Errorf("the table holds %d records, want the first one alone", got)
		}
	})
}
