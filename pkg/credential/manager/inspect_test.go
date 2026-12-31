package manager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
)

// inspectSeed inserts a valid directory credential of kind in dirTenant with
// no snapshot and no digest; change, when given, adjusts the row first.
func inspectSeed(t *testing.T, f *dirFixture, id, kind string, change func(*credentialRow)) {
	t.Helper()
	row := credentialRow{
		TenantID:  dirTenant,
		ID:        id,
		Name:      id,
		Kind:      kind,
		Form:      string(credential.FormDirectory),
		State:     string(credential.StateValid),
		Version:   1,
		CreatedAt: tablesNow,
		UpdatedAt: tablesNow,
	}
	if change != nil {
		change(&row)
	}
	tablesMustCreate(t, f.tm.database, "a directory credential", &row)
}

// inspectEncoded returns the encoded snapshot of files.
func inspectEncoded(t *testing.T, files []snapshotFile) string {
	t.Helper()
	text, err := encodeSnapshot(files)
	return tablesMustEncode(t, text, err)
}

// inspectSeedUse inserts a use of the credential id by the holder.
func inspectSeedUse(t *testing.T, f *dirFixture, holderKind, holderID, alias, id string) {
	t.Helper()
	tablesMustCreate(t, f.tm.database, "a use", &useRow{
		TenantID: dirTenant, HolderKind: holderKind, HolderID: holderID, Alias: alias, CredentialID: id,
	})
}

// inspectRowOf reads the credential row id of dirTenant.
func inspectRowOf(t *testing.T, f *dirFixture, id string) credentialRow {
	t.Helper()
	var rows []credentialRow
	if err := f.tm.database.session(t).Where("tenant_id = ? AND id = ?", dirTenant, id).Find(&rows).Error; err != nil {
		t.Fatalf("reading credential %s: %v", id, err)
	}
	if len(rows) != 1 {
		t.Fatalf("credential %s has %d rows, want 1", id, len(rows))
	}
	return rows[0]
}

// inspectFilesOf decodes the snapshot of row.
func inspectFilesOf(t *testing.T, row credentialRow) []snapshotFile {
	t.Helper()
	files, err := decodeSnapshot(row.ID, row.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// inspectRun inspects the credential id of dirTenant and fails the test on an
// error.
func inspectRun(t *testing.T, f *dirFixture, id string) {
	t.Helper()
	if err := f.store.inspectCredential(t.Context(), dirTenant, id); err != nil {
		t.Fatalf("inspectCredential(%s): %v", id, err)
	}
}

// inspectLogin makes the fixture's kind report st.
func inspectLogin(f *dirFixture, st credential.DirState) {
	f.kind.inspectFn = func(credential.Dir) (credential.DirState, error) { return st, nil }
}

// inspectWarnings returns the Warn records that contain every one of parts.
func inspectWarnings(f *dirFixture, parts ...string) []string {
	return slices.DeleteFunc(f.logs.atLevel("WARN"), func(line string) bool {
		for _, p := range parts {
			if !strings.Contains(line, p) {
				return true
			}
		}
		return false
	})
}

// inspectRequireUnchanged fails the case unless the row still has the state,
// reason, digest, snapshot and version of want.
func inspectRequireUnchanged(t *testing.T, got, want credentialRow) {
	t.Helper()
	if got.State != want.State || got.InvalidReason != want.InvalidReason || got.ContentDigest != want.ContentDigest ||
		got.Snapshot != want.Snapshot || got.Version != want.Version {
		t.Errorf("the row changed to state %q, reason %q, digest %q, version %d; want %q, %q, %q, %d and the same snapshot",
			got.State, got.InvalidReason, got.ContentDigest, got.Version,
			want.State, want.InvalidReason, want.ContentDigest, want.Version)
	}
}

// inspectInvalidatedEvent returns the invalidation event the credential id of
// dirTenant stages for reason.
func inspectInvalidatedEvent(id, reason string) event.Event {
	return event.Event{
		Type:     credential.EventCredentialInvalidated,
		TenantID: dirTenant,
		Payload:  credential.CredentialInvalidated{CredentialID: id, Reason: reason},
	}
}

// TestInspectGenericKindStates checks that a credential of a generic kind is
// valid while its directory holds a file and empty when it holds none, with a
// snapshot of what it holds.
func TestInspectGenericKindStates(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "c1", dirGenericKindName, func(r *credentialRow) { r.State = string(credential.StateEmpty) })
		path := f.mustCreate(t, "c1")

		inspectRun(t, f, "c1")
		row := inspectRowOf(t, f, "c1")
		if row.State != string(credential.StateEmpty) || row.ContentDigest == "" || row.Version != 2 {
			t.Errorf("an empty directory gives state %q, digest %q, version %d; want empty, a digest and 2",
				row.State, row.ContentDigest, row.Version)
		}

		dirWriteHostFile(t, filepath.Join(path, "config"), "x")
		inspectRun(t, f, "c1")
		row = inspectRowOf(t, f, "c1")
		want := []snapshotFile{{Path: "config", Mode: 0o600, Content: []byte("x")}}
		if row.State != string(credential.StateValid) || !reflect.DeepEqual(inspectFilesOf(t, row), want) {
			t.Errorf("a directory with a file gives state %q and snapshot %+v; want valid and %+v",
				row.State, inspectFilesOf(t, row), want)
		}

		if err := os.Remove(filepath.Join(path, "config")); err != nil {
			t.Fatal(err)
		}
		inspectRun(t, f, "c1")
		row = inspectRowOf(t, f, "c1")
		if row.State != string(credential.StateEmpty) || len(inspectFilesOf(t, row)) != 0 {
			t.Errorf("an emptied directory gives state %q and snapshot %+v; want empty and no file",
				row.State, inspectFilesOf(t, row))
		}
		if n := f.kind.inspectCalls.count(); n != 0 {
			t.Errorf("a DirKind's Inspect was called %d times for a generic kind", n)
		}
	})
}

