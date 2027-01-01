package journal

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/config"
	jsonformat "github.com/vislake/speed/pkg/config/format/json"
	filesource "github.com/vislake/speed/pkg/config/source/file"
	"github.com/vislake/speed/pkg/core"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/db/sqlite"
	"github.com/vislake/speed/pkg/log"
	"github.com/vislake/speed/pkg/tenant"
	"github.com/vislake/speed/pkg/tenant/catalog"
)

func assembled(t *testing.T, extra []core.Module, action func(ctx context.Context, reg *core.Registry) error) {
	t.Helper()
	assembledAt(t, filepath.Join(t.TempDir(), "delivered.db"), extra, action)
}

func assembledAt(t *testing.T, dsn string, extra []core.Module,
	action func(ctx context.Context, reg *core.Registry) error,
) {
	t.Helper()
	assembledOn(t, sqlite.Module(), "sqlite", dsn, extra, action)
}

func assembledOn(t *testing.T, database core.Module, engine, dsn string, extra []core.Module,
	action func(ctx context.Context, reg *core.Registry) error,
) {
	t.Helper()
	run := assembly{
		database: database,
		engine:   engine,
		dsn:      dsn,
		extra:    extra,
		dir:      t.TempDir(),
		depth:    core.StageStart,
	}
	if err := run.drive(t, action); err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
}

type assembly struct {
	database core.Module
	engine   string
	dsn      string
	extra    []core.Module
	// sections are the further top-level sections of the configuration, each
	// under the first segment of its namespace: "http", or "audit" for the
	// namespace this module is mounted under.
	sections map[string]any
	// supplied, when set, is handed to the registry as this module's instance.
	supplied any
	dir      string
	depth    core.Stage
}

func (a assembly) logFile() string { return filepath.Join(a.dir, "log.json") }

func (a assembly) drive(t *testing.T, action func(ctx context.Context, reg *core.Registry) error) error {
	t.Helper()
	document := map[string]any{
		"db": map[string]any{a.engine: map[string]any{"dsn": a.dsn}},
		"log": map[string]any{"outputs": []any{
			map[string]any{"to": "file", "format": "json", "path": a.logFile()},
		}},
	}
	maps.Copy(document, a.sections)
	body, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("encoding the configuration: %v", err)
	}
	locator := filepath.Join(a.dir, "config.json")
	if writeErr := os.WriteFile(locator, body, 0o600); writeErr != nil {
		t.Fatalf("writing the primary config source: %v", writeErr)
	}
	modules := append([]core.Module{a.database, log.Module(), Module()}, a.extra...)

	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: "SPEEDAUDITTEST", DefaultLocator: "file://" + locator}},
	})
	for _, m := range modules {
		loading.Register(m)
	}
	reader, err := config.Load(t.Context(), loading, nil)
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}

	reg := core.New()
	names := make([]string, 0, len(modules))
	for _, m := range modules {
		reg.Register(m)
		names = append(names, m.Name)
	}
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	if a.supplied != nil {
		reg.Supply(a.supplied, ModuleName)
	}
	return reg.Drive(t.Context(), core.Drive{
		Depth:        a.depth,
		Participants: names,
		Action:       action,
	})
}

var errCaseFailed = errors.New("the case failed")

// openElsewhere builds a second connection through the delivered capability, to
// a database of its own with an orders table and nothing else: no migration is
// applied to it, so it has no audit table.
func openElsewhere(ctx context.Context, t *testing.T, database db.Database) (*gorm.DB, error) {
	t.Helper()
	opened, err := database.Open(ctx, filepath.Join(t.TempDir(), "elsewhere.db"))
	if err != nil {
		t.Errorf("building a second connection: %v", err)
		return nil, errCaseFailed
	}
	if err := opened.Exec(createOrders).Error; err != nil {
		t.Errorf("creating the orders table on the second database: %v", err)
		return nil, errors.Join(errCaseFailed, db.Close(opened))
	}
	return opened, nil
}

