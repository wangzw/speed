package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/tenant"
)

// renewReasonRejected is the invalid_reason, and the reason of the invalidated
// event, of a credential whose original the third party rejected.
const renewReasonRejected = "rejected"

// The backoff after a failed renewal or revocation: renewBackoffFirst after the
// first failure, renewBackoffFactor times longer after each further one, at most
// renewBackoffMax.
const (
	renewBackoffFirst  = 10 * time.Second
	renewBackoffFactor = 2
	renewBackoffMax    = 5 * time.Minute
)

// renewBackoff returns how long to wait before the next attempt after the
// failures-th consecutive failure; failures below one count as one.
func renewBackoff(failures int64) time.Duration {
	wait := renewBackoffFirst
	for i := int64(1); i < failures && wait < renewBackoffMax; i++ {
		wait *= renewBackoffFactor
	}
	return min(wait, renewBackoffMax)
}

// errRenewLeaseLost rolls back a commit transaction whose lease row lost the
// attempt's token after it was read.
var errRenewLeaseLost = errors.New("credential.manager: the renewal lease changed holder during the commit")

// errRefreshRecord is wrapped by an error the directory store's refresh answers
// when it could not write down the failure of the refresh.
var errRefreshRecord = errors.New("credential.manager: the failure of a directory refresh could not be recorded")

// renewCauseRecordFailed is the cause the Warn of a failed directory refresh
// carries when the refresh answered errRefreshRecord.
const renewCauseRecordFailed = "record-failed"

// renewLocked is what a commit transaction reads once it holds the credential
// row's lock.
type renewLocked struct {
	cred  credentialRow
	found bool
	// use is the row the lease is on when the value is issued per holder, nil
	// for a shared value or when the row is gone.
	use *useRow
	// leased reports whether the lease row still carries the attempt's token.
	leased bool
}

// value is the value on the lease row as the transaction read it.
func (l renewLocked) value() renewValue {
	if l.use != nil {
		return renewValue{present: l.use.Value != "", issuedAt: l.use.ValueIssuedAt, expiresAt: l.use.ValueExpiresAt}
	}
	return renewValue{present: l.cred.Value != "", issuedAt: l.cred.ValueIssuedAt, expiresAt: l.cred.ValueExpiresAt}
}

// lockRows locks the credential row and reads the attempt's lease row. The
// credential row is locked first and the use row is read without a lock, so
// that a commit takes its locks in the order credential, holders, uses.
func (r renewEntry) lockRows(tx *gorm.DB, a *renewAttempt) (renewLocked, error) {
	var creds []credentialRow
	err := tx.Raw(`SELECT * FROM `+credentialsTable+` WHERE tenant_id = ? AND id = ?`+r.m.stmts.Lock,
		a.target.tenant, a.cred.ID).Scan(&creds).Error
	if err != nil {
		return renewLocked{}, fmt.Errorf("credential.manager: locking credential %s: %w", a.cred.ID, err)
	}
	if len(creds) == 0 {
		return renewLocked{}, nil
	}
	locked := renewLocked{cred: creds[0], found: true}
	if a.use == nil {
		locked.leased = locked.cred.LeaseHolder == a.token
		return locked, nil
	}
	var uses []useRow
	err = tx.Where("tenant_id = ? AND holder_kind = ? AND holder_id = ? AND alias = ?",
		a.target.tenant, a.use.HolderKind, a.use.HolderID, a.use.Alias).Limit(1).Find(&uses).Error
	if err != nil {
		return renewLocked{}, fmt.Errorf("credential.manager: reading the use %s of %s/%s: %w",
			a.use.Alias, a.use.HolderKind, a.use.HolderID, err)
	}
	if len(uses) == 1 {
		locked.use = &uses[0]
		locked.leased = locked.use.LeaseHolder == a.token
	}
	return locked, nil
}

