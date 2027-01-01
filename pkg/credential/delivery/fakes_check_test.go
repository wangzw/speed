package delivery

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/clock/clocktest"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/event/outbox"
	"github.com/vislake/speed/pkg/tenant"
)

// The cases of this file check the doubles of fakes_test.go.

var (
	fakeEnv    = Environment{Kind: "sandbox", ID: "env-1"}
	fakeHelper = HelperTarget{Path: "/usr/bin/git-helper", Protocol: "ssh-agent", Socket: "/run/agent.sock"}
	errFake    = errors.New("scripted failure")
)

// runConcurrently runs fn in n goroutines and waits for them.
func runConcurrently(n int, fn func(i int)) {
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { fn(i) })
	}
	wg.Wait()
}

// identityBus and identityOutbox are dependencies that only have an identity.
type (
	identityBus    struct{ event.Bus }
	identityOutbox struct{ outbox.Outbox }
)

// TestFakeUsesRecordsAndScripts checks that fakeUses records every call,
// refuses a context without a tenant, answers ErrNotFound for a holder or an
// alias it does not hold in the tenant of ctx, registers a holder on Hold and
// withdraws it on Release, answers the holder table and the sequence, refuses
// to sign for an entry that scripts no signature, pages through the holders of
// one tenant or, under tenant.CrossTenant, of all tenants up to an empty page
// that answers the cursor it was given, lets a function field answer instead,
// copies what it records and may be called concurrently.
func TestFakeUsesRecordsAndScripts(t *testing.T) {
	bare := t.Context()
	database := openDeliveryDatabase(t, engines[0])
	ctx := database.enter(t, "tenant-one")
	h := credential.Holder{Kind: "sandbox", ID: "e1"}

	t.Run("a context without a tenant", func(t *testing.T) {
		u := &fakeUses{Scope: database.DB()}
		u.setAlias("tenant-one", h, "a", fakeAlias{
			State:     credential.UseState{Outcome: credential.OutcomeValue},
			Value:     credential.Value{Version: 1},
			Directory: credential.DirRef{Path: "/d"},
			Keys:      []credential.PublicKey{{Comment: "k"}},
			Signature: []byte("sig"),
		})
		if dirs, err := u.Preview(bare, credential.HoldOptions{}, map[string]credential.Use{"a": {Credential: "c1"}}); dirs != nil || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Preview = %v, %v, want nil and ErrNotFound", dirs, err)
		}
		other := credential.Holder{Kind: "sandbox", ID: "e9"}
		if err := u.Hold(bare, other, credential.HoldOptions{}, nil); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Hold = %v, want ErrNotFound", err)
		}
		if v, err := u.Value(bare, h, "a"); !reflect.DeepEqual(v, credential.Value{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Value = %+v, %v, want the zero value and ErrNotFound", v, err)
		}
		if err := u.Refresh(bare, h); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Refresh = %v, want ErrNotFound", err)
		}
		if s, err := u.Snapshot(bare, h); !reflect.DeepEqual(s, credential.Snapshot{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Snapshot = %+v, %v, want the zero value and ErrNotFound", s, err)
		}
		if d, err := u.Directory(bare, h, "a"); d != (credential.DirRef{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Directory = %+v, %v, want the zero value and ErrNotFound", d, err)
		}
		if keys, err := u.Keys(bare, h, "a"); keys != nil || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Keys = %v, %v, want nil and ErrNotFound", keys, err)
		}
		if sig, err := u.Sign(bare, h, "a", credential.SignRequest{}); sig != nil || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Sign = %v, %v, want no signature and ErrNotFound", sig, err)
		}
		if seqs, cursor, err := u.Sequences(bare, "sandbox", "", 10); seqs != nil || cursor != "" || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Sequences = %v, %q, %v, want nil, \"\" and ErrNotFound", seqs, cursor, err)
		}
		if err := u.Release(bare, h); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Release = %v, want ErrNotFound", err)
		}
		if _, err := u.Snapshot(ctx, other); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Snapshot of the holder Hold was refused for = %v, want ErrNotFound: the refused Hold registered it", err)
		}
		if v, err := u.Value(ctx, h, "a"); v.Version != 1 || err != nil {
			t.Errorf("Value in the tenant after the refused Release = %+v, %v, want the entry kept", v, err)
		}
		if n := u.releaseCalls.count(); n != 1 {
			t.Errorf("Release was recorded %d times, want once", n)
		}
	})

	t.Run("another tenant's holder is not found", func(t *testing.T) {
		two := database.enter(t, "tenant-two")
		u := &fakeUses{}
		u.setAlias("tenant-one", h, "a", fakeAlias{Value: credential.Value{Version: 1}})
		if _, err := u.Value(two, h, "a"); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Value from another tenant = %v, want ErrNotFound", err)
		}
		if _, err := u.Snapshot(two, h); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Snapshot from another tenant = %v, want ErrNotFound", err)
		}
		if err := u.Hold(two, h, credential.HoldOptions{}, nil); err != nil {
			t.Fatalf("Hold in another tenant = %v, want nil", err)
		}
		if _, err := u.Value(two, h, "a"); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Value after Hold in another tenant = %v, want ErrNotFound: the entry belongs to tenant-one", err)
		}
		if err := u.Release(two, h); err != nil {
			t.Fatalf("Release in another tenant = %v, want nil", err)
		}
		if v, err := u.Value(ctx, h, "a"); v.Version != 1 || err != nil {
			t.Errorf("Value in tenant-one after Release in tenant-two = %+v, %v, want the entry kept", v, err)
		}
	})

	t.Run("a holder the table does not hold", func(t *testing.T) {
		u := &fakeUses{}
		dirs, err := u.Preview(ctx, credential.HoldOptions{OnBehalfOf: "u1"}, map[string]credential.Use{"a": {Credential: "c1"}})
		if dirs != nil || err != nil {
			t.Errorf("Preview = %v, %v, want nil, nil", dirs, err)
		}
		if v, vErr := u.Value(ctx, h, "a"); !reflect.DeepEqual(v, credential.Value{}) || !errors.Is(vErr, credential.ErrNotFound) {
			t.Errorf("Value = %+v, %v, want the zero value and ErrNotFound", v, vErr)
		}
		if err = u.Refresh(ctx, h); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Refresh = %v, want ErrNotFound", err)
		}
		if s, sErr := u.Snapshot(ctx, h); !reflect.DeepEqual(s, credential.Snapshot{}) || !errors.Is(sErr, credential.ErrNotFound) {
			t.Errorf("Snapshot = %+v, %v, want the zero value and ErrNotFound", s, sErr)
		}
		if d, dErr := u.Directory(ctx, h, "a"); d != (credential.DirRef{}) || !errors.Is(dErr, credential.ErrNotFound) {
			t.Errorf("Directory = %+v, %v, want the zero value and ErrNotFound", d, dErr)
		}
		if err = u.Release(ctx, h); err != nil {
			t.Errorf("Release = %v, want nil", err)
		}
		seqs, cursor, err := u.Sequences(ctx, "sandbox", "c0", 10)
		if seqs != nil || cursor != "c0" || err != nil {
			t.Errorf("Sequences = %v, %q, %v, want nil, the cursor it was given and nil", seqs, cursor, err)
		}
		if keys, kErr := u.Keys(ctx, h, "a"); keys != nil || !errors.Is(kErr, credential.ErrNotFound) {
			t.Errorf("Keys = %v, %v, want nil and ErrNotFound", keys, kErr)
		}
		if sig, sErr := u.Sign(ctx, h, "a", credential.SignRequest{}); sig != nil || !errors.Is(sErr, credential.ErrNotFound) {
			t.Errorf("Sign = %v, %v, want no signature and ErrNotFound", sig, sErr)
		}

		counts := map[string]int{
			"Preview": u.previewCalls.count(), "Value": u.valueCalls.count(), "Refresh": u.refreshCalls.count(),
			"Snapshot": u.snapshotCalls.count(), "Directory": u.directoryCalls.count(), "Release": u.releaseCalls.count(),
			"Sequences": u.sequencesCalls.count(), "Keys": u.keysCalls.count(), "Sign": u.signCalls.count(),
		}
		for name, n := range counts {
			if n != 1 {
				t.Errorf("%s was recorded %d times, want once", name, n)
			}
		}
		if got := u.sequencesCalls.all(); !slices.Equal(got, []fakeSequencesCall{{Kind: "sandbox", After: "c0", Limit: 10}}) {
			t.Errorf("Sequences calls = %+v", got)
		}
		if got := u.previewCalls.all(); len(got) != 1 || got[0].Options.OnBehalfOf != "u1" || got[0].Uses["a"].Credential != "c1" {
			t.Errorf("Preview calls = %+v", got)
		}
	})

	t.Run("hold registers the holder and release withdraws it", func(t *testing.T) {
		u := &fakeUses{}
		if err := u.Hold(ctx, h, credential.HoldOptions{}, nil); err != nil {
			t.Fatalf("Hold = %v, want nil", err)
		}
		if s, err := u.Snapshot(ctx, h); !reflect.DeepEqual(s, credential.Snapshot{}) || err != nil {
			t.Errorf("Snapshot of a held holder without entries = %+v, %v, want the zero value, nil", s, err)
		}
		if err := u.Refresh(ctx, h); err != nil {
			t.Errorf("Refresh of a held holder = %v, want nil", err)
		}
		if v, err := u.Value(ctx, h, "a"); !reflect.DeepEqual(v, credential.Value{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Value of an alias the holder has no entry for = %+v, %v, want the zero value and ErrNotFound", v, err)
		}
		if sig, err := u.Sign(ctx, h, "a", credential.SignRequest{}); sig != nil || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Sign of an alias the holder has no entry for = %v, %v, want no signature and ErrNotFound", sig, err)
		}
		u.setAlias("tenant-one", h, "a", fakeAlias{Value: credential.Value{Version: 2}})
		if err := u.Hold(ctx, h, credential.HoldOptions{}, nil); err != nil {
			t.Fatalf("Hold again = %v, want nil", err)
		}
		if v, err := u.Value(ctx, h, "a"); v.Version != 2 || err != nil {
			t.Errorf("Value after a second Hold = %+v, %v, want the entry kept", v, err)
		}
		for range 2 {
			if err := u.Release(ctx, h); err != nil {
				t.Errorf("Release = %v, want nil", err)
			}
		}
		if _, err := u.Snapshot(ctx, h); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Snapshot after Release = %v, want ErrNotFound", err)
		}
		if _, err := u.Value(ctx, h, "a"); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Value after Release = %v, want ErrNotFound", err)
		}
	})

	t.Run("alias table and sequence", func(t *testing.T) {
		u := &fakeUses{}
		expires := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
		token := credential.Value{Fields: map[string][]byte{"token": []byte("t0")}, Version: 3, ExpiresAt: &expires}
		u.setAlias("tenant-one", h, "tok", fakeAlias{
			State:        credential.UseState{Outcome: credential.OutcomeValue, Value: token},
			Value:        token,
			Directory:    credential.DirRef{Tenant: "t1", Credential: "c1", Path: "/data/c1"},
			DirectoryErr: credential.ErrInvalidUse,
			Keys:         []credential.PublicKey{{Blob: []byte("k"), Comment: "main"}},
			KeysErr:      credential.ErrUnavailable,
			Signature:    []byte("sig"),
			SignErr:      credential.ErrUnknownKey,
		})
		u.setAlias("tenant-one", h, "gone", fakeAlias{
			State:    credential.UseState{Outcome: credential.OutcomeNone, Reason: credential.ReasonDeleted},
			ValueErr: credential.ErrNotFound,
		})
		u.setSequence(41)

		snap, err := u.Snapshot(ctx, h)
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		if snap.Sequence != 41 || len(snap.Uses) != 2 ||
			snap.Uses["tok"].Outcome != credential.OutcomeValue ||
			snap.Uses["gone"].Reason != credential.ReasonDeleted {
			t.Errorf("Snapshot = %+v", snap)
		}
		if v, vErr := u.Value(ctx, h, "tok"); !reflect.DeepEqual(v, token) || vErr != nil {
			t.Errorf("Value(tok) = %+v, %v", v, vErr)
		}
		if _, vErr := u.Value(ctx, h, "gone"); !errors.Is(vErr, credential.ErrNotFound) {
			t.Errorf("Value(gone) error = %v, want ErrNotFound", vErr)
		}
		if d, dErr := u.Directory(ctx, h, "tok"); d.Path != "/data/c1" || !errors.Is(dErr, credential.ErrInvalidUse) {
			t.Errorf("Directory(tok) = %+v, %v", d, dErr)
		}
		if keys, kErr := u.Keys(ctx, h, "tok"); len(keys) != 1 || keys[0].Comment != "main" || !errors.Is(kErr, credential.ErrUnavailable) {
			t.Errorf("Keys(tok) = %+v, %v", keys, kErr)
		}
		if sig, sErr := u.Sign(ctx, h, "tok", credential.SignRequest{}); string(sig) != "sig" || !errors.Is(sErr, credential.ErrUnknownKey) {
			t.Errorf("Sign(tok) = %q, %v", sig, sErr)
		}
		if sig, sErr := u.Sign(ctx, h, "gone", credential.SignRequest{}); sig != nil || !errors.Is(sErr, credential.ErrUnknownKey) {
			t.Errorf("Sign of an entry that scripts no signature = %q, %v, want no signature and ErrUnknownKey", sig, sErr)
		}
		if v, vErr := u.Value(ctx, h, "other"); !reflect.DeepEqual(v, credential.Value{}) || !errors.Is(vErr, credential.ErrNotFound) {
			t.Errorf("Value(other) = %+v, %v, want the zero value and ErrNotFound", v, vErr)
		}
		if d, dErr := u.Directory(ctx, h, "other"); d != (credential.DirRef{}) || !errors.Is(dErr, credential.ErrNotFound) {
			t.Errorf("Directory(other) = %+v, %v, want the zero value and ErrNotFound", d, dErr)
		}
		if keys, kErr := u.Keys(ctx, h, "other"); keys != nil || !errors.Is(kErr, credential.ErrNotFound) {
			t.Errorf("Keys(other) = %v, %v, want nil and ErrNotFound", keys, kErr)
		}
		if sig, sErr := u.Sign(ctx, h, "other", credential.SignRequest{}); sig != nil || !errors.Is(sErr, credential.ErrNotFound) {
			t.Errorf("Sign(other) = %v, %v, want no signature and ErrNotFound", sig, sErr)
		}
		stranger := credential.Holder{Kind: "sandbox", ID: "e2"}
		if v, vErr := u.Value(ctx, stranger, "tok"); !reflect.DeepEqual(v, credential.Value{}) || !errors.Is(vErr, credential.ErrNotFound) {
			t.Errorf("Value of another holder's alias = %+v, %v, want the zero value and ErrNotFound", v, vErr)
		}
		if s, sErr := u.Snapshot(ctx, stranger); !reflect.DeepEqual(s, credential.Snapshot{}) || !errors.Is(sErr, credential.ErrNotFound) {
			t.Errorf("Snapshot of a holder without entries = %+v, %v, want the zero value and ErrNotFound", s, sErr)
		}
		u.setSequence(42)
		if snap, err = u.Snapshot(ctx, h); err != nil || snap.Sequence != 42 {
			t.Errorf("Snapshot after setSequence = %+v, %v", snap, err)
		}
		if got := u.valueCalls.all(); len(got) != 4 || got[2] != (fakeAliasCall{Holder: h, Alias: "other"}) ||
			got[3] != (fakeAliasCall{Holder: stranger, Alias: "tok"}) {
			t.Errorf("Value calls = %+v", got)
		}
	})

	t.Run("sequences page through the holders of a kind", func(t *testing.T) {
		u := &fakeUses{Scope: database.DB()}
		for _, id := range []string{"e3", "e1", "e2"} {
			u.setAlias("tenant-one", credential.Holder{Kind: "sandbox", ID: id}, "a", fakeAlias{})
		}
		u.setAlias("tenant-one", credential.Holder{Kind: "local", ID: "e0"}, "a", fakeAlias{})
		u.setAlias("tenant-two", credential.Holder{Kind: "sandbox", ID: "e0"}, "a", fakeAlias{})
		u.setAlias("tenant-zero", credential.Holder{Kind: "sandbox", ID: "e5"}, "a", fakeAlias{})
		u.setSequence(7)
		at := func(tenantID, id string) credential.HolderSequence {
			return credential.HolderSequence{Tenant: tenantID, Holder: credential.Holder{Kind: "sandbox", ID: id}, Sequence: 7}
		}
		page, cursor, err := u.Sequences(ctx, "sandbox", "", 2)
		if err != nil || cursor == "" || !slices.Equal(page, []credential.HolderSequence{at("tenant-one", "e1"), at("tenant-one", "e2")}) {
			t.Errorf("the first page = %+v, %q, %v, want tenant-one's e1 and e2 with a cursor", page, cursor, err)
		}
		page, cursor, err = u.Sequences(ctx, "sandbox", cursor, 2)
		if err != nil || cursor == "" || !slices.Equal(page, []credential.HolderSequence{at("tenant-one", "e3")}) {
			t.Errorf("the last page = %+v, %q, %v, want tenant-one's e3 with a cursor", page, cursor, err)
		}
		last := cursor
		if page, cursor, err = u.Sequences(ctx, "sandbox", last, 2); page != nil || cursor != last || err != nil {
			t.Errorf("the page past the last = %+v, %q, %v, want nil and the cursor it was given, %q", page, cursor, err, last)
		}
		if page, cursor, err = u.Sequences(ctx, "sandbox", "", 0); err != nil || cursor != last || len(page) != 3 {
			t.Errorf("an unlimited page = %+v, %q, %v, want tenant-one's three holders with the cursor %q", page, cursor, err, last)
		}
		if page, cursor, err = u.Sequences(ctx, "remote", "", 2); page != nil || cursor != "" || err != nil {
			t.Errorf("a kind without holders = %+v, %q, %v, want nil, \"\", nil", page, cursor, err)
		}

		cross := tenant.CrossTenant(bare)
		all := []credential.HolderSequence{
			at("tenant-one", "e1"), at("tenant-one", "e2"), at("tenant-one", "e3"), at("tenant-two", "e0"), at("tenant-zero", "e5"),
		}
		var walked []credential.HolderSequence
		cursor = ""
		for range len(all) {
			page, cursor, err = u.Sequences(cross, "sandbox", cursor, 2)
			if err != nil {
				t.Fatalf("Sequences across tenants: %v", err)
			}
			walked = append(walked, page...)
			if len(page) == 0 {
				break
			}
		}
		if !slices.Equal(walked, all) {
			t.Errorf("the pages across tenants = %+v, want %+v, ordered by tenant then ID", walked, all)
		}
		unscoped := &fakeUses{}
		unscoped.setAlias("tenant-one", h, "a", fakeAlias{})
		if page, cursor, err = unscoped.Sequences(cross, "sandbox", "", 0); page != nil || cursor != "" || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Sequences across tenants without Scope = %+v, %q, %v, want nil, \"\" and ErrNotFound", page, cursor, err)
		}
	})

	t.Run("function fields answer instead and run after the record", func(t *testing.T) {
		u := &fakeUses{}
		u.setAlias("tenant-one", h, "a", fakeAlias{Value: credential.Value{Version: 1}})
		seen := -1
		u.valueFn = func(context.Context, credential.Holder, string) (credential.Value, error) {
			seen = u.valueCalls.count()
			return credential.Value{Version: 9}, errFake
		}
		u.holdFn = func(context.Context, credential.Holder, credential.HoldOptions, map[string]credential.Use) error {
			return errFake
		}
		u.refreshFn = func(context.Context, credential.Holder) error { return errFake }
		u.snapshotFn = func(context.Context, credential.Holder) (credential.Snapshot, error) {
			return credential.Snapshot{Sequence: 5}, errFake
		}
		u.directoryFn = func(context.Context, credential.Holder, string) (credential.DirRef, error) {
			return credential.DirRef{Path: "/d"}, errFake
		}
		u.releaseFn = func(context.Context, credential.Holder) error { return errFake }
		u.previewFn = func(context.Context, credential.HoldOptions, map[string]credential.Use) (map[string]credential.DirRef, error) {
			return map[string]credential.DirRef{"d": {Path: "/p"}}, errFake
		}
		u.sequencesFn = func(context.Context, string, credential.Cursor, int) ([]credential.HolderSequence, credential.Cursor, error) {
			return []credential.HolderSequence{{Tenant: "t1", Holder: h, Sequence: 8}}, "next", errFake
		}
		u.keysFn = func(context.Context, credential.Holder, string) ([]credential.PublicKey, error) {
			return []credential.PublicKey{{Comment: "fn"}}, errFake
		}
		u.signFn = func(context.Context, credential.Holder, string, credential.SignRequest) ([]byte, error) {
			return []byte("fn"), errFake
		}

		// The function fields answer before the tenant of ctx is looked at.
		if v, err := u.Value(bare, h, "a"); v.Version != 9 || !errors.Is(err, errFake) || seen != 1 {
			t.Errorf("Value = %+v, %v (record seen by the function: %d)", v, err, seen)
		}
		if err := u.Hold(bare, h, credential.HoldOptions{}, nil); !errors.Is(err, errFake) {
			t.Errorf("Hold = %v", err)
		}
		if err := u.Refresh(bare, h); !errors.Is(err, errFake) {
			t.Errorf("Refresh = %v", err)
		}
		if s, err := u.Snapshot(bare, h); s.Sequence != 5 || !errors.Is(err, errFake) {
			t.Errorf("Snapshot = %+v, %v", s, err)
		}
		if d, err := u.Directory(bare, h, "a"); d.Path != "/d" || !errors.Is(err, errFake) {
			t.Errorf("Directory = %+v, %v", d, err)
		}
		if err := u.Release(bare, h); !errors.Is(err, errFake) {
			t.Errorf("Release = %v", err)
		}
		if dirs, err := u.Preview(bare, credential.HoldOptions{}, nil); dirs["d"].Path != "/p" || !errors.Is(err, errFake) {
			t.Errorf("Preview = %+v, %v", dirs, err)
		}
		if seqs, cursor, err := u.Sequences(bare, "sandbox", "", 1); len(seqs) != 1 || cursor != "next" || !errors.Is(err, errFake) {
			t.Errorf("Sequences = %+v, %q, %v", seqs, cursor, err)
		}
		if keys, err := u.Keys(bare, h, "a"); len(keys) != 1 || keys[0].Comment != "fn" || !errors.Is(err, errFake) {
			t.Errorf("Keys = %+v, %v", keys, err)
		}
		if sig, err := u.Sign(bare, h, "a", credential.SignRequest{}); string(sig) != "fn" || !errors.Is(err, errFake) {
			t.Errorf("Sign = %q, %v", sig, err)
		}
	})

	t.Run("records copy what they are given", func(t *testing.T) {
		u := &fakeUses{}
		uses := map[string]credential.Use{"a": {Credential: "c1"}}
		if err := u.Hold(ctx, h, credential.HoldOptions{OnBehalfOf: "u1", User: &credential.User{UID: 1, GID: 2}}, uses); err != nil {
			t.Fatalf("Hold: %v", err)
		}
		uses["b"] = credential.Use{Credential: "c2"}
		if got := u.holdCalls.all(); len(got) != 1 || len(got[0].Uses) != 1 || got[0].Holder != h ||
			got[0].Options.OnBehalfOf != "u1" || got[0].Options.User.UID != 1 {
			t.Errorf("Hold calls = %+v", got)
		}

		u.setAlias("tenant-one", h, "ssh", fakeAlias{Signature: []byte("signature")})
		req := credential.SignRequest{Key: []byte("key"), Data: []byte("data"), Flags: 2, HostKey: []byte("host")}
		if _, err := u.Sign(ctx, h, "ssh", req); err != nil {
			t.Fatalf("Sign: %v", err)
		}
		req.Key[0], req.Data[0], req.HostKey[0] = 'X', 'X', 'X'
		want := fakeSignCall{Holder: h, Alias: "ssh", Request: credential.SignRequest{
			Key: []byte("key"), Data: []byte("data"), Flags: 2, HostKey: []byte("host"),
		}}
		if got := u.signCalls.all(); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("Sign calls = %+v, want %+v", got, want)
		}
		if err := u.Release(ctx, h); err != nil {
			t.Fatalf("Release: %v", err)
		}
		if got := u.releaseCalls.all(); !slices.Equal(got, []credential.Holder{h}) {
			t.Errorf("Release calls = %+v", got)
		}
	})

	t.Run("concurrent calls", func(t *testing.T) {
		u := &fakeUses{}
		const workers = 16
		runConcurrently(workers, func(i int) {
			alias := "a"
			u.setAlias("tenant-one", h, alias, fakeAlias{Value: credential.Value{Version: int64(i)}})
			u.setSequence(int64(i))
			_ = u.Hold(ctx, h, credential.HoldOptions{}, map[string]credential.Use{alias: {}})
			_, _ = u.Value(ctx, h, alias)
			_, _ = u.Snapshot(ctx, h)
			_, _ = u.Sign(ctx, h, alias, credential.SignRequest{Data: []byte{byte(i)}})
			_ = u.Release(ctx, h)
		})
		for name, n := range map[string]int{
			"Hold": u.holdCalls.count(), "Value": u.valueCalls.count(), "Snapshot": u.snapshotCalls.count(),
			"Sign": u.signCalls.count(), "Release": u.releaseCalls.count(),
		} {
			if n != workers {
				t.Errorf("%s was recorded %d times, want %d", name, n, workers)
			}
		}
	})
}