// TestInspectUsableUpdatesRow checks that a usable login makes the credential
// valid with the kind's account and deadline and a snapshot of the files that
// belong to it.
func TestInspectUsableUpdatesRow(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.kind.files = []string{"auth.json", "state"}
		inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) {
			r.State = string(credential.StateInvalid)
			r.InvalidReason = inspectReasonRejected
			r.ExpiresAt = new(int64(1))
		})
		path := f.mustCreate(t, "c1")
		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "token")
		dirWriteHostFile(t, filepath.Join(path, "cache", "tmp"), "not the credential's")
		deadline := time.UnixMilli(tablesNow + 3_600_000).UTC()
		inspectLogin(f, credential.DirState{Login: credential.LoginUsable, Account: "alice", Deadline: &deadline})

		inspectRun(t, f, "c1")
		row := inspectRowOf(t, f, "c1")
		want := []snapshotFile{{Path: "auth.json", Mode: 0o600, Content: []byte("token")}}
		if row.State != string(credential.StateValid) || row.InvalidReason != "" || row.Account != "alice" {
			t.Errorf("state %q, reason %q, account %q; want valid, no reason and alice", row.State, row.InvalidReason, row.Account)
		}
		if row.ExpiresAt == nil || *row.ExpiresAt != deadline.UnixMilli() {
			t.Errorf("expires_at = %v, want %d", row.ExpiresAt, deadline.UnixMilli())
		}
		if got := inspectFilesOf(t, row); !reflect.DeepEqual(got, want) {
			t.Errorf("snapshot = %+v, want %+v", got, want)
		}
		if row.ContentDigest != snapshotDigest(want) || row.Version != 2 || row.ContentChangedAt == nil {
			t.Errorf("digest %q, version %d, content_changed_at %v; want the snapshot's digest, 2 and an instant",
				row.ContentDigest, row.Version, row.ContentChangedAt)
		}

		inspectLogin(f, credential.DirState{Login: credential.LoginUsable, Account: "alice"})
		dirWriteHostFile(t, filepath.Join(path, "state"), "s")
		inspectRun(t, f, "c1")
		row = inspectRowOf(t, f, "c1")
		if row.ExpiresAt != nil || row.Version != 3 || len(inspectFilesOf(t, row)) != 2 {
			t.Errorf("without a deadline: expires_at %v, version %d, %d files; want none, 3 and 2",
				row.ExpiresAt, row.Version, len(inspectFilesOf(t, row)))
		}
		if n := f.kind.inspectCalls.count(); n != 2 {
			t.Errorf("Inspect was called %d times, want 2", n)
		}
	})
}

