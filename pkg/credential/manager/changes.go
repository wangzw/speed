package manager

import (
	"cmp"
	"context"
	"log/slog"
	"slices"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/tenant"
)

// changesSeam implements changes over the manager's database, listeners,
// outbox and bus. It registers what follows a commit on the collector of
// manager.transact.
type changesSeam struct {
	m *manager
}

func newChanges(m *manager) changes { return changesSeam{m: m} }

// bump adds one to the sequence of each named holder row of tenantID, once per
// distinct holder; a holder without a row is skipped and no row is inserted.
// After the commit every listener hears of every holder whose row was bumped.
// An empty set does nothing. On a transaction manager.transact did not open it
// answers errCommitActionOutsideTransact before writing.
func (c changesSeam) bump(tx *gorm.DB, tenantID string, holders []credential.Holder) error {
	distinct := changesDistinctHolders(holders)
	if len(distinct) == 0 {
		return nil
	}
	var bumped []credential.Holder
	var caller context.Context
	err := registerCommitAction(tx, func() { c.notifyListeners(caller, tenantID, bumped) })
	if err != nil {
		return err
	}
	caller = tx.Statement.Context
	for _, h := range distinct {
		res := tx.Exec(changesBumpSequence, tenantID, h.Kind, h.ID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			bumped = append(bumped, h)
		}
	}
	return nil
}

// changesDistinctHolders returns holders without repeats, ordered by kind and
// then ID.
func changesDistinctHolders(holders []credential.Holder) []credential.Holder {
	sorted := slices.Clone(holders)
	slices.SortFunc(sorted, func(a, b credential.Holder) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	return slices.Compact(sorted)
}

// notifyListeners calls every listener for every holder, on a context that
// keeps the caller's values without its cancellation and carries tenantID.
func (c changesSeam) notifyListeners(caller context.Context, tenantID string, holders []credential.Holder) {
	if len(holders) == 0 || len(c.m.listeners) == 0 {
		return
	}
	ctx := c.listenerContext(caller, tenantID)
	for _, h := range holders {
		for _, l := range c.m.listeners {
			l.HolderChanged(ctx, tenantID, h)
		}
	}
}

// listenerContext detaches caller from its cancellation and enters tenantID
// unless caller already belongs to it. A tenant the roster does not know is
// logged and the listeners still run, without a tenant in the context.
func (c changesSeam) listenerContext(caller context.Context, tenantID string) context.Context {
	ctx := context.WithoutCancel(caller)
	if id, ok := tenant.FromContext(ctx); ok && string(id) == tenantID {
		return ctx
	}
	entered, err := c.m.catalog.EnterRegistered(ctx, tenant.ID(tenantID))
	if err != nil {
		c.m.logger.Warn("credential.manager: the holder listeners run without the tenant, which could not be entered",
			slog.String("tenant_id", tenantID), slog.String("cause", err.Error()))
		return ctx
	}
	return entered
}

// stage hands evt to the outbox in tx when the assembly has one and returns its
// error as it is. Without an outbox but with a bus it registers the
// publication for after the commit; a failed publication is logged and not
// returned. With neither it does nothing.
func (c changesSeam) stage(tx *gorm.DB, evt event.Event) error {
	switch {
	case c.m.outbox != nil:
		return c.m.outbox.Stage(tx, evt)
	case c.m.bus != nil:
		var caller context.Context
		if err := registerCommitAction(tx, func() { c.publish(caller, evt) }); err != nil {
			return err
		}
		caller = tx.Statement.Context
		return nil
	default:
		return nil
	}
}

func (c changesSeam) publish(caller context.Context, evt event.Event) {
	if err := c.m.bus.Publish(context.WithoutCancel(caller), evt); err != nil {
		c.m.logger.Warn("credential.manager: an event could not be published after the commit",
			slog.String("event", evt.Type), slog.String("tenant_id", evt.TenantID), slog.String("cause", err.Error()))
	}
}

func (changesSeam) afterCommit(tx *gorm.DB, fn func()) error { return registerCommitAction(tx, fn) }
