package admin

import (
	"context"

	"github.com/google/uuid"

	"github.com/vislake/speed/pkg/credential"
)

type (
	createInput interface {
		spec(kinds []credential.KindInfo) (credential.Spec, error)
	}
	replaceInput interface {
		replacement(kinds []credential.KindInfo, kind string) (map[string][]byte, error)
	}
	updateInput interface {
		patch() (credential.Patch, error)
	}
	forceInput interface {
		forced() bool
	}
)

func (in tenantCreateInput) spec(kinds []credential.KindInfo) (credential.Spec, error) {
	return createSpecOf(kinds, in.Name, in.Description, in.Kind, in.Fields, false)
}

func (in selfCreateInput) spec(kinds []credential.KindInfo) (credential.Spec, error) {
	return createSpecOf(kinds, in.Name, in.Description, in.Kind, in.Fields, in.Unattended)
}

func (in tenantReplaceInput) replacement(kinds []credential.KindInfo, kind string) (map[string][]byte, error) {
	return replacementOf(kinds, kind, in.Fields)
}

func (in selfReplaceInput) replacement(kinds []credential.KindInfo, kind string) (map[string][]byte, error) {
	return replacementOf(kinds, kind, in.Fields)
}

func (in tenantUpdateInput) patch() (credential.Patch, error) {
	return patchOf(in.Name, in.Description, nil)
}

func (in selfUpdateInput) patch() (credential.Patch, error) {
	return patchOf(in.Name, in.Description, in.Unattended)
}

func (in tenantDeleteInput) forced() bool { return in.Force }

func (in selfDeleteInput) forced() bool { return in.Force }

func auditObjectOf(id string) string { return "credential:" + id }

func credentialRow(action string, found credential.Credential, extra auditDetail) auditRow {
	extra.credentialID = found.ID
	extra.kind = found.Kind
	extra.owner = ownerClass(found.Owner)
	return auditRow{action: action, object: auditObjectOf(found.ID), actionID: newActionID(), detail: extra}
}

func (p *product) carryOut(ctx context.Context, row auditRow, op string, call func() error) error {
	return p.audited(ctx, row, func() error {
		if err := call(); err != nil {
			return failureOf(p.logger, op, err)
		}
		return nil
	})
}

func listCredentials[In any](p *product) func(context.Context, In) (credentialListBody, error) {
	return func(ctx context.Context, _ In) (credentialListBody, error) {
		cl, _ := callerFrom(ctx)
		rows, err := p.listInScope(ctx, cl, "")
		if err != nil {
			return credentialListBody{}, err
		}
		return credentialListOf(rows), nil
	}
}

func listKinds[In any](p *product) func(context.Context, In) (kindListBody, error) {
	return func(ctx context.Context, _ In) (kindListBody, error) {
		kinds, err := p.credentials.Kinds(ctx)
		if err != nil {
			return kindListBody{}, failureOf(p.logger, "listing the kinds", err)
		}
		providers, err := p.authorizer.Providers(ctx)
		if err != nil {
			return kindListBody{}, failureOf(p.logger, "listing the providers", err)
		}
		return kindListOf(kinds, providers), nil
	}
}

func showCredential[In any]() func(context.Context, In) (CredentialAdminCredentialView, error) {
	return func(ctx context.Context, _ In) (CredentialAdminCredentialView, error) {
		found, _ := scopedCredentialFrom(ctx)
		return credentialViewOf(found), nil
	}
}

func listHolders[In any](p *product) func(context.Context, In) (holderListBody, error) {
	return func(ctx context.Context, _ In) (holderListBody, error) {
		found, _ := scopedCredentialFrom(ctx)
		holders, err := p.credentials.Holders(ctx, found.ID)
		if err != nil {
			return holderListBody{}, failureOf(p.logger, "listing the holders", err)
		}
		return holderListOf(holders), nil
	}
}

