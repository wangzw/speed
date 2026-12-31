package delivery

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// TestAliasInfoSkipsMissingCredential checks that aliasInfo leaves out an
// alias whose credential is not found, so the plan check does not judge its
// form or fields, and returns any other error of Get or Kinds as it is.
func TestAliasInfoSkipsMissingCredential(t *testing.T) {
	td := newTestDeliveries(t, engines[0])
	scriptPlanCredentials(td.creds)
	ctx := td.enter(t, "tenant-one")

	uses := planUses()
	uses["gone"] = credential.Use{Credential: "cred-gone"}
	got, err := td.d.aliasInfo(ctx, uses)
	if err != nil {
		t.Fatalf("aliasInfo: %v", err)
	}
	if want := planAliasCreds(); !reflect.DeepEqual(got, want) {
		t.Errorf("aliasInfo = %+v, want %+v without the alias gone", got, want)
	}
	p := withItems(validPlan(),
		envItem("GONE", marked("${gone.anything}")),
		agentHelper("/bin/gone-agent", "/run/gone.sock", "${gone.key}"),
	)
	p.Use = uses
	if err = validatePlan(p, got); err != nil {
		t.Errorf("a plan whose alias names a credential that was not found: err = %v, want it accepted", err)
	}

	for _, failure := range []error{errFake, credential.ErrUnavailable} {
		td.creds.getFn = func(_ context.Context, id string) (credential.Credential, error) {
			if id == planFreeID {
				return credential.Credential{}, failure
			}
			return credential.Credential{ID: id, Form: credential.FormValue}, nil
		}
		if got, err = td.d.aliasInfo(ctx, uses); got != nil || err == nil || err.Error() != failure.Error() {
			t.Errorf("aliasInfo when Get answers %v = %+v, %v, want nil and the error as it is", failure, got, err)
		}
	}
	td.creds.getFn = nil

	td.creds.kindsFn = func(context.Context) ([]credential.KindInfo, error) { return nil, errFake }
	if got, err = td.d.aliasInfo(ctx, uses); got != nil || err == nil || err.Error() != errFake.Error() {
		t.Errorf("aliasInfo when Kinds fails = %+v, %v, want nil and the error as it is", got, err)
	}
}

// TestAliasInfoLooksUpEachCredentialOnce checks that aliasInfo calls Get once
// per distinct credential and Kinds at most once, and neither when no
// credential is found.
func TestAliasInfoLooksUpEachCredentialOnce(t *testing.T) {
	td := newTestDeliveries(t, engines[0])
	scriptPlanCredentials(td.creds)
	ctx := td.enter(t, "tenant-one")

	uses := map[string]credential.Use{
		"a": {Credential: planTokenID},
		"b": {Credential: planTokenID},
		"c": {Credential: planFreeID},
		"d": {Credential: planTokenID, Params: map[string]string{"scope": "other"}},
	}
	got, err := td.d.aliasInfo(ctx, uses)
	if err != nil {
		t.Fatalf("aliasInfo: %v", err)
	}
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, []string{"a", "b", "c", "d"}) {
		t.Errorf("aliasInfo resolved %v, want a, b, c and d", keys)
	}
	if got["d"].form != credential.FormValue || got["d"].kind == nil || got["d"].kind.Name != "token" {
		t.Errorf("aliasInfo for d = %+v, want the token kind", got["d"])
	}
	if calls := td.creds.getCalls.all(); !slices.Equal(calls, []string{planTokenID, planFreeID}) {
		t.Errorf("Get calls = %v, want each credential once", calls)
	}
	if n := td.creds.kindsCalls.count(); n != 1 {
		t.Errorf("Kinds was called %d times, want once", n)
	}

	for _, c := range []struct {
		name string
		uses map[string]credential.Use
		gets int
	}{
		{"no uses", nil, 0},
		{"no credential found", map[string]credential.Use{"x": {Credential: "cred-gone"}, "y": {Credential: "cred-gone"}}, 1},
	} {
		before, kindsBefore := td.creds.getCalls.count(), td.creds.kindsCalls.count()
		got, err = td.d.aliasInfo(ctx, c.uses)
		if got != nil || err != nil {
			t.Errorf("%s: aliasInfo = %+v, %v, want nil, nil", c.name, got, err)
		}
		if n := td.creds.getCalls.count() - before; n != c.gets {
			t.Errorf("%s: Get was called %d times, want %d", c.name, n, c.gets)
		}
		if n := td.creds.kindsCalls.count() - kindsBefore; n != 0 {
			t.Errorf("%s: Kinds was called %d times, want never", c.name, n)
		}
	}
}
