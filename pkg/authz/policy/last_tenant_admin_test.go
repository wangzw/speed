package policy

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/dbtest"
	"github.com/vislake/speed/pkg/log"
)

type stubAccounts struct {
	authn.Accounts
	kinds   map[string]authn.AccountKind
	invalid map[string]bool
	err     error
	calls   []string
}

func (a *stubAccounts) Get(_ context.Context, id authn.AccountID) (authn.Account, error) {
	a.calls = append(a.calls, id.String())
	if a.err != nil {
		return authn.Account{}, a.err
	}
	if a.invalid[id.String()] {
		return authn.Account{}, authn.ErrInvalidAccountID
	}
	kind, ok := a.kinds[id.String()]
	if !ok {
		return authn.Account{}, authn.ErrAccountNotFound
	}
	return authn.Account{ID: id, Kind: kind}, nil
}

func tenantAdminFixture(t *testing.T, kinds map[string]authn.AccountKind, holders ...string) *fixture {
	t.Helper()
	f := newFixture(t)
	ctx := t.Context()
	mustPutRole(t, ctx, f, "acme", string(authz.TenantAdminRole))
	for _, holder := range holders {
		mustPutBinding(t, ctx, f, "acme", holder, string(authz.TenantAdminRole))
	}
	f.accounts = &stubAccounts{kinds: kinds}
	return f
}

// TestTheLastTenantAdminCountsOnlyUserAccounts checks that the last tenant administrator counts only user accounts.
func TestTheLastTenantAdminCountsOnlyUserAccounts(t *testing.T) {
	f := tenantAdminFixture(t, map[string]authn.AccountKind{
		"user-1": authn.KindUser,
		"svc-1":  authn.KindService,
	}, "user-1", "svc-1")
	ctx := t.Context()

	if err := f.DeleteBinding(ctx, "acme", "user-1", authz.TenantAdminRole); !errors.Is(err, authz.ErrLastTenantAdmin) {
		t.Fatalf("deleting the only user tenant administrator beside a service account gave %v, want ErrLastTenantAdmin", err)
	}
	if got := f.bindingsOf(t, "acme", "user-1"); len(got) != 1 {
		t.Fatalf("the refused delete removed the user's binding: %+v", got)
	}
	if err := f.CheckMembershipRemoval(ctx, authn.AccountID("user-1"), "acme"); !errors.Is(err, authn.ErrLastTenantAdmin) {
		t.Fatalf("removing the only user tenant administrator's membership beside a service account gave %v, want authn.ErrLastTenantAdmin", err)
	}
	f.roster = counterRoster{tenants: activeTenants("acme")}
	id, sole, err := f.SoleTenantAdminTenant(ctx, "user-1")
	if err != nil {
		t.Fatalf("SoleTenantAdminTenant(user-1): %v", err)
	}
	if !sole || id != "acme" {
		t.Fatalf("SoleTenantAdminTenant(user-1) = (%q, %t), want (acme, true): the service account does not count", id, sole)
	}
	if err := f.DeleteBinding(ctx, "acme", "svc-1", authz.TenantAdminRole); err != nil {
		t.Fatalf("deleting the service account's own tenant-admin binding: %v", err)
	}
	if got := f.bindingsOf(t, "acme", "svc-1"); len(got) != 0 {
		t.Fatalf("the service account's binding was not deleted: %+v", got)
	}
}

// TestASecondUserTenantAdminLetsTheLastAdministratorChecksGo checks that a second user tenant administrator lets the last administrator checks go.
func TestASecondUserTenantAdminLetsTheLastAdministratorChecksGo(t *testing.T) {
	t.Run("DeleteBinding", func(t *testing.T) {
		f := tenantAdminFixture(t, map[string]authn.AccountKind{
			"user-1": authn.KindUser,
			"user-2": authn.KindUser,
			"svc-1":  authn.KindService,
		}, "user-1", "user-2", "svc-1")
		if err := f.DeleteBinding(t.Context(), "acme", "user-1", authz.TenantAdminRole); err != nil {
			t.Fatalf("deleting one of two user tenant administrators beside a service account: %v", err)
		}
		if got := f.bindingsOf(t, "acme", "user-1"); len(got) != 0 {
			t.Fatalf("the deleted binding is still there: %+v", got)
		}
	})

	t.Run("CheckMembershipRemoval", func(t *testing.T) {
		f := tenantAdminFixture(t, map[string]authn.AccountKind{
			"user-1": authn.KindUser,
			"user-2": authn.KindUser,
			"svc-1":  authn.KindService,
		}, "user-1", "user-2", "svc-1")
		if err := f.CheckMembershipRemoval(t.Context(), authn.AccountID("user-1"), "acme"); err != nil {
			t.Fatalf("removing one of two user tenant administrators beside a service account: %v", err)
		}
	})

	t.Run("SoleTenantAdminTenant", func(t *testing.T) {
		f := tenantAdminFixture(t, map[string]authn.AccountKind{
			"user-1": authn.KindUser,
			"user-2": authn.KindUser,
			"svc-1":  authn.KindService,
		}, "user-1", "user-2", "svc-1")
		f.roster = counterRoster{tenants: activeTenants("acme")}
		id, sole, err := f.SoleTenantAdminTenant(t.Context(), "user-1")
		if err != nil {
			t.Fatalf("SoleTenantAdminTenant(user-1): %v", err)
		}
		if sole || id != "" {
			t.Fatalf("SoleTenantAdminTenant(user-1) = (%q, %t), want no sole tenant beside a second user account", id, sole)
		}
	})
}

