package delivery

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/vislake/speed/pkg/credential"
)

// Credentials of the directory cases; the folders are directory credentials.
const (
	dirsFolderA = "cred-folder-a"
	dirsFolderB = "cred-folder-b"
)

var dirsUser = &credential.User{UID: 1000, GID: 1001}

// dirsUses maps the aliases a and b to the two folders and tok to a value
// credential that carries planParamsMarker.
func dirsUses() map[string]credential.Use {
	return map[string]credential.Use{
		"a":   {Credential: dirsFolderA},
		"b":   {Credential: dirsFolderB},
		"tok": {Credential: planTokenID, Params: map[string]string{"audience": planParamsMarker}},
	}
}

// dirsPlan returns a plan with the uses above, no items and the given mounts.
func dirsPlan(mounts ...DirMount) Plan {
	return Plan{Use: dirsUses(), Dirs: mounts}
}

// dirsRecorded returns the records of both folders at /mnt/a and /mnt/b.
func dirsRecorded() []dirRecord {
	return []dirRecord{
		{Alias: "a", Credential: dirsFolderA, Target: "/mnt/a", Placed: true},
		{Alias: "b", Credential: dirsFolderB, Target: "/mnt/b", Reason: "place-failed"},
	}
}

// dirsRow returns a plan row that records the identity uid and gid.
func dirsRow(uid, gid int64) planRow { return planRow{RunUID: &uid, RunGID: &gid} }

// wantDirs fails the case unless got is the same list as want; the two nil
// lists and the empty lists are told apart.
func wantDirs(t *testing.T, what string, got, want []dirRecord) {
	t.Helper()
	if (got == nil) != (want == nil) || !slices.Equal(got, want) {
		t.Errorf("%s = %+v, want %+v", what, got, want)
	}
}

// wantEffective runs effectiveDirs and fails the case unless it succeeds.
func wantEffective(t *testing.T, what string, p Plan, recorded []dirRecord, user *credential.User) dirsResult {
	t.Helper()
	res, err := effectiveDirs(p, recorded, user)
	if err != nil {
		t.Fatalf("%s: effectiveDirs: %v", what, err)
	}
	return res
}

// TestEffectiveDirsFirstTime checks that a first plan with Dirs records them as
// they are, none of them placed, and one without Dirs records none.
func TestEffectiveDirsFirstTime(t *testing.T) {
	p := dirsPlan(DirMount{Alias: "a", Target: "/mnt/a"}, DirMount{Alias: "b", Target: "/mnt/b"})
	p.User = dirsUser
	want := []dirRecord{
		{Alias: "a", Credential: dirsFolderA, Target: "/mnt/a"},
		{Alias: "b", Credential: dirsFolderB, Target: "/mnt/b"},
	}
	res := wantEffective(t, "first plan with Dirs", p, nil, nil)
	wantDirs(t, "records", res.records, want)
	wantDirs(t, "added", res.added, want)
	if res.user != dirsUser {
		t.Errorf("user = %+v, want the plan's", res.user)
	}

	p.Dirs = nil
	p.User = nil
	res = wantEffective(t, "first plan without Dirs", p, nil, nil)
	wantDirs(t, "records without Dirs", res.records, nil)
	wantDirs(t, "added without Dirs", res.added, nil)
	if res.user != nil {
		t.Errorf("user without Dirs = %+v, want none", res.user)
	}

	p.Dirs = []DirMount{}
	res = wantEffective(t, "first plan with an empty Dirs", p, nil, nil)
	wantDirs(t, "records with an empty Dirs", res.records, []dirRecord{})
	wantDirs(t, "added with an empty Dirs", res.added, nil)

	p.Dirs = []DirMount{{Alias: "gone", Target: "/mnt/gone"}}
	p.User = dirsUser
	_, err := effectiveDirs(p, nil, nil)
	wantInvalidPlan(t, "a directory alias that is not in Use", err)
}

