package manager

import (
	"context"
	"encoding/base64"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
)

// queryCreate stores a credential of the static kind owned by user, the
// tenant when user is empty, and returns its view.
func queryCreate(t *testing.T, tm *testManager, ctx context.Context, name, user string) credential.Credential {
	t.Helper()
	spec := createStaticSpec(name)
	spec.Owner = credential.Owner{User: user}
	got, err := tm.m.Create(ctx, spec)
	if err != nil {
		t.Fatalf("Create %s: %v", name, err)
	}
	return got
}

// queryExec runs a statement on the credential rows of tenant "acme" for the
// case's setup.
func queryExec(t *testing.T, tm *testManager, id, assignment string, args ...any) {
	t.Helper()
	statement := "UPDATE " + credentialsTable + " SET " + assignment + " WHERE tenant_id = ? AND id = ?"
	if err := tm.database.session(t).Exec(statement, append(args, "acme", id)...).Error; err != nil {
		t.Fatalf("setting %s on %s: %v", assignment, id, err)
	}
}

// queryUse stores a use of the credential by the holder under alias.
func queryUse(t *testing.T, tm *testManager, h credential.Holder, alias, credentialID string, deleted bool) {
	t.Helper()
	row := tablesUseRow(t)
	row.TenantID, row.HolderKind, row.HolderID, row.Alias = "acme", h.Kind, h.ID, alias
	row.CredentialID, row.CredentialDeleted = credentialID, deleted
	tablesMustCreate(t, tm.database, "the use "+alias+" of "+h.ID, &row)
}

// queryNames lists the names of the credentials in order.
func queryNames(list []credential.Credential) []string {
	names := make([]string, 0, len(list))
	for _, c := range list {
		names = append(names, c.Name)
	}
	return names
}

// TestGetReturnsNoSecrets checks that the views of Get and List carry the
// registrant, the instants, the last error and the invalid reason of a row
// that has them, and none of the three encrypted columns.
func TestGetReturnsNoSecrets(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		row := tablesCredentialRow(t, "acme", "full", "alice", "full-row")
		row.Kind, row.Provider = createKindStatic, ""
		row.Disabled, row.AccountDisabled, row.MembershipSuspended, row.Deleting = false, false, false, false
		row.State, row.InvalidReason = string(credential.StateInvalid), "the token was revoked"
		tablesMustCreate(t, tm.database, "the full row", &row)

		got, err := tm.m.Get(ctx, "full")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		listed, err := tm.m.List(ctx, credential.ListQuery{})
		if err != nil || len(listed) != 1 {
			t.Fatalf("List = %+v, %v; want the one credential", listed, err)
		}
		if !reflect.DeepEqual(listed[0], got) {
			t.Errorf("List shows %+v, Get shows %+v", listed[0], got)
		}
		want := row.view("")
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Get returned %+v, want %+v", got, want)
		}
		if got.CreatedBy != "admin" || got.CreatedAt.UnixMilli() != tablesNow || got.UpdatedAt.UnixMilli() != tablesNow+1 ||
			got.RenewedAt == nil || got.RenewedAt.UnixMilli() != tablesNow+6 || got.LastError != "upstream" ||
			got.InvalidReason != "the token was revoked" || got.State != credential.StateInvalid {
			t.Errorf("Get returned %+v, which lacks a column the row has", got)
		}
		for _, secret := range []string{tablesSecretField, tablesSecretValue, tablesSecretFile} {
			for _, plain := range []string{secret, base64.StdEncoding.EncodeToString([]byte(secret))} {
				if strings.Contains(fmt.Sprintf("%+v", got), plain) {
					t.Errorf("the view %+v carries %q", got, plain)
				}
			}
		}
	})
}

