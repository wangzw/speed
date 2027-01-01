package manager

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// The kinds the Create cases declare.
const (
	createKindStatic   = "create-static"
	createKindFree     = "create-free"
	createKindAuth     = "create-auth"
	createKindDir      = "create-dir"
	createKindSigning  = "create-signing"
	createKindMissing  = "create-missing"
	createSecret       = "create-secret-original"
	createOptionalText = "https://api.example.test"
)

var createSentinels = []error{
	credential.ErrNotFound, credential.ErrInvalidSpec, credential.ErrNameTaken, credential.ErrUnknownKind,
	credential.ErrQuotaExceeded, credential.ErrUnsupported, credential.ErrInUse,
}

// createKindSet holds the kinds a Create case declares, with the
// implementations the case inspects.
type createKindSet struct {
	dir    *testDirKind
	signer *testSigner
	auth   *testRenewer
}

func (k createKindSet) resources() []core.Resource[credential.Kind] {
	declare := func(v credential.Kind) core.Resource[credential.Kind] {
		return core.Resource[credential.Kind]{Module: testKindsModule, Value: v}
	}
	return []core.Resource[credential.Kind]{
		declare(credential.Kind{
			Name: createKindStatic, Form: credential.FormValue,
			Inputs: []string{"token", "user"}, OptionalInputs: []string{"endpoint"},
		}),
		declare(credential.Kind{Name: createKindFree, Form: credential.FormValue, FreeForm: true}),
		declare(credential.Kind{Name: createKindAuth, Form: credential.FormValue, Auth: true, Renewer: k.auth}),
		dirResource(createKindDir, k.dir),
		signerResource(createKindSigning, k.signer),
	}
}

// createManager builds a test manager that declares the Create cases' kinds
// and configures a directory root unless an option replaces the config.
func createManager(t *testing.T, e engine, opts ...testOption) (*testManager, createKindSet) {
	t.Helper()
	kinds := createKindSet{dir: newTestDirKind(), signer: newTestSigner(), auth: newSharedRenewer()}
	all := append([]testOption{
		withKinds(kinds.resources()...),
		withConfig(config{directoryRoot: "/srv/credential-roots"}),
	}, opts...)
	return newTestManager(t, e, all...), kinds
}

// createStaticSpec is a valid spec of the static kind.
func createStaticSpec(name string) credential.Spec {
	return credential.Spec{
		Name: name, Kind: createKindStatic,
		Fields: map[string][]byte{"token": []byte(createSecret), "user": []byte("deploy")},
	}
}

// createRows returns every credential row of the tenant.
func createRows(t *testing.T, tm *testManager, tenantID string) []credentialRow {
	t.Helper()
	var rows []credentialRow
	if err := tm.database.session(t).Where("tenant_id = ?", tenantID).Order("id").Find(&rows).Error; err != nil {
		t.Fatalf("reading the credential rows of %s: %v", tenantID, err)
	}
	return rows
}

// createRow returns the credential row of the tenant with the ID.
func createRow(t *testing.T, tm *testManager, tenantID, id string) (credentialRow, bool) {
	t.Helper()
	for _, row := range createRows(t, tm, tenantID) {
		if row.ID == id {
			return row, true
		}
	}
	return credentialRow{}, false
}

// createExpect fails the case unless err wraps want, or is nil when want is.
func createExpect(t *testing.T, what string, err, want error) {
	t.Helper()
	switch {
	case want == nil && err != nil:
		t.Errorf("%s: %v, want success", what, err)
	case want != nil && !errors.Is(err, want):
		t.Errorf("%s: %v, want an error wrapping %v", what, err, want)
	}
}

// createExpectIDTaken checks that err wraps both credential.ErrIDTaken and
// credential.ErrInvalidSpec, and no other sentinel of the capability.
func createExpectIDTaken(t *testing.T, what string, err error) {
	t.Helper()
	createExpect(t, what, err, credential.ErrIDTaken)
	createExpect(t, what, err, credential.ErrInvalidSpec)
	if errors.Is(err, credential.ErrNameTaken) {
		t.Errorf("%s: %v wraps ErrNameTaken", what, err)
	}
}

// createMembershipsFake is an authn.Memberships double that answers
// Membership from a table keyed by tenant and account; every other method
// panics.
type createMembershipsFake struct {
	authn.Memberships

	mu      sync.Mutex
	members map[string]authn.Membership
	err     error
	calls   fakeCalls[string]
}

func (f *createMembershipsFake) put(tenantID, user string, active bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.members == nil {
		f.members = map[string]authn.Membership{}
	}
	f.members[tenantID+"/"+user] = authn.Membership{Account: authn.AccountID(user), Tenant: tenantID, Active: active}
}

