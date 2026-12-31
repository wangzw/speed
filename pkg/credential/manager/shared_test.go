package manager

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/db"
	"github.com/vislake/speed/pkg/event"
)

func TestTenantOf(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		database := openCredentialDatabase(t, e)
		got, err := tenantOf(database.enter(t, "acme"))
		if err != nil || got != "acme" {
			t.Fatalf("tenantOf with a tenant = %q, %v; want acme and no error", got, err)
		}

		for name, ctx := range map[string]context.Context{
			"a bare context":     context.Background(),
			"a cross-tenant one": database.seeded(t),
		} {
			_, err = tenantOf(ctx)
			if !errors.Is(err, credential.ErrNotFound) {
				t.Errorf("tenantOf with %s = %v, want an error wrapping ErrNotFound", name, err)
			}
		}
	})
}

func TestValidAgentName(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"empty", "", false},
		{"one letter", "a", true},
		{"one digit", "7", true},
		{"lower case with dash and underscore", "work-agent_2", true},
		{"64 characters", strings.Repeat("a", 64), true},
		{"65 characters", strings.Repeat("a", 65), false},
		{"starts with a dash", "-agent", false},
		{"starts with an underscore", "_agent", false},
		{"dash alone", "-", false},
		{"upper case", "Agent", false},
		{"upper case later", "agEnt", false},
		{"dot", "a.b", false},
		{"space", "a b", false},
		{"slash", "a/b", false},
		{"non-ASCII letter", "agént", false},
	}
	for _, c := range cases {
		if got := validAgentName(c.in); got != c.want {
			t.Errorf("%s: validAgentName(%q) = %v, want %v", c.name, c.in, got, c.want)
		}
	}
}

// collectorChanges is a changes whose afterCommit registers on the collector of
// manager.transact, which is what the real implementation does.
type collectorChanges struct{}

func (collectorChanges) bump(*gorm.DB, string, []credential.Holder) error { return nil }

func (collectorChanges) stage(*gorm.DB, event.Event) error { return nil }

func (collectorChanges) afterCommit(tx *gorm.DB, fn func()) error {
	return registerCommitAction(tx, fn)
}

// transactTestManager returns a manager over an engine's migrated database and
// a context that may write across tenants.
func transactTestManager(t *testing.T, e engine, extra func(*deps)) (*manager, context.Context) {
	t.Helper()
	database := openCredentialDatabase(t, e)
	d := deps{DB: database.DB(), Dialect: database.Dialect()}
	if extra != nil {
		extra(&d)
	}
	m, err := newManager(d)
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	m.changes = collectorChanges{}
	return m, database.seeded(t)
}

// reclaimCount counts the rows of credential_reclaims through a fresh handle.
func reclaimCount(t *testing.T, m *manager, ctx context.Context) int64 {
	t.Helper()
	var n int64
	if err := m.db.WithContext(ctx).Model(&reclaimRow{}).Count(&n).Error; err != nil {
		t.Fatalf("counting reclaim rows: %v", err)
	}
	return n
}

func TestTransactRunsActionsAfterCommitInOrder(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		m, ctx := transactTestManager(t, e, nil)
		var order []string
		var visible []int64
		register := func(tx *gorm.DB, label string) {
			err := m.changes.afterCommit(tx, func() {
				order = append(order, label)
				visible = append(visible, reclaimCount(t, m, ctx))
			})
			if err != nil {
				t.Errorf("registering %s: %v", label, err)
			}
		}
		err := m.transact(ctx, func(tx *gorm.DB) error {
			if err := tx.Create(&reclaimRow{TenantID: tablesTestTenant, CredentialID: "c1", RecordedAt: tablesNow}).Error; err != nil {
				return err
			}
			register(tx, "first")
			register(tx, "second")
			register(tx, "third")
			if len(order) != 0 {
				t.Errorf("actions ran inside the transaction: %v", order)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("transact: %v", err)
		}
		if got := strings.Join(order, ","); got != "first,second,third" {
			t.Errorf("actions ran as %q, want first,second,third", got)
		}
		for i, n := range visible {
			if n != 1 {
				t.Errorf("action %d saw %d committed rows, want 1: it ran before the commit", i, n)
			}
		}
	})
}

func TestTransactDropsActionsOnRollback(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		m, ctx := transactTestManager(t, e, nil)
		boom := errors.New("boom")
		ran := false
		err := m.transact(ctx, func(tx *gorm.DB) error {
			if err := tx.Create(&reclaimRow{TenantID: tablesTestTenant, CredentialID: "c1", RecordedAt: tablesNow}).Error; err != nil {
				return err
			}
			if err := m.changes.afterCommit(tx, func() { ran = true }); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("transact = %v, want the error of fn", err)
		}
		if ran {
			t.Error("an action registered in a rolled-back transaction ran")
		}
		if n := reclaimCount(t, m, ctx); n != 0 {
			t.Errorf("the rolled-back transaction left %d rows", n)
		}
	})
}

