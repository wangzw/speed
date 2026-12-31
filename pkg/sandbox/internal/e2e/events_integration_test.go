//go:build integration

package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vislake/speed/pkg/core/coretest"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/sandbox"
)

const (
	journeyEventsTenant = "acme"
	// journeyEventsMarker is what the command a resumption event's look runs prints.
	journeyEventsMarker = "resumed-and-running"
	// journeyEventsNotFound is the look's report for a sandbox Get answers ErrSandboxNotFound for.
	journeyEventsNotFound = "not found"
	// journeyEventsLostWithin bounds how long reconciliation takes to judge a removed instance lost.
	journeyEventsLostWithin = 30 * journeyReconcileInterval
	// journeyEventsQuietInterval is a reconcile interval no round of which falls inside a case.
	journeyEventsQuietInterval = 24 * time.Hour
)

var errJourneyEventsRefused = errors.New("the journey's refusing subscriber refuses every event")

// journeyEventsRanCommand is the look's report for a command that ran to a clean exit.
var journeyEventsRanCommand = fmt.Sprintf("%s 0 %s", sandbox.ReasonExited, journeyEventsMarker)

// journeyEventsLook reports, on a suspension event, the sandbox's state; on a resumption event,
// how a command run in the sandbox ended; on a destruction event, whether Get still finds it.
func journeyEventsLook(ctx context.Context, s sandbox.Sandboxes, evt journeyStateEvent) string {
	switch evt.Type {
	case sandbox.EventStateResumed:
		return journeyEventsTryCommand(ctx, s, evt.Changed.SandboxID)
	case sandbox.EventStateDestroyed:
		_, err := s.Get(ctx, evt.Changed.SandboxID)
		switch {
		case errors.Is(err, sandbox.ErrSandboxNotFound):
			return journeyEventsNotFound
		case err != nil:
			return "error: " + err.Error()
		}
		return "found"
	}
	return journeyLookState(ctx, s, evt)
}

// journeyEventsTryCommand runs a command printing journeyEventsMarker in the sandbox and reports
// its reason, exit code and standard output, or the first error on the way.
func journeyEventsTryCommand(ctx context.Context, s sandbox.Sandboxes, sandboxID string) string {
	c, err := s.Run(ctx, sandboxID, sandbox.CommandSpec{Argv: []string{"echo", journeyEventsMarker}})
	if err != nil {
		return "error: running: " + err.Error()
	}
	r, err := s.Output(ctx, c.ID, sandbox.OutputQuery{Stream: sandbox.Stdout, Follow: true})
	if err != nil {
		return "error: opening the output: " + err.Error()
	}
	out, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		return "error: reading the output: " + err.Error()
	}
	for {
		got, err := s.Command(ctx, c.ID)
		if err != nil {
			return "error: querying the command: " + err.Error()
		}
		if got.State == sandbox.CommandFinished {
			return fmt.Sprintf("%s %d %s", got.Reason, got.ExitCode, strings.TrimSpace(string(out)))
		}
		select {
		case <-ctx.Done():
			return "error: waiting for the command: " + ctx.Err().Error()
		case <-time.After(journeyPollInterval):
		}
	}
}

// journeyEventsRefuse subscribes, in every registry opened on the bed from now on, a subscriber
// that refuses every event of eventType, and returns the count of events handed to it.
func journeyEventsRefuse(bed *journeyBed, eventType string) *atomic.Int64 {
	handed := &atomic.Int64{}
	bed.subscriptions = append(bed.subscriptions, journeySubscription{
		eventType: eventType,
		name:      "refusing",
		handler: func(journeyCapabilities) event.Handler {
			return func(context.Context, event.Event) error {
				handed.Add(1)
				return errJourneyEventsRefused
			}
		},
	})
	return handed
}

func journeyEventsSuspend(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string) {
	t.Helper()
	opCtx, cancel := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
	defer cancel()
	if err := s.Suspend(opCtx, sandboxID, sandbox.SuspendOptions{}); err != nil {
		t.Fatalf("suspending the sandbox %s: %v", sandboxID, err)
	}
}

func journeyEventsResume(t *testing.T, ctx context.Context, s sandbox.Sandboxes, sandboxID string) {
	t.Helper()
	opCtx, cancel := context.WithTimeout(ctx, coretest.Scale(5*time.Minute))
	defer cancel()
	if err := s.Resume(opCtx, sandboxID); err != nil {
		t.Fatalf("resuming the sandbox %s: %v", sandboxID, err)
	}
}

