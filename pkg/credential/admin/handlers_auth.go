package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/vislake/speed/pkg/credential"
	speedhttp "github.com/vislake/speed/pkg/http"
)

func authObjectOf(id string) string { return "authorization:" + id }

// sessionRow is the audit row of an action on the session id, read as s.
func sessionRow(action, id string, s credential.AuthSession) auditRow {
	return auditRow{
		action:   action,
		object:   authObjectOf(id),
		actionID: newActionID(),
		detail:   auditDetail{sessionID: id, owner: ownerClass(s.Owner), flow: string(s.Flow)},
	}
}

// authorizationFailed is the fault of a failed authorization, carrying reason
// in its detail when reason is one of the classified causes.
func authorizationFailed(reason string) error {
	return speedhttp.Fault{
		Status: http.StatusConflict,
		Type:   typePrefix + authorizationFailedCode,
		Detail: knownReason(reason),
	}
}

// sessionInScope reads the session id names and returns it while it has not
// expired and lies within cl's group. Any other session answers the same
// not-found fault as one that does not exist.
func (p *product) sessionInScope(ctx context.Context, cl caller, id string) (credential.AuthSession, error) {
	s, err := p.authorizer.Session(ctx, id)
	if err != nil {
		return credential.AuthSession{}, failureOf(p.logger, "reading the authorization session", err)
	}
	if !time.Now().Before(s.ExpiresAt) || !ownerInScope(cl.group, cl.account(), s.Owner) {
		return credential.AuthSession{}, notFound()
	}
	return s, nil
}