func (f *createMembershipsFake) Membership(_ context.Context, tenantID string, id authn.AccountID) (authn.Membership, bool, error) {
	f.calls.record(tenantID + "/" + string(id))
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return authn.Membership{}, false, f.err
	}
	m, ok := f.members[tenantID+"/"+string(id)]
	return m, ok, nil
}

// createAccountsFake is an authn.Accounts double that answers Get from a
// table of statuses; every other method panics.
type createAccountsFake struct {
	authn.Accounts

	mu       sync.Mutex
	statuses map[string]authn.AccountStatus
	err      error
	calls    fakeCalls[string]
}

func (f *createAccountsFake) put(user string, s authn.AccountStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statuses == nil {
		f.statuses = map[string]authn.AccountStatus{}
	}
	f.statuses[user] = s
}

func (f *createAccountsFake) Get(_ context.Context, id authn.AccountID) (authn.Account, error) {
	f.calls.record(string(id))
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return authn.Account{}, f.err
	}
	s, ok := f.statuses[string(id)]
	if !ok {
		return authn.Account{}, authn.ErrAccountNotFound
	}
	return authn.Account{ID: id, Kind: authn.KindUser, Status: s}, nil
}

// TestCreateStoresValueCredential checks that a value credential is stored
// valid at version 1, that its view carries no secret and that its fields are
// sealed in the database and read back intact.
func TestCreateStoresValueCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		spec := createStaticSpec("deploy-key")
		spec.Description = "the deploy key"
		spec.CreatedBy = "alice"
		spec.Fields["endpoint"] = []byte(createOptionalText)
		got, err := tm.m.Create(ctx, spec)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if _, err = uuid.Parse(got.ID); err != nil {
			t.Errorf("the generated ID %q is not a UUID: %v", got.ID, err)
		}
		now := testEpoch.UTC()
		want := credential.Credential{
			ID: got.ID, Name: "deploy-key", Description: "the deploy key", Kind: createKindStatic,
			Form: credential.FormValue, Version: 1, State: credential.StateValid, CreatedBy: "alice",
			CreatedAt: now, UpdatedAt: now,
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Create returned %+v, want %+v", got, want)
		}
		if strings.Contains(fmt.Sprintf("%+v", got), createSecret) {
			t.Errorf("the view %+v carries the secret", got)
		}

		row, found := createRow(t, tm, "acme", got.ID)
		if !found {
			t.Fatalf("no row was stored for %s", got.ID)
		}
		if row.Provider != "" || row.Value != "" || row.Deleting || row.Disabled || row.OwnerUser != "" {
			t.Errorf("the stored row %+v carries more than the spec", row)
		}
		fields, err := decodeObject[[]byte](row.ID, "fields", row.Fields)
		if err != nil || !reflect.DeepEqual(fields, spec.Fields) {
			t.Errorf("the stored fields read back as %q, %v; want %q", fields, err, spec.Fields)
		}
		var stored string
		if err = tm.database.session(t).Raw("SELECT fields FROM "+credentialsTable+" WHERE id = ?", got.ID).
			Row().Scan(&stored); err != nil {
			t.Fatalf("reading the raw fields column: %v", err)
		}
		for _, plain := range []string{createSecret, base64.StdEncoding.EncodeToString([]byte(createSecret))} {
			if stored == "" || strings.Contains(stored, plain) {
				t.Errorf("the fields column holds %q, which is empty or contains %q", stored, plain)
			}
		}

		var read credentialRow
		err = tm.m.transact(ctx, func(tx *gorm.DB) error {
			var readErr error
			read, readErr = tm.m.credentialReadRow(tx, "acme", got.ID, true)
			return readErr
		})
		if err != nil || read.ID != got.ID || read.Fields != row.Fields {
			t.Errorf("credentialReadRow = %+v, %v; want the stored row", read, err)
		}
		err = tm.m.transact(ctx, func(tx *gorm.DB) error {
			_, readErr := tm.m.credentialReadRow(tx, "acme", "no-such-credential", false)
			return readErr
		})
		createExpect(t, "credentialReadRow of a missing ID", err, credential.ErrNotFound)

		if n := tm.changes.bumpCalls.count() + tm.changes.stageCalls.count(); n != 0 {
			t.Errorf("Create made %d bump or stage calls, want none", n)
		}
		if n := tm.dirs.createCalls.count(); n != 0 {
			t.Errorf("Create of a value credential made %d directories", n)
		}
	})
}

