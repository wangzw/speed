package workload

import (
	"context"
	"log/slog"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
)

// The audit action of an exchange and the outcomes it records.
const (
	actionExchange = "authn.workload.exchange"

	outcomeSuccess  = audit.OutcomeSuccess
	outcomeIssuer   = "issuer"
	outcomeToken    = "token"
	outcomeRejected = "rejected"
	outcomeAccount  = "account"
)

// vocabulary declares the action and outcomes an exchange writes. The title of
// issuer lives in authn.sso, which declares it under the same key.
func vocabulary() audit.Vocabulary {
	return audit.Vocabulary{
		Actions: []audit.ActionTerm{
			{Name: actionExchange, TitleKey: actionExchange + ".title"},
		},
		Outcomes: []audit.OutcomeTerm{
			{Name: outcomeIssuer, TitleKey: "authn.sso.outcome.issuer", Kind: audit.OutcomeKindFailure},
			{Name: outcomeToken, TitleKey: ModuleName + ".outcome." + outcomeToken, Kind: audit.OutcomeKindFailure},
			{Name: outcomeRejected, TitleKey: ModuleName + ".outcome." + outcomeRejected, Kind: audit.OutcomeKindFailure},
			{Name: outcomeAccount, TitleKey: ModuleName + ".outcome." + outcomeAccount, Kind: audit.OutcomeKindFailure},
		},
	}
}

const (
	auditDetailIssuer  = "issuer"
	auditDetailSubject = "subject"
)

// record writes the exchange's audit row on a context detached from the request.
func (p *product) record(ctx context.Context, outcome string, workload *authn.Workload, account authn.AccountID) {
	if outcome == "" || p.audit == nil {
		return
	}
	entry := audit.Entry{
		Action:  actionExchange,
		Object:  audit.AccountObject(string(account)),
		Outcome: outcome,
	}
	if workload != nil {
		entry.Detail = map[string]string{
			auditDetailIssuer:  workload.Issuer,
			auditDetailSubject: workload.Subject,
		}
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	if err := p.audit.Record(writeCtx, entry); err != nil {
		p.logger.Error(diagnosticPrefix+ModuleName+": the audit row of a workload exchange could not be written",
			slog.String("cause", err.Error()))
	}
}