func statementRows(t *testing.T, handle *gorm.DB) []row {
	t.Helper()
	var rows []row
	if err := handle.Where("source = ?", string(audit.SourceStatement)).Order("id").Find(&rows).Error; err != nil {
		t.Errorf("reading the audit table: %v", err)
	}
	return rows
}

// A model write on an Open connection is recorded in the delivered database's
// audit table even though its own database has none.
func TestAWriteOnAnOpenedConnectionIsRecordedInTheDeliveredTable(t *testing.T) {
	assembled(t, nil, func(ctx context.Context, reg *core.Registry) error {
		database, err := core.Resolve[db.Database](reg)
		if err != nil {
			t.Errorf("resolving the database capability: %v", err)
			return errCaseFailed
		}
		opened, err := openElsewhere(ctx, t, database)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close(opened) }()

		if err := opened.WithContext(ctx).Create(&order{ID: "o1", Note: "elsewhere"}).Error; err != nil {
			t.Errorf("a model write on a connection built with Open gave %v, want it written and "+
				"recorded in the delivered table", err)
			return errCaseFailed
		}
		rows := statementRows(t, database.DB())
		if len(rows) != 1 || rows[0].Action != "db.create" || rows[0].Object != "orders" {
			t.Errorf("the delivered table holds the statement rows %+v, want the one write on the "+
				"second connection", rows)
		}
		return nil
	})
}

// A statement on the delivered connection keeps riding the caller's
// transaction in the assembly: rolled back, it leaves no row.
func TestAWriteOnTheDeliveredConnectionRidesTheCallersTransaction(t *testing.T) {
	assembled(t, nil, func(ctx context.Context, reg *core.Registry) error {
		database, err := core.Resolve[db.Database](reg)
		if err != nil {
			t.Errorf("resolving the database capability: %v", err)
			return errCaseFailed
		}
		handle := database.DB()
		if err := handle.Exec(createOrders).Error; err != nil {
			t.Errorf("creating the orders table: %v", err)
			return errCaseFailed
		}
		changed := errors.New("the caller changed its mind")
		if err := handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&order{ID: "o1", Note: "rolled back"}).Error; err != nil {
				return err
			}
			return changed
		}); !errors.Is(err, changed) {
			t.Errorf("the rolled-back transaction gave %v, want the caller's own error", err)
			return errCaseFailed
		}
		if got := statementRows(t, handle); len(got) != 0 {
			t.Errorf("a rolled-back write on the delivered connection left %d statement row(s)", len(got))
		}
		return nil
	})
}

// A second database that has an audit table of its own still does not
// receive the row.
func TestAnOpenedConnectionsOwnAuditTableIsLeftAlone(t *testing.T) {
	assembled(t, nil, func(ctx context.Context, reg *core.Registry) error {
		database, err := core.Resolve[db.Database](reg)
		if err != nil {
			t.Errorf("resolving the database capability: %v", err)
			return errCaseFailed
		}
		opened, err := openElsewhere(ctx, t, database)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close(opened) }()
		applyMigrations(t, opened, auditDialect)

		if err := opened.WithContext(ctx).Create(&order{ID: "o1", Note: "elsewhere"}).Error; err != nil {
			t.Errorf("a model write on a connection built with Open gave %v", err)
			return errCaseFailed
		}
		if got := statementRows(t, opened); len(got) != 0 {
			t.Errorf("the second database's own audit table took %d row(s), want none: the row "+
				"belongs to the delivered one", len(got))
		}
		if got := statementRows(t, database.DB()); len(got) != 1 {
			t.Errorf("the delivered table holds %d statement row(s), want the one write", len(got))
		}
		return nil
	})
}

