package manager

import (
	"context"
	"errors"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

const (
	holdValidationTenant = "t-validate"
	holdValidationOther  = "t-other"
)

var (
	holdValidationHolder = credential.Holder{Kind: "agent", ID: "a1"}
	holdValidationParams = map[string]string{"scope": "repo"}
)

// holdValidationForms are the two callers of holdValidate: Hold checks against
// the holder's rows, Preview against no holder.
var holdValidationForms = []struct {
	name string
	hold bool
}{
	{"hold", true},
	{"preview", false},
}

// holdValidationKinds declares a shared, a per-holder and a static value
// kind, a directory kind and a signing kind.
func holdValidationKinds(signer credential.Signer) []core.Resource[credential.Kind] {
	return []core.Resource[credential.Kind]{
		renewerResource("shared", newSharedRenewer()),
		renewerResource("per-holder", newPerHolderRenewer()),
		renewerResource("static", nil),
		dirResource("dir", newTestDirKind()),
		signerResource("signing", signer),
	}
}

// newHoldValidationManager builds a test manager with holdValidationKinds and
// returns it with a context in holdValidationTenant.
func newHoldValidationManager(t *testing.T, e engine) (*testManager, context.Context) {
	t.Helper()
	tm := newTestManager(t, e, withKinds(holdValidationKinds(newTestSigner())...))
	return tm, tm.enter(t, holdValidationTenant)
}

// holdValidation runs holdValidate in holdValidationTenant against the rows of
// holdValidationHolder when hold is set and against no holder otherwise.
func holdValidation(t *testing.T, tm *testManager, ctx context.Context, hold bool, o credential.HoldOptions,
	uses map[string]credential.Use,
) error {
	t.Helper()
	var cur holdCurrent
	if hold {
		var err error
		if cur, err = holdLoad(tm.m.db.WithContext(ctx), holdValidationTenant, holdValidationHolder); err != nil {
			t.Fatalf("loading the holder: %v", err)
		}
	}
	_, err := tm.m.holdValidate(ctx, holdValidationTenant, cur, o, uses)
	return err
}

// holdValidationExpect fails the case unless err is nil when want is nil, and
// otherwise wraps want and not the other sentinel of holdValidate.
func holdValidationExpect(t *testing.T, err, want error) {
	t.Helper()
	if want == nil {
		if err != nil {
			t.Fatalf("holdValidate answered %v, want nil", err)
		}
		return
	}
	other := credential.ErrNotPermitted
	if errors.Is(want, credential.ErrNotPermitted) {
		other = credential.ErrInvalidUse
	}
	if !errors.Is(err, want) || errors.Is(err, other) {
		t.Fatalf("holdValidate answered %v, want an error wrapping only %v", err, want)
	}
}

// holdValidationUser is the run identity of this process.
func holdValidationUser() *credential.User {
	return &credential.User{UID: os.Getuid(), GID: os.Getgid()}
}

// holdValidationHolderRow builds the holder row of holdValidationHolder that
// acts on behalf of onBehalfOf.
func holdValidationHolderRow(onBehalfOf string) *holderRow {
	return &holderRow{
		TenantID: holdValidationTenant, Kind: holdValidationHolder.Kind, ID: holdValidationHolder.ID,
		Sequence: 1, OnBehalfOf: onBehalfOf,
	}
}

// holdValidationOwned builds a per-holder credential of holdValidationTenant
// owned by owner.
func holdValidationOwned(id, owner string, unattended bool) *credentialRow {
	row := useCredentialRow(holdValidationTenant, id, "per-holder", credential.FormValue)
	row.OwnerUser = owner
	row.Unattended = unattended
	return row
}

// TestHoldValidationUnknownCredential checks that a use of a credential that
// does not exist, or exists only in another tenant, is invalid.
func TestHoldValidationUnknownCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldValidationManager(t, e)
		useSeed(t, tm,
			useCredentialRow(holdValidationTenant, "c1", "static", credential.FormValue),
			useCredentialRow(holdValidationOther, "c-other", "static", credential.FormValue),
		)
		for _, form := range holdValidationForms {
			t.Run(form.name, func(t *testing.T) {
				for _, c := range []struct {
					credential string
					want       error
				}{
					{"c1", nil},
					{"missing", credential.ErrInvalidUse},
					{"c-other", credential.ErrInvalidUse},
					{"", credential.ErrInvalidUse},
				} {
					err := holdValidation(t, tm, ctx, form.hold, credential.HoldOptions{},
						map[string]credential.Use{"a": {Credential: c.credential}})
					holdValidationExpect(t, err, c.want)
				}
			})
		}
	})
}

