package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core/coretest"
)

// TestConnectionPinnedSessionKeepsThePoolToItself checks that inside Connection's fn the pinned
// session's DB() reports no pool and Connection fails at once instead of reaching the pool,
// even on a one-connection pool.
func TestConnectionPinnedSessionKeepsThePoolToItself(t *testing.T) {
	product := assembleEncrypted(t, encryptedDSN(t), `"max-open-conns":1`, `"max-idle-conns":1`)
	// A wrong implementation that reaches the pool waits for the only connection until this
	// context ends, so its time is this wait.
	const wrongWait = 500 * time.Millisecond
	bounded, cancel := context.WithTimeout(t.Context(), wrongWait)
	defer cancel()
	err := Connection(bounded, product.DB(), time.Second, func(session *gorm.DB) error {
		if pool, dbErr := session.DB(); dbErr == nil || pool != nil {
			t.Errorf("session.DB() inside Connection returned pool %v and error %v, want no pool and an error",
				pool, dbErr)
		}
		started := time.Now()
		ran := false
		connErr := session.Connection(func(*gorm.DB) error {
			ran = true
			return nil
		})
		elapsed := time.Since(started)
		if ran {
			t.Error("session.Connection ran its callback on the pinned session, want it to fail before " +
				"taking a connection")
		}
		if connErr == nil {
			t.Error("session.Connection inside Connection returned nil, want an error")
		}
		if limit := coretest.DeclaredAgainst(t, 0, 100*time.Millisecond, wrongWait); elapsed > limit {
			t.Errorf("session.Connection took %v to fail on a one-connection pool, want it within %v; "+
				"a wrong implementation reaching the pool waits %v", elapsed, limit, wrongWait)
		}
		if execErr := session.Exec("SELECT 1").Error; execErr != nil {
			t.Errorf("a statement on the pinned session failed: %v", execErr)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Connection gave %v, want fn run on the pinned connection", err)
	}
}

// TestPoolOfReportsTheSessionsPool covers a handle, a transaction, a pinned session, a transaction
// begun on a pinned session, and a session of another pool.
func TestPoolOfReportsTheSessionsPool(t *testing.T) {
	product := assembleEncrypted(t, encryptedDSN(t))
	handle := product.DB()
	delivered, err := handle.DB()
	if err != nil {
		t.Fatalf("reading the delivered handle's pool: %v", err)
	}
	other, err := product.Open(t.Context(), filepath.Join(t.TempDir(), "other.db"))
	if err != nil {
		t.Fatalf("opening a second connection: %v", err)
	}
	t.Cleanup(func() { _ = Close(other) })
	otherPool, err := other.DB()
	if err != nil {
		t.Fatalf("reading the second connection's pool: %v", err)
	}
	if otherPool == delivered {
		t.Fatal("the second connection has the delivered pool, so the cases below cannot tell pools apart")
	}

	t.Run("a handle", func(t *testing.T) {
		if got := PoolOf(handle); got != delivered {
			t.Errorf("PoolOf(handle) = %p, want the handle's pool %p", got, delivered)
		}
	})
	t.Run("a transaction", func(t *testing.T) {
		err := handle.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
			if got := PoolOf(tx); got != delivered {
				t.Errorf("PoolOf(transaction) = %p, want the pool it was begun on %p", got, delivered)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("running the transaction: %v", err)
		}
	})
	t.Run("a pinned session", func(t *testing.T) {
		err := Connection(t.Context(), handle, time.Second, func(session *gorm.DB) error {
			if got := PoolOf(session); got != delivered {
				t.Errorf("PoolOf(pinned session) = %p, want the pinned connection's pool %p", got, delivered)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("running Connection: %v", err)
		}
	})
	t.Run("a transaction begun on a pinned session", func(t *testing.T) {
		err := Connection(t.Context(), handle, time.Second, func(session *gorm.DB) error {
			return session.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
				if got := PoolOf(tx); got != delivered {
					t.Errorf("PoolOf(transaction on pinned session) = %p, want %p", got, delivered)
				}
				return nil
			})
		})
		if err != nil {
			t.Fatalf("running the transaction on the pinned session: %v", err)
		}
	})
	t.Run("a session of another pool", func(t *testing.T) {
		if got := PoolOf(other.WithContext(t.Context())); got != otherPool {
			t.Errorf("PoolOf(another pool's session) = %p, want %p", got, otherPool)
		}
		if PoolOf(other.WithContext(t.Context())) == delivered {
			t.Error("PoolOf on another pool's session returned the delivered pool")
		}
	})
}