// TestGetOtherTenantNotFound checks that a credential is invisible to every
// read of another tenant and that an ID nobody holds answers ErrNotFound.
func TestGetOtherTenantNotFound(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		acme := tm.enter(t, "acme")
		globex := tm.enter(t, "globex")
		mine := queryCreate(t, tm, acme, "mine", "")
		theirs, err := tm.m.Create(globex, createStaticSpec("theirs"))
		if err != nil {
			t.Fatal(err)
		}

		got, err := tm.m.Get(acme, mine.ID)
		if err != nil || got.ID != mine.ID {
			t.Errorf("Get of its own credential = %+v, %v", got, err)
		}
		_, err = tm.m.Get(globex, mine.ID)
		createExpect(t, "Get of acme's credential from globex", err, credential.ErrNotFound)
		_, err = tm.m.Holders(globex, mine.ID)
		createExpect(t, "Holders of acme's credential from globex", err, credential.ErrNotFound)
		_, err = tm.m.Get(acme, "no-such-credential")
		createExpect(t, "Get of an ID nobody holds", err, credential.ErrNotFound)
		_, err = tm.m.Holders(acme, "no-such-credential")
		createExpect(t, "Holders of an ID nobody holds", err, credential.ErrNotFound)

		for ctx, wantID := range map[context.Context]string{acme: mine.ID, globex: theirs.ID} {
			listed, listErr := tm.m.List(ctx, credential.ListQuery{})
			if listErr != nil || len(listed) != 1 || listed[0].ID != wantID {
				t.Errorf("List = %+v, %v; want only %s", listed, listErr, wantID)
			}
		}
	})
}

// TestGetReportsUnavailable checks that each of the five reasons a credential
// cannot be handed out is read from the row when it is asked for, that Get and
// List agree and that the first reason that holds wins.
func TestGetReportsUnavailable(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		cases := []struct {
			name       string
			assignment string
			args       []any
			want       credential.Unavailable
		}{
			{"disabled", "disabled = ?", []any{true}, credential.UnavailableDisabled},
			{"account disabled", "account_disabled = ?", []any{true}, credential.UnavailableAccountDisabled},
			{"membership suspended", "membership_suspended = ?", []any{true}, credential.UnavailableMembershipSuspended},
			{"kind missing", "kind = ?", []any{"query-gone"}, credential.UnavailableKindMissing},
			{"provider missing", "provider = ?", []any{"nowhere"}, credential.UnavailableProviderMissing},
			{"none", "version = ?", []any{1}, ""},
			{
				"all five at once", "disabled = ?, account_disabled = ?, membership_suspended = ?, kind = ?, provider = ?",
				[]any{true, true, true, "query-gone", "nowhere"},
				credential.UnavailableDisabled,
			},
			{
				"all but disabled", "account_disabled = ?, membership_suspended = ?, kind = ?, provider = ?",
				[]any{true, true, "query-gone", "nowhere"},
				credential.UnavailableAccountDisabled,
			},
			{
				"kind and provider", "kind = ?, provider = ?",
				[]any{"query-gone", "nowhere"},
				credential.UnavailableKindMissing,
			},
		}
		ids := make(map[string]string, len(cases))
		for _, c := range cases {
			made := queryCreate(t, tm, ctx, c.name, "")
			ids[c.name] = made.ID
			queryExec(t, tm, made.ID, c.assignment, c.args...)
		}
		listed, err := tm.m.List(ctx, credential.ListQuery{})
		if err != nil || len(listed) != len(cases) {
			t.Fatalf("List = %d credentials, %v; want %d", len(listed), err, len(cases))
		}
		for _, c := range cases {
			got, getErr := tm.m.Get(ctx, ids[c.name])
			if getErr != nil {
				t.Errorf("%s: Get: %v", c.name, getErr)
				continue
			}
			if got.Unavailable != c.want {
				t.Errorf("%s: Get reports %q, want %q", c.name, got.Unavailable, c.want)
			}
			at := slices.IndexFunc(listed, func(l credential.Credential) bool { return l.ID == ids[c.name] })
			if at < 0 || listed[at].Unavailable != c.want {
				t.Errorf("%s: List reports %+v, want %q", c.name, listed[at], c.want)
			}
		}
	})
}

