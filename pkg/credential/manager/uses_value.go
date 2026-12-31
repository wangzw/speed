package manager

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/vislake/speed/pkg/credential"
)

// useLoaded is one use as Value and Refresh read it: its row and the
// credential row it points at, nil when that row is gone.
type useLoaded struct {
	use useRow
	row *credentialRow
}

// Value judges the situation of alias of h and, for a valid credential,
// records the request and renews through the renewer before it hands out the
// value. An unexpired value is handed out even when the renewer fails.
func (m *manager) Value(ctx context.Context, h credential.Holder, alias string) (credential.Value, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return credential.Value{}, err
	}
	loaded, err := m.useLoad(ctx, tenantID, h, alias)
	if err != nil {
		return credential.Value{}, err
	}
	if loaded.row != nil && loaded.row.Form != string(credential.FormValue) {
		return credential.Value{}, fmt.Errorf("%w: alias %q of holder %s/%s points at a %s credential, which has no value",
			credential.ErrInvalidUse, alias, h.Kind, h.ID, loaded.row.Form)
	}
	t, err := m.situationTenantOf(ctx, tenantID)
	if err != nil {
		return credential.Value{}, err
	}
	s := m.situationOf(ctx, t, loaded.row, &loaded.use)
	var renewErr error
	if s.kind == situationIsValid {
		if renewErr, err = m.useRenew(ctx, tenantID, h, loaded.use); err != nil {
			return credential.Value{}, err
		}
		if loaded, err = m.useLoad(ctx, tenantID, h, alias); err != nil {
			return credential.Value{}, err
		}
		s = m.situationOf(ctx, t, loaded.row, &loaded.use)
	}
	var held situationHeld
	if loaded.row != nil {
		held = m.situationHeldOf(*loaded.row, loaded.use)
	}
	if !s.yields(held, loaded.use.HandedOut, m.clock.Now()) {
		if s.kind == situationIsValid {
			return credential.Value{}, useRenewFailure(h, alias, renewErr)
		}
		return credential.Value{}, s.unavailable(h, alias)
	}
	fields, err := decodeObject[[]byte](loaded.row.ID, "value", held.text)
	if err != nil {
		return credential.Value{}, fmt.Errorf("credential.manager: alias %q of holder %s/%s: %w", alias, h.Kind, h.ID, err)
	}
	if err = m.useMarkHandedOut(ctx, tenantID, loaded.use); err != nil {
		return credential.Value{}, err
	}
	return credential.Value{Fields: fields, Version: held.version, ExpiresAt: instantOf(held.expiresAt)}, nil
}

