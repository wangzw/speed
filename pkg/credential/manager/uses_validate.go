package manager

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
)

// holdCurrent is what a holder already has: its row and its uses by alias. The
// zero value is a holder without a row, which is what Preview checks against.
type holdCurrent struct {
	holder *holderRow
	uses   map[string]useRow
}

// holdLoad reads the holder row of h in tenantID and its use rows through db,
// without locking them. A holder without a row yields the zero holdCurrent.
func holdLoad(db *gorm.DB, tenantID string, h credential.Holder) (holdCurrent, error) {
	var holders []holderRow
	err := db.Where("tenant_id = ? AND kind = ? AND id = ?", tenantID, h.Kind, h.ID).Limit(1).Find(&holders).Error
	if err != nil {
		return holdCurrent{}, fmt.Errorf("credential.manager: reading holder %s/%s: %w", h.Kind, h.ID, err)
	}
	if len(holders) == 0 {
		return holdCurrent{}, nil
	}
	var rows []useRow
	err = db.Where("tenant_id = ? AND holder_kind = ? AND holder_id = ?", tenantID, h.Kind, h.ID).Find(&rows).Error
	if err != nil {
		return holdCurrent{}, fmt.Errorf("credential.manager: reading the uses of holder %s/%s: %w", h.Kind, h.ID, err)
	}
	cur := holdCurrent{holder: &holders[0], uses: make(map[string]useRow, len(rows))}
	for _, r := range rows {
		cur.uses[r.Alias] = r
	}
	return cur, nil
}

// repointed reports whether alias is new to the holder or now points at
// another credential than its use row does.
func (cur holdCurrent) repointed(alias string, u credential.Use) bool {
	existing, ok := cur.uses[alias]
	return !ok || existing.CredentialID != u.Credential
}

// holdValidate checks uses for Hold and Preview against what the holder has in
// cur, reading the credential rows of tenantID without locking them, and
// returns those rows by ID; an alias kept for a deleted credential has none.
// It answers an error wrapping credential.ErrInvalidUse first, then one
// wrapping credential.ErrNotPermitted; no error carries the content of Params.
func (m *manager) holdValidate(ctx context.Context, tenantID string, cur holdCurrent, o credential.HoldOptions,
	uses map[string]credential.Use,
) (map[string]credentialRow, error) {
	credentials, err := m.holdCredentials(ctx, tenantID, uses)
	if err != nil {
		return nil, err
	}
	aliases := slices.Sorted(maps.Keys(uses))
	for _, alias := range aliases {
		if err := m.holdCheckUse(cur, o, alias, uses[alias], credentials); err != nil {
			return nil, err
		}
	}
	if cur.holder != nil && cur.holder.OnBehalfOf != "" && o.OnBehalfOf != "" && cur.holder.OnBehalfOf != o.OnBehalfOf {
		return nil, fmt.Errorf("%w: holder %s/%s acts on behalf of %q, not %q",
			credential.ErrNotPermitted, cur.holder.Kind, cur.holder.ID, cur.holder.OnBehalfOf, o.OnBehalfOf)
	}
	if err := holdCheckPermission(cur, o, uses, credentials); err != nil {
		return nil, err
	}
	return credentials, nil
}

// holdCheckPermission checks that each alias new to cur or repointed against
// it may use the user-level credential it points at, answering an error
// wrapping credential.ErrNotPermitted for the first, in alias order, that may
// not.
func holdCheckPermission(cur holdCurrent, o credential.HoldOptions, uses map[string]credential.Use,
	credentials map[string]credentialRow,
) error {
	for _, alias := range slices.Sorted(maps.Keys(uses)) {
		u := uses[alias]
		row, ok := credentials[u.Credential]
		if !ok || row.OwnerUser == "" || !cur.repointed(alias, u) {
			continue
		}
		if o.OnBehalfOf != row.OwnerUser && !row.Unattended {
			return fmt.Errorf("%w: alias %q: credential %q belongs to another user and is not permitted while its owner is absent",
				credential.ErrNotPermitted, alias, row.ID)
		}
	}
	return nil
}

// holdCredentials reads the credential rows of tenantID that uses point at.
func (m *manager) holdCredentials(ctx context.Context, tenantID string, uses map[string]credential.Use) (map[string]credentialRow, error) {
	ids := make([]string, 0, len(uses))
	for _, u := range uses {
		if u.Credential != "" && !slices.Contains(ids, u.Credential) {
			ids = append(ids, u.Credential)
		}
	}
	credentials := make(map[string]credentialRow, len(ids))
	if len(ids) == 0 {
		return credentials, nil
	}
	var rows []credentialRow
	if err := m.db.WithContext(ctx).Where("tenant_id = ? AND id IN ?", tenantID, ids).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("credential.manager: reading the credentials of the uses: %w", err)
	}
	for _, r := range rows {
		credentials[r.ID] = r
	}
	return credentials, nil
}

// holdCheckUse checks one alias against the rules that answer
// credential.ErrInvalidUse. While the kind is missing the params are not
// checked: whether it issues per holder is unknown, and such a use still holds.
func (m *manager) holdCheckUse(cur holdCurrent, o credential.HoldOptions, alias string, u credential.Use,
	credentials map[string]credentialRow,
) error {
	// Written as membership of the open interval so that NaN falls outside it.
	if inside := u.RenewBefore > 0 && u.RenewBefore < 1; u.RenewBefore != 0 && !inside {
		return fmt.Errorf("%w: alias %q: renew-before %v is outside (0, 1)", credential.ErrInvalidUse, alias, u.RenewBefore)
	}
	row, ok := credentials[u.Credential]
	if !ok {
		if existing, held := cur.uses[alias]; held && existing.CredentialDeleted && existing.CredentialID == u.Credential {
			return nil
		}
		return fmt.Errorf("%w: alias %q: credential %q does not exist", credential.ErrInvalidUse, alias, u.Credential)
	}
	if row.Deleting && cur.repointed(alias, u) {
		return fmt.Errorf("%w: alias %q: credential %q is being deleted", credential.ErrInvalidUse, alias, row.ID)
	}
	if kind, known := m.kinds.lookup(row.Kind); known && len(u.Params) > 0 &&
		(kind.Renewer == nil || !kind.Renewer.PerHolder()) {
		return fmt.Errorf("%w: alias %q: credential %q does not issue values per holder and takes no params",
			credential.ErrInvalidUse, alias, row.ID)
	}
	if row.Form == string(credential.FormDirectory) {
		return holdCheckRunUser(o.User, alias, row)
	}
	return nil
}

func holdCheckRunUser(user *credential.User, alias string, row credentialRow) error {
	if user == nil {
		return fmt.Errorf("%w: alias %q: directory credential %q needs HoldOptions.User", credential.ErrInvalidUse, alias, row.ID)
	}
	if uid := os.Getuid(); user.UID != uid {
		return fmt.Errorf("%w: alias %q: directory credential %q: uid %d is not this process's uid %d",
			credential.ErrInvalidUse, alias, row.ID, user.UID, uid)
	}
	if (row.RunUID != nil && *row.RunUID != int64(user.UID)) || (row.RunGID != nil && *row.RunGID != int64(user.GID)) {
		return fmt.Errorf("%w: alias %q: directory credential %q runs as another identity than %d:%d",
			credential.ErrInvalidUse, alias, row.ID, user.UID, user.GID)
	}
	return nil
}