// TestCreateChecksDeclaredFields checks that a kind that is not free-form
// takes exactly its inputs, optionally with its optional inputs, and refuses a
// missing or an undeclared field.
func TestCreateChecksDeclaredFields(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		cases := []struct {
			name   string
			fields map[string][]byte
			want   error
		}{
			{"inputs only", map[string][]byte{"token": []byte("a"), "user": []byte("b")}, nil},
			{"inputs and the optional one", map[string][]byte{"token": []byte("a"), "user": []byte("b"), "endpoint": []byte("c")}, nil},
			{"a missing input", map[string][]byte{"token": []byte("a")}, credential.ErrInvalidSpec},
			{"only the optional one", map[string][]byte{"endpoint": []byte("c")}, credential.ErrInvalidSpec},
			{"an undeclared field", map[string][]byte{"token": []byte("a"), "user": []byte("b"), "extra": []byte("d")}, credential.ErrInvalidSpec},
			{"no fields", nil, credential.ErrInvalidSpec},
		}
		for i, c := range cases {
			_, err := tm.m.Create(ctx, credential.Spec{Name: fmt.Sprintf("c%d", i), Kind: createKindStatic, Fields: c.fields})
			createExpect(t, c.name, err, c.want)
		}
		if got := len(createRows(t, tm, "acme")); got != 2 {
			t.Errorf("%d rows were stored, want the 2 accepted ones", got)
		}
	})
}

// TestCreateFreeFormKeepsAnyFields checks that a free-form kind keeps any
// field names as given and needs at least one field.
func TestCreateFreeFormKeepsAnyFields(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		fields := map[string][]byte{"anything": []byte(createSecret), "ELSE_2": {}}
		got, err := tm.m.Create(ctx, credential.Spec{Name: "free", Kind: createKindFree, Fields: fields})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		row, _ := createRow(t, tm, "acme", got.ID)
		stored, err := decodeObject[[]byte](row.ID, "fields", row.Fields)
		if err != nil || len(stored) != 2 || string(stored["anything"]) != createSecret {
			t.Errorf("the stored fields are %q, %v; want %q", stored, err, fields)
		}
		for name, empty := range map[string]map[string][]byte{"nil": nil, "empty": {}} {
			_, err = tm.m.Create(ctx, credential.Spec{Name: "free-" + name, Kind: createKindFree, Fields: empty})
			createExpect(t, "a free-form kind with "+name+" fields", err, credential.ErrInvalidSpec)
		}
	})
}

// TestCreateRefusesAuthAndUnknownKind checks the sentinels of a kind that only
// an authorization creates, a kind no enabled module declares, and the
// syntactic checks of the name and the description.
func TestCreateRefusesAuthAndUnknownKind(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		fields := map[string][]byte{"token": []byte("a")}
		cases := []struct {
			name string
			spec credential.Spec
			want error
		}{
			{"an authorization-only kind", credential.Spec{Name: "a", Kind: createKindAuth, Fields: fields}, credential.ErrInvalidSpec},
			{"an unknown kind", credential.Spec{Name: "b", Kind: createKindMissing, Fields: fields}, credential.ErrUnknownKind},
			{"an empty name", credential.Spec{Kind: createKindFree, Fields: fields}, credential.ErrInvalidSpec},
			{"a name of 129 characters", credential.Spec{Name: strings.Repeat("é", 129), Kind: createKindFree, Fields: fields}, credential.ErrInvalidSpec},
			{"a description of 1025 characters", credential.Spec{Name: "c", Description: strings.Repeat("d", 1025), Kind: createKindFree, Fields: fields}, credential.ErrInvalidSpec},
		}
		for _, c := range cases {
			_, err := tm.m.Create(ctx, c.spec)
			createExpect(t, c.name, err, c.want)
		}
		accepted := []credential.Spec{
			{Name: strings.Repeat("é", 128), Kind: createKindFree, Fields: fields},
			{Name: "d", Description: strings.Repeat("d", 1024), Kind: createKindFree, Fields: fields},
		}
		for _, spec := range accepted {
			_, err := tm.m.Create(ctx, spec)
			createExpect(t, "a name and description at their limits", err, nil)
		}
		if got := len(createRows(t, tm, "acme")); got != len(accepted) {
			t.Errorf("%d rows were stored, want %d", got, len(accepted))
		}
	})
}