// TestInspectDeadInvalidates checks that a dead login makes the credential
// invalid as rejected whatever its state, clears its snapshot, stages the
// event, audits and logs it, and that a directory lost afterwards comes back
// empty.
func TestInspectDeadInvalidates(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		for _, from := range []credential.State{credential.StateValid, credential.StateEmpty} {
			t.Run(string(from), func(t *testing.T) {
				sink := &auditSink{}
				f := newDirFixture(t, e, withAudit(sink))
				inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) {
					r.State = string(from)
					r.Snapshot = inspectEncoded(t, dirSnapshot)
				})
				path := f.mustCreate(t, "c1")
				dirWriteHostFile(t, filepath.Join(path, "auth.json"), "revoked")
				inspectLogin(f, credential.DirState{Login: credential.LoginDead})

				inspectRun(t, f, "c1")
				row := inspectRowOf(t, f, "c1")
				if row.State != string(credential.StateInvalid) || row.InvalidReason != inspectReasonRejected || row.Snapshot != "" {
					t.Errorf("state %q, reason %q, snapshot %q; want invalid, rejected and none", row.State, row.InvalidReason, row.Snapshot)
				}
				want := []event.Event{inspectInvalidatedEvent("c1", inspectReasonRejected)}
				if got := f.tm.changes.stageCalls.all(); !reflect.DeepEqual(got, want) {
					t.Errorf("staged %+v, want %+v", got, want)
				}
				if got := sink.forAction(auditInvalidated); len(got) != 1 || got[0].Detail[auditCredentialIDKey] != "c1" {
					t.Errorf("audit rows %+v, want one for c1", got)
				}
				if got := inspectWarnings(f, "credential_id=c1", "tenant_id="+dirTenant, "reason=rejected"); len(got) != 1 {
					t.Errorf("Warn records %q, want one naming the credential, tenant and reason", got)
				}

				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
				inspectRun(t, f, "c1")
				dirRequireMode(t, path, 0o700)
				if names := dirEntriesOf(t, path); len(names) != 0 {
					t.Errorf("the directory of the invalid credential came back with %q, want nothing", names)
				}
				if row = inspectRowOf(t, f, "c1"); row.State != string(credential.StateInvalid) {
					t.Errorf("state %q after the rebuild, want invalid", row.State)
				}
			})
		}
	})
}

// TestInspectAbsentAfterValidIsLoggedOut checks that an absent login makes a
// valid credential invalid as logged out and clears its snapshot.
func TestInspectAbsentAfterValidIsLoggedOut(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) { r.Snapshot = inspectEncoded(t, dirSnapshot) })
		path := f.mustCreate(t, "c1")
		dirWriteHostFile(t, filepath.Join(path, "settings"), "no login")
		inspectLogin(f, credential.DirState{Login: credential.LoginAbsent})

		inspectRun(t, f, "c1")
		row := inspectRowOf(t, f, "c1")
		if row.State != string(credential.StateInvalid) || row.InvalidReason != inspectReasonLoggedOut || row.Snapshot != "" {
			t.Errorf("state %q, reason %q, snapshot %q; want invalid, logged-out and none", row.State, row.InvalidReason, row.Snapshot)
		}
		want := []event.Event{inspectInvalidatedEvent("c1", inspectReasonLoggedOut)}
		if got := f.tm.changes.stageCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("staged %+v, want %+v", got, want)
		}
	})
}