// TestEffectiveDirsNilKeepsRecorded checks that a nil Dirs keeps the recorded
// directories, lost ones included, and the recorded run identity unless the plan
// gives one.
func TestEffectiveDirsNilKeepsRecorded(t *testing.T) {
	recorded := dirsRecorded()
	recorded[1].Deleted = true
	p := dirsPlan()

	res := wantEffective(t, "nil Dirs", p, recorded, recordedUser(dirsRow(7, 8)))
	wantDirs(t, "records", res.records, recorded)
	wantDirs(t, "added", res.added, nil)
	if want := (credential.User{UID: 7, GID: 8}); res.user == nil || *res.user != want {
		t.Errorf("user = %+v, want the recorded %+v", res.user, want)
	}
	if got, want := dirMounts(res.records), []DirMount{{Alias: "a", Target: "/mnt/a"}, {Alias: "b", Target: "/mnt/b"}}; !slices.Equal(got, want) {
		t.Errorf("dirMounts = %+v, want %+v", got, want)
	}

	p.User = dirsUser
	if res = wantEffective(t, "nil Dirs with a user", p, recorded, recordedUser(dirsRow(7, 8))); res.user != dirsUser {
		t.Errorf("user = %+v, want the plan's to win over the recorded one", res.user)
	}

	if got := recordedUser(planRow{}); got != nil {
		t.Errorf("recordedUser without a recorded identity = %+v, want nil", got)
	}
	uid := int64(5)
	if got := recordedUser(planRow{RunUID: &uid}); got != nil {
		t.Errorf("recordedUser with a uid only = %+v, want nil", got)
	}
	if got := dirMounts(nil); got != nil {
		t.Errorf("dirMounts(nil) = %+v, want nil", got)
	}
}

// TestEffectiveDirsMustMatchRecorded checks that a Dirs given next to recorded
// directories must be the same set, in any order, and that a recorded
// directory under another credential is refused by the pair effectiveDirs and
// holdSet.
func TestEffectiveDirsMustMatchRecorded(t *testing.T) {
	recorded := dirsRecorded()
	a, b := DirMount{Alias: "a", Target: "/mnt/a"}, DirMount{Alias: "b", Target: "/mnt/b"}

	for _, mounts := range [][]DirMount{{a, b}, {b, a}} {
		p := dirsPlan(mounts...)
		res := wantEffective(t, "the recorded set", p, recorded, dirsUser)
		wantDirs(t, "records", res.records, recorded)
		wantDirs(t, "added", res.added, nil)
	}

	for _, c := range []struct {
		name   string
		mounts []DirMount
	}{
		{"one more", []DirMount{a, b, {Alias: "tok", Target: "/mnt/c"}}},
		{"one less", []DirMount{a}},
		{"none", []DirMount{}},
		{"another target", []DirMount{a, {Alias: "b", Target: "/mnt/other"}}},
		{"another alias", []DirMount{a, {Alias: "tok", Target: "/mnt/b"}}},
		{"a repeated mount", []DirMount{a, a}},
	} {
		_, err := effectiveDirs(dirsPlan(c.mounts...), recorded, dirsUser)
		wantInvalidPlan(t, c.name, err)
	}

	p := dirsPlan(a, b)
	p.Use["b"] = credential.Use{Credential: dirsFolderA}
	res := wantEffective(t, "the same mounts under another credential", p, recorded, dirsUser)
	_, err := holdSet(p.Use, res.records)
	wantInvalidPlan(t, "the same alias under another credential", err)
}

// TestEffectiveDirsIgnoresLost checks that the recorded directories whose
// credential is gone are left out of the comparison, and stay recorded.
func TestEffectiveDirsIgnoresLost(t *testing.T) {
	recorded := dirsRecorded()
	recorded[0].Deleted = true
	b := DirMount{Alias: "b", Target: "/mnt/b"}

	res := wantEffective(t, "Dirs without the lost directory", dirsPlan(b), recorded, dirsUser)
	wantDirs(t, "records", res.records, recorded)
	wantDirs(t, "added", res.added, nil)

	_, err := effectiveDirs(dirsPlan(DirMount{Alias: "a", Target: "/mnt/a"}, b), recorded, dirsUser)
	wantInvalidPlan(t, "Dirs that name the lost directory", err)

	recorded[1].Deleted = true
	res = wantEffective(t, "an empty Dirs next to only lost directories", dirsPlan([]DirMount{}...), recorded, dirsUser)
	wantDirs(t, "records", res.records, recorded)
	_, err = effectiveDirs(dirsPlan(b), recorded, dirsUser)
	wantInvalidPlan(t, "Dirs next to only lost directories", err)
}

