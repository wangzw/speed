package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/tenant"
)

// deleteKinds holds the renewers of the kinds a Delete case declares beside the
// Create kinds, so a case can inspect their Discard calls.
type deleteKinds struct {
	shared    *testRenewer
	perHolder *testRenewer
	create    createKindSet
}

// deleteManager builds a test manager that keeps the real deleter, declares the
// Create kinds and a shared-value and a per-holder renewer kind, and enters
// tenant "acme".
func deleteManager(t *testing.T, e engine, opts ...testOption) (*testManager, context.Context, deleteKinds) {
	t.Helper()
	kinds := deleteKinds{shared: newSharedRenewer(), perHolder: newPerHolderRenewer()}
	all := append([]testOption{
		withKinds(
			renewerResource(withdrawKindPerHolder, kinds.perHolder),
			renewerResource(withdrawKindShared, kinds.shared),
		),
		withRealConstructors("newDeleter"),
	}, opts...)
	tm, created := createManager(t, e, all...)
	kinds.create = created
	return tm, tm.enter(t, "acme"), kinds
}

// deleteLog sends the manager's log to a buffer the case reads.
func deleteLog(tm *testManager) *bytes.Buffer {
	var logged bytes.Buffer
	tm.m.logger = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return &logged
}

// deleteGone fails the case unless tenant "acme" has no credential row with
// the ID.
func deleteGone(t *testing.T, tm *testManager, id string) {
	t.Helper()
	if row, found := createRow(t, tm, "acme", id); found {
		t.Errorf("the credential %s still has a row: %+v", id, row)
	}
}

// deleteSharedRow stores a credential of the shared-value kind that holds a
// shared value and came from the provider, with a use by holder A under an
// alias named after the ID.
func deleteSharedRow(t *testing.T, tm *testManager, id, provider string) credentialRow {
	t.Helper()
	row := tablesCredentialRow(t, "acme", id, "", id)
	row.Kind, row.Form, row.Provider = withdrawKindShared, string(credential.FormValue), provider
	row.Disabled, row.AccountDisabled, row.MembershipSuspended, row.Deleting = false, false, false, false
	tablesMustCreate(t, tm.database, "the credential "+id, &row)
	withdrawUse(t, tm, withdrawHolderA, id, id, "")
	return row
}

// deleteUsed stores a per-holder credential with a use by each of the two
// holders under an alias named after the credential, the first of which holds
// an issued value. Unlike modifyUsed, several of them can coexist.
func deleteUsed(t *testing.T, tm *testManager, ctx context.Context, name string) credential.Credential {
	t.Helper()
	got := withdrawCreate(t, tm, ctx, withdrawKindPerHolder, name)
	withdrawUse(t, tm, withdrawHolderA, name, got.ID, withdrawSecretValue)
	withdrawUse(t, tm, withdrawHolderB, name, got.ID, "")
	return got
}

// deleteProbe is a request a case sends through a Support's client to tell
// which client it is.
func deleteProbe(t *testing.T) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.test/", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

// deleteSession stores an unfinished authorization session that authorizes
// the credential target again.
func deleteSession(t *testing.T, tm *testManager, id, target string) {
	t.Helper()
	row := tablesAuthSessionRow(t, "acme", id, nil)
	row.TargetCredential = target
	tablesMustCreate(t, tm.database, "the authorization session "+id, &row)
}

// deleteSessions returns the IDs of the authorization sessions of tenant
// "acme" in order.
func deleteSessions(t *testing.T, tm *testManager) []string {
	t.Helper()
	var rows []authSessionRow
	if err := tm.database.session(t).Where("tenant_id = ?", "acme").Order("id").Find(&rows).Error; err != nil {
		t.Fatalf("reading the authorization sessions: %v", err)
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
}

// deleteReclaims returns the reclaim rows of tenant "acme".
func deleteReclaims(t *testing.T, tm *testManager) []reclaimRow {
	t.Helper()
	var rows []reclaimRow
	if err := tm.database.session(t).Where("tenant_id = ?", "acme").Order("credential_id").Find(&rows).Error; err != nil {
		t.Fatalf("reading the reclaim rows: %v", err)
	}
	return rows
}

// deleteRevocationsOf returns the revocation rows of tenant "acme" that belong
// to the credential.
func deleteRevocationsOf(t *testing.T, tm *testManager, id string) []revocationRow {
	t.Helper()
	return slices.DeleteFunc(withdrawRevocations(t, tm), func(r revocationRow) bool { return r.CredentialID != id })
}

// deleteDiscards returns every Discard call the renewers of the case's kinds
// received.
func deleteDiscards(kinds deleteKinds) []testDiscardCall {
	return append(append(kinds.shared.discardCalls.all(), kinds.perHolder.discardCalls.all()...),
		kinds.create.auth.discardCalls.all()...)
}

// deleteCrash is what a double panics with to stand for the process exiting
// at that point of a deletion.
type deleteCrash struct{}

// deleteSurvive runs fn and reports whether it stopped at a deleteCrash.
func deleteSurvive(fn func()) (crashed bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(deleteCrash); !ok {
				panic(r)
			}
			crashed = true
		}
	}()
	fn()
	return false
}

// deleteWithdrawn decodes the only event the case staged.
func deleteWithdrawn(t *testing.T, tm *testManager) (event.Event, credential.CredentialWithdrawn) {
	t.Helper()
	return modifyWithdrawn(t, tm, 1)
}