// TestInspectAbsentKeepsEmptyAndInvalid checks that an absent login leaves an
// empty or invalid credential's state alone and records only the digest.
func TestInspectAbsentKeepsEmptyAndInvalid(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		cases := []struct {
			state  credential.State
			reason string
		}{
			{credential.StateEmpty, ""},
			{credential.StateInvalid, inspectReasonRejected},
		}
		for _, c := range cases {
			t.Run(string(c.state), func(t *testing.T) {
				f := newDirFixture(t, e)
				inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) {
					r.State = string(c.state)
					r.InvalidReason = c.reason
				})
				path := f.mustCreate(t, "c1")
				dirWriteHostFile(t, filepath.Join(path, "settings"), "no login")
				inspectLogin(f, credential.DirState{Login: credential.LoginAbsent})

				inspectRun(t, f, "c1")
				row := inspectRowOf(t, f, "c1")
				if row.State != string(c.state) || row.InvalidReason != c.reason || row.Snapshot != "" {
					t.Errorf("state %q, reason %q, snapshot %q; want %q, %q and none", row.State, row.InvalidReason, row.Snapshot, c.state, c.reason)
				}
				if row.ContentDigest == "" || row.Version != 2 {
					t.Errorf("digest %q, version %d; want a digest and 2", row.ContentDigest, row.Version)
				}
				if n := f.tm.changes.stageCalls.count() + f.tm.changes.bumpCalls.count(); n != 0 {
					t.Errorf("%d events or bumps, want none", n)
				}
			})
		}
	})
}

// TestInspectSameDigestSkipsKind checks that content whose digest the row
// already holds is not handed to the kind again and changes nothing.
func TestInspectSameDigestSkipsKind(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "c1", dirKindName, nil)
		path := f.mustCreate(t, "c1")
		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "token")

		inspectRun(t, f, "c1")
		before := inspectRowOf(t, f, "c1")
		inspectRun(t, f, "c1")

		inspectRequireUnchanged(t, inspectRowOf(t, f, "c1"), before)
		if n := f.kind.inspectCalls.count(); n != 1 {
			t.Errorf("Inspect was called %d times, want 1", n)
		}
	})
}

// TestInspectConditionalUpdateOneWinner checks that of two inspections that
// read the same digest only one writes the row, bumps and stages.
func TestInspectConditionalUpdateOneWinner(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "c1", dirKindName, nil)
		inspectSeedUse(t, f, "sandbox", "s1", "tool", "c1")
		path := f.mustCreate(t, "c1")
		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "revoked")
		var arrived atomic.Int32
		both := make(chan struct{})
		f.kind.inspectFn = func(credential.Dir) (credential.DirState, error) {
			if arrived.Add(1) == 2 {
				close(both)
			}
			select {
			case <-both:
			case <-time.After(coretest.Scale(10 * time.Second)):
			}
			return credential.DirState{Login: credential.LoginDead}, nil
		}

		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			wg.Go(func() { errs[i] = f.store.inspectCredential(t.Context(), dirTenant, "c1") })
		}
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Errorf("inspection %d: %v", i, err)
			}
		}
		if n := f.kind.inspectCalls.count(); n != 2 {
			t.Fatalf("Inspect was called %d times, want both inspections to reach it", n)
		}
		if row := inspectRowOf(t, f, "c1"); row.Version != 2 || row.State != string(credential.StateInvalid) {
			t.Errorf("version %d, state %q; want 2 and invalid", row.Version, row.State)
		}
		if s, b := f.tm.changes.stageCalls.count(), f.tm.changes.bumpCalls.count(); s != 1 || b != 1 {
			t.Errorf("%d events staged and %d bumps, want one each", s, b)
		}
		if got := inspectWarnings(f, "credential_id=c1", "reason=rejected"); len(got) != 1 {
			t.Errorf("Warn records %q, want one", got)
		}
	})
}

// TestInspectSkipsDeletingCredential checks that a credential being deleted is
// neither inspected nor rebuilt.
func TestInspectSkipsDeletingCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		deleting := func(r *credentialRow) {
			r.Deleting = true
			r.Snapshot = inspectEncoded(t, dirSnapshot)
		}
		inspectSeed(t, f, "present", dirKindName, deleting)
		inspectSeed(t, f, "missing", dirKindName, deleting)
		path := f.mustCreate(t, "present")
		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "token")
		inspectLogin(f, credential.DirState{Login: credential.LoginDead})
		before := inspectRowOf(t, f, "present")

		inspectRun(t, f, "present")
		inspectRun(t, f, "missing")

		inspectRequireUnchanged(t, inspectRowOf(t, f, "present"), before)
		if n := f.kind.inspectCalls.count(); n != 0 {
			t.Errorf("Inspect was called %d times, want none", n)
		}
		if _, err := os.Lstat(f.path(dirTenant, "missing")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the directory of the credential being deleted: %v, want it not rebuilt", err)
		}
	})
}

