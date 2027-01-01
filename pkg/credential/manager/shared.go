package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// The audit actions of this module. The module's audit vocabulary declares
// them.
const (
	auditValueIssued        = "credential.manager.value.issued"
	auditValueRenewed       = "credential.manager.value.renewed"
	auditDirectoryRefreshed = "credential.manager.directory.refreshed"
	auditInvalidated        = "credential.manager.credential.invalidated"
	auditRemoved            = "credential.manager.credential.removed"
	auditSignatureMade      = "credential.manager.signature.made"
)

// auditCredentialIDKey is the detail key that carries a credential's ID. It is
// not "credential": the audit module masks the value of that key.
const auditCredentialIDKey = "credential_id" //nolint:gosec // G101 reads "cred" in the name; the value is a detail key.

// maxAgentNameLength is the longest name of an ssh-agent entry.
const maxAgentNameLength = 64

// tenantOf returns the tenant the context carries. A context without one
// answers an error that wraps credential.ErrNotFound.
func tenantOf(ctx context.Context) (string, error) {
	id, ok := tenant.FromContext(ctx)
	if !ok {
		return "", fmt.Errorf("%w: the context carries no tenant", credential.ErrNotFound)
	}
	return string(id), nil
}

// validAgentName reports whether name is a legal name of an ssh-agent entry:
// one to 64 characters of lower-case letters, digits, '_' and '-', the first
// of which is a letter or a digit. A dot is not allowed, because configuration
// keys are paths separated by dots.
func validAgentName(name string) bool {
	if name == "" || len(name) > maxAgentNameLength {
		return false
	}
	for i := range len(name) {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case (c == '-' || c == '_') && i > 0:
		default:
			return false
		}
	}
	return true
}

// commitActions collects the functions registered to run after a transaction
// commits. The transaction opened by manager.transact carries it in its
// statement context.
type commitActions struct {
	mu      sync.Mutex
	actions []func()
	// closed is set once the transaction has ended, so a late registration
	// cannot be lost silently.
	closed bool
}

type commitActionsKey struct{}

// errCommitActionOutsideTransact is what registering a commit action answers
// when the transaction was not opened by manager.transact. It is an internal
// error and wraps no sentinel.
var errCommitActionOutsideTransact = errors.New(
	"credential.manager: an after-commit action was registered on a transaction that manager.transact did not open")

// registerCommitAction adds fn to the actions tx runs once it has committed.
// It answers errCommitActionOutsideTransact when tx did not come from
// manager.transact or has ended. It is what an implementation of
// changes.afterCommit calls.
func registerCommitAction(tx *gorm.DB, fn func()) error {
	var collected *commitActions
	if tx != nil && tx.Statement != nil && tx.Statement.Context != nil {
		collected, _ = tx.Statement.Context.Value(commitActionsKey{}).(*commitActions)
	}
	if collected == nil {
		return errCommitActionOutsideTransact
	}
	collected.mu.Lock()
	defer collected.mu.Unlock()
	if collected.closed {
		return errCommitActionOutsideTransact
	}
	collected.actions = append(collected.actions, fn)
	return nil
}

// end closes the collector and returns the actions to run, none when the
// transaction did not commit.
func (c *commitActions) end(committed bool) []func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	actions := c.actions
	c.actions = nil
	if !committed {
		return nil
	}
	return actions
}

// transact runs fn in one database transaction and then, only when fn returned
// nil and the commit succeeded, runs the actions fn registered through
// changes.afterCommit, in registration order. A rollback or an error drops
// them. Every transaction of this module opens through it, so tx carries the
// collector in its statement context; a statement that replaces that context
// loses it.
func (m *manager) transact(ctx context.Context, fn func(tx *gorm.DB) error) error {
	collected := &commitActions{}
	scoped := context.WithValue(ctx, commitActionsKey{}, collected)
	if err := m.db.WithContext(scoped).Transaction(fn); err != nil {
		collected.end(false)
		return err
	}
	for _, action := range collected.end(true) {
		action()
	}
	return nil
}

// auditEntry is one row this module writes into the audit trail.
type auditEntry struct {
	// Action is one of the audit actions above.
	Action string
	// Outcome is audit.OutcomeSuccess when empty.
	Outcome      string
	CredentialID string
	// Object is the audit row's object; it stays empty for a row that names
	// no one.
	Object string
	// Detail holds identifiers only; it never carries a field value.
	Detail map[string]string
}

// writeAudit writes e through the audit capability. Without one it does
// nothing. With tx the row is written once tx commits, through
// changes.afterCommit, so a rolled-back change leaves no row; with a nil tx it
// is written now. The row takes the identity ctx carries, or none for a
// background loop. A row that cannot be written is logged and never fails the
// action. The credential's ID goes under auditCredentialIDKey.
//
// The only error is changes.afterCommit's, which answers one when tx did not
// come from manager.transact; the caller returns it from the transaction
// function so that the transaction rolls back.
func (m *manager) writeAudit(ctx context.Context, tx *gorm.DB, e auditEntry) error {
	if m.audit == nil {
		return nil
	}
	write := func() { m.recordAudit(ctx, e) }
	if tx == nil {
		write()
		return nil
	}
	return m.changes.afterCommit(tx, write)
}

func (m *manager) recordAudit(ctx context.Context, e auditEntry) {
	detail := maps.Clone(e.Detail)
	if e.CredentialID != "" {
		if detail == nil {
			detail = make(map[string]string, 1)
		}
		detail[auditCredentialIDKey] = e.CredentialID
	}
	outcome := e.Outcome
	if outcome == "" {
		outcome = audit.OutcomeSuccess
	}
	err := m.audit.Record(context.WithoutCancel(ctx), audit.Entry{
		Action:  e.Action,
		Outcome: outcome,
		Object:  e.Object,
		Detail:  detail,
	})
	if err != nil {
		m.logger.Error("credential.manager: an audit row could not be written",
			slog.String("action", e.Action), slog.String("cause", err.Error()))
	}
}

// stopLevel returns the level of a failure logged under ctx: slog.LevelDebug
// once ctx is canceled, as Stop cancels a loop's round, and level otherwise. A
// passed deadline keeps level.
func stopLevel(ctx context.Context, level slog.Level) slog.Level {
	if errors.Is(ctx.Err(), context.Canceled) {
		return slog.LevelDebug
	}
	return level
}