// TestFakeCarrierRecordsAndScripts checks that fakeCarrier records every call
// of its twelve methods, answers the plain fields, zero values and nil when
// nothing is scripted, refuses to write into an environment that is not
// running, lets a function field answer instead, copies what it records and
// may be called concurrently.
func TestFakeCarrierRecordsAndScripts(t *testing.T) {
	ctx := t.Context()
	ref := credential.DirRef{Tenant: "t1", Credential: "c1", Path: "/data/c1"}

	t.Run("the kind", func(t *testing.T) {
		if got := newFakeCarrier("").Kind(); got != fakeCarrierKind {
			t.Errorf("Kind of the default carrier = %q, want %q", got, fakeCarrierKind)
		}
		if got := newFakeCarrier("local").Kind(); got != "local" {
			t.Errorf("Kind = %q, want local", got)
		}
	})

	t.Run("unscripted answers the plain fields, zero values and nil", func(t *testing.T) {
		c := newFakeCarrier("")
		if info, err := c.Stat(ctx, "e1"); info != (CarrierInfo{Running: true, Root: fakeCarrierRoot}) || err != nil {
			t.Errorf("Stat = %+v, %v, want a running environment under %s, nil", info, err, fakeCarrierRoot)
		}
		fresh := newFakeCarrier("")
		if addr, err := fresh.SocketAddress(ctx, "e1", fakeHelper); addr != fakeCarrierAddress || err != nil {
			t.Errorf("SocketAddress = %q, %v, want %q, nil", addr, err, fakeCarrierAddress)
		}
		if ch, err := fresh.HelperChannel(ctx, "e1"); string(ch) != fakeCarrierChannel || err != nil {
			t.Errorf("HelperChannel = %q, %v, want %q, nil", ch, err, fakeCarrierChannel)
		}
		c.Info = CarrierInfo{Running: true, Arch: "arm64", Helper: true, Root: "/work"}
		c.Address = "/run/agent.sock"
		c.Channel = []byte("channel")
		if info, err := c.Stat(ctx, "e1"); info != c.Info || err != nil {
			t.Errorf("Stat = %+v, %v, want %+v, nil", info, err, c.Info)
		}
		if err := c.WriteFile(ctx, "e1", "/f", 0o600, []byte("x")); err != nil {
			t.Errorf("WriteFile = %v", err)
		}
		if err := c.RemoveFile(ctx, "e1", "/f"); err != nil {
			t.Errorf("RemoveFile = %v", err)
		}
		if decl, err := c.DeclareDir(ctx, ref, "/mnt"); decl != nil || err != nil {
			t.Errorf("DeclareDir = %v, %v, want nil, nil", decl, err)
		}
		if err := c.CheckDir(ctx, "e1", ref, "/mnt"); err != nil {
			t.Errorf("CheckDir = %v", err)
		}
		if err := c.PlaceDir(ctx, "e1", ref, "/mnt"); err != nil {
			t.Errorf("PlaceDir = %v", err)
		}
		if err := c.UnplaceDir(ctx, "e1", "/mnt"); err != nil {
			t.Errorf("UnplaceDir = %v", err)
		}
		if addr, err := c.SocketAddress(ctx, "e1", fakeHelper); addr != "/run/agent.sock" || err != nil {
			t.Errorf("SocketAddress = %q, %v", addr, err)
		}
		if err := c.PlaceSocket(ctx, "e1", fakeHelper); err != nil {
			t.Errorf("PlaceSocket = %v", err)
		}
		if err := c.RemoveSocket(ctx, "e1", fakeHelper); err != nil {
			t.Errorf("RemoveSocket = %v", err)
		}
		got, err := c.HelperChannel(ctx, "e1")
		if string(got) != "channel" || err != nil {
			t.Errorf("HelperChannel = %q, %v", got, err)
		}
		got[0] = 'X'
		if string(c.Channel) != "channel" {
			t.Errorf("HelperChannel handed out the Channel field itself: %q", c.Channel)
		}

		if n := c.statCalls.count(); n != 2 {
			t.Errorf("Stat was recorded %d times, want 2", n)
		}
		if got := c.removeFileCalls.all(); !slices.Equal(got, []fakeRemoveCall{{ID: "e1", Path: "/f"}}) {
			t.Errorf("RemoveFile calls = %+v", got)
		}
		if got := c.declareDirCalls.all(); !slices.Equal(got, []fakeDeclareDirCall{{Ref: ref, Target: "/mnt"}}) {
			t.Errorf("DeclareDir calls = %+v", got)
		}
		wantDir := []fakeDirCall{{ID: "e1", Ref: ref, Target: "/mnt"}}
		if got := c.checkDirCalls.all(); !slices.Equal(got, wantDir) {
			t.Errorf("CheckDir calls = %+v", got)
		}
		if got := c.placeDirCalls.all(); !slices.Equal(got, wantDir) {
			t.Errorf("PlaceDir calls = %+v", got)
		}
		if got := c.unplaceDirCalls.all(); !slices.Equal(got, []fakeUnplaceDirCall{{ID: "e1", Target: "/mnt"}}) {
			t.Errorf("UnplaceDir calls = %+v", got)
		}
		wantSocket := []fakeSocketCall{{ID: "e1", Helper: fakeHelper}}
		for name, calls := range map[string]*fakeCalls[fakeSocketCall]{
			"SocketAddress": &c.socketAddressCalls, "PlaceSocket": &c.placeSocketCalls, "RemoveSocket": &c.removeSocketCalls,
		} {
			if got := calls.all(); !slices.EqualFunc(got, wantSocket, func(a, b fakeSocketCall) bool { return a.ID == b.ID && a.Helper.Path == b.Helper.Path }) {
				t.Errorf("%s calls = %+v", name, got)
			}
		}
		if got := c.helperChannelCalls.all(); !slices.Equal(got, []string{"e1"}) {
			t.Errorf("HelperChannel calls = %+v", got)
		}
	})

	t.Run("an environment that is not running cannot be written", func(t *testing.T) {
		c := newFakeCarrier("")
		c.Info.Running = false
		for name, err := range map[string]error{
			"WriteFile":  c.WriteFile(ctx, "e1", "/f", 0o600, []byte("x")),
			"RemoveFile": c.RemoveFile(ctx, "e1", "/f"),
			"PlaceDir":   c.PlaceDir(ctx, "e1", ref, "/mnt"),
			"UnplaceDir": c.UnplaceDir(ctx, "e1", "/mnt"),
		} {
			if !errors.Is(err, ErrNotRunning) {
				t.Errorf("%s in an environment that is not running = %v, want ErrNotRunning", name, err)
			}
		}
		// Neither socket call writes into the environment, so both succeed
		// whether or not it is running.
		if err := c.PlaceSocket(ctx, "e1", fakeHelper); err != nil {
			t.Errorf("PlaceSocket in an environment that is not running = %v, want nil", err)
		}
		if err := c.RemoveSocket(ctx, "e1", fakeHelper); err != nil {
			t.Errorf("RemoveSocket in an environment that is not running = %v, want nil", err)
		}
		if info, err := c.Stat(ctx, "e1"); info.Running || err != nil {
			t.Errorf("Stat = %+v, %v, want an environment that is not running, nil", info, err)
		}
		if decl, err := c.DeclareDir(ctx, ref, "/mnt"); decl != nil || err != nil {
			t.Errorf("DeclareDir = %v, %v, want nil, nil", decl, err)
		}
		if err := c.CheckDir(ctx, "e1", ref, "/mnt"); err != nil {
			t.Errorf("CheckDir = %v, want nil", err)
		}
		if addr, err := c.SocketAddress(ctx, "e1", fakeHelper); addr != fakeCarrierAddress || err != nil {
			t.Errorf("SocketAddress = %q, %v, want %q, nil", addr, err, fakeCarrierAddress)
		}
		if ch, err := c.HelperChannel(ctx, "e1"); string(ch) != fakeCarrierChannel || err != nil {
			t.Errorf("HelperChannel = %q, %v, want %q, nil", ch, err, fakeCarrierChannel)
		}
		for name, n := range map[string]int{
			"WriteFile": c.writeFileCalls.count(), "RemoveFile": c.removeFileCalls.count(), "PlaceDir": c.placeDirCalls.count(),
			"UnplaceDir": c.unplaceDirCalls.count(), "PlaceSocket": c.placeSocketCalls.count(), "RemoveSocket": c.removeSocketCalls.count(),
		} {
			if n != 1 {
				t.Errorf("%s was recorded %d times, want once", name, n)
			}
		}
	})

	t.Run("writes keep the path, mode and a copy of the content", func(t *testing.T) {
		c := newFakeCarrier("")
		content := []byte("secret")
		if err := c.WriteFile(ctx, "e1", "/etc/token", fs.FileMode(0o640), content); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		content[0] = 'X'
		if err := c.WriteFile(ctx, "e2", "/etc/other", 0o600, nil); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		got := c.writeFileCalls.all()
		if len(got) != 2 || got[0].ID != "e1" || got[0].Path != "/etc/token" || got[0].Mode != 0o640 ||
			string(got[0].Content) != "secret" || got[1].ID != "e2" || got[1].Content != nil {
			t.Errorf("WriteFile calls = %+v", got)
		}
	})

	t.Run("function fields answer instead and run after the record", func(t *testing.T) {
		c := newFakeCarrier("")
		c.Info = CarrierInfo{Running: true}
		c.Address = "unused"
		c.Channel = []byte("unused")
		seen := -1
		c.statFn = func(context.Context, string) (CarrierInfo, error) {
			seen = c.statCalls.count()
			return CarrierInfo{}, ErrGone
		}
		c.writeFileFn = func(context.Context, string, string, fs.FileMode, []byte) error { return ErrNotRunning }
		c.removeFileFn = func(context.Context, string, string) error { return ErrBusy }
		c.declareDirFn = func(context.Context, credential.DirRef, string) (any, error) { return "declaration", errFake }
		c.checkDirFn = func(context.Context, string, credential.DirRef, string) error { return ErrUnsupported }
		c.placeDirFn = func(context.Context, string, credential.DirRef, string) error { return errFake }
		c.unplaceDirFn = func(context.Context, string, string) error { return errFake }
		c.socketAddressFn = func(context.Context, string, HelperTarget) (string, error) { return "fn", errFake }
		c.placeSocketFn = func(context.Context, string, HelperTarget) error { return errFake }
		c.removeSocketFn = func(context.Context, string, HelperTarget) error { return errFake }
		c.helperChannelFn = func(context.Context, string) ([]byte, error) { return []byte("fn"), errFake }

		if _, err := c.Stat(ctx, "e1"); !errors.Is(err, ErrGone) || seen != 1 {
			t.Errorf("Stat error = %v (record seen by the function: %d)", err, seen)
		}
		if err := c.WriteFile(ctx, "e1", "/f", 0, nil); !errors.Is(err, ErrNotRunning) {
			t.Errorf("WriteFile = %v", err)
		}
		if err := c.RemoveFile(ctx, "e1", "/f"); !errors.Is(err, ErrBusy) {
			t.Errorf("RemoveFile = %v", err)
		}
		if decl, err := c.DeclareDir(ctx, ref, "/mnt"); decl != "declaration" || !errors.Is(err, errFake) {
			t.Errorf("DeclareDir = %v, %v", decl, err)
		}
		if err := c.CheckDir(ctx, "e1", ref, "/mnt"); !errors.Is(err, ErrUnsupported) {
			t.Errorf("CheckDir = %v", err)
		}
		if err := c.PlaceDir(ctx, "e1", ref, "/mnt"); !errors.Is(err, errFake) {
			t.Errorf("PlaceDir = %v", err)
		}
		if err := c.UnplaceDir(ctx, "e1", "/mnt"); !errors.Is(err, errFake) {
			t.Errorf("UnplaceDir = %v", err)
		}
		if addr, err := c.SocketAddress(ctx, "e1", fakeHelper); addr != "fn" || !errors.Is(err, errFake) {
			t.Errorf("SocketAddress = %q, %v", addr, err)
		}
		if err := c.PlaceSocket(ctx, "e1", fakeHelper); !errors.Is(err, errFake) {
			t.Errorf("PlaceSocket = %v", err)
		}
		if err := c.RemoveSocket(ctx, "e1", fakeHelper); !errors.Is(err, errFake) {
			t.Errorf("RemoveSocket = %v", err)
		}
		if ch, err := c.HelperChannel(ctx, "e1"); string(ch) != "fn" || !errors.Is(err, errFake) {
			t.Errorf("HelperChannel = %q, %v", ch, err)
		}
		if c.writeFileCalls.count() != 1 || c.placeSocketCalls.count() != 1 || c.removeSocketCalls.count() != 1 {
			t.Errorf("a call with a failing answer was not recorded")
		}
	})

	t.Run("concurrent calls", func(t *testing.T) {
		c := newFakeCarrier("")
		const workers = 16
		runConcurrently(workers, func(i int) {
			id := "e"
			_, _ = c.Stat(ctx, id)
			_ = c.WriteFile(ctx, id, "/f", 0o600, []byte{byte(i)})
			_ = c.RemoveFile(ctx, id, "/f")
			_ = c.PlaceDir(ctx, id, ref, "/mnt")
			_ = c.PlaceSocket(ctx, id, fakeHelper)
			_ = c.RemoveSocket(ctx, id, fakeHelper)
			_, _ = c.HelperChannel(ctx, id)
		})
		for name, n := range map[string]int{
			"Stat": c.statCalls.count(), "WriteFile": c.writeFileCalls.count(), "RemoveFile": c.removeFileCalls.count(),
			"PlaceDir": c.placeDirCalls.count(), "PlaceSocket": c.placeSocketCalls.count(),
			"RemoveSocket": c.removeSocketCalls.count(), "HelperChannel": c.helperChannelCalls.count(),
		} {
			if n != workers {
				t.Errorf("%s was recorded %d times, want %d", name, n, workers)
			}
		}
	})
}

