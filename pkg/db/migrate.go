package db

import (
	"cmp"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/core"
)

// MigrationLock is the cross-process mutex the migration run is held under; an implementation supplies one when its dialect appears in multi-replica deployments. Both halves take the connection the whole run is pinned to: a session-scoped mutex taken on one connection and given up on another is never given up. Acquire waits within the implementation's deadline and reports ErrMigrationLockTimeout once it passes.
type MigrationLock interface {
	// Acquire takes the mutex on conn, waiting for another process to release
	// it.
	Acquire(ctx context.Context, conn *sql.Conn) error
	// Release gives the mutex up on conn, the connection it was taken on. It
	// runs on the failing path too.
	Release(ctx context.Context, conn *sql.Conn) error
}

// recordTableName is the table that records which migrations have been applied,
// a row per applied migration keyed by the declaring module and the file name.
const recordTableName = "db_migrations"

const (
	createRecordTable = `CREATE TABLE IF NOT EXISTS db_migrations (
	module TEXT NOT NULL,
	file TEXT NOT NULL,
	applied_at TIMESTAMP NOT NULL,
	PRIMARY KEY (module, file)
)`
	selectRecords        = `SELECT module, file FROM db_migrations`
	selectAppliedRecords = `SELECT module, file, applied_at FROM db_migrations`
	insertRecord         = `INSERT INTO db_migrations (module, file, applied_at) VALUES (?, ?, ?)`
)

// MigrationRecord is one row of the migration record table: a migration the
// database records as applied.
type MigrationRecord struct {
	// Module is the name of the module that declared the migration.
	Module string
	// File is the migration file's name within that module's dialect directory.
	File string
	// AppliedAt is the time the migration was recorded, in UTC.
	AppliedAt time.Time
}

// AppliedMigrations returns the recorded migrations ordered by module and then
// file name, with each AppliedAt in UTC, and issues no write. An absent record
// table yields an empty slice and a nil error. A nil handle is refused before
// any statement; a failed existence check or read returns an error wrapping the
// driver's error rather than a sentinel.
func AppliedMigrations(ctx context.Context, handle *gorm.DB) ([]MigrationRecord, error) {
	if handle == nil {
		return nil, fmt.Errorf("db: reading the migration record table %q needs a handle", recordTableName)
	}
	session := handle.WithContext(ctx)
	tables, err := session.Migrator().GetTables()
	if err != nil {
		return nil, fmt.Errorf("db: checking for the migration record table %q failed: %w", recordTableName, err)
	}
	if !slices.Contains(tables, recordTableName) {
		return []MigrationRecord{}, nil
	}
	var records []MigrationRecord
	if err := session.Raw(selectAppliedRecords).Scan(&records).Error; err != nil {
		return nil, fmt.Errorf("db: reading the migration record table %q failed: %w", recordTableName, err)
	}
	if records == nil {
		records = []MigrationRecord{}
	}
	for i := range records {
		records[i].AppliedAt = records[i].AppliedAt.UTC()
	}
	slices.SortFunc(records, func(a, b MigrationRecord) int {
		return compareRecordOrder(
			recordKey{module: a.Module, file: a.File},
			recordKey{module: b.Module, file: b.File},
		)
	})
	return records, nil
}

// PlannedMigration is one migration file a registered module declares for a
// dialect.
type PlannedMigration struct {
	// Module is the name of the module that declares the file.
	Module string
	// File is the migration file's name within the module's dialect directory.
	File string
	// Body is the migration file's content.
	Body string
}

// DeclaredMigrations returns every migration the registered modules declare for
// dialect, ordered by module dependency rank and then by file name, reading
// descriptors alone. A module without a subdirectory for dialect contributes
// nothing; collection and admission failures wrap ErrMigrationFailed and name
// the module and file.
func DeclaredMigrations(reg *core.Registry, dialect Dialect) ([]PlannedMigration, error) {
	return collectPlanned(reg, dialect, nil)
}

type recordKey struct {
	module string
	file   string
}

