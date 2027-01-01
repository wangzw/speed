// Package db implements the change log capability: it registers the module
// changelog.db, stores the streams other modules declare in three tables of the
// delivered database, appends and reads entries and consumer positions inside
// the caller's transaction, deletes entries past their stream's retention, and
// wakes readers after a commit. It delivers changelog.Log,
// changelog.Positions, changelog.Starter, changelog.KeyReader and
// changelog.PositionReader, all exclusively, from one instance.
package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/config"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/log"
)

// ModuleName is this module's name in the registry.
const ModuleName = "changelog.db"

// ConfigNamespace is where this module's input items are mounted, which is the
// module name.
const ConfigNamespace = ModuleName

const (
	statementTimeout = 30 * time.Second
	closeTimeout     = 5 * time.Second
)

//go:embed migrations
var migrationRoot embed.FS

var migrationsFS = func() fs.FS {
	sub, err := fs.Sub(migrationRoot, "migrations")
	if err != nil {
		panic(ModuleName + ": the embedded migration tree: " + err.Error())
	}
	return sub
}()

func init() { core.ProcessRegistry.Register(Module()) }

var (
	_ changelog.Log            = (*store)(nil)
	_ changelog.Positions      = (*store)(nil)
	_ changelog.Starter        = (*store)(nil)
	_ changelog.KeyReader      = (*store)(nil)
	_ changelog.PositionReader = (*store)(nil)
)

// Module is the descriptor a host registers. The database capability is
// required and the logger is optional; every capability is delivered
// exclusively by the one instance.
func Module() core.Module {
	return core.Module{
		Name: ModuleName,
		Requires: []core.Requirement{
			{Token: (*db.Database)(nil)},
			{Token: (*log.Logger)(nil), Optional: true},
		},
		Provides: []core.Provision{
			{Token: (*changelog.Log)(nil), Exclusive: true},
			{Token: (*changelog.Positions)(nil), Exclusive: true},
			{Token: (*changelog.Starter)(nil), Exclusive: true},
			{Token: (*changelog.KeyReader)(nil), Exclusive: true},
			{Token: (*changelog.PositionReader)(nil), Exclusive: true},
		},
		Resources: []any{schema(), db.Migrations{FS: migrationsFS}},

		Prepare: func(_ context.Context, reg *core.Registry) (core.Enablement, error) {
			reader, err := readerOf(reg)
			if err != nil {
				return core.Enablement{}, err
			}
			if _, err := readSettings(reader); err != nil {
				return core.Enablement{}, err
			}
			return core.Enablement{State: core.StateEnabled}, nil
		},

		New: func(_ context.Context, reg *core.Registry) (any, error) {
			return newStore(reg)
		},

		Start: func(ctx context.Context, _ *core.Registry, instance any) error {
			if r, ok := productOf(instance); ok {
				r.start(ctx)
			}
			return nil
		},

		Stop: func(ctx context.Context, _ *core.Registry, instance any) error {
			if r, ok := productOf(instance); ok {
				return r.stop(ctx)
			}
			return nil
		},

		Close: func(ctx context.Context, _ *core.Registry, instance any) error {
			if r, ok := productOf(instance); ok {
				return r.stop(ctx)
			}
			return nil
		},
	}
}

func productOf(instance any) (*store, bool) {
	r, ok := instance.(*store)
	return r, ok && r != nil
}

func readerOf(reg *core.Registry) (config.Reader, error) {
	reader, err := core.Resolve[config.Reader](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the configuration reader: %w", ModuleName, err)
	}
	return reader, nil
}

func loggerOf(reg *core.Registry) (*slog.Logger, error) {
	delivered, err := core.Resolve[log.Logger](reg)
	if err != nil {
		if errors.Is(err, core.ErrMissingProvider) {
			return log.Default(), nil
		}
		return nil, fmt.Errorf("%s: taking up the logger this module reports through: %w", ModuleName, err)
	}
	return delivered.Named(ModuleName), nil
}