// TestCreateDirectoryKind checks that a directory credential is stored empty
// and its directory made, that it refuses fields and a missing directory root,
// and that a failing directory leaves no row.
func TestCreateDirectoryKind(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		got, err := tm.m.Create(ctx, credential.Spec{Name: "tool", Kind: createKindDir})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if got.State != credential.StateEmpty || got.Form != credential.FormDirectory || got.Version != 1 {
			t.Errorf("the directory credential is %+v, want an empty directory credential at version 1", got)
		}
		if calls := tm.dirs.createCalls.all(); len(calls) != 1 || calls[0] != (fakeDirCall{Tenant: "acme", ID: got.ID}) {
			t.Errorf("dirs.create calls = %+v, want one for acme/%s", calls, got.ID)
		}
		row, _ := createRow(t, tm, "acme", got.ID)
		if row.Fields != "{}" || row.Snapshot != "" {
			t.Errorf("the directory row holds fields %q and snapshot %q, want an empty collection and none", row.Fields, row.Snapshot)
		}

		_, err = tm.m.Create(ctx, credential.Spec{Name: "with-fields", Kind: createKindDir, Fields: map[string][]byte{"a": {}}})
		createExpect(t, "a directory kind with fields", err, credential.ErrInvalidSpec)

		refused := errors.New("the directory root is read-only")
		tm.dirs.createFn = func(context.Context, string, string) error { return refused }
		_, err = tm.m.Create(ctx, credential.Spec{ID: "dir-fails", Name: "fails", Kind: createKindDir})
		if !errors.Is(err, refused) {
			t.Errorf("Create with a failing directory = %v, want the directory's error", err)
		}
		if _, found := createRow(t, tm, "acme", "dir-fails"); found {
			t.Error("the row of a credential whose directory failed was left behind")
		}

		bare, _ := createManager(t, e, withConfig(config{}))
		bareCtx := bare.enter(t, "acme")
		_, err = bare.m.Create(bareCtx, credential.Spec{Name: "tool", Kind: createKindDir, Fields: map[string][]byte{"a": {}}})
		createExpect(t, "a directory kind without a directory root", err, credential.ErrUnsupported)
		if n := bare.dirs.createCalls.count(); n != 0 || len(createRows(t, bare, "acme")) != 0 {
			t.Errorf("without a directory root Create made %d directories or stored a row", n)
		}
	})
}

// TestCreateSigningKindCallsCheck checks that a signing kind's Signer.Check is
// called once with the tenant's support, the owner and the fields, and that a
// refusal stores nothing and maps to the right sentinel.
func TestCreateSigningKindCallsCheck(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, kinds := createManager(t, e)
		ctx := tm.enter(t, "acme")
		fields := map[string][]byte{"private_key": []byte(createSecret)}
		got, err := tm.m.Create(ctx, credential.Spec{Name: "sign", Kind: createKindSigning, Owner: credential.Owner{User: "alice"}, Fields: fields})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if got.State != credential.StateValid || got.Form != credential.FormSigning {
			t.Errorf("the signing credential is %+v, want a valid signing credential", got)
		}
		calls := kinds.signer.checkCalls.all()
		if len(calls) != 1 {
			t.Fatalf("Check was called %d times, want once", len(calls))
		}
		if calls[0].Owner != (credential.Owner{User: "alice"}) || !reflect.DeepEqual(calls[0].Fields, fields) ||
			calls[0].Support.Tenant != "acme" || calls[0].Support.HTTP != tm.m.kinds.providerClient("") {
			t.Errorf("Check got owner %+v, fields %q, tenant %q; want alice, the fields and acme with the public client",
				calls[0].Owner, calls[0].Fields, calls[0].Support.Tenant)
		}

		plain := errors.New("not a private key")
		for name, c := range map[string]struct {
			refusal error
			want    error
		}{
			"a plain error":     {plain, credential.ErrInvalidSpec},
			"a sentinel error":  {fmt.Errorf("check: %w", credential.ErrUnsupported), credential.ErrUnsupported},
			"an invalid spec":   {credential.ErrInvalidSpec, credential.ErrInvalidSpec},
			"a not-found error": {credential.ErrNotFound, credential.ErrNotFound},
		} {
			kinds.signer.checkFn = func(context.Context, credential.Support, credential.Owner, map[string][]byte) error {
				return c.refusal
			}
			_, err = tm.m.Create(ctx, credential.Spec{Name: "refused", Kind: createKindSigning, Fields: fields})
			createExpect(t, "a Check that answers "+name, err, c.want)
			if name == "a plain error" && !errors.Is(err, plain) {
				t.Errorf("the refusal %v does not carry the kind's error", err)
			}
		}
		if rows := createRows(t, tm, "acme"); len(rows) != 1 {
			t.Errorf("%d rows were stored, want only the accepted one", len(rows))
		}
	})
}

