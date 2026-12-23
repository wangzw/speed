package db

import (
	"context"
	"io/fs"

	"gorm.io/gorm"
)

// Migrations is the resource a module with tables declares to hand its
// migration files over.
type Migrations struct {
	// FS holds one subdirectory per dialect, named by that dialect's value. Files are applied in name order, so a 0001_ prefix makes lexical order agree with intended order; a declaration without a subdirectory for the running dialect is zero migrations for it, not an error.
	FS fs.FS
}

// BeforeMigrate is the resource a module declares to run a step ahead of the
// first pending migration. With at least one migration pending, the run calls
// every hook under the migration mutex, in the dependency order of the modules
// this drive takes in and then declaration order within a module, with the
// context Migrate received and a fresh copy of the pending list in apply order;
// a hook that changes its slice changes neither the run nor what a later hook
// sees. A declaration without Run fails the run with ErrMigrationFailed naming
// its module, whether or not a migration is pending. A hook that returns an
// error stops the run before any migration of this run is applied and later
// hooks are not called; the run fails with ErrMigrationFailed naming the hook's
// module and preserves the hook's error with %w. A hook's panic propagates. With
// nothing pending no hook is called.
//
// Hooks run outside the connection the migration run pins, so on a pool of one
// connection a hook issuing statements through the delivered handle waits for
// that connection until the hook's context ends.
type BeforeMigrate struct {
	// Run is the step itself.
	Run func(ctx context.Context, pending []PlannedMigration) error
}

// Plugin is the resource a module declares to have a GORM plugin installed on
// every handle this module hands out. It is installed as given.
type Plugin struct {
	// Plugin is the plugin itself, installed with (*gorm.DB).Use.
	Plugin gorm.Plugin
}