type store struct {
	handle   *gorm.DB
	database db.Database
	sql      statements
	logger   *slog.Logger
	set      construction
	streams  streams
	dialect  db.Dialect
	sig      *signaler
	watch    *watcher

	// listen opens the listening connection; newStore sets db.Listen, and tests
	// replace it to control when a connection succeeds.
	listen func(context.Context, db.Database, string) (db.Notifications, error)

	// beforeReadEntries runs between Read's floor statement and its entries
	// statement when a test sets it, so the gap check can be exercised.
	beforeReadEntries func()

	// reopenAfter shortens the wait before listenLoop reopens a lost or failed
	// listening connection when a test sets it, while the poll stays at its
	// configured interval.
	reopenAfter time.Duration

	mu            sync.Mutex
	started       bool
	stopped       bool
	work          context.Context
	cancelWork    context.CancelFunc
	done          chan struct{}
	notifications db.Notifications
}

func newStore(reg *core.Registry) (*store, error) {
	reader, err := readerOf(reg)
	if err != nil {
		return nil, err
	}
	set, err := readSettings(reader)
	if err != nil {
		return nil, err
	}
	database, err := core.Resolve[db.Database](reg)
	if err != nil {
		return nil, fmt.Errorf("%s: taking up the database: %w", ModuleName, err)
	}
	stmts, err := statementsFor(database.Dialect())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ModuleName, err)
	}
	logger, err := loggerOf(reg)
	if err != nil {
		return nil, err
	}
	collected, err := collectStreams(reg)
	if err != nil {
		return nil, err
	}
	handle := database.DB()
	if db.PoolOf(handle) == nil {
		return nil, fmt.Errorf("%s: the delivered handle has no connection pool", ModuleName)
	}
	r := &store{
		handle:   handle,
		database: database,
		sql:      stmts,
		logger:   logger,
		set:      set,
		streams:  collected,
		dialect:  database.Dialect(),
		sig:      newSignaler(),
		listen:   db.Listen,
	}
	if r.dialect == db.SQLite {
		r.watch = newWatcher(min(watchInitialDelay, set.pollInterval))
	}
	r.work, r.cancelWork = context.WithCancel(context.Background())
	return r, nil
}

func (r *store) start(ctx context.Context) {
	r.mu.Lock()
	if r.started || r.stopped {
		r.mu.Unlock()
		return
	}
	r.cancelWork()
	r.work, r.cancelWork = context.WithCancel(context.WithoutCancel(ctx))
	work := r.work
	done := make(chan struct{})
	r.done = done
	r.started = true
	r.mu.Unlock()

	_ = r.sweepOnce(work)
	previous, err := r.readCounters(work)
	if err != nil {
		if work.Err() == nil {
			r.logger.Warn("changelog.db: reading the stream counters at startup failed; the poll still "+
				"compares them at its next interval", "error", err)
		}
		previous = map[string]int64{}
	}

	var wg sync.WaitGroup
	launch := func(fn func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(work)
		}()
	}
	launch(func(c context.Context) { r.pollLoop(c, previous) })
	launch(r.sweepLoop)
	if r.watch != nil {
		launch(r.watchLoop)
	} else {
		launch(r.listenLoop)
	}
	go func() {
		wg.Wait()
		close(done)
	}()
}

func (r *store) stop(ctx context.Context) error {
	r.mu.Lock()
	if !r.stopped {
		r.stopped = true
		if r.cancelWork != nil {
			r.cancelWork()
		}
	}
	started, done := r.started, r.done
	r.mu.Unlock()
	if started && done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return fmt.Errorf("%s: the background routines did not end before the stop stage's context did: %w",
				ModuleName, ctx.Err())
		}
	}
	r.mu.Lock()
	notifications := r.notifications
	r.notifications = nil
	r.mu.Unlock()
	if notifications != nil {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancel()
		if err := notifications.Close(closeCtx); err != nil {
			return fmt.Errorf("%s: closing the listening connection: %w", ModuleName, err)
		}
	}
	return nil
}