// The row is written before the second connection's statement commits, in
// a unit of work of its own.
func TestAnOpenedConnectionsTransactionIsRecordedBeforeItCommits(t *testing.T) {
	assembled(t, nil, func(ctx context.Context, reg *core.Registry) error {
		database, err := core.Resolve[db.Database](reg)
		if err != nil {
			t.Errorf("resolving the database capability: %v", err)
			return errCaseFailed
		}
		opened, err := openElsewhere(ctx, t, database)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close(opened) }()

		if err := opened.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return tx.Create(&order{ID: "o1", Note: "committed"}).Error
		}); err != nil {
			t.Errorf("committing a write on the second connection: %v", err)
			return errCaseFailed
		}
		changed := errors.New("the caller changed its mind")
		if err := opened.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&order{ID: "o2", Note: "rolled back"}).Error; err != nil {
				return err
			}
			return changed
		}); !errors.Is(err, changed) {
			t.Errorf("the rolled-back transaction gave %v, want the caller's own error", err)
			return errCaseFailed
		}

		if got := statementRows(t, database.DB()); len(got) != 2 {
			t.Errorf("the delivered table holds %d statement row(s), want one per write, the "+
				"rolled-back one included", len(got))
		}
		var committed int64
		if err := opened.Model(&order{}).Count(&committed).Error; err != nil || committed != 1 {
			t.Errorf("the second database holds %d order(s) (%v), want the committed one", committed, err)
		}
		return nil
	})
}

// A delivered audit table that cannot take the row fails the statement on
// the second connection, and its write does not commit.
func TestAnOpenedConnectionsWriteFailsWithItsRecord(t *testing.T) {
	assembled(t, nil, func(ctx context.Context, reg *core.Registry) error {
		database, err := core.Resolve[db.Database](reg)
		if err != nil {
			t.Errorf("resolving the database capability: %v", err)
			return errCaseFailed
		}
		opened, err := openElsewhere(ctx, t, database)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close(opened) }()
		// Raw SQL, which the plugin does not capture.
		if err := database.DB().Exec("DROP TABLE " + tableName).Error; err != nil {
			t.Errorf("dropping the delivered audit table: %v", err)
			return errCaseFailed
		}

		quietly := opened.Session(&gorm.Session{Logger: logger.Discard}).WithContext(ctx)
		if err := quietly.Create(&order{ID: "o1", Note: "no trail"}).Error; !errors.Is(err, audit.ErrWriteFailed) {
			t.Errorf("the write gave %v, want ErrWriteFailed", err)
		}
		var committed int64
		if err := opened.Model(&order{}).Count(&committed).Error; err != nil || committed != 0 {
			t.Errorf("the caller was told the write failed, but %d order(s) committed (%v)", committed, err)
		}
		return nil
	})
}

// A connection built with Open onto the delivered database itself is
// recorded the way the delivered connection is.
func TestAConnectionOpenedOntoTheDeliveredDatabaseRecordsOnItsOwnSession(t *testing.T) {
	for _, spelling := range []struct {
		name string
		of   func(t *testing.T, file string) string
	}{
		{name: "the delivered locator", of: func(_ *testing.T, file string) string { return file }},
		{name: "a symbolic link to the file", of: func(t *testing.T, file string) string {
			link := filepath.Join(t.TempDir(), "symbolic.db")
			if err := os.Symlink(file, link); err != nil {
				t.Fatalf("linking to the delivered file: %v", err)
			}
			return link
		}},
		{name: "a hard link to the file", of: func(t *testing.T, file string) string {
			link := filepath.Join(t.TempDir(), "hard.db")
			if err := os.Link(file, link); err != nil {
				t.Fatalf("linking to the delivered file: %v", err)
			}
			return link
		}},
	} {
		t.Run(spelling.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "delivered.db")
			assembledAt(t, withBusyTimeout(file), nil, func(ctx context.Context, reg *core.Registry) error {
				database, err := core.Resolve[db.Database](reg)
				if err != nil {
					t.Errorf("resolving the database capability: %v", err)
					return errCaseFailed
				}
				handle := database.DB()
				if createErr := handle.Exec(createOrders).Error; createErr != nil {
					t.Errorf("creating the orders table: %v", createErr)
					return errCaseFailed
				}
				again, err := database.Open(ctx, spelling.of(t, file))
				if err != nil {
					t.Errorf("opening the delivered database a second time: %v", err)
					return errCaseFailed
				}
				defer func() { _ = db.Close(again) }()

				limit := selfWaitTimer()
				returned, err := within(limit, func() error {
					return quietly(again).WithContext(ctx).Create(&order{ID: "o1", Note: "committed"}).Error
				})
				if !returned {
					t.Errorf("a write on a connection opened onto the delivered database was still waiting "+
						"after %v", limit)
					return errCaseFailed
				}
				if err != nil {
					t.Errorf("a write on a connection opened onto the delivered database gave %v, want it "+
						"written and recorded", err)
					return errCaseFailed
				}
				changed := errors.New("the caller changed its mind")
				if err := again.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					if err := tx.Create(&order{ID: "o2", Note: "rolled back"}).Error; err != nil {
						return err
					}
					return changed
				}); !errors.Is(err, changed) {
					t.Errorf("the rolled-back transaction gave %v, want the caller's own error", err)
					return errCaseFailed
				}

				if rows := statementRows(t, handle); len(rows) != 1 || rows[0].Object != "orders" {
					t.Errorf("the delivered table holds the statement rows %+v, want the committed write's "+
						"alone: the rolled-back one goes with its statement's transaction", rows)
				}
				var committed int64
				if err := handle.Model(&order{}).Count(&committed).Error; err != nil || committed != 1 {
					t.Errorf("the delivered database holds %d order(s) (%v), want the committed one", committed, err)
				}
				requireBusyTimeoutsAsOpened(ctx, t, handle)
				return nil
			})
		})
	}
}

