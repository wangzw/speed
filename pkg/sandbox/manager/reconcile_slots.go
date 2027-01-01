package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"gorm.io/gorm"
)

const (
	reconcileStepSlotsCorrected = "slots-corrected"
	reconcileSlotsMessage       = "sandbox.manager: a slot count did not match the running rows and was corrected"
	reconcileSlotsStopped       = "sandbox.manager: the slot counts were left unchecked because the module is stopping"
)

// correctSlots is step 11: after every disposition of the round, each recorded
// slot count is checked against the running rows. A scope without a row in
// sandbox_slots is left alone, because occupying creates it. A scope that fails
// does not keep the others from being checked; the failures are returned
// together. A cancelled round context means the module is stopping: the step is
// skipped, and what failed once the context was cancelled is logged at Debug
// instead of being returned. A passed deadline is not a stop: the step runs and
// its failure is returned.
func (r *reconcileRound) correctSlots(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil
	}
	err := r.checkSlotScopes(ctx)
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		r.m.logger.DebugContext(ctx, reconcileSlotsStopped, slog.String("cause", err.Error()))
		return nil
	}
	return err
}

func (r *reconcileRound) checkSlotScopes(ctx context.Context) error {
	var scopes []slotRow
	if err := r.m.db.WithContext(ctx).Order("scope").Find(&scopes).Error; err != nil {
		return fmt.Errorf("sandbox.manager: listing the slot counts: %w", err)
	}
	var errs []error
	for _, s := range scopes {
		if err := r.correctSlotScope(ctx, s.Scope); err != nil {
			errs = append(errs, fmt.Errorf("sandbox.manager: checking the slot count of scope %q: %w", s.Scope, err))
		}
	}
	return errors.Join(errs...)
}

// correctSlotScope checks one scope in its own transaction, which locks only
// that scope's row so the lock order of occupying (sandbox row, deployment,
// tenant) cannot form a cycle. The deployment scope, written as the empty
// string in the log line, counts every tenant's running rows.
func (r *reconcileRound) correctSlotScope(ctx context.Context, scope string) error {
	m := r.m
	var recorded, actual int64
	corrected := false
	err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Raw(`SELECT running FROM `+slotsTable+` WHERE scope = ?`+m.stmts.Lock, scope).Scan(&recorded)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		count := `SELECT COUNT(*) FROM ` + sandboxesTable + ` WHERE state = ?`
		args := []any{rowStateRunning}
		if scope != deploymentScope {
			count += ` AND tenant_id = ?`
			args = append(args, scope)
		}
		if err := tx.Raw(count, args...).Scan(&actual).Error; err != nil {
			return err
		}
		if actual == recorded {
			return nil
		}
		if err := tx.Exec(`UPDATE `+slotsTable+` SET running = ? WHERE scope = ?`, actual, scope).Error; err != nil {
			return err
		}
		corrected = true
		return nil
	})
	if err != nil {
		return err
	}
	if corrected {
		m.logger.WarnContext(ctx, reconcileSlotsMessage,
			slog.String("scope", scope),
			slog.Int64("recorded", recorded),
			slog.Int64("actual", actual))
		r.did(ctx, reconcileStepSlotsCorrected, 1)
	}
	return nil
}
