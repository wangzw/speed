//go:build integration

package inbox

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/core/coretest"
	dbpostgres "github.com/vislake/speed/pkg/db/postgres"
	"github.com/vislake/speed/pkg/internal/pgpool/pgtest"
	"github.com/vislake/speed/pkg/notification"
)

func init() {
	engines = append(engines, engine{
		name:     "postgres",
		database: dbpostgres.Module(),
		section:  "postgres",
		locate:   pgtest.Acquire,
	})
}

// TestWriteTxConcurrentSameKeyOnPostgres checks that two transactions writing
// one dedupe key serialise: the second waits, returns the first's row after it
// commits, and lands its own after it rolls back.
func TestWriteTxConcurrentSameKeyOnPostgres(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		if e.name != "postgres" {
			t.Skip("the case needs PostgreSQL row locking")
		}
		for _, tc := range []struct {
			name     string
			rollback bool
		}{
			{name: "first commits"},
			{name: "first rolls back", rollback: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				e.on(t, host{}).drive(t, func(_ context.Context, reg *core.Registry) error {
					s := product(t, reg)
					ctx := tenantCtx(t, reg, "acme")
					writer := writerOf(t, reg)
					abandoned := errors.New("rollback the first transaction")

					firstMsg := make(chan notification.Message, 1)
					release := make(chan struct{})
					firstDone := make(chan error, 1)
					go func() {
						var msg notification.Message
						err := s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
							var writeErr error
							msg, writeErr = writer.WriteTx(tx, "user-1", sample(), "key-1")
							if writeErr != nil {
								return writeErr
							}
							firstMsg <- msg
							<-release
							if tc.rollback {
								return abandoned
							}
							return nil
						})
						firstDone <- err
					}()
					timer := time.NewTimer(coretest.Scale(5 * time.Second))
					defer timer.Stop()
					var first notification.Message
					select {
					case first = <-firstMsg:
					case <-timer.C:
						t.Fatal("timed out waiting for the first transaction to write the message")
					}

					started := make(chan struct{})
					type result struct {
						msg notification.Message
						err error
					}
					secondDone := make(chan result, 1)
					go func() {
						var msg notification.Message
						err := s.handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
							close(started)
							var writeErr error
							msg, writeErr = writer.WriteTx(tx, "user-1", sample(), "key-1")
							return writeErr
						})
						secondDone <- result{msg: msg, err: err}
					}()
					select {
					case <-started:
					case <-timer.C:
						t.Fatal("timed out waiting for the second transaction to start")
					}
					select {
					case second := <-secondDone:
						t.Fatalf("the second WriteTx returned while the first transaction held the dedupe key: %+v", second)
					case <-time.After(coretest.Scale(100 * time.Millisecond)):
					}
					close(release)

					select {
					case err := <-firstDone:
						if tc.rollback {
							if !errors.Is(err, abandoned) {
								t.Errorf("the first transaction ended with %v, want rollback", err)
							}
						} else if err != nil {
							t.Errorf("committing the first transaction: %v", err)
						}
					case <-timer.C:
						t.Fatal("timed out waiting for the first transaction to finish")
					}
					var second result
					select {
					case second = <-secondDone:
					case <-timer.C:
						t.Fatal("timed out waiting for the second transaction to finish")
					}
					if second.err != nil {
						t.Errorf("the second transaction failed: %v", second.err)
						return errCaseFailed
					}
					if n := rowCount(t, s); n != 1 {
						t.Errorf("the table holds %d rows, want one", n)
					}
					entries := changelogEntries(t, s)
					if len(entries) != 1 {
						t.Errorf("the change log holds %d records, want one", len(entries))
						return errCaseFailed
					}
					if tc.rollback {
						if second.msg.ID == first.ID || second.msg.ID == "" {
							t.Errorf("after rollback the second write returned %q, want its own new row, not %q",
								second.msg.ID, first.ID)
						}
						if entries[0].Key != second.msg.ID {
							t.Errorf("the record's key is %q, want the second row %q", entries[0].Key, second.msg.ID)
						}
					} else {
						if second.msg.ID != first.ID {
							t.Errorf("after commit the second write returned %q, want the first row %q",
								second.msg.ID, first.ID)
						}
						if entries[0].Key != first.ID {
							t.Errorf("the record's key is %q, want the first row %q", entries[0].Key, first.ID)
						}
					}
					return nil
				})
			})
		}
	})
}
