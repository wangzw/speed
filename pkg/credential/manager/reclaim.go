package manager

import (
	"context"
	"fmt"
	"log/slog"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/tenant"
)

// The causes of the log line written when a reclaim row could not be worked
// off. They are classified reasons, not the text of an error.
const (
	reclaimCauseTenant = "tenant-unavailable"
	reclaimCauseClear  = "clear-failed"
	reclaimCauseUses   = "uses-unreadable"
	reclaimCauseRemove = "remove-failed"
	reclaimCauseRow    = "row-not-deleted"
)

// reclaimRound works off credential_reclaims: each deleted directory credential
// whose directory is still on disk has the directory emptied again, and
// removed together with its row once no use points at the credential. A row
// that cannot be worked off is logged and left for the next round, and does
// not stop the others. The error is only for what stops the whole round: the
// table cannot be read or ctx is done.
func (m *manager) reclaimRound(ctx context.Context) error {
	var rows []reclaimRow
	err := m.db.WithContext(tenant.CrossTenant(ctx)).
		Order("tenant_id").Order("credential_id").
		Find(&rows).Error
	if err != nil {
		return fmt.Errorf("credential.manager: reading the reclaim table: %w", err)
	}
	// A nil context marks a tenant whose rows are left alone this round.
	tenants := make(map[string]context.Context)
	for _, row := range rows {
		if err = ctx.Err(); err != nil {
			return err
		}
		tenantID := string(row.TenantID)
		entered, known := tenants[tenantID]
		if !known {
			entered = m.reclaimEnter(ctx, tenantID)
			tenants[tenantID] = entered
		}
		if entered == nil {
			continue
		}
		m.reclaimOne(entered, tenantID, row.CredentialID)
	}
	return nil
}

// reclaimEnter enters a tenant whatever its status. A deleted tenant is not
// entered: its rows and directories stay as they are, and the result is nil.
func (m *manager) reclaimEnter(ctx context.Context, tenantID string) context.Context {
	id := tenant.ID(tenantID)
	t, found, err := m.txCatalog.GetTx(ctx, m.db.WithContext(ctx), id)
	if err == nil && found && t.Status == tenant.StatusDeleted {
		m.logger.Debug("credential.manager: reclaim rows of a deleted tenant are left alone",
			slog.String("tenant_id", tenantID))
		return nil
	}
	if err == nil {
		var entered context.Context
		if entered, err = m.catalog.EnterRegistered(ctx, id); err == nil {
			return entered
		}
	}
	m.logger.Log(ctx, stopLevel(ctx, slog.LevelWarn), "credential.manager: reclaim rows of a tenant could not be worked off",
		slog.String("tenant_id", tenantID), slog.String("cause", reclaimCauseTenant))
	return nil
}

// reclaimOne empties the directory of one reclaim row again, and, when no use
// points at the credential, removes the directory and the row. ctx belongs to
// the tenant.
func (m *manager) reclaimOne(ctx context.Context, tenantID, id string) {
	fail := func(cause string) {
		m.logger.Log(ctx, stopLevel(ctx, slog.LevelWarn), "credential.manager: a reclaim row could not be worked off",
			slog.String("credential_id", id), slog.String("tenant_id", tenantID),
			slog.String("cause", cause))
	}
	// A tool that still holds the directory may have written into it again.
	if err := m.dirs.clear(ctx, tenantID, id); err != nil {
		fail(reclaimCauseClear)
		return
	}
	var uses int64
	err := m.db.WithContext(ctx).Model(&useRow{}).Where("credential_id = ?", id).Count(&uses).Error
	if err != nil {
		fail(reclaimCauseUses)
		return
	}
	if uses > 0 {
		return
	}
	if err = m.dirs.remove(ctx, tenantID, id); err != nil {
		fail(reclaimCauseRemove)
		return
	}
	err = m.transact(ctx, func(tx *gorm.DB) error {
		return tx.Where("credential_id = ?", id).Delete(&reclaimRow{}).Error
	})
	if err != nil {
		fail(reclaimCauseRow)
	}
}
