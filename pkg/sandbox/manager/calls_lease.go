package manager

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/tenant"
)

// callsMarkExpired is the predicate that makes a sandbox's calls mark free to
// take: the sandbox serves calls, runs, and no replica's mark is still valid on
// the database clock.
func (s statements) callsMarkExpired() string {
	return `calls = true AND state = '` + rowStateRunning + `' AND calls_lease_until <= ` + s.Now
}

// callsMarkSession returns a handle bound to ctx that is not narrowed by the
// tenant filter; the statements below name tenant_id themselves.
func (m *manager) callsMarkSession(ctx context.Context) *gorm.DB {
	return m.db.WithContext(tenant.CrossTenant(ctx))
}

// acquireCallsMark writes a fresh random holder and an expiry of lease-duration
// from the database clock onto the sandbox's calls mark, in one conditional
// statement, and returns the holder. ok is false, with a nil error, when the
// sandbox does not serve calls, is not running, does not exist, or another
// replica's mark has not expired. The generation and the lease are untouched.
func (m *manager) acquireCallsMark(ctx context.Context, ref sandboxRef) (holder string, ok bool, err error) {
	duration := m.tunables.leaseDuration(ctx)
	holder = uuid.NewString()
	result := m.callsMarkSession(ctx).Exec(`UPDATE `+sandboxesTable+` SET calls_holder = ?, calls_lease_until = `+
		m.stmts.Now+` + ? WHERE tenant_id = ? AND id = ? AND `+m.stmts.callsMarkExpired(),
		holder, duration.Milliseconds(), ref.TenantID, ref.ID)
	if result.Error != nil {
		return "", false, fmt.Errorf("sandbox %s: taking the calls mark: %w", ref.ID, result.Error)
	}
	if result.RowsAffected == 0 {
		return "", false, nil
	}
	return holder, true, nil
}

// renewCallsMark pushes the expiry of the mark holder holds to lease-duration
// from the database clock. lost is true, with a nil error, when the mark is no
// longer holder's or the sandbox is no longer running.
func (m *manager) renewCallsMark(ctx context.Context, ref sandboxRef, holder string) (lost bool, err error) {
	result := m.callsMarkSession(ctx).Exec(`UPDATE `+sandboxesTable+` SET calls_lease_until = `+m.stmts.Now+
		` + ? WHERE tenant_id = ? AND id = ? AND calls_holder = ? AND state = '`+rowStateRunning+`'`,
		m.tunables.leaseDuration(ctx).Milliseconds(), ref.TenantID, ref.ID, holder)
	if result.Error != nil {
		return false, fmt.Errorf("sandbox %s: renewing the calls mark: %w", ref.ID, result.Error)
	}
	return result.RowsAffected == 0, nil
}

// releaseCallsMark clears the mark while it is still holder's. A mark that has
// changed hands is left alone and is not an error.
func (m *manager) releaseCallsMark(ctx context.Context, ref sandboxRef, holder string) error {
	err := m.callsMarkSession(ctx).Exec(`UPDATE `+sandboxesTable+` SET calls_holder = '', calls_lease_until = 0 `+
		`WHERE tenant_id = ? AND id = ? AND calls_holder = ?`, ref.TenantID, ref.ID, holder).Error
	if err != nil {
		return fmt.Errorf("sandbox %s: clearing the calls mark: %w", ref.ID, err)
	}
	return nil
}
