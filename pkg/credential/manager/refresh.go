package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/tenant"
)

// The outcomes of a refresh, the outcome attribute of credential.refreshes.
const (
	refreshOutcomeOK       = "ok"
	refreshOutcomeFailed   = "failed"
	refreshOutcomeInvalid  = "invalid"
	refreshOutcomeCanceled = "canceled"
)

// The causes of a failed refresh: the cause field of its log line and the text
// of the error returned. They carry nothing of the tool's or the third party's
// output.
const (
	refreshCauseTimeout     = "timeout"
	refreshCauseCanceled    = "canceled"
	refreshCauseRejected    = "rejected"
	refreshCauseUnsupported = "unsupported"
	refreshCauseFailed      = "refresh-failed"
	refreshCauseRecord      = "record-failed"
)

// The reasons a credential is not refreshed by this module, the cause field of
// the Debug line.
const (
	refreshBlockedRunner   = "no-runner"
	refreshBlockedImage    = "no-image"
	refreshBlockedIdentity = "no-run-identity"
)

// refreshColumns are the columns of a credential row that deciding a refresh
// reads.
var refreshColumns = []string{
	"tenant_id", "id", "kind", "form", "state", "provider", "deleting",
	"created_at", "content_changed_at", "renewed_at", "run_uid", "run_gid",
}

// refreshDirectory refreshes the login in the directory of row when mode says
// it is due: in the foreground when the kind reports the token stale, in the
// background when the directory has gone idle. It does nothing and answers nil
// for a credential that is not a valid directory credential of a registered
// DirKind, is being deleted, or whose kind needs a runner this module cannot
// give it. The kind's Refresh gets the directory, the runner and a RunSpec
// carrying the configured image, the row's run identity, the directory and
// refresh-timeout. Whatever the refresh answers, the directory is inspected
// again afterwards. A success sets renewed_at and writes an audit row. A
// failure leaves the state as it is and answers an error that carries only the
// classified cause, wrapping context.DeadlineExceeded, context.Canceled,
// credential.ErrRejected or credential.ErrUnsupported when the refresh failed
// with one of them. A root that is not mounted answers an error wrapping
// credential.ErrUnsupported.
func (k *dirKeeper) refreshDirectory(ctx context.Context, given credentialRow, mode renewMode) error {
	m := k.m
	tenantID := string(given.TenantID)
	row, found, err := k.row(ctx, tenantID, given.ID, refreshColumns...)
	if err != nil {
		return fmt.Errorf("credential.manager: reading credential %s to refresh it: %w", given.ID, err)
	}
	if !found || row.Form != string(credential.FormDirectory) || row.Deleting ||
		row.State != string(credential.StateValid) {
		return nil
	}
	kind, known := m.kinds.lookup(row.Kind)
	if !known || kind.Dir == nil {
		return nil
	}
	if blocked := k.refreshBlocked(row, kind); blocked != "" {
		m.logger.Debug("credential.manager: a directory credential is not refreshed by this module",
			slog.String("credential_id", row.ID), slog.String("cause", blocked))
		return nil
	}
	if mode == renewBackground {
		now, nowErr := k.refreshNow(ctx)
		if nowErr != nil {
			return nowErr
		}
		if !refreshIdle(row, k.refreshIdleAfter(kind), now) {
			return nil
		}
	}

	path, err := k.ensure(ctx, tenantID, row.ID)
	if err != nil {
		return err
	}
	handle, closeDir, err := openDir(path)
	if err != nil {
		return fmt.Errorf("credential.manager: opening the directory of credential %s to refresh it: %w", row.ID, err)
	}
	defer func() { _ = closeDir() }()
	if mode == renewForeground {
		st, err := kind.Dir.Inspect(handle)
		if err != nil || !st.Stale {
			return nil
		}
	}

	spec := credential.RunSpec{
		Image:   m.cfg.kinds[row.Kind].image,
		User:    refreshUser(row),
		Dir:     credential.DirRef{Tenant: tenantID, Credential: row.ID, Path: path},
		Timeout: m.tunables.refreshTimeout(ctx),
	}
	support := m.kinds.support(ctx, row.Kind, tenantID, row.Provider)
	refreshErr := kind.Dir.Refresh(ctx, support, handle, m.runner, spec)
	return k.refreshSettle(ctx, row, mode, refreshErr)
}