// trailEntry is a host's read-only model over the audit table for one tenant's
// trail: it embeds the tenant convention, so the tenant filter scopes every read
// through it, and it reads the columns the table's contract promises.
type trailEntry struct {
	tenant.Model
	ID     uint64 `gorm:"column:id"`
	Source string `gorm:"column:source"`
	Action string `gorm:"column:action"`
}

func (trailEntry) TableName() string { return tableName }

type anyTenantsEntry struct {
	ID       uint64  `gorm:"column:id"`
	TenantID *string `gorm:"column:tenant_id"`
	Action   string  `gorm:"column:action"`
}

func (anyTenantsEntry) TableName() string { return tableName }

// A host reads one tenant's trail through the tenant filter, with a
// read-only model that embeds the convention.
func TestATenantsTrailIsReadThroughTheTenantFilter(t *testing.T) {
	assembled(t, []core.Module{catalog.Module()}, func(ctx context.Context, reg *core.Registry) error {
		roster, err := core.Resolve[tenant.Catalog](reg)
		if err != nil {
			t.Errorf("resolving the tenant roster: %v", err)
			return errCaseFailed
		}
		recorder, err := core.Resolve[audit.Audit](reg)
		if err != nil {
			t.Errorf("resolving the audit capability: %v", err)
			return errCaseFailed
		}
		for _, registered := range []tenant.Tenant{
			{ID: "t_acme", Name: "acme", Status: tenant.StatusActive},
			{ID: "t_globex", Name: "globex", Status: tenant.StatusActive},
		} {
			if putErr := roster.Put(ctx, registered); putErr != nil {
				t.Errorf("registering %s: %v", registered.ID, putErr)
				return errCaseFailed
			}
		}
		for _, entry := range []struct {
			tenant tenant.ID
			action string
		}{{"t_acme", "acme-export"}, {"t_globex", "globex-export"}, {"", "system-sweep"}} {
			at := ctx
			if entry.tenant != "" {
				if at, err = roster.Enter(ctx, entry.tenant); err != nil {
					t.Errorf("entering %s: %v", entry.tenant, err)
					return errCaseFailed
				}
			}
			if recordErr := recorder.Record(at, audit.Entry{Action: entry.action}); recordErr != nil {
				t.Errorf("recording %s: %v", entry.action, recordErr)
				return errCaseFailed
			}
		}
		if statusErr := roster.SetStatus(ctx, "t_globex", tenant.StatusDisabled); statusErr != nil {
			t.Errorf("disabling t_globex: %v", statusErr)
			return errCaseFailed
		}
		database, err := core.Resolve[db.Database](reg)
		if err != nil {
			t.Errorf("resolving the database capability: %v", err)
			return errCaseFailed
		}
		handle := database.DB()

		trailOf := func(at context.Context) []string {
			var entries []trailEntry
			if readErr := handle.WithContext(at).Where("source = ?", string(audit.SourceSeam)).
				Order("id").Find(&entries).Error; readErr != nil {
				t.Errorf("reading a tenant's trail: %v", readErr)
			}
			actions := make([]string, 0, len(entries))
			for _, e := range entries {
				actions = append(actions, string(e.TenantID)+":"+e.Action)
			}
			return actions
		}
		acme, err := roster.Enter(ctx, "t_acme")
		if err != nil {
			t.Errorf("entering t_acme: %v", err)
			return errCaseFailed
		}
		if got := trailOf(acme); len(got) != 1 || got[0] != "t_acme:acme-export" {
			t.Errorf("t_acme's trail reads %v, want its own entry alone", got)
		}
		globex, err := roster.EnterRegistered(ctx, "t_globex")
		if err != nil {
			t.Errorf("entering the disabled t_globex for its trail: %v", err)
			return errCaseFailed
		}
		if got := trailOf(globex); len(got) != 1 || got[0] != "t_globex:globex-export" {
			t.Errorf("the disabled t_globex's trail reads %v, want its own entry alone", got)
		}

		crossing := tenant.CrossTenant(ctx)
		var every []anyTenantsEntry
		if err := handle.WithContext(crossing).Where("source = ?", string(audit.SourceSeam)).
			Order("id").Find(&every).Error; err != nil {
			t.Errorf("reading the trail across tenants: %v", err)
			return errCaseFailed
		}
		if len(every) != 3 || every[2].Action != "system-sweep" || every[2].TenantID != nil {
			read := make([]string, 0, len(every))
			for _, e := range every {
				read = append(read, text(e.TenantID)+":"+e.Action)
			}
			t.Errorf("the trail across tenants reads %v, want three entries, the last with a NULL tenant", read)
		}
		var embedded []trailEntry
		if err := handle.WithContext(crossing).Where("source = ?", string(audit.SourceSeam)).
			Order("id").Find(&embedded).Error; err != nil {
			t.Errorf("reading the trail across tenants through the embedding type gave %v, want the rows", err)
			return errCaseFailed
		}
		if len(embedded) != 3 || embedded[2].TenantID != "" {
			t.Errorf("the trail across tenants through the embedding type reads %+v, want the entry with no "+
				"tenant read with an empty identifier", embedded)
		}
		return nil
	})
}

