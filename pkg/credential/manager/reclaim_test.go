package manager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/tenant"
)

// The tenants of the reclaim cases. The roster accepts only slugs of at least
// three characters, so dirTenant is not one of them.
const (
	reclaimTenantA    = "tenant-a"
	reclaimTenantB    = "tenant-b"
	reclaimTenantC    = "tenant-c"
	reclaimTenantGone = "tenant-gone"
	reclaimTenantOff  = "tenant-off"
)

// reclaimAdd registers the tenant, creates the credential directory of id with
// a file in it and records the reclaim row, as the deletion of a directory
// credential leaves them. It returns the directory's path.
func reclaimAdd(t *testing.T, f *dirFixture, tenantID, id string) string {
	t.Helper()
	f.tm.enter(t, tenantID)
	if err := f.store.create(t.Context(), tenantID, id); err != nil {
		t.Fatalf("create(%s/%s): %v", tenantID, id, err)
	}
	path := f.path(tenantID, id)
	dirWriteHostFile(t, filepath.Join(path, "auth.json"), "secret")
	reclaimRecord(t, f, tenantID, id)
	return path
}

// reclaimRecord inserts the reclaim row of a credential.
func reclaimRecord(t *testing.T, f *dirFixture, tenantID, id string) {
	t.Helper()
	row := reclaimRow{TenantID: tenant.ID(tenantID), CredentialID: id, RecordedAt: tablesNow}
	tablesMustCreate(t, f.tm.database, "a reclaim row", &row)
}

// reclaimUse inserts a use of the credential in the tenant.
func reclaimUse(t *testing.T, f *dirFixture, tenantID, credentialID, holderID string) {
	t.Helper()
	row := useRow{
		TenantID: tenant.ID(tenantID), HolderKind: "sandbox", HolderID: holderID, Alias: "git",
		CredentialID: credentialID, Version: 1, RenewBefore: 0.25,
	}
	tablesMustCreate(t, f.tm.database, "a use", &row)
}

// reclaimPending returns the "tenant/credential" of every reclaim row.
func reclaimPending(t *testing.T, f *dirFixture) []string {
	t.Helper()
	var rows []reclaimRow
	err := f.tm.database.session(t).Order("tenant_id").Order("credential_id").Find(&rows).Error
	if err != nil {
		t.Fatalf("reading the reclaim rows: %v", err)
	}
	pending := make([]string, 0, len(rows))
	for _, r := range rows {
		pending = append(pending, string(r.TenantID)+"/"+r.CredentialID)
	}
	return pending
}

// reclaimRun runs one round and fails the case when it answers an error.
func reclaimRun(t *testing.T, f *dirFixture) {
	t.Helper()
	if err := f.tm.m.reclaimRound(t.Context()); err != nil {
		t.Fatalf("reclaimRound: %v", err)
	}
}

// reclaimRequireEmptyDir fails the case unless path is an empty directory with
// permissions 0700.
func reclaimRequireEmptyDir(t *testing.T, path string) {
	t.Helper()
	dirRequireMode(t, path, 0o700)
	if names := dirEntriesOf(t, path); len(names) != 0 {
		t.Errorf("%s holds %q, want nothing", path, names)
	}
}

// TestReclaimClearsAgainEveryRound checks that each round empties the
// directory again, so what a tool wrote after the deletion is deleted too, and
// that the directory itself stays while a use points at the credential.
func TestReclaimClearsAgainEveryRound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		path := reclaimAdd(t, f, reclaimTenantA, "c1")
		reclaimUse(t, f, reclaimTenantA, "c1", "sbx-1")

		for round := 1; round <= 3; round++ {
			reclaimRun(t, f)

			reclaimRequireEmptyDir(t, path)
			dirWriteHostFile(t, filepath.Join(path, "again", "token"), "written after the round")
			dirWriteHostFile(t, filepath.Join(path, "auth.json"), "written after the round")
		}
		if got := reclaimPending(t, f); !slices.Equal(got, []string{reclaimTenantA + "/c1"}) {
			t.Errorf("the reclaim rows are %q, want the row to stay", got)
		}
	})
}