// TestCreateNameTakenPerOwner checks that a name is unique within its owner:
// the tenant and two users may each use it, and another tenant is not
// constrained.
func TestCreateNameTakenPerOwner(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		acme := tm.enter(t, "acme")
		globex := tm.enter(t, "globex")
		for _, owner := range []string{"", "alice", "bob"} {
			spec := createStaticSpec("shared")
			spec.Owner = credential.Owner{User: owner}
			_, err := tm.m.Create(acme, spec)
			createExpect(t, "the first credential named shared owned by "+owner, err, nil)
			_, err = tm.m.Create(acme, spec)
			createExpect(t, "a second credential named shared owned by "+owner, err, credential.ErrNameTaken)
			_, err = tm.m.Create(globex, spec)
			createExpect(t, "the name in another tenant owned by "+owner, err, nil)
		}
		if got := len(createRows(t, tm, "acme")); got != 3 {
			t.Errorf("acme holds %d rows, want 3", got)
		}
	})
}

// TestCreateGivenIDRules checks that a given ID must be a safe path element
// and must not be the ID of a credential, a reclaim row or the target of a use
// in the tenant, while another tenant may use it.
func TestCreateGivenIDRules(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		acme := tm.enter(t, "acme")
		globex := tm.enter(t, "globex")
		withID := func(id, name string) credential.Spec {
			spec := createStaticSpec(name)
			spec.ID = id
			return spec
		}
		got, err := tm.m.Create(acme, withID("given-1", "first"))
		if err != nil || got.ID != "given-1" {
			t.Fatalf("Create with a given ID = %+v, %v", got, err)
		}
		_, err = tm.m.Create(acme, withID("given-1", "second"))
		createExpectIDTaken(t, "the ID of an existing credential", err)
		_, err = tm.m.Create(acme, withID("given-1", "first"))
		createExpectIDTaken(t, "the ID and the name of an existing credential", err)
		raced := tablesBareCredentialRow("acme", "given-1", "", "raced")
		createExpectIDTaken(t, "inserting a row whose ID was taken after the check", tm.m.createInsert(acme, &raced))
		going := tablesBareCredentialRow("acme", "going", "", "going")
		going.Deleting = true
		tablesMustCreate(t, tm.database, "a row being deleted", &going)
		_, err = tm.m.Create(acme, withID("going", "going-again"))
		createExpectIDTaken(t, "the ID of a credential being deleted", err)
		raced = tablesBareCredentialRow("acme", "given-2", "", "first")
		createExpect(t, "inserting a row whose name was taken after the check", tm.m.createInsert(acme, &raced), credential.ErrNameTaken)

		tablesMustCreate(t, tm.database, "a reclaim row",
			&reclaimRow{TenantID: "acme", CredentialID: "reclaimed", RecordedAt: tablesNow})
		use := tablesUseRow(t)
		use.CredentialID, use.CredentialDeleted = "used", true
		tablesMustCreate(t, tm.database, "a use row", &use)
		_, err = tm.m.Create(acme, withID("reclaimed", "third"))
		createExpectIDTaken(t, "the ID of a reclaim row", err)
		_, err = tm.m.Create(acme, withID("used", "fourth"))
		createExpectIDTaken(t, "the ID a use points at", err)
		for _, id := range []string{"given-1", "reclaimed", "used"} {
			_, err = tm.m.Create(globex, withID(id, "in-globex-"+id))
			createExpect(t, "the ID "+id+" in another tenant", err, nil)
		}

		for _, id := range []string{".", "..", ".hidden", "a/b", `a\b`, "a b", "ü", strings.Repeat("a", 129), "a\x00b"} {
			_, err = tm.m.Create(acme, withID(id, "bad"))
			createExpect(t, fmt.Sprintf("the malformed ID %q", id), err, credential.ErrInvalidSpec)
			if errors.Is(err, credential.ErrIDTaken) {
				t.Errorf("the malformed ID %q: %v satisfies ErrIDTaken", id, err)
			}
		}

		// Once the holders release an ID, the same ID is created again.
		database := tm.database.session(t)
		for what, result := range map[string]*gorm.DB{
			"the credential":        database.Where("tenant_id = ? AND id = ?", "acme", "given-1").Delete(&credentialRow{}),
			"the row being deleted": database.Where("tenant_id = ? AND id = ?", "acme", "going").Delete(&credentialRow{}),
			"the reclaim row":       database.Where("tenant_id = ? AND credential_id = ?", "acme", "reclaimed").Delete(&reclaimRow{}),
			"the use":               database.Where("tenant_id = ? AND credential_id = ?", "acme", "used").Delete(&useRow{}),
		} {
			if result.Error != nil || result.RowsAffected != 1 {
				t.Fatalf("releasing %s: %d rows, %v", what, result.RowsAffected, result.Error)
			}
		}
		for i, id := range []string{"given-1", "going", "reclaimed", "used"} {
			_, err = tm.m.Create(acme, withID(id, fmt.Sprintf("again-%d", i)))
			createExpect(t, "the released ID "+id, err, nil)
		}
		for i, id := range []string{"A-b_c.9", strings.Repeat("z", 128)} {
			_, err = tm.m.Create(acme, withID(id, fmt.Sprintf("good-%d", i)))
			createExpect(t, fmt.Sprintf("the well-formed ID %q", id), err, nil)
		}
		if got := len(createRows(t, tm, "acme")); got != 6 {
			t.Errorf("acme holds %d rows, want 6", got)
		}
	})
}

