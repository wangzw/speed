package manager

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
)

// Get returns the stored state of one sandbox without calling the backend.
func (m *manager) Get(ctx context.Context, id string) (sandbox.Sandbox, error) {
	out, err := m.get(ctx, id)
	m.recordOperation(ctx, "Get", err)
	return out, err
}

func (m *manager) get(ctx context.Context, id string) (sandbox.Sandbox, error) {
	if _, err := tenantOf(ctx); err != nil {
		return sandbox.Sandbox{}, err
	}
	row, err := m.readLiveSandbox(ctx, id)
	if err != nil {
		return sandbox.Sandbox{}, err
	}
	labels, err := m.readLabelsOf(ctx, row.ID)
	if err != nil {
		return sandbox.Sandbox{}, err
	}
	return row.view(labels[row.ID])
}

// List returns one page of the caller's sandboxes in ID order without calling
// the backend.
func (m *manager) List(ctx context.Context, q sandbox.ListQuery) ([]sandbox.Sandbox, error) {
	out, err := m.list(ctx, q)
	m.recordOperation(ctx, "List", err)
	return out, err
}

func (m *manager) list(ctx context.Context, q sandbox.ListQuery) ([]sandbox.Sandbox, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := pageOf(q.Limit, q.After)
	if err != nil {
		return nil, err
	}
	query := m.db.WithContext(ctx).Where("state <> ?", rowStateDestroyed)
	for key, value := range q.Labels {
		matching := m.db.WithContext(ctx).Model(&labelRow{}).Select("sandbox_id").
			Where(map[string]any{"tenant_id": tenantID, "key": key, "value": value})
		query = query.Where("id IN (?)", matching)
	}
	if q.After != "" {
		query = query.Where("id > ?", q.After)
	}
	var rows []sandboxRow
	if err = query.Order("id").Limit(limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("sandbox.manager: listing sandboxes: %w", err)
	}
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	labels, err := m.readLabelsOf(ctx, ids...)
	if err != nil {
		return nil, err
	}
	out := make([]sandbox.Sandbox, 0, len(rows))
	for _, row := range rows {
		view, viewErr := row.view(labels[row.ID])
		if viewErr != nil {
			return nil, viewErr
		}
		out = append(out, view)
	}
	return out, nil
}

// readLiveSandbox reads the row of one sandbox of the context's tenant that has
// not been destroyed. An unknown ID, one that is not a UUID, another tenant's
// and a tombstone all wrap ErrSandboxNotFound.
func (m *manager) readLiveSandbox(ctx context.Context, id string) (sandboxRow, error) {
	if _, err := uuid.Parse(id); err != nil {
		return sandboxRow{}, fmt.Errorf("%w: %q is not a sandbox ID", sandbox.ErrSandboxNotFound, id)
	}
	var row sandboxRow
	err := m.db.WithContext(ctx).Where("id = ? AND state <> ?", id, rowStateDestroyed).Take(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return sandboxRow{}, fmt.Errorf("%w: %s", sandbox.ErrSandboxNotFound, id)
	case err != nil:
		return sandboxRow{}, fmt.Errorf("sandbox %s: reading the row: %w", id, err)
	}
	return row, nil
}

// readLabelsOf reads the label rows of the given sandboxes of the context's
// tenant, grouped by sandbox ID. A sandbox without labels has no entry.
func (m *manager) readLabelsOf(ctx context.Context, ids ...string) (map[string][]labelRow, error) {
	grouped := make(map[string][]labelRow)
	if len(ids) == 0 {
		return grouped, nil
	}
	var rows []labelRow
	if err := m.db.WithContext(ctx).Where("sandbox_id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("sandbox.manager: reading labels: %w", err)
	}
	for _, row := range rows {
		grouped[row.SandboxID] = append(grouped[row.SandboxID], row)
	}
	return grouped, nil
}
