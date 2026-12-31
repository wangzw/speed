package manager

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// directoryCaseCallers are the two methods that hand out a directory: Directory
// for alias a of valueCaseHolder, and Preview of a use a of c-1.
var directoryCaseCallers = []struct {
	name    string
	preview bool
}{
	{"Directory", false},
	{"Preview", true},
}

// newDirectoryCaseManager builds the manager of newValueCaseManager with the
// directory root mounted and every directory at directoryCasePath.
func newDirectoryCaseManager(t *testing.T, e engine) (*testManager, context.Context, *bytes.Buffer) {
	t.Helper()
	tm, ctx, logs := newValueCaseManager(t, e)
	tm.dirs.rootMountedFn = func(context.Context) bool { return true }
	tm.dirs.ensureFn = func(_ context.Context, tenantID, id string) (string, error) {
		return directoryCasePath(tenantID, id), nil
	}
	return tm, ctx, logs
}

// directoryCasePath is where the fake directory store puts the directory of id.
func directoryCasePath(tenantID, id string) string {
	return "/credential-dirs/" + tenantID + "/" + id
}

// directoryCaseRef is the reference to the directory of id in valueCaseTenant.
func directoryCaseRef(id string) credential.DirRef {
	return credential.DirRef{Tenant: valueCaseTenant, Credential: id, Path: directoryCasePath(valueCaseTenant, id)}
}

// directoryCaseCredential builds a valid directory credential of
// valueCaseTenant whose original carries valueCaseToken.
func directoryCaseCredential(t *testing.T, id string) *credentialRow {
	t.Helper()
	row := valueCaseCredential(id, "dir", credential.FormDirectory)
	row.Fields = valueCaseEncoded(t, valueCaseToken())
	return row
}

// directoryCaseOptions are hold options that pass the run identity check.
func directoryCaseOptions() credential.HoldOptions {
	return credential.HoldOptions{User: holdValidationUser()}
}

// directoryCaseCall runs Directory for alias a of valueCaseHolder, or Preview
// of a use a of c-1 when preview is set, and returns the reference of a.
func directoryCaseCall(t *testing.T, tm *testManager, ctx context.Context, preview bool) (credential.DirRef, error) {
	t.Helper()
	if !preview {
		return tm.m.Directory(ctx, valueCaseHolder, "a")
	}
	refs, err := tm.m.Preview(ctx, directoryCaseOptions(), map[string]credential.Use{"a": {Credential: "c-1"}})
	if err != nil {
		return credential.DirRef{}, err
	}
	if len(refs) != 1 {
		t.Fatalf("Preview = %+v, want the reference of a only", refs)
	}
	return refs["a"], nil
}

// directoryCaseWantRenewed fails the case unless the renewer was asked once,
// in the foreground, to refresh the credential row of c-1 when renewed is set,
// and never otherwise.
func directoryCaseWantRenewed(t *testing.T, tm *testManager, renewed bool) {
	t.Helper()
	got := tm.renewer.renewCalls.all()
	var want []fakeRenewCall
	if renewed {
		want = []fakeRenewCall{{Target: renewTarget{tenant: valueCaseTenant, credentialID: "c-1"}, Mode: renewForeground}}
	}
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("renew calls = %+v, want %+v", got, want)
	}
}

// directoryCaseUntouched fails the case when the renewer or ensure was called.
func directoryCaseUntouched(t *testing.T, tm *testManager) {
	t.Helper()
	if n := tm.renewer.renewCalls.count(); n != 0 {
		t.Errorf("renew was called %d times, want none", n)
	}
	if n := tm.dirs.ensureCalls.count(); n != 0 {
		t.Errorf("ensure was called %d times, want none", n)
	}
}

