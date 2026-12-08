package sso

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/authn/internal/clock"
)

// ReleaseTenantSSOTx disables the tenant's enabled providers, marks every
// provider released and releases its domain claims, writing only through the
// transaction it is handed. It keeps every row and is idempotent. after runs
// once the caller's transaction has committed, and is nil when no provider
// changed.
func (p *product) ReleaseTenantSSOTx(ctx context.Context, tx *gorm.DB, tenant string) (after func(context.Context) error, err error) {
	now := clock.UTC(p.now())
	var disabled []struct {
		ID string `gorm:"column:id"`
	}
	if err := tx.WithContext(ctx).Exec("UPDATE "+idpTable+
		" SET released_at = ? WHERE tenant_id = ? AND released_at IS NULL", now, tenant).Error; err != nil {
		return nil, p.unavailable(fmt.Errorf("releasing the tenant's identity providers: %w", err))
	}
	if err := tx.WithContext(ctx).Raw("UPDATE "+idpTable+
		" SET status = 0, version = version + 1, updated_at = ? "+
		"WHERE tenant_id = ? AND status = 1 RETURNING id", now, tenant).Scan(&disabled).Error; err != nil {
		return nil, p.unavailable(fmt.Errorf("disabling the tenant's identity providers: %w", err))
	}
	if err := tx.WithContext(ctx).Exec("UPDATE "+domainTable+
		" SET released_at = ? WHERE tenant_id = ? AND released_at IS NULL", now, tenant).Error; err != nil {
		return nil, p.unavailable(fmt.Errorf("releasing the tenant's domain claims: %w", err))
	}
	if len(disabled) == 0 {
		return nil, nil
	}
	ids := make([]string, len(disabled))
	for i, row := range disabled {
		ids[i] = row.ID
	}
	return func(afterCtx context.Context) error {
		for _, id := range ids {
			p.publishChange(afterCtx, id, changeDisabled)
		}
		return nil
	}, nil
}