// TestHoldValidationDeletedAliasStays checks that an alias whose use row marks
// its credential deleted passes Hold unchanged, and nothing else does.
func TestHoldValidationDeletedAliasStays(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldValidationManager(t, e)
		kept := useUseRow(holdValidationTenant, holdValidationHolder, "kept", "gone")
		kept.CredentialDeleted = true
		useSeed(t, tm, holdValidationHolderRow(""), kept,
			useUseRow(holdValidationTenant, holdValidationHolder, "stale", "gone-unmarked"))

		for _, c := range []struct {
			name string
			hold bool
			uses map[string]credential.Use
			want error
		}{
			{"hold keeps the deleted alias", true, map[string]credential.Use{"kept": {Credential: "gone"}}, nil},
			{"hold repoints the deleted alias", true, map[string]credential.Use{"kept": {Credential: "gone-too"}}, credential.ErrInvalidUse},
			{"hold keeps an unmarked alias", true, map[string]credential.Use{"stale": {Credential: "gone-unmarked"}}, credential.ErrInvalidUse},
			{"preview has no use row", false, map[string]credential.Use{"kept": {Credential: "gone"}}, credential.ErrInvalidUse},
		} {
			t.Run(c.name, func(t *testing.T) {
				holdValidationExpect(t, holdValidation(t, tm, ctx, c.hold, credential.HoldOptions{}, c.uses), c.want)
			})
		}
	})
}

// TestHoldValidationParamsOnSharedValue checks that params are refused for a
// credential whose kind does not issue values per holder.
func TestHoldValidationParamsOnSharedValue(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldValidationManager(t, e)
		useSeed(t, tm,
			useCredentialRow(holdValidationTenant, "c-shared", "shared", credential.FormValue),
			useCredentialRow(holdValidationTenant, "c-static", "static", credential.FormValue),
			useCredentialRow(holdValidationTenant, "c-per", "per-holder", credential.FormValue),
			useCredentialRow(holdValidationTenant, "c-dir", "dir", credential.FormDirectory),
			useCredentialRow(holdValidationTenant, "c-missing-kind", "undeclared", credential.FormValue),
		)
		o := credential.HoldOptions{User: holdValidationUser()}
		for _, form := range holdValidationForms {
			t.Run(form.name, func(t *testing.T) {
				for _, c := range []struct {
					use  credential.Use
					want error
				}{
					{credential.Use{Credential: "c-shared", Params: holdValidationParams}, credential.ErrInvalidUse},
					{credential.Use{Credential: "c-static", Params: holdValidationParams}, credential.ErrInvalidUse},
					{credential.Use{Credential: "c-dir", Params: holdValidationParams}, credential.ErrInvalidUse},
					{credential.Use{Credential: "c-per", Params: holdValidationParams}, nil},
					{credential.Use{Credential: "c-shared"}, nil},
					{credential.Use{Credential: "c-shared", Params: map[string]string{}}, nil},
					{credential.Use{Credential: "c-missing-kind", Params: holdValidationParams}, nil},
				} {
					err := holdValidation(t, tm, ctx, form.hold, o, map[string]credential.Use{"a": c.use})
					holdValidationExpect(t, err, c.want)
				}
			})
		}
	})
}

// TestHoldValidationParamsOnSigning checks that a signing credential refuses
// params and is otherwise held whether or not it can sign.
func TestHoldValidationParamsOnSigning(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		signer := newTestSigner()
		signer.availableFn = func(context.Context, credential.Support, map[string][]byte) (credential.Reason, bool) {
			return credential.ReasonProviderMissing, false
		}
		tm := newTestManager(t, e, withKinds(holdValidationKinds(signer)...))
		ctx := tm.enter(t, holdValidationTenant)
		stopped := useCredentialRow(holdValidationTenant, "c-sign-stopped", "signing", credential.FormSigning)
		stopped.Disabled = true
		stopped.AccountDisabled = true
		useSeed(t, tm, useCredentialRow(holdValidationTenant, "c-sign", "signing", credential.FormSigning), stopped)
		for _, form := range holdValidationForms {
			t.Run(form.name, func(t *testing.T) {
				for _, c := range []struct {
					use  credential.Use
					want error
				}{
					{credential.Use{Credential: "c-sign", Params: holdValidationParams}, credential.ErrInvalidUse},
					{credential.Use{Credential: "c-sign"}, nil},
					{credential.Use{Credential: "c-sign-stopped"}, nil},
				} {
					err := holdValidation(t, tm, ctx, form.hold, credential.HoldOptions{}, map[string]credential.Use{"key": c.use})
					holdValidationExpect(t, err, c.want)
				}
			})
		}
	})
}

