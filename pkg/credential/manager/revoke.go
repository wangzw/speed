package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// The causes a failed revocation logs besides renewCauseUpstream.
const (
	revokeCauseKindMissing = string(credential.UnavailableKindMissing)
	revokeCauseNoRenewer   = "no-renewer"
)

// errRevokeSelector is what revokeMarked answers for a selector that names
// neither a credential nor a holder, or both. It wraps no sentinel.
var errRevokeSelector = errors.New("credential.manager: a revocation selector names exactly one of a credential and a holder")

// revokeEntry is the revoker over the revocations table.
type revokeEntry struct{ m *manager }

func newRevoker(m *manager) revoker { return revokeEntry{m: m} }

// session returns a handle bound to ctx that the tenant filter does not
// narrow; every statement here names the tenant itself.
func (r revokeEntry) session(ctx context.Context) *gorm.DB {
	return r.m.db.WithContext(tenant.CrossTenant(ctx))
}

// revokeMarked enters the tenant whatever its status and revokes each due row
// marked must-revoke that sel selects, one row after another. A row whose
// revocation fails is counted and backed off unless ctx was canceled by then;
// a row the failures exhaust, or whose credential is gone, is deleted. It
// answers the internal errors of the rows joined, after it has gone through
// all of them.
func (r revokeEntry) revokeMarked(ctx context.Context, tenantID string, sel revokeSelector) error {
	byCredential, byHolder := sel.credentialID != "", sel.holder != (credential.Holder{})
	if byCredential == byHolder {
		return errRevokeSelector
	}
	entered, err := r.m.catalog.EnterRegistered(ctx, tenant.ID(tenantID))
	if err != nil {
		return fmt.Errorf("credential.manager: revoking in tenant %s: %w", tenantID, err)
	}
	q := r.session(entered).Where("tenant_id = ? AND must_revoke = ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)",
		tenantID, true, r.m.clock.Now().UnixMilli())
	if byCredential {
		q = q.Where("credential_id = ?", sel.credentialID)
	} else {
		q = q.Where("holder_kind = ? AND holder_id = ?", sel.holder.Kind, sel.holder.ID)
	}
	var rows []revocationRow
	if err = q.Order("id").Find(&rows).Error; err != nil {
		return fmt.Errorf("credential.manager: reading the revocations of tenant %s: %w", tenantID, err)
	}
	var errs []error
	for _, row := range rows {
		if err = entered.Err(); err != nil {
			errs = append(errs, fmt.Errorf("credential.manager: revoking in tenant %s: %w", tenantID, context.Cause(entered)))
			break
		}
		if err = r.revokeRow(entered, tenantID, row); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// revokeRow revokes one row at the third party within renew-timeout and
// deletes it, or records the failure. The bookkeeping runs to its end even
// when ctx has ended.
func (r revokeEntry) revokeRow(ctx context.Context, tenantID string, row revocationRow) error {
	db := r.session(context.WithoutCancel(ctx))
	var providers []string
	err := db.Model(&credentialRow{}).Where("tenant_id = ? AND id = ?", tenantID, row.CredentialID).
		Limit(1).Pluck("provider", &providers).Error
	if err != nil {
		return fmt.Errorf("credential.manager: reading credential %s to revoke: %w", row.CredentialID, err)
	}
	if len(providers) == 0 {
		r.m.logger.Warn("credential.manager: a revocation of a credential that is gone was dropped",
			slog.String("credential_id", row.CredentialID))
		return r.deleteRow(db, tenantID, row)
	}
	kind, ok := r.m.kinds.lookup(row.Kind)
	switch {
	case !ok:
		return r.recordFailure(ctx, db, tenantID, row, revokeCauseKindMissing)
	case kind.Renewer == nil:
		return r.recordFailure(ctx, db, tenantID, row, revokeCauseNoRenewer)
	}
	state, err := decodeObject[[]byte](row.ID, "state", row.State)
	if err != nil {
		return fmt.Errorf("credential.manager: revoking a value of credential %s: %w", row.CredentialID, err)
	}
	fields, err := decodeObject[[]byte](row.ID, "value", row.Value)
	if err != nil {
		return fmt.Errorf("credential.manager: revoking a value of credential %s: %w", row.CredentialID, err)
	}
	support := r.m.kinds.support(ctx, row.Kind, tenantID, providers[0])
	callCtx, cancel := clock.WithTimeout(ctx, r.m.clock, r.m.tunables.renewTimeout(ctx))
	err = kind.Renewer.Revoke(callCtx, support, state, fields)
	cancel()
	if err != nil {
		return r.recordFailure(ctx, db, tenantID, row, renewCauseUpstream)
	}
	return r.deleteRow(db, tenantID, row)
}

func (r revokeEntry) deleteRow(db *gorm.DB, tenantID string, row revocationRow) error {
	if err := db.Where("tenant_id = ? AND id = ?", tenantID, row.ID).Delete(&revocationRow{}).Error; err != nil {
		return fmt.Errorf("credential.manager: deleting a revocation of credential %s: %w", row.CredentialID, err)
	}
	return nil
}

// recordFailure counts a failed revocation on the row and backs it off, or
// deletes the row once the count reaches revoke-attempts. Both are conditioned
// on the attempts read with the row: when another replica has counted since,
// nothing is written or logged. A failure once ctx is canceled, the module
// stopping or the caller giving up, leaves the row as it is.
func (r revokeEntry) recordFailure(ctx context.Context, db *gorm.DB, tenantID string, row revocationRow, cause string) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		r.m.logger.Debug("credential.manager: a revocation was interrupted and is not counted",
			slog.String("credential_id", row.CredentialID), slog.String("cause", cause))
		return nil
	}
	attempts := row.Attempts + 1
	where := db.Model(&revocationRow{}).Where("tenant_id = ? AND id = ? AND attempts = ?", tenantID, row.ID, row.Attempts)
	exhausted := attempts >= int64(r.m.tunables.revokeAttempts(ctx))
	var result *gorm.DB
	if exhausted {
		result = where.Delete(&revocationRow{})
	} else {
		result = where.Updates(map[string]any{
			"attempts":        attempts,
			"next_attempt_at": r.m.clock.Now().Add(renewBackoff(attempts)).UnixMilli(),
		})
	}
	if result.Error != nil {
		return fmt.Errorf("credential.manager: recording a failed revocation of credential %s: %w",
			row.CredentialID, result.Error)
	}
	if result.RowsAffected == 0 {
		return nil
	}
	r.m.logger.Warn("credential.manager: a revocation failed",
		slog.String("credential_id", row.CredentialID), slog.String("cause", cause))
	if exhausted {
		r.m.logger.Error("credential.manager: a value could not be revoked and was given up",
			slog.String("credential_id", row.CredentialID))
	}
	return nil
}
