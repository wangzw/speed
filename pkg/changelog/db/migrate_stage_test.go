package db

import (
	"context"
	"fmt"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/changelog"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
)

type migrateStageSeen struct {
	called       bool
	started      bool
	latestBefore int64
	latestAfter  int64
	err          error
}

func migratingModule(stream string, after int64, seen *migrateStageSeen) core.Module {
	return core.Module{
		Name:      "test.migrating",
		Resources: []any{changelog.Stream{Name: stream}},
		Requires: []core.Requirement{
			{Token: (*db.Database)(nil)},
			{Token: (*changelog.Log)(nil)},
			{Token: (*changelog.Starter)(nil)},
		},
		Prepare: func(context.Context, *core.Registry) (core.Enablement, error) {
			return core.Enablement{State: core.StateEnabled}, nil
		},
		Migrate: func(ctx context.Context, reg *core.Registry, _ any) error {
			seen.called = true
			database, err := core.Resolve[db.Database](reg)
			if err != nil {
				return err
			}
			changelogLog, err := core.Resolve[changelog.Log](reg)
			if err != nil {
				return err
			}
			starter, err := core.Resolve[changelog.Starter](reg)
			if err != nil {
				return err
			}
			current, ok := starter.(*store)
			if !ok {
				return fmt.Errorf("changelog.Starter is %T, want *store", starter)
			}
			current.mu.Lock()
			seen.started = current.started
			current.mu.Unlock()
			seen.err = database.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				var txErr error
				if seen.latestBefore, txErr = changelogLog.Latest(tx, stream); txErr != nil {
					return txErr
				}
				if startErr := starter.StartAfter(tx, stream, after); startErr != nil {
					return startErr
				}
				seen.latestAfter, txErr = changelogLog.Latest(tx, stream)
				return txErr
			})
			return seen.err
		},
	}
}

// TestLatestAndStartAfterInADependentModulesMigrate checks that a module depending on changelog.db can call Latest and StartAfter in its Migrate before changelog.db starts, and that an append after the start continues from the start.
func TestLatestAndStartAfterInADependentModulesMigrate(t *testing.T) {
	var seen migrateStageSeen
	a := startAssembly(t, assemblySpec{
		engine: "sqlite",
		extras: []core.Module{migratingModule("test.migrated", 41, &seen)},
	})
	if !seen.called {
		t.Fatal("the dependent module's Migrate did not run")
	}
	if seen.started {
		t.Error("changelog.db had started before the dependent module's Migrate ran")
	}
	if seen.err != nil {
		t.Fatalf("Latest and StartAfter in Migrate: %v", seen.err)
	}
	if seen.latestBefore != 0 || seen.latestAfter != 41 {
		t.Errorf("Latest in Migrate was %d before StartAfter(41) and %d after, want 0 and 41",
			seen.latestBefore, seen.latestAfter)
	}
	pos := appendOne(t, a.database, a.log, "test.migrated", changelog.Record{Kind: "k"})
	if pos != 42 {
		t.Errorf("the first Append after Start got position %d, want 42", pos)
	}
}