// TestHoldValidationRenewBeforeDomain checks that RenewBefore is zero or lies
// strictly between 0 and 1.
func TestHoldValidationRenewBeforeDomain(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldValidationManager(t, e)
		useSeed(t, tm, useCredentialRow(holdValidationTenant, "c-per", "per-holder", credential.FormValue))
		for _, form := range holdValidationForms {
			t.Run(form.name, func(t *testing.T) {
				for _, c := range []struct {
					ratio float64
					want  error
				}{
					{0, nil},
					{0.5, nil},
					{0.999, nil},
					{1, credential.ErrInvalidUse},
					{1.5, credential.ErrInvalidUse},
					{-0.1, credential.ErrInvalidUse},
					{math.NaN(), credential.ErrInvalidUse},
					{math.Inf(1), credential.ErrInvalidUse},
				} {
					err := holdValidation(t, tm, ctx, form.hold, credential.HoldOptions{},
						map[string]credential.Use{"a": {Credential: "c-per", RenewBefore: c.ratio}})
					holdValidationExpect(t, err, c.want)
				}
			})
		}
	})
}

// TestHoldValidationDirectoryUser checks that a directory credential needs a
// run identity with this process's uid that matches the identity recorded on
// the credential.
func TestHoldValidationDirectoryUser(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldValidationManager(t, e)
		uid, gid := int64(os.Getuid()), int64(os.Getgid())
		recorded := useCredentialRow(holdValidationTenant, "c-dir-run", "dir", credential.FormDirectory)
		recorded.RunUID, recorded.RunGID = new(uid), new(gid)
		otherUID := useCredentialRow(holdValidationTenant, "c-dir-uid", "dir", credential.FormDirectory)
		otherUID.RunUID, otherUID.RunGID = new(uid+1), new(gid)
		otherGID := useCredentialRow(holdValidationTenant, "c-dir-gid", "dir", credential.FormDirectory)
		otherGID.RunUID, otherGID.RunGID = new(uid), new(gid+1)
		useSeed(t, tm, useCredentialRow(holdValidationTenant, "c-dir", "dir", credential.FormDirectory),
			recorded, otherUID, otherGID,
			useCredentialRow(holdValidationTenant, "c-value", "static", credential.FormValue))

		process := holdValidationUser()
		stranger := &credential.User{UID: process.UID + 1, GID: process.GID}
		for _, form := range holdValidationForms {
			t.Run(form.name, func(t *testing.T) {
				for _, c := range []struct {
					name       string
					user       *credential.User
					credential string
					want       error
				}{
					{"no user", nil, "c-dir", credential.ErrInvalidUse},
					{"another uid", stranger, "c-dir", credential.ErrInvalidUse},
					{"nothing recorded", process, "c-dir", nil},
					{"recorded the same", process, "c-dir-run", nil},
					{"recorded another uid", process, "c-dir-uid", credential.ErrInvalidUse},
					{"recorded another gid", process, "c-dir-gid", credential.ErrInvalidUse},
					{"value credential", nil, "c-value", nil},
				} {
					t.Run(c.name, func(t *testing.T) {
						err := holdValidation(t, tm, ctx, form.hold, credential.HoldOptions{User: c.user},
							map[string]credential.Use{"a": {Credential: c.credential}})
						holdValidationExpect(t, err, c.want)
					})
				}
			})
		}
	})
}