// updateLeaseRow writes columns on the attempt's lease row while it carries the
// attempt's token, and answers errRenewLeaseLost when it does not.
func (r renewEntry) updateLeaseRow(tx *gorm.DB, a *renewAttempt, columns map[string]any) error {
	_, where, args := a.leaseRow()
	q := tx.Model(&credentialRow{})
	if a.use != nil {
		q = tx.Model(&useRow{})
	}
	result := q.Where(where+" AND lease_holder = ?", append(args, a.token)...).Updates(columns)
	if result.Error != nil {
		return fmt.Errorf("credential.manager: writing the renewal of credential %s: %w", a.cred.ID, result.Error)
	}
	if result.RowsAffected == 0 {
		return errRenewLeaseLost
	}
	return nil
}

// renewHolders returns the holders whose uses refer to the credential, ordered
// by kind and ID.
func renewHolders(tx *gorm.DB, tenantID, id string) ([]credential.Holder, error) {
	var rows []struct {
		HolderKind string
		HolderID   string
	}
	err := tx.Model(&useRow{}).Distinct("holder_kind", "holder_id").
		Where("tenant_id = ? AND credential_id = ? AND credential_deleted = ?", tenantID, id, false).
		Order("holder_kind, holder_id").Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("credential.manager: reading the holders of credential %s: %w", id, err)
	}
	holders := make([]credential.Holder, 0, len(rows))
	for _, row := range rows {
		holders = append(holders, credential.Holder{Kind: row.HolderKind, ID: row.HolderID})
	}
	return holders, nil
}

// renewBump raises the change sequences of holders through the changes seam,
// which is what locks their holder rows. A transaction locks credential rows,
// then holder rows, then use rows, so it is called after the credential row is
// locked and before any use row is written.
func (m *manager) renewBump(tx *gorm.DB, tenantID string, holders []credential.Holder) error {
	if len(holders) == 0 {
		return nil
	}
	if err := m.changes.bump(tx, tenantID, holders); err != nil {
		return fmt.Errorf("credential.manager: bumping the holders: %w", err)
	}
	return nil
}

// valueHolders returns the holders that use the attempt's value: the use's
// holder for a value issued per holder, every holder referring to the
// credential for a shared one.
func (r renewEntry) valueHolders(tx *gorm.DB, a *renewAttempt) ([]credential.Holder, error) {
	if a.use != nil {
		return []credential.Holder{{Kind: a.use.HolderKind, ID: a.use.HolderID}}, nil
	}
	return renewHolders(tx, a.target.tenant, a.cred.ID)
}