// TestCreateOwnerMustBeMember checks that a user-owned credential needs a
// membership when the assembly has memberships, that a suspended membership
// counts, that a failed read stores nothing and that no read is made without
// memberships or for a tenant-level credential.
func TestCreateOwnerMustBeMember(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		owned := func(user, name string) credential.Spec {
			spec := createStaticSpec(name)
			spec.Owner = credential.Owner{User: user}
			return spec
		}
		_, err := tm.m.Create(ctx, owned("stranger", "without-memberships"))
		createExpect(t, "a user-owned credential without memberships", err, nil)

		members := &createMembershipsFake{}
		members.put("acme", "alice", true)
		members.put("acme", "sam", false)
		members.put("globex", "gina", true)
		tm.m.memberships = members
		_, err = tm.m.Create(ctx, owned("alice", "member"))
		createExpect(t, "a member's credential", err, nil)
		_, err = tm.m.Create(ctx, owned("sam", "suspended"))
		createExpect(t, "a suspended member's credential", err, nil)
		_, err = tm.m.Create(ctx, owned("gina", "other-tenant"))
		createExpect(t, "a member of another tenant", err, credential.ErrInvalidSpec)
		_, err = tm.m.Create(ctx, owned("stranger", "stranger"))
		createExpect(t, "a non-member", err, credential.ErrInvalidSpec)
		calls := members.calls.count()
		_, err = tm.m.Create(ctx, createStaticSpec("tenant-level"))
		createExpect(t, "a tenant-level credential", err, nil)
		if members.calls.count() != calls {
			t.Error("a tenant-level credential read a membership")
		}

		members.err = errors.New("the account store is down")
		_, err = tm.m.Create(ctx, owned("alice", "unreadable"))
		if err == nil {
			t.Fatal("Create succeeded although the membership could not be read")
		}
		for _, s := range createSentinels {
			if errors.Is(err, s) {
				t.Errorf("a failed membership read answered %v, which wraps %v", err, s)
			}
		}
		if got := len(createRows(t, tm, "acme")); got != 4 {
			t.Errorf("acme holds %d rows, want 4", got)
		}
	})
}

// TestCreateMarksSuspendedMemberAndDisabledAccount checks that a new row of a
// suspended member or a disabled account is stored with the flag set, and that
// a tenant-level credential reads neither.
func TestCreateMarksSuspendedMemberAndDisabledAccount(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		members := &createMembershipsFake{}
		accounts := &createAccountsFake{}
		for _, m := range []struct {
			user   string
			active bool
			status authn.AccountStatus
		}{
			{"alice", true, authn.StatusActive},
			{"sam", false, authn.StatusActive},
			{"dora", true, authn.StatusDisabled},
			{"both", false, authn.StatusDisabled},
		} {
			members.put("acme", m.user, m.active)
			accounts.put(m.user, m.status)
		}
		tm.m.memberships, tm.m.accounts = members, accounts

		for _, c := range []struct {
			user      string
			suspended bool
			disabled  bool
			reason    credential.Unavailable
		}{
			{"alice", false, false, ""},
			{"sam", true, false, credential.UnavailableMembershipSuspended},
			{"dora", false, true, credential.UnavailableAccountDisabled},
			{"both", true, true, credential.UnavailableAccountDisabled},
		} {
			spec := createStaticSpec("of-" + c.user)
			spec.Owner = credential.Owner{User: c.user}
			got, err := tm.m.Create(ctx, spec)
			if err != nil {
				t.Fatalf("Create for %s: %v", c.user, err)
			}
			row, _ := createRow(t, tm, "acme", got.ID)
			if row.MembershipSuspended != c.suspended || row.AccountDisabled != c.disabled || got.Unavailable != c.reason {
				t.Errorf("%s: suspended %v, disabled %v, unavailable %q; want %v, %v, %q", c.user,
					row.MembershipSuspended, row.AccountDisabled, got.Unavailable, c.suspended, c.disabled, c.reason)
			}
		}

		readsBefore := accounts.calls.count() + members.calls.count()
		if _, err := tm.m.Create(ctx, createStaticSpec("tenant-level")); err != nil {
			t.Fatal(err)
		}
		if accounts.calls.count()+members.calls.count() != readsBefore {
			t.Error("a tenant-level credential read an account or a membership")
		}

		accounts.err = errors.New("the account store is down")
		spec := createStaticSpec("unreadable")
		spec.Owner = credential.Owner{User: "alice"}
		_, err := tm.m.Create(ctx, spec)
		if err == nil || errors.Is(err, credential.ErrInvalidSpec) || errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Create with an unreadable account = %v, want an internal error", err)
		}
		if _, found := createRow(t, tm, "acme", "unreadable"); found || len(createRows(t, tm, "acme")) != 5 {
			t.Error("a credential whose account could not be read was stored")
		}
	})
}