// TestHoldValidationDeletingCredential checks that a credential being deleted
// takes no new or repointed alias and keeps the alias it already had.
func TestHoldValidationDeletingCredential(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldValidationManager(t, e)
		deleting := useCredentialRow(holdValidationTenant, "c-del", "per-holder", credential.FormValue)
		deleting.Deleting = true
		useSeed(t, tm, deleting,
			useCredentialRow(holdValidationTenant, "c-live", "per-holder", credential.FormValue),
			holdValidationHolderRow(""),
			useUseRow(holdValidationTenant, holdValidationHolder, "old", "c-del"),
			useUseRow(holdValidationTenant, holdValidationHolder, "moved", "c-live"))

		for _, c := range []struct {
			name string
			hold bool
			uses map[string]credential.Use
			want error
		}{
			{"hold keeps the alias", true, map[string]credential.Use{"old": {Credential: "c-del"}}, nil},
			{"hold changes only params", true, map[string]credential.Use{"old": {Credential: "c-del", Params: holdValidationParams}}, nil},
			{"hold adds an alias", true, map[string]credential.Use{"new": {Credential: "c-del"}}, credential.ErrInvalidUse},
			{"hold repoints an alias", true, map[string]credential.Use{"moved": {Credential: "c-del"}}, credential.ErrInvalidUse},
			{"preview", false, map[string]credential.Use{"old": {Credential: "c-del"}}, credential.ErrInvalidUse},
		} {
			t.Run(c.name, func(t *testing.T) {
				holdValidationExpect(t, holdValidation(t, tm, ctx, c.hold, credential.HoldOptions{}, c.uses), c.want)
			})
		}
	})
}

// TestHoldPermissionUserLevel checks the use of a user's credential with its
// owner present, with the owner absent and unattended use allowed or not, and
// on behalf of another member.
func TestHoldPermissionUserLevel(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldValidationManager(t, e)
		useSeed(t, tm, holdValidationOwned("c-alice", "alice", false), holdValidationOwned("c-alice-unattended", "alice", true))
		for _, form := range holdValidationForms {
			t.Run(form.name, func(t *testing.T) {
				for _, c := range []struct {
					name       string
					onBehalfOf string
					credential string
					want       error
				}{
					{"owner present", "alice", "c-alice", nil},
					{"owner absent, allowed", "", "c-alice-unattended", nil},
					{"owner absent, not allowed", "", "c-alice", credential.ErrNotPermitted},
					{"another member", "bob", "c-alice", credential.ErrNotPermitted},
				} {
					t.Run(c.name, func(t *testing.T) {
						err := holdValidation(t, tm, ctx, form.hold, credential.HoldOptions{OnBehalfOf: c.onBehalfOf},
							map[string]credential.Use{"a": {Credential: c.credential}})
						holdValidationExpect(t, err, c.want)
					})
				}
			})
		}
	})
}

// TestHoldPermissionOnlyNewOrRepointedAliases checks that permission is judged
// for new and repointed aliases and not for an alias whose params or ratio
// alone changed.
func TestHoldPermissionOnlyNewOrRepointedAliases(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldValidationManager(t, e)
		useSeed(t, tm, holdValidationOwned("c-alice", "alice", false), holdValidationOwned("c-alice-2", "alice", false),
			holdValidationHolderRow(""), useUseRow(holdValidationTenant, holdValidationHolder, "git", "c-alice"))

		for _, c := range []struct {
			name string
			hold bool
			uses map[string]credential.Use
			want error
		}{
			{"unchanged", true, map[string]credential.Use{"git": {Credential: "c-alice"}}, nil},
			{"params changed", true, map[string]credential.Use{"git": {Credential: "c-alice", Params: holdValidationParams}}, nil},
			{"ratio changed", true, map[string]credential.Use{"git": {Credential: "c-alice", RenewBefore: 0.5}}, nil},
			{"repointed", true, map[string]credential.Use{"git": {Credential: "c-alice-2"}}, credential.ErrNotPermitted},
			{"new alias", true, map[string]credential.Use{"git": {Credential: "c-alice"}, "new": {Credential: "c-alice"}}, credential.ErrNotPermitted},
			{"preview", false, map[string]credential.Use{"git": {Credential: "c-alice"}}, credential.ErrNotPermitted},
		} {
			t.Run(c.name, func(t *testing.T) {
				holdValidationExpect(t, holdValidation(t, tm, ctx, c.hold, credential.HoldOptions{}, c.uses), c.want)
			})
		}
	})
}

