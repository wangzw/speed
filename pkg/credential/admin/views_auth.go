package admin

import (
	"slices"
	"time"

	"github.com/vislake/speed/pkg/credential"
)

// CredentialAdminAuthorizationView is one authorization session as the
// authorization routes show it. A member with no value is null.
type CredentialAdminAuthorizationView struct {
	_ struct{} `description:"One authorization session as the authorization routes report it. A member with no value is null."`

	// ID is the session's identifier.
	ID *string `json:"id" required:"true" nullable:"true" description:"The session's identifier, which is not a secret. Null in the answer of a completion."`
	// Status is the session's progress.
	Status string `json:"status" required:"true" enum:"pending,completed,failed" description:"The session's progress: pending, completed or failed."`
	// Flow is the session's authorization flow.
	Flow *string `json:"flow" required:"true" nullable:"true" description:"The authorization flow, code or device. Null in the answer of a completion."`
	// ExpiresAt is when the session expires.
	ExpiresAt *time.Time `json:"expires_at" required:"true" nullable:"true" description:"When the session expires, as an RFC 3339 instant in UTC. Null in the answer of a completion."`
	// URL is the address the user opens in the code flow.
	URL *string `json:"url" required:"true" nullable:"true" description:"The address for the user to open in the code flow. Present only in the answer of a begin of the code flow, null everywhere else."`
	// State is what the provider's callback brings back.
	State *string `json:"state" required:"true" nullable:"true" description:"The state the provider's callback will bring back in the code flow. Present only in the answer of a begin of the code flow, null everywhere else."`
	// UserCode is the code the user enters in the device flow.
	UserCode *string `json:"user_code" required:"true" nullable:"true" description:"The code the user enters at verification_url in the device flow. Null for the code flow."`
	// VerificationURL is where the user enters the code in the device flow.
	VerificationURL *string `json:"verification_url" required:"true" nullable:"true" description:"The address where the user enters user_code in the device flow. Null for the code flow."`
	// Interval is the least time between two polls, in seconds.
	Interval *int64 `json:"interval" required:"true" nullable:"true" description:"The least number of seconds to wait between two polls in the device flow. Null for the code flow."`
	// Credential is the credential a completed session obtained.
	Credential *CredentialAdminCredentialView `json:"credential" required:"true" nullable:"true" description:"The credential the authorization obtained, once it has completed. Null otherwise, and when the credential no longer exists."`
	// Reason is the classified cause of a failed session.
	Reason *string `json:"reason" required:"true" nullable:"true" description:"The classified cause of a failed session: denied, rejected, expired, name-taken, quota-exceeded, account-changed, conflict or not-found. Null otherwise, and for a cause outside these."`
}

// authReasons are the classified causes a failed session may name; any other
// cause is not shown.
var authReasons = []string{
	"denied", "rejected", "expired", "name-taken", "quota-exceeded", "account-changed", "conflict", "not-found",
}

const reasonDenied = "denied"

func knownReason(reason string) string {
	if slices.Contains(authReasons, reason) {
		return reason
	}
	return ""
}

// beginViewOf is the answer of a begin: the only view that carries the
// session's state and url.
func beginViewOf(s credential.AuthSession) CredentialAdminAuthorizationView {
	view := sessionViewOf(s, nil)
	if s.Flow == credential.FlowCode {
		view.URL = nullableText(s.URL)
		view.State = nullableText(s.State)
	}
	return view
}

// sessionViewOf is the view of a session read after its begin; obtained is
// the view of the credential a completed session obtained, or nil.
func sessionViewOf(s credential.AuthSession, obtained *CredentialAdminCredentialView) CredentialAdminAuthorizationView {
	view := CredentialAdminAuthorizationView{
		ID:         nullableText(s.ID),
		Status:     string(s.Status),
		Flow:       nullableText(string(s.Flow)),
		ExpiresAt:  utcOrNull(nonZeroTime(s.ExpiresAt)),
		Credential: obtained,
	}
	if s.Flow == credential.FlowDevice {
		view.UserCode = nullableText(s.UserCode)
		view.VerificationURL = nullableText(s.VerificationURL)
		view.Interval = intervalSeconds(s.Interval)
	}
	if s.Status == credential.AuthFailed {
		view.Reason = nullableText(knownReason(s.Reason))
	}
	return view
}

// pendingViewOf is the answer of a poll the provider has not completed yet.
// session is the session read after the poll, or nil when it could not be
// read.
func pendingViewOf(session *credential.AuthSession) CredentialAdminAuthorizationView {
	if session == nil {
		return CredentialAdminAuthorizationView{Status: string(credential.AuthPending)}
	}
	view := sessionViewOf(*session, nil)
	view.Status = string(credential.AuthPending)
	view.Reason = nil
	return view
}

// completedViewOf is the answer of a completion, which knows the credential
// and nothing else of the session.
func completedViewOf(obtained credential.Credential) CredentialAdminAuthorizationView {
	view := credentialViewOf(obtained)
	return CredentialAdminAuthorizationView{Status: string(credential.AuthCompleted), Credential: &view}
}

// intervalSeconds rounds d up to whole seconds, so that a client waiting it
// never polls early.
func intervalSeconds(d time.Duration) *int64 {
	if d <= 0 {
		return nil
	}
	seconds := int64((d + time.Second - 1) / time.Second)
	return &seconds
}

func nonZeroTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