// TestGetShowsProviderMissing checks that a signing credential whose kind does
// not find what it depends on in the configuration of the manager reading it
// is shown as provider-missing by Get and List, that nothing of it is written
// to the row, and that a manager whose configuration has it shows the same row
// available.
func TestGetShowsProviderMissing(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		configured := func(agents map[string]any) testOption {
			return withConfig(config{
				directoryRoot: "/srv/credential-roots",
				kinds:         map[string]kindConfig{createKindSigning: {tree: map[string]any{"agents": agents}}},
			})
		}
		available := func(_ context.Context, s credential.Support, _ map[string][]byte) (credential.Reason, bool) {
			if _, permitted := s.Config("agents.build.socket"); !permitted {
				return "the agent build is not configured", false
			}
			return "", true
		}
		tm, kinds := createManager(t, e,
			configured(map[string]any{"build": map[string]any{"socket": "/run/agents/build.sock"}}))
		kinds.signer.availableFn = available
		without, withoutKinds := createManager(t, e, configured(map[string]any{}), withDatabase(tm.database))
		withoutKinds.signer.availableFn = available
		ctx := tm.enter(t, "acme")
		made, err := tm.m.Create(ctx, credential.Spec{
			Name: "sign", Kind: createKindSigning, Fields: map[string][]byte{"private_key": []byte(createSecret)},
		})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		before, found := createRow(t, tm, "acme", made.ID)
		if !found {
			t.Fatalf("Create stored no row for %s", made.ID)
		}
		show := func(when string, m *manager, want credential.Unavailable) {
			t.Helper()
			got, getErr := m.Get(ctx, made.ID)
			if getErr != nil {
				t.Fatalf("%s: Get: %v", when, getErr)
			}
			if got.Unavailable != want || got.State != credential.StateValid {
				t.Errorf("%s: Get shows state %q and reason %q, want state %q and reason %q",
					when, got.State, got.Unavailable, credential.StateValid, want)
			}
			listed, listErr := m.List(ctx, credential.ListQuery{})
			if listErr != nil || len(listed) != 1 || listed[0].Unavailable != want || listed[0].State != credential.StateValid {
				t.Errorf("%s: List = %+v, %v; want the credential with reason %q", when, listed, listErr, want)
			}
		}

		show("by the manager whose configuration has the agent", tm.m, "")
		show("by a manager whose configuration has no such agent", without.m, credential.UnavailableProviderMissing)
		after, found := createRow(t, tm, "acme", made.ID)
		if !found || !reflect.DeepEqual(after, before) {
			t.Errorf("reading the credential changed its row from %+v to %+v", before, after)
		}
		if text := fmt.Sprintf("%+v", after); strings.Contains(text, string(credential.UnavailableProviderMissing)) {
			t.Errorf("the row %s keeps the reason", text)
		}
		show("by the manager whose configuration has the agent again", tm.m, "")
	})
}

// TestGetAndListHideDeleting checks that a credential whose deletion has been
// accepted is gone for Get, List and Holders.
func TestGetAndListHideDeleting(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		gone := queryCreate(t, tm, ctx, "gone", "")
		kept := queryCreate(t, tm, ctx, "kept", "")
		queryUse(t, tm, credential.Holder{Kind: "agent", ID: "a1"}, "key", gone.ID, false)
		queryExec(t, tm, gone.ID, "deleting = ?", true)

		_, err := tm.m.Get(ctx, gone.ID)
		createExpect(t, "Get of a credential being deleted", err, credential.ErrNotFound)
		_, err = tm.m.Holders(ctx, gone.ID)
		createExpect(t, "Holders of a credential being deleted", err, credential.ErrNotFound)
		listed, err := tm.m.List(ctx, credential.ListQuery{})
		if err != nil || !slices.Equal(queryNames(listed), []string{"kept"}) {
			t.Errorf("List = %v, %v; want only kept", queryNames(listed), err)
		}
		if got, err := tm.m.Get(ctx, kept.ID); err != nil || got.ID != kept.ID {
			t.Errorf("Get of the other credential = %+v, %v", got, err)
		}
	})
}