// TestDeleteRefusedWhileInUse checks that a deletion without force answers
// ErrInUse while a holder uses the credential and changes nothing, that a use
// of a credential already deleted does not count, and that the same deletion
// succeeds once the holder is released.
func TestDeleteRefusedWhileInUse(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := deleteManager(t, e)
		got := modifyUsed(t, tm, ctx, "in-use")
		queryUse(t, tm, credential.Holder{Kind: "sandbox", ID: "sbx-old"}, "git", got.ID, true)
		row, uses := withdrawRow(t, tm, got.ID), withdrawUses(t, tm)

		err := tm.m.Delete(ctx, got.ID, credential.DeleteOptions{})
		createExpect(t, "Delete of a credential in use", err, credential.ErrInUse)
		if after := withdrawRow(t, tm, got.ID); !reflect.DeepEqual(after, row) {
			t.Errorf("the refused Delete changed the row from %+v to %+v", row, after)
		}
		if after := withdrawUses(t, tm); !reflect.DeepEqual(after, uses) {
			t.Errorf("the refused Delete changed the uses from %+v to %+v", uses, after)
		}
		if n := tm.changes.bumpCalls.count() + tm.changes.stageCalls.count() + tm.revoker.revokeMarkedCalls.count(); n != 0 {
			t.Errorf("%d calls reached the seams, want none", n)
		}

		if err = tm.database.session(t).Where("tenant_id = ? AND credential_id = ? AND credential_deleted = ?",
			"acme", got.ID, false).Delete(&useRow{}).Error; err != nil {
			t.Fatalf("releasing the holders: %v", err)
		}
		if err = tm.m.Delete(ctx, got.ID, credential.DeleteOptions{}); err != nil {
			t.Fatalf("Delete after the holders were released: %v", err)
		}
		deleteGone(t, tm, got.ID)
	})
}

// TestDeleteForceWithdrawsFromHolders checks that a forced deletion removes the
// credential row while the holders' uses stay, marked deleted, with their
// values and leases cleared, and that each holder is bumped once and the
// withdrawn event naming them is staged.
func TestDeleteForceWithdrawsFromHolders(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := deleteManager(t, e)
		got := modifyUsed(t, tm, ctx, "forced")

		if err := tm.m.Delete(ctx, got.ID, credential.DeleteOptions{Force: true}); err != nil {
			t.Fatalf("Delete with force: %v", err)
		}

		deleteGone(t, tm, got.ID)
		uses := withdrawUses(t, tm)
		if len(uses) != 2 {
			t.Fatalf("the use rows are %+v, want both kept", uses)
		}
		for _, use := range uses {
			if !use.CredentialDeleted || use.Value != "" || use.ValueIssuedAt != nil || use.ValueExpiresAt != nil ||
				use.LeaseHolder != "" || use.LeaseUntil != nil {
				t.Errorf("the use row %s is %+v, want it marked deleted with no value or lease", use.HolderID, use)
			}
		}
		bumps := tm.changes.bumpCalls.all()
		if len(bumps) != 1 || bumps[0].Tenant != "acme" || !slices.Equal(bumps[0].Holders, modifyHolders) {
			t.Errorf("bump was called %+v, want once for both holders of tenant acme", bumps)
		}
		evt, payload := deleteWithdrawn(t, tm)
		if evt.Type != credential.EventCredentialWithdrawn || evt.TenantID != "acme" || payload.CredentialID != got.ID ||
			payload.Reason != "deleted" || !slices.Equal(payload.Holders, modifyHolders) {
			t.Errorf("the staged event is %+v with payload %+v, want withdrawn, deleted, both holders", evt, payload)
		}
	})
}

// TestDeleteWithoutHoldersPublishesNothing checks that deleting a credential
// nobody uses stages no event.
func TestDeleteWithoutHoldersPublishesNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := deleteManager(t, e)
		got := withdrawCreate(t, tm, ctx, createKindStatic, "unused")

		if err := tm.m.Delete(ctx, got.ID, credential.DeleteOptions{}); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		deleteGone(t, tm, got.ID)
		if staged := tm.changes.stageCalls.all(); len(staged) != 0 {
			t.Errorf("the events %+v were staged, want none", staged)
		}
	})
}

// TestDeleteLeavesNoRowsBehind checks that a credential registered, replaced
// and deleted leaves no credential row, no revocation row, no authorization
// session and no ciphertext of its fields anywhere it was stored.
func TestDeleteLeavesNoRowsBehind(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := deleteManager(t, e)
		got := modifyUsed(t, tm, ctx, "traceless")
		if _, err := tm.m.Replace(ctx, got.ID, replaceFreeFields()); err != nil {
			t.Fatalf("Replace: %v", err)
		}
		deleteSession(t, tm, "reauth", got.ID)
		var sealed []string
		if err := tm.database.session(t).Raw("SELECT fields FROM "+credentialsTable+" WHERE tenant_id = ? AND id = ?",
			"acme", got.ID).Scan(&sealed).Error; err != nil || len(sealed) != 1 || sealed[0] == "" {
			t.Fatalf("reading the sealed fields: %v %q", err, sealed)
		}
		if len(deleteRevocationsOf(t, tm, got.ID)) == 0 {
			t.Fatal("the replacement left no revocation row to delete")
		}

		if err := tm.m.Delete(ctx, got.ID, credential.DeleteOptions{Force: true}); err != nil {
			t.Fatalf("Delete: %v", err)
		}

		deleteGone(t, tm, got.ID)
		if rows := deleteRevocationsOf(t, tm, got.ID); len(rows) != 0 {
			t.Errorf("the revocation rows %+v are left", rows)
		}
		if ids := deleteSessions(t, tm); len(ids) != 0 {
			t.Errorf("the authorization sessions %v are left", ids)
		}
		var stored []string
		for _, column := range []string{
			"SELECT fields FROM " + credentialsTable, "SELECT value FROM " + credentialsTable,
			"SELECT state FROM " + revocationsTable, "SELECT value FROM " + usesTable,
		} {
			var texts []string
			if err := tm.database.session(t).Raw(column).Scan(&texts).Error; err != nil {
				t.Fatalf("%s: %v", column, err)
			}
			stored = append(stored, texts...)
		}
		if slices.Contains(stored, sealed[0]) {
			t.Errorf("the ciphertext of the fields is still stored")
		}
	})
}

