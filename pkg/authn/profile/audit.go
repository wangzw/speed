package profile

import (
	"context"
	"log/slog"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/authn"
)

const (
	actionProfileUpdate = "authn.profile.update"
	outcomeSuccess      = audit.OutcomeSuccess

	detailChange  = "change"
	changeProfile = "profile"
)

// vocabulary declares the action this module writes.
func vocabulary() audit.Vocabulary {
	return audit.Vocabulary{Actions: []audit.ActionTerm{
		{Name: actionProfileUpdate, TitleKey: actionProfileUpdate + ".title"},
	}}
}

func (p *product) auditProfile(ctx context.Context, account authn.AccountID) {
	if p.audit == nil {
		return
	}
	err := p.audit.Record(ctx, audit.Entry{
		Action:  actionProfileUpdate,
		Object:  audit.AccountObject(string(account)),
		Outcome: outcomeSuccess,
		Detail:  map[string]string{detailChange: changeProfile},
	})
	if err != nil {
		p.logger.Error(ModuleName+": the profile-write audit row could not be written",
			slog.String("cause", err.Error()))
	}
}
