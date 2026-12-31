package manager

import (
	"fmt"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/sandbox"
)

// stageStateEvent stages one state event for a sandbox in the transaction tx,
// so it is published when that transaction commits and never when it rolls
// back. It does nothing when the assembly has no outbox. A failure is
// returned wrapping the outbox's error and no sentinel; the caller must let
// it roll the transaction back and fail the operation.
//
// eventType is one of sandbox.EventStateSuspended, EventStateResumed and
// EventStateDestroyed. reason is carried by the suspended event only.
func (m *manager) stageStateEvent(tx *gorm.DB, tenantID, eventType, sandboxID string, reason sandbox.SuspendReason) error {
	if m.outbox == nil {
		return nil
	}
	payload := sandbox.StateChanged{SandboxID: sandboxID}
	if eventType == sandbox.EventStateSuspended {
		payload.Reason = reason
	}
	if err := m.outbox.Stage(tx, event.Event{Type: eventType, TenantID: tenantID, Payload: payload}); err != nil {
		return fmt.Errorf("sandbox %s: staging %s: %w", sandboxID, eventType, err)
	}
	return nil
}