// TestInspectMissingDirectoryRebuilds checks that a missing directory is
// rebuilt through ensure and leaves the row as it was.
func TestInspectMissingDirectoryRebuilds(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) {
			r.Snapshot = inspectEncoded(t, dirSnapshot)
			r.ContentDigest = "recorded"
		})
		if !f.store.rootMounted(t.Context()) {
			t.Fatalf("the root is not mounted")
		}
		rebuilt := f.recordRebuilt()
		before := inspectRowOf(t, f, "c1")

		inspectRun(t, f, "c1")

		if got := rebuilt.all(); !reflect.DeepEqual(got, []fakeDirCall{{Tenant: dirTenant, ID: "c1"}}) {
			t.Errorf("rebuilt %+v, want c1 once", got)
		}
		content, err := snapshotCollect(dirOpenForTest(t, f.path(dirTenant, "c1")), nil, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(content.files, dirSnapshot) {
			t.Errorf("the rebuilt directory holds %+v, want %+v", content.files, dirSnapshot)
		}
		inspectRequireUnchanged(t, inspectRowOf(t, f, "c1"), before)
		if n := f.kind.inspectCalls.count(); n != 0 {
			t.Errorf("Inspect was called %d times, want none", n)
		}
	})
}

// TestInspectDropsRebuildOfDeletedCredential checks that a directory rebuilt
// for a credential that is deleted while the rebuild runs is removed again, so
// that the snapshot of a deleted credential does not stay on disk.
func TestInspectDropsRebuildOfDeletedCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) { r.Snapshot = inspectEncoded(t, dirSnapshot) })
		ctx := t.Context()
		f.store.beforeRename = func(tenantID, id string) {
			err := f.tm.database.session(t).Model(&credentialRow{}).
				Where("tenant_id = ? AND id = ?", tenantID, id).Update("deleting", true).Error
			if err != nil {
				t.Errorf("marking %s as being deleted: %v", id, err)
			}
			if err = f.store.remove(ctx, tenantID, id); err != nil {
				t.Errorf("removing the directory of %s: %v", id, err)
			}
			err = f.tm.database.session(t).Where("tenant_id = ? AND id = ?", tenantID, id).Delete(&credentialRow{}).Error
			if err != nil {
				t.Errorf("deleting the row of %s: %v", id, err)
			}
		}

		err := f.store.inspectCredential(ctx, dirTenant, "c1")

		if !errors.Is(err, credential.ErrUnavailable) {
			t.Errorf("inspectCredential = %v, want ErrUnavailable", err)
		}
		if _, err := os.Lstat(f.path(dirTenant, "c1")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the directory of the deleted credential: %v, want it gone", err)
		}
		if temps := f.tempEntries(t, dirTenant); len(temps) != 0 {
			t.Errorf("rebuild directories %q are left", temps)
		}
	})
}

// TestInspectAccountChanged checks that a login under another account than
// the recorded one stages the account event and logs it.
func TestInspectAccountChanged(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) { r.Account = "alice" })
		path := f.mustCreate(t, "c1")
		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "token of bob")
		inspectLogin(f, credential.DirState{Login: credential.LoginUsable, Account: "bob"})

		inspectRun(t, f, "c1")

		want := []event.Event{{
			Type:     credential.EventAccountChanged,
			TenantID: dirTenant,
			Payload:  credential.AccountChanged{CredentialID: "c1"},
		}}
		if got := f.tm.changes.stageCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("staged %+v, want %+v", got, want)
		}
		if got := inspectWarnings(f, "account", "credential_id=c1"); len(got) != 1 {
			t.Errorf("Warn records %q, want one about the account", got)
		}
		if row := inspectRowOf(t, f, "c1"); row.Account != "bob" {
			t.Errorf("account %q, want bob", row.Account)
		}
	})
}