// A cross-tenant statement issued from a single-tenant context gets no tenant
// in its row, and neither does a seam entry from it.
func TestAWriteAcrossTenantsFromATenantsContextHasNoTenant(t *testing.T) {
	assembled(t, []core.Module{catalog.Module()}, func(ctx context.Context, reg *core.Registry) error {
		roster, err := core.Resolve[tenant.Catalog](reg)
		if err != nil {
			t.Errorf("resolving the tenant roster: %v", err)
			return errCaseFailed
		}
		registered := tenant.Tenant{ID: "t_acme", Name: "acme", Status: tenant.StatusActive}
		if putErr := roster.Put(ctx, registered); putErr != nil {
			t.Errorf("registering the tenant: %v", putErr)
			return errCaseFailed
		}
		entered, err := roster.Enter(ctx, "t_acme")
		if err != nil {
			t.Errorf("entering the tenant: %v", err)
			return errCaseFailed
		}
		database, err := core.Resolve[db.Database](reg)
		if err != nil {
			t.Errorf("resolving the database capability: %v", err)
			return errCaseFailed
		}
		recorder, err := core.Resolve[audit.Audit](reg)
		if err != nil {
			t.Errorf("resolving the audit capability: %v", err)
			return errCaseFailed
		}
		handle := database.DB()
		if err := handle.Exec(createOrders).Error; err != nil {
			t.Errorf("creating the orders table: %v", err)
			return errCaseFailed
		}

		if err := handle.WithContext(entered).Create(&order{ID: "o1", Note: "own"}).Error; err != nil {
			t.Errorf("writing under the tenant's context: %v", err)
			return errCaseFailed
		}
		crossing := tenant.CrossTenant(entered)
		if err := handle.WithContext(crossing).Create(&order{ID: "o2", Note: "across"}).Error; err != nil {
			t.Errorf("writing across tenants: %v", err)
			return errCaseFailed
		}
		if err := recorder.Record(crossing, audit.Entry{Action: "export", Purpose: "support"}); err != nil {
			t.Errorf("recording across tenants: %v", err)
			return errCaseFailed
		}

		var rows []row
		if err := handle.Where("object = ? OR source = ?", "orders", string(audit.SourceSeam)).
			Order("id").Find(&rows).Error; err != nil {
			t.Errorf("reading the audit table: %v", err)
			return errCaseFailed
		}
		if len(rows) != 3 {
			t.Errorf("want the two writes and the seam entry recorded, got %+v", rows)
			return errCaseFailed
		}
		if own := rows[0]; own.TenantID == nil || *own.TenantID != "t_acme" {
			t.Errorf("the write under the tenant's context has tenant %v, want t_acme", own.TenantID)
		}
		for _, crossed := range rows[1:] {
			if crossed.TenantID != nil {
				t.Errorf("the %s row made across tenants has tenant %q, want none", crossed.Source, *crossed.TenantID)
			}
		}
		return nil
	})
}