// TestFakeSeamsRecordAndScript checks the doubles of the seams and of the
// dependencies other than fakeUses and fakeCarrier: they record, answer what
// the seam's contract asks of an unscripted call, answer what is scripted and
// may be called concurrently.
func TestFakeSeamsRecordAndScript(t *testing.T) {
	ctx := t.Context()

	t.Run("fakeConverger", func(t *testing.T) {
		c := &fakeConverger{}
		if err := c.converge(ctx, fakeEnv, true); !errors.Is(err, ErrNotFound) {
			t.Errorf("converge without a tenant = %v, want ErrNotFound", err)
		}
		c.convergeFn = func(_ context.Context, env Environment, fg bool) error {
			if env != fakeEnv || fg {
				t.Errorf("the function got %+v, %v", env, fg)
			}
			return errFake
		}
		if err := c.converge(ctx, fakeEnv, false); !errors.Is(err, errFake) {
			t.Errorf("converge = %v, want the scripted error", err)
		}
		want := []fakeConvergeCall{{Env: fakeEnv, FG: true}, {Env: fakeEnv, FG: false}}
		if got := c.convergeCalls.all(); !slices.Equal(got, want) {
			t.Errorf("converge calls = %+v, want %+v", got, want)
		}
		c.convergeFn = nil
		runConcurrently(8, func(int) { _ = c.converge(ctx, fakeEnv, true) })
		if n := c.convergeCalls.count(); n != 10 {
			t.Errorf("converge was recorded %d times, want 10", n)
		}

		database := openDeliveryDatabase(t, engines[0])
		one, two := database.enter(t, "tenant-one"), database.enter(t, "tenant-two")
		if err := (&fakeConverger{}).converge(one, fakeEnv, true); err != nil {
			t.Errorf("converge without Plans = %v, want nil", err)
		}
		planned := &fakeConverger{Plans: database.DB()}
		if err := planned.converge(one, fakeEnv, true); !errors.Is(err, ErrNotFound) {
			t.Errorf("converge without a plan row = %v, want ErrNotFound", err)
		}
		row := tablesBarePlanRow(tenant.ID("tenant-two"), fakeEnv.Kind, fakeEnv.ID)
		tablesMustCreate(t, database, "the plan row of tenant-two", &row)
		if err := planned.converge(one, fakeEnv, false); !errors.Is(err, ErrNotFound) {
			t.Errorf("converge with only another tenant's plan row = %v, want ErrNotFound", err)
		}
		if err := planned.converge(two, fakeEnv, false); err != nil {
			t.Errorf("converge with a plan row = %v, want nil", err)
		}
	})

	t.Run("fakeHolderQueue", func(t *testing.T) {
		q := &fakeHolderQueue{}
		q.push("t1", fakeEnv)
		if err := q.drain(ctx); err != nil {
			t.Errorf("drain = %v, want nil", err)
		}
		pushed := 0
		q.pushFn = func(tenant string, env Environment) {
			if tenant != "t2" || env != fakeEnv {
				t.Errorf("the push function got %q, %+v", tenant, env)
			}
			pushed++
		}
		q.drainFn = func(context.Context) error { return errFake }
		q.push("t2", fakeEnv)
		if err := q.drain(ctx); !errors.Is(err, errFake) {
			t.Errorf("drain = %v, want the scripted error", err)
		}
		if pushed != 1 {
			t.Errorf("the push function ran %d times, want once", pushed)
		}
		if got := q.pushCalls.all(); !slices.Equal(got, []fakePushCall{{Tenant: "t1", Env: fakeEnv}, {Tenant: "t2", Env: fakeEnv}}) {
			t.Errorf("push calls = %+v", got)
		}
		if n := q.drainCalls.count(); n != 2 {
			t.Errorf("drain was recorded %d times, want 2", n)
		}
		q.pushFn, q.drainFn = nil, nil
		runConcurrently(8, func(int) {
			q.push("t3", fakeEnv)
			_ = q.drain(ctx)
		})
		if q.pushCalls.count() != 10 || q.drainCalls.count() != 10 {
			t.Errorf("after the concurrent calls push was recorded %d times and drain %d times, want 10 each",
				q.pushCalls.count(), q.drainCalls.count())
		}
	})

	t.Run("fakeAgentAnswerer", func(t *testing.T) {
		a := &fakeAgentAnswerer{}
		req := HelperRequest{Path: "/h", Args: []string{"a"}, Stdin: []byte("in"), HostKey: []byte("hk")}
		failure := HelperReply{Stdout: []byte{fakeAgentFailure}}
		if reply, err := a.answerAgent(ctx, fakeEnv, fakeHelper, true, req); !reflect.DeepEqual(reply, failure) || err != nil {
			t.Errorf("answerAgent for a withdrawn environment = %+v, %v, want %+v, nil", reply, err, failure)
		}
		if reply, err := a.answerAgent(ctx, fakeEnv, fakeHelper, false, HelperRequest{}); !reflect.DeepEqual(reply, failure) || err != nil {
			t.Errorf("answerAgent = %+v, %v, want %+v, nil", reply, err, failure)
		}
		req.Args[0], req.Stdin[0], req.HostKey[0] = "X", 'X', 'X'
		got := a.answerAgentCalls.all()
		want := fakeAnswerAgentCall{Env: fakeEnv, Helper: fakeHelper, Withdrawn: true, Request: HelperRequest{
			Path: "/h", Args: []string{"a"}, Stdin: []byte("in"), HostKey: []byte("hk"),
		}}
		if len(got) != 2 || !reflect.DeepEqual(got[0], want) || got[1].Withdrawn {
			t.Errorf("answerAgent calls = %+v, want %+v first, then a call that is not withdrawn", got, want)
		}
		a.answerAgentFn = func(context.Context, Environment, HelperTarget, bool, HelperRequest) (HelperReply, error) {
			return HelperReply{Stdout: []byte("out"), ExitCode: 3}, errFake
		}
		for _, withdrawn := range []bool{false, true} {
			if reply, err := a.answerAgent(ctx, fakeEnv, fakeHelper, withdrawn, HelperRequest{}); reply.ExitCode != 3 || !errors.Is(err, errFake) {
				t.Errorf("answerAgent(withdrawn=%v) = %+v, %v, want the scripted answer", withdrawn, reply, err)
			}
		}
		runConcurrently(8, func(int) { _, _ = a.answerAgent(ctx, fakeEnv, fakeHelper, false, HelperRequest{}) })
		if n := a.answerAgentCalls.count(); n != 12 {
			t.Errorf("answerAgent was recorded %d times, want 12", n)
		}
	})

	t.Run("fakeTunables", func(t *testing.T) {
		zero := &fakeTunables{}
		if zero.convergeInterval(ctx) != settingDefaults.ConvergeInterval || zero.leaseDuration(ctx) != settingDefaults.LeaseDuration ||
			zero.livenessInterval(ctx) != settingDefaults.LivenessInterval || zero.writeTimeout(ctx) != settingDefaults.WriteTimeout {
			t.Error("the zero fakeTunables did not answer the declared defaults")
		}
		if got := zero.helperRetry(ctx); got != 0 || !helperRetryInDomain(got) {
			t.Errorf("the zero fakeTunables answered helperRetry %v, want zero, which is in its domain", got)
		}
		f := newFakeTunables()
		if f.convergeInterval(ctx) != f.ConvergeInterval || f.leaseDuration(ctx) != f.LeaseDuration ||
			f.helperRetry(ctx) != f.HelperRetry || f.livenessInterval(ctx) != f.LivenessInterval ||
			f.writeTimeout(ctx) != f.WriteTimeout {
			t.Error("a setting did not answer the field of the same name")
		}
		for name, d := range map[string]time.Duration{
			"ConvergeInterval": f.ConvergeInterval, "LeaseDuration": f.LeaseDuration, "HelperRetry": f.HelperRetry,
			"LivenessInterval": f.LivenessInterval, "WriteTimeout": f.WriteTimeout,
		} {
			if d <= 0 {
				t.Errorf("newFakeTunables left %s at %v", name, d)
			}
		}
		want := []string{"convergeInterval", "leaseDuration", "helperRetry", "livenessInterval", "writeTimeout"}
		if got := f.calls.all(); !slices.Equal(got, want) {
			t.Errorf("calls = %v, want %v", got, want)
		}
		runConcurrently(8, func(int) { _ = f.writeTimeout(ctx) })
		if n := f.calls.count(); n != 13 {
			t.Errorf("calls recorded %d times, want 13", n)
		}
	})

	t.Run("fakeCredentials", func(t *testing.T) {
		bare := t.Context()
		ctx := openDeliveryDatabase(t, engines[0]).enter(t, "tenant-one")

		refusing := &fakeCredentials{}
		refusing.setCredential(credential.Credential{ID: "c1", Kind: "token", Form: credential.FormValue})
		if kinds, err := refusing.Kinds(bare); kinds != nil || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Kinds without a tenant = %v, %v, want nil and ErrNotFound", kinds, err)
		}
		if cred, err := refusing.Get(bare, "c1"); !reflect.DeepEqual(cred, credential.Credential{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Get without a tenant = %+v, %v, want the zero value and ErrNotFound", cred, err)
		}
		if cred, err := refusing.Create(bare, credential.Spec{Kind: "token"}); !reflect.DeepEqual(cred, credential.Credential{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Create without a tenant = %+v, %v, want the zero value and ErrNotFound", cred, err)
		}
		if cred, err := refusing.Replace(bare, "c1", nil); !reflect.DeepEqual(cred, credential.Credential{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Replace without a tenant = %+v, %v, want the zero value and ErrNotFound", cred, err)
		}
		if cred, err := refusing.Update(bare, "c1", credential.Patch{}); !reflect.DeepEqual(cred, credential.Credential{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Update without a tenant = %+v, %v, want the zero value and ErrNotFound", cred, err)
		}
		if list, err := refusing.List(bare, credential.ListQuery{}); list != nil || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("List without a tenant = %v, %v, want nil and ErrNotFound", list, err)
		}
		if holders, err := refusing.Holders(bare, "c1"); holders != nil || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Holders without a tenant = %v, %v, want nil and ErrNotFound", holders, err)
		}
		for name, err := range map[string]error{
			"Disable": refusing.Disable(bare, "c1"), "Enable": refusing.Enable(bare, "c1"), "Delete": refusing.Delete(bare, "c1", credential.DeleteOptions{}),
		} {
			if !errors.Is(err, credential.ErrNotFound) {
				t.Errorf("%s without a tenant = %v, want ErrNotFound", name, err)
			}
		}
		if cred, err := refusing.Get(ctx, "c1"); err != nil || cred.Version != 0 {
			t.Errorf("Get in a tenant after the refused calls = %+v, %v, want the credential unchanged", cred, err)
		}
		if refusing.getCalls.count() != 2 || refusing.kindsCalls.count() != 1 {
			t.Errorf("Get was recorded %d times and Kinds %d times, want 2 and 1", refusing.getCalls.count(), refusing.kindsCalls.count())
		}

		c := &fakeCredentials{}
		if kinds, err := c.Kinds(ctx); kinds != nil || err != nil {
			t.Errorf("Kinds = %v, %v, want nil, nil", kinds, err)
		}
		if cred, err := c.Get(ctx, "c1"); !reflect.DeepEqual(cred, credential.Credential{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Get of an unregistered ID = %+v, %v, want the zero value and ErrNotFound", cred, err)
		}
		registered := credential.Credential{ID: "c1", Name: "token", Kind: "token", Form: credential.FormValue, Version: 2, State: credential.StateValid}
		c.setCredential(registered)
		if cred, err := c.Get(ctx, "c1"); !reflect.DeepEqual(cred, registered) || err != nil {
			t.Errorf("Get = %+v, %v, want %+v, nil", cred, err, registered)
		}
		c.kindsFn = func(context.Context) ([]credential.KindInfo, error) {
			return []credential.KindInfo{{Name: "token"}}, errFake
		}
		c.getFn = func(_ context.Context, id string) (credential.Credential, error) {
			return credential.Credential{ID: id}, credential.ErrNotFound
		}
		if kinds, err := c.Kinds(ctx); len(kinds) != 1 || kinds[0].Name != "token" || !errors.Is(err, errFake) {
			t.Errorf("Kinds = %+v, %v", kinds, err)
		}
		if cred, err := c.Get(ctx, "c2"); cred.ID != "c2" || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Get = %+v, %v", cred, err)
		}
		if got := c.getCalls.all(); !slices.Equal(got, []string{"c1", "c1", "c2"}) {
			t.Errorf("Get calls = %v", got)
		}
		if n := c.kindsCalls.count(); n != 2 {
			t.Errorf("Kinds was recorded %d times, want 2", n)
		}
		c.getFn = nil
		runConcurrently(8, func(int) { _, _ = c.Get(ctx, "c1"); _, _ = c.Kinds(ctx) })
		if n := c.getCalls.count(); n != 11 {
			t.Errorf("Get was recorded %d times, want 11", n)
		}

		var _ credential.Credentials = c
		if cred, err := c.Create(ctx, credential.Spec{Kind: "token"}); !reflect.DeepEqual(cred, credential.Credential{}) ||
			!errors.Is(err, credential.ErrUnknownKind) {
			t.Errorf("Create = %+v, %v, want the zero value and ErrUnknownKind", cred, err)
		}
		const unknown = "c9"
		if cred, err := c.Replace(ctx, unknown, nil); !reflect.DeepEqual(cred, credential.Credential{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Replace of an unregistered ID = %+v, %v, want the zero value and ErrNotFound", cred, err)
		}
		if cred, err := c.Update(ctx, unknown, credential.Patch{}); !reflect.DeepEqual(cred, credential.Credential{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Update of an unregistered ID = %+v, %v, want the zero value and ErrNotFound", cred, err)
		}
		for name, err := range map[string]error{
			"Disable": c.Disable(ctx, unknown), "Enable": c.Enable(ctx, unknown), "Delete": c.Delete(ctx, unknown, credential.DeleteOptions{}),
		} {
			if !errors.Is(err, credential.ErrNotFound) {
				t.Errorf("%s of an unregistered ID = %v, want ErrNotFound", name, err)
			}
		}
		if holders, err := c.Holders(ctx, unknown); holders != nil || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Holders of an unregistered ID = %v, %v, want nil and ErrNotFound", holders, err)
		}

		replaced, err := c.Replace(ctx, "c1", map[string][]byte{"token": []byte("t1")})
		if err != nil || replaced.Version != 3 || replaced.State != credential.StateValid {
			t.Errorf("Replace = %+v, %v, want version 3 and the valid state", replaced, err)
		}
		name := "renamed"
		updated, err := c.Update(ctx, "c1", credential.Patch{Name: &name})
		if err != nil || updated.Name != name || updated.Version != 3 {
			t.Errorf("Update = %+v, %v, want the new name at version 3", updated, err)
		}
		if c.Disable(ctx, "c1") != nil || c.Enable(ctx, "c1") != nil {
			t.Error("Disable or Enable of a registered credential answered an error")
		}
		if holders, hErr := c.Holders(ctx, "c1"); holders != nil || hErr != nil {
			t.Errorf("Holders = %v, %v, want nil, nil", holders, hErr)
		}
		c.setCredential(credential.Credential{ID: "c0", Kind: "ssh", Owner: credential.Owner{User: "u1"}})
		if list, lErr := c.List(ctx, credential.ListQuery{}); lErr != nil || len(list) != 2 || list[0].ID != "c0" || list[1].ID != "c1" || list[1].Name != name {
			t.Errorf("List = %+v, %v, want c0 then the renamed c1", list, lErr)
		}
		user := credential.Owner{User: "u1"}
		if list, lErr := c.List(ctx, credential.ListQuery{Owner: &user, Kind: "ssh"}); lErr != nil || len(list) != 1 || list[0].ID != "c0" {
			t.Errorf("List of u1's ssh credentials = %+v, %v, want c0", list, lErr)
		}
		if list, lErr := c.List(ctx, credential.ListQuery{Kind: "oauth"}); list != nil || lErr != nil {
			t.Errorf("List of a kind without credentials = %v, %v, want nil, nil", list, lErr)
		}
		if err = c.Delete(ctx, "c1", credential.DeleteOptions{}); err != nil {
			t.Errorf("Delete = %v, want nil", err)
		}
		if _, err = c.Get(ctx, "c1"); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Get after Delete = %v, want ErrNotFound", err)
		}
	})

	t.Run("fakeAuthorizer", func(t *testing.T) {
		bare := t.Context()
		ctx := openDeliveryDatabase(t, engines[0]).enter(t, "tenant-one")

		refusing := &fakeAuthorizer{}
		if providers, err := refusing.Providers(bare); providers != nil || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Providers without a tenant = %v, %v, want nil and ErrNotFound", providers, err)
		}
		if s, err := refusing.Begin(bare, credential.AuthRequest{Provider: "github"}); !reflect.DeepEqual(s, credential.AuthSession{}) ||
			!errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Begin without a tenant = %+v, %v, want the zero value and ErrNotFound", s, err)
		}
		if n := refusing.providersCalls.count(); n != 1 {
			t.Errorf("Providers was recorded %d times, want once", n)
		}

		a := &fakeAuthorizer{}
		if providers, err := a.Providers(ctx); providers != nil || err != nil {
			t.Errorf("Providers = %v, %v, want nil, nil", providers, err)
		}
		a.providersFn = func(context.Context) ([]string, error) { return []string{"github"}, errFake }
		if providers, err := a.Providers(ctx); !slices.Equal(providers, []string{"github"}) || !errors.Is(err, errFake) {
			t.Errorf("Providers = %v, %v", providers, err)
		}
		if n := a.providersCalls.count(); n != 2 {
			t.Errorf("Providers was recorded %d times, want 2", n)
		}
		runConcurrently(8, func(int) { _, _ = a.Providers(ctx) })

		var _ credential.Authorizer = a
		if s, err := a.Begin(ctx, credential.AuthRequest{Provider: "github"}); !reflect.DeepEqual(s, credential.AuthSession{}) ||
			!errors.Is(err, credential.ErrInvalidSpec) {
			t.Errorf("Begin = %+v, %v, want the zero value and ErrInvalidSpec", s, err)
		}
		if cred, err := a.Complete(ctx, credential.Owner{}, "s", "c"); !reflect.DeepEqual(cred, credential.Credential{}) ||
			!errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Complete = %+v, %v, want the zero value and ErrNotFound", cred, err)
		}
		if s, err := a.Poll(ctx, "s"); !reflect.DeepEqual(s, credential.AuthSession{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Poll = %+v, %v, want the zero value and ErrNotFound", s, err)
		}
		if s, err := a.Session(ctx, "s"); !reflect.DeepEqual(s, credential.AuthSession{}) || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Session = %+v, %v, want the zero value and ErrNotFound", s, err)
		}
		if err := a.Cancel(ctx, "s"); !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Cancel = %v, want ErrNotFound", err)
		}
	})

	t.Run("fakeLeaser", func(t *testing.T) {
		outside := t.Context()
		database := openDeliveryDatabase(t, engines[0])
		ctx := database.enter(t, "tenant-one")

		t.Run("refuses without a tenant", func(t *testing.T) {
			for _, l := range []*fakeLeaser{{}, {Unavailable: true}, {LoseOnAcquire: true}} {
				if got, err := l.acquire(outside, fakeEnv, false); got != nil || !errors.Is(err, ErrNotFound) {
					t.Errorf("acquire without a tenant = %v, %v, want nil, ErrNotFound", got, err)
				}
				if n := len(l.handed()); n != 0 {
					t.Errorf("%d leases were handed out without a tenant, want none", n)
				}
			}
		})

		t.Run("refuses an environment only another tenant has a plan row for", func(t *testing.T) {
			other := database.enter(t, "tenant-two")
			row := tablesBarePlanRow(tenant.ID("tenant-two"), fakeEnv.Kind, fakeEnv.ID)
			tablesMustCreate(t, database, "the plan row of tenant-two", &row)
			l := &fakeLeaser{Plans: database.DB()}
			if got, err := l.acquire(ctx, fakeEnv, false); got != nil || !errors.Is(err, ErrNotFound) {
				t.Errorf("acquire with only another tenant's plan row = %v, %v, want nil, ErrNotFound", got, err)
			}
			if got, err := l.acquire(other, fakeEnv, false); got == nil || err != nil {
				t.Errorf("acquire with a plan row = %v, %v, want a lease", got, err)
			}
			if n := len(l.handed()); n != 1 {
				t.Errorf("%d leases were handed out, want only the one for the tenant with the plan row", n)
			}
		})

		t.Run("hands out a held lease unless scripted", func(t *testing.T) {
			l := &fakeLeaser{}
			got, err := l.acquire(ctx, fakeEnv, true)
			if err != nil || got == nil {
				t.Fatalf("acquire = %v, %v, want a lease", got, err)
			}
			lease, ok := got.(*fakeLease)
			if !ok {
				t.Fatalf("the lease is a %T, want *fakeLease", got)
			}
			if err = lease.check(nil); err != nil {
				t.Errorf("check = %v, want nil", err)
			}
			if err = lease.leaseContext().Err(); err != nil {
				t.Errorf("the lease context ended: %v", err)
			}
			if handed := l.handed(); len(handed) != 1 || handed[0] != lease {
				t.Errorf("handed = %v, want the lease", handed)
			}
			if got := l.acquireCalls.all(); !slices.Equal(got, []fakeAcquireCall{{Tenant: "tenant-one", Env: fakeEnv, FG: true}}) {
				t.Errorf("acquire calls = %+v", got)
			}
		})

		t.Run("cannot be taken", func(t *testing.T) {
			l := &fakeLeaser{Unavailable: true}
			if got, err := l.acquire(ctx, fakeEnv, false); got != nil || err != nil {
				t.Errorf("a background acquire = %v, %v, want nil, nil", got, err)
			}
			waiting, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() {
				got, err := l.acquire(waiting, fakeEnv, true)
				if got != nil {
					err = errors.New("a foreground acquire handed out a lease")
				}
				done <- err
			}()
			select {
			case err := <-done:
				t.Fatalf("a foreground acquire returned before its context ended: %v", err)
			case <-time.After(coretest.Scale(50 * time.Millisecond)):
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("a foreground acquire answered %v, want context.Canceled", err)
				}
			case <-time.After(coretest.Scale(5 * time.Second)):
				t.Fatal("a foreground acquire did not return after its context ended")
			}
			if n := len(l.handed()); n != 0 {
				t.Errorf("%d leases were handed out, want none", n)
			}
		})

		t.Run("fails to acquire", func(t *testing.T) {
			l := &fakeLeaser{AcquireErr: ErrNotFound, Unavailable: true}
			if got, err := l.acquire(ctx, fakeEnv, false); got != nil || !errors.Is(err, ErrNotFound) {
				t.Errorf("acquire = %v, %v, want nil, ErrNotFound", got, err)
			}
		})

		t.Run("hands out a lease that is lost or fails its checks", func(t *testing.T) {
			lost := &fakeLeaser{LoseOnAcquire: true}
			got, err := lost.acquire(ctx, fakeEnv, true)
			if err != nil {
				t.Fatalf("acquire: %v", err)
			}
			if got.leaseContext().Err() == nil {
				t.Error("a lease lost on acquire has a live context")
			}
			if err = got.check(nil); !errors.Is(err, errLeaseLost) {
				t.Errorf("check = %v, want errLeaseLost", err)
			}

			failing := &fakeLeaser{CheckErr: errLeaseLost}
			got, err = failing.acquire(ctx, fakeEnv, true)
			if err != nil {
				t.Fatalf("acquire: %v", err)
			}
			if err = got.check(nil); !errors.Is(err, errLeaseLost) {
				t.Errorf("check = %v, want errLeaseLost", err)
			}
			if got.leaseContext().Err() != nil {
				t.Error("failing the checks ended the lease context")
			}
		})

		t.Run("the function field answers instead", func(t *testing.T) {
			l := &fakeLeaser{AcquireErr: errFake}
			l.acquireFn = func(context.Context, Environment, bool) (heldLease, error) { return nil, ErrBusy }
			if got, err := l.acquire(ctx, fakeEnv, false); got != nil || !errors.Is(err, ErrBusy) {
				t.Errorf("acquire = %v, %v, want nil, ErrBusy", got, err)
			}
		})

		t.Run("concurrent calls", func(t *testing.T) {
			l := &fakeLeaser{}
			runConcurrently(8, func(int) { _, _ = l.acquire(ctx, fakeEnv, false) })
			if n := l.acquireCalls.count(); n != 8 {
				t.Errorf("acquire was recorded %d times, want 8", n)
			}
			if n := len(l.handed()); n != 8 {
				t.Errorf("%d leases were handed out, want 8", n)
			}
		})
	})
}

