package delivery

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/vislake/speed/pkg/audit"
)

// The audit action this module writes, and the outcome it declares for itself.
// success and failed are the general outcomes the audit module declares.
const (
	auditHelperAnswered = "credential.delivery.helper.answered"
	auditNoCredential   = "no-credential" //nolint:gosec // G101: an audit outcome name, not a credential.
)

// The detail keys of an answer's audit row. None of them is in the audit
// module's set of masked keys, which is why the aliases are not under
// "credential".
const (
	auditPathKey     = "path"
	auditProtocolKey = "protocol"
	auditAliasesKey  = "aliases"
	auditHostKey     = "host"
	auditReasonKey   = "reason"
)

// vocabulary declares the audit action and the outcome of this module.
func vocabulary() audit.Vocabulary {
	return audit.Vocabulary{
		Actions: []audit.ActionTerm{{
			Name:     auditHelperAnswered,
			TitleKey: auditHelperAnswered + ".title",
		}},
		Outcomes: []audit.OutcomeTerm{{
			Name:     auditNoCredential,
			TitleKey: "credential.delivery.outcome." + auditNoCredential,
			Kind:     audit.OutcomeKindOther,
		}},
	}
}

// answerAuditor implements answerAudit over the audit capability.
type answerAuditor struct{ d *deliverer }

func newAnswerAudit(d *deliverer) answerAudit { return answerAuditor{d: d} }

// record writes one row for an answer, none when the assembly has no audit
// capability. The row carries paths, names and the request's host, never a
// value or an answer. The subject is whatever ctx carries: a call from a
// carrier has no identity. A row that cannot be written is logged and never
// fails the answer.
func (a answerAuditor) record(ctx context.Context, env Environment, rec answerRecord) {
	d := a.d
	if d.audit == nil {
		return
	}
	detail := map[string]string{
		auditPathKey:     rec.Path,
		auditProtocolKey: rec.Protocol,
	}
	if len(rec.Aliases) > 0 {
		aliases := slices.Clone(rec.Aliases)
		slices.Sort(aliases)
		detail[auditAliasesKey] = strings.Join(aliases, ",")
	}
	if rec.Host != "" {
		detail[auditHostKey] = rec.Host
	}
	if rec.Reason != "" {
		detail[auditReasonKey] = rec.Reason
	}
	err := d.audit.Record(context.WithoutCancel(ctx), audit.Entry{
		Action:  auditHelperAnswered,
		Object:  env.Kind + ":" + env.ID,
		Outcome: auditOutcome(rec.Result),
		Detail:  detail,
	})
	if err != nil {
		d.logger.Error("credential.delivery: an audit row could not be written",
			slog.String("kind", env.Kind),
			slog.String("environment_id", env.ID),
			slog.String("cause", err.Error()))
	}
}

// auditOutcome maps how an answer ended to the outcome of its audit row.
func auditOutcome(r answerResult) string {
	switch r {
	case answerGiven:
		return audit.OutcomeSuccess
	case answerNone:
		return auditNoCredential
	default:
		return audit.OutcomeFailed
	}
}
