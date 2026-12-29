package manager

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
)

// ioSandboxTarget reads the sandbox id of the caller's tenant without its
// sealed columns. A missing row or a tombstone answers ErrSandboxNotFound and
// a sandbox that is not running answers ErrStateConflict. It takes no lease.
func (m *manager) ioSandboxTarget(ctx context.Context, id string) (sandboxRow, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return sandboxRow{}, err
	}
	sb, found, err := m.ioReadSandbox(ctx, tenantID, id)
	if err != nil {
		return sandboxRow{}, err
	}
	if !found {
		return sandboxRow{}, fmt.Errorf("%w: %s", sandbox.ErrSandboxNotFound, id)
	}
	if err := ioRequireRunning(sb); err != nil {
		return sandboxRow{}, err
	}
	return sb, nil
}

// ioCommandTarget reads the command commandID of the caller's tenant and the
// sandbox it belongs to, both without their sealed columns. A missing command,
// or one whose sandbox is gone or a tombstone, answers ErrCommandNotFound and
// a sandbox that is not running answers ErrStateConflict. It takes no lease.
func (m *manager) ioCommandTarget(ctx context.Context, commandID string) (commandRow, sandboxRow, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return commandRow{}, sandboxRow{}, err
	}
	var cmd commandRow
	err = m.db.WithContext(ctx).Omit("argv", "dir").
		Where("tenant_id = ? AND id = ?", tenantID, commandID).Take(&cmd).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return commandRow{}, sandboxRow{}, fmt.Errorf("%w: %s", sandbox.ErrCommandNotFound, commandID)
	}
	if err != nil {
		return commandRow{}, sandboxRow{}, fmt.Errorf("sandbox.manager: reading command: %w", err)
	}
	sb, found, err := m.ioReadSandbox(ctx, tenantID, cmd.SandboxID)
	if err != nil {
		return commandRow{}, sandboxRow{}, err
	}
	if !found {
		return commandRow{}, sandboxRow{}, fmt.Errorf("%w: %s", sandbox.ErrCommandNotFound, commandID)
	}
	if err := ioRequireRunning(sb); err != nil {
		return commandRow{}, sandboxRow{}, err
	}
	return cmd, sb, nil
}

// ioReadSandbox reads one sandbox row without its sealed columns. found is
// false for a missing row and for a tombstone.
func (m *manager) ioReadSandbox(ctx context.Context, tenantID, id string) (row sandboxRow, found bool, err error) {
	err = m.db.WithContext(ctx).Omit("env").
		Where("tenant_id = ? AND id = ?", tenantID, id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return sandboxRow{}, false, nil
	}
	if err != nil {
		return sandboxRow{}, false, fmt.Errorf("sandbox.manager: reading sandbox: %w", err)
	}
	if row.State == rowStateDestroyed {
		return sandboxRow{}, false, nil
	}
	return row, true, nil
}

func ioRequireRunning(sb sandboxRow) error {
	if sb.State != rowStateRunning {
		return fmt.Errorf("%w: sandbox %s is %s", sandbox.ErrStateConflict, sb.ID, sb.State)
	}
	return nil
}