// TestDirectoryRejectsValueAndSigning checks that Directory answers
// ErrInvalidUse for an alias of a value or a signing credential and
// ErrNotFound for an unknown holder or alias, touching neither the renewer nor
// the directory store.
func TestDirectoryRejectsValueAndSigning(t *testing.T) {
	cases := []struct {
		name  string
		kind  string
		form  credential.Form
		alias string
		want  error
	}{
		{"value", "per-holder", credential.FormValue, "a", credential.ErrInvalidUse},
		{"static value", "static", credential.FormValue, "a", credential.ErrInvalidUse},
		{"signing", "signing", credential.FormSigning, "a", credential.ErrInvalidUse},
		{"unknown alias", "dir", credential.FormDirectory, "b", credential.ErrNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				tm, ctx, logs := newDirectoryCaseManager(t, e)
				row := valueCaseCredential("c-1", c.kind, c.form)
				row.Fields = valueCaseEncoded(t, valueCaseToken())
				valueCaseSeed(t, tm, row, valueCaseUse(t, "a", "c-1", valueCaseLive))

				_, err := tm.m.Directory(ctx, valueCaseHolder, c.alias)
				valueCaseNoSecret(t, err, logs)
				if !errors.Is(err, c.want) {
					t.Fatalf("Directory = %v, want an error wrapping %v", err, c.want)
				}
				directoryCaseUntouched(t, tm)
			})
		})
	}
	t.Run("unknown holder", func(t *testing.T) {
		forEachEngine(t, func(t *testing.T, e engine) {
			tm, ctx, _ := newDirectoryCaseManager(t, e)
			useSeed(t, tm, directoryCaseCredential(t, "c-1"))
			if _, err := tm.m.Directory(ctx, valueCaseHolder, "a"); !errors.Is(err, credential.ErrNotFound) {
				t.Fatalf("Directory = %v, want an error wrapping %v", err, credential.ErrNotFound)
			}
			directoryCaseUntouched(t, tm)
		})
	})
}

// TestDirectoryUnsupportedWhenRootNotMounted checks that Directory and Preview
// answer ErrUnsupported for a directory credential while the root is not
// mounted, before refreshing or ensuring anything.
func TestDirectoryUnsupportedWhenRootNotMounted(t *testing.T) {
	for _, caller := range directoryCaseCallers {
		t.Run(caller.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				tm, ctx, _ := newDirectoryCaseManager(t, e)
				tm.dirs.rootMountedFn = nil
				valueCaseSeed(t, tm, directoryCaseCredential(t, "c-1"), valueCaseUse(t, "a", "c-1", 0))

				if _, err := directoryCaseCall(t, tm, ctx, caller.preview); !errors.Is(err, credential.ErrUnsupported) {
					t.Fatalf("%s = %v, want an error wrapping %v", caller.name, err, credential.ErrUnsupported)
				}
				directoryCaseUntouched(t, tm)
			})
		})
	}
}

// directorySituationCase is one situation Directory and Preview are asked
// about: the directory credential c-1 and the use a of valueCaseHolder, as
// edit leaves them.
type directorySituationCase struct {
	name string
	// noRow leaves the credential row out.
	noRow  bool
	edit   func(row *credentialRow, use *useRow)
	tenant string
	// directory and preview are the sentinels the two methods answer, nil
	// for the location of c-1.
	directory, preview error
	// names is what an ErrUnavailable answer must name.
	names string
	// renewed says whether the location is refreshed before it is handed out.
	renewed bool
}

// TestDirectorySituationTable checks what Directory and Preview answer for a
// directory credential in every row of the table of situations, and whether
// they refresh it first.
func TestDirectorySituationTable(t *testing.T) {
	unavailable, invalid := credential.ErrUnavailable, credential.ErrInvalidUse
	cases := []directorySituationCase{
		{name: "tenant deleted", tenant: "deleted", directory: unavailable, preview: unavailable, names: "tenant has been deleted"},
		{
			name: "credential deleted", noRow: true, edit: snapshotCaseDeletedUse,
			directory: unavailable, preview: invalid, names: `"deleted"`,
		},
		{name: "credential row gone", noRow: true, directory: unavailable, preview: invalid, names: `"deleted"`},
		{name: "deleting", edit: snapshotCaseDeleting, directory: unavailable, preview: invalid, names: `"deleted"`},
		{name: "disabled", edit: snapshotCaseDisabled, directory: unavailable, preview: unavailable, names: `"disabled"`},
	}
	for _, w := range snapshotCaseWithheld {
		cases = append(cases, directorySituationCase{
			name: string(w.reason), edit: w.edit, directory: unavailable, preview: unavailable, names: `"` + string(w.reason) + `"`,
		})
	}
	cases = append(cases,
		directorySituationCase{name: "tenant disabled", tenant: "disabled"},
		directorySituationCase{name: "tenant disabled invalid", tenant: "disabled", edit: snapshotCaseInvalid},
		directorySituationCase{name: "invalid", edit: snapshotCaseInvalid, renewed: true},
		directorySituationCase{
			name: "empty", edit: func(row *credentialRow, _ *useRow) { row.State = string(credential.StateEmpty) },
		},
		directorySituationCase{name: "valid", renewed: true},
	)
	for _, c := range cases {
		for _, caller := range directoryCaseCallers {
			t.Run(c.name+"/"+caller.name, func(t *testing.T) {
				forEachEngine(t, func(t *testing.T, e engine) {
					tm, ctx, logs := newDirectoryCaseManager(t, e)
					row, use := directoryCaseCredential(t, "c-1"), valueCaseUse(t, "a", "c-1", 0)
					if c.edit != nil {
						c.edit(row, use)
					}
					rows := []any{use}
					if !c.noRow {
						rows = append(rows, row)
					}
					valueCaseSeed(t, tm, rows...)
					valueCaseSetTenant(t, tm, c.tenant)

					ref, err := directoryCaseCall(t, tm, ctx, caller.preview)
					valueCaseNoSecret(t, err, logs)
					want := c.directory
					if caller.preview {
						want = c.preview
					}
					if want != nil {
						if !errors.Is(err, want) || (errors.Is(want, credential.ErrUnavailable) && !strings.Contains(err.Error(), c.names)) {
							t.Fatalf("%s = %v, want an error wrapping %v that names %s", caller.name, err, want, c.names)
						}
						directoryCaseUntouched(t, tm)
						return
					}
					if err != nil {
						t.Fatalf("%s = %v, want the location", caller.name, err)
					}
					if ref != directoryCaseRef("c-1") {
						t.Errorf("%s = %+v, want %+v", caller.name, ref, directoryCaseRef("c-1"))
					}
					directoryCaseWantRenewed(t, tm, c.renewed)
				})
			})
		}
	}
}