// TestAnUnknownTenantAdminHolderDoesNotCount checks that an unknown tenant admin holder does not count.
func TestAnUnknownTenantAdminHolderDoesNotCount(t *testing.T) {
	f := tenantAdminFixture(t, map[string]authn.AccountKind{"user-1": authn.KindUser}, "user-1", "ghost-1")
	ctx := t.Context()

	if err := f.DeleteBinding(ctx, "acme", "user-1", authz.TenantAdminRole); !errors.Is(err, authz.ErrLastTenantAdmin) {
		t.Fatalf("deleting the only known user tenant administrator beside an unknown holder gave %v, want ErrLastTenantAdmin", err)
	}
	if err := f.CheckMembershipRemoval(ctx, authn.AccountID("user-1"), "acme"); !errors.Is(err, authn.ErrLastTenantAdmin) {
		t.Fatalf("removing the only known user tenant administrator's membership beside an unknown holder gave %v, want authn.ErrLastTenantAdmin", err)
	}
	f.roster = counterRoster{tenants: activeTenants("acme")}
	id, sole, err := f.SoleTenantAdminTenant(ctx, "user-1")
	if err != nil {
		t.Fatalf("SoleTenantAdminTenant(user-1): %v", err)
	}
	if !sole || id != "acme" {
		t.Fatalf("SoleTenantAdminTenant(user-1) = (%q, %t), want (acme, true) beside an unknown holder", id, sole)
	}

	onlyGhost := tenantAdminFixture(t, nil, "ghost-1")
	if err := onlyGhost.DeleteBinding(ctx, "acme", "ghost-1", authz.TenantAdminRole); err != nil {
		t.Fatalf("deleting an unknown holder's binding: %v", err)
	}
	if err := onlyGhost.CheckMembershipRemoval(ctx, authn.AccountID("ghost-1"), "acme"); err != nil {
		t.Fatalf("removing an unknown holder's membership: %v", err)
	}
	onlyGhost.roster = counterRoster{tenants: activeTenants("acme")}
	if id, sole, err := onlyGhost.SoleTenantAdminTenant(ctx, "ghost-1"); err != nil || sole || id != "" {
		t.Fatalf("SoleTenantAdminTenant(ghost-1) = (%q, %t, %v), want no sole tenant for an unknown holder", id, sole, err)
	}
}

// TestAnInvalidIdentifierTenantAdminHolderDoesNotCount checks that a tenant admin holder whose identifier the account store refuses does not count.
func TestAnInvalidIdentifierTenantAdminHolderDoesNotCount(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	mustPutRole(t, ctx, f, "acme", string(authz.TenantAdminRole))
	mustPutBinding(t, ctx, f, "acme", "user-1", string(authz.TenantAdminRole))
	mustPutBinding(t, ctx, f, "acme", "a@b", string(authz.TenantAdminRole))
	f.accounts = &stubAccounts{
		kinds:   map[string]authn.AccountKind{"user-1": authn.KindUser},
		invalid: map[string]bool{"a@b": true},
	}

	if err := f.DeleteBinding(ctx, "acme", "user-1", authz.TenantAdminRole); !errors.Is(err, authz.ErrLastTenantAdmin) {
		t.Fatalf("deleting the only user tenant administrator beside an invalid identifier gave %v, want ErrLastTenantAdmin", err)
	}
	if err := f.CheckMembershipRemoval(ctx, authn.AccountID("user-1"), "acme"); !errors.Is(err, authn.ErrLastTenantAdmin) {
		t.Fatalf("removing the only user tenant administrator's membership beside an invalid identifier gave %v, want authn.ErrLastTenantAdmin", err)
	}
	f.roster = counterRoster{tenants: activeTenants("acme")}
	id, sole, err := f.SoleTenantAdminTenant(ctx, "user-1")
	if err != nil {
		t.Fatalf("SoleTenantAdminTenant(user-1): %v", err)
	}
	if !sole || id != "acme" {
		t.Fatalf("SoleTenantAdminTenant(user-1) = (%q, %t), want (acme, true) beside an invalid identifier", id, sole)
	}
	if err := f.CheckMembershipRemoval(ctx, authn.AccountID("a@b"), "acme"); err != nil {
		t.Fatalf("removing an invalid identifier holder's membership gave %v, want nil", err)
	}
	if err := f.DeleteBinding(ctx, "acme", "a@b", authz.TenantAdminRole); err != nil {
		t.Fatalf("deleting an invalid identifier holder's binding: %v", err)
	}
}