// Refresh records the request and renews each alias of h whose credential is
// a valid value credential, in alias order, and answers the first failure
// after trying them all. An alias whose value is still unexpired does not
// fail when the renewer does.
func (m *manager) Refresh(ctx context.Context, h credential.Holder) error {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return err
	}
	cur, err := holdLoad(m.db.WithContext(ctx), tenantID, h)
	if err != nil {
		return err
	}
	if cur.holder == nil {
		return fmt.Errorf("%w: holder %s/%s", credential.ErrNotFound, h.Kind, h.ID)
	}
	t, err := m.situationTenantOf(ctx, tenantID)
	if err != nil {
		return err
	}
	var first error
	for _, alias := range slices.Sorted(maps.Keys(cur.uses)) {
		if err := m.useRefreshAlias(ctx, tenantID, t, h, cur.uses[alias]); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// useRefreshAlias is Refresh for one use row of h. It does nothing unless the
// use is of a valid value credential.
func (m *manager) useRefreshAlias(ctx context.Context, tenantID string, t situationTenant, h credential.Holder, use useRow) error {
	loaded, err := m.useLoadCredential(ctx, tenantID, use)
	if err != nil {
		return err
	}
	if loaded.row == nil || loaded.row.Form != string(credential.FormValue) ||
		m.situationOf(ctx, t, loaded.row, &loaded.use).kind != situationIsValid {
		return nil
	}
	renewErr, err := m.useRenew(ctx, tenantID, h, use)
	if err != nil || renewErr == nil {
		return err
	}
	if loaded, err = m.useLoad(ctx, tenantID, h, use.Alias); err != nil {
		return err
	}
	if loaded.row != nil && m.situationHeldOf(*loaded.row, loaded.use).usable(m.clock.Now()) {
		return nil
	}
	return useRenewFailure(h, use.Alias, renewErr)
}

// useLoad reads the use row of alias of h in tenantID and the credential row
// it points at. A holder or alias that does not exist answers an error
// wrapping credential.ErrNotFound.
func (m *manager) useLoad(ctx context.Context, tenantID string, h credential.Holder, alias string) (useLoaded, error) {
	var rows []useRow
	err := m.db.WithContext(ctx).
		Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?", tenantID, h.Kind, h.ID, alias).
		Limit(1).Find(&rows).Error
	if err != nil {
		return useLoaded{}, fmt.Errorf("credential.manager: reading alias %q of holder %s/%s: %w", alias, h.Kind, h.ID, err)
	}
	if len(rows) == 0 {
		return useLoaded{}, fmt.Errorf("%w: holder %s/%s has no alias %q", credential.ErrNotFound, h.Kind, h.ID, alias)
	}
	return m.useLoadCredential(ctx, tenantID, rows[0])
}

// useLoadCredential reads the credential row use points at, none when the use
// is marked as pointing at a deleted credential or the row is gone.
func (m *manager) useLoadCredential(ctx context.Context, tenantID string, use useRow) (useLoaded, error) {
	loaded := useLoaded{use: use}
	if use.CredentialDeleted {
		return loaded, nil
	}
	var rows []credentialRow
	err := m.db.WithContext(ctx).Where("tenant_id = ? AND id = ?", tenantID, use.CredentialID).Limit(1).Find(&rows).Error
	if err != nil {
		return useLoaded{}, fmt.Errorf("credential.manager: reading credential %q of alias %q of holder %s/%s: %w",
			use.CredentialID, use.Alias, use.HolderKind, use.HolderID, err)
	}
	if len(rows) > 0 {
		loaded.row = &rows[0]
	}
	return loaded, nil
}

// useRenew records the current instant as the moment alias of h was last
// asked for a value, committed before it calls the renewer, then renews the
// use in the foreground. renewErr is the renewer's answer; err is a failure to
// record, in which case the renewer is not called.
func (m *manager) useRenew(ctx context.Context, tenantID string, h credential.Holder, use useRow) (renewErr, err error) {
	err = m.db.WithContext(ctx).Model(&useRow{}).
		Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?", tenantID, h.Kind, h.ID, use.Alias).
		Update("requested_at", m.clock.Now().UnixMilli()).Error
	if err != nil {
		return nil, fmt.Errorf("credential.manager: recording the request of alias %q of holder %s/%s: %w",
			use.Alias, h.Kind, h.ID, err)
	}
	target := renewTarget{tenant: tenantID, credentialID: use.CredentialID, holder: h, alias: use.Alias}
	return m.renewer.renew(ctx, target, renewForeground), nil
}

// useRenewFailure is what alias of h answers when its credential is valid and
// yields no value after the renewer answered renewErr: the renewer's error
// when it wraps credential.ErrUpstream or credential.ErrBadParams, an internal
// error for any other, and an error wrapping credential.ErrUnavailable with
// the reason pending when the renewer succeeded.
func useRenewFailure(h credential.Holder, alias string, renewErr error) error {
	switch {
	case renewErr == nil:
		return situation{kind: situationIsValid, reason: credential.ReasonPending}.unavailable(h, alias)
	case errors.Is(renewErr, credential.ErrUpstream), errors.Is(renewErr, credential.ErrBadParams):
		return fmt.Errorf("credential.manager: renewing alias %q of holder %s/%s: %w", alias, h.Kind, h.ID, renewErr)
	default:
		return fmt.Errorf("credential.manager: renewing alias %q of holder %s/%s: %s", alias, h.Kind, h.ID, renewErr.Error())
	}
}

// useMarkHandedOut records on use's row that its value has been handed out.
// It writes only while the row records that it has not, and raises no
// sequence.
func (m *manager) useMarkHandedOut(ctx context.Context, tenantID string, use useRow) error {
	if use.HandedOut {
		return nil
	}
	err := m.db.WithContext(ctx).Model(&useRow{}).
		Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ? AND handed_out = ?",
			tenantID, use.HolderKind, use.HolderID, use.Alias, false).
		Update("handed_out", true).Error
	if err != nil {
		return fmt.Errorf("credential.manager: marking alias %q of holder %s/%s as handed out: %w",
			use.Alias, use.HolderKind, use.HolderID, err)
	}
	return nil
}