func compareRecordOrder(a, b recordKey) int {
	if order := cmp.Compare(a.module, b.module); order != 0 {
		return order
	}
	return cmp.Compare(a.file, b.file)
}

// applyMigrations applies every declared migration the record table does not list, recording each one. One connection is borrowed and kept for the whole run, so the session-scoped mutex and the statements it orders sit on the same connection and the run occupies one connection rather than two.
func applyMigrations(ctx context.Context, reg *core.Registry, handle *gorm.DB, dialect Dialect, lock MigrationLock, logger *slog.Logger) (err error) {
	pool, err := handle.DB()
	if err != nil {
		return fmt.Errorf("%w: the %s handle has no connection pool to apply migrations on: %w",
			ErrMigrationFailed, dialect, err)
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		return fmt.Errorf("%w: taking the connection to apply the %s migrations on failed: %w",
			ErrMigrationFailed, dialect, err)
	}
	// Set when the mutex would not be given up: the connection is then thrown
	// away rather than handed back. See discard.
	stranded := false
	defer func() {
		if stranded {
			err = errors.Join(err, discard(conn))
			return
		}
		if closeErr := conn.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf(
				"%w: handing the migration run's connection back to the pool failed: %w",
				ErrMigrationFailed, closeErr))
		}
	}()

	if lock != nil {
		if lockErr := lock.Acquire(ctx, conn); lockErr != nil {
			// A timeout travels as it is: wrapping it would make both
			// sentinels match and point the host at the migrations.
			if errors.Is(lockErr, ErrMigrationLockTimeout) {
				return lockErr
			}
			return fmt.Errorf("%w: taking the migration mutex on the %s database failed: %w",
				ErrMigrationFailed, dialect, lockErr)
		}
		defer func() {
			applied := err == nil
			if releaseErr := lock.Release(ctx, conn); releaseErr != nil {
				stranded = true
				err = errors.Join(err, releaseFailed(dialect, applied, releaseErr))
			}
		}()
	}
	return applyUnderLock(ctx, reg, pinned(ctx, handle, conn), dialect, logger)
}

// pinned points the session's ConnPool at the borrowed connection, which keeps
// the run and its session-scoped mutex off whichever connection the pool hands
// out next.
func pinned(ctx context.Context, handle *gorm.DB, conn *sql.Conn) *gorm.DB {
	session := handle.WithContext(ctx)
	session.Statement.ConnPool = conn
	return session
}

// releaseFailed says where the failure fell, because ErrMigrationFailed alone
// would point the operator at migration files that are fine.
func releaseFailed(dialect Dialect, applied bool, cause error) error {
	if applied {
		return fmt.Errorf("%w: every migration was applied and recorded, and what failed afterwards is "+
			"giving the migration mutex on the %s database up — there is nothing wrong with the "+
			"migrations. This startup stops so that the session holding the mutex ends and the other "+
			"replicas are not left waiting for it: %w",
			ErrMigrationFailed, dialect, cause)
	}
	return fmt.Errorf("%w: the migration run did not finish, and giving the migration mutex on the %s "+
		"database up afterwards failed as well, so the other replicas wait for it until this session "+
		"ends: %w",
		ErrMigrationFailed, dialect, cause)
}

// discard throws the run's connection away instead of handing it back, because
// ending the session is the one remaining way to release a mutex that could not
// be given up.
func discard(conn *sql.Conn) error {
	// Raw reports the callback's error; ErrBadConn asks database/sql to drop
	// the connection, so seeing it back is the success case, as is ErrConnDone.
	err := conn.Raw(func(any) error { return driver.ErrBadConn })
	if err != nil && !errors.Is(err, driver.ErrBadConn) && !errors.Is(err, sql.ErrConnDone) {
		return fmt.Errorf("%w: dropping the migration run's connection failed, and the mutex stays held "+
			"until the server drops that session: %w", ErrMigrationFailed, err)
	}
	if err := conn.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
		return fmt.Errorf("%w: closing the migration run's connection failed: %w", ErrMigrationFailed, err)
	}
	return nil
}