// TestInspectFirstLoginNoAccountEvent checks that the first account recorded
// stages no account event.
func TestInspectFirstLoginNoAccountEvent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) { r.State = string(credential.StateEmpty) })
		path := f.mustCreate(t, "c1")
		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "token")
		inspectLogin(f, credential.DirState{Login: credential.LoginUsable, Account: "alice"})

		inspectRun(t, f, "c1")

		if got := f.tm.changes.stageCalls.all(); len(got) != 0 {
			t.Errorf("staged %+v, want nothing", got)
		}
		if row := inspectRowOf(t, f, "c1"); row.Account != "alice" || row.State != string(credential.StateValid) {
			t.Errorf("account %q, state %q; want alice and valid", row.Account, row.State)
		}
	})
}

// TestInspectBumpsOnlyOnStateChange checks that a change of state raises the
// sequence of each holder using the credential once, and that a change of
// content alone raises none.
func TestInspectBumpsOnlyOnStateChange(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) { r.State = string(credential.StateEmpty) })
		inspectSeedUse(t, f, "sandbox", "s1", "tool", "c1")
		inspectSeedUse(t, f, "sandbox", "s1", "other", "c1")
		inspectSeedUse(t, f, "agent", "a1", "tool", "c1")
		inspectSeedUse(t, f, "sandbox", "s2", "tool", "c2")
		path := f.mustCreate(t, "c1")
		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "token")

		inspectRun(t, f, "c1")
		want := []fakeBumpCall{{Tenant: dirTenant, Holders: []credential.Holder{
			{Kind: "agent", ID: "a1"}, {Kind: "sandbox", ID: "s1"},
		}}}
		if got := f.tm.changes.bumpCalls.all(); !reflect.DeepEqual(got, want) {
			t.Errorf("bumps %+v, want %+v", got, want)
		}

		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "refreshed token")
		inspectRun(t, f, "c1")
		if n := f.tm.changes.bumpCalls.count(); n != 1 {
			t.Errorf("%d bumps after a change of content alone, want still 1", n)
		}
		if row := inspectRowOf(t, f, "c1"); row.Version != 3 {
			t.Errorf("version %d, want 3", row.Version)
		}
	})
}

// TestInspectAfterCommitActionsFollowTransaction checks that what the
// inspection's transaction registers to follow the commit runs once the row
// is committed, and is dropped with the row's change when the transaction
// rolls back.
func TestInspectAfterCommitActionsFollowTransaction(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		setup := func(t *testing.T) *dirFixture {
			f := newDirFixture(t, e)
			inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) { r.Snapshot = inspectEncoded(t, dirSnapshot) })
			path := f.mustCreate(t, "c1")
			dirWriteHostFile(t, filepath.Join(path, "auth.json"), "revoked")
			inspectLogin(f, credential.DirState{Login: credential.LoginDead})
			return f
		}
		t.Run("committed", func(t *testing.T) {
			f := setup(t)
			var ran bool
			var committedState string
			f.tm.changes.stageFn = func(tx *gorm.DB, _ event.Event) error {
				err := registerCommitAction(tx, func() {
					ran = true
					committedState = inspectRowOf(t, f, "c1").State
				})
				if ran {
					t.Errorf("the action ran inside the transaction")
				}
				return err
			}

			inspectRun(t, f, "c1")

			if !ran || committedState != string(credential.StateInvalid) {
				t.Errorf("the action ran %v and saw state %q; want it run after the commit, seeing invalid", ran, committedState)
			}
		})
		t.Run("rolled back", func(t *testing.T) {
			f := setup(t)
			before := inspectRowOf(t, f, "c1")
			var ran bool
			failure := errors.New("staging failed")
			f.tm.changes.stageFn = func(tx *gorm.DB, _ event.Event) error {
				if err := registerCommitAction(tx, func() { ran = true }); err != nil {
					return err
				}
				return failure
			}

			err := f.store.inspectCredential(t.Context(), dirTenant, "c1")

			if !errors.Is(err, failure) {
				t.Errorf("inspectCredential = %v, want the staging failure", err)
			}
			if ran {
				t.Errorf("the action of a rolled-back transaction ran")
			}
			inspectRequireUnchanged(t, inspectRowOf(t, f, "c1"), before)
		})
	})
}