// TestDeleteDropsTargetAuthSessions checks that an unfinished authorization
// that would authorize the credential again is deleted with it, while one for
// another credential stays.
func TestDeleteDropsTargetAuthSessions(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := deleteManager(t, e)
		got := withdrawCreate(t, tm, ctx, createKindStatic, "reauthorized")
		other := withdrawCreate(t, tm, ctx, createKindStatic, "other")
		deleteSession(t, tm, "for-it", got.ID)
		deleteSession(t, tm, "for-other", other.ID)

		if err := tm.m.Delete(ctx, got.ID, credential.DeleteOptions{}); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if ids := deleteSessions(t, tm); !slices.Equal(ids, []string{"for-other"}) {
			t.Errorf("the authorization sessions are %v, want only the one for the other credential", ids)
		}
	})
}

// TestDeleteRevokesAndDiscardsOnce checks that the marked values are revoked
// once after the marking committed and that the original and the shared value
// go to the renewer's Discard once, with the tenant and the provider's client,
// and that failures of either are logged and do not stop the deletion.
func TestDeleteRevokesAndDiscardsOnce(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, kinds := deleteManager(t, e)
		logged := deleteLog(tm)
		row := deleteSharedRow(t, tm, "shared-1", "github")
		withdrawPriorRevocation(t, tm, "prior", row.ID, withdrawHolderA, "git")
		var seen []revocationRow
		tm.revoker.revokeMarkedFn = func(context.Context, string, revokeSelector) error {
			seen = deleteRevocationsOf(t, tm, row.ID)
			return nil
		}

		if err := tm.m.Delete(ctx, row.ID, credential.DeleteOptions{Force: true}); err != nil {
			t.Fatalf("Delete: %v", err)
		}

		calls := tm.revoker.revokeMarkedCalls.all()
		if want := []fakeRevokeCall{{Tenant: "acme", Selector: revokeSelector{credentialID: row.ID}}}; !slices.Equal(calls, want) {
			t.Errorf("revokeMarked was called %+v, want %+v", calls, want)
		}
		if len(seen) != 1 || !seen[0].MustRevoke {
			t.Errorf("revokeMarked saw the revocation rows %+v, want the earlier one marked to be revoked", seen)
		}
		discards := kinds.shared.discardCalls.all()
		if len(discards) != 1 {
			t.Fatalf("Discard was called %d times, want once", len(discards))
		}
		d := discards[0]
		if string(d.State["token"]) != tablesSecretField || string(d.Value["access_token"]) != tablesSecretValue {
			t.Errorf("Discard got the state %q and the value %q, want the original and the shared value", d.State, d.Value)
		}
		if d.Support.Tenant != "acme" {
			t.Errorf("Discard got the tenant %q, want acme", d.Support.Tenant)
		}
		resp, err := d.Support.HTTP.Do(deleteProbe(t))
		if resp != nil {
			_ = resp.Body.Close()
		}
		if err == nil || !strings.Contains(err.Error(), `"github"`) {
			t.Errorf("Discard got a client that answers %v, want the client of the provider github", err)
		}
		deleteGone(t, tm, row.ID)

		boom := errors.New("the third party is down")
		tm.revoker.revokeMarkedFn = func(context.Context, string, revokeSelector) error { return boom }
		kinds.shared.discardFn = func(context.Context, credential.Support, map[string][]byte, map[string][]byte) error {
			return boom
		}
		failing := deleteSharedRow(t, tm, "shared-2", "")
		if err := tm.m.Delete(ctx, failing.ID, credential.DeleteOptions{Force: true}); err != nil {
			t.Fatalf("Delete with a failing revocation and discard: %v", err)
		}
		deleteGone(t, tm, failing.ID)
		if n := tm.revoker.revokeMarkedCalls.count(); n != 2 {
			t.Errorf("revokeMarked was called %d times, want once per deletion", n)
		}
		discards = kinds.shared.discardCalls.all()
		if len(discards) != 2 || discards[1].Support.HTTP != tm.m.kinds.providerClient("") {
			t.Errorf("Discard was called %d times, want once per deletion, the second with the public client", len(discards))
		}
		text := logged.String()
		if strings.Count(text, "level=WARN") != 2 || !strings.Contains(text, boom.Error()) {
			t.Errorf("the log is\n%s\nwant one Warn for the revocation and one for the discard", text)
		}
		if strings.Contains(text, tablesSecretField) || strings.Contains(text, tablesSecretValue) {
			t.Errorf("the log carries a secret:\n%s", text)
		}
	})
}

// TestDeleteStaticKindSkipsDiscard checks that a kind without a renewer has
// nothing discarded and nothing moved to the revocations table.
func TestDeleteStaticKindSkipsDiscard(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, kinds := deleteManager(t, e)
		got := withdrawCreate(t, tm, ctx, createKindStatic, "static")
		withdrawUse(t, tm, withdrawHolderA, "git", got.ID, withdrawSecretValue)
		var moved int
		tm.revoker.revokeMarkedFn = func(context.Context, string, revokeSelector) error {
			moved = len(deleteRevocationsOf(t, tm, got.ID))
			return nil
		}

		if err := tm.m.Delete(ctx, got.ID, credential.DeleteOptions{Force: true}); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		deleteGone(t, tm, got.ID)
		if calls := deleteDiscards(kinds); len(calls) != 0 {
			t.Errorf("Discard was called %+v, want never", calls)
		}
		if moved != 0 {
			t.Errorf("%d revocation rows were written, want none for a kind without a renewer", moved)
		}
	})
}

