//go:build integration

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/internal/configtest"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
)

const listenChannel = "speed_changelog"

func listenDatabase(t *testing.T, items map[string]any) db.Database {
	t.Helper()
	section := map[string]any{"dsn": pgtest.Acquire(t)}
	for key, value := range items {
		section[key] = value
	}
	body, err := json.Marshal(map[string]any{"db": map[string]any{"postgres": section}})
	if err != nil {
		t.Fatalf("encoding the configuration for the listening cases: %v", err)
	}
	module := Module()
	reader := configtest.Reader(t, string(body), module)
	reg := core.New()
	reg.Register(config.Module())
	reg.Register(module)
	reg.Supply(reader, config.ModuleName)
	built, err := module.New(t.Context(), reg)
	if err != nil {
		t.Fatalf("building the database instance: %v", err)
	}
	database, ok := built.(db.Database)
	if !ok {
		t.Fatalf("the module's New built a %T, want db.Database", built)
	}
	t.Cleanup(func() {
		if err := module.Close(t.Context(), reg, database); err != nil {
			t.Errorf("closing the database instance: %v", err)
		}
	})
	return database
}

func openListen(t *testing.T, database db.Database) db.Notifications {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(10*time.Second))
	defer cancel()
	notifications, err := db.Listen(ctx, database, listenChannel)
	if err != nil {
		t.Fatalf("opening the listening connection: %v", err)
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), coretest.Scale(5*time.Second))
		defer closeCancel()
		if err := notifications.Close(closeCtx); err != nil {
			t.Errorf("closing the listening connection: %v", err)
		}
	})
	return notifications
}

func sendNotification(tx *gorm.DB, payload string) error {
	return tx.Exec("SELECT pg_notify(?, ?)", listenChannel, payload).Error
}

func waitNotification(t *testing.T, notifications db.Notifications) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(10*time.Second))
	defer cancel()
	payload, err := notifications.Wait(ctx)
	if err != nil {
		t.Fatalf("waiting for a notification: %v", err)
	}
	return payload
}

// TestListenReceivesCommittedNotificationsAndNotRolledBackOnes checks that a
// committed transaction's NOTIFY reaches Wait and a rolled-back one does not.
func TestListenReceivesCommittedNotificationsAndNotRolledBackOnes(t *testing.T) {
	database := listenDatabase(t, nil)
	notifications := openListen(t, database)

	rollback := errors.New("rolling this transaction back on purpose")
	err := database.DB().Transaction(func(tx *gorm.DB) error {
		if err := sendNotification(tx, "rolled-back"); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("the rolled-back transaction returned %v, want its own error", err)
	}

	if err := database.DB().Transaction(func(tx *gorm.DB) error {
		return sendNotification(tx, "committed")
	}); err != nil {
		t.Fatalf("sending the committed notification: %v", err)
	}

	if payload := waitNotification(t, notifications); payload != "committed" {
		t.Fatalf("Wait returned payload %q, want %q; a rolled-back notification must not be delivered",
			payload, "committed")
	}
}

// TestListenWaitReturnsTheContextErrorWhenTheContextEnds checks that ending Wait's
// context returns its error and leaves the listening connection usable.
func TestListenWaitReturnsTheContextErrorWhenTheContextEnds(t *testing.T) {
	database := listenDatabase(t, nil)
	notifications := openListen(t, database)

	deadline, cancelDeadline := context.WithTimeout(t.Context(), coretest.Scale(100*time.Millisecond))
	defer cancelDeadline()
	if payload, err := notifications.Wait(deadline); payload != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Wait with a deadline returned payload %q and error %v, want empty payload and %v",
			payload, err, context.DeadlineExceeded)
	}

	cancelled, cancelWait := context.WithCancel(t.Context())
	cancelWait()
	if payload, err := notifications.Wait(cancelled); payload != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("Wait with a cancelled context returned payload %q and error %v, want empty payload and %v",
			payload, err, context.Canceled)
	}

	if err := database.DB().Transaction(func(tx *gorm.DB) error {
		return sendNotification(tx, "after-context")
	}); err != nil {
		t.Fatalf("sending the notification after the context ended: %v", err)
	}
	if payload := waitNotification(t, notifications); payload != "after-context" {
		t.Errorf("Wait returned payload %q after a context ended, want %q", payload, "after-context")
	}
}