func TestTransactKeepsTransactionsApart(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		m, ctx := transactTestManager(t, e, nil)
		var ranFirst, ranSecond int
		var late *gorm.DB
		if err := m.transact(ctx, func(tx *gorm.DB) error {
			late = tx
			return m.changes.afterCommit(tx, func() { ranFirst++ })
		}); err != nil {
			t.Fatalf("first transact: %v", err)
		}
		if err := m.transact(ctx, func(tx *gorm.DB) error {
			return m.changes.afterCommit(tx, func() { ranSecond++ })
		}); err != nil {
			t.Fatalf("second transact: %v", err)
		}
		if ranFirst != 1 || ranSecond != 1 {
			t.Errorf("each action should run once: first %d, second %d", ranFirst, ranSecond)
		}
		if err := m.changes.afterCommit(late, func() { ranFirst++ }); !errors.Is(err, errCommitActionOutsideTransact) {
			t.Errorf("registering on an ended transaction = %v, want errCommitActionOutsideTransact", err)
		}
	})
}

func TestRegisterCommitActionOutsideTransact(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		m, ctx := transactTestManager(t, e, nil)
		for name, seam := range map[string]changes{
			"the collector registration": collectorChanges{},
		} {
			ran := false
			fn := func() { ran = true }

			if err := seam.afterCommit(nil, fn); !errors.Is(err, errCommitActionOutsideTransact) {
				t.Errorf("%s: afterCommit on a nil transaction = %v, want errCommitActionOutsideTransact", name, err)
			}
			if err := seam.afterCommit(m.db.WithContext(ctx), fn); !errors.Is(err, errCommitActionOutsideTransact) {
				t.Errorf("%s: afterCommit on a plain handle = %v, want errCommitActionOutsideTransact", name, err)
			}
			own := m.db.WithContext(ctx).Begin()
			if own.Error != nil {
				t.Fatalf("beginning a transaction: %v", own.Error)
			}
			err := seam.afterCommit(own, fn)
			if rollback := own.Rollback().Error; rollback != nil {
				t.Fatalf("rolling back: %v", rollback)
			}
			if !errors.Is(err, errCommitActionOutsideTransact) {
				t.Errorf("%s: afterCommit on a transaction transact did not open = %v, want errCommitActionOutsideTransact", name, err)
			}

			txErr := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				return seam.afterCommit(tx, fn)
			})
			if !errors.Is(txErr, errCommitActionOutsideTransact) {
				t.Errorf("%s: a plain transaction whose function returns the answer = %v, want errCommitActionOutsideTransact", name, txErr)
			}
			if ran {
				t.Errorf("%s: an action registered outside transact ran", name)
			}
		}
		for _, sentinel := range []error{credential.ErrNotFound, credential.ErrUnavailable, credential.ErrUnsupported} {
			if errors.Is(errCommitActionOutsideTransact, sentinel) {
				t.Errorf("errCommitActionOutsideTransact wraps %v; it is an internal error", sentinel)
			}
		}
	})
}

// TestTransactRollsBackWhenAfterCommitFails checks that a function that
// returns what afterCommit answered rolls its transaction back and runs no
// registered action.
func TestTransactRollsBackWhenAfterCommitFails(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &auditSink{}
		m, ctx := transactTestManager(t, e, func(d *deps) { d.Audit = sink })
		ranBefore := false
		ranFailed := false

		err := m.transact(ctx, func(tx *gorm.DB) error {
			if err := tx.Create(&reclaimRow{TenantID: tablesTestTenant, CredentialID: "c1", RecordedAt: tablesNow}).Error; err != nil {
				return err
			}
			if err := m.changes.afterCommit(tx, func() { ranBefore = true }); err != nil {
				return err
			}
			// A statement that replaces the context loses the collector, so
			// this handle is one transact did not open.
			detached := tx.WithContext(ctx)
			return m.changes.afterCommit(detached, func() { ranFailed = true })
		})
		if !errors.Is(err, errCommitActionOutsideTransact) {
			t.Fatalf("transact = %v, want the error afterCommit answered", err)
		}
		if ranBefore || ranFailed {
			t.Errorf("actions ran after the rollback: registered before %v, refused %v", ranBefore, ranFailed)
		}
		if n := reclaimCount(t, m, ctx); n != 0 {
			t.Errorf("the rolled-back transaction left %d rows", n)
		}

		err = m.transact(ctx, func(tx *gorm.DB) error {
			if createErr := tx.Create(&reclaimRow{TenantID: tablesTestTenant, CredentialID: "c2", RecordedAt: tablesNow}).Error; createErr != nil {
				return createErr
			}
			return m.writeAudit(ctx, tx.WithContext(ctx), auditEntry{Action: auditValueRenewed, CredentialID: "c2"})
		})
		if !errors.Is(err, errCommitActionOutsideTransact) {
			t.Fatalf("transact with writeAudit on a detached handle = %v, want the error afterCommit answered", err)
		}
		if n := reclaimCount(t, m, ctx); n != 0 {
			t.Errorf("the transaction whose audit registration failed left %d rows", n)
		}
		if got := sink.taken(); len(got) != 0 {
			t.Errorf("a refused audit registration wrote %+v", got)
		}
	})
}