// TestInspectOverLimitKeepsDigestOnly checks that content over snapshot-limit
// keeps no snapshot, still changes the digest when it changes, and is logged
// with its size.
func TestInspectOverLimitKeepsDigestOnly(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.tm.tunables.SnapshotLimit = 8
		inspectSeed(t, f, "c1", dirKindName, func(r *credentialRow) { r.Snapshot = inspectEncoded(t, dirSnapshot) })
		path := f.mustCreate(t, "c1")
		big := filepath.Join(path, "big")
		dirWriteHostFile(t, big, "0123456789abcdef")

		inspectRun(t, f, "c1")
		first := inspectRowOf(t, f, "c1")
		if first.Snapshot != "" || first.ContentDigest == "" || first.State != string(credential.StateValid) {
			t.Errorf("snapshot %q, digest %q, state %q; want no snapshot, a digest and valid", first.Snapshot, first.ContentDigest, first.State)
		}
		if got := inspectWarnings(f, "credential_id=c1", "bytes=16"); len(got) != 1 {
			t.Errorf("Warn records %q, want one with the size", got)
		}

		later := time.Unix(1_800_000_000, 0)
		if err := os.Chtimes(big, later, later); err != nil {
			t.Fatal(err)
		}
		inspectRun(t, f, "c1")
		second := inspectRowOf(t, f, "c1")
		if second.ContentDigest == first.ContentDigest || second.Snapshot != "" {
			t.Errorf("after the file changed: digest %q (was %q), snapshot %q; want a new digest and no snapshot",
				second.ContentDigest, first.ContentDigest, second.Snapshot)
		}
	})
}

// TestInspectHonoursRenewTimeout checks that an inspection that outlasts
// renew-timeout writes nothing and answers the deadline.
func TestInspectHonoursRenewTimeout(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		timeout := coretest.Scale(500 * time.Millisecond)
		f.tm.tunables.RenewTimeout = timeout
		inspectSeed(t, f, "c1", dirKindName, nil)
		path := f.mustCreate(t, "c1")
		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "token")
		f.kind.inspectFn = func(credential.Dir) (credential.DirState, error) {
			time.Sleep(timeout + 200*time.Millisecond)
			return credential.DirState{Login: credential.LoginUsable}, nil
		}
		before := inspectRowOf(t, f, "c1")

		err := f.store.inspectCredential(t.Context(), dirTenant, "c1")

		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("inspectCredential = %v, want the deadline", err)
		}
		if n := f.kind.inspectCalls.count(); n != 1 {
			t.Errorf("Inspect was called %d times, want 1", n)
		}
		inspectRequireUnchanged(t, inspectRowOf(t, f, "c1"), before)
	})
}

// TestInspectSkipsUnknownKind checks that a credential whose kind is not
// registered is neither inspected nor rebuilt, and is logged at Debug.
func TestInspectSkipsUnknownKind(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		inspectSeed(t, f, "present", "undeclared-kind", nil)
		inspectSeed(t, f, "missing", "undeclared-kind", func(r *credentialRow) { r.Snapshot = inspectEncoded(t, dirSnapshot) })
		path := f.mustCreate(t, "present")
		dirWriteHostFile(t, filepath.Join(path, "auth.json"), "token")
		before := inspectRowOf(t, f, "present")

		inspectRun(t, f, "present")
		inspectRun(t, f, "missing")

		inspectRequireUnchanged(t, inspectRowOf(t, f, "present"), before)
		if _, err := os.Lstat(f.path(dirTenant, "missing")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the directory of the unknown kind's credential: %v, want it not rebuilt", err)
		}
		debug := slices.DeleteFunc(f.logs.atLevel("DEBUG"), func(line string) bool {
			return !strings.Contains(line, "kind=undeclared-kind")
		})
		if len(debug) != 2 {
			t.Errorf("Debug records %q, want one per credential", debug)
		}
	})
}
