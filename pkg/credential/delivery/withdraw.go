package delivery

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/tenant"
)

// Withdraw marks env's plan withdrawn, empties the desired digest of every
// delivery row and removes what the rows record from the environment in
// removalOrder, deleting each row once its thing is gone. A row under which
// nothing was ever written is deleted without reaching the carrier, so nothing
// this module did not write is removed. It enters the tenant whatever the
// tenant's status, touches neither the uses nor the directories, and answers
// nil only when every row is gone. A row the carrier cannot remove now stays,
// and so does the conf file of a helper program that stays; the error wraps
// the cause, so the call can be repeated.
func (d *deliverer) Withdraw(ctx context.Context, env Environment) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	if ctx, err = d.catalog.EnterRegistered(ctx, tenant.ID(tenantID)); err != nil {
		return fmt.Errorf("credential.delivery: entering tenant %q: %w", tenantID, err)
	}
	carrier, ok := d.carriers.carrier(env.Kind)
	if !ok {
		return fmt.Errorf("%w: no carrier of kind %q is registered", ErrUnsupported, env.Kind)
	}
	_, _, found, err := d.readPlan(d.db.WithContext(ctx), tenantID, env)
	if err != nil || !found {
		return err
	}

	lease, err := d.leases.acquire(ctx, env, true)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("credential.delivery: taking the lease of %s:%s: %w", env.Kind, env.ID, err)
	}
	err = d.withdrawInLease(lease, carrier, tenantID, env)
	if releaseErr := lease.release(ctx); releaseErr != nil {
		d.logger.WarnContext(ctx, "credential.delivery: the environment lease could not be released",
			slog.String("kind", env.Kind), slog.String("environment_id", env.ID), slog.String("cause", releaseErr.Error()))
	}
	return err
}

// withdrawInLease does the part of Withdraw that holds the lease. Every write
// checks the lease first and an error wrapping errLeaseLost gives up.
func (d *deliverer) withdrawInLease(lease heldLease, carrier Carrier, tenantID string, env Environment) error {
	ctx := lease.leaseContext()
	owner := env.Kind + ":" + env.ID
	match := "tenant_id = ? AND kind = ? AND id = ?"

	var rows []deliveryRow
	err := d.withdrawWrite(ctx, lease, func(tx *gorm.DB) error {
		marked := tx.Model(&planRow{}).Where(match, tenantID, env.Kind, env.ID).Update("withdrawn", true)
		if marked.Error != nil {
			return fmt.Errorf("credential.delivery: marking the plan of %s withdrawn: %w", owner, marked.Error)
		}
		if marked.RowsAffected != 1 {
			return fmt.Errorf("credential.delivery: marking the plan of %s withdrawn: %d rows matched, want 1", owner, marked.RowsAffected)
		}
		if emptied := tx.Model(&deliveryRow{}).Where(match, tenantID, env.Kind, env.ID).
			Update("desired_digest", ""); emptied.Error != nil {
			return fmt.Errorf("credential.delivery: emptying the desired content of %s: %w", owner, emptied.Error)
		}
		if found := tx.Where(match, tenantID, env.Kind, env.ID).Find(&rows); found.Error != nil {
			return fmt.Errorf("credential.delivery: reading the deliveries of %s: %w", owner, found.Error)
		}
		return nil
	})
	if err != nil {
		return err
	}
	slices.SortFunc(rows, func(a, b deliveryRow) int {
		return cmp.Or(
			cmp.Compare(removalStage(a.Class), removalStage(b.Class)),
			cmp.Compare(a.Path, b.Path),
		)
	})

	var remaining []error
	heldConfs := map[string]bool{}
	for _, r := range rows {
		var removeErr error
		switch {
		case r.Class == classConf && heldConfs[r.Path]:
			remaining = append(remaining, fmt.Errorf("keeping the conf %q while its helper program stays", r.Path))
			continue
		case !mayHoldContent(r):
		case r.Class == classSocket:
			removeErr = carrier.RemoveSocket(ctx, env.ID, HelperTarget{Path: r.Path, Socket: r.Socket})
		default:
			removeErr = carrier.RemoveFile(ctx, env.ID, r.Path)
		}
		if removeErr != nil && !errors.Is(removeErr, ErrGone) {
			remaining = append(remaining, fmt.Errorf("removing the %s %q: %w", r.Class, r.Path, removeErr))
			if r.Class == classHelper {
				heldConfs[r.Path+confSuffix] = true
			}
			continue
		}
		err = d.withdrawWrite(ctx, lease, func(tx *gorm.DB) error {
			deleted := tx.Where(match+" AND class = ? AND path = ?", tenantID, env.Kind, env.ID, r.Class, r.Path).
				Delete(&deliveryRow{})
			if deleted.Error != nil {
				return fmt.Errorf("credential.delivery: deleting the %s row %q of %s: %w", r.Class, r.Path, owner, deleted.Error)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if len(remaining) > 0 {
		return fmt.Errorf("credential.delivery: withdrawing %s: %d of %d items remain: %w",
			owner, len(remaining), len(rows), errors.Join(remaining...))
	}
	return nil
}

// mayHoldContent reports whether the thing r records may be in the
// environment: something was written, a write is under way, or the outcome of
// a write is not known. Only such a row is removed through the carrier.
func mayHoldContent(r deliveryRow) bool {
	return r.WrittenDigest != "" || r.Writing || r.Uncertain
}

// removalOrder is the order in which Withdraw and step 5 of a convergence
// remove things by the class of their rows. A helper program goes before its
// conf file, so a call never finds the program without it.
var removalOrder = []string{classSocket, classHelper, classConf, classFile}

// removalStage is the position of class in removalOrder.
func removalStage(class string) int {
	return slices.Index(removalOrder, class)
}

// withdrawWrite runs write in a transaction whose first statement checks the
// lease. A write the lease no longer covers answers an error wrapping
// errLeaseLost.
func (d *deliverer) withdrawWrite(ctx context.Context, lease heldLease, write func(tx *gorm.DB) error) error {
	err := d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if checkErr := lease.check(tx); checkErr != nil {
			return fmt.Errorf("credential.delivery: withdrawing: %w", checkErr)
		}
		return write(tx)
	})
	if err != nil && !errors.Is(err, errLeaseLost) && ctx.Err() != nil {
		return fmt.Errorf("%w: %w", errLeaseLost, err)
	}
	return err
}
