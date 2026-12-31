package sandbox

// The audit event type names. This capability does not publish these events
// and writes no audit row: the host emits them on the bus and the audit
// module's events configuration item names them.
const (
	EventSandboxCreated   = "sandbox.sandbox.created"
	EventSandboxDestroyed = "sandbox.sandbox.destroyed"
)

// The event type names of a sandbox's state changes. Unlike the audit event
// types above, sandbox.manager publishes these, only when the assembly has a
// transactional outbox. The payload is StateChanged.
const (
	EventStateSuspended = "sandbox.state.suspended"
	EventStateResumed   = "sandbox.state.resumed"
	EventStateDestroyed = "sandbox.state.destroyed"
)

// StateChanged is the payload of the three state events, decoded with
// event.DecodePayload; the tenant is event.Event.TenantID.
type StateChanged struct {
	SandboxID string `json:"sandbox_id"`
	// Reason is set only in EventStateSuspended.
	Reason SuspendReason `json:"reason,omitempty"`
}