func statementsSet(value any) map[string]any {
	return map[string]any{"audit": map[string]any{"journal": map[string]any{statementsItem: value}}}
}

func statementsAssembly(t *testing.T, sections map[string]any) assembly {
	t.Helper()
	return assembly{
		database: sqlite.Module(),
		engine:   "sqlite",
		dsn:      filepath.Join(t.TempDir(), "delivered.db"),
		sections: sections,
		dir:      t.TempDir(),
		depth:    core.StageStart,
	}
}

func assembledWith(t *testing.T, sections map[string]any,
	action func(ctx context.Context, reg *core.Registry) error,
) assembly {
	t.Helper()
	run := statementsAssembly(t, sections)
	if err := run.drive(t, action); err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
	return run
}

func deliveredWithOrders(t *testing.T, reg *core.Registry) (db.Database, error) {
	t.Helper()
	database, err := core.Resolve[db.Database](reg)
	if err != nil {
		t.Errorf("resolving the database capability: %v", err)
		return nil, errCaseFailed
	}
	if err := database.DB().Exec(createOrders).Error; err != nil {
		t.Errorf("creating the orders table: %v", err)
		return nil, errCaseFailed
	}
	return database, nil
}

func captureInstalled(handle *gorm.DB) bool {
	_, installed := handle.Plugins[newCapture().Name()]
	return installed
}

// foreignJournal stands for an audit instance a host built itself.
type foreignJournal struct{ suppliedAudit }

func (foreignJournal) Query(context.Context, Query) ([]Row, string, error) { return nil, "", nil }

// With statements false, a model write on the delivered handle succeeds and is
// not recorded, because the handle carries no capture plugin.
func TestStatementsOffLeavesTheDeliveredHandleUncaptured(t *testing.T) {
	assembledWith(t, statementsSet(false), func(ctx context.Context, reg *core.Registry) error {
		database, err := deliveredWithOrders(t, reg)
		if err != nil {
			return err
		}
		if err := database.DB().WithContext(ctx).Create(&order{ID: "o1", Note: "uncaptured"}).Error; err != nil {
			t.Errorf("a model write with statement capture off gave %v, want it written", err)
			return errCaseFailed
		}
		if rows := statementRows(t, database.DB()); len(rows) != 0 {
			t.Errorf("the audit table holds the statement rows %+v with statement capture off", rows)
		}
		if captureInstalled(database.DB()) {
			t.Error("the delivered handle carries the capture plugin with statement capture off")
		}
		return nil
	})
}

