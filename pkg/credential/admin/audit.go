package admin

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/vislake/speed/pkg/audit"
	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
)

const (
	actionCreate       = "credential.admin.credential.create"
	actionReplace      = "credential.admin.credential.replace"
	actionUpdate       = "credential.admin.credential.update"
	actionDisable      = "credential.admin.credential.disable"
	actionEnable       = "credential.admin.credential.enable"
	actionDelete       = "credential.admin.credential.delete"
	actionAuthBegin    = "credential.admin.authorization.begin"
	actionAuthComplete = "credential.admin.authorization.complete"
	actionAuthCancel   = "credential.admin.authorization.cancel"
)

var actions = []string{
	actionCreate, actionReplace, actionUpdate,
	actionDisable, actionEnable, actionDelete,
	actionAuthBegin, actionAuthComplete, actionAuthCancel,
}

// vocabulary declares the nine actions this module writes under their title
// keys; the titles live in this module's message catalog.
func vocabulary() audit.Vocabulary {
	terms := make([]audit.ActionTerm, len(actions))
	for i, name := range actions {
		terms[i] = audit.ActionTerm{Name: name, TitleKey: name + ".title"}
	}
	return audit.Vocabulary{Actions: terms}
}

const (
	detailActionID  = "action_id"
	detailRecordID  = "credential_id"
	detailSessionID = "session_id"
	detailKind      = "kind"
	detailOwner     = "owner"
	detailProvider  = "provider"
	detailFlow      = "flow"
	detailForce     = "force"
)

const (
	ownerTenant = "tenant"
	ownerUser   = "user"
)

func ownerClass(o credential.Owner) string {
	if o.User == "" {
		return ownerTenant
	}
	return ownerUser
}

func forceText(force bool) string {
	if force {
		return "true"
	}
	return "false"
}

// auditDetail is the closed set of facts an audit row may carry besides its
// action_id; an empty fact is not written. It never holds field values or an
// authorization's state or code.
type auditDetail struct {
	credentialID string
	sessionID    string
	kind         string
	owner        string
	provider     string
	flow         string
	force        string
}

func (d auditDetail) entries(actionID string) map[string]string {
	out := map[string]string{detailActionID: actionID}
	for key, value := range map[string]string{
		detailRecordID:  d.credentialID,
		detailSessionID: d.sessionID,
		detailKind:      d.kind,
		detailOwner:     d.owner,
		detailProvider:  d.provider,
		detailFlow:      d.flow,
		detailForce:     d.force,
	} {
		if value != "" {
			out[key] = value
		}
	}
	return out
}

// auditRow is one audited action; its allowed row and the failed row that may
// follow share the action ID.
type auditRow struct {
	action   string
	object   string
	actionID string
	detail   auditDetail
}

func newActionID() string { return uuid.NewString() }

func (r auditRow) entry(outcome string) audit.Entry {
	return audit.Entry{
		Action:  r.action,
		Object:  r.object,
		Outcome: outcome,
		Detail:  r.detail.entries(r.actionID),
	}
}

// auditAllowed writes the row that must land before the action. A row that
// cannot be written answers 503 and only the log holds the cause.
func (p *product) auditAllowed(ctx context.Context, r auditRow) error {
	if err := p.audit.Record(ctx, r.entry(audit.OutcomeSuccess)); err != nil {
		p.logger.Error(ModuleName+": the mandatory audit row could not be written, so the action was not carried out",
			slog.String("action", r.action), slog.String("cause", err.Error()))
		return speedhttp.Fault{Status: http.StatusServiceUnavailable}
	}
	return nil
}

// auditFailed writes, on a best effort, the row that records an action the
// allowed row announced and that did not take place.
func (p *product) auditFailed(ctx context.Context, r auditRow) {
	if err := p.audit.Record(ctx, r.entry(audit.OutcomeFailed)); err != nil {
		p.logger.Error(ModuleName+": a failed-action audit row could not be written",
			slog.String("action", r.action), slog.String("cause", err.Error()))
	}
}

// audited runs do between the allowed row and, when do fails, the failed row.
func (p *product) audited(ctx context.Context, r auditRow, do func() error) error {
	if err := p.auditAllowed(ctx, r); err != nil {
		return err
	}
	if err := do(); err != nil {
		p.auditFailed(ctx, r)
		return err
	}
	return nil
}