// TestDirectoryRefreshesBeforeEnsure checks that each directory is refreshed
// before its location is ensured, alias by alias for Preview.
func TestDirectoryRefreshesBeforeEnsure(t *testing.T) {
	cases := []struct {
		name string
		call func(tm *testManager, ctx context.Context) error
		want []string
	}{
		{
			name: "Directory",
			call: func(tm *testManager, ctx context.Context) error {
				_, err := tm.m.Directory(ctx, valueCaseHolder, "a")
				return err
			},
			want: []string{"renew c-1", "ensure c-1"},
		},
		{
			name: "Preview",
			call: func(tm *testManager, ctx context.Context) error {
				_, err := tm.m.Preview(ctx, directoryCaseOptions(), map[string]credential.Use{
					"a": {Credential: "c-1"},
					"b": {Credential: "c-2"},
				})
				return err
			},
			want: []string{"renew c-1", "ensure c-1", "renew c-2", "ensure c-2"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				tm, ctx, _ := newDirectoryCaseManager(t, e)
				valueCaseSeed(t, tm, directoryCaseCredential(t, "c-1"), directoryCaseCredential(t, "c-2"),
					valueCaseUse(t, "a", "c-1", 0))
				var mu sync.Mutex
				var order []string
				note := func(step string) {
					mu.Lock()
					defer mu.Unlock()
					order = append(order, step)
				}
				tm.renewer.renewFn = func(_ context.Context, target renewTarget, _ renewMode) error {
					note("renew " + target.credentialID)
					return nil
				}
				tm.dirs.ensureFn = func(_ context.Context, tenantID, id string) (string, error) {
					note("ensure " + id)
					return directoryCasePath(tenantID, id), nil
				}

				if err := c.call(tm, ctx); err != nil {
					t.Fatalf("%s = %v, want the location", c.name, err)
				}
				mu.Lock()
				defer mu.Unlock()
				if !reflect.DeepEqual(order, c.want) {
					t.Fatalf("calls = %v, want %v", order, c.want)
				}
			})
		})
	}
}

// TestDirectoryReturnsPathWhenRefreshFails checks that Directory and Preview
// hand out the location when the refresh fails or is not waited for.
func TestDirectoryReturnsPathWhenRefreshFails(t *testing.T) {
	for _, failure := range []string{"transient", "upstream", "bad-params"} {
		for _, caller := range directoryCaseCallers {
			t.Run(failure+"/"+caller.name, func(t *testing.T) {
				forEachEngine(t, func(t *testing.T, e engine) {
					tm, ctx, logs := newDirectoryCaseManager(t, e)
					valueCaseSeed(t, tm, directoryCaseCredential(t, "c-1"), valueCaseUse(t, "a", "c-1", 0))
					tm.renewer.renewFn = func(context.Context, renewTarget, renewMode) error { return valueCaseErrOf(failure) }

					ref, err := directoryCaseCall(t, tm, ctx, caller.preview)
					valueCaseNoSecret(t, err, logs)
					if err != nil {
						t.Fatalf("%s = %v, want the location", caller.name, err)
					}
					if ref != directoryCaseRef("c-1") {
						t.Errorf("%s = %+v, want %+v", caller.name, ref, directoryCaseRef("c-1"))
					}
					directoryCaseWantRenewed(t, tm, true)
				})
			})
		}
	}
}