// With statements false, a model write on a connection built with Open leaves
// no row in the delivered table.
func TestStatementsOffLeavesAnOpenedConnectionUncaptured(t *testing.T) {
	assembledWith(t, statementsSet(false), func(ctx context.Context, reg *core.Registry) error {
		database, err := core.Resolve[db.Database](reg)
		if err != nil {
			t.Errorf("resolving the database capability: %v", err)
			return errCaseFailed
		}
		opened, err := openElsewhere(ctx, t, database)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close(opened) }()

		if err := opened.WithContext(ctx).Create(&order{ID: "o1", Note: "elsewhere"}).Error; err != nil {
			t.Errorf("a model write on a connection built with Open gave %v, want it written", err)
			return errCaseFailed
		}
		if rows := statementRows(t, database.DB()); len(rows) != 0 {
			t.Errorf("the delivered table holds the statement rows %+v with statement capture off", rows)
		}
		if captureInstalled(opened) {
			t.Error("the connection built with Open carries the capture plugin with statement capture off")
		}
		return nil
	})
}

// With statements false, a model write no longer depends on the audit table.
func TestStatementsOffKeepsModelWritesOffTheAuditTable(t *testing.T) {
	assembledWith(t, statementsSet(false), func(ctx context.Context, reg *core.Registry) error {
		database, err := deliveredWithOrders(t, reg)
		if err != nil {
			return err
		}
		if err := database.DB().Exec("DROP TABLE " + tableName).Error; err != nil {
			t.Errorf("dropping the audit table: %v", err)
			return errCaseFailed
		}
		if err := database.DB().WithContext(ctx).Create(&order{ID: "o1", Note: "no audit table"}).Error; err != nil {
			t.Errorf("a model write with statement capture off and no audit table gave %v, want it written", err)
		}
		return nil
	})
}

// With statements false, the record seam still writes its row, read back
// through the read face.
func TestStatementsOffLeavesTheRecordSeamWriting(t *testing.T) {
	assembledWith(t, statementsSet(false), func(ctx context.Context, reg *core.Registry) error {
		recorder, err := core.Resolve[audit.Audit](reg)
		if err != nil {
			t.Errorf("resolving the audit capability: %v", err)
			return errCaseFailed
		}
		reader, err := core.Resolve[Reader](reg)
		if err != nil {
			t.Errorf("resolving the read face: %v", err)
			return errCaseFailed
		}
		entry := audit.Entry{Action: "test.recorded", Object: "o1", Outcome: audit.OutcomeSuccess}
		if recordErr := recorder.Record(ctx, entry); recordErr != nil {
			t.Errorf("recording through the seam with statement capture off gave %v", recordErr)
			return errCaseFailed
		}
		rows, _, err := reader.Query(ctx, Query{})
		if err != nil {
			t.Errorf("reading the audit rows: %v", err)
			return errCaseFailed
		}
		if len(rows) != 1 || rows[0].Source != string(audit.SourceSeam) || rows[0].Action != entry.Action {
			t.Errorf("the read face gave %+v, want the one row the seam wrote", rows)
		}
		return nil
	})
}

// Statement capture stays installed and recording when statements is left
// unset or written true.
func TestStatementsUnsetOrTrueKeepsStatementCapture(t *testing.T) {
	for name, sections := range map[string]map[string]any{
		"unset": nil,
		"true":  statementsSet(true),
	} {
		t.Run(name, func(t *testing.T) {
			assembledWith(t, sections, func(ctx context.Context, reg *core.Registry) error {
				database, err := deliveredWithOrders(t, reg)
				if err != nil {
					return err
				}
				if err := database.DB().WithContext(ctx).Create(&order{ID: "o1", Note: "captured"}).Error; err != nil {
					t.Errorf("a model write gave %v, want it written and recorded", err)
					return errCaseFailed
				}
				if rows := statementRows(t, database.DB()); len(rows) != 1 || rows[0].Object != "orders" {
					t.Errorf("the audit table holds the statement rows %+v, want the one write", rows)
				}
				if !captureInstalled(database.DB()) {
					t.Error("the delivered handle carries no capture plugin")
				}
				return nil
			})
		})
	}
}

