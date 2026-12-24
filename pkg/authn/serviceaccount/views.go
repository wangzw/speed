package serviceaccount

import "time"

// AuthnServiceAccount is one service account as the management routes show it.
type AuthnServiceAccount struct {
	_ struct{} `description:"One service account as the management routes show it."`

	ID          string    `json:"id" required:"true" description:"The account's opaque identifier: 1 to 64 bytes from [A-Za-z0-9._-], case-sensitive."`
	Tenant      string    `json:"tenant" required:"true" description:"The name of the tenant that owns the account, resolved through the optional tenant name resolver; empty when no resolver is assembled or it names no tenant. The internal tenant identifier never appears."`
	DisplayName string    `json:"display_name" required:"true" description:"The account's display name, at most 100 characters and not used for any decision."`
	Status      string    `json:"status" required:"true" enum:"active,disabled" description:"active or disabled; the account's secrets authenticate by token exchange or direct presentation only while it is active."`
	CreatedAt   time.Time `json:"created_at" required:"true" description:"When the account was created, as an RFC 3339 instant in UTC."`
}

// AuthnServiceAccountPage is one page of service accounts and the cursor of the
// next page.
type AuthnServiceAccountPage struct {
	_ struct{} `description:"One page of service accounts and the cursor of the next page."`

	Entries    []AuthnServiceAccount `json:"entries" required:"true" description:"The service accounts on this page, in ascending account-identifier order."`
	NextCursor string                `json:"next_cursor" required:"true" description:"The cursor of the next page, empty on the last page"`
}

// AuthnServiceAccountSecret is one service secret as the listing shows it. It
// never carries the secret value.
type AuthnServiceAccountSecret struct {
	_ struct{} `description:"One service secret as the listing shows it: identifier, label, issuer, instants, expiry and status, never the secret value."`

	ID               string     `json:"id" required:"true" description:"The secret's identifier, not the secret value."`
	Label            string     `json:"label" required:"true" description:"The label given to the secret when it was issued."`
	IssuedByName     string     `json:"issued_by_name,omitempty" description:"The display name of the account that issued the secret. Absent when the secret was issued through the Go interface with no issuer, the account no longer exists, or the account read fails."`
	IssuedByUsername string     `json:"issued_by_username,omitempty" description:"The username of the account that issued the secret. Absent when the secret was issued through the Go interface with no issuer, the account no longer exists, the account has no username, or the account read fails."`
	CreatedAt        time.Time  `json:"created_at" required:"true" description:"When the secret was issued, as an RFC 3339 instant in UTC."`
	ExpiresAt        *time.Time `json:"expires_at" nullable:"true" required:"true" description:"When the secret expires, as an RFC 3339 instant in UTC; null when it never expires."`
	LastUsedAt       *time.Time `json:"last_used_at" nullable:"true" required:"true" description:"When the secret was last used, as an RFC 3339 instant in UTC; null when it was never used."`
	Status           string     `json:"status" required:"true" enum:"active,expired,revoked" description:"The status judged by the server at the current instant: revoked takes precedence over expired, and expired over active."`
}

// AuthnServiceAccountSecretList is the service secrets of one service account.
type AuthnServiceAccountSecretList struct {
	_ struct{} `description:"The service secrets of one service account."`

	Entries []AuthnServiceAccountSecret `json:"entries" required:"true" description:"The account's service secrets; the empty array when it has none."`
}

// AuthnServiceAccountSecretIssued is a freshly issued service secret. The
// secret value appears in this answer only.
type AuthnServiceAccountSecretIssued struct {
	_ struct{} `description:"A freshly issued service secret. The secret value appears in this answer only."`

	ID               string     `json:"id" required:"true" description:"The secret's identifier, not the secret value."`
	Label            string     `json:"label" required:"true" description:"The label given to the secret when it was issued."`
	IssuedByName     string     `json:"issued_by_name,omitempty" description:"The display name of the account that issued the secret. Absent when the secret was issued through the Go interface with no issuer, the account no longer exists, or the account read fails."`
	IssuedByUsername string     `json:"issued_by_username,omitempty" description:"The username of the account that issued the secret. Absent when the secret was issued through the Go interface with no issuer, the account no longer exists, the account has no username, or the account read fails."`
	CreatedAt        time.Time  `json:"created_at" required:"true" description:"When the secret was issued, as an RFC 3339 instant in UTC."`
	ExpiresAt        *time.Time `json:"expires_at" nullable:"true" required:"true" description:"When the secret expires, as an RFC 3339 instant in UTC; null when it never expires."`
	LastUsedAt       *time.Time `json:"last_used_at" nullable:"true" required:"true" description:"When the secret was last used, as an RFC 3339 instant in UTC; null when it was never used."`
	Status           string     `json:"status" required:"true" enum:"active,expired,revoked" description:"The status judged by the server at the current instant: revoked takes precedence over expired, and expired over active."`
	Secret           string     `json:"secret" required:"true" description:"The secret itself, handed out once and never again."`
}
