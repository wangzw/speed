package journal

import (
	"context"
	"io/fs"
	nethttp "net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
	"github.com/vislake/speed/pkg/authn/authntest"
	"github.com/vislake/speed/pkg/event"
	speedhttp "github.com/vislake/speed/pkg/http"
)

func queryThroughReader(ctx context.Context, handle *gorm.DB) ([]Row, error) {
	var reader Reader = newTestJournal(handle, settings{})
	rows, _, err := reader.Query(ctx, Query{})
	return rows, err
}

func requireRowsThroughReader(ctx context.Context, t *testing.T, handle *gorm.DB) []Row {
	t.Helper()
	rows, err := queryThroughReader(ctx, handle)
	if err != nil {
		t.Fatalf("reading the audit rows through Reader.Query: %v", err)
	}
	return rows
}

// TestSeamRecordsTheActorKindOfTheContextIdentity checks that a seam row takes
// its actor_kind from the identity in the context, and the empty kind when
// there is none.
func TestSeamRecordsTheActorKindOfTheContextIdentity(t *testing.T) {
	for _, c := range []struct {
		name string
		opts []authntest.Option
		want string
	}{
		{"a client-secret identity", []authntest.Option{authntest.WithMethods(authn.MethodClientSecret)}, "service"},
		{"a workload identity", []authntest.Option{authntest.WithMethods(authn.MethodWorkload)}, "service"},
		{"a password identity", []authntest.Option{authntest.WithMethods(authn.MethodPassword)}, "user"},
		{"an impersonating identity", impersonatedOptions, "user"},
		{"no identity", nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			handle := open(t)
			ctx := context.Background()
			if c.opts != nil {
				ctx = authntest.Context(t, ctx, c.opts...)
			}
			j := newTestJournal(handle, settings{})
			if err := j.Record(ctx, audit.Entry{Action: "order.export", Object: "orders", Outcome: "ok"}); err != nil {
				t.Fatalf("recording through the seam: %v", err)
			}
			rows := requireRowsThroughReader(t.Context(), t, handle)
			if len(rows) != 1 {
				t.Fatalf("want one row, got %d", len(rows))
			}
			if rows[0].ActorKind != c.want {
				t.Errorf("actor_kind = %q, want %q", rows[0].ActorKind, c.want)
			}
		})
	}
}

// TestStatementCaptureRecordsTheActorKindOfTheContextIdentity checks that a
// model write under a service identity leaves a statement row with kind
// service.
func TestStatementCaptureRecordsTheActorKindOfTheContextIdentity(t *testing.T) {
	handle := open(t)
	ctx := authntest.Context(t, context.Background(), authntest.WithMethods(authn.MethodClientSecret))
	if err := handle.WithContext(ctx).Create(&order{ID: "o1", Note: "first"}).Error; err != nil {
		t.Fatalf("writing the order: %v", err)
	}
	rows := requireRowsThroughReader(t.Context(), t, handle)
	if len(rows) != 1 {
		t.Fatalf("want one row, got %d", len(rows))
	}
	if rows[0].Source != string(audit.SourceStatement) {
		t.Errorf("source = %q, want %q", rows[0].Source, audit.SourceStatement)
	}
	if rows[0].ActorKind != "service" {
		t.Errorf("actor_kind = %q, want %q", rows[0].ActorKind, "service")
	}
}

// TestRequestCaptureRecordsTheActorKindOfTheContextIdentity checks that a
// request passing a service identity in front of the audit layer records kind
// service, and a request with no identity records the empty kind.
func TestRequestCaptureRecordsTheActorKindOfTheContextIdentity(t *testing.T) {
	for _, c := range []struct {
		name string
		opts []authntest.Option
		want string
	}{
		{"a service method set", []authntest.Option{authntest.WithMethods(authn.MethodClientSecret)}, "service"},
		{"no identity", nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			servedRequests(t, []string{"GET /ok"}, func(endpoint speedhttp.Endpoint) {
				if c.opts != nil {
					endpoint.Use(gateStandIn(t, c.opts...))
				}
				endpoint.Route("GET", "/ok", func(c *gin.Context) {
					c.Status(nethttp.StatusNoContent)
				})
			}, func(ctx context.Context, s *served) error {
				s.expect(ctx, "GET", "/ok", nethttp.StatusNoContent)
				if rows := s.awaitRows(1); len(rows) != 1 {
					t.Errorf("the rows are %v, want the one request", describe(rows))
					return errCaseFailed
				}
				rows, err := queryThroughReader(t.Context(), s.handle)
				if err != nil {
					t.Errorf("reading the audit rows through Reader.Query: %v", err)
					return errCaseFailed
				}
				if len(rows) != 1 {
					t.Errorf("Reader.Query returned %d rows, want 1", len(rows))
					return errCaseFailed
				}
				if rows[0].ActorKind != c.want {
					t.Errorf("actor_kind = %q, want %q", rows[0].ActorKind, c.want)
					return errCaseFailed
				}
				return nil
			})
		})
	}
}