// TestListFiltersAndOrders checks the owner and kind filters and the order
// by owner and then name, and that List shows what Get shows.
func TestListFiltersAndOrders(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		for _, c := range []struct{ name, user string }{
			{"tb", ""}, {"ta", ""}, {"uz", "alice"}, {"um", "alice"}, {"uk", "bob"},
		} {
			queryCreate(t, tm, ctx, c.name, c.user)
		}
		_, err := tm.m.Create(ctx, credential.Spec{
			Name: "tf", Kind: createKindFree, Fields: map[string][]byte{"any": []byte("x")},
		})
		if err != nil {
			t.Fatal(err)
		}
		alice, tenantLevel := credential.Owner{User: "alice"}, credential.Owner{}
		cases := []struct {
			name  string
			query credential.ListQuery
			want  []string
		}{
			{"any owner", credential.ListQuery{}, []string{"ta", "tb", "tf", "um", "uz", "uk"}},
			{"the tenant", credential.ListQuery{Owner: &tenantLevel}, []string{"ta", "tb", "tf"}},
			{"one user", credential.ListQuery{Owner: &alice}, []string{"um", "uz"}},
			{"one kind", credential.ListQuery{Kind: createKindFree}, []string{"tf"}},
			{"a kind of one owner", credential.ListQuery{Owner: &alice, Kind: createKindStatic}, []string{"um", "uz"}},
			{"an owner without that kind", credential.ListQuery{Owner: &alice, Kind: createKindFree}, nil},
			{"an unknown user", credential.ListQuery{Owner: &credential.Owner{User: "carol"}}, nil},
		}
		for _, c := range cases {
			for range 2 {
				listed, listErr := tm.m.List(ctx, c.query)
				if listErr != nil {
					t.Fatalf("%s: List: %v", c.name, listErr)
				}
				if got := queryNames(listed); !slices.Equal(got, c.want) {
					t.Errorf("%s: List = %v, want %v", c.name, got, c.want)
				}
				if listed == nil {
					t.Errorf("%s: List answered nil, want an empty list", c.name)
				}
				for _, l := range listed {
					got, getErr := tm.m.Get(ctx, l.ID)
					if getErr != nil || !reflect.DeepEqual(got, l) {
						t.Errorf("%s: List shows %+v, Get shows %+v, %v", c.name, l, got, getErr)
					}
				}
			}
		}
	})
}

// TestKindsListsEnabledKinds checks that Kinds lists the kinds of the enabled
// modules by name with what a caller needs to build a form, and that changing
// what it returns changes nothing in the registry.
func TestKindsListsEnabledKinds(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		declare := func(module, name string, k credential.Kind) core.Resource[credential.Kind] {
			k.Name = name
			return core.Resource[credential.Kind]{Module: module, Value: k}
		}
		declared := []core.Resource[credential.Kind]{
			declare("query.beta", "query-beta", credential.Kind{
				Form: credential.FormValue, Inputs: []string{"token"}, OptionalInputs: []string{"endpoint"},
				Outputs: []string{"access_token"}, Renewer: newSharedRenewer(),
			}),
			declare("query.alpha", "query-alpha", credential.Kind{Form: credential.FormValue, FreeForm: true}),
			declare("query.off", "query-off", credential.Kind{Form: credential.FormValue, FreeForm: true}),
			declare("query.alpha", "query-auth", credential.Kind{
				Form: credential.FormValue, Auth: true, Outputs: []string{"access_token"}, Renewer: newSharedRenewer(),
			}),
			declare("query.beta", "query-dir", credential.Kind{
				Form: credential.FormDirectory, FreeForm: true, Dir: newTestDirKind(),
			}),
			declare("query.beta", "query-sign", credential.Kind{
				Form: credential.FormSigning, Inputs: []string{"key"}, Signer: newTestSigner(),
			}),
		}
		enabled := enabledKinds(declared, func(module string) bool { return module == "query.off" })
		tm := newTestManager(t, e, withKinds(enabled...))
		ctx := tm.enter(t, "acme")

		got, err := tm.m.Kinds(ctx)
		if err != nil {
			t.Fatalf("Kinds: %v", err)
		}
		want := []credential.KindInfo{
			{Name: "query-alpha", Form: credential.FormValue, FreeForm: true},
			{Name: "query-auth", Form: credential.FormValue, Auth: true, Outputs: []string{"access_token"}},
			{Name: "query-beta", Form: credential.FormValue, Inputs: []string{"token"}, OptionalInputs: []string{"endpoint"}, Outputs: []string{"access_token"}},
			{Name: "query-dir", Form: credential.FormDirectory, FreeForm: true},
			{Name: "query-sign", Form: credential.FormSigning, Inputs: []string{"key"}},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Kinds = %+v, want %+v", got, want)
		}

		for i := range got {
			got[i].Name = "changed"
			for _, list := range [][]string{got[i].Inputs, got[i].OptionalInputs, got[i].Outputs} {
				for j := range list {
					list[j] = "changed"
				}
			}
		}
		again, err := tm.m.Kinds(ctx)
		if err != nil || !reflect.DeepEqual(again, want) {
			t.Errorf("Kinds after the result was changed = %+v, %v; want %+v", again, err, want)
		}
		registered, found := tm.m.kinds.lookup("query-beta")
		if !found || !slices.Equal(registered.Inputs, []string{"token"}) ||
			!slices.Equal(registered.OptionalInputs, []string{"endpoint"}) || !slices.Equal(registered.Outputs, []string{"access_token"}) {
			t.Errorf("the registry holds %+v after the result was changed", registered)
		}
	})
}