// TestEffectiveDirsNewSubset checks that added holds exactly the directories the
// plan row did not record: all of them the first time, none after.
func TestEffectiveDirsNewSubset(t *testing.T) {
	p := dirsPlan(DirMount{Alias: "a", Target: "/mnt/a"}, DirMount{Alias: "b", Target: "/mnt/b"})

	res := wantEffective(t, "first plan", p, nil, dirsUser)
	if got := dirMounts(res.added); !slices.Equal(got, p.Dirs) {
		t.Errorf("added mounts = %+v, want %+v", got, p.Dirs)
	}
	for _, rec := range res.added {
		if rec.Placed || rec.Deleted || rec.Reason != "" || rec.Notified {
			t.Errorf("added record %+v, want one that is not placed, lost, failed or notified", rec)
		}
	}
	if len(res.added) != len(res.records) {
		t.Errorf("added %d of %d records the first time, want all", len(res.added), len(res.records))
	}

	res = wantEffective(t, "the same plan again", p, res.records, dirsUser)
	wantDirs(t, "added the second time", res.added, nil)
	res = wantEffective(t, "a nil Dirs", dirsPlan(), res.records, dirsUser)
	wantDirs(t, "added for a nil Dirs", res.added, nil)
}

// TestEffectiveDirsNeedUser checks that directories need a run identity, the
// plan's or the recorded one.
func TestEffectiveDirsNeedUser(t *testing.T) {
	first := dirsPlan(DirMount{Alias: "a", Target: "/mnt/a"})
	_, err := effectiveDirs(first, nil, nil)
	wantInvalidPlan(t, "first Dirs without a user", err)

	res := wantEffective(t, "first Dirs with a recorded user", first, nil, recordedUser(dirsRow(3, 4)))
	if want := (credential.User{UID: 3, GID: 4}); res.user == nil || *res.user != want {
		t.Errorf("user = %+v, want the recorded %+v", res.user, want)
	}

	_, err = effectiveDirs(dirsPlan(), dirsRecorded(), nil)
	wantInvalidPlan(t, "recorded directories without any user", err)

	lost := dirsRecorded()
	lost[0].Deleted, lost[1].Deleted = true, true
	_, err = effectiveDirs(dirsPlan(), lost, nil)
	wantInvalidPlan(t, "only lost directories without any user", err)

	res = wantEffective(t, "recorded directories with the recorded user", dirsPlan(), dirsRecorded(), recordedUser(dirsRow(3, 4)))
	if res.user == nil || res.user.UID != 3 || res.user.GID != 4 {
		t.Errorf("user = %+v, want the recorded identity kept", res.user)
	}
}

// TestHoldSetKeepsDirAliases checks that the set to hold holds the alias of
// every recorded directory next to the plan's own uses, lost ones too, and that
// the plan's own entry of an alias wins.
func TestHoldSetKeepsDirAliases(t *testing.T) {
	recorded := dirsRecorded()
	recorded[1].Deleted = true
	use := map[string]credential.Use{"tok": dirsUses()["tok"]}

	set, err := holdSet(use, recorded)
	if err != nil {
		t.Fatalf("holdSet: %v", err)
	}
	if len(set) != 3 || set["tok"].Credential != planTokenID || set["tok"].Params["audience"] != planParamsMarker {
		t.Errorf("holdSet = %+v, want tok with its params kept", set)
	}
	if got := set["a"]; got.Credential != dirsFolderA || got.Params != nil || got.RenewBefore != 0 {
		t.Errorf("alias a = %+v, want the credential only", got)
	}
	if got := set["b"]; got.Credential != dirsFolderB {
		t.Errorf("alias b of the lost directory = %+v, want it held too", got)
	}
	if len(use) != 1 {
		t.Errorf("holdSet changed its use argument to %+v", use)
	}

	set, err = holdSet(nil, recorded)
	if err != nil || len(set) != 2 || set["a"].Credential != dirsFolderA || set["b"].Credential != dirsFolderB {
		t.Errorf("holdSet with no uses = %+v, %v, want the directory aliases only", set, err)
	}

	own := map[string]credential.Use{"a": {Credential: dirsFolderA, Params: map[string]string{"k": "v"}, RenewBefore: 0.5}}
	set, err = holdSet(own, recorded)
	if err != nil || set["a"].RenewBefore != 0.5 || set["a"].Params["k"] != "v" {
		t.Errorf("holdSet with an own entry = %+v, %v, want the plan's entry of a", set, err)
	}

	set, err = holdSet(nil, nil)
	if err != nil || set == nil || len(set) != 0 {
		t.Errorf("holdSet of nothing = %+v, %v, want an empty set", set, err)
	}
}