// TestDeleteKindMissingStillDeletes checks that a credential whose kind no
// enabled module declares is deleted, with a Warn and no Discard.
func TestDeleteKindMissingStillDeletes(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, kinds := deleteManager(t, e)
		logged := deleteLog(tm)
		withdrawGoneRow(t, tm, "gone", "gone")
		withdrawUse(t, tm, withdrawHolderA, "git", "gone", withdrawSecretValue)

		if err := tm.m.Delete(ctx, "gone", credential.DeleteOptions{Force: true}); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		deleteGone(t, tm, "gone")
		if rows := deleteRevocationsOf(t, tm, "gone"); len(rows) != 0 {
			t.Errorf("the revocation rows %+v are left", rows)
		}
		if calls := deleteDiscards(kinds); len(calls) != 0 {
			t.Errorf("Discard was called %+v, want never", calls)
		}
		if text := logged.String(); strings.Count(text, "level=WARN") != 1 || !strings.Contains(text, withdrawKindGone) {
			t.Errorf("the log is\n%s\nwant one Warn naming the missing kind", text)
		}
	})
}

// TestDeleteDirectoryRecordsReclaim checks that deleting a directory
// credential records it for reclaim and clears its directory, and that the
// personal-tenant deletion removes the directory at once and keeps no reclaim
// row.
func TestDeleteDirectoryRecordsReclaim(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := deleteManager(t, e)
		dir, err := tm.m.Create(ctx, credential.Spec{Name: "dir", Kind: createKindDir})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		withdrawUse(t, tm, withdrawHolderA, "home", dir.ID, "")

		if err = tm.m.Delete(ctx, dir.ID, credential.DeleteOptions{Force: true}); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		deleteGone(t, tm, dir.ID)
		reclaims := deleteReclaims(t, tm)
		if len(reclaims) != 1 || reclaims[0].CredentialID != dir.ID || reclaims[0].RecordedAt != tm.clock.Now().UnixMilli() {
			t.Errorf("the reclaim rows are %+v, want one for %s at the clock", reclaims, dir.ID)
		}
		if calls := tm.dirs.clearCalls.all(); !slices.Equal(calls, []fakeDirCall{{Tenant: "acme", ID: dir.ID}}) {
			t.Errorf("clear was called %+v, want once for the directory", calls)
		}
		if n := tm.dirs.removeCalls.count(); n != 0 {
			t.Errorf("remove was called %d times, want never", n)
		}

		personal, err := tm.m.Create(ctx, credential.Spec{Name: "personal", Kind: createKindDir})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err = tm.m.deleter.deleteCredential(ctx, "acme", personal.ID, deletePersonal); err != nil {
			t.Fatalf("deleteCredential in the personal mode: %v", err)
		}
		deleteGone(t, tm, personal.ID)
		if calls := tm.dirs.removeCalls.all(); !slices.Equal(calls, []fakeDirCall{{Tenant: "acme", ID: personal.ID}}) {
			t.Errorf("remove was called %+v, want once for the personal directory", calls)
		}
		if reclaims = deleteReclaims(t, tm); len(reclaims) != 1 || reclaims[0].CredentialID != dir.ID {
			t.Errorf("the reclaim rows are %+v, want only the one of the first directory", reclaims)
		}
	})
}

// TestDeleteDirectoryClearFailureKeepsGoing checks that a directory that
// cannot be cleared, or in the personal mode removed, does not stop the
// deletion: the failure is logged and the reclaim row stays for the scan.
func TestDeleteDirectoryClearFailureKeepsGoing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := deleteManager(t, e)
		logged := deleteLog(tm)
		boom := errors.New("the directory is busy")
		tm.dirs.clearFn = func(context.Context, string, string) error { return boom }
		tm.dirs.removeFn = func(context.Context, string, string) error { return boom }
		dir, err := tm.m.Create(ctx, credential.Spec{Name: "dir", Kind: createKindDir})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		personal, err := tm.m.Create(ctx, credential.Spec{Name: "personal", Kind: createKindDir})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}

		if err = tm.m.Delete(ctx, dir.ID, credential.DeleteOptions{}); err != nil {
			t.Fatalf("Delete with a failing clear: %v", err)
		}
		if err = tm.m.deleter.deleteCredential(ctx, "acme", personal.ID, deletePersonal); err != nil {
			t.Fatalf("deleteCredential in the personal mode with a failing removal: %v", err)
		}
		deleteGone(t, tm, dir.ID)
		deleteGone(t, tm, personal.ID)
		var reclaimed []string
		for _, r := range deleteReclaims(t, tm) {
			reclaimed = append(reclaimed, r.CredentialID)
		}
		if want := []string{dir.ID, personal.ID}; !slices.Equal(reclaimed, slices.Sorted(slices.Values(want))) {
			t.Errorf("the reclaim rows are %v, want both kept for the scan", reclaimed)
		}
		if text := logged.String(); strings.Count(text, "level=WARN") != 3 || !strings.Contains(text, boom.Error()) {
			t.Errorf("the log is\n%s\nwant a Warn for each failed clear and for the failed removal", text)
		}
	})
}