// TestAServiceAccountBindingIsNeverProtectedByTheFloor checks that a service account binding is never protected by the floor.
func TestAServiceAccountBindingIsNeverProtectedByTheFloor(t *testing.T) {
	f := tenantAdminFixture(t, map[string]authn.AccountKind{"svc-1": authn.KindService}, "svc-1")
	ctx := t.Context()

	if err := f.CheckMembershipRemoval(ctx, authn.AccountID("svc-1"), "acme"); err != nil {
		t.Fatalf("removing a service account's membership gave %v, want nil", err)
	}
	f.roster = counterRoster{tenants: activeTenants("acme")}
	if id, sole, err := f.SoleTenantAdminTenant(ctx, "svc-1"); err != nil || sole || id != "" {
		t.Fatalf("SoleTenantAdminTenant(svc-1) = (%q, %t, %v), want no sole tenant for a service account", id, sole, err)
	}
	if err := f.DeleteBinding(ctx, "acme", "svc-1", authz.TenantAdminRole); err != nil {
		t.Fatalf("deleting a service account's own tenant-admin binding: %v", err)
	}
}

// TestAKindReadFailureRefusesTheLastAdministratorChecks checks that a kind read failure refuses the last administrator checks.
func TestAKindReadFailureRefusesTheLastAdministratorChecks(t *testing.T) {
	f := tenantAdminFixture(t, nil, "user-1")
	boom := errors.New("the account store is down")
	f.accounts = &stubAccounts{err: boom}
	ctx := t.Context()

	if err := f.DeleteBinding(ctx, "acme", "user-1", authz.TenantAdminRole); !errors.Is(err, boom) {
		t.Fatalf("deleting a binding while the kind read fails gave %v, want the read error", err)
	}
	if got := f.bindingsOf(t, "acme", "user-1"); len(got) != 1 {
		t.Fatalf("the refused delete removed the binding: %+v", got)
	}
	if err := f.CheckMembershipRemoval(ctx, authn.AccountID("user-1"), "acme"); !errors.Is(err, boom) {
		t.Fatalf("removing a membership while the kind read fails gave %v, want the read error", err)
	}
	f.roster = counterRoster{tenants: activeTenants("acme")}
	id, sole, err := f.SoleTenantAdminTenant(ctx, "user-1")
	if !errors.Is(err, boom) {
		t.Fatalf("SoleTenantAdminTenant while the kind read fails gave (%q, %t, %v), want the read error", id, sole, err)
	}
}

// TestTheCounterReadsKindsOnlyInTenantsTheAccountAdministers checks that the counter reads kinds only in tenants the account administers.
func TestTheCounterReadsKindsOnlyInTenantsTheAccountAdministers(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	for _, tenantID := range []string{"acme", "globex"} {
		mustPutRole(t, ctx, f, tenantID, string(authz.TenantAdminRole))
	}
	mustPutBinding(t, ctx, f, "acme", "user-1", string(authz.TenantAdminRole))
	mustPutBinding(t, ctx, f, "acme", "user-2", string(authz.TenantAdminRole))
	mustPutBinding(t, ctx, f, "globex", "other-1", string(authz.TenantAdminRole))
	accounts := &stubAccounts{kinds: map[string]authn.AccountKind{
		"user-1":  authn.KindUser,
		"user-2":  authn.KindUser,
		"other-1": authn.KindUser,
	}}
	f.accounts = accounts
	f.roster = counterRoster{tenants: activeTenants("acme", "globex")}

	id, sole, err := f.SoleTenantAdminTenant(ctx, "user-1")
	if err != nil {
		t.Fatalf("SoleTenantAdminTenant(user-1): %v", err)
	}
	if sole || id != "" {
		t.Fatalf("SoleTenantAdminTenant(user-1) = (%q, %t), want no sole tenant beside a second user account", id, sole)
	}
	for _, called := range accounts.calls {
		if called == "other-1" {
			t.Errorf("SoleTenantAdminTenant read holder %q of a tenant where the account holds no tenant-admin binding", called)
		}
	}
}