// TestCreateOwnerWithoutAccount checks that, in an assembly with accounts and
// without memberships, a credential owned by a user who has no account answers
// ErrInvalidSpec and stores nothing.
func TestCreateOwnerWithoutAccount(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		accounts := &createAccountsFake{}
		accounts.put("alice", authn.StatusActive)
		tm.m.accounts = accounts

		spec := createStaticSpec("of-alice")
		spec.Owner = credential.Owner{User: "alice"}
		_, err := tm.m.Create(ctx, spec)
		createExpect(t, "a credential of a user with an account", err, nil)
		spec = createStaticSpec("of-ghost")
		spec.Owner = credential.Owner{User: "ghost"}
		_, err = tm.m.Create(ctx, spec)
		createExpect(t, "a credential of a user without an account", err, credential.ErrInvalidSpec)
		if rows := createRows(t, tm, "acme"); len(rows) != 1 || rows[0].Name != "of-alice" {
			t.Errorf("the rows are %+v, want only the credential of alice", rows)
		}
	})
}

// TestCreateQuota checks that the tenant-level and the user-level limits each
// hold within their owner, that zero means no limit, that rows being deleted
// count and that other tenants and users are not affected.
func TestCreateQuota(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		acme := tm.enter(t, "acme")
		globex := tm.enter(t, "globex")
		create := func(ctx context.Context, owner, name string) error {
			spec := createStaticSpec(name)
			spec.Owner = credential.Owner{User: owner}
			_, err := tm.m.Create(ctx, spec)
			return err
		}
		for i := range 3 {
			createExpect(t, "a tenant-level credential without a limit", create(acme, "", fmt.Sprintf("free-%d", i)), nil)
			createExpect(t, "a user-level credential without a limit", create(acme, "alice", fmt.Sprintf("free-%d", i)), nil)
		}

		tm.tunables.TenantMaxCredentials = 4
		createExpect(t, "the fourth tenant-level credential", create(acme, "", "t4"), nil)
		createExpect(t, "the fifth tenant-level credential", create(acme, "", "t5"), credential.ErrQuotaExceeded)
		createExpect(t, "a user-level credential under a tenant-level limit", create(acme, "alice", "u4"), nil)
		createExpect(t, "a tenant-level credential in another tenant", create(globex, "", "t5"), nil)
		if asked := tm.tunables.tenants.all(); len(asked) == 0 || asked[len(asked)-1] != "globex" {
			t.Errorf("tenantMaxCredentials was asked about %v, want globex last", asked)
		}

		tm.tunables.UserMaxCredentials = 4
		createExpect(t, "alice's fifth credential", create(acme, "alice", "u5"), credential.ErrQuotaExceeded)
		createExpect(t, "bob's first credential", create(acme, "bob", "u1"), nil)
		createExpect(t, "alice's credential in another tenant", create(globex, "alice", "u5"), nil)

		if err := tm.database.session(t).Exec("UPDATE "+credentialsTable+
			" SET deleting = ? WHERE tenant_id = ? AND owner_user = ?", true, "acme", "bob").Error; err != nil {
			t.Fatal(err)
		}
		tm.tunables.UserMaxCredentials = 1
		createExpect(t, "bob's credential beside one being deleted", create(acme, "bob", "u2"), credential.ErrQuotaExceeded)

		tm.tunables.TenantMaxCredentials, tm.tunables.UserMaxCredentials = 0, 0
		createExpect(t, "a tenant-level credential once the limit is zero", create(acme, "", "t6"), nil)
		createExpect(t, "a user-level credential once the limit is zero", create(acme, "alice", "u6"), nil)
	})
}

