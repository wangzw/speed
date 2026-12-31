package delivery

// EventPlanApplied is the type name of the audit action the host records for
// an applied plan. This package does not record it.
const EventPlanApplied = "credential.plan.applied"

// EventDeliveryFailed is published by this module when a delivery fails. Its
// payload is a DeliveryFailed, decoded with event.DecodePayload; the tenant is
// in the envelope, Event.TenantID.
const EventDeliveryFailed = "credential.delivery.failed"

// DeliveryFailed is the payload of EventDeliveryFailed.
type DeliveryFailed struct {
	// Kind is the carrier kind.
	Kind          string `json:"kind"`
	EnvironmentID string `json:"environment_id"`
	// Path is the item's path, or the directory's Target.
	Path string `json:"path"`
}
