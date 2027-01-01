package manager

import (
	"context"
	"errors"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/credential"
)

// The outcomes of a signature, as the audit row's result and the outcome label
// of the credential.signatures counter.
const (
	signingOutcomeOK          = "ok"
	signingOutcomeUnavailable = "unavailable"
	signingOutcomeUnknownKey  = "unknown-key"
	signingOutcomeUpstream    = "upstream"
	signingOutcomeFailed      = "failed"
)

// The detail keys of a signature's audit row besides auditCredentialIDKey. The
// audit module masks the value of "credential" and of the other keys of its
// closed set and reserves "session" and "impersonation_scope", so none of
// these is one of them.
const (
	signingDetailHolderKind         = "holder_kind"
	signingDetailHolderID           = "holder_id"
	signingDetailKeyFingerprint     = "key_fingerprint"
	signingDetailHostKeyFingerprint = "host_key_fingerprint"
	signingDetailResult             = "result"
)

// signingOutcome classifies the error of a signature, nil being a success.
func signingOutcome(err error) string {
	switch {
	case err == nil:
		return signingOutcomeOK
	case errors.Is(err, credential.ErrUnavailable):
		return signingOutcomeUnavailable
	case errors.Is(err, credential.ErrUnknownKey):
		return signingOutcomeUnknownKey
	case errors.Is(err, credential.ErrUpstream):
		return signingOutcomeUpstream
	default:
		return signingOutcomeFailed
	}
}

// signingRecord counts one signature request of target's credential that ended
// with err and writes its audit row. It neither fails nor changes the result
// of the signature.
func (m *manager) signingRecord(ctx context.Context, target signingTarget, r credential.SignRequest, err error) {
	outcome := signingOutcome(err)
	m.recordSignature(ctx, target.row.Kind, outcome)
	detail := map[string]string{
		signingDetailHolderKind:     target.holder.Kind,
		signingDetailHolderID:       target.holder.ID,
		signingDetailKeyFingerprint: signingFingerprint(r.Key),
		signingDetailResult:         outcome,
	}
	if len(r.HostKey) > 0 {
		detail[signingDetailHostKeyFingerprint] = signingFingerprint(r.HostKey)
	}
	auditOutcome := audit.OutcomeSuccess
	if err != nil {
		auditOutcome = audit.OutcomeFailed
	}
	// Without a transaction writeAudit writes at once and answers no error.
	_ = m.writeAudit(ctx, nil, auditEntry{
		Action:       auditSignatureMade,
		Outcome:      auditOutcome,
		CredentialID: target.row.ID,
		Object:       target.holder.Kind + ":" + target.holder.ID,
		Detail:       detail,
	})
}
