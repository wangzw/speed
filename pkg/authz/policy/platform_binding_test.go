package policy

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authz"
)

func platformBindingFixture(t *testing.T, kinds map[string]authn.AccountKind) (*fixture, *stubAccounts) {
	t.Helper()
	f := newFixture(t)
	mustPutRole(t, t.Context(), f, platform, "editor")
	accounts := &stubAccounts{kinds: kinds}
	f.accounts = accounts
	return f, accounts
}

// TestPlatformDomainBindingOfAServiceAccountRequiresTheSystemTenant checks that platform domain binding of a service account requires the system tenant.
func TestPlatformDomainBindingOfAServiceAccountRequiresTheSystemTenant(t *testing.T) {
	ctx := t.Context()

	t.Run("a business tenant's service account is refused", func(t *testing.T) {
		f, _ := platformBindingFixture(t, map[string]authn.AccountKind{"sa-1": authn.KindService})
		checker := &membershipStub{member: false}
		f.membership = checker

		err := f.PutBinding(ctx, authz.Binding{Tenant: platform, Account: "sa-1", Role: "editor"})
		if !errors.Is(err, authz.ErrPlatformMembershipRequired) {
			t.Fatalf("binding a business tenant's service account in the platform domain gave %v, want ErrPlatformMembershipRequired", err)
		}
		bindings, err := f.Bindings(ctx, platform)
		if err != nil || len(bindings) != 0 {
			t.Fatalf("Bindings(platform) = %v, %v, want none: the refused binding was written", bindings, err)
		}
		if len(checker.calls) != 1 || checker.calls[0].tenant != platform || checker.calls[0].account != "sa-1" {
			t.Fatalf("the checker was asked %+v, want one question about sa-1 in %q", checker.calls, platform)
		}
	})

	t.Run("a system service account is written", func(t *testing.T) {
		f, _ := platformBindingFixture(t, map[string]authn.AccountKind{"sa-1": authn.KindService})
		checker := &membershipStub{member: true}
		f.membership = checker

		if err := f.PutBinding(ctx, authz.Binding{Tenant: platform, Account: "sa-1", Role: "editor"}); err != nil {
			t.Fatalf("binding a system service account in the platform domain: %v", err)
		}
		bindings, err := f.Bindings(ctx, platform)
		if err != nil || len(bindings) != 1 || bindings[0].Account != "sa-1" || bindings[0].Role != "editor" {
			t.Fatalf("Bindings(platform) = %v, %v, want the one binding", bindings, err)
		}
		if len(checker.calls) != 1 || checker.calls[0].tenant != platform || checker.calls[0].account != "sa-1" {
			t.Fatalf("the checker was asked %+v, want one question about sa-1 in %q", checker.calls, platform)
		}
	})

	t.Run("a user account is written without asking the checker", func(t *testing.T) {
		f, _ := platformBindingFixture(t, map[string]authn.AccountKind{"user-1": authn.KindUser})
		checker := &membershipStub{member: false}
		f.membership = checker

		if err := f.PutBinding(ctx, authz.Binding{Tenant: platform, Account: "user-1", Role: "editor"}); err != nil {
			t.Fatalf("binding a user account in the platform domain: %v", err)
		}
		bindings, err := f.Bindings(ctx, platform)
		if err != nil || len(bindings) != 1 || bindings[0].Account != "user-1" {
			t.Fatalf("Bindings(platform) = %v, %v, want the one user binding", bindings, err)
		}
		if len(checker.calls) != 0 {
			t.Fatalf("the checker was asked %+v for a user account outside the platform administrator role", checker.calls)
		}
	})

	t.Run("an account the store does not know is written", func(t *testing.T) {
		f, _ := platformBindingFixture(t, map[string]authn.AccountKind{})
		checker := &membershipStub{member: false}
		f.membership = checker

		if err := f.PutBinding(ctx, authz.Binding{Tenant: platform, Account: "static.ops", Role: "editor"}); err != nil {
			t.Fatalf("binding an account the store does not know in the platform domain: %v", err)
		}
		bindings, err := f.Bindings(ctx, platform)
		if err != nil || len(bindings) != 1 || bindings[0].Account != "static.ops" {
			t.Fatalf("Bindings(platform) = %v, %v, want the one binding", bindings, err)
		}
		if len(checker.calls) != 0 {
			t.Fatalf("the checker was asked %+v for an account the store does not know", checker.calls)
		}
	})

	t.Run("an invalid account identifier is written", func(t *testing.T) {
		f, accounts := platformBindingFixture(t, nil)
		accounts.invalid = map[string]bool{"a@b": true}
		checker := &membershipStub{member: false}
		f.membership = checker

		if err := f.PutBinding(ctx, authz.Binding{Tenant: platform, Account: "a@b", Role: "editor"}); err != nil {
			t.Fatalf("binding an account whose identifier the store refuses in the platform domain: %v", err)
		}
		bindings, err := f.Bindings(ctx, platform)
		if err != nil || len(bindings) != 1 || bindings[0].Account != "a@b" {
			t.Fatalf("Bindings(platform) = %v, %v, want the one binding", bindings, err)
		}
		if len(checker.calls) != 0 {
			t.Fatalf("the checker was asked %+v for an invalid account identifier", checker.calls)
		}
	})

	t.Run("another kind read error is returned and writes nothing", func(t *testing.T) {
		f, accounts := platformBindingFixture(t, nil)
		boom := errors.New("the account store is down")
		accounts.err = boom
		f.membership = &membershipStub{member: true}

		err := f.PutBinding(ctx, authz.Binding{Tenant: platform, Account: "sa-1", Role: "editor"})
		if !errors.Is(err, boom) {
			t.Fatalf("binding with a failing kind read gave %v, want the read error", err)
		}
		if errors.Is(err, authz.ErrPlatformMembershipRequired) {
			t.Fatalf("a failing kind read was reported as a missing platform membership: %v", err)
		}
		bindings, err := f.Bindings(ctx, platform)
		if err != nil || len(bindings) != 0 {
			t.Fatalf("Bindings(platform) = %v, %v, want none: the failed binding was written", bindings, err)
		}
	})

	t.Run("a missing checker refuses a service account", func(t *testing.T) {
		f, _ := platformBindingFixture(t, map[string]authn.AccountKind{"sa-1": authn.KindService})
		f.membership = nil

		err := f.PutBinding(ctx, authz.Binding{Tenant: platform, Account: "sa-1", Role: "editor"})
		if !errors.Is(err, authz.ErrMissingMembershipChecker) {
			t.Fatalf("binding a service account with no checker gave %v, want ErrMissingMembershipChecker", err)
		}
		bindings, err := f.Bindings(ctx, platform)
		if err != nil || len(bindings) != 0 {
			t.Fatalf("Bindings(platform) = %v, %v, want none", bindings, err)
		}
	})

	t.Run("an absent account store writes the binding", func(t *testing.T) {
		f, _ := platformBindingFixture(t, nil)
		f.accounts = nil
		f.membership = nil

		if err := f.PutBinding(ctx, authz.Binding{Tenant: platform, Account: "sa-1", Role: "editor"}); err != nil {
			t.Fatalf("binding without an account store: %v", err)
		}
		bindings, err := f.Bindings(ctx, platform)
		if err != nil || len(bindings) != 1 || bindings[0].Account != "sa-1" {
			t.Fatalf("Bindings(platform) = %v, %v, want the one binding", bindings, err)
		}
	})
}