// auditSink records the audit entries it is given and answers err.
type auditSink struct {
	mu      sync.Mutex
	entries []audit.Entry
	err     error
}

func (s *auditSink) Record(_ context.Context, e audit.Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, e)
	return s.err
}

func (s *auditSink) taken() []audit.Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]audit.Entry(nil), s.entries...)
}

func TestAuditActionNames(t *testing.T) {
	want := map[string]string{
		auditValueIssued:        "credential.manager.value.issued",
		auditValueRenewed:       "credential.manager.value.renewed",
		auditDirectoryRefreshed: "credential.manager.directory.refreshed",
		auditInvalidated:        "credential.manager.credential.invalidated",
		auditRemoved:            "credential.manager.credential.removed",
		auditSignatureMade:      "credential.manager.signature.made",
	}
	for got, text := range want {
		if got != text {
			t.Errorf("audit action = %q, want %q", got, text)
		}
	}
	if len(want) != 6 {
		t.Errorf("the design lists six audit actions, the test lists %d", len(want))
	}
}

func TestWriteAuditRecordsNowWithoutTransaction(t *testing.T) {
	sink := &auditSink{}
	m, err := newManager(deps{Dialect: db.SQLite, Audit: sink})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	if err := m.writeAudit(context.Background(), nil, auditEntry{
		Action:       auditSignatureMade,
		Outcome:      audit.OutcomeFailed,
		CredentialID: "c1",
		Detail:       map[string]string{"holder_kind": "sandbox", "holder_id": "s1"},
	}); err != nil {
		t.Fatalf("writeAudit: %v", err)
	}
	if err := m.writeAudit(context.Background(), nil, auditEntry{Action: auditValueIssued}); err != nil {
		t.Fatalf("writeAudit: %v", err)
	}

	got := sink.taken()
	if len(got) != 2 {
		t.Fatalf("recorded %d entries, want 2: %+v", len(got), got)
	}
	first := got[0]
	if first.Action != auditSignatureMade || first.Outcome != audit.OutcomeFailed {
		t.Errorf("first entry = %+v", first)
	}
	if first.Detail["credential_id"] != "c1" || first.Detail["holder_kind"] != "sandbox" || first.Detail["holder_id"] != "s1" {
		t.Errorf("first entry detail = %v, want credential_id, holder_kind and holder_id", first.Detail)
	}
	if _, masked := first.Detail["credential"]; masked {
		t.Errorf("the detail uses the key credential, which the audit module masks: %v", first.Detail)
	}
	second := got[1]
	if second.Outcome != audit.OutcomeSuccess {
		t.Errorf("outcome = %q, want the default %q", second.Outcome, audit.OutcomeSuccess)
	}
	if _, present := second.Detail["credential_id"]; present {
		t.Errorf("an entry without a credential carries credential_id: %v", second.Detail)
	}
}

func TestWriteAuditWithoutAudit(t *testing.T) {
	m, err := newManager(deps{Dialect: db.SQLite})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	if err := m.writeAudit(context.Background(), nil, auditEntry{Action: auditValueIssued, CredentialID: "c1"}); err != nil {
		t.Fatalf("writeAudit: %v", err)
	}
}

func TestWriteAuditLogsFailureAndCarriesOn(t *testing.T) {
	var logs bytes.Buffer
	sink := &auditSink{err: audit.ErrWriteFailed}
	m, err := newManager(deps{
		Dialect: db.SQLite,
		Audit:   sink,
		Logger:  slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatalf("newManager: %v", err)
	}
	if err := m.writeAudit(context.Background(), nil, auditEntry{Action: auditInvalidated, CredentialID: "c1"}); err != nil {
		t.Fatalf("a failed audit write is logged, not returned: got %v", err)
	}
	line := logs.String()
	if !strings.Contains(line, "level=ERROR") || !strings.Contains(line, auditInvalidated) {
		t.Errorf("the failed audit write logged %q, want an Error line naming the action", line)
	}
}

func TestWriteAuditInTransactionRecordsAfterCommit(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine) {
		sink := &auditSink{}
		m, ctx := transactTestManager(t, e, func(d *deps) { d.Audit = sink })

		err := m.transact(ctx, func(tx *gorm.DB) error {
			if err := m.writeAudit(ctx, tx, auditEntry{Action: auditValueRenewed, CredentialID: "c1"}); err != nil {
				return err
			}
			if n := len(sink.taken()); n != 0 {
				t.Errorf("the row was written inside the transaction (%d rows)", n)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("transact: %v", err)
		}
		if got := sink.taken(); len(got) != 1 || got[0].Action != auditValueRenewed {
			t.Fatalf("after the commit the sink holds %+v, want one value.renewed row", got)
		}

		boom := errors.New("boom")
		err = m.transact(ctx, func(tx *gorm.DB) error {
			if auditErr := m.writeAudit(ctx, tx, auditEntry{Action: auditValueRenewed, CredentialID: "c2"}); auditErr != nil {
				return auditErr
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("transact = %v, want boom", err)
		}
		if n := len(sink.taken()); n != 1 {
			t.Errorf("a rolled-back transaction left an audit row: %d rows in all", n)
		}
	})
}
