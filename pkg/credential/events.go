package credential

import "time"

// Each constant names a payload struct beside it, decoded with
// event.DecodePayload; the tenant is in the envelope, Event.TenantID. The
// payloads carry identifiers and classified reasons, never a secret.
//
//nolint:gosec // G101 reads "Credential" in the names; the values are event type names.
const (
	EventCredentialChanged     = "credential.credential.changed"
	EventCredentialInvalidated = "credential.credential.invalidated"
	EventCredentialExpiring    = "credential.credential.expiring"
	EventCredentialWithdrawn   = "credential.credential.withdrawn"
	EventRenewalFailed         = "credential.renewal.failed"
	EventAccountChanged        = "credential.account.changed"
)

// CredentialChanged is the payload of EventCredentialChanged.
type CredentialChanged struct {
	CredentialID string `json:"credential_id"`
	// Version is the new version of the original.
	Version int64 `json:"version"`
	// Holders are the holders that use the credential.
	Holders []Holder `json:"holders"`
}

// CredentialInvalidated is the payload of EventCredentialInvalidated.
type CredentialInvalidated struct {
	CredentialID string `json:"credential_id"`
	// Reason is rejected, logged-out or expired.
	Reason string `json:"reason"`
}

// CredentialExpiring is the payload of EventCredentialExpiring.
type CredentialExpiring struct {
	CredentialID string `json:"credential_id"`
	// Deadline is the deadline of the original.
	Deadline time.Time `json:"deadline"`
}

// CredentialWithdrawn is the payload of EventCredentialWithdrawn.
type CredentialWithdrawn struct {
	CredentialID string `json:"credential_id"`
	// Reason is disabled or deleted.
	Reason string `json:"reason"`
	// Holders are the affected holders.
	Holders []Holder `json:"holders"`
}

// RenewalFailed is the payload of EventRenewalFailed.
type RenewalFailed struct {
	CredentialID string `json:"credential_id"`
	// Holders are the holders that use the value that could not be renewed.
	Holders []Holder `json:"holders"`
}

// AccountChanged is the payload of EventAccountChanged.
type AccountChanged struct {
	CredentialID string `json:"credential_id"`
}
