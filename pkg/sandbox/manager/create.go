package manager

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/tenant"
)

// Create makes a sandbox run, or returns the one the declaration's idempotency
// key already names.
func (m *manager) Create(ctx context.Context, d sandbox.Declaration) (sandbox.Sandbox, error) {
	out, err := m.create(ctx, d)
	m.recordOperation(ctx, "Create", err)
	return out, err
}

func (m *manager) create(ctx context.Context, d sandbox.Declaration) (sandbox.Sandbox, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return sandbox.Sandbox{}, err
	}
	declared, err := completeDeclaration(d, m.cfg, m.runtime.Capabilities())
	if err != nil {
		return sandbox.Sandbox{}, err
	}
	limits, err := m.createLimits(ctx, declared.Limits)
	if err != nil {
		return sandbox.Sandbox{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return sandbox.Sandbox{}, fmt.Errorf("sandbox.manager: generating a sandbox ID: %w", err)
	}
	row, err := newSandboxRow(tenant.ID(tenantID), id.String(), declared, limits, m.clock.Now().UnixMilli())
	if err != nil {
		return sandbox.Sandbox{}, err
	}
	labels := newLabelRows(tenant.ID(tenantID), row.ID, declared.Labels)

	for attempt := 0; ; attempt++ {
		lease, insertErr := m.leases.insertHeld(ctx, &row, labels, "Create", func(tx *gorm.DB) error {
			return m.slots.occupy(ctx, tx, tenantID)
		})
		switch {
		case insertErr == nil:
			return m.createRunning(ctx, tenantID, lease, labels)
		case !errors.Is(insertErr, errIdempotencyTaken):
			return sandbox.Sandbox{}, insertErr
		}
		existing, found, readErr := m.readCreateKeyHolder(ctx, declared.IdempotencyKey)
		if readErr != nil {
			return sandbox.Sandbox{}, readErr
		}
		if found {
			out, gone, err := m.createFromExisting(ctx, existing, declared)
			if !gone {
				return out, err
			}
		}
		if attempt > 0 {
			return sandbox.Sandbox{}, fmt.Errorf("%w: the sandbox holding idempotency key %q went away twice while creating",
				sandbox.ErrSandboxBusy, declared.IdempotencyKey)
		}
	}
}

// createLimits fills the CPU, memory and PID limits a declaration left at zero
// with the configured defaults, which are read only when one is missing, and
// drops the disk limit when the backend does not honour it.
func (m *manager) createLimits(ctx context.Context, declared sandbox.Limits) (sandbox.Limits, error) {
	limits := declared
	if limits.CPUMillis == 0 || limits.MemoryBytes == 0 || limits.PIDs == 0 {
		defaults, err := m.tunables.defaultLimits(ctx)
		if err != nil {
			return sandbox.Limits{}, fmt.Errorf("%w: reading the default limits: %w", sandbox.ErrRuntimeUnavailable, err)
		}
		if limits.CPUMillis == 0 {
			limits.CPUMillis = defaults.CPUMillis
		}
		if limits.MemoryBytes == 0 {
			limits.MemoryBytes = defaults.MemoryBytes
		}
		if limits.PIDs == 0 {
			limits.PIDs = defaults.PIDs
		}
	}
	if !m.runtime.Capabilities().DiskLimit {
		limits.DiskBytes = 0
	}
	return limits, nil
}

// createKeyHolder is a live sandbox that already holds an idempotency key,
// with its label rows.
type createKeyHolder struct {
	row    sandboxRow
	labels []labelRow
}

// readCreateKeyHolder reads the caller's live sandbox that holds key. found is
// false when there is none.
func (m *manager) readCreateKeyHolder(ctx context.Context, key string) (createKeyHolder, bool, error) {
	var row sandboxRow
	err := m.db.WithContext(ctx).Where("idempotency_key = ? AND state <> ?", key, rowStateDestroyed).Take(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return createKeyHolder{}, false, nil
	case err != nil:
		return createKeyHolder{}, false, fmt.Errorf("sandbox.manager: reading the sandbox of an idempotency key: %w", err)
	}
	labels, err := m.readLabelsOf(ctx, row.ID)
	if err != nil {
		return createKeyHolder{}, false, err
	}
	return createKeyHolder{row: row, labels: labels[row.ID]}, true, nil
}