// With statements false, an instance supplied for this module leaves the
// capture off too: the database module asks the condition, and this module's
// New does not run.
func TestStatementsOffHoldsForAnInstanceSuppliedForTheModule(t *testing.T) {
	run := statementsAssembly(t, statementsSet(false))
	run.supplied = foreignJournal{}
	if err := run.drive(t, func(_ context.Context, reg *core.Registry) error {
		database, err := core.Resolve[db.Database](reg)
		if err != nil {
			t.Errorf("resolving the database capability: %v", err)
			return errCaseFailed
		}
		if captureInstalled(database.DB()) {
			t.Error("the delivered handle carries the capture plugin with statement capture off and an " +
				"instance supplied for this module")
		}
		return nil
	}); err != nil {
		t.Fatalf("driving the assembly: %v", err)
	}
}

// The capture in force line carries the statements value this module read.
func TestTheCaptureInForceLineReportsStatements(t *testing.T) {
	run := assembledWith(t, statementsSet(false), nil)
	contents, err := os.ReadFile(run.logFile())
	if err != nil {
		t.Fatalf("reading the log file: %v", err)
	}
	for line := range strings.SplitSeq(string(contents), "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil || record["msg"] != diagnosticPrefix+ModuleName+": capture in force" {
			continue
		}
		if value, present := record[statementsItem]; !present || value != false {
			t.Errorf("the capture in force line is %v, want %s false on it", record, statementsItem)
		}
		return
	}
	t.Errorf("the log holds no capture in force line:\n%s", contents)
}

// A statements value that is not a boolean fails the startup, naming the item.
func TestAStatementsValueThatIsNotABooleanFailsTheStartup(t *testing.T) {
	err := statementsAssembly(t, statementsSet("maybe")).drive(t, nil)
	if err == nil {
		t.Fatal("a statements value of \"maybe\" started")
	}
	if want := ConfigNamespace + "." + statementsItem; !strings.Contains(err.Error(), want) {
		t.Errorf("the failure does not name %s: %v", want, err)
	}
}

func statementsCondition(t *testing.T) func(*core.Registry) (bool, error) {
	t.Helper()
	for _, resource := range Module().Resources {
		if declared, ok := resource.(db.Plugin); ok {
			if declared.InForce == nil {
				t.Fatal("the capture plugin is declared without a condition, so statements cannot turn it off")
			}
			return declared.InForce
		}
	}
	t.Fatal("the module declares no plugin")
	return nil
}

// The condition the capture plugin is declared with answers true when the
// run's reader declares no audit.journal namespace at all.
func TestTheStatementsConditionAnswersTrueWithoutTheNamespace(t *testing.T) {
	condition := statementsCondition(t)
	locator := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(locator, []byte("{}"), 0o600); err != nil {
		t.Fatalf("writing the primary config source: %v", err)
	}
	loading := core.New()
	loading.Register(jsonformat.Module())
	loading.Register(filesource.Module())
	loading.Register(core.Module{
		Name:      "host",
		Resources: []any{config.HostIdentity{Prefix: "SPEEDAUDITTEST", DefaultLocator: "file://" + locator}},
	})
	reader, err := config.Load(t.Context(), loading, nil)
	if err != nil {
		t.Fatalf("loading the configuration: %v", err)
	}

	reg := core.New()
	reg.Register(config.Module())
	reg.Supply(reader, config.ModuleName)
	if err := reg.Drive(t.Context(), core.Drive{
		Depth:        core.StageStart,
		Participants: []string{config.ModuleName},
		Action: func(_ context.Context, reg *core.Registry) error {
			inForce, err := condition(reg)
			if err != nil {
				t.Errorf("the condition over a reader without the namespace gave %v, want true", err)
				return nil
			}
			if !inForce {
				t.Error("the condition over a reader without the namespace answered false, want the default true")
			}
			return nil
		},
	}); err != nil {
		t.Fatalf("driving the registry: %v", err)
	}
}