// deleteStepCounts counts the bumps and stages that went through; failBumps is
// how many bumps still fail before one goes through.
type deleteStepCounts struct {
	mu        sync.Mutex
	bumps     int
	stages    int
	failBumps int
}

// deleteFailUseUpdate makes the first update of the use rows through the model
// fail. In the deletion of a credential of a kind without a renewer the last
// step makes the first such update.
func deleteFailUseUpdate(t *testing.T, tm *testManager) {
	t.Helper()
	failed := false
	err := tm.m.db.Callback().Update().Before("gorm:update").Register("test:fail-use-update", func(db *gorm.DB) {
		if db.Statement.Table == usesTable && !failed {
			failed = true
			_ = db.AddError(errors.New("the use rows are locked"))
		}
	})
	if err != nil {
		t.Fatalf("registering the failing update: %v", err)
	}
}

// TestDeleteResumesAfterEachStep checks that a deletion stopped at any of its
// four steps is finished by the next call in the forced mode, as the renewal
// loop resumes it, that the holders are bumped and the event staged only once
// across both calls, and that a hook deletion stopped after its first step
// has its removed audit row written once.
func TestDeleteResumesAfterEachStep(t *testing.T) {
	for _, c := range []struct {
		step  string
		first deleteMode
		// stop makes the first call stop at the step and reports whether the
		// first call should answer an error.
		stop func(t *testing.T, tm *testManager, counts *deleteStepCounts) bool
	}{
		{"marking", deleteRequestedForce, func(_ *testing.T, _ *testManager, counts *deleteStepCounts) bool {
			counts.failBumps = 1
			return true
		}},
		{"revoking", deleteHook, func(_ *testing.T, tm *testManager, _ *deleteStepCounts) bool {
			first := true
			tm.revoker.revokeMarkedFn = func(context.Context, string, revokeSelector) error {
				if first {
					first = false
					panic(deleteCrash{})
				}
				return nil
			}
			return false
		}},
		{"clearing the directory", deleteHook, func(_ *testing.T, tm *testManager, _ *deleteStepCounts) bool {
			first := true
			tm.dirs.clearFn = func(context.Context, string, string) error {
				if first {
					first = false
					panic(deleteCrash{})
				}
				return nil
			}
			return false
		}},
		{"deleting the rows", deleteHook, func(t *testing.T, tm *testManager, _ *deleteStepCounts) bool {
			deleteFailUseUpdate(t, tm)
			return true
		}},
	} {
		t.Run(c.step, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				sink := &auditSink{}
				tm, ctx, _ := deleteManager(t, e, withAudit(sink))
				dir, err := tm.m.Create(ctx, credential.Spec{Name: "dir", Kind: createKindDir})
				if err != nil {
					t.Fatalf("Create: %v", err)
				}
				withdrawUse(t, tm, withdrawHolderA, "home", dir.ID, "")
				counts := &deleteStepCounts{}
				tm.changes.bumpFn = func(*gorm.DB, string, []credential.Holder) error {
					counts.mu.Lock()
					defer counts.mu.Unlock()
					if counts.failBumps > 0 {
						counts.failBumps--
						return errors.New("the holder rows are locked")
					}
					counts.bumps++
					return nil
				}
				tm.changes.stageFn = func(*gorm.DB, event.Event) error {
					counts.mu.Lock()
					defer counts.mu.Unlock()
					counts.stages++
					return nil
				}
				wantErr := c.stop(t, tm, counts)

				var first error
				crashed := deleteSurvive(func() { first = tm.m.deleter.deleteCredential(ctx, "acme", dir.ID, c.first) })
				if wantErr && first == nil {
					t.Fatalf("the first call answered nil, want the injected failure")
				}
				if !wantErr && !crashed {
					t.Fatalf("the first call did not stop at the step: %v", first)
				}
				if _, found := createRow(t, tm, "acme", dir.ID); !found {
					t.Fatalf("the first call removed the row, want it stopped before that")
				}

				if err = tm.m.deleter.deleteCredential(ctx, "acme", dir.ID, deleteRequestedForce); err != nil {
					t.Fatalf("the second call: %v", err)
				}
				deleteGone(t, tm, dir.ID)
				uses := withdrawUses(t, tm)
				if len(uses) != 1 || !uses[0].CredentialDeleted {
					t.Errorf("the use rows are %+v, want the one marked deleted", uses)
				}
				if counts.bumps != 1 || counts.stages != 1 {
					t.Errorf("the holders were bumped %d times and %d events staged, want once each", counts.bumps, counts.stages)
				}
				if reclaims := deleteReclaims(t, tm); len(reclaims) != 1 {
					t.Errorf("the reclaim rows are %+v, want one", reclaims)
				}
				tm.changes.runPending()
				got := sink.forAction(auditRemoved)
				switch {
				case c.first != deleteHook && len(got) != 0:
					t.Errorf("the removed audit rows are %+v, want none for a deletion through Delete", got)
				case c.first == deleteHook && (len(got) != 1 || got[0].Detail[auditCredentialIDKey] != dir.ID):
					t.Errorf("the removed audit rows are %+v, want one for %s", got, dir.ID)
				}
			})
		})
	}
}

