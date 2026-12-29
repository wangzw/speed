package sandbox

// The audit event type names. This capability does not publish these events
// and writes no audit row: the host emits them on the bus and the audit
// module's events configuration item names them.
const (
	EventSandboxCreated   = "sandbox.sandbox.created"
	EventSandboxDestroyed = "sandbox.sandbox.destroyed"
)