// TestThePolicyModuleTakesUpTheAccountStoreOptionally checks that the policy module takes up the account store optionally.
func TestThePolicyModuleTakesUpTheAccountStoreOptionally(t *testing.T) {
	p := newProductOver(t)
	accounts := &stubAccounts{kinds: map[string]authn.AccountKind{}}
	reg := core.New()
	reg.Register(core.Module{
		Name:     "stand-in.accounts",
		Provides: []core.Provision{{Token: (*authn.Accounts)(nil)}},
	})
	reg.Supply(accounts, "stand-in.accounts")
	if err := p.wire(reg); err != nil {
		t.Fatalf("wiring the account store: %v", err)
	}
	if p.accounts != accounts {
		t.Fatalf("the wired product holds account store %v, want the supplied stand-in", p.accounts)
	}

	empty := newProductOver(t)
	if err := empty.wire(core.New()); err != nil {
		t.Fatalf("wiring without an account store: %v", err)
	}
	if empty.accounts != nil {
		t.Fatalf("the product without an account store holds %v, want nil", empty.accounts)
	}
}

type dbReadAccounts struct {
	authn.Accounts
	database db.Database
	kinds    map[string]authn.AccountKind
}

func (a *dbReadAccounts) Get(ctx context.Context, id authn.AccountID) (authn.Account, error) {
	var one int
	if err := a.database.DB().WithContext(ctx).Raw("SELECT 1").Scan(&one).Error; err != nil {
		return authn.Account{}, err
	}
	kind, ok := a.kinds[id.String()]
	if !ok {
		return authn.Account{}, authn.ErrAccountNotFound
	}
	return authn.Account{ID: id, Kind: kind}, nil
}

func newConnectionScopedFixture(t *testing.T) (*fixture, db.Database) {
	t.Helper()
	database := dbtest.SQLite(t, ":memory:", nil)
	handle := database.DB()
	if err := handle.Use(tenantFilter(t)); err != nil {
		t.Fatalf("installing the tenant filter: %v", err)
	}
	applyMigration(t, handle, "sqlite/0001_authz_policy.sql")
	applyMigration(t, handle, "sqlite/0003_role_description.sql")
	reg := core.New()
	reg.Register(Module())
	p := &product{
		handle:      handle,
		dialect:     db.SQLite,
		text:        authz.ModelText,
		loadTimeout: 5 * time.Second,
		catalog:     mustBuildCatalog(t, reg),
		logger:      log.Default(),
		tenantLock:  authz.NewInProcessTenantLock(),
	}
	if err := p.begin(t.Context()); err != nil {
		t.Fatalf("starting the product: %v", err)
	}
	return &fixture{product: p}, database
}

// TestDeleteBindingReadsAccountKindsOutsideItsTransaction checks that DeleteBinding reads account kinds outside its transaction.
func TestDeleteBindingReadsAccountKindsOutsideItsTransaction(t *testing.T) {
	f, database := newConnectionScopedFixture(t)
	ctx := t.Context()
	mustPutRole(t, ctx, f, "acme", string(authz.TenantAdminRole))
	mustPutBinding(t, ctx, f, "acme", "user-1", string(authz.TenantAdminRole))
	mustPutBinding(t, ctx, f, "acme", "user-2", string(authz.TenantAdminRole))
	f.accounts = &dbReadAccounts{
		database: database,
		kinds:    map[string]authn.AccountKind{"user-1": authn.KindUser, "user-2": authn.KindUser},
	}

	bounded, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Second))
	defer cancel()
	if err := f.DeleteBinding(bounded, "acme", "user-2", authz.TenantAdminRole); err != nil {
		t.Fatalf("DeleteBinding on a one-connection database gave %v, want it to finish without waiting on its own transaction", err)
	}
	if got := f.bindingsOf(t, "acme", "user-2"); len(got) != 0 {
		t.Fatalf("the deleted binding is still there: %+v", got)
	}
}