// TestHoldPermissionTenantLevel checks that a tenant credential is permitted
// whoever the call acts for.
func TestHoldPermissionTenantLevel(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldValidationManager(t, e)
		useSeed(t, tm, useCredentialRow(holdValidationTenant, "c-tenant", "per-holder", credential.FormValue))
		for _, form := range holdValidationForms {
			t.Run(form.name, func(t *testing.T) {
				for _, onBehalfOf := range []string{"", "alice", "bob"} {
					err := holdValidation(t, tm, ctx, form.hold, credential.HoldOptions{OnBehalfOf: onBehalfOf},
						map[string]credential.Use{"a": {Credential: "c-tenant"}})
					holdValidationExpect(t, err, nil)
				}
			})
		}
	})
}

// TestHoldOnBehalfOfOneUserPerHolder checks that a holder that acts for one
// user refuses another, that an empty OnBehalfOf is not a change of user, and
// that validating writes nothing.
func TestHoldOnBehalfOfOneUserPerHolder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldValidationManager(t, e)
		useSeed(t, tm, useCredentialRow(holdValidationTenant, "c-tenant", "per-holder", credential.FormValue),
			holdValidationHolderRow("alice"), useUseRow(holdValidationTenant, holdValidationHolder, "git", "c-tenant"))
		held := map[string]credential.Use{"git": {Credential: "c-tenant"}}

		for _, c := range []struct {
			name       string
			hold       bool
			onBehalfOf string
			uses       map[string]credential.Use
			want       error
		}{
			{"another user", true, "bob", held, credential.ErrNotPermitted},
			{"another user, empty set", true, "bob", nil, credential.ErrNotPermitted},
			{"no user", true, "", held, nil},
			{"the same user", true, "alice", held, nil},
			{"preview has no holder", false, "bob", held, nil},
		} {
			t.Run(c.name, func(t *testing.T) {
				err := holdValidation(t, tm, ctx, c.hold, credential.HoldOptions{OnBehalfOf: c.onBehalfOf}, c.uses)
				holdValidationExpect(t, err, c.want)
			})
		}
		cur, err := holdLoad(tm.m.db.WithContext(ctx), holdValidationTenant, holdValidationHolder)
		if err != nil {
			t.Fatalf("loading the holder: %v", err)
		}
		if cur.holder == nil || cur.holder.OnBehalfOf != "alice" {
			t.Fatalf("after validating, the holder row is %+v, want one on behalf of alice", cur.holder)
		}

		other := credential.Holder{Kind: holdValidationHolder.Kind, ID: "a2"}
		useSeed(t, tm, &holderRow{TenantID: tenant.ID(holdValidationTenant), Kind: other.Kind, ID: other.ID, Sequence: 1})
		cur, err = holdLoad(tm.m.db.WithContext(ctx), holdValidationTenant, other)
		if err != nil {
			t.Fatalf("loading the holder: %v", err)
		}
		_, err = tm.m.holdValidate(ctx, holdValidationTenant, cur, credential.HoldOptions{OnBehalfOf: "bob"}, held)
		holdValidationExpect(t, err, nil)
	})
}

// TestHoldValidationErrorsCarryNoParams checks that no refusal of holdValidate
// carries the keys or values of the params it was given.
func TestHoldValidationErrorsCarryNoParams(t *testing.T) {
	const secretKey, secretValue = "hold-validation-secret-key", "hold-validation-secret-value"
	params := map[string]string{secretKey: secretValue}
	forEachEngine(t, func(t *testing.T, e engine) {
		tm, ctx := newHoldValidationManager(t, e)
		deleting := useCredentialRow(holdValidationTenant, "c-del", "per-holder", credential.FormValue)
		deleting.Deleting = true
		useSeed(t, tm, deleting, holdValidationOwned("c-alice", "alice", false),
			useCredentialRow(holdValidationTenant, "c-shared", "shared", credential.FormValue),
			useCredentialRow(holdValidationTenant, "c-static", "static", credential.FormValue))

		for _, id := range []string{"c-shared", "c-static", "missing", "c-del", "c-alice"} {
			t.Run(id, func(t *testing.T) {
				err := holdValidation(t, tm, ctx, true, credential.HoldOptions{},
					map[string]credential.Use{"a": {Credential: id, Params: params}})
				if err == nil {
					t.Fatal("holdValidate accepted the use, want a refusal")
				}
				if text := err.Error(); strings.Contains(text, secretKey) || strings.Contains(text, secretValue) {
					t.Fatalf("the refusal %q carries the params", text)
				}
			})
		}
	})
}