// applyUnderLock is the run itself, with the mutex already held. The record table is looked up before it is created: PostgreSQL checks the privilege to create in the schema first, so creating it on every start would demand DDL privilege of a read-only service role.
func applyUnderLock(ctx context.Context, reg *core.Registry, session *gorm.DB, dialect Dialect, logger *slog.Logger) error {
	if !session.Migrator().HasTable(recordTableName) {
		if err := session.Exec(createRecordTable).Error; err != nil {
			return fmt.Errorf("%w: creating the migration record table %q failed: %w",
				ErrMigrationFailed, recordTableName, err)
		}
	}
	records, err := readRecords(session)
	if err != nil {
		return err
	}
	planned, err := collectMigrations(reg, dialect)
	if err != nil {
		return err
	}
	reportUnknownRecords(reg, dialect, records, planned, logger)
	applied := make(map[recordKey]struct{}, len(records))
	for _, record := range records {
		applied[record] = struct{}{}
	}
	pending := make([]PlannedMigration, 0, len(planned))
	for _, m := range planned {
		if _, done := applied[recordKey{module: m.Module, file: m.File}]; done {
			continue
		}
		pending = append(pending, m)
	}
	hooks, err := collectBeforeMigrate(reg)
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		if err := runBeforeMigrate(ctx, hooks, pending); err != nil {
			return err
		}
	}
	for _, m := range pending {
		if err := applyOne(session, m); err != nil {
			return err
		}
	}
	return nil
}

// readRecords returns every recorded migration in the order AppliedMigrations
// uses.
func readRecords(session *gorm.DB) ([]recordKey, error) {
	var rows []struct {
		Module string
		File   string
	}
	if err := session.Raw(selectRecords).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("%w: reading the migration record table %q failed: %w",
			ErrMigrationFailed, recordTableName, err)
	}
	records := make([]recordKey, 0, len(rows))
	for _, row := range rows {
		records = append(records, recordKey{module: row.Module, file: row.File})
	}
	slices.SortFunc(records, compareRecordOrder)
	return records, nil
}

// unknownRecordLimit bounds the entries one warning lists; count still reports
// every unknown record.
const unknownRecordLimit = 20

// reportUnknownRecords warns about applied records no registered module declares
// for dialect, and about each module whose declarations could not be read to
// judge them. A module whose declarations cannot be read is registered and may
// declare its records, so they are left out of the unknown list. It collects
// declarations only when the record table holds records this run did not plan,
// and it never fails the run.
func reportUnknownRecords(reg *core.Registry, dialect Dialect, records []recordKey,
	planned []PlannedMigration, logger *slog.Logger,
) {
	declared := make(map[recordKey]struct{}, len(planned))
	plannedModules := make(map[string]struct{}, len(planned))
	for _, m := range planned {
		declared[recordKey{module: m.Module, file: m.File}] = struct{}{}
		plannedModules[m.Module] = struct{}{}
	}
	var candidates []recordKey
	for _, record := range records {
		if _, ok := declared[record]; !ok {
			candidates = append(candidates, record)
		}
	}
	if len(candidates) == 0 {
		return
	}

	skipped := make(map[string]struct{})
	for _, group := range migrationsByModule(reg) {
		if _, covered := plannedModules[group.module]; covered {
			continue
		}
		files, err := filesFor(group.module, group.sets, dialect)
		if err != nil {
			logger.Warn("unknown migrations check skipped", "module", group.module, "error", err)
			skipped[group.module] = struct{}{}
			continue
		}
		for _, file := range files {
			declared[recordKey{module: file.Module, file: file.File}] = struct{}{}
		}
	}

	unknown := make([]string, 0, len(candidates))
	for _, record := range candidates {
		if _, ok := declared[record]; ok {
			continue
		}
		if _, ok := skipped[record.module]; ok {
			continue
		}
		unknown = append(unknown, record.module+"/"+record.file)
	}
	if len(unknown) == 0 {
		return
	}
	listed := unknown
	if len(listed) > unknownRecordLimit {
		listed = listed[:unknownRecordLimit]
	}
	logger.Warn("unknown migrations", "count", len(unknown), "migrations", listed)
}

