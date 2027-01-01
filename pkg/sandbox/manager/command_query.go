package manager

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
)

// Command implements sandbox.Sandboxes. It returns the stored row of a command;
// a running command under a running sandbox is first refreshed once, and a
// refresh that fails still returns the stored row. A command the tenant cannot
// see answers ErrCommandNotFound.
func (m *manager) Command(ctx context.Context, commandID string) (sandbox.Command, error) {
	out, err := m.command(ctx, commandID)
	m.recordOperation(ctx, "Command", err)
	return out, err
}

// command reads the command's record. A running command under a running
// sandbox is refreshed first; a refresh that fails leaves the stored row.
func (m *manager) command(ctx context.Context, commandID string) (sandbox.Command, error) {
	cmd, sb, err := m.visibleCommand(ctx, commandID)
	if err != nil {
		return sandbox.Command{}, err
	}
	if cmd.State == rowCommandRunning && sb.State == rowStateRunning {
		refreshed, refreshErr := m.refresher.refresh(ctx, sb, []commandRow{cmd})
		if refreshErr == nil {
			if i := slices.IndexFunc(refreshed, func(r commandRow) bool { return r.ID == cmd.ID }); i >= 0 {
				cmd = refreshed[i]
			}
		}
	}
	return cmd.view()
}

// Commands implements sandbox.Sandboxes. It returns the stored rows of a
// sandbox's commands by ascending ID, only the key's holder when
// q.IdempotencyKey is set; while the sandbox runs, its running commands among
// those are first refreshed once, and a refresh that fails still returns the
// stored rows. A sandbox the tenant cannot see answers ErrSandboxNotFound.
func (m *manager) Commands(ctx context.Context, id string, q sandbox.CommandQuery) ([]sandbox.Command, error) {
	out, err := m.commands(ctx, id, q)
	m.recordOperation(ctx, "Commands", err)
	return out, err
}

// commands lists the sandbox's commands by ascending ID, narrowed to the
// key's holder when q.IdempotencyKey is set. While the sandbox runs, the
// running commands the query selects are refreshed before the page is read,
// so the state filter applies to the refreshed state.
func (m *manager) commands(ctx context.Context, id string, q sandbox.CommandQuery) ([]sandbox.Command, error) {
	limit, err := pageOf(q.Limit, q.After)
	if err != nil {
		return nil, err
	}
	switch q.State {
	case "", sandbox.CommandRunning, sandbox.CommandFinished:
	default:
		return nil, fmt.Errorf("%w: command state %q is not running or finished", sandbox.ErrInvalidRequest, q.State)
	}
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	session := m.db.WithContext(ctx)
	var sb sandboxRow
	err = session.Omit("env").Where("tenant_id = ? AND id = ?", tenantID, id).Take(&sb).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && sb.State == rowStateDestroyed) {
		return nil, sandbox.ErrSandboxNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("sandbox.manager: reading sandbox %s: %w", id, err)
	}
	if sb.State == rowStateRunning {
		find := session.Omit("argv", "dir").
			Where("tenant_id = ? AND sandbox_id = ? AND state = ?", tenantID, id, rowCommandRunning)
		if q.IdempotencyKey != "" {
			find = find.Where("idempotency_key = ?", q.IdempotencyKey)
		}
		var running []commandRow
		if err = find.Order("id").Find(&running).Error; err != nil {
			return nil, fmt.Errorf("sandbox.manager: reading the running commands of sandbox %s: %w", id, err)
		}
		if len(running) > 0 {
			// The stored rows answer when the refresh cannot.
			_, _ = m.refresher.refresh(ctx, sb, running)
		}
	}
	page := session.Where("tenant_id = ? AND sandbox_id = ?", tenantID, id)
	if q.State != "" {
		page = page.Where("state = ?", string(q.State))
	}
	if q.IdempotencyKey != "" {
		page = page.Where("idempotency_key = ?", q.IdempotencyKey)
	}
	if q.After != "" {
		page = page.Where("id > ?", q.After)
	}
	var rows []commandRow
	if err = page.Order("id").Limit(limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("sandbox.manager: reading the commands of sandbox %s: %w", id, err)
	}
	out := make([]sandbox.Command, 0, len(rows))
	for _, row := range rows {
		view, viewErr := row.view()
		if viewErr != nil {
			return nil, viewErr
		}
		out = append(out, view)
	}
	return out, nil
}