// TestDeleteModes checks what the modes change: only the requested modes
// answer ErrNotFound for a missing credential, a credential already being
// deleted is finished in every mode without ErrInUse, a bump, an event or a
// removed audit row, and Delete picks the mode from Force.
func TestDeleteModes(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &auditSink{}
		tm, ctx, _ := deleteManager(t, e, withAudit(sink))
		modes := []deleteMode{deleteRequested, deleteRequestedForce, deleteHook, deletePersonal}

		for _, mode := range modes {
			err := tm.m.deleter.deleteCredential(ctx, "acme", "no-such-credential", mode)
			if mode == deleteRequested || mode == deleteRequestedForce {
				createExpect(t, "deleting a missing credential in a requested mode", err, credential.ErrNotFound)
			} else {
				createExpect(t, "deleting a missing credential in a hook mode", err, nil)
			}
		}

		for _, mode := range modes {
			got := modifyUsed(t, tm, ctx, "deleting")
			queryExec(t, tm, got.ID, "deleting = ?", true)
			bumps, stages := tm.changes.bumpCalls.count(), tm.changes.stageCalls.count()
			if err := tm.m.deleter.deleteCredential(ctx, "acme", got.ID, mode); err != nil {
				t.Errorf("finishing a deletion in mode %d: %v", mode, err)
			}
			deleteGone(t, tm, got.ID)
			if tm.changes.bumpCalls.count() != bumps || tm.changes.stageCalls.count() != stages {
				t.Errorf("finishing a deletion in mode %d bumped or staged again", mode)
			}
			if err := tm.database.session(t).Where("tenant_id = ?", "acme").Delete(&useRow{}).Error; err != nil {
				t.Fatal(err)
			}
		}
		tm.changes.runPending()
		if got := sink.forAction(auditRemoved); len(got) != 0 {
			t.Errorf("the removed audit rows are %+v, want none for deletions already under way", got)
		}

		fake := newTestManager(t, e)
		fakeCtx := fake.enter(t, "acme")
		for _, force := range []bool{false, true} {
			if err := fake.m.Delete(fakeCtx, "c1", credential.DeleteOptions{Force: force}); err != nil {
				t.Fatalf("Delete through the deleter double: %v", err)
			}
		}
		want := []fakeDeleteCall{{"acme", "c1", deleteRequested}, {"acme", "c1", deleteRequestedForce}}
		if calls := fake.deleter.deleteCredentialCalls.all(); !slices.Equal(calls, want) {
			t.Errorf("the deleter was called %+v, want %+v", calls, want)
		}
	})
}

// TestDeleteRemovedAudit checks that the removed audit row comes with the
// transaction that marks the credential deleted: a hook or personal deletion
// writes one for the credential, a deletion through Delete writes none
// whatever Force says, and a hook or personal deletion that finishes what a
// forced Delete started writes none either.
func TestDeleteRemovedAudit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &auditSink{}
		tm, ctx, _ := deleteManager(t, e, withAudit(sink))
		removed := func() []string {
			tm.changes.runPending()
			var ids []string
			for _, row := range sink.forAction(auditRemoved) {
				ids = append(ids, row.Detail[auditCredentialIDKey])
			}
			return ids
		}

		unused := withdrawCreate(t, tm, ctx, createKindStatic, "unused")
		used := deleteUsed(t, tm, ctx, "used")
		for _, c := range []struct {
			id    string
			force bool
		}{{unused.ID, false}, {used.ID, true}} {
			if err := tm.m.Delete(ctx, c.id, credential.DeleteOptions{Force: c.force}); err != nil {
				t.Fatalf("Delete with force %t: %v", c.force, err)
			}
			deleteGone(t, tm, c.id)
		}
		if ids := removed(); len(ids) != 0 {
			t.Errorf("Delete wrote the removed audit rows of %v, want none", ids)
		}

		crash := false
		tm.revoker.revokeMarkedFn = func(context.Context, string, revokeSelector) error {
			if crash {
				crash = false
				panic(deleteCrash{})
			}
			return nil
		}
		for _, mode := range []deleteMode{deleteHook, deletePersonal} {
			started := deleteUsed(t, tm, ctx, fmt.Sprintf("started-%d", mode))
			crash = true
			if !deleteSurvive(func() { _ = tm.m.Delete(ctx, started.ID, credential.DeleteOptions{Force: true}) }) {
				t.Fatal("the forced Delete did not stop after its first step")
			}
			if err := tm.m.deleter.deleteCredential(ctx, "acme", started.ID, mode); err != nil {
				t.Fatalf("finishing the forced Delete in mode %d: %v", mode, err)
			}
			deleteGone(t, tm, started.ID)
		}
		if ids := removed(); len(ids) != 0 {
			t.Errorf("finishing a forced Delete wrote the removed audit rows of %v, want none", ids)
		}

		var want []string
		for _, mode := range []deleteMode{deleteHook, deletePersonal} {
			fresh := deleteUsed(t, tm, ctx, fmt.Sprintf("fresh-%d", mode))
			if err := tm.m.deleter.deleteCredential(ctx, "acme", fresh.ID, mode); err != nil {
				t.Fatalf("deleteCredential in mode %d: %v", mode, err)
			}
			want = append(want, fresh.ID)
		}
		if ids := removed(); !slices.Equal(ids, want) {
			t.Errorf("the removed audit rows are of %v, want one for each of %v", ids, want)
		}
	})
}

// deleteHolderG is a holder only tenant "globex" has.
var deleteHolderG = credential.Holder{Kind: "sandbox", ID: "sbx-g"}

