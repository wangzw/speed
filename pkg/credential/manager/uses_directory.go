package manager

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/vislake/speed/pkg/credential"
)

// Directory returns the location of the directory credential alias of h
// points at, refreshing the login first where the credential's situation
// allows; a refresh that fails or is not waited for still hands out the
// location. It writes nothing.
func (m *manager) Directory(ctx context.Context, h credential.Holder, alias string) (credential.DirRef, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return credential.DirRef{}, err
	}
	loaded, err := m.useLoad(ctx, tenantID, h, alias)
	if err != nil {
		return credential.DirRef{}, err
	}
	subject := fmt.Sprintf("alias %q of holder %s/%s", alias, h.Kind, h.ID)
	if loaded.row != nil {
		if loaded.row.Form != string(credential.FormDirectory) {
			return credential.DirRef{}, fmt.Errorf("%w: %s points at a %s credential, which has no directory",
				credential.ErrInvalidUse, subject, loaded.row.Form)
		}
		if err = m.directoryRootMounted(ctx, subject); err != nil {
			return credential.DirRef{}, err
		}
	}
	t, err := m.situationTenantOf(ctx, tenantID)
	if err != nil {
		return credential.DirRef{}, err
	}
	return m.directoryLocate(ctx, tenantID, m.situationOf(ctx, t, loaded.row, &loaded.use), loaded.row, subject)
}

// Preview checks uses as Hold would for a holder that has none and returns
// the location of each directory credential among them by alias, refreshed
// as Directory refreshes it. Aliases of value and signing credentials are not
// in the result. It writes nothing.
func (m *manager) Preview(ctx context.Context, o credential.HoldOptions, uses map[string]credential.Use) (map[string]credential.DirRef, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	if _, err = holdIdleAfter(o.IdleAfter); err != nil {
		return nil, err
	}
	credentials, err := m.holdValidate(ctx, tenantID, holdCurrent{}, o, uses)
	if err != nil {
		return nil, err
	}
	var directories []string
	for _, alias := range slices.Sorted(maps.Keys(uses)) {
		if credentials[uses[alias].Credential].Form == string(credential.FormDirectory) {
			directories = append(directories, alias)
		}
	}
	out := make(map[string]credential.DirRef, len(directories))
	if len(directories) == 0 {
		return out, nil
	}
	if err = m.directoryRootMounted(ctx, fmt.Sprintf("alias %q", directories[0])); err != nil {
		return nil, err
	}
	t, err := m.situationTenantOf(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	for _, alias := range directories {
		row := credentials[uses[alias].Credential]
		ref, locateErr := m.directoryLocate(ctx, tenantID, m.situationOf(ctx, t, &row, nil), &row, fmt.Sprintf("alias %q", alias))
		if locateErr != nil {
			return nil, locateErr
		}
		out[alias] = ref
	}
	return out, nil
}

// directoryRootMounted answers an error wrapping credential.ErrUnsupported,
// naming subject, while the directory root is not mounted.
func (m *manager) directoryRootMounted(ctx context.Context, subject string) error {
	if m.dirs.rootMounted(ctx) {
		return nil
	}
	return fmt.Errorf("%w: %s: the directory root is not configured or not mounted", credential.ErrUnsupported, subject)
}

// directoryLocate returns the location of the directory credential row, nil
// when it is gone, in situation s. A situation that withholds the credential
// answers an error wrapping credential.ErrUnavailable that names subject and
// the reason. A valid or invalid credential is renewed in the foreground
// first, and the renewer's answer does not change the result; a failure to
// ensure the directory is an internal error.
func (m *manager) directoryLocate(ctx context.Context, tenantID string, s situation, row *credentialRow, subject string,
) (credential.DirRef, error) {
	switch s.kind {
	case situationIsTenantDeleted:
		return credential.DirRef{}, fmt.Errorf("%w: %s: the tenant has been deleted", credential.ErrUnavailable, subject)
	case situationIsDeleted, situationIsDeleting, situationIsDisabled, situationIsWithheld:
		return credential.DirRef{}, fmt.Errorf("%w: %s: reason %q", credential.ErrUnavailable, subject, s.reason)
	case situationIsValid, situationIsInvalid:
		target := renewTarget{tenant: tenantID, credentialID: row.ID}
		if err := m.renewer.renew(ctx, target, renewForeground); err != nil {
			m.logger.Warn("credential.manager: the directory was not refreshed; its location is handed out as it is",
				slog.String("tenant_id", tenantID), slog.String("credential_id", row.ID), slog.String("cause", err.Error()))
		}
	}
	path, err := m.dirs.ensure(ctx, tenantID, row.ID)
	if err != nil {
		return credential.DirRef{}, fmt.Errorf("credential.manager: %s: ensuring the directory of credential %q: %w", subject, row.ID, err)
	}
	return credential.DirRef{Tenant: tenantID, Credential: row.ID, Path: path}, nil
}
