package manager

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	// dirKindName names the directory kind of a dirFixture, a testDirKind.
	dirKindName = "test-dir"
	// dirGenericKindName names the generic directory kind of a dirFixture.
	dirGenericKindName = "test-dir-generic"
	// dirTenant is the tenant the directory cases put their credentials in.
	dirTenant = "t1"
)

// dirGenericResource declares a generic directory kind: one without a DirKind.
func dirGenericResource(name string) core.Resource[credential.Kind] {
	return core.Resource[credential.Kind]{
		Module: testKindsModule,
		Value:  credential.Kind{Name: name, Form: credential.FormDirectory, FreeForm: true},
	}
}

// dirFixture is a manager with the real dirStore over a fresh directory root,
// the test kinds it declares and the log it writes. The root's parent holds
// nothing but the root, so a case can see that nothing was written beside it.
type dirFixture struct {
	tm     *testManager
	parent string
	root   string
	store  *dirKeeper
	kind   *testDirKind
	runner *fakeRunner
	logs   *rootLogSink
}

// newDirFixture builds a dirFixture. The manager declares dirKindName and
// dirGenericKindName and has a fakeRunner; opts are applied after those.
func newDirFixture(t *testing.T, e engine, opts ...testOption) *dirFixture {
	t.Helper()
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	kind := newTestDirKind()
	runner := &fakeRunner{}
	all := append([]testOption{
		withConfig(config{directoryRoot: root}),
		withKinds(dirResource(dirKindName, kind), dirGenericResource(dirGenericKindName)),
		withRunner(runner),
		withRealConstructors("newDirStore"),
	}, opts...)
	tm := newTestManager(t, e, all...)
	logs := &rootLogSink{}
	tm.m.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	store, ok := tm.m.dirs.(*dirKeeper)
	if !ok {
		t.Fatalf("the manager's dirStore is %T, want *dirKeeper", tm.m.dirs)
	}
	return &dirFixture{tm: tm, parent: parent, root: root, store: store, kind: kind, runner: runner, logs: logs}
}

// path returns the host path of the credential directory of id in tenantID.
func (f *dirFixture) path(tenantID, id string) string {
	return filepath.Join(f.root, tenantID, id)
}

// seed inserts a valid directory credential of kind whose snapshot holds files;
// nil files is a row without a snapshot.
func (f *dirFixture) seed(t *testing.T, tenantID, id, kind string, files []snapshotFile) credentialRow {
	t.Helper()
	snapshot, err := encodeSnapshot(files)
	row := credentialRow{
		TenantID:  tenant.ID(tenantID),
		ID:        id,
		Name:      id,
		Kind:      kind,
		Form:      string(credential.FormDirectory),
		State:     string(credential.StateValid),
		Version:   1,
		CreatedAt: tablesNow,
		UpdatedAt: tablesNow,
		Snapshot:  tablesMustEncode(t, snapshot, err),
	}
	tablesMustCreate(t, f.tm.database, "a directory credential", &row)
	return row
}

// mustCreate creates the credential directory of id in dirTenant.
func (f *dirFixture) mustCreate(t *testing.T, id string) string {
	t.Helper()
	if err := f.store.create(t.Context(), dirTenant, id); err != nil {
		t.Fatalf("create(%s): %v", id, err)
	}
	return f.path(dirTenant, id)
}

// unmount makes the root mounted once, so that its marker is recorded, and
// then removes the marker file, which leaves the root not mounted.
func (f *dirFixture) unmount(t *testing.T) {
	t.Helper()
	if !f.store.rootMounted(t.Context()) {
		t.Fatalf("the root is not mounted before it is unmounted")
	}
	if err := os.Remove(filepath.Join(f.root, rootMarkerFile)); err != nil {
		t.Fatal(err)
	}
}

// tempEntries returns the rebuild directories left in the tenant's directory.
func (f *dirFixture) tempEntries(t *testing.T, tenantID string) []string {
	t.Helper()
	return slices.DeleteFunc(dirEntriesOf(t, filepath.Join(f.root, tenantID)), func(name string) bool {
		return !strings.HasPrefix(name, dirRebuildPrefix)
	})
}

// recordRebuilt makes the store tell the returned record about every
// directory it creates or rebuilds.
func (f *dirFixture) recordRebuilt() *fakeCalls[fakeDirCall] {
	calls := &fakeCalls[fakeDirCall]{}
	f.store.setRebuilt(func(tenantID, id string) { calls.record(fakeDirCall{Tenant: tenantID, ID: id}) })
	return calls
}

// dirEntriesOf returns the sorted names in dir, none when it does not exist.
func dirEntriesOf(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("reading %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// dirRequireMode fails the case unless path is a directory with permissions
// perm.
func dirRequireMode(t *testing.T, path string, perm os.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("stat of %s: %v", path, err)
	}
	if !info.IsDir() || info.Mode().Perm() != perm {
		t.Errorf("%s has mode %v, want a directory with permissions %o", path, info.Mode(), perm)
	}
}