// TestEventCaptureRecordsAnEmptyActorKindWithoutAnIdentity checks that an
// event delivered with no identity records the empty kind.
func TestEventCaptureRecordsAnEmptyActorKindWithoutAnIdentity(t *testing.T) {
	handle := open(t)
	bus := newRecordingBus()
	j := newTestJournal(handle, settings{events: []string{"order.updated"}})
	j.subscribe(bus)
	evt := event.Event{ID: event.NewID(), Type: "order.updated", Payload: map[string]any{"object": "order/o1"}}
	if err := bus.Publish(context.Background(), evt); err != nil {
		t.Fatalf("publishing the event: %v", err)
	}
	rows := requireRowsThroughReader(t.Context(), t, handle)
	if len(rows) != 1 {
		t.Fatalf("want one row, got %d", len(rows))
	}
	if rows[0].Source != string(audit.SourceEvent) {
		t.Errorf("source = %q, want %q", rows[0].Source, audit.SourceEvent)
	}
	if rows[0].ActorKind != "" {
		t.Errorf("actor_kind = %q, want the empty kind", rows[0].ActorKind)
	}
}

// requireTheActorKindUpgrade checks that a table built by 0001 and 0002 keeps
// its row on 0003 with an empty kind, and that a row written after 0003
// carries its kind.
func requireTheActorKindUpgrade(t *testing.T, handle *gorm.DB, dialect string) {
	t.Helper()
	entries, err := fs.ReadDir(migrationsFS, dialect)
	if err != nil || len(entries) < 3 {
		t.Fatalf("listing the %s migrations gave %v (%v), want 0001, 0002 and 0003", dialect, entries, err)
	}
	for _, entry := range entries[:2] {
		applyMigration(t, handle, dialect+"/"+entry.Name())
	}
	if err := handle.Exec("INSERT INTO "+tableName+
		" (occurred_at, actor, tenant_id, source, action, object, outcome, purpose, detail)"+
		" VALUES (?, '', NULL, 'seam', 'before', '', '', '', '{}')", time.Now().UTC()).Error; err != nil {
		t.Fatalf("writing a row into the table before 0003: %v", err)
	}
	for _, entry := range entries[2:] {
		applyMigration(t, handle, dialect+"/"+entry.Name())
	}
	var nullKinds int64
	if err := handle.Raw("SELECT COUNT(*) FROM " + tableName + " WHERE actor_kind IS NULL").Row().Scan(&nullKinds); err != nil {
		t.Fatalf("counting rows whose actor_kind is NULL after the upgrade: %v", err)
	}
	if nullKinds != 0 {
		t.Errorf("%d row(s) have a NULL actor_kind after the upgrade, want none", nullKinds)
	}

	j := newTestJournal(handle, settings{})
	ctx := authntest.Context(t, context.Background(), authntest.WithMethods(authn.MethodClientSecret))
	if err := j.Record(ctx, audit.Entry{Action: "after", Object: "orders", Outcome: "ok"}); err != nil {
		t.Fatalf("recording after the upgrade: %v", err)
	}
	rows := requireRowsThroughReader(t.Context(), t, handle)
	if len(rows) != 2 {
		t.Fatalf("want the old row and the new one, got %+v", rows)
	}
	byAction := make(map[string]Row, len(rows))
	for _, r := range rows {
		byAction[r.Action] = r
	}
	if before := byAction["before"]; before.ActorKind != "" {
		t.Errorf("a row written before 0003 read actor_kind %q, want the empty kind", before.ActorKind)
	}
	if after := byAction["after"]; after.ActorKind != "service" {
		t.Errorf("a row written after 0003 read actor_kind %q, want service", after.ActorKind)
	}
}

// TestTheActorKindColumnMigrationKeepsAnExistingTable checks that the SQLite
// migration adding the actor kind column keeps the rows of an existing table.
func TestTheActorKindColumnMigrationKeepsAnExistingTable(t *testing.T) {
	handle := sharedMemory(t)
	if err := handle.Exec(createOrders).Error; err != nil {
		t.Fatalf("creating the orders table: %v", err)
	}
	requireTheActorKindUpgrade(t, handle, auditDialect)
}