// TestCreateUnattendedDefaultsOff checks that the unattended permission is off
// unless the spec sets it.
func TestCreateUnattendedDefaultsOff(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		for _, permit := range []bool{false, true} {
			spec := createStaticSpec(fmt.Sprintf("unattended-%v", permit))
			spec.Owner = credential.Owner{User: "alice"}
			spec.Unattended = permit
			got, err := tm.m.Create(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			row, _ := createRow(t, tm, "acme", got.ID)
			if got.Unattended != permit || row.Unattended != permit {
				t.Errorf("Unattended %v was stored as %v and shown as %v", permit, row.Unattended, got.Unattended)
			}
		}
	})
}

// TestCreateIsolatesTenants checks that a credential is stored in the tenant of
// the context and that another tenant's context does not see it.
func TestCreateIsolatesTenants(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		acme := tm.enter(t, "acme")
		globex := tm.enter(t, "globex")
		mine, err := tm.m.Create(acme, createStaticSpec("mine"))
		if err != nil {
			t.Fatal(err)
		}
		theirs, err := tm.m.Create(globex, createStaticSpec("theirs"))
		if err != nil {
			t.Fatal(err)
		}
		for ctx, want := range map[context.Context]credential.Credential{acme: mine, globex: theirs} {
			var rows []credentialRow
			if err = tm.m.db.WithContext(ctx).Find(&rows).Error; err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0].ID != want.ID {
				t.Errorf("the tenant of %s sees %d rows, want only its own", want.Name, len(rows))
			}
		}
		if row, _ := createRow(t, tm, "globex", theirs.ID); row.TenantID != tenant.ID("globex") {
			t.Errorf("the credential created in globex is stored in %q", row.TenantID)
		}
		err = tm.m.transact(acme, func(tx *gorm.DB) error {
			_, readErr := tm.m.credentialReadRow(tx, "acme", theirs.ID, true)
			return readErr
		})
		createExpect(t, "reading another tenant's credential", err, credential.ErrNotFound)
	})
}

// TestCreateNeverLogsFields checks that neither the log nor a returned error
// carries a field's content, on success and on the failure paths.
func TestCreateNeverLogsFields(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, kinds := createManager(t, e)
		var logged bytes.Buffer
		tm.m.logger = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
		ctx := tm.enter(t, "acme")
		fields := map[string][]byte{"token": []byte(createSecret), "user": []byte(createSecret)}
		var errs []error
		create := func(spec credential.Spec) {
			_, err := tm.m.Create(ctx, spec)
			errs = append(errs, err)
		}
		create(credential.Spec{Name: "ok", Kind: createKindStatic, Fields: fields})
		create(credential.Spec{Name: "ok", Kind: createKindStatic, Fields: fields})
		extra := maps.Clone(fields)
		extra["undeclared"] = []byte(createSecret)
		create(credential.Spec{Name: "extra", Kind: createKindStatic, Fields: extra})
		create(credential.Spec{Name: "auth", Kind: createKindAuth, Fields: fields})
		kinds.signer.checkFn = func(context.Context, credential.Support, credential.Owner, map[string][]byte) error {
			return errors.New("the key does not parse")
		}
		create(credential.Spec{Name: "sign", Kind: createKindSigning, Fields: fields})
		tm.dirs.createFn = func(context.Context, string, string) error { return errors.New("no directory") }
		create(credential.Spec{Name: "dir", Kind: createKindDir, Fields: fields})
		create(credential.Spec{Name: "dir", Kind: createKindDir})

		encoded := base64.StdEncoding.EncodeToString([]byte(createSecret))
		for i, err := range errs {
			if err != nil && (strings.Contains(err.Error(), createSecret) || strings.Contains(err.Error(), encoded)) {
				t.Errorf("Create %d answered %q, which carries a field", i, err)
			}
		}
		if errs[0] != nil {
			t.Errorf("the first Create failed: %v", errs[0])
		}
		if text := logged.String(); strings.Contains(text, createSecret) || strings.Contains(text, encoded) {
			t.Errorf("the log carries a field:\n%s", text)
		}
	})
}

// TestCreateRequiresTenant checks that a context without a tenant, the
// cross-tenant one included, answers ErrNotFound and stores nothing.
func TestCreateRequiresTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		for name, ctx := range map[string]context.Context{
			"a bare context":         t.Context(),
			"a cross-tenant context": tm.seeded(t),
		} {
			_, err := tm.m.Create(ctx, createStaticSpec("x"))
			createExpect(t, name, err, credential.ErrNotFound)
		}
		var n int64
		if err := tm.database.session(t).Model(&credentialRow{}).Count(&n).Error; err != nil || n != 0 {
			t.Errorf("%d rows were stored, %v; want none", n, err)
		}
	})
}