// TestFakeLeaseLoss checks that a fakeLease ends its context and answers
// errLeaseLost from check once it is lost or released, that release may be
// repeated, and that the check and release functions can be scripted.
func TestFakeLeaseLoss(t *testing.T) {
	ctx := t.Context()
	var tx *gorm.DB

	t.Run("a held lease", func(t *testing.T) {
		l := newFakeLease(ctx)
		if err := l.check(tx); err != nil {
			t.Errorf("check = %v, want nil", err)
		}
		if err := l.leaseContext().Err(); err != nil {
			t.Errorf("the lease context ended: %v", err)
		}
		if n := l.checkCalls.count(); n != 1 {
			t.Errorf("check was recorded %d times, want once", n)
		}
	})

	t.Run("a lost lease", func(t *testing.T) {
		l := newFakeLease(ctx)
		l.lose()
		select {
		case <-l.leaseContext().Done():
		case <-time.After(coretest.Scale(5 * time.Second)):
			t.Fatal("the lease context did not end when the lease was lost")
		}
		if err := l.check(tx); !errors.Is(err, errLeaseLost) {
			t.Errorf("check = %v, want errLeaseLost", err)
		}
		l.failChecks(nil)
		if err := l.check(tx); !errors.Is(err, errLeaseLost) {
			t.Errorf("check after failChecks(nil) = %v, want errLeaseLost to stay", err)
		}
		if err := l.release(ctx); err != nil {
			t.Errorf("release = %v, want nil", err)
		}
	})

	t.Run("loss while others are checking", func(t *testing.T) {
		l := newFakeLease(ctx)
		runConcurrently(8, func(i int) {
			if i == 4 {
				l.lose()
			}
			_ = l.check(tx)
		})
		if n := l.checkCalls.count(); n != 8 {
			t.Errorf("check was recorded %d times, want 8", n)
		}
		if err := l.check(tx); !errors.Is(err, errLeaseLost) {
			t.Errorf("check after the loss = %v, want errLeaseLost", err)
		}
	})

	t.Run("failing checks keep the context", func(t *testing.T) {
		l := newFakeLease(ctx)
		l.failChecks(errLeaseLost)
		if err := l.check(tx); !errors.Is(err, errLeaseLost) {
			t.Errorf("check = %v, want errLeaseLost", err)
		}
		if err := l.leaseContext().Err(); err != nil {
			t.Errorf("the lease context ended: %v", err)
		}
	})

	t.Run("release may be repeated and ends the context", func(t *testing.T) {
		l := newFakeLease(ctx)
		for range 2 {
			if err := l.release(ctx); err != nil {
				t.Errorf("release = %v, want nil", err)
			}
		}
		if l.leaseContext().Err() == nil {
			t.Error("the lease context is live after release")
		}
		if n := l.releaseCalls.count(); n != 2 {
			t.Errorf("release was recorded %d times, want 2", n)
		}
		if err := l.check(tx); !errors.Is(err, errLeaseLost) {
			t.Errorf("check after release = %v, want errLeaseLost", err)
		}
	})

	t.Run("the context does not end with the context it was taken with", func(t *testing.T) {
		taken, cancel := context.WithCancel(ctx)
		l := newFakeLease(taken)
		cancel()
		if err := l.leaseContext().Err(); err != nil {
			t.Errorf("the lease context ended with the context it was taken with: %v", err)
		}
	})

	t.Run("scripted check and release", func(t *testing.T) {
		l := newFakeLease(ctx)
		l.checkFn = func(*gorm.DB) error { return errFake }
		l.releaseFn = func(context.Context) error { return errFake }
		l.lose()
		if err := l.check(tx); !errors.Is(err, errFake) {
			t.Errorf("check = %v, want the scripted error", err)
		}
		if err := l.release(ctx); !errors.Is(err, errFake) {
			t.Errorf("release = %v, want the scripted error", err)
		}
	})
}