// createFromExisting answers a create whose idempotency key is taken: a
// different declaration conflicts, the same one resumes the existing sandbox
// and returns it. A failed resume returns the sandbox with the error. gone
// reports that the sandbox was destroyed before it could be resumed or read,
// so the key may be free again.
func (m *manager) createFromExisting(ctx context.Context, existing createKeyHolder,
	declared sandbox.Declaration,
) (out sandbox.Sandbox, gone bool, err error) {
	same, err := sameStoredDeclaration(existing.row, existing.labels, declared)
	if err != nil {
		return sandbox.Sandbox{}, false, err
	}
	if !same {
		return sandbox.Sandbox{}, false, fmt.Errorf("%w: idempotency key %q belongs to a sandbox with another declaration",
			sandbox.ErrIdempotencyConflict, declared.IdempotencyKey)
	}
	resumeErr := m.resumeStored(ctx, existing.row.ID)
	if errors.Is(resumeErr, sandbox.ErrSandboxNotFound) {
		return sandbox.Sandbox{}, true, nil
	}
	out, err = m.get(ctx, existing.row.ID)
	switch {
	case errors.Is(err, sandbox.ErrSandboxNotFound) && resumeErr == nil:
		return sandbox.Sandbox{}, true, nil
	case errors.Is(err, sandbox.ErrSandboxNotFound):
		return sandbox.Sandbox{}, false, resumeErr
	case err != nil:
		return sandbox.Sandbox{}, false, errors.Join(resumeErr, err)
	}
	return out, false, resumeErr
}

// createRunning starts the instance of a row that was just inserted under
// lease and hands the lease back with the published addresses and the
// architecture, or revokes the row when the backend fails.
func (m *manager) createRunning(ctx context.Context, tenantID string, lease heldLease,
	labels []labelRow,
) (sandbox.Sandbox, error) {
	row := lease.Row()
	ensured, ensureErr := m.ensureResumed(ctx, lease)

	cleanup, cancel := m.cleanupContext(ctx)
	defer cancel()
	if ensureErr != nil {
		return m.createUndo(cleanup, tenantID, lease, labels, ensureErr)
	}

	releaseErr := lease.Release(cleanup, func(tx *gorm.DB, held *sandboxRow) error {
		return m.writeEnsured(tx, held, ensured)
	})
	if releaseErr == nil {
		m.calls.start(tenantID, row.ID)
	}
	text, err := encodeColumnList("published", ensured.Ports)
	if err != nil {
		return sandbox.Sandbox{}, errors.Join(err, releaseErr)
	}
	row.Published = &text
	if row.Arch == "" {
		row.Arch = ensured.Arch
	}
	out, err := row.view(labels)
	if err != nil {
		return sandbox.Sandbox{}, errors.Join(err, releaseErr)
	}
	switch {
	case errors.Is(releaseErr, sandbox.ErrSandboxBusy):
		return out, fmt.Errorf("%w: sandbox %s was taken over while it was created", sandbox.ErrSandboxBusy, row.ID)
	case releaseErr != nil:
		return out, fmt.Errorf("sandbox %s: handing back the lease after creating: %w", row.ID, releaseErr)
	}
	return out, nil
}

// createUndo turns the row of a failed create into a tombstone, returns its
// slot and asks the destroyer to remove what the backend may have made. A
// destroy that fails leaves the tombstone for reconciliation. When the
// tombstone cannot be written the sandbox is returned with the error.
func (m *manager) createUndo(cleanup context.Context, tenantID string, lease heldLease, labels []labelRow,
	ensureErr error,
) (sandbox.Sandbox, error) {
	row := lease.Row()
	releaseErr := lease.Release(cleanup, func(tx *gorm.DB, held *sandboxRow) error {
		err := m.updateSandbox(tx, tenantID, held.ID, map[string]any{
			"state":      rowStateDestroyed,
			"published":  nil,
			"updated_at": m.clock.Now().UnixMilli(),
		})
		if err != nil {
			return err
		}
		return m.slots.vacate(tx, tenantID)
	})
	if releaseErr != nil {
		out, err := row.view(labels)
		if err != nil {
			return sandbox.Sandbox{}, errors.Join(ensureErr, releaseErr, err)
		}
		return out, errors.Join(ensureErr, releaseErr)
	}
	_ = m.destroyer.destroy(cleanup, sandboxRef{TenantID: tenantID, ID: row.ID})
	return sandbox.Sandbox{}, ensureErr
}
