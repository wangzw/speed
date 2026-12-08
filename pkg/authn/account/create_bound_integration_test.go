//go:build integration

package account

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/db"
)

// holdABinding starts an uncommitted transaction that inserts a binding of the
// same (provider, subject) for the holder account, so a concurrent Create is
// decided by the binding's unique index. The transaction is rolled back at the
// end of the case unless the case committed it first.
func holdABinding(t *testing.T, h *harness, holder authn.AccountID, provider, subject string) *gorm.DB {
	t.Helper()
	tx := holdRow(t, h,
		"INSERT INTO "+tableExternals+
			" (id, account_id, provider, subject, email, email_verified, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		"held-"+subject, holder.String(), provider, subject, "", false, h.clock.read())
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

// TestCreateWaitsForAConcurrentBindingThatCommits holds that a Create of an
// identity another transaction is binding waits for it, and that its commit
// answers ErrAccountExists and leaves no row of the new account.
func TestCreateWaitsForAConcurrentBindingThatCommits(t *testing.T) {
	h := newHarness(t, db.Postgres)
	ctx := context.Background()
	holder := h.user("holder", "")
	control := holdABinding(t, h, holder, "google", "g1")

	link := authn.ExternalLink{Provider: "google", Subject: "g1"}
	done := make(chan error, 1)
	go func() {
		_, err := h.p.Create(ctx, authn.CreateAccount{
			Kind: authn.KindUser, Username: "newcomer", Via: "jit", External: &link,
		})
		done <- err
	}()
	if err, held := theBindReachedTheLock(t, h, done); !held {
		_ = control.Rollback()
		t.Fatalf("Create returned %v without waiting for the concurrent binding", err)
	}
	if err := control.Commit().Error; err != nil {
		t.Fatalf("committing the concurrent binding: %v", err)
	}
	if err := <-done; !errors.Is(err, authn.ErrAccountExists) {
		t.Errorf("Create = %v, want ErrAccountExists", err)
	}
	if n := h.count(tableAccounts, ""); n != 1 {
		t.Errorf("accounts = %d, want only the holder: the creation rolled back", n)
	}
	if n := h.count(tableIdentifiers, "value = ?", "newcomer"); n != 0 {
		t.Errorf("the newcomer's username identifier is left, want the transaction rolled back")
	}
	if id, err := h.p.ByExternal(ctx, "google", "g1"); err != nil || id != holder {
		t.Errorf("the binding is on %q (%v), want the holder %s", id, err, holder)
	}
}

// TestCreateWaitsForAConcurrentBindingThatRollsBack holds that when the
// transaction holding the identity's binding rolls back, the Create succeeds and
// the binding is the new account's.
func TestCreateWaitsForAConcurrentBindingThatRollsBack(t *testing.T) {
	h := newHarness(t, db.Postgres)
	ctx := context.Background()
	holder := h.user("holder", "")
	control := holdABinding(t, h, holder, "google", "g2")

	link := authn.ExternalLink{Provider: "google", Subject: "g2"}
	var newcomer authn.Account
	done := make(chan error, 1)
	go func() {
		acct, err := h.p.Create(ctx, authn.CreateAccount{
			Kind: authn.KindUser, Username: "newcomer", Via: "jit", External: &link,
		})
		newcomer = acct
		done <- err
	}()
	if err, held := theBindReachedTheLock(t, h, done); !held {
		t.Fatalf("Create returned %v without waiting for the concurrent binding", err)
	}
	if err := control.Rollback().Error; err != nil {
		t.Fatalf("rolling the concurrent binding back: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Create after the holder rolled back = %v, want it to succeed", err)
	}
	if id, err := h.p.ByExternal(ctx, "google", "g2"); err != nil || id != newcomer.ID {
		t.Errorf("the binding is on %q (%v), want the new account %s", id, err, newcomer.ID)
	}
	if n := h.count(tableAccounts, ""); n != 2 {
		t.Errorf("accounts = %d, want the holder and the new account", n)
	}
}

// TestCreateWaitsForTheBindingBeforeTheAddress holds that the binding is
// written before the address is claimed: an address a committed third account
// holds does not decide a Create that is already waiting on the binding. Writing
// the binding after the identifiers would answer ErrContactTaken without waiting.
func TestCreateWaitsForTheBindingBeforeTheAddress(t *testing.T) {
	h := newHarness(t, db.Postgres)
	ctx := context.Background()
	holder := h.user("holder", "")
	if _, err := h.p.Create(ctx, authn.CreateAccount{
		Kind: authn.KindUser, Username: "address-holder", Email: "newcomer@example.com",
		EmailVerifiedVia: authn.Verification{Via: authn.VerifiedViaAdmin}, Via: "admin",
	}); err != nil {
		t.Fatalf("creating the address holder: %v", err)
	}
	control := holdABinding(t, h, holder, "google", "g9")

	link := authn.ExternalLink{Provider: "google", Subject: "g9"}
	done := make(chan error, 1)
	go func() {
		_, err := h.p.Create(ctx, authn.CreateAccount{
			Kind: authn.KindUser, Username: "newcomer", PasswordHash: cheapHash(t, "password123"),
			Email: "newcomer@example.com", EmailVerifiedVia: authn.Verification{Via: authn.VerifiedViaAdmin},
			Via: "signup", External: &link,
		})
		done <- err
	}()
	if err, held := theBindReachedTheLock(t, h, done); !held {
		t.Fatalf("Create returned %v without waiting for the concurrent binding", err)
	}
	if err := control.Commit().Error; err != nil {
		t.Fatalf("committing the concurrent binding: %v", err)
	}
	if err := <-done; !errors.Is(err, authn.ErrAccountExists) {
		t.Errorf("Create = %v, want ErrAccountExists: the binding is written before the address", err)
	}
	if n := h.count(tableAccounts, ""); n != 2 {
		t.Errorf("accounts = %d, want the holder and the address holder", n)
	}
}