// TestBindingsOutsideThePlatformDomainDoNotReadTheAccountKind checks that bindings outside the platform domain do not read the account kind.
func TestBindingsOutsideThePlatformDomainDoNotReadTheAccountKind(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	mustPutRole(t, ctx, f, "acme", "editor")
	accounts := &stubAccounts{kinds: map[string]authn.AccountKind{"sa-1": authn.KindService}}
	f.accounts = accounts
	f.membership = &membershipStub{member: false}

	if err := f.PutBinding(ctx, authz.Binding{Tenant: "acme", Account: "sa-1", Role: "editor"}); err != nil {
		t.Fatalf("binding a service account in a business tenant: %v", err)
	}
	if len(accounts.calls) != 0 {
		t.Fatalf("PutBinding read the account kind %v outside the platform domain", accounts.calls)
	}
	bindings, err := f.Bindings(ctx, "acme")
	if err != nil || len(bindings) != 1 || bindings[0].Account != "sa-1" {
		t.Fatalf("Bindings(acme) = %v, %v, want the one binding", bindings, err)
	}
}

// TestPutBindingTxSkipsTheServiceAccountKindCheck checks that PutBindingTx skips the service account kind check.
func TestPutBindingTxSkipsTheServiceAccountKindCheck(t *testing.T) {
	f, accounts := platformBindingFixture(t, map[string]authn.AccountKind{"sa-1": authn.KindService})
	checker := &membershipStub{member: false}
	f.membership = checker
	ctx := t.Context()

	var after func(context.Context) error
	if err := f.handle.Transaction(func(tx *gorm.DB) error {
		var err error
		after, err = f.PutBindingTx(ctx, tx, authz.Binding{Tenant: platform, Account: "sa-1", Role: "editor"})
		return err
	}); err != nil {
		t.Fatalf("PutBindingTx: %v", err)
	}
	if after == nil {
		t.Fatal("PutBindingTx wrote a binding and returned no after work")
	}
	if err := after(ctx); err != nil {
		t.Fatalf("running the after work: %v", err)
	}
	bindings, err := f.Bindings(ctx, platform)
	if err != nil || len(bindings) != 1 || bindings[0].Account != "sa-1" {
		t.Fatalf("Bindings(platform) = %v, %v, want the one binding written inside the caller's transaction", bindings, err)
	}
	if len(accounts.calls) != 0 {
		t.Fatalf("PutBindingTx read the account kind %v inside the caller's transaction", accounts.calls)
	}
	if len(checker.calls) != 0 {
		t.Fatalf("PutBindingTx asked the checker %+v for the skipped service-account kind check", checker.calls)
	}
}