// TestHoldSetAliasClash checks that an alias the plan and a record both have
// must name one credential.
func TestHoldSetAliasClash(t *testing.T) {
	use := map[string]credential.Use{"a": {Credential: dirsFolderB, Params: map[string]string{"k": planParamsMarker}}}
	set, err := holdSet(use, dirsRecorded())
	wantInvalidPlan(t, "an alias under two credentials", err)
	if set != nil {
		t.Errorf("holdSet = %+v on a clash, want no set", set)
	}
}

// TestMarkLostDirs checks that exactly the directories whose alias the core
// reports as deleted are marked lost, the records handed in are left alone, and
// an error of the core other than not found is returned as it is.
func TestMarkLostDirs(t *testing.T) {
	td := newTestDeliveries(t, engines[0])
	ctx := td.enter(t, "tenant-one")
	state := func(alias string, outcome credential.Outcome, reason credential.Reason) {
		td.uses.setAlias("tenant-one", fakeEnv, alias,
			fakeAlias{State: credential.UseState{Outcome: outcome, Reason: reason}})
	}
	state("a", credential.OutcomeNone, credential.ReasonDeleted)
	state("b", credential.OutcomeDirectory, "")
	state("c", credential.OutcomeNone, credential.ReasonUpstream)
	state("d", credential.OutcomeDirectory, "")

	recorded := []dirRecord{
		{Alias: "a", Credential: dirsFolderA, Target: "/mnt/a", Placed: true},
		{Alias: "b", Credential: dirsFolderB, Target: "/mnt/b"},
		{Alias: "c", Credential: "cred-c", Target: "/mnt/c"},
		{Alias: "d", Credential: "cred-d", Target: "/mnt/d", Deleted: true},
		{Alias: "e", Credential: "cred-e", Target: "/mnt/e"},
	}
	before := slices.Clone(recorded)
	got, changed, err := td.d.markLostDirs(ctx, fakeEnv, recorded)
	if err != nil || !changed {
		t.Fatalf("markLostDirs = %v, %v, want a change", changed, err)
	}
	want := slices.Clone(before)
	want[0].Deleted = true
	wantDirs(t, "marked records", got, want)
	wantDirs(t, "the records handed in", recorded, before)

	got, changed, err = td.d.markLostDirs(ctx, fakeEnv, got)
	if err != nil || changed {
		t.Errorf("markLostDirs of marked records = %v, %v, want no change", changed, err)
	}
	wantDirs(t, "records marked twice", got, want)

	calls := td.uses.snapshotCalls.count()
	if got, changed, err = td.d.markLostDirs(ctx, fakeEnv, nil); err != nil || changed || got != nil {
		t.Errorf("markLostDirs of no records = %+v, %v, %v, want nothing", got, changed, err)
	}
	if n := td.uses.snapshotCalls.count() - calls; n != 0 {
		t.Errorf("Snapshot was called %d times for no records, want never", n)
	}

	td.uses.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
		return credential.Snapshot{}, errFake
	}
	if got, changed, err = td.d.markLostDirs(ctx, fakeEnv, recorded); !errors.Is(err, errFake) || changed || got != nil {
		t.Errorf("markLostDirs when Snapshot fails = %+v, %v, %v, want the error as it is", got, changed, err)
	}
}

// TestMarkLostDirsNoHolder checks that a holder the core does not know yet leaves
// the records as they are and is no error.
func TestMarkLostDirsNoHolder(t *testing.T) {
	td := newTestDeliveries(t, engines[0])
	ctx := td.enter(t, "tenant-one")
	recorded := dirsRecorded()

	got, changed, err := td.d.markLostDirs(ctx, fakeEnv, recorded)
	if err != nil || changed {
		t.Errorf("markLostDirs for an unknown holder = %v, %v, want no change and no error", changed, err)
	}
	wantDirs(t, "records", got, dirsRecorded())
	if n := td.uses.snapshotCalls.count(); n != 1 {
		t.Errorf("Snapshot was called %d times, want once", n)
	}
}