// TestDirectoryEnsureFailure checks that Directory and Preview answer the
// failure to ensure the directory, wrapped and without a sentinel.
func TestDirectoryEnsureFailure(t *testing.T) {
	ensureErr := errors.New("the directory could not be rebuilt")
	for _, caller := range directoryCaseCallers {
		t.Run(caller.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				tm, ctx, logs := newDirectoryCaseManager(t, e)
				valueCaseSeed(t, tm, directoryCaseCredential(t, "c-1"), valueCaseUse(t, "a", "c-1", 0))
				tm.dirs.ensureFn = func(context.Context, string, string) (string, error) { return "", ensureErr }

				ref, err := directoryCaseCall(t, tm, ctx, caller.preview)
				valueCaseNoSecret(t, err, logs)
				if !errors.Is(err, ensureErr) || errors.Is(err, credential.ErrUnavailable) {
					t.Fatalf("%s = %v, want an error wrapping only %v", caller.name, err, ensureErr)
				}
				if ref != (credential.DirRef{}) {
					t.Errorf("%s returned %+v with the error, want no reference", caller.name, ref)
				}
			})
		})
	}
}

// directoryCaseMixed seeds a static value credential c-v, a directory
// credential c-d and a signing credential c-s in valueCaseTenant, the holder
// row of another holder and a revocation row, and returns the uses of a
// Preview that names all three credentials.
func directoryCaseMixed(t *testing.T, tm *testManager) map[string]credential.Use {
	t.Helper()
	static := valueCaseCredential("c-v", "static", credential.FormValue)
	static.Fields = valueCaseEncoded(t, valueCaseToken())
	useSeed(t, tm,
		static,
		directoryCaseCredential(t, "c-d"),
		valueCaseCredential("c-s", "signing", credential.FormSigning),
		&holderRow{TenantID: valueCaseTenant, Kind: "agent", ID: "other", Sequence: 3},
		&revocationRow{
			TenantID: valueCaseTenant, ID: "r-1", CredentialID: "c-v", HolderKind: "agent", HolderID: "other",
			Alias: "x", Kind: "static", Value: valueCaseEncoded(t, valueCaseToken()), ValueExpiresAt: new(valueCaseLive),
		},
	)
	return map[string]credential.Use{
		"v": {Credential: "c-v"},
		"d": {Credential: "c-d"},
		"s": {Credential: "c-s"},
	}
}

// directoryCaseTables reads every row of the credential, holder, use and
// revocation tables of every tenant.
func directoryCaseTables(t *testing.T, tm *testManager) []any {
	t.Helper()
	var (
		credentials []credentialRow
		holders     []holderRow
		uses        []useRow
		revocations []revocationRow
	)
	read := tm.m.db.WithContext(tm.seeded(t))
	for _, q := range []struct {
		dest  any
		order string
	}{
		{&credentials, "tenant_id, id"},
		{&holders, "tenant_id, kind, id"},
		{&uses, "tenant_id, holder_kind, holder_id, alias"},
		{&revocations, "tenant_id, id"},
	} {
		if err := read.Order(q.order).Find(q.dest).Error; err != nil {
			t.Fatalf("reading %T: %v", q.dest, err)
		}
	}
	return []any{credentials, holders, uses, revocations}
}

// TestPreviewWritesNothing checks that Preview leaves the credential, holder,
// use and revocation tables as they were, and creates no holder.
func TestPreviewWritesNothing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newDirectoryCaseManager(t, e)
		uses := directoryCaseMixed(t, tm)
		before := directoryCaseTables(t, tm)

		if _, err := tm.m.Preview(ctx, directoryCaseOptions(), uses); err != nil {
			t.Fatalf("Preview = %v, want the locations", err)
		}
		if after := directoryCaseTables(t, tm); !reflect.DeepEqual(after, before) {
			t.Fatalf("the tables after Preview = %+v, want %+v", after, before)
		}
	})
}