// deleteTwins stores a credential of kind under the same ID in tenants "acme"
// and "globex", each with an authorization session that targets it. The one
// of globex is used by holder A under the alias acme uses, with an issued value
// for a kind that is not a directory, and by a holder of its own; it also has
// a revocation row that waits to expire and, for a directory, a reclaim row.
// The one of acme is used by holder A the same way when used is true.
func deleteTwins(t *testing.T, tm *testManager, id, kind string, used bool) {
	t.Helper()
	form, value := credential.FormValue, withdrawSecretValue
	if kind == createKindDir {
		form, value = credential.FormDirectory, ""
	}
	for _, tenantID := range []tenant.ID{"acme", "globex"} {
		row := tablesCredentialRow(t, tenantID, id, "", id)
		row.Kind, row.Form = kind, string(form)
		row.Disabled, row.AccountDisabled, row.MembershipSuspended, row.Deleting = false, false, false, false
		tablesMustCreate(t, tm.database, "the credential "+id+" of "+string(tenantID), &row)
		session := tablesAuthSessionRow(t, tenantID, "for-"+id, nil)
		session.TargetCredential = id
		tablesMustCreate(t, tm.database, "the authorization session for "+id+" of "+string(tenantID), &session)
	}
	if used {
		withdrawUseIn(t, tm, "acme", withdrawHolderA, id, id, value)
	}
	withdrawUseIn(t, tm, "globex", withdrawHolderA, id, id, value)
	withdrawUseIn(t, tm, "globex", deleteHolderG, id, id, "")
	revocation := tablesRevocationRow(t)
	revocation.TenantID, revocation.ID, revocation.CredentialID = "globex", "waiting-"+id, id
	revocation.HolderKind, revocation.HolderID, revocation.Alias = withdrawHolderA.Kind, withdrawHolderA.ID, id
	revocation.MustRevoke = false
	tablesMustCreate(t, tm.database, "the revocation row of "+id+" of globex", &revocation)
	if form == credential.FormDirectory {
		reclaim := reclaimRow{TenantID: "globex", CredentialID: id, RecordedAt: tablesNow}
		tablesMustCreate(t, tm.database, "the reclaim row of "+id+" of globex", &reclaim)
	}
}

// deleteTenantRows is every row a tenant has in the tables a deletion writes.
type deleteTenantRows struct {
	credentials []credentialRow
	uses        []useRow
	revocations []revocationRow
	sessions    []authSessionRow
	reclaims    []reclaimRow
}

// deleteRowsOf reads every row the tenant has in the tables a deletion writes.
func deleteRowsOf(t *testing.T, tm *testManager, tenantID string) deleteTenantRows {
	t.Helper()
	var rows deleteTenantRows
	for _, read := range []struct {
		dest  any
		order string
	}{
		{&rows.credentials, "id"},
		{&rows.uses, "holder_kind, holder_id, alias"},
		{&rows.revocations, "id"},
		{&rows.sessions, "id"},
		{&rows.reclaims, "credential_id"},
	} {
		if err := tm.database.session(t).Where("tenant_id = ?", tenantID).Order(read.order).Find(read.dest).Error; err != nil {
			t.Fatalf("reading the rows of %s: %v", tenantID, err)
		}
	}
	return rows
}

// deleteSame fails the case unless the rows of a table are what they were.
func deleteSame[T any](t *testing.T, table string, before, after []T) {
	t.Helper()
	if !reflect.DeepEqual(after, before) {
		t.Errorf("the %s rows of globex changed from\n%+v\nto\n%+v", table, before, after)
	}
}

// TestDeleteIsolatesTenants checks that deleting a credential of tenant "acme"
// in each mode, from a context of tenant "globex" and from one without a
// tenant, leaves the credential with the same ID in globex, its uses, its
// revocation rows, the authorization sessions that target it and its reclaim
// row as they were, and that the bumps, the events, the revocations and the
// directory calls name only acme and its holders.
func TestDeleteIsolatesTenants(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _, _ := deleteManager(t, e)
		globex := tm.enter(t, "globex")
		type deletion struct {
			mode deleteMode
			ctx  context.Context
			id   string
			// moved is how many revocation rows of acme revokeMarked sees.
			moved int
		}
		var deletions []deletion
		staged := 0
		for _, mode := range []deleteMode{deleteRequested, deleteRequestedForce, deleteHook, deletePersonal} {
			for i, ctx := range []context.Context{globex, context.Background()} {
				for _, kind := range []string{withdrawKindPerHolder, createKindDir} {
					id := fmt.Sprintf("twin-%d-%d-%s", mode, i, kind)
					used := mode != deleteRequested
					deleteTwins(t, tm, id, kind, used)
					d := deletion{mode: mode, ctx: ctx, id: id}
					if used {
						staged++
						if kind != createKindDir {
							d.moved = 1
						}
					}
					deletions = append(deletions, d)
				}
			}
		}
		before := deleteRowsOf(t, tm, "globex")
		moved := map[string]int{}
		tm.revoker.revokeMarkedFn = func(_ context.Context, _ string, sel revokeSelector) error {
			moved[sel.credentialID] = len(deleteRevocationsOf(t, tm, sel.credentialID))
			return nil
		}

		for _, d := range deletions {
			if err := tm.m.deleter.deleteCredential(d.ctx, "acme", d.id, d.mode); err != nil {
				t.Fatalf("deleting %s in mode %d: %v", d.id, d.mode, err)
			}
			deleteGone(t, tm, d.id)
			if moved[d.id] != d.moved {
				t.Errorf("revokeMarked saw %d revocation rows of %s in acme, want %d", moved[d.id], d.id, d.moved)
			}
		}

		after := deleteRowsOf(t, tm, "globex")
		deleteSame(t, "credential", before.credentials, after.credentials)
		deleteSame(t, "use", before.uses, after.uses)
		deleteSame(t, "revocation", before.revocations, after.revocations)
		deleteSame(t, "authorization session", before.sessions, after.sessions)
		deleteSame(t, "reclaim", before.reclaims, after.reclaims)
		for _, call := range tm.changes.bumpCalls.all() {
			if call.Tenant != "acme" || slices.ContainsFunc(call.Holders, func(h credential.Holder) bool { return h != withdrawHolderA }) {
				t.Errorf("bump was called %+v, want tenant acme and only its holder", call)
			}
		}
		events := tm.changes.stageCalls.all()
		if len(events) != staged {
			t.Errorf("%d events were staged, want %d", len(events), staged)
		}
		for _, evt := range events {
			payload, _ := evt.Payload.(credential.CredentialWithdrawn)
			if evt.TenantID != "acme" || !slices.Equal(payload.Holders, []credential.Holder{withdrawHolderA}) {
				t.Errorf("the staged event is %+v, want tenant acme and only its holder", evt)
			}
		}
		for _, call := range tm.revoker.revokeMarkedCalls.all() {
			if call.Tenant != "acme" {
				t.Errorf("revokeMarked was called %+v, want tenant acme", call)
			}
		}
		for _, call := range append(tm.dirs.clearCalls.all(), tm.dirs.removeCalls.all()...) {
			if call.Tenant != "acme" {
				t.Errorf("the directory store was called %+v, want tenant acme", call)
			}
		}
	})
}