// applyOne executes a migration and records it in one transaction, so it is neither recorded without running nor run twice. Holding the two together rests on the dialect putting DDL inside a transaction, and the file goes to the driver whole: splitting it here would mean parsing SQL.
func applyOne(session *gorm.DB, m PlannedMigration) error {
	err := session.Transaction(func(tx *gorm.DB) error {
		if execErr := tx.Exec(m.Body).Error; execErr != nil {
			return fmt.Errorf("executing it failed: %w", execErr)
		}
		if recordErr := tx.Exec(insertRecord, m.Module, m.File, time.Now().UTC()).Error; recordErr != nil {
			return fmt.Errorf("recording it in %q failed: %w", recordTableName, recordErr)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: migration %q declared by module %q: %w",
			ErrMigrationFailed, m.File, m.Module, err)
	}
	return nil
}

// collectMigrations turns the declared resources into the order to apply them.
// The order comes from dependencyRank, so a set of migrations applies in the
// same sequence whichever command applies them.
func collectMigrations(reg *core.Registry, dialect Dialect) ([]PlannedMigration, error) {
	return collectPlanned(reg, dialect, func(module string) bool {
		return migrationDomain(reg, module)
	})
}

// migrationDomain reports whether this drive takes in module's migrations and
// hooks. The declaring set forms the list and the participating set only
// narrows it; the two must not be collapsed into one. Collected by participation
// alone, a command that runs only the engine, whose tables belong to modules the
// closure never reaches, applies no migration at all and exits successfully.
func migrationDomain(reg *core.Registry, module string) bool {
	if !reg.Declaring(module) {
		return false
	}
	if reg.Participating(module) {
		if state, known := reg.Enablement(module); known && state.State == core.StateDisabled {
			return false
		}
	}
	return true
}

type beforeMigrateHook struct {
	module string
	run    func(ctx context.Context, pending []PlannedMigration) error
}

// collectBeforeMigrate takes the hooks of the modules this drive includes, in
// dependency order and then declaration order within a module.
func collectBeforeMigrate(reg *core.Registry) ([]beforeMigrateHook, error) {
	rank := dependencyRank(reg)

	byModule := make(map[string][]BeforeMigrate)
	var modules []string
	for _, declared := range core.Resources[BeforeMigrate](reg) {
		if !migrationDomain(reg, declared.Module) {
			continue
		}
		if _, seen := byModule[declared.Module]; !seen {
			modules = append(modules, declared.Module)
		}
		byModule[declared.Module] = append(byModule[declared.Module], declared.Value)
	}
	inDependencyOrder(rank, modules)

	hooks := make([]beforeMigrateHook, 0)
	for _, module := range modules {
		for _, declared := range byModule[module] {
			if declared.Run == nil {
				return nil, fmt.Errorf("%w: module %q declares a BeforeMigrate hook whose Run is nil; "+
					"give the declaration a Run function or remove it", ErrMigrationFailed, module)
			}
			hooks = append(hooks, beforeMigrateHook{module: module, run: declared.Run})
		}
	}
	return hooks, nil
}

func runBeforeMigrate(ctx context.Context, hooks []beforeMigrateHook, pending []PlannedMigration) error {
	for _, hook := range hooks {
		if err := hook.run(ctx, slices.Clone(pending)); err != nil {
			return fmt.Errorf("%w: the BeforeMigrate hook declared by module %q failed, and no migration "+
				"of this run was applied: %w", ErrMigrationFailed, hook.module, err)
		}
	}
	return nil
}

// collectPlanned reads the migrations of every registered module that include
// accepts, or every module when include is nil, in dependency order.
func collectPlanned(reg *core.Registry, dialect Dialect, include func(string) bool) ([]PlannedMigration, error) {
	planned := make([]PlannedMigration, 0)
	for _, group := range migrationsByModule(reg) {
		if include != nil && !include(group.module) {
			continue
		}
		files, err := filesFor(group.module, group.sets, dialect)
		if err != nil {
			return nil, err
		}
		planned = append(planned, files...)
	}
	return planned, nil
}

type moduleMigrations struct {
	module string
	sets   []Migrations
}

// migrationsByModule groups each registered module's migration declarations and
// orders the modules by dependency rank, the order both a run and the
// unknown-record check read them.
func migrationsByModule(reg *core.Registry) []moduleMigrations {
	rank := dependencyRank(reg)
	byModule := make(map[string][]Migrations)
	var modules []string
	for _, declared := range core.Resources[Migrations](reg) {
		if _, seen := byModule[declared.Module]; !seen {
			modules = append(modules, declared.Module)
		}
		byModule[declared.Module] = append(byModule[declared.Module], declared.Value)
	}
	inDependencyOrder(rank, modules)
	groups := make([]moduleMigrations, 0, len(modules))
	for _, module := range modules {
		groups = append(groups, moduleMigrations{module: module, sets: byModule[module]})
	}
	return groups
}

// filesFor reads one module's migrations for the running dialect, in file-name
// order, which is the whole of the order within a module.
func filesFor(module string, sets []Migrations, dialect Dialect) ([]PlannedMigration, error) {
	files := make([]PlannedMigration, 0)
	seen := make(map[string]struct{})
	for _, set := range sets {
		if set.FS == nil {
			continue
		}
		dir, err := fs.Sub(set.FS, string(dialect))
		if err != nil {
			return nil, fmt.Errorf("%w: reaching the %q migrations declared by module %q failed: %w",
				ErrMigrationFailed, dialect, module, err)
		}
		entries, err := fs.ReadDir(dir, ".")
		if err != nil {
			// No subdirectory for this dialect is zero migrations, not a
			// failure.
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("%w: reading the %q migrations declared by module %q failed: %w",
				ErrMigrationFailed, dialect, module, err)
		}
		for _, entry := range entries {
			if err := admit(module, dialect, entry); err != nil {
				return nil, err
			}
			if _, duplicate := seen[entry.Name()]; duplicate {
				// The record table is keyed by module and file name, so
				// the second one would count as applied without running.
				return nil, fmt.Errorf("%w: module %q declares %q twice among its %q migrations. "+
					"The record table is keyed by module and file name, so the second one would "+
					"count as applied without ever running",
					ErrMigrationFailed, module, entry.Name(), dialect)
			}
			seen[entry.Name()] = struct{}{}
			body, err := fs.ReadFile(dir, entry.Name())
			if err != nil {
				return nil, fmt.Errorf("%w: reading migration %q declared by module %q failed: %w",
					ErrMigrationFailed, entry.Name(), module, err)
			}
			files = append(files, PlannedMigration{Module: module, File: entry.Name(), Body: string(body)})
		}
	}
	slices.SortFunc(files, func(a, b PlannedMigration) int { return cmp.Compare(a.File, b.File) })
	return files, nil
}

const migrationFileExtension = ".sql"

// admit reports why an entry of a dialect's migration directory cannot be
// applied. The directory holds regular .sql files and nothing else; anything
// else is an error rather than something to pass over.
func admit(module string, dialect Dialect, entry fs.DirEntry) error {
	switch {
	case entry.IsDir():
		return fmt.Errorf("%w: module %q has a directory %q inside its %q migrations, and only %s files "+
			"are applied. Move the migrations up into %q or drop the directory",
			ErrMigrationFailed, module, entry.Name(), dialect, migrationFileExtension, dialect)
	case !entry.Type().IsRegular():
		return fmt.Errorf("%w: %q inside module %q's %q migrations is not a regular file, and only "+
			"regular %s files are applied",
			ErrMigrationFailed, entry.Name(), module, dialect, migrationFileExtension)
	case path.Ext(entry.Name()) != migrationFileExtension:
		return fmt.Errorf("%w: module %q has %q inside its %q migrations, and only %s files are applied. "+
			"Rename it if it is a migration; move it out of the %q directory if it is not",
			ErrMigrationFailed, module, entry.Name(), dialect, migrationFileExtension, dialect)
	}
	return nil
}