// TestHoldersListsCurrentUsers checks that Holders names each party that uses
// the credential once, by kind and then ID, leaves out a use of a deleted
// credential and answers an empty list, not nil, when nobody uses it.
func TestHoldersListsCurrentUsers(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		ctx := tm.enter(t, "acme")
		shared := queryCreate(t, tm, ctx, "shared", "")
		other := queryCreate(t, tm, ctx, "other", "")
		alone := queryCreate(t, tm, ctx, "alone", "")
		agent, job, later := credential.Holder{Kind: "agent", ID: "a1"}, credential.Holder{Kind: "job", ID: "j1"},
			credential.Holder{Kind: "agent", ID: "a0"}
		queryUse(t, tm, job, "key", shared.ID, false)
		queryUse(t, tm, agent, "key", shared.ID, false)
		queryUse(t, tm, agent, "backup", shared.ID, false)
		queryUse(t, tm, later, "key", other.ID, false)
		queryUse(t, tm, credential.Holder{Kind: "job", ID: "j2"}, "key", shared.ID, true)

		got, err := tm.m.Holders(ctx, shared.ID)
		if want := []credential.Holder{agent, job}; err != nil || !slices.Equal(got, want) {
			t.Errorf("Holders = %v, %v; want %v", got, err, want)
		}
		got, err = tm.m.Holders(ctx, other.ID)
		if want := []credential.Holder{later}; err != nil || !slices.Equal(got, want) {
			t.Errorf("Holders of the other credential = %v, %v; want %v", got, err, want)
		}

		if err = tm.database.session(t).Exec("DELETE FROM "+usesTable+" WHERE tenant_id = ? AND holder_id = ?",
			"acme", agent.ID).Error; err != nil {
			t.Fatal(err)
		}
		got, err = tm.m.Holders(ctx, shared.ID)
		if want := []credential.Holder{job}; err != nil || !slices.Equal(got, want) {
			t.Errorf("Holders after the agent was released = %v, %v; want %v", got, err, want)
		}
		got, err = tm.m.Holders(ctx, alone.ID)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("Holders of an unused credential = %#v, %v; want an empty list", got, err)
		}
		if err = tm.database.session(t).Exec("DELETE FROM "+usesTable+" WHERE tenant_id = ?", "acme").Error; err != nil {
			t.Fatal(err)
		}
		if got, err = tm.m.Holders(ctx, shared.ID); err != nil || got == nil || len(got) != 0 {
			t.Errorf("Holders after every use was released = %#v, %v; want an empty list", got, err)
		}
	})
}

// TestQueryRequiresTenant checks that the four reads answer ErrNotFound for a
// context without a tenant, the cross-tenant one included.
func TestQueryRequiresTenant(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, _ := createManager(t, e)
		made := queryCreate(t, tm, tm.enter(t, "acme"), "x", "")
		for name, ctx := range map[string]context.Context{
			"a bare context":         t.Context(),
			"a cross-tenant context": tm.seeded(t),
		} {
			_, err := tm.m.Get(ctx, made.ID)
			createExpect(t, name+": Get", err, credential.ErrNotFound)
			_, err = tm.m.List(ctx, credential.ListQuery{})
			createExpect(t, name+": List", err, credential.ErrNotFound)
			_, err = tm.m.Kinds(ctx)
			createExpect(t, name+": Kinds", err, credential.ErrNotFound)
			_, err = tm.m.Holders(ctx, made.ID)
			createExpect(t, name+": Holders", err, credential.ErrNotFound)
		}
	})
}
