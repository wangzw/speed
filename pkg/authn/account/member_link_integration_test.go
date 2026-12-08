//go:build integration

package account

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
)

const lockWaitBudget = 10 * time.Second

// holdRow starts a transaction that holds a row with statement and leaves it uncommitted.
func holdRow(t *testing.T, h *harness, statement string, args ...any) *gorm.DB {
	t.Helper()
	tx := h.handle.Begin()
	if tx.Error != nil {
		t.Fatalf("beginning the concurrent write: %v", tx.Error)
	}
	if err := tx.Exec(statement, args...).Error; err != nil {
		_ = tx.Rollback()
		t.Fatalf("running the concurrent write: %v", err)
	}
	return tx
}

// aSessionIsWaitingForALock reports whether any session on this database is waiting for a lock.
func aSessionIsWaitingForALock(t *testing.T, h *harness) bool {
	t.Helper()
	var waiting int64
	err := h.handle.Raw(
		"SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'",
	).Scan(&waiting).Error
	if err != nil {
		t.Fatalf("reading the waiting sessions: %v", err)
	}
	return waiting > 0
}

// theBindReachedTheLock waits until the binding is seen waiting on a lock, or returns its
// error if it finishes first.
func theBindReachedTheLock(t *testing.T, h *harness, done <-chan error) (error, bool) {
	t.Helper()
	deadline := time.Now().Add(coretest.Scale(lockWaitBudget))
	for {
		select {
		case err := <-done:
			return err, false
		default:
		}
		if aSessionIsWaitingForALock(t, h) {
			return nil, true
		}
		if time.Now().After(deadline) {
			t.Fatalf("the binding neither completed nor was seen waiting on a lock within %s", coretest.Scale(lockWaitBudget))
		}
		time.Sleep(coretest.Scale(2 * time.Millisecond))
	}
}

// TestLinkExternalForMemberWaitsForAConcurrentRemoval checks that a removal holding the
// membership row makes the binding wait, and that its commit refuses the binding.
func TestLinkExternalForMemberWaitsForAConcurrentRemoval(t *testing.T) {
	h := newHarness(t, db.Postgres)
	ctx := context.Background()
	id := h.user("removed", "")
	if err := h.p.Put(ctx, authn.Membership{Account: id, Tenant: "acme", Active: true, Source: "admin"}); err != nil {
		t.Fatalf("joining the tenant: %v", err)
	}
	control := holdRow(t, h,
		"DELETE FROM "+tableMemberships+" WHERE tenant_id = ? AND account_id = ?", "acme", id.String())
	done := make(chan error, 1)
	go func() {
		done <- h.p.LinkExternalForMember(ctx, id, "acme", authn.ExternalLink{Provider: "oidc:idp", Subject: "u1"})
	}()
	if err, held := theBindReachedTheLock(t, h, done); !held {
		_ = control.Rollback()
		t.Fatalf("the binding was written while a removal held the membership (LinkExternalForMember returned %v)", err)
	}
	if err := control.Commit().Error; err != nil {
		t.Fatalf("committing the removal: %v", err)
	}
	if err := <-done; !errors.Is(err, authn.ErrNotProvisioned) {
		t.Errorf("the binding on a removed membership returned %v, want ErrNotProvisioned", err)
	}
	if bound, err := h.p.Externals(ctx, id); err != nil || len(bound) != 0 {
		t.Errorf("bindings = %+v, %v, want none", bound, err)
	}
}

// TestLinkExternalForMemberWaitsForAConcurrentSuspension checks that a suspension holding the
// membership row makes the binding wait, and that its commit refuses the binding.
func TestLinkExternalForMemberWaitsForAConcurrentSuspension(t *testing.T) {
	h := newHarness(t, db.Postgres)
	ctx := context.Background()
	id := h.user("suspended-race", "")
	if err := h.p.Put(ctx, authn.Membership{Account: id, Tenant: "acme", Active: true, Source: "admin"}); err != nil {
		t.Fatalf("joining the tenant: %v", err)
	}
	control := holdRow(t, h,
		"UPDATE "+tableMemberships+" SET status = ? WHERE tenant_id = ? AND account_id = ?",
		membershipSuspended, "acme", id.String())
	done := make(chan error, 1)
	go func() {
		done <- h.p.LinkExternalForMember(ctx, id, "acme", authn.ExternalLink{Provider: "oidc:idp", Subject: "u2"})
	}()
	if err, held := theBindReachedTheLock(t, h, done); !held {
		_ = control.Rollback()
		t.Fatalf("the binding was written while a suspension held the membership (LinkExternalForMember returned %v)", err)
	}
	if err := control.Commit().Error; err != nil {
		t.Fatalf("committing the suspension: %v", err)
	}
	if err := <-done; !errors.Is(err, authn.ErrNotProvisioned) {
		t.Errorf("the binding on a suspended membership returned %v, want ErrNotProvisioned", err)
	}
	if bound, err := h.p.Externals(ctx, id); err != nil || len(bound) != 0 {
		t.Errorf("bindings = %+v, %v, want none", bound, err)
	}
}

// TestLinkExternalForMemberWaitsForAConcurrentDeletion checks that an account deletion holding
// the account row makes the binding wait, and that the erased account answers ErrAccountNotFound
// with no binding left on its tombstone.
func TestLinkExternalForMemberWaitsForAConcurrentDeletion(t *testing.T) {
	h := newHarness(t, db.Postgres)
	ctx := context.Background()
	id := h.user("deleted", "")
	if err := h.p.Put(ctx, authn.Membership{Account: id, Tenant: "acme", Active: true, Source: "admin"}); err != nil {
		t.Fatalf("joining the tenant: %v", err)
	}
	control := holdRow(t, h, "UPDATE "+tableAccounts+" SET updated_at = ? WHERE id = ?", h.clock.read(), id.String())
	done := make(chan error, 1)
	go func() {
		done <- h.p.LinkExternalForMember(ctx, id, "acme", authn.ExternalLink{Provider: "oidc:idp", Subject: "u3"})
	}()
	if err, held := theBindReachedTheLock(t, h, done); !held {
		_ = control.Rollback()
		t.Fatalf("the binding was written while a deletion held the account (LinkExternalForMember returned %v)", err)
	}
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{"DELETE FROM " + tableExternals + " WHERE account_id = ?", []any{id.String()}},
		{"DELETE FROM " + tableMemberships + " WHERE account_id = ?", []any{id.String()}},
		{"UPDATE " + tableAccounts + " SET status = ? WHERE id = ?", []any{statusDeleted, id.String()}},
	} {
		if err := control.Exec(statement.sql, statement.args...).Error; err != nil {
			_ = control.Rollback()
			t.Fatalf("finishing the deletion: %v", err)
		}
	}
	if err := control.Commit().Error; err != nil {
		t.Fatalf("committing the deletion: %v", err)
	}
	if err := <-done; !errors.Is(err, authn.ErrAccountNotFound) {
		t.Errorf("the binding on a deleted account returned %v, want ErrAccountNotFound", err)
	}
	if _, err := h.p.ByExternal(ctx, "oidc:idp", "u3"); !errors.Is(err, authn.ErrAccountNotFound) {
		t.Errorf("ByExternal = %v, want ErrAccountNotFound", err)
	}
}