// TestReclaimKeepsWhileUseRowPoints checks that the directory and its row stay
// while a use row of the tenant names the credential, and go once the use row
// does.
func TestReclaimKeepsWhileUseRowPoints(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		path := reclaimAdd(t, f, reclaimTenantA, "c1")
		reclaimUse(t, f, reclaimTenantA, "c1", "sbx-1")
		reclaimUse(t, f, reclaimTenantA, "c1", "sbx-2")

		reclaimRun(t, f)

		reclaimRequireEmptyDir(t, path)
		if got := reclaimPending(t, f); !slices.Equal(got, []string{reclaimTenantA + "/c1"}) {
			t.Errorf("with uses pointing, the reclaim rows are %q, want the row to stay", got)
		}

		if err := f.tm.database.session(t).Where("holder_id = ?", "sbx-1").Delete(&useRow{}).Error; err != nil {
			t.Fatal(err)
		}
		reclaimRun(t, f)
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("with one use left the directory answers %v, want it kept", err)
		}

		if err := f.tm.database.session(t).Where("holder_id = ?", "sbx-2").Delete(&useRow{}).Error; err != nil {
			t.Fatal(err)
		}
		reclaimRun(t, f)

		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("with no use left the directory answers %v, want it removed", err)
		}
		if got := reclaimPending(t, f); len(got) != 0 {
			t.Errorf("the reclaim rows are %q, want none", got)
		}
	})
}

// TestReclaimDeletesDirectoryWhenUnreferenced checks that an unreferenced
// directory is removed with its content and its row, that the tenant's
// directory stays, and that a use of the same credential ID in another tenant
// does not count.
func TestReclaimDeletesDirectoryWhenUnreferenced(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		path := reclaimAdd(t, f, reclaimTenantA, "c1")
		dirWriteHostFile(t, filepath.Join(path, "sub", "state"), "state")
		reclaimAdd(t, f, reclaimTenantB, "c1")
		f.tm.enter(t, reclaimTenantC)
		reclaimUse(t, f, reclaimTenantC, "c1", "sbx-1")

		reclaimRun(t, f)

		for _, tenantID := range []string{reclaimTenantA, reclaimTenantB} {
			if names := dirEntriesOf(t, filepath.Join(f.root, tenantID)); len(names) != 0 {
				t.Errorf("the directory of tenant %s holds %q, want it empty", tenantID, names)
			}
		}
		if got := reclaimPending(t, f); len(got) != 0 {
			t.Errorf("the reclaim rows are %q, want none", got)
		}
		if names := dirEntriesOf(t, f.root); !slices.Equal(names, []string{rootMarkerFile, reclaimTenantA, reclaimTenantB}) {
			t.Errorf("the root holds %q, want the marker and the tenant directories", names)
		}
	})
}

// TestReclaimRemovesRowWhenDirectoryIsAlreadyGone checks that a directory that
// is not there does not keep its row.
func TestReclaimRemovesRowWhenDirectoryIsAlreadyGone(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		f.tm.enter(t, reclaimTenantA)
		if !f.store.rootMounted(t.Context()) {
			t.Fatal("the root is not mounted")
		}
		reclaimRecord(t, f, reclaimTenantA, "c1")

		reclaimRun(t, f)

		if got := reclaimPending(t, f); len(got) != 0 {
			t.Errorf("the reclaim rows are %q, want none", got)
		}
	})
}

// TestReclaimSkipsDeletedTenant checks that the rows and directories of a
// deleted tenant are left exactly as they are, and that the other tenants'
// rows are still worked off.
func TestReclaimSkipsDeletedTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		gone := reclaimAdd(t, f, reclaimTenantGone, "c1")
		live := reclaimAdd(t, f, reclaimTenantA, "c1")
		if err := f.tm.m.catalog.Delete(t.Context(), reclaimTenantGone); err != nil {
			t.Fatalf("deleting the tenant: %v", err)
		}

		reclaimRun(t, f)
		reclaimRun(t, f)

		if data, err := os.ReadFile(filepath.Join(gone, "auth.json")); err != nil || string(data) != "secret" {
			t.Errorf("the deleted tenant's directory holds %q, %v; want it untouched", data, err)
		}
		if got := reclaimPending(t, f); !slices.Equal(got, []string{reclaimTenantGone + "/c1"}) {
			t.Errorf("the reclaim rows are %q, want only the deleted tenant's", got)
		}
		if _, err := os.Lstat(live); !os.IsNotExist(err) {
			t.Errorf("the live tenant's directory answers %v, want it removed", err)
		}
	})
}