// renewInvalidate makes credential id of tenantID invalid for reason in tx
// while it is valid and its row meets every condition in also: it stages the
// invalidated event, bumps the holders that use it, writes the audit row and
// logs a Warn once tx commits. It reports whether the credential was
// invalidated. tx must come from manager.transact and must not yet have locked
// or written a holder or use row.
func (m *manager) renewInvalidate(ctx context.Context, tx *gorm.DB, tenantID, id, reason string,
	also ...func(*gorm.DB) *gorm.DB,
) (bool, error) {
	result := tx.Model(&credentialRow{}).
		Where("tenant_id = ? AND id = ? AND state = ?", tenantID, id, string(credential.StateValid)).Scopes(also...).
		Updates(map[string]any{"state": string(credential.StateInvalid), "invalid_reason": reason})
	if result.Error != nil {
		return false, fmt.Errorf("credential.manager: invalidating credential %s: %w", id, result.Error)
	}
	if result.RowsAffected == 0 {
		return false, nil
	}
	err := m.changes.stage(tx, event.Event{
		Type:     credential.EventCredentialInvalidated,
		TenantID: tenantID,
		Payload:  credential.CredentialInvalidated{CredentialID: id, Reason: reason},
	})
	if err != nil {
		return false, fmt.Errorf("credential.manager: staging the invalidation of credential %s: %w", id, err)
	}
	holders, err := renewHolders(tx, tenantID, id)
	if err != nil {
		return false, err
	}
	if err = m.renewBump(tx, tenantID, holders); err != nil {
		return false, fmt.Errorf("credential.manager: invalidating credential %s: %w", id, err)
	}
	if err = m.writeAudit(ctx, tx, auditEntry{Action: auditInvalidated, CredentialID: id}); err != nil {
		return false, err
	}
	err = m.changes.afterCommit(tx, func() {
		m.logger.Warn("credential.manager: a credential became invalid",
			slog.String("credential_id", id), slog.String("tenant_id", tenantID), slog.String("reason", reason))
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

// commitRenewal commits the result of a leased attempt and releases its lease.
// It runs to its end even when the caller's context has ended, so that a new
// original the third party handed back is not lost. A background attempt that
// failed once ctx was canceled goes to commitStopped instead.
func (r renewEntry) commitRenewal(ctx context.Context, a *renewAttempt, res renewResult) error {
	stopped := res.err != nil && a.mode == renewBackground && errors.Is(ctx.Err(), context.Canceled)
	ctx = context.WithoutCancel(ctx)
	if stopped {
		return r.commitStopped(ctx, a, res)
	}
	var err error
	switch {
	case a.kind.Renewer == nil:
		err = r.commitRefresh(ctx, a, res)
	case res.err == nil:
		err = r.commitValue(ctx, a, res)
	default:
		err = r.commitFailure(ctx, a, res)
	}
	if err != nil {
		return errors.Join(err, r.releaseLease(r.session(ctx), a))
	}
	return nil
}

// commitStopped releases the lease of a background attempt interrupted by the
// module stopping and writes nothing else: the attempt is not counted, backs
// nothing off and notifies no one. A renewal counts under renewalCanceled.
func (r renewEntry) commitStopped(ctx context.Context, a *renewAttempt, res renewResult) error {
	if a.kind.Renewer != nil {
		r.m.recordRenewal(ctx, a.cred.Kind, renewalCanceled, res.started)
	}
	r.m.logger.Debug("credential.manager: a renewal was interrupted by the stop and is not counted",
		slog.String("credential_id", a.cred.ID))
	return r.releaseLease(r.session(ctx), a)
}

// renewDisposition is which of the commit's cases held.
type renewDisposition int

const (
	// renewWritten is a result written down.
	renewWritten renewDisposition = iota
	// renewCredentialGone is a credential row that is gone or being deleted.
	renewCredentialGone
	// renewLeaseLost is a lease row that is gone or carries another token.
	renewLeaseLost
)

// commitValue commits a value the renewer issued.
func (r renewEntry) commitValue(ctx context.Context, a *renewAttempt, res renewResult) error {
	r.m.recordRenewal(ctx, a.cred.Kind, renewalOK, res.started)
	var disposition renewDisposition
	err := r.m.transact(tenant.CrossTenant(ctx), func(tx *gorm.DB) error {
		locked, err := r.lockRows(tx, a)
		switch {
		case err != nil:
			return err
		case !locked.found || locked.cred.Deleting:
			disposition = renewCredentialGone
			return nil
		case !locked.leased:
			disposition = renewLeaseLost
			return nil
		}
		disposition = renewWritten
		return r.writeValue(ctx, tx, a, locked, res)
	})
	if errors.Is(err, errRenewLeaseLost) {
		disposition, err = renewLeaseLost, nil
	}
	if err != nil {
		return fmt.Errorf("credential.manager: committing the renewal of credential %s: %w", a.cred.ID, err)
	}
	switch disposition {
	case renewCredentialGone:
		r.disposeOrphan(ctx, a, res.renewed)
	case renewLeaseLost:
		if a.use != nil {
			r.revokeOrphan(ctx, a, res.renewed)
		}
	case renewWritten:
	}
	return nil
}

// writeValue writes the issued value, the renewal instants and what the
// renewer handed back about the original, clears the failure columns and the
// lease, moves the previous unexpired value issued per holder into the
// revocations table, bumps the holders of the value and writes the audit row.
func (r renewEntry) writeValue(ctx context.Context, tx *gorm.DB, a *renewAttempt, locked renewLocked, res renewResult) error {
	renewed := res.renewed
	returned := res.returned.UnixMilli()
	issued := returned
	if !renewed.IssuedAt.IsZero() {
		issued = renewed.IssuedAt.UnixMilli()
	}
	var expires *int64
	if !renewed.ExpiresAt.IsZero() {
		expires = new(renewed.ExpiresAt.UnixMilli())
	}
	fields := renewed.Fields
	if fields == nil {
		fields = map[string][]byte{}
	}
	value, err := encodeObject("value", fields)
	if err != nil {
		return err
	}

	version := locked.cred.Version
	credColumns := map[string]any{"renewed_at": returned}
	if renewed.State != nil {
		state, stateErr := encodeObject("fields", renewed.State)
		if stateErr != nil {
			return stateErr
		}
		version++
		credColumns["fields"] = state
		credColumns["version"] = version
	}
	if renewed.Account != "" {
		credColumns["account"] = renewed.Account
	}
	if renewed.Deadline != nil {
		credColumns["expires_at"] = renewed.Deadline.UnixMilli()
	}
	valueColumns := map[string]any{
		"value": value, "value_issued_at": issued, "value_expires_at": expires, "renewed_at": returned,
		"attempts": 0, "next_attempt_at": nil, "last_error": "", "failure_notified": false,
		"lease_holder": "", "lease_until": nil,
	}
	previous := locked.value()

	if a.use == nil {
		maps.Copy(credColumns, valueColumns)
		if err = r.updateLeaseRow(tx, a, credColumns); err != nil {
			return err
		}
	} else {
		err = tx.Model(&credentialRow{}).Where("tenant_id = ? AND id = ?", a.target.tenant, a.cred.ID).
			Updates(credColumns).Error
		if err != nil {
			return fmt.Errorf("credential.manager: writing the renewal of credential %s: %w", a.cred.ID, err)
		}
	}
	holders, err := r.valueHolders(tx, a)
	if err != nil {
		return err
	}
	if err = r.m.renewBump(tx, a.target.tenant, holders); err != nil {
		return fmt.Errorf("credential.manager: writing the renewal of credential %s: %w", a.cred.ID, err)
	}

	detail := map[string]string(nil)
	if a.use == nil {
		err = tx.Model(&useRow{}).
			Where("tenant_id = ? AND credential_id = ? AND credential_deleted = ?", a.target.tenant, a.cred.ID, false).
			Updates(map[string]any{"renewed_at": returned, "version": version}).Error
		if err != nil {
			return fmt.Errorf("credential.manager: writing the renewal on the uses of credential %s: %w", a.cred.ID, err)
		}
	} else {
		valueColumns["version"] = version
		if err = r.updateLeaseRow(tx, a, valueColumns); err != nil {
			return err
		}
		if previous.unexpired(r.m.clock.Now()) {
			if err = r.retire(tx, a, locked); err != nil {
				return err
			}
		}
		detail = map[string]string{"holder_kind": a.use.HolderKind, "holder_id": a.use.HolderID}
	}

	action := auditValueRenewed
	if previous.issuedAt == nil {
		action = auditValueIssued
	}
	return r.m.writeAudit(ctx, tx, auditEntry{Action: action, CredentialID: a.cred.ID, Detail: detail})
}

// retire moves the use's previous value, with the original it was issued
// under, into the revocations table, not marked to be revoked.
func (r renewEntry) retire(tx *gorm.DB, a *renewAttempt, locked renewLocked) error {
	row := revocationRow{
		TenantID:       tenant.ID(a.target.tenant),
		ID:             uuid.NewString(),
		CredentialID:   a.cred.ID,
		HolderKind:     locked.use.HolderKind,
		HolderID:       locked.use.HolderID,
		Alias:          locked.use.Alias,
		Kind:           locked.cred.Kind,
		State:          locked.cred.Fields,
		Value:          locked.use.Value,
		ValueExpiresAt: locked.use.ValueExpiresAt,
	}
	if err := tx.Create(&row).Error; err != nil {
		return fmt.Errorf("credential.manager: retiring the previous value of credential %s: %w", a.cred.ID, err)
	}
	return nil
}

// disposeOrphan hands what a renewal of a credential that is gone or being
// deleted produced to the renewer: the new original to Discard and, for a
// value issued per holder, the new value to Revoke; a shared value goes to
// Discard with the original.
func (r renewEntry) disposeOrphan(ctx context.Context, a *renewAttempt, renewed credential.Renewed) {
	support := r.m.kinds.support(ctx, a.cred.Kind, a.target.tenant, a.cred.Provider)
	callCtx, cancel := clock.WithTimeout(ctx, r.m.clock, r.m.tunables.renewTimeout(ctx))
	defer cancel()
	if a.use == nil {
		r.logDisposal(a, a.kind.Renewer.Discard(callCtx, support, r.orphanState(a, renewed), renewed.Fields))
		return
	}
	if renewed.State != nil {
		r.logDisposal(a, a.kind.Renewer.Discard(callCtx, support, renewed.State, nil))
	}
	r.logDisposal(a, a.kind.Renewer.Revoke(callCtx, support, r.orphanState(a, renewed), renewed.Fields))
}

// revokeOrphan revokes the value issued per holder by a renewal whose lease
// was lost.
func (r renewEntry) revokeOrphan(ctx context.Context, a *renewAttempt, renewed credential.Renewed) {
	support := r.m.kinds.support(ctx, a.cred.Kind, a.target.tenant, a.cred.Provider)
	callCtx, cancel := clock.WithTimeout(ctx, r.m.clock, r.m.tunables.renewTimeout(ctx))
	defer cancel()
	r.logDisposal(a, a.kind.Renewer.Revoke(callCtx, support, r.orphanState(a, renewed), renewed.Fields))
}

// orphanState is the original an orphaned value was issued under: the new one
// when the renewer handed one back, the one it was given otherwise.
func (r renewEntry) orphanState(a *renewAttempt, renewed credential.Renewed) map[string][]byte {
	if renewed.State != nil {
		return renewed.State
	}
	state, err := decodeObject[[]byte](a.cred.ID, "fields", a.cred.Fields)
	if err != nil {
		return nil
	}
	return state
}

func (r renewEntry) logDisposal(a *renewAttempt, err error) {
	if err != nil {
		r.m.logger.Warn("credential.manager: an orphaned renewal result could not be disposed of at the third party",
			slog.String("credential_id", a.cred.ID), slog.String("cause", renewCauseUpstream))
	}
}

// commitFailure records a failed renewal on the attempt's rows and answers
// what the renewer seam answers for it.
func (r renewEntry) commitFailure(ctx context.Context, a *renewAttempt, res renewResult) error {
	cause, outcome := renewCauseUpstream, renewalRetry
	switch {
	case errors.Is(res.err, credential.ErrRejected):
		cause, outcome = renewReasonRejected, renewalRejected
	case errors.Is(res.err, credential.ErrBadParams):
		cause, outcome = renewCauseBadParams, renewalBadParams
	}
	r.m.recordRenewal(ctx, a.cred.Kind, outcome, res.started)

	now := r.m.clock.Now()
	previous := a.value()
	var attempts int64
	written, notified := false, false
	err := r.m.transact(tenant.CrossTenant(ctx), func(tx *gorm.DB) error {
		locked, err := r.lockRows(tx, a)
		if err != nil || !locked.found || locked.cred.Deleting || !locked.leased {
			return err
		}
		previous = locked.value()
		leaseAttempts, notifiedBefore := locked.cred.Attempts, locked.cred.FailureNotified
		if locked.use != nil {
			leaseAttempts, notifiedBefore = locked.use.Attempts, locked.use.FailureNotified
		}
		attempts = leaseAttempts + 1
		leaseColumns := map[string]any{
			"attempts":        attempts,
			"next_attempt_at": now.Add(renewBackoff(attempts)).UnixMilli(),
			"lease_holder":    "",
			"lease_until":     nil,
		}
		if cause != renewReasonRejected {
			leaseColumns["last_error"] = cause
		}

		if cause == renewReasonRejected {
			if _, err = r.m.renewInvalidate(ctx, tx, a.target.tenant, a.cred.ID, renewReasonRejected); err != nil {
				return err
			}
		} else if cause == renewCauseUpstream && a.use != nil {
			err = tx.Model(&credentialRow{}).Where("tenant_id = ? AND id = ?", a.target.tenant, a.cred.ID).
				Update("last_error", cause).Error
			if err != nil {
				return fmt.Errorf("credential.manager: recording the failure of credential %s: %w", a.cred.ID, err)
			}
		}

		if !previous.unexpired(now) && !notifiedBefore {
			holders, holdersErr := r.valueHolders(tx, a)
			if holdersErr != nil {
				return holdersErr
			}
			err = r.m.changes.stage(tx, event.Event{
				Type:     credential.EventRenewalFailed,
				TenantID: a.target.tenant,
				Payload:  credential.RenewalFailed{CredentialID: a.cred.ID, Holders: holders},
			})
			if err != nil {
				return fmt.Errorf("credential.manager: staging the renewal failure of credential %s: %w", a.cred.ID, err)
			}
			leaseColumns["failure_notified"] = true
			notified = true
		}
		written = true
		return r.updateLeaseRow(tx, a, leaseColumns)
	})
	if errors.Is(err, errRenewLeaseLost) {
		written, notified, err = false, false, nil
	}
	if err != nil {
		return fmt.Errorf("credential.manager: recording the failed renewal of credential %s: %w", a.cred.ID, err)
	}

	holderKind, holderID := "", ""
	if a.use != nil {
		holderKind, holderID = a.use.HolderKind, a.use.HolderID
	}
	if written && cause != renewReasonRejected {
		r.m.logger.Warn("credential.manager: a renewal failed",
			slog.String("credential_id", a.cred.ID), slog.String("holder_kind", holderKind),
			slog.String("holder_id", holderID), slog.String("cause", cause), slog.Int64("attempts", attempts))
	}
	if notified {
		r.m.logger.Error("credential.manager: a value expired and could not be renewed",
			slog.String("credential_id", a.cred.ID), slog.String("holder_kind", holderKind),
			slog.String("holder_id", holderID))
	}
	if a.mode == renewBackground || cause == renewReasonRejected || previous.unexpired(now) {
		return nil
	}
	return renewFailure(cause)
}

// commitRefresh releases the lease of a directory refresh and records its
// outcome on the credential row: a success clears the failure columns, a
// failure is counted and backed off. A failed refresh is not answered to the
// caller; only an error writing the outcome is.
func (r renewEntry) commitRefresh(ctx context.Context, a *renewAttempt, res renewResult) error {
	if res.err == nil {
		err := r.updateLeaseRow(r.session(ctx), a, map[string]any{
			"attempts": 0, "last_error": "", "next_attempt_at": nil, "lease_holder": "", "lease_until": nil,
		})
		if errors.Is(err, errRenewLeaseLost) {
			return nil
		}
		return err
	}
	now := r.m.clock.Now()
	written := false
	err := r.m.transact(tenant.CrossTenant(ctx), func(tx *gorm.DB) error {
		locked, err := r.lockRows(tx, a)
		if err != nil || !locked.found || locked.cred.Deleting || !locked.leased {
			return err
		}
		attempts := locked.cred.Attempts + 1
		written = true
		return r.updateLeaseRow(tx, a, map[string]any{
			"attempts":        attempts,
			"last_error":      renewCauseUpstream,
			"next_attempt_at": now.Add(renewBackoff(attempts)).UnixMilli(),
			"lease_holder":    "",
			"lease_until":     nil,
		})
	})
	if errors.Is(err, errRenewLeaseLost) {
		written, err = false, nil
	}
	if err != nil {
		return fmt.Errorf("credential.manager: recording the failed refresh of credential %s: %w", a.cred.ID, err)
	}
	if written {
		cause := renewCauseUpstream
		if errors.Is(res.err, errRefreshRecord) {
			cause = renewCauseRecordFailed
		}
		r.m.logger.Warn("credential.manager: a directory credential could not be refreshed",
			slog.String("credential_id", a.cred.ID), slog.String("cause", cause))
	}
	return nil
}