// TestDeleteTenantFromArgument checks that deleteCredential works on the
// tenant it is given, whatever tenant ctx carries or none.
func TestDeleteTenantFromArgument(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := deleteManager(t, e)
		globex := tm.enter(t, "globex")
		bare := deleteUsed(t, tm, ctx, "from-a-bare-context")
		crossed := deleteUsed(t, tm, ctx, "from-another-tenant")

		for _, c := range []struct {
			what string
			ctx  context.Context
			id   string
		}{
			{"a context without a tenant", context.Background(), bare.ID},
			{"a context of another tenant", globex, crossed.ID},
		} {
			if err := tm.m.deleter.deleteCredential(c.ctx, "acme", c.id, deleteHook); err != nil {
				t.Fatalf("deleteCredential from %s: %v", c.what, err)
			}
			deleteGone(t, tm, c.id)
		}
		for _, use := range withdrawUses(t, tm) {
			if !use.CredentialDeleted || use.Value != "" {
				t.Errorf("the use row %s/%s is %+v, want it marked deleted with no value", use.HolderID, use.Alias, use)
			}
		}
		if rows := withdrawRevocations(t, tm); len(rows) != 0 {
			t.Errorf("the revocation rows %+v are left", rows)
		}
		for _, call := range tm.changes.bumpCalls.all() {
			if call.Tenant != "acme" {
				t.Errorf("bump was called for tenant %q, want acme", call.Tenant)
			}
		}
	})
}

// TestDeleteNotFound checks that a missing credential, another tenant's
// credential and a context without a tenant answer ErrNotFound, and that the
// last never reaches the deleter.
func TestDeleteNotFound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := deleteManager(t, e)
		globex := tm.enter(t, "globex")
		got := withdrawCreate(t, tm, ctx, createKindStatic, "mine")

		for _, c := range []struct {
			what string
			ctx  context.Context
			id   string
		}{
			{"a credential nobody has", ctx, "no-such-credential"},
			{"another tenant's credential", globex, got.ID},
			{"a context without a tenant", context.Background(), got.ID},
		} {
			err := tm.m.Delete(c.ctx, c.id, credential.DeleteOptions{Force: true})
			createExpect(t, "Delete of "+c.what, err, credential.ErrNotFound)
		}
		if _, found := createRow(t, tm, "acme", got.ID); !found {
			t.Errorf("a refused Delete removed the credential")
		}

		fake := newTestManager(t, e)
		err := fake.m.Delete(context.Background(), "c1", credential.DeleteOptions{})
		createExpect(t, "Delete without a tenant through the deleter double", err, credential.ErrNotFound)
		if n := fake.deleter.deleteCredentialCalls.count(); n != 0 {
			t.Errorf("the deleter was called %d times, want never", n)
		}
	})
}

// TestCredentialsSurface checks that every method of credential.Credentials
// is implemented: on a context without a tenant each answers ErrNotFound, not
// the placeholder's internal error.
func TestCredentialsSurface(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _, _ := deleteManager(t, e)
		var c credential.Credentials = tm.m
		ctx := context.Background()
		calls := map[string]func() error{
			"Create": func() error { _, err := c.Create(ctx, createStaticSpec("x")); return err },
			"Replace": func() error {
				_, err := c.Replace(ctx, "c1", replaceStaticFields())
				return err
			},
			"Update":  func() error { _, err := c.Update(ctx, "c1", credential.Patch{}); return err },
			"Disable": func() error { return c.Disable(ctx, "c1") },
			"Enable":  func() error { return c.Enable(ctx, "c1") },
			"Get":     func() error { _, err := c.Get(ctx, "c1"); return err },
			"List":    func() error { _, err := c.List(ctx, credential.ListQuery{}); return err },
			"Holders": func() error { _, err := c.Holders(ctx, "c1"); return err },
			"Delete":  func() error { return c.Delete(ctx, "c1", credential.DeleteOptions{}) },
			"Kinds":   func() error { _, err := c.Kinds(ctx); return err },
		}
		if len(calls) != reflect.TypeFor[credential.Credentials]().NumMethod() {
			t.Fatalf("the case calls %d methods, want every method of credential.Credentials", len(calls))
		}
		for name, call := range calls {
			err := call()
			if errors.Is(err, errNotImplemented) || !errors.Is(err, credential.ErrNotFound) {
				t.Errorf("%s answered %v, want an error wrapping credential.ErrNotFound", name, err)
			}
		}
	})
}