// TestANonHolderRemovalSkipsKindReads checks that DeleteBinding and CheckMembershipRemoval read no kinds for an account that holds no tenant-admin binding.
func TestANonHolderRemovalSkipsKindReads(t *testing.T) {
	f := tenantAdminFixture(t, nil, "user-1")
	accounts := &stubAccounts{err: errors.New("the account store is down")}
	f.accounts = accounts
	ctx := t.Context()

	if err := f.CheckMembershipRemoval(ctx, authn.AccountID("non-holder"), "acme"); err != nil {
		t.Fatalf("CheckMembershipRemoval of a non-holder gave %v, want nil", err)
	}
	if err := f.DeleteBinding(ctx, "acme", "non-holder", authz.TenantAdminRole); err != nil {
		t.Fatalf("DeleteBinding of a non-holder's tenant-admin binding gave %v, want nil", err)
	}
	if len(accounts.calls) != 0 {
		t.Fatalf("the kind reads named %v, want none for a non-holder", accounts.calls)
	}
	if got := f.bindingsOf(t, "acme", "user-1"); len(got) != 1 {
		t.Fatalf("the tenant's holder binding = %+v, want it untouched", got)
	}
}

type concurrentHolderAccounts struct {
	authn.Accounts
	f     *fixture
	kinds map[string]authn.AccountKind
	added bool
}

func (a *concurrentHolderAccounts) Get(ctx context.Context, id authn.AccountID) (authn.Account, error) {
	if !a.added {
		a.added = true
		if err := a.f.PutBinding(ctx, authz.Binding{Tenant: "acme", Account: "svc-2", Role: authz.TenantAdminRole}); err != nil {
			return authn.Account{}, err
		}
	}
	kind, ok := a.kinds[id.String()]
	if !ok {
		return authn.Account{}, authn.ErrAccountNotFound
	}
	return authn.Account{ID: id, Kind: kind}, nil
}

// TestADeleteBindingRefusesTheLastUserAdminWhenAServiceHolderIsAddedConcurrently checks that DeleteBinding refuses removing the last user tenant administrator when a service holder is added while kinds are read.
func TestADeleteBindingRefusesTheLastUserAdminWhenAServiceHolderIsAddedConcurrently(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	mustPutRole(t, ctx, f, "acme", string(authz.TenantAdminRole))
	mustPutBinding(t, ctx, f, "acme", "user-1", string(authz.TenantAdminRole))
	f.accounts = &concurrentHolderAccounts{f: f, kinds: map[string]authn.AccountKind{
		"user-1": authn.KindUser,
		"svc-2":  authn.KindService,
	}}

	if err := f.DeleteBinding(ctx, "acme", "user-1", authz.TenantAdminRole); !errors.Is(err, authz.ErrLastTenantAdmin) {
		t.Fatalf("DeleteBinding of the only user admin gave %v, want ErrLastTenantAdmin", err)
	}
	if got := f.bindingsOf(t, "acme", "svc-2"); len(got) != 1 {
		t.Fatalf("the concurrent service holder binding = %+v, want one row", got)
	}
}

// TestADeleteBindingRefusesTheLastUserAdminWhenTheTargetIsBoundAfterTheKindRead checks that DeleteBinding refuses a target bound after the kind read.
func TestADeleteBindingRefusesTheLastUserAdminWhenTheTargetIsBoundAfterTheKindRead(t *testing.T) {
	f := tenantAdminFixture(t, map[string]authn.AccountKind{
		"user-1": authn.KindUser,
		"svc-1":  authn.KindService,
	}, "svc-1")
	ctx := t.Context()
	fired := false
	if err := f.handle.Callback().Query().After("gorm:query").Register("test:bind-target", func(db *gorm.DB) {
		if fired || db.Statement.Table != "authz_bindings" {
			return
		}
		fired = true
		if err := f.PutBinding(ctx, authz.Binding{Tenant: "acme", Account: "user-1", Role: authz.TenantAdminRole}); err != nil {
			t.Errorf("binding the target between the kind read and the transaction: %v", err)
		}
	}); err != nil {
		t.Fatalf("registering the bind-target callback: %v", err)
	}

	err := f.DeleteBinding(ctx, "acme", "user-1", authz.TenantAdminRole)
	if !fired {
		t.Fatal("the callback that binds the target between the kind read and the transaction never fired")
	}
	if !errors.Is(err, authz.ErrLastTenantAdmin) {
		t.Fatalf("DeleteBinding of a target bound after the kind read gave %v, want ErrLastTenantAdmin", err)
	}
	if got := f.bindingsOf(t, "acme", "user-1"); len(got) != 1 {
		t.Fatalf("the target's binding = %+v, want it kept", got)
	}
}
