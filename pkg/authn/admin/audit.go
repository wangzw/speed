package admin

import (
	"time"

	"github.com/google/uuid"

	"github.com/vislake/speed/pkg/audit"
)

const (
	actionAccountCreate    = "authn.account.create"
	actionAccountUpdate    = "authn.account.update"
	actionAccountDisable   = "authn.account.disable"
	actionAccountDelete    = "authn.account.delete"
	actionAccountAuthReset = "authn.account.password"
	actionMFAReset         = "authn.mfa.reset"
	actionSessionRevoke    = "authn.session.revoke"
	actionMembershipSet    = "authn.membership.set"
	actionMembershipRemove = "authn.membership.remove"
	actionIDPPut           = "authn.idp.put"
	actionIDPDelete        = "authn.idp.delete"
	actionIDPDomain        = "authn.idp.domain"
)

const (
	outcomeSuccess = audit.OutcomeSuccess
	outcomeFailed  = audit.OutcomeFailed
)

// vocabulary declares the actions this module writes. The message for
// authn.session.revoke lives in authn.session.
func vocabulary() audit.Vocabulary {
	return audit.Vocabulary{Actions: []audit.ActionTerm{
		{Name: actionAccountCreate, TitleKey: actionAccountCreate + ".title"},
		{Name: actionAccountUpdate, TitleKey: actionAccountUpdate + ".title"},
		{Name: actionAccountDisable, TitleKey: actionAccountDisable + ".title"},
		{Name: actionAccountDelete, TitleKey: actionAccountDelete + ".title"},
		{Name: actionAccountAuthReset, TitleKey: actionAccountAuthReset + ".title"},
		{Name: actionMFAReset, TitleKey: actionMFAReset + ".title"},
		{Name: actionSessionRevoke, TitleKey: actionSessionRevoke + ".title"},
		{Name: actionMembershipSet, TitleKey: actionMembershipSet + ".title"},
		{Name: actionMembershipRemove, TitleKey: actionMembershipRemove + ".title"},
		{Name: actionIDPPut, TitleKey: actionIDPPut + ".title"},
		{Name: actionIDPDelete, TitleKey: actionIDPDelete + ".title"},
		{Name: actionIDPDomain, TitleKey: actionIDPDomain + ".title"},
	}}
}

const (
	detailActionID = "action_id"
	detailTenant   = "tenant"
	detailKind     = "kind"
	detailChange   = "change"
	detailSource   = "source"
	detailProvider = "provider"
)

func newActionID() string { return uuid.NewString() }

func (m *product) now() time.Time { return m.clock.Now() }

func mandatory(action, object string, detail map[string]string) audit.Entry {
	if detail == nil {
		detail = map[string]string{}
	}
	return audit.Entry{Action: action, Object: object, Outcome: outcomeSuccess, Detail: detail}
}

func failedAudit(action, object, actionID string) audit.Entry {
	return audit.Entry{
		Action:  action,
		Object:  object,
		Outcome: outcomeFailed,
		Detail:  map[string]string{detailActionID: actionID},
	}
}