// refreshSettle inspects the directory again after a refresh that answered
// refreshErr, then records the outcome: the metric, and on success renewed_at
// and the audit row. The inspection runs even when ctx has ended, because a
// failed or timed-out tool may have changed the directory; it waits for any
// other inspection of the credential first, and waiting and inspecting
// together take at most renew-timeout. An outcome that cannot be written down
// answers an error wrapping errRefreshRecord, and the renewal entry logs it. A
// background refresh that fails once ctx is canceled counts as canceled, not
// failed.
func (k *dirKeeper) refreshSettle(ctx context.Context, row credentialRow, mode renewMode, refreshErr error) error {
	m := k.m
	tenantID := string(row.TenantID)
	failed := refreshOutcomeFailed
	if mode == renewBackground && errors.Is(ctx.Err(), context.Canceled) {
		failed = refreshOutcomeCanceled
	}
	after := context.WithoutCancel(ctx)
	inspectCtx, cancel := context.WithTimeout(after, m.tunables.renewTimeout(after))
	err := k.inspectSerial(inspectCtx, tenantID, row.ID)
	cancel()
	if err != nil {
		m.recordRefresh(after, row.Kind, failed)
		k.refreshDebug(row.ID, refreshCauseRecord)
		return fmt.Errorf("credential.manager: inspecting credential %s after its refresh: %w: %w", row.ID, errRefreshRecord, err)
	}
	now, found, err := k.row(after, tenantID, row.ID, "id", "state")
	if err != nil {
		m.recordRefresh(after, row.Kind, failed)
		k.refreshDebug(row.ID, refreshCauseRecord)
		return fmt.Errorf("credential.manager: reading credential %s after its refresh: %w: %w", row.ID, errRefreshRecord, err)
	}
	invalid := found && now.State == string(credential.StateInvalid)

	if refreshErr != nil {
		outcome := failed
		if invalid {
			outcome = refreshOutcomeInvalid
		}
		m.recordRefresh(after, row.Kind, outcome)
		cause, sentinel := refreshClassify(refreshErr)
		k.refreshDebug(row.ID, cause)
		if sentinel == nil {
			return fmt.Errorf("credential.manager: refreshing credential %s: %s", row.ID, cause)
		}
		return fmt.Errorf("credential.manager: refreshing credential %s: %s: %w", row.ID, cause, sentinel)
	}
	if invalid {
		m.recordRefresh(after, row.Kind, refreshOutcomeInvalid)
		return nil
	}
	err = m.db.WithContext(tenant.CrossTenant(after)).Model(&credentialRow{}).
		Where("tenant_id = ? AND id = ? AND deleting = ?", tenantID, row.ID, false).
		Update("renewed_at", gorm.Expr(m.stmts.Now)).Error
	if err != nil {
		m.recordRefresh(after, row.Kind, failed)
		k.refreshDebug(row.ID, refreshCauseRecord)
		return fmt.Errorf("credential.manager: recording the refresh of credential %s: %w: %w", row.ID, errRefreshRecord, err)
	}
	m.recordRefresh(after, row.Kind, refreshOutcomeOK)
	_ = m.writeAudit(after, nil, auditEntry{Action: auditDirectoryRefreshed, CredentialID: row.ID})
	return nil
}

func (k *dirKeeper) refreshDebug(id, cause string) {
	k.m.logger.Debug("credential.manager: refreshing a directory credential failed",
		slog.String("credential_id", id), slog.String("cause", cause))
}

func (k *dirKeeper) refreshWarn(id, cause string) {
	k.m.logger.Warn("credential.manager: refreshing a directory credential failed",
		slog.String("credential_id", id), slog.String("cause", cause))
}

// refreshClassify returns the cause of a failed refresh and the sentinel among
// the context errors, credential.ErrRejected and credential.ErrUnsupported
// that err wraps, nil when it wraps none.
func refreshClassify(err error) (string, error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return refreshCauseTimeout, context.DeadlineExceeded
	case errors.Is(err, context.Canceled):
		return refreshCauseCanceled, context.Canceled
	case errors.Is(err, credential.ErrRejected):
		return refreshCauseRejected, credential.ErrRejected
	case errors.Is(err, credential.ErrUnsupported):
		return refreshCauseUnsupported, credential.ErrUnsupported
	default:
		return refreshCauseFailed, nil
	}
}

// refreshBlocked returns why this module cannot refresh row of kind, empty
// when it can: a kind that runs the official tool needs the runner, the
// configured image and the run identity recorded on the row. row holds
// refreshColumns.
func (k *dirKeeper) refreshBlocked(row credentialRow, kind credential.Kind) string {
	if !kind.Dir.NeedsRunner() {
		return ""
	}
	switch {
	case k.m.runner == nil:
		return refreshBlockedRunner
	case k.m.cfg.kinds[row.Kind].image == "":
		return refreshBlockedImage
	case row.RunUID == nil || row.RunGID == nil:
		return refreshBlockedIdentity
	}
	return ""
}

// refreshIdleAfter returns how long a directory of kind goes idle before it is
// refreshed: kinds.<kind>.idle-after, or the kind's own value when that is
// zero. Zero or less means it is never refreshed for idleness.
func (k *dirKeeper) refreshIdleAfter(kind credential.Kind) time.Duration {
	if d := k.m.cfg.kinds[kind.Name].idleAfter; d != 0 {
		return d
	}
	return kind.Dir.IdleAfter()
}

// refreshIdle reports whether row has been idle for interval at now, in epoch
// milliseconds of the database's clock. Idleness counts from the later of the
// last content change and the last successful refresh, or from the creation
// when neither has happened. An interval of zero or less is never reached.
func refreshIdle(row credentialRow, interval time.Duration, now int64) bool {
	if interval <= 0 {
		return false
	}
	since := row.CreatedAt
	if row.ContentChangedAt != nil {
		since = max(since, *row.ContentChangedAt)
	}
	if row.RenewedAt != nil {
		since = max(since, *row.RenewedAt)
	}
	return now-since >= interval.Milliseconds()
}

// refreshNow reads the database's present instant in epoch milliseconds, the
// clock content_changed_at and renewed_at are written with.
func (k *dirKeeper) refreshNow(ctx context.Context) (int64, error) {
	var now int64
	if err := k.m.db.WithContext(ctx).Raw("SELECT " + k.m.stmts.Now).Row().Scan(&now); err != nil {
		return 0, fmt.Errorf("credential.manager: reading the database clock: %w", err)
	}
	return now, nil
}

// refreshUser returns the run identity recorded on row; a column that is not
// set reads as zero.
func refreshUser(row credentialRow) credential.User {
	var u credential.User
	if row.RunUID != nil {
		u.UID = int(*row.RunUID)
	}
	if row.RunGID != nil {
		u.GID = int(*row.RunGID)
	}
	return u
}