// TestPreviewRejectsMissingOrDeleting checks that Preview answers
// ErrInvalidUse for a credential that does not exist, exists only in another
// tenant or is being deleted, before refreshing or ensuring anything.
func TestPreviewRejectsMissingOrDeleting(t *testing.T) {
	cases := []struct {
		name string
		seed func(t *testing.T, tm *testManager)
	}{
		{"missing", func(*testing.T, *testManager) {}},
		{"other tenant", func(t *testing.T, tm *testManager) {
			row := directoryCaseCredential(t, "c-1")
			row.TenantID = tenant.ID(holdValidationOther)
			useSeed(t, tm, row)
		}},
		{"deleting", func(t *testing.T, tm *testManager) {
			row := directoryCaseCredential(t, "c-1")
			row.Deleting = true
			useSeed(t, tm, row)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				tm, ctx, _ := newDirectoryCaseManager(t, e)
				useSeed(t, tm, directoryCaseCredential(t, "c-2"))
				c.seed(t, tm)

				refs, err := tm.m.Preview(ctx, directoryCaseOptions(), map[string]credential.Use{
					"a": {Credential: "c-1"},
					"b": {Credential: "c-2"},
				})
				if !errors.Is(err, credential.ErrInvalidUse) {
					t.Fatalf("Preview = %+v, %v, want an error wrapping %v", refs, err, credential.ErrInvalidUse)
				}
				directoryCaseUntouched(t, tm)
			})
		})
	}
}

// TestPreviewOmitsValueAndSigningAliases checks that Preview returns the
// locations of the directory aliases only, and that a Preview without a
// directory alias returns none without needing the directory root.
func TestPreviewOmitsValueAndSigningAliases(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx, _ := newDirectoryCaseManager(t, e)
		uses := directoryCaseMixed(t, tm)

		refs, err := tm.m.Preview(ctx, directoryCaseOptions(), uses)
		if err != nil {
			t.Fatalf("Preview = %v, want the locations", err)
		}
		if want := map[string]credential.DirRef{"d": directoryCaseRef("c-d")}; !reflect.DeepEqual(refs, want) {
			t.Fatalf("Preview = %+v, want %+v", refs, want)
		}

		tm.dirs.rootMountedFn = nil
		before := tm.dirs.ensureCalls.count()
		delete(uses, "d")
		refs, err = tm.m.Preview(ctx, credential.HoldOptions{}, uses)
		if err != nil || len(refs) != 0 {
			t.Fatalf("Preview without a directory alias = %+v, %v, want no location and nil", refs, err)
		}
		if n := tm.dirs.ensureCalls.count(); n != before {
			t.Errorf("Preview without a directory alias called ensure %d times, want none", n-before)
		}
	})
}

// TestPreviewThenDeleteThenHoldRejected checks that a credential deleted or
// being deleted after a Preview that named it makes the Hold that follows
// answer ErrInvalidUse and create no holder.
func TestPreviewThenDeleteThenHoldRejected(t *testing.T) {
	cases := []struct {
		name   string
		remove func(t *testing.T, tm *testManager) error
	}{
		{"deleted", func(t *testing.T, tm *testManager) error {
			return tm.m.db.WithContext(tm.seeded(t)).
				Where("tenant_id = ? AND id = ?", holdCaseTenant, "c-d").Delete(&credentialRow{}).Error
		}},
		{"deleting", func(t *testing.T, tm *testManager) error {
			return tm.m.db.WithContext(tm.seeded(t)).Model(&credentialRow{}).
				Where("tenant_id = ? AND id = ?", holdCaseTenant, "c-d").Update("deleting", true).Error
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forEachEngine(t, func(t *testing.T, e engine) {
				tm, ctx := newHoldCaseManager(t, e)
				tm.dirs.rootMountedFn = func(context.Context) bool { return true }
				tm.dirs.ensureFn = func(_ context.Context, tenantID, id string) (string, error) {
					return directoryCasePath(tenantID, id), nil
				}
				useSeed(t, tm, holdCaseCredential("c-d", "dir", credential.FormDirectory, 1))
				uses := map[string]credential.Use{"d": {Credential: "c-d"}}

				refs, err := tm.m.Preview(ctx, directoryCaseOptions(), uses)
				if err != nil || len(refs) != 1 {
					t.Fatalf("Preview = %+v, %v, want the location of d", refs, err)
				}
				if err = c.remove(t, tm); err != nil {
					t.Fatalf("removing the credential: %v", err)
				}

				if err = tm.m.Hold(ctx, holdCaseHolder, directoryCaseOptions(), uses); !errors.Is(err, credential.ErrInvalidUse) {
					t.Fatalf("Hold after the credential was %s = %v, want an error wrapping %v", c.name, err, credential.ErrInvalidUse)
				}
				if _, ok := holdCaseReadHolder(t, tm, holdCaseHolder); ok {
					t.Errorf("the rejected Hold created holder %s/%s", holdCaseHolder.Kind, holdCaseHolder.ID)
				}
			})
		})
	}
}