// obtainedOf is the view of the credential a completed session obtained: nil
// for a session that has not completed and for a credential that no longer
// exists.
func (p *product) obtainedOf(ctx context.Context, s credential.AuthSession) (*CredentialAdminCredentialView, error) {
	if s.Status != credential.AuthCompleted || s.Credential == "" {
		return nil, nil
	}
	found, err := p.credentials.Get(ctx, s.Credential)
	switch {
	case errors.Is(err, credential.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, failureOf(p.logger, "reading the authorized credential", err)
	}
	view := credentialViewOf(found)
	return &view, nil
}

func beginAuthorization[In authBeginInput](p *product) func(context.Context, In) (CredentialAdminAuthorizationView, error) {
	return func(ctx context.Context, in In) (CredentialAdminAuthorizationView, error) {
		cl, _ := callerFrom(ctx)
		body := in.beginBody()
		if err := body.check(); err != nil {
			return CredentialAdminAuthorizationView{}, err
		}
		request := body.request()
		target := request.Credential
		if target != "" {
			if _, err := p.credentialInScope(ctx, cl, target); err != nil {
				return CredentialAdminAuthorizationView{}, err
			}
		} else {
			request.NewID = uuid.NewString()
			target = request.NewID
		}
		request.Owner = cl.owner()
		request.CreatedBy = string(cl.account())
		request.Unattended = cl.group == tenantGroup
		row := auditRow{
			action:   actionAuthBegin,
			object:   auditObjectOf(target),
			actionID: newActionID(),
			detail: auditDetail{
				credentialID: target,
				owner:        ownerClass(request.Owner),
				provider:     request.Provider,
				flow:         string(request.Flow),
			},
		}
		var session credential.AuthSession
		err := p.carryOut(ctx, row, "beginning the authorization", func() (err error) {
			session, err = p.authorizer.Begin(ctx, request)
			return err
		})
		if err != nil {
			return CredentialAdminAuthorizationView{}, err
		}
		return beginViewOf(session), nil
	}
}

func completeAuthorization[In authCompleteInput](p *product) func(context.Context, In) (CredentialAdminAuthorizationView, error) {
	return func(ctx context.Context, in In) (CredentialAdminAuthorizationView, error) {
		cl, _ := callerFrom(ctx)
		state, code := in.callback()
		if err := checkCallback(state); err != nil {
			return CredentialAdminAuthorizationView{}, err
		}
		owner := cl.owner()
		row := auditRow{
			action:   actionAuthComplete,
			actionID: newActionID(),
			detail:   auditDetail{owner: ownerClass(owner)},
		}
		var obtained credential.Credential
		err := p.audited(ctx, row, func() (err error) {
			obtained, err = p.authorizer.Complete(ctx, owner, state, code)
			switch {
			case err == nil:
				return nil
			case errors.Is(err, credential.ErrAuthFailed):
				reason := ""
				if code == "" {
					reason = reasonDenied
				}
				return authorizationFailed(reason)
			default:
				return failureOf(p.logger, "completing the authorization", err)
			}
		})
		if err != nil {
			return CredentialAdminAuthorizationView{}, err
		}
		return completedViewOf(obtained), nil
	}
}

func pollAuthorization[In authSessionInput](p *product) func(context.Context, In) (CredentialAdminAuthorizationView, error) {
	return func(ctx context.Context, in In) (CredentialAdminAuthorizationView, error) {
		cl, _ := callerFrom(ctx)
		id := in.sessionID()
		s, err := p.sessionInScope(ctx, cl, id)
		if err != nil {
			return CredentialAdminAuthorizationView{}, err
		}
		row := sessionRow(actionAuthComplete, id, s)
		if err = p.auditAllowed(ctx, row); err != nil {
			return CredentialAdminAuthorizationView{}, err
		}
		polled, err := p.authorizer.Poll(ctx, id)
		if err != nil {
			p.auditFailed(ctx, row)
			return p.pollRefused(ctx, id, err)
		}
		obtained, err := p.obtainedOf(ctx, polled)
		if err != nil {
			return CredentialAdminAuthorizationView{}, err
		}
		return sessionViewOf(polled, obtained), nil
	}
}

// pollRefused answers a poll the core refused with err. A pending session is
// not a failure of the route: it answers 200 with what a fresh read of the
// session, which does not ask the provider, says about the next poll.
func (p *product) pollRefused(ctx context.Context, id string, err error) (CredentialAdminAuthorizationView, error) {
	switch {
	case errors.Is(err, credential.ErrPending):
		s, readErr := p.authorizer.Session(ctx, id)
		if readErr != nil {
			p.logger.Warn(ModuleName+": the authorization session could not be read after a pending poll",
				slog.String("cause", readErr.Error()))
			return pendingViewOf(nil), nil
		}
		return pendingViewOf(&s), nil
	case errors.Is(err, credential.ErrAuthFailed):
		reason := ""
		if s, readErr := p.authorizer.Session(ctx, id); readErr == nil {
			reason = s.Reason
		}
		return CredentialAdminAuthorizationView{}, authorizationFailed(reason)
	default:
		return CredentialAdminAuthorizationView{}, failureOf(p.logger, "polling the authorization", err)
	}
}

func showAuthorization[In authSessionInput](p *product) func(context.Context, In) (CredentialAdminAuthorizationView, error) {
	return func(ctx context.Context, in In) (CredentialAdminAuthorizationView, error) {
		cl, _ := callerFrom(ctx)
		s, err := p.sessionInScope(ctx, cl, in.sessionID())
		if err != nil {
			return CredentialAdminAuthorizationView{}, err
		}
		obtained, err := p.obtainedOf(ctx, s)
		if err != nil {
			return CredentialAdminAuthorizationView{}, err
		}
		return sessionViewOf(s, obtained), nil
	}
}

func cancelAuthorization[In authSessionInput](p *product) func(context.Context, In) (credentialGone, error) {
	return func(ctx context.Context, in In) (credentialGone, error) {
		cl, _ := callerFrom(ctx)
		id := in.sessionID()
		s, err := p.sessionInScope(ctx, cl, id)
		if err != nil {
			return credentialGone{}, err
		}
		err = p.carryOut(ctx, sessionRow(actionAuthCancel, id, s), "cancelling the authorization", func() error {
			return p.authorizer.Cancel(ctx, id)
		})
		return credentialGone{}, err
	}
}