// TestListenCloseIsReentrant checks that Close succeeds on a closed listener.
func TestListenCloseIsReentrant(t *testing.T) {
	database := listenDatabase(t, nil)
	notifications := openListen(t, database)
	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Second))
	defer cancel()
	if err := notifications.Close(ctx); err != nil {
		t.Errorf("the first Close returned %v, want nil", err)
	}
	if err := notifications.Close(ctx); err != nil {
		t.Errorf("the second Close returned %v, want nil", err)
	}
}

// TestListenOpensOutsideTheConnectionPool checks that the listening connection does
// not take the pool's only connection and receives notifications while that
// connection is held by an open transaction.
func TestListenOpensOutsideTheConnectionPool(t *testing.T) {
	database := listenDatabase(t, map[string]any{"max-open-conns": 1, "max-idle-conns": 1})
	pool, err := database.DB().DB()
	if err != nil {
		t.Fatalf("reaching the connection pool: %v", err)
	}
	tx := database.DB().WithContext(t.Context()).Begin()
	if tx.Error != nil {
		t.Fatalf("holding the pool's only connection: %v", tx.Error)
	}
	defer func() { _ = tx.Rollback().Error }()
	if held := pool.Stats().InUse; held != 1 {
		t.Fatalf("the open transaction holds %d connections, want the pool's only one", held)
	}

	openCtx, cancelOpen := context.WithTimeout(t.Context(), coretest.Scale(5*time.Second))
	defer cancelOpen()
	notifications, err := db.Listen(openCtx, database, listenChannel)
	if err != nil {
		t.Fatalf("Listen while the pool's only connection is held: %v", err)
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), coretest.Scale(5*time.Second))
		defer closeCancel()
		if err := notifications.Close(closeCtx); err != nil {
			t.Errorf("closing the listening connection: %v", err)
		}
	})
	if stats := pool.Stats(); stats.InUse != 1 || stats.OpenConnections != 1 {
		t.Errorf("after Listen the pool has %d connections in use and %d open, want the one the transaction holds",
			stats.InUse, stats.OpenConnections)
	}

	if err := sendNotification(tx, "while-held"); err != nil {
		t.Fatalf("sending a notification in the open transaction: %v", err)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatalf("committing the held transaction: %v", err)
	}
	if payload := waitNotification(t, notifications); payload != "while-held" {
		t.Errorf("Wait returned payload %q, want %q", payload, "while-held")
	}
}

// TestListenReportsAnUnreachableLocatorWithoutItsPassword checks that a failed
// listening connection wraps ErrConnectFailed and never echoes the password.
func TestListenReportsAnUnreachableLocatorWithoutItsPassword(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("taking a port nothing listens on: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if closeErr := listener.Close(); closeErr != nil {
		t.Fatalf("releasing the unused port: %v", closeErr)
	}
	const password = "listen-secret-71c4"
	dsn := fmt.Sprintf("postgres://speed:%s@127.0.0.1:%d/speed?sslmode=disable&connect_timeout=2", password, port)

	ctx, cancel := context.WithTimeout(t.Context(), coretest.Scale(5*time.Second))
	defer cancel()
	notifications, err := listen(ctx, dsn, listenChannel)
	if notifications != nil {
		t.Errorf("listen against an unreachable port returned a %T, want none", notifications)
	}
	if !errors.Is(err, db.ErrConnectFailed) {
		t.Fatalf("listen against an unreachable port returned %v, want ErrConnectFailed", err)
	}
	if strings.Contains(err.Error(), password) {
		t.Errorf("the failure echoes the password: %v", err)
	}
	if strings.Contains(err.Error(), dsn) {
		t.Errorf("the failure echoes the locator: %v", err)
	}
}