// journeyEventsRemoveInstance removes the sandbox's compute instance through the runtime, behind
// sandbox.manager's back.
func journeyEventsRemoveInstance(t *testing.T, ctx context.Context, rt sandbox.Runtime, sandboxID string) {
	t.Helper()
	opCtx, cancel := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
	defer cancel()
	if err := rt.Remove(opCtx, sandboxID); err != nil {
		t.Fatalf("removing the compute instance of %s behind the manager's back: %v", sandboxID, err)
	}
	if o, ok := journeyObserved(t, rt)[sandboxID]; ok && o.Running {
		t.Fatalf("the runtime still reports the compute instance of %s running after Remove", sandboxID)
	}
}

// journeyEventsCheck fails the test unless got is an event of eventType under journeyEventsTenant
// carrying want, whose look reported look.
func journeyEventsCheck(t *testing.T, got journeyStateEvent, eventType string, want sandbox.StateChanged, look string) {
	t.Helper()
	if got.Type != eventType || got.TenantID != journeyEventsTenant || got.Changed != want {
		t.Errorf("the state event is %+v, want %s under %s with %+v", got, eventType, journeyEventsTenant, want)
	}
	if got.Look != look {
		t.Errorf("the sandbox looked %q when the %s event arrived, want %q", got.Look, got.Type, look)
	}
}

// journeyEventsTypes returns the types of events, in order.
func journeyEventsTypes(events []journeyStateEvent) []string {
	types := make([]string, len(events))
	for i, evt := range events {
		types[i] = evt.Type
	}
	return types
}

// TestStateEvents checks that suspending, resuming and destroying a sandbox each deliver one state
// event that arrives after the change has taken effect, that suspending a suspended sandbox
// delivers none, and that a subscriber refusing the suspension event changes no outcome.
func TestStateEvents(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		bed := newJourneyBed(t, e)
		bed.Outbox = true
		refused := journeyEventsRefuse(bed, sandbox.EventStateSuspended)
		// The bus writes the refusing subscriber's failure to the log, as
		// docs/design/modules/event/design-event.md has it report a subscriber failure.
		bed.ExpectedLogs = []journeyLogExpect{{
			Message: "event/memory: a subscriber failed; the publisher is not told",
			Fields:  map[string]any{"event": sandbox.EventStateSuspended, "name": "refusing", "err": errJourneyEventsRefused.Error()},
		}}
		events := bed.CollectStateEvents("state-events", journeyEventsLook)
		reg := bed.open(t)
		ctx := journeyTenant(t, reg, journeyEventsTenant)
		sbx := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("state-events"))

		journeyEventsSuspend(t, ctx, reg.Sandboxes, sbx.ID)
		if got := journeyGet(t, ctx, reg.Sandboxes, sbx.ID); got.State != sandbox.StateSuspended {
			t.Errorf("the sandbox is %s after Suspend, want %s", got.State, sandbox.StateSuspended)
		}
		journeyEventsCheck(t, events.Next(t, time.Minute), sandbox.EventStateSuspended,
			sandbox.StateChanged{SandboxID: sbx.ID, Reason: sandbox.SuspendRequested}, string(sandbox.StateSuspended))
		if refused.Load() == 0 {
			t.Errorf("the refusing subscriber was never handed the suspension event")
		}

		journeyEventsSuspend(t, ctx, reg.Sandboxes, sbx.ID)
		if got := journeyGet(t, ctx, reg.Sandboxes, sbx.ID); got.State != sandbox.StateSuspended {
			t.Errorf("the sandbox is %s after a second Suspend, want %s", got.State, sandbox.StateSuspended)
		}
		journeyEventsResume(t, ctx, reg.Sandboxes, sbx.ID)
		if got := journeyGet(t, ctx, reg.Sandboxes, sbx.ID); got.State != sandbox.StateRunning {
			t.Errorf("the sandbox is %s after Resume, want %s", got.State, sandbox.StateRunning)
		}
		journeyEventsCheck(t, events.Next(t, time.Minute), sandbox.EventStateResumed,
			sandbox.StateChanged{SandboxID: sbx.ID}, journeyEventsRanCommand)

		destroyCtx, cancelDestroy := context.WithTimeout(ctx, coretest.Scale(2*time.Minute))
		defer cancelDestroy()
		if err := reg.Sandboxes.Destroy(destroyCtx, sbx.ID); err != nil {
			t.Fatalf("destroying the sandbox: %v", err)
		}
		getCtx, cancelGet := context.WithTimeout(ctx, coretest.Scale(time.Minute))
		defer cancelGet()
		if _, err := reg.Sandboxes.Get(getCtx, sbx.ID); !errors.Is(err, sandbox.ErrSandboxNotFound) {
			t.Errorf("Get after Destroy answered %v, want %v", err, sandbox.ErrSandboxNotFound)
		}
		journeyEventsCheck(t, events.Next(t, time.Minute), sandbox.EventStateDestroyed,
			sandbox.StateChanged{SandboxID: sbx.ID}, journeyEventsNotFound)

		want := []string{sandbox.EventStateSuspended, sandbox.EventStateResumed, sandbox.EventStateDestroyed}
		if got := journeyEventsTypes(events.All()); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("the collector received the distinct events %q, want %q", got, want)
		}
	})
}