// TestReclaimProceedsForDisabledTenant checks that a disabled tenant's rows
// are worked off like any other.
func TestReclaimProceedsForDisabledTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		kept := reclaimAdd(t, f, reclaimTenantOff, "c1")
		reclaimUse(t, f, reclaimTenantOff, "c1", "sbx-1")
		removed := reclaimAdd(t, f, reclaimTenantOff, "c2")
		if err := f.tm.m.catalog.SetStatus(t.Context(), reclaimTenantOff, tenant.StatusDisabled); err != nil {
			t.Fatalf("disabling the tenant: %v", err)
		}

		reclaimRun(t, f)

		reclaimRequireEmptyDir(t, kept)
		if _, err := os.Lstat(removed); !os.IsNotExist(err) {
			t.Errorf("the disabled tenant's unreferenced directory answers %v, want it removed", err)
		}
		if got := reclaimPending(t, f); !slices.Equal(got, []string{reclaimTenantOff + "/c1"}) {
			t.Errorf("the reclaim rows are %q, want only the referenced one", got)
		}
	})
}

// TestReclaimFailureDoesNotStopOthers checks that a row whose clear or remove
// fails stays for the next round, is logged by a classified cause, and does not
// keep the later rows from being worked off.
func TestReclaimFailureDoesNotStopOthers(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		clearFails := reclaimAdd(t, f, reclaimTenantA, "a-clear")
		removeFails := reclaimAdd(t, f, reclaimTenantA, "b-remove")
		worked := reclaimAdd(t, f, reclaimTenantA, "c-ok")
		errText := "failure text with /host/path and token-value"
		f.tm.m.dirs = &fakeDirStore{
			clearFn: func(ctx context.Context, tenantID, id string) error {
				if id == "a-clear" {
					return errors.New(errText)
				}
				return f.store.clear(ctx, tenantID, id)
			},
			removeFn: func(ctx context.Context, tenantID, id string) error {
				if id == "b-remove" {
					return errors.New(errText)
				}
				return f.store.remove(ctx, tenantID, id)
			},
		}

		reclaimRun(t, f)

		if got := reclaimPending(t, f); !slices.Equal(got, []string{reclaimTenantA + "/a-clear", reclaimTenantA + "/b-remove"}) {
			t.Errorf("the reclaim rows are %q, want the two that failed", got)
		}
		if data, err := os.ReadFile(filepath.Join(clearFails, "auth.json")); err != nil || string(data) != "secret" {
			t.Errorf("the directory whose clear failed holds %q, %v; want it untouched", data, err)
		}
		reclaimRequireEmptyDir(t, removeFails)
		if _, err := os.Lstat(worked); !os.IsNotExist(err) {
			t.Errorf("the row after the failures was not worked off: its directory answers %v", err)
		}
		warns := f.logs.atLevel("WARN")
		if len(warns) != 2 {
			t.Fatalf("the round logged %d warnings %q, want 2", len(warns), warns)
		}
		for i, want := range []struct{ id, cause string }{{"a-clear", reclaimCauseClear}, {"b-remove", reclaimCauseRemove}} {
			if !strings.Contains(warns[i], "credential_id="+want.id) || !strings.Contains(warns[i], "cause="+want.cause) {
				t.Errorf("warning %d is %q, want credential_id=%s and cause=%s", i, warns[i], want.id, want.cause)
			}
		}
		if text := f.logs.text(); strings.Contains(text, errText) || strings.Contains(text, "token-value") {
			t.Errorf("the log carries the failure's text: %s", text)
		}
	})
}

// TestReclaimIsIdempotent checks that rounds after the work is done change
// nothing and answer no error, whether the rows are kept or gone.
func TestReclaimIsIdempotent(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		f := newDirFixture(t, e)
		kept := reclaimAdd(t, f, reclaimTenantA, "kept")
		reclaimUse(t, f, reclaimTenantA, "kept", "sbx-1")
		reclaimAdd(t, f, reclaimTenantA, "done")

		for range 3 {
			reclaimRun(t, f)

			reclaimRequireEmptyDir(t, kept)
			if got := reclaimPending(t, f); !slices.Equal(got, []string{reclaimTenantA + "/kept"}) {
				t.Errorf("the reclaim rows are %q, want only the referenced one", got)
			}
			if names := dirEntriesOf(t, filepath.Join(f.root, reclaimTenantA)); !slices.Equal(names, []string{"kept"}) {
				t.Errorf("the tenant directory holds %q, want only the referenced directory", names)
			}
		}
		if warns := f.logs.atLevel("WARN"); len(warns) != 0 {
			t.Errorf("the rounds logged warnings %q, want none", warns)
		}
	})
}