func createCredential[In createInput](p *product) func(context.Context, In) (CredentialAdminCredentialView, error) {
	return func(ctx context.Context, in In) (CredentialAdminCredentialView, error) {
		cl, _ := callerFrom(ctx)
		kinds, err := p.credentials.Kinds(ctx)
		if err != nil {
			return CredentialAdminCredentialView{}, failureOf(p.logger, "listing the kinds", err)
		}
		spec, err := in.spec(kinds)
		if err != nil {
			return CredentialAdminCredentialView{}, err
		}
		spec.ID = uuid.NewString()
		spec.Owner = cl.owner()
		spec.CreatedBy = string(cl.account())
		row := auditRow{
			action:   actionCreate,
			object:   auditObjectOf(spec.ID),
			actionID: newActionID(),
			detail:   auditDetail{credentialID: spec.ID, kind: spec.Kind, owner: ownerClass(spec.Owner)},
		}
		var created credential.Credential
		err = p.carryOut(ctx, row, "creating the credential", func() (err error) {
			created, err = p.credentials.Create(ctx, spec)
			return err
		})
		if err != nil {
			return CredentialAdminCredentialView{}, err
		}
		return credentialViewOf(created), nil
	}
}

func replaceCredential[In replaceInput](p *product) func(context.Context, In) (CredentialAdminCredentialView, error) {
	return func(ctx context.Context, in In) (CredentialAdminCredentialView, error) {
		found, _ := scopedCredentialFrom(ctx)
		kinds, err := p.credentials.Kinds(ctx)
		if err != nil {
			return CredentialAdminCredentialView{}, failureOf(p.logger, "listing the kinds", err)
		}
		fields, err := in.replacement(kinds, found.Kind)
		if err != nil {
			return CredentialAdminCredentialView{}, err
		}
		var replaced credential.Credential
		err = p.carryOut(ctx, credentialRow(actionReplace, found, auditDetail{}), "replacing the credential",
			func() (err error) {
				replaced, err = p.credentials.Replace(ctx, found.ID, fields)
				return err
			})
		if err != nil {
			return CredentialAdminCredentialView{}, err
		}
		return credentialViewOf(replaced), nil
	}
}

func updateCredential[In updateInput](p *product) func(context.Context, In) (CredentialAdminCredentialView, error) {
	return func(ctx context.Context, in In) (CredentialAdminCredentialView, error) {
		found, _ := scopedCredentialFrom(ctx)
		patch, err := in.patch()
		if err != nil {
			return CredentialAdminCredentialView{}, err
		}
		var updated credential.Credential
		err = p.carryOut(ctx, credentialRow(actionUpdate, found, auditDetail{}), "updating the credential",
			func() (err error) {
				updated, err = p.credentials.Update(ctx, found.ID, patch)
				return err
			})
		if err != nil {
			return CredentialAdminCredentialView{}, err
		}
		return credentialViewOf(updated), nil
	}
}

func switchCredential[In any](p *product, enable bool) func(context.Context, In) (credentialGone, error) {
	return func(ctx context.Context, _ In) (credentialGone, error) {
		found, _ := scopedCredentialFrom(ctx)
		action, op, apply := actionDisable, "disabling the credential", p.credentials.Disable
		if enable {
			action, op, apply = actionEnable, "enabling the credential", p.credentials.Enable
		}
		err := p.carryOut(ctx, credentialRow(action, found, auditDetail{}), op, func() error {
			return apply(ctx, found.ID)
		})
		return credentialGone{}, err
	}
}

func deleteCredential[In forceInput](p *product) func(context.Context, In) (credentialGone, error) {
	return func(ctx context.Context, in In) (credentialGone, error) {
		found, _ := scopedCredentialFrom(ctx)
		force := in.forced()
		row := credentialRow(actionDelete, found, auditDetail{force: forceText(force)})
		err := p.carryOut(ctx, row, "deleting the credential", func() error {
			return p.credentials.Delete(ctx, found.ID, credential.DeleteOptions{Force: force})
		})
		return credentialGone{}, err
	}
}
