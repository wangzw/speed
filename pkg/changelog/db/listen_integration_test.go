//go:build integration

package db

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
)

func listenerCount(t *testing.T, database db.Database) int {
	t.Helper()
	var n int
	if err := database.DB().WithContext(context.Background()).Raw(`SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND query ILIKE 'LISTEN %'
		AND pid <> pg_backend_pid()`).Row().Scan(&n); err != nil {
		t.Fatalf("counting the listening backends: %v", err)
	}
	return n
}

func waitForListeners(t *testing.T, database db.Database, want int) {
	t.Helper()
	eventually(t, "the listening backends to be open", func() bool {
		return listenerCount(t, database) >= want
	})
}

// TestPostgresCommitNotificationsReachAnotherReplica checks a committed append closes the other
// replica's channel and an open transaction closes nothing yet.
func TestPostgresCommitNotificationsReachAnotherReplica(t *testing.T) {
	dsn := pgtest.Acquire(t)
	spec := postgresSpec(t, dsn, "1h", changelog.Stream{Name: "x"}, changelog.Stream{Name: "y"})
	writer := startAssembly(t, spec)
	reader := startAssembly(t, spec)
	waitForListeners(t, reader.database, 2)

	changed := reader.log.Changed("x")
	tx := writer.database.DB().WithContext(context.Background()).Begin()
	if tx.Error != nil {
		t.Fatalf("beginning the writer's transaction: %v", tx.Error)
	}
	defer func() { _ = tx.Rollback().Error }()
	pos, err := writer.log.Append(tx, "x", changelog.Record{Kind: "k"})
	if err != nil || pos != 1 {
		t.Fatalf("the writer's Append returned %d, %v, want 1, nil", pos, err)
	}
	waitOpen(t, changed, 100*time.Millisecond, "replica B's Changed while replica A's transaction is open")
	if err := tx.Commit().Error; err != nil {
		t.Fatalf("committing the writer's transaction: %v", err)
	}
	waitClosed(t, changed, "replica B's Changed after replica A committed")
}

// TestRolledBackAppendDoesNotCloseAChannel checks a rolled-back append sends no notification.
func TestRolledBackAppendDoesNotCloseAChannel(t *testing.T) {
	dsn := pgtest.Acquire(t)
	spec := postgresSpec(t, dsn, "1h", changelog.Stream{Name: "x"}, changelog.Stream{Name: "y"})
	writer := startAssembly(t, spec)
	reader := startAssembly(t, spec)
	waitForListeners(t, reader.database, 2)

	changedX := reader.log.Changed("x")
	changedY := reader.log.Changed("y")
	rolled := errors.New("roll this append back on purpose")
	err := writer.database.DB().WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
		if _, err := writer.log.Append(tx, "x", changelog.Record{Kind: "k"}); err != nil {
			return err
		}
		return rolled
	})
	if !errors.Is(err, rolled) {
		t.Fatalf("the rolled-back append returned %v, want its own error", err)
	}
	appendOne(t, writer.database, writer.log, "y", changelog.Record{Kind: "k"})
	waitClosed(t, changedY, "replica B's Changed after a commit on stream y")
	select {
	case <-changedX:
		t.Fatal("Changed on stream x closed after a rolled-back append to x")
	default:
	}
	waitOpen(t, changedX, 100*time.Millisecond, "Changed on stream x after a rolled-back append to x")
}

// TestListeningConnectionReconnectsAfterTermination terminates the listening backend and checks
// that the reconnect itself closes every stream's channel and that a later commit closes it again
// through the notification path, since the poll stays at an hour; the reopen wait is shortened so
// the reconnect happens inside the test.
func TestListeningConnectionReconnectsAfterTermination(t *testing.T) {
	dsn := pgtest.Acquire(t)
	spec := postgresSpec(t, dsn, "1h", changelog.Stream{Name: "x"})
	writer := startAssembly(t, spec)
	reader := startAssembly(t, spec)
	waitForListeners(t, reader.database, 2)
	for _, a := range []*liveAssembly{writer, reader} {
		s := a.log.(*store)
		s.mu.Lock()
		s.reopenAfter = 20 * time.Millisecond
		s.mu.Unlock()
	}

	changed := reader.log.Changed("x")
	var terminated int
	err := reader.database.DB().WithContext(context.Background()).Raw(`SELECT count(*) FROM (
		SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		WHERE datname = current_database() AND query ILIKE 'LISTEN %'
		AND pid <> pg_backend_pid()) t`).Row().Scan(&terminated)
	if err != nil {
		t.Fatalf("terminating the listening backends: %v", err)
	}
	if terminated < 1 {
		t.Fatal("no listening backend was terminated")
	}
	waitClosed(t, changed, "Changed on every stream when the listener reconnected")

	waitForListeners(t, reader.database, 2)
	next := reader.log.Changed("x")
	appendOne(t, writer.database, writer.log, "x", changelog.Record{Kind: "k"})
	waitClosed(t, next, "Changed after a commit following the reconnect")
}

// TestStopClosesTheListenerAndIsReentrant checks Stop ends the routines, closes the listening
// backend and tolerates further Stop or Close calls.
func TestStopClosesTheListenerAndIsReentrant(t *testing.T) {
	exerciseListenerLifecycle(t, true)
}

// TestCloseClosesTheListenerAndIsReentrant checks Close ends the routines, closes the listening
// backend and tolerates further Close or Stop calls.
func TestCloseClosesTheListenerAndIsReentrant(t *testing.T) {
	exerciseListenerLifecycle(t, false)
}

func exerciseListenerLifecycle(t *testing.T, stopFirst bool) {
	t.Helper()
	dsn := pgtest.Acquire(t)
	reader := startAssembly(t, postgresSpec(t, dsn, "1h", changelog.Stream{Name: "x"}))
	waitForListeners(t, reader.database, 1)
	s := reader.log.(*store)
	stopCall := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Second))
		defer cancel()
		return Module().Stop(ctx, nil, s)
	}
	closeCall := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Second))
		defer cancel()
		return Module().Close(ctx, nil, s)
	}
	first, second := stopCall, stopCall
	if !stopFirst {
		first, second = closeCall, closeCall
	}
	if err := first(); err != nil {
		t.Fatalf("the first lifecycle call returned %v, want nil", err)
	}
	s.mu.Lock()
	done := s.done
	s.mu.Unlock()
	select {
	case <-done:
	default:
		t.Fatal("the background routines were still running after the lifecycle call returned")
	}
	eventually(t, "the listener's backend to close", func() bool {
		return listenerCount(t, reader.database) == 0
	})
	if err := second(); err != nil {
		t.Fatalf("the repeated lifecycle call returned %v, want nil", err)
	}
	var other error
	if stopFirst {
		other = closeCall()
	} else {
		other = stopCall()
	}
	if other != nil {
		t.Fatalf("the other lifecycle call returned %v, want nil", other)
	}
}
