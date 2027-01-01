package manager

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/vislake/speed/pkg/sandbox"
)

// A dashboard or an alert rule written against one of these names stops
// matching when it changes, so they are fixed here.
const (
	meterName = "sandbox"

	operationsInstrument        = "sandbox.operations"
	commandsFinishedInstrument  = "sandbox.commands.finished"
	runtimeDurationInstrument   = "sandbox.runtime.duration"
	reconcileDurationInstrument = "sandbox.reconcile.duration"
	reconcileActionsInstrument  = "sandbox.reconcile.actions"

	operationAttribute = "operation"
	outcomeAttribute   = "outcome"
)

// The outcome values that are not a sentinel's Go identifier.
const (
	outcomeOK       = "ok"
	outcomeCanceled = "canceled"
	outcomeInternal = "internal"
)

// instruments are the synchronous instruments of the sandbox meter. The
// sandbox.sandboxes observable gauge is registered by reconciliation.
type instruments struct {
	operations        metric.Int64Counter
	commandsFinished  metric.Int64Counter
	runtimeDuration   metric.Float64Histogram
	reconcileDuration metric.Float64Histogram
	reconcileActions  metric.Int64Counter
}

func newInstruments(meter metric.Meter) (instruments, error) {
	var in instruments
	var err error
	if in.operations, err = meter.Int64Counter(operationsInstrument,
		metric.WithUnit("{operation}"),
		metric.WithDescription("Calls of the Sandboxes methods, by method and outcome")); err != nil {
		return instruments{}, fmt.Errorf("creating the %s counter: %w", operationsInstrument, err)
	}
	if in.commandsFinished, err = meter.Int64Counter(commandsFinishedInstrument,
		metric.WithUnit("{command}"),
		metric.WithDescription("Commands recorded as finished, by reason")); err != nil {
		return instruments{}, fmt.Errorf("creating the %s counter: %w", commandsFinishedInstrument, err)
	}
	if in.runtimeDuration, err = meter.Float64Histogram(runtimeDurationInstrument,
		metric.WithUnit("s"),
		metric.WithDescription("How long one backend call took, by operation and outcome")); err != nil {
		return instruments{}, fmt.Errorf("creating the %s histogram: %w", runtimeDurationInstrument, err)
	}
	if in.reconcileDuration, err = meter.Float64Histogram(reconcileDurationInstrument,
		metric.WithUnit("s"),
		metric.WithDescription("How long one reconciliation round took")); err != nil {
		return instruments{}, fmt.Errorf("creating the %s histogram: %w", reconcileDurationInstrument, err)
	}
	if in.reconcileActions, err = meter.Int64Counter(reconcileActionsInstrument,
		metric.WithUnit("{action}"),
		metric.WithDescription("Actions reconciliation took, by kind")); err != nil {
		return instruments{}, fmt.Errorf("creating the %s counter: %w", reconcileActionsInstrument, err)
	}
	return in, nil
}

// sentinelOutcomes pairs each sentinel with its Go identifier, in the order
// outcomeOf tries them.
var sentinelOutcomes = []struct {
	err  error
	name string
}{
	{sandbox.ErrSandboxNotFound, "ErrSandboxNotFound"},
	{sandbox.ErrCommandNotFound, "ErrCommandNotFound"},
	{sandbox.ErrStateConflict, "ErrStateConflict"},
	{sandbox.ErrCommandsRunning, "ErrCommandsRunning"},
	{sandbox.ErrSandboxBusy, "ErrSandboxBusy"},
	{sandbox.ErrIdempotencyConflict, "ErrIdempotencyConflict"},
	{sandbox.ErrQuotaExceeded, "ErrQuotaExceeded"},
	{sandbox.ErrCapacityExceeded, "ErrCapacityExceeded"},
	{sandbox.ErrImageNotAllowed, "ErrImageNotAllowed"},
	{sandbox.ErrImageUnusable, "ErrImageUnusable"},
	{sandbox.ErrMountNotAllowed, "ErrMountNotAllowed"},
	{sandbox.ErrInvalidRequest, "ErrInvalidRequest"},
	{sandbox.ErrFileNotFound, "ErrFileNotFound"},
	{sandbox.ErrSupervisorUnavailable, "ErrSupervisorUnavailable"},
	{sandbox.ErrRuntimeUnavailable, "ErrRuntimeUnavailable"},
	{sandbox.ErrInvalidConfig, "ErrInvalidConfig"},
}

// outcomeOf returns the outcome attribute of err: ok for nil, canceled when
// the error carries an ended context, the Go identifier of a sentinel it
// wraps, and internal otherwise. An error that matches several takes the first
// in that order, so a backend call cut short by its ctx counts as canceled
// even when it also wraps ErrRuntimeUnavailable; among sentinels the order is
// the declaration order of the root package.
func outcomeOf(err error) string {
	if err == nil {
		return outcomeOK
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return outcomeCanceled
	}
	for _, s := range sentinelOutcomes {
		if errors.Is(err, s.err) {
			return s.name
		}
	}
	return outcomeInternal
}

// recordOperation counts one call of the Sandboxes or Pinger method named method.
func (m *manager) recordOperation(ctx context.Context, method string, err error) {
	m.inst.operations.Add(ctx, 1, metric.WithAttributes(
		attribute.String(operationAttribute, method),
		attribute.String(outcomeAttribute, outcomeOf(err))))
}

// reasonAttribute is the attribute sandbox.commands.finished carries.
const reasonAttribute = "reason"

// recordCommandsFinished adds n finished commands that ended for reason. Every
// path that finishes commands records through it; none adds to the instrument
// directly. It records nothing when n is zero.
func (m *manager) recordCommandsFinished(ctx context.Context, reason sandbox.Reason, n int64) {
	if n == 0 {
		return
	}
	m.inst.commandsFinished.Add(ctx, n, metric.WithAttributes(
		attribute.String(reasonAttribute, string(reason))))
}

// recordRuntime records the seconds one backend call took, from start to the
// clock's present reading. op is ensure, release, remove, exec, observe or ping.
func (m *manager) recordRuntime(ctx context.Context, op string, start time.Time, err error) {
	m.inst.runtimeDuration.Record(ctx, m.clock.Now().Sub(start).Seconds(), metric.WithAttributes(
		attribute.String(operationAttribute, op),
		attribute.String(outcomeAttribute, outcomeOf(err))))
}
