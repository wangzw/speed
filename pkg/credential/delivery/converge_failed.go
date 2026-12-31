package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/tenant"
)

// failurePublishTimeout bounds the publication of the failure events of one
// transaction on the bus.
const failurePublishTimeout = 5 * time.Second

// errNoChannel describes a helper row deferred because the carrier gave no
// usable helper channel.
var errNoChannel = errors.New("the carrier gave no usable helper channel")

// reportFunc reports the failure of the item at path in the transaction it was
// given with.
type reportFunc func(path string) error

// itemPath is the path of the plan item the delivery row of class at path
// belongs to: a conf file belongs to the helper item whose Path it extends.
func itemPath(class, path string) string {
	if class == classConf {
		return strings.TrimSuffix(path, confSuffix)
	}
	return path
}

// reporting runs fn inside the lease with a report function. With an outbox in
// the assembly, report stages the failure event in fn's transaction; otherwise,
// with a bus, the event is published once the transaction commits, and a
// publication that fails is only logged. Without either, report does nothing.
func (e *convergeEngine) reporting(ctx context.Context, c *convergence, fn func(tx *gorm.DB, report reportFunc) error) error {
	var after []DeliveryFailed
	err := e.inLease(ctx, c, func(tx *gorm.DB) error {
		after = after[:0]
		return fn(tx, func(path string) error {
			failure := DeliveryFailed{Kind: c.env.Kind, EnvironmentID: c.env.ID, Path: path}
			switch {
			case e.d.outbox != nil:
				if err := e.d.outbox.Stage(tx, failureEvent(c, failure)); err != nil {
					return fmt.Errorf("credential.delivery: staging the failure of %s in %s:%s: %w", path, c.env.Kind, c.env.ID, err)
				}
			case e.d.bus != nil:
				after = append(after, failure)
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	e.publish(ctx, c, after)
	return nil
}

func failureEvent(c *convergence, failure DeliveryFailed) event.Event {
	return event.Event{Type: EventDeliveryFailed, TenantID: c.tenantID, Payload: failure}
}

// publish publishes the failures on the bus.
func (e *convergeEngine) publish(ctx context.Context, c *convergence, failures []DeliveryFailed) {
	if len(failures) == 0 {
		return
	}
	publishCtx, cancel := clock.WithTimeout(context.WithoutCancel(ctx), e.d.clock, failurePublishTimeout)
	defer cancel()
	for _, failure := range failures {
		if err := e.d.bus.Publish(publishCtx, failureEvent(c, failure)); err != nil {
			e.d.logger.WarnContext(ctx, "credential.delivery: the delivery failure could not be published",
				slog.String("kind", failure.Kind),
				slog.String("environment_id", failure.EnvironmentID),
				slog.String("path", failure.Path),
				slog.String("cause", err.Error()))
		}
	}
}

// failRow records that have could not be written: it is no longer being
// written, its content is uncertain and its reason is write-failed. The
// failure is reported unless it already was since have was last delivered.
func (e *convergeEngine) failRow(ctx context.Context, c *convergence, have deliveryRow) error {
	return e.reporting(ctx, c, func(tx *gorm.DB, report reportFunc) error {
		values := map[string]any{"writing": false, "uncertain": true, "reason": reasonWriteFailed}
		if !have.FailureNotified {
			if err := report(itemPath(have.Class, have.Path)); err != nil {
				return err
			}
			values["failure_notified"] = true
		}
		return e.updateRow(tx, c, have, values)
	})
}

// failDir records that dir, the i-th directory of c's plan row, could not be
// placed. The failure is reported unless it already was since dir was last
// placed.
func (e *convergeEngine) failDir(ctx context.Context, c *convergence, i int, dir dirRecord) error {
	return e.reporting(ctx, c, func(tx *gorm.DB, report reportFunc) error {
		dir.Reason = reasonPlaceFailed
		if !dir.Notified {
			if err := report(dir.Target); err != nil {
				return err
			}
			dir.Notified = true
		}
		return e.writeDir(tx, c, i, dir)
	})
}

// reportDeferred counts as failed every helper row step 3 deferred with reason
// write-failed and reports each unless it already was since it was last
// delivered. A row the table does not hold yet is inserted, holding nothing,
// so that the report is remembered.
func (e *convergeEngine) reportDeferred(ctx context.Context, c *convergence, rows []deliveryRow, st *writeState) error {
	existing := make(map[rowKey]deliveryRow, len(rows))
	for _, r := range rows {
		existing[rowKey{r.Class, r.Path}] = r
	}
	for _, want := range c.desired {
		if !want.deferred || want.reason != reasonWriteFailed {
			continue
		}
		e.d.recordDelivery(ctx, c.env.Kind, string(formHelper), outcomeFailed)
		e.logWriteFailed(ctx, c, want.path, errNoChannel)
		st.fail(fmt.Errorf("%s %s: %w", want.class, want.path, errNoChannel))
		have, ok := existing[rowKey{want.class, want.path}]
		if ok && have.FailureNotified {
			continue
		}
		if err := e.reporting(ctx, c, func(tx *gorm.DB, report reportFunc) error {
			if err := report(itemPath(want.class, want.path)); err != nil {
				return err
			}
			if ok {
				return e.updateRow(tx, c, have, map[string]any{"failure_notified": true})
			}
			if err := tx.Create(&deliveryRow{
				TenantID: tenant.ID(c.tenantID), Kind: c.env.Kind, ID: c.env.ID, Class: want.class, Path: want.path,
				Socket: want.socket, Reason: reasonWriteFailed, FailureNotified: true,
			}).Error; err != nil {
				return fmt.Errorf("credential.delivery: recording %s %s of %s:%s: %w", want.class, want.path, c.env.Kind, c.env.ID, err)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
