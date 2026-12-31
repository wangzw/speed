package manager

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// Sequences pages through the holder rows of kind in the order of tenant and
// then ID. A context that carries a tenant reads that tenant's rows, the
// statement naming the tenant column itself; a cross-tenant context reads every
// tenant's. A context that is neither is refused by the tenant filter, which
// Sequences answers with an error wrapping credential.ErrNotFound. A limit that
// is not positive and a cursor that does not decode answer an error wrapping
// credential.ErrInvalidUse. The cursor returned is that of the page's last row,
// or after when the page is empty.
func (m *manager) Sequences(ctx context.Context, kind string, after credential.Cursor, limit int) ([]credential.HolderSequence, credential.Cursor, error) {
	if limit <= 0 {
		return nil, "", fmt.Errorf("%w: the page limit %d is not positive", credential.ErrInvalidUse, limit)
	}
	q := m.db.WithContext(ctx).Where("kind = ?", kind)
	if after != "" {
		afterTenant, afterID, err := sequenceDecodeCursor(after)
		if err != nil {
			return nil, "", err
		}
		q = q.Where(sequenceAfter, afterTenant, afterID)
	}
	if id, ok := tenant.FromContext(ctx); ok {
		q = q.Where("tenant_id = ?", string(id))
	}
	var rows []holderRow
	err := q.Order(sequenceOrder).Limit(limit).Find(&rows).Error
	switch {
	case errors.Is(err, tenant.ErrNoTenantInContext):
		return nil, "", fmt.Errorf("%w: the context carries no tenant and does not cross tenants", credential.ErrNotFound)
	case err != nil:
		return nil, "", fmt.Errorf("credential.manager: reading the holders of kind %q: %w", kind, err)
	}
	if len(rows) == 0 {
		return []credential.HolderSequence{}, after, nil
	}
	page := make([]credential.HolderSequence, len(rows))
	for i, r := range rows {
		page[i] = credential.HolderSequence{
			Tenant:   string(r.TenantID),
			Holder:   credential.Holder{Kind: r.Kind, ID: r.ID},
			Sequence: r.Sequence,
		}
	}
	last := rows[len(rows)-1]
	next, err := sequenceEncodeCursor(string(last.TenantID), last.ID)
	if err != nil {
		return nil, "", err
	}
	return page, next, nil
}

// sequenceEncodeCursor encodes the position of the holder row of tenantID and
// id as the base64url text of a JSON array of the two.
func sequenceEncodeCursor(tenantID, id string) (credential.Cursor, error) {
	raw, err := json.Marshal([2]string{tenantID, id})
	if err != nil {
		return "", fmt.Errorf("credential.manager: encoding a holder cursor: %w", err)
	}
	return credential.Cursor(base64.RawURLEncoding.EncodeToString(raw)), nil
}

// sequenceDecodeCursor returns the tenant and the ID c names. A cursor that
// sequenceEncodeCursor did not write answers an error wrapping
// credential.ErrInvalidUse.
func sequenceDecodeCursor(c credential.Cursor) (tenantID, id string, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(string(c))
	var pair []string
	if err == nil {
		err = json.Unmarshal(raw, &pair)
	}
	if err != nil || len(pair) != 2 || pair[0] == "" {
		return "", "", fmt.Errorf("%w: the holder cursor does not decode", credential.ErrInvalidUse)
	}
	return pair[0], pair[1], nil
}