// TestStateEventOnInstanceLost checks the state events around a compute instance removed outside
// the system: a suspension event with reason instance-lost once reconciliation records it, and a
// resumption event, with no suspension event, when the sandbox is resumed before that.
func TestStateEventOnInstanceLost(t *testing.T) {
	t.Parallel()
	forEachJourneyEngine(t, func(t *testing.T, e journeyEngine) {
		t.Run("recorded-then-resumed", func(t *testing.T) {
			bed := newJourneyBed(t, e)
			bed.Outbox = true
			events := bed.CollectStateEvents("instance-lost", journeyEventsLook)
			reg := bed.open(t)
			ctx := journeyTenant(t, reg, journeyEventsTenant)
			sbx := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("instance-lost"))
			// Reconciliation finds the removed instance gone, a Warn in the log table of
			// docs/design/modules/design-sandbox.md.
			bed.ExpectedLogs = []journeyLogExpect{{
				Message: "sandbox.manager: the compute instance is gone, the sandbox is now suspended",
				Fields:  map[string]any{"sandbox_id": sbx.ID, "tenant_id": journeyEventsTenant},
			}}

			journeyEventsRemoveInstance(t, ctx, reg.Runtime, sbx.ID)
			journeyEventsCheck(t, events.Next(t, journeyEventsLostWithin), sandbox.EventStateSuspended,
				sandbox.StateChanged{SandboxID: sbx.ID, Reason: sandbox.SuspendInstanceLost}, string(sandbox.StateSuspended))

			journeyEventsResume(t, ctx, reg.Sandboxes, sbx.ID)
			journeyEventsCheck(t, events.Next(t, time.Minute), sandbox.EventStateResumed,
				sandbox.StateChanged{SandboxID: sbx.ID}, journeyEventsRanCommand)
			if o, ok := journeyObserved(t, reg.Runtime)[sbx.ID]; !ok || !o.Running {
				t.Errorf("the runtime reports no running compute instance of %s after Resume", sbx.ID)
			}
			want := []string{sandbox.EventStateSuspended, sandbox.EventStateResumed}
			if got := journeyEventsTypes(events.All()); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("the collector received the distinct events %q, want %q", got, want)
			}
		})

		t.Run("resumed-before-recorded", func(t *testing.T) {
			bed := newJourneyBed(t, e)
			bed.Outbox = true
			bed.ReconcileInterval = journeyEventsQuietInterval
			events := bed.CollectStateEvents("resumed-before-recorded", journeyEventsLook)
			reg := bed.open(t)
			ctx := journeyTenant(t, reg, journeyEventsTenant)
			sbx := journeyCreate(t, ctx, reg.Sandboxes, bed.declaration("resumed-before-recorded"))

			journeyEventsRemoveInstance(t, ctx, reg.Runtime, sbx.ID)
			if got := journeyGet(t, ctx, reg.Sandboxes, sbx.ID); got.State != sandbox.StateRunning {
				t.Fatalf("the sandbox is %s before Resume, want it still recorded %s", got.State, sandbox.StateRunning)
			}

			journeyEventsResume(t, ctx, reg.Sandboxes, sbx.ID)
			journeyEventsCheck(t, events.Next(t, time.Minute), sandbox.EventStateResumed,
				sandbox.StateChanged{SandboxID: sbx.ID}, journeyEventsRanCommand)
			if got := journeyEventsTypes(events.All()); len(got) != 1 {
				t.Errorf("the collector received the distinct events %q, want the resumption event alone", got)
			}
			if got := journeyGet(t, ctx, reg.Sandboxes, sbx.ID); got.State != sandbox.StateRunning {
				t.Errorf("the sandbox is %s at the end, want %s", got.State, sandbox.StateRunning)
			}
			if o, ok := journeyObserved(t, reg.Runtime)[sbx.ID]; !ok || !o.Running {
				t.Errorf("the runtime reports no running compute instance of %s after Resume", sbx.ID)
			}
		})
	})
}