// TestFakeAuditRecords checks that fakeAudit records a copy of every entry in
// order, answers what recordFn answers and may be called concurrently.
func TestFakeAuditRecords(t *testing.T) {
	ctx := t.Context()
	a := &fakeAudit{}
	detail := map[string]string{"path": "/h"}
	if err := a.Record(ctx, audit.Entry{Action: "one", Object: "sandbox:e1", Outcome: audit.OutcomeSuccess, Detail: detail}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	detail["path"] = "changed"
	a.recordFn = func(_ context.Context, e audit.Entry) error {
		if e.Action != "two" {
			t.Errorf("the function got %q", e.Action)
		}
		return audit.ErrWriteFailed
	}
	if err := a.Record(ctx, audit.Entry{Action: "two"}); !errors.Is(err, audit.ErrWriteFailed) {
		t.Errorf("Record = %v, want audit.ErrWriteFailed", err)
	}
	got := a.taken()
	if len(got) != 2 || got[0].Action != "one" || got[0].Object != "sandbox:e1" || got[0].Detail["path"] != "/h" || got[1].Action != "two" {
		t.Errorf("taken = %+v", got)
	}
	got[0].Action = "changed"
	if a.taken()[0].Action != "one" {
		t.Error("taken handed out the double's own slice")
	}

	a.recordFn = nil
	runConcurrently(8, func(int) { _ = a.Record(ctx, audit.Entry{Action: "many"}) })
	if n := len(a.taken()); n != 10 {
		t.Errorf("%d entries were recorded, want 10", n)
	}
}

// TestNewTestDeliveriesSwapsSeams checks, on every engine, that
// newTestDeliveries replaces the four seams with doubles, the carrier table with
// one fakeCarrier, and the dependencies with doubles, keeps the answers seam,
// and that the options keep a real constructor or replace what is supplied.
func TestNewTestDeliveriesSwapsSeams(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		td := newTestDeliveries(t, e)
		d := td.d
		if d.db == nil || td.engine.name != e.name {
			t.Errorf("the delivery has no database or the engine is %q", td.engine.name)
		}
		if td.converger == nil || d.converger != converger(td.converger) {
			t.Errorf("the converger is %T, want the double", d.converger)
		}
		if td.leases == nil || d.leases != leaser(td.leases) {
			t.Errorf("the leaser is %T, want the double", d.leases)
		}
		if td.queue == nil || d.queue != holderQueue(td.queue) {
			t.Errorf("the holder queue is %T, want the double", d.queue)
		}
		if td.agent == nil || d.agent != agentAnswerer(td.agent) {
			t.Errorf("the agent answerer is %T, want the double", d.agent)
		}
		if td.tunables == nil || d.tunables != tunables(td.tunables) {
			t.Errorf("the tunables are %T, want the double", d.tunables)
		}
		if td.uses == nil || d.uses != credential.Uses(td.uses) {
			t.Errorf("the uses are %T, want the double", d.uses)
		}
		if td.creds == nil || d.creds != credential.Credentials(td.creds) {
			t.Errorf("the credentials are %T, want the double", d.creds)
		}
		if td.authorizer == nil || d.authorizer != credential.Authorizer(td.authorizer) {
			t.Errorf("the authorizer is %T, want the double", d.authorizer)
		}
		if td.audit == nil || d.audit != audit.Audit(td.audit) {
			t.Errorf("the audit is %T, want the double", d.audit)
		}
		if td.manual == nil || d.clock != td.clock || !d.clock.Now().Equal(testEpoch) {
			t.Errorf("the clock is %v, want a manual clock at %v", d.clock.Now(), testEpoch)
		}
		if d.bus != nil || d.outbox != nil {
			t.Errorf("the bus %v or the outbox %v is set without an option", d.bus, d.outbox)
		}

		if td.carrier == nil {
			t.Fatal("the default carrier is nil")
		}
		found, ok := d.carriers.carrier(fakeCarrierKind)
		if !ok || found != Carrier(td.carrier) {
			t.Errorf("the carrier table found %v, %v, want the double", found, ok)
		}
		if list := d.carriers.list(); len(list) != 1 || list[0] != Carrier(td.carrier) {
			t.Errorf("the carrier table lists %v, want only the double", list)
		}

		// The answers seam is the real one: it writes through the audit double.
		if reflect.TypeOf(d.answers) != reflect.TypeOf(newAnswerAudit(d)) {
			t.Errorf("the answers seam is %T, want the real implementation", d.answers)
		}
		d.answers.record(td.seeded(t), fakeEnv, answerRecord{Path: "/h", Protocol: "plain", Result: answerGiven})
		entries := td.audit.taken()
		if len(entries) != 1 || entries[0].Action != auditHelperAnswered || entries[0].Object != "sandbox:env-1" ||
			entries[0].Outcome != audit.OutcomeSuccess {
			t.Errorf("the audit double recorded %+v", entries)
		}

		// The doubles are wired where the delivery reaches them. Without a
		// tenant the converger and the leaser refuse, and both also refuse an
		// environment the tenant has no plan row for.
		if err := d.converger.converge(t.Context(), fakeEnv, true); !errors.Is(err, ErrNotFound) {
			t.Errorf("converge without a tenant = %v, want ErrNotFound", err)
		}
		ctx := td.enter(t, "tenant-one")
		if err := d.converger.converge(ctx, fakeEnv, true); !errors.Is(err, ErrNotFound) {
			t.Errorf("converge without a plan row = %v, want ErrNotFound", err)
		}
		if lease, err := d.leases.acquire(t.Context(), fakeEnv, false); lease != nil || !errors.Is(err, ErrNotFound) {
			t.Errorf("acquire without a tenant = %v, %v, want nil, ErrNotFound", lease, err)
		}
		if lease, err := d.leases.acquire(ctx, fakeEnv, false); lease != nil || !errors.Is(err, ErrNotFound) {
			t.Errorf("acquire without a plan row = %v, %v, want nil, ErrNotFound", lease, err)
		}
		planned := tablesBarePlanRow(tenant.ID("tenant-one"), fakeEnv.Kind, fakeEnv.ID)
		tablesMustCreate(t, td.database, "the plan row of the environment", &planned)
		if err := d.converger.converge(ctx, fakeEnv, true); err != nil {
			t.Errorf("converge with a plan row = %v, want nil", err)
		}
		if got := td.converger.convergeCalls.all(); !slices.Equal(got, []fakeConvergeCall{
			{Env: fakeEnv, FG: true}, {Tenant: "tenant-one", Env: fakeEnv, FG: true}, {Tenant: "tenant-one", Env: fakeEnv, FG: true},
		}) {
			t.Errorf("converge calls = %+v", got)
		}
		lease, err := d.leases.acquire(ctx, fakeEnv, false)
		if err != nil || lease == nil {
			t.Fatalf("acquire with a plan row = %v, %v, want a lease", lease, err)
		}
		if got := td.leases.acquireCalls.all(); !slices.Equal(got, []fakeAcquireCall{
			{Env: fakeEnv}, {Tenant: "tenant-one", Env: fakeEnv}, {Tenant: "tenant-one", Env: fakeEnv},
		}) {
			t.Errorf("acquire calls = %+v", got)
		}
		if n := len(td.leases.handed()); n != 1 {
			t.Errorf("%d leases were handed out, want only the one for the planned environment", n)
		}
		if err = lease.release(ctx); err != nil {
			t.Errorf("release = %v", err)
		}
		d.queue.push("tenant-one", fakeEnv)
		if got := td.queue.pushCalls.all(); !slices.Equal(got, []fakePushCall{{Tenant: "tenant-one", Env: fakeEnv}}) {
			t.Errorf("push calls = %+v", got)
		}
		if reply, err := d.agent.answerAgent(ctx, fakeEnv, fakeHelper, false, HelperRequest{Path: "/h"}); err != nil ||
			!reflect.DeepEqual(reply, HelperReply{Stdout: []byte{fakeAgentFailure}}) {
			t.Errorf("answerAgent = %+v, %v, want the agent's failure reply, nil", reply, err)
		}
		if n := td.agent.answerAgentCalls.count(); n != 1 {
			t.Errorf("answerAgent was recorded %d times, want once", n)
		}
		// The uses double tells a context marked by tenant.CrossTenant from one
		// without a tenant through the delivery's database.
		if err := td.uses.Hold(ctx, fakeEnv, credential.HoldOptions{}, nil); err != nil {
			t.Fatalf("Hold = %v", err)
		}
		want := []credential.HolderSequence{{Tenant: "tenant-one", Holder: fakeEnv}}
		if seqs, _, err := d.uses.Sequences(tenant.CrossTenant(t.Context()), fakeEnv.Kind, "", 0); err != nil || !slices.Equal(seqs, want) {
			t.Errorf("Sequences across tenants = %+v, %v, want %+v", seqs, err, want)
		}
		if seqs, _, err := d.uses.Sequences(t.Context(), fakeEnv.Kind, "", 0); seqs != nil || !errors.Is(err, credential.ErrNotFound) {
			t.Errorf("Sequences without a tenant = %+v, %v, want nil and ErrNotFound", seqs, err)
		}

		t.Run("options keep real constructors", func(t *testing.T) {
			kept := newTestDeliveries(t, e, withRealConstructors("newConverger", "newHolderQueue"))
			if kept.converger != nil || kept.queue != nil {
				t.Error("a double was installed for a seam whose real constructor was kept")
			}
			if reflect.TypeOf(kept.d.converger) != reflect.TypeOf(newConverger(kept.d)) ||
				reflect.TypeOf(kept.d.queue) != reflect.TypeOf(newHolderQueue(kept.d)) {
				t.Errorf("the kept seams are %T and %T", kept.d.converger, kept.d.queue)
			}
			if kept.leases == nil || kept.agent == nil {
				t.Error("a seam that was not named lost its double")
			}
		})

		t.Run("options replace what is supplied", func(t *testing.T) {
			tun := &fakeTunables{ConvergeInterval: time.Second}
			uses, creds, auth := &fakeUses{}, &fakeCredentials{}, &fakeAuthorizer{}
			sink := &fakeAudit{}
			clk := clocktest.New(testEpoch.Add(time.Hour))
			own := newFakeCarrier("local")
			second := newFakeCarrier("sandbox")
			bus, box := identityBus{}, identityOutbox{}
			logger := slog.New(slog.DiscardHandler)
			reader, meter := readerFor(t)
			cfg := config{helpers: map[string][]byte{"arm64": []byte("h")}}
			td := newTestDeliveries(t, e,
				withConfig(cfg), withTunables(tun), withClock(clk), withLogger(logger), withMeter(meter),
				withUses(uses), withCredentials(creds), withAuthorizer(auth), withAudit(sink),
				withBus(bus), withOutbox(box), withCarriers(own, second),
			)
			d := td.d
			if string(d.cfg.helpers["arm64"]) != "h" || d.tunables != tunables(tun) || td.tunables != tun ||
				d.clock != clk || td.manual != clk || d.logger != logger {
				t.Error("a supplied config, tunables, clock or logger was not kept")
			}
			d.recordDelivery(ctx, "local", "file", "written")
			points := sumPoints(t, collected(t, reader, "credential.deliveries"))
			if len(points) != 1 || points[0].Value != 1 || labelsOf(points[0].Attributes)["carrier"] != "local" {
				t.Errorf("the supplied meter did not receive the delivery count: %+v", points)
			}
			if d.uses != credential.Uses(uses) || td.uses != uses || d.creds != credential.Credentials(creds) || td.creds != creds ||
				d.authorizer != credential.Authorizer(auth) || td.authorizer != auth ||
				d.audit != audit.Audit(sink) || td.audit != sink {
				t.Error("a supplied dependency was not kept")
			}
			if d.bus != event.Bus(bus) || d.outbox != outbox.Outbox(box) {
				t.Errorf("the bus %v or the outbox %v was not kept", d.bus, d.outbox)
			}
			if td.carrier != nil {
				t.Error("the default carrier was kept next to the supplied ones")
			}
			if got, ok := d.carriers.carrier("local"); !ok || got != Carrier(own) {
				t.Errorf("the carrier table found %v, %v for local", got, ok)
			}
			if list := d.carriers.list(); len(list) != 2 || list[0] != Carrier(own) || list[1] != Carrier(second) {
				t.Errorf("the carrier table lists %v, want local then sandbox", list)
			}

			plain := newTestDeliveries(t, e, withAudit(nil), withCarriers())
			if plain.d.audit != nil || plain.audit != nil {
				t.Error("withAudit(nil) left an audit capability")
			}
			if list := plain.d.carriers.list(); len(list) != 0 {
				t.Errorf("withCarriers() left %d carriers", len(list))
			}
		})
	})
}
