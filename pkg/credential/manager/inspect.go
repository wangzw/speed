package manager

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"sync"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/credential"
	"github.com/vislake/speed/pkg/credential/internal/nofollow"
	"github.com/vislake/speed/pkg/event"
	"github.com/vislake/speed/pkg/tenant"
)

// The reasons a directory credential becomes invalid.
const (
	inspectReasonRejected  = "rejected"
	inspectReasonLoggedOut = "logged-out"
)

// The causes of the log line written when a credential directory cannot be
// read. They carry nothing a path or an error text would.
const (
	inspectCauseNotDirectory = "not-a-directory"
	inspectCausePermission   = "permission-denied"
	inspectCauseSymlink      = "symlink"
	inspectCauseNotRegular   = "not-regular"
	inspectCauseKindFailed   = "inspect-failed"
)

// inspectUnreadable remembers, in this process only, the credentials whose
// directory could not be read at the last inspection, so that the Warn is
// written when a directory turns unreadable and not at every inspection. The
// zero value is ready to use and it is safe for concurrent use.
type inspectUnreadable struct {
	mu   sync.Mutex
	keys map[string]bool
}

// mark records key as unreadable and reports whether it was readable before.
func (u *inspectUnreadable) mark(key string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.keys[key] {
		return false
	}
	if u.keys == nil {
		u.keys = map[string]bool{}
	}
	u.keys[key] = true
	return true
}

func (u *inspectUnreadable) forget(key string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.keys, key)
}

// inspectCause classifies why a credential directory could not be read.
func inspectCause(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return inspectCausePermission
	case errors.Is(err, nofollow.ErrSymlink):
		return inspectCauseSymlink
	case errors.Is(err, nofollow.ErrNotRegular):
		return inspectCauseNotRegular
	default:
		return dirCauseUnreadable
	}
}

// inspectOutcome is what an inspection writes besides the digest.
type inspectOutcome struct {
	state  string
	reason string
	// columns are the state columns to write; nil writes none.
	columns map[string]any
	// accountChanged says the kind reports another account than the one
	// recorded, both being known.
	accountChanged bool
}

// inspectCredential turns the content of a directory credential's directory
// into the row's state, snapshot and digest, staging the events a change
// calls for. It does nothing for a credential that does not exist, is not a
// directory credential, is being deleted or has a kind that is not
// registered, nor while the root is not mounted. A missing directory is
// rebuilt through ensure and the row is left as it is. A directory that cannot
// be read leaves the row as it is and answers nil, logging a Warn only when it
// was readable at the previous inspection. When another replica updates the
// row first the inspection ends silently. The whole inspection is bounded by
// renew-timeout, and it answers an error only when the row cannot be read or
// written or the directory cannot be rebuilt.
func (k *dirKeeper) inspectCredential(ctx context.Context, tenantID, id string) error {
	m := k.m
	ctx, cancel := context.WithTimeout(ctx, m.tunables.renewTimeout(ctx))
	defer cancel()

	row, found, err := k.row(ctx, tenantID, id,
		"id", "kind", "form", "state", "invalid_reason", "account", "content_digest", "deleting")
	if err != nil {
		return fmt.Errorf("credential.manager: reading credential %s to inspect it: %w", id, err)
	}
	if !found || row.Form != string(credential.FormDirectory) || row.Deleting {
		return nil
	}
	kind, known := m.kinds.lookup(row.Kind)
	if !known {
		m.logger.Debug("credential.manager: a directory credential of a kind that is not registered is not inspected",
			slog.String("credential_id", id), slog.String("kind", row.Kind))
		return nil
	}
	rel, err := k.locate(ctx, tenantID, id)
	switch {
	case errors.Is(err, errDirRootUnmounted):
		return nil
	case err != nil:
		return err
	}

	handle, closeDir, missing, err := k.inspectOpen(rel, tenantID, id)
	switch {
	case missing:
		_, err = k.ensure(ctx, tenantID, id)
		return err
	case err != nil:
		return nil
	}
	defer func() { _ = closeDir() }()
	var paths []string
	if kind.Dir != nil {
		paths = kind.Dir.Files()
	}
	content, err := snapshotCollect(handle, paths, m.tunables.snapshotLimit(ctx))
	if err != nil {
		k.inspectUnreadableNow(tenantID, id, inspectCause(err))
		return nil
	}
	if content.digest == row.ContentDigest {
		k.unreadable.forget(tenantID + "/" + id)
		return nil
	}
	if content.skipped > 0 {
		m.logger.Warn("credential.manager: entries of a credential directory that are not regular files were skipped",
			slog.String("credential_id", id))
	}
	if content.overLimit {
		m.logger.Warn("credential.manager: the content of a credential directory is over snapshot-limit and no snapshot was kept",
			slog.String("credential_id", id), slog.Int64("bytes", content.bytes))
	}

	snapshot, err := inspectSnapshot(id, content)
	if err != nil {
		return err
	}
	outcome, err := inspectJudge(row, kind, handle, content, snapshot)
	if err != nil {
		k.inspectUnreadableNow(tenantID, id, inspectCauseKindFailed)
		return nil
	}
	k.unreadable.forget(tenantID + "/" + id)
	won, err := k.inspectWrite(ctx, tenantID, row, content, outcome)
	if err != nil || !won {
		return err
	}
	if outcome.accountChanged {
		m.logger.Warn("credential.manager: the account of a directory credential changed",
			slog.String("credential_id", id))
	}
	if outcome.state == string(credential.StateInvalid) && row.State != outcome.state {
		m.logger.Warn("credential.manager: a credential became invalid",
			slog.String("credential_id", id), slog.String("tenant_id", tenantID), slog.String("reason", outcome.reason))
		_ = m.writeAudit(ctx, nil, auditEntry{
			Action:       auditInvalidated,
			CredentialID: id,
			Detail:       map[string]string{"reason": outcome.reason},
		})
	}
	return nil
}

// inspectOpen opens the credential directory at rel, reporting missing when
// it does not exist. A directory that is there but cannot be opened, or is not
// a directory, is recorded as unreadable and answers the error.
func (k *dirKeeper) inspectOpen(rel, tenantID, id string) (*dirHandle, func() error, bool, error) {
	base, err := k.openBase()
	if err != nil {
		k.inspectUnreadableNow(tenantID, id, inspectCause(err))
		return nil, nil, false, err
	}
	info, err := base.Lstat(rel)
	_ = base.Close()
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, true, nil
	case err != nil:
		k.inspectUnreadableNow(tenantID, id, inspectCause(err))
		return nil, nil, false, err
	case !info.IsDir():
		k.inspectUnreadableNow(tenantID, id, inspectCauseNotDirectory)
		return nil, nil, false, fmt.Errorf("credential.manager: %s is a %v, not a directory", rel, info.Mode().Type())
	}
	handle, closeDir, err := openDir(k.hostPath(tenantID, id))
	if err != nil {
		k.inspectUnreadableNow(tenantID, id, inspectCause(err))
		return nil, nil, false, err
	}
	return handle, closeDir, false, nil
}

// inspectUnreadableNow records that the credential's directory cannot be read
// and logs it when it could be read before.
func (k *dirKeeper) inspectUnreadableNow(tenantID, id, cause string) {
	if k.unreadable.mark(tenantID + "/" + id) {
		k.m.logger.Warn("credential.manager: a credential directory could not be read",
			slog.String("credential_id", id), slog.String("cause", cause))
	}
}

// inspectJudge decides the state the content gives the credential, with
// snapshot as the snapshot a valid state keeps. A generic kind is valid when
// the content holds a file and empty otherwise; a DirKind says through
// Inspect on dir, whose error is returned.
func inspectJudge(row credentialRow, kind credential.Kind, dir *dirHandle, content snapshotContent, snapshot string) (inspectOutcome, error) {
	if kind.Dir == nil {
		state := string(credential.StateEmpty)
		if len(content.files) > 0 || content.overLimit {
			state = string(credential.StateValid)
		}
		return inspectOutcome{state: state, columns: map[string]any{
			"state": state, "invalid_reason": "", "snapshot": snapshot,
		}}, nil
	}
	st, err := kind.Dir.Inspect(dir)
	if err != nil {
		return inspectOutcome{}, err
	}
	switch {
	case st.Login == credential.LoginUsable:
		var expires any
		if st.Deadline != nil {
			expires = st.Deadline.UnixMilli()
		}
		return inspectOutcome{
			state: string(credential.StateValid),
			columns: map[string]any{
				"state": string(credential.StateValid), "invalid_reason": "",
				"account": st.Account, "expires_at": expires, "snapshot": snapshot,
			},
			accountChanged: row.Account != "" && st.Account != "" && st.Account != row.Account,
		}, nil
	case st.Login == credential.LoginDead:
		return inspectInvalid(inspectReasonRejected), nil
	case row.State == string(credential.StateValid):
		return inspectInvalid(inspectReasonLoggedOut), nil
	default:
		return inspectOutcome{state: row.State, reason: row.InvalidReason}, nil
	}
}

func inspectInvalid(reason string) inspectOutcome {
	return inspectOutcome{
		state:  string(credential.StateInvalid),
		reason: reason,
		columns: map[string]any{
			"state": string(credential.StateInvalid), "invalid_reason": reason, "snapshot": "",
		},
	}
}

// inspectSnapshot encodes the snapshot of content; content over the limit
// keeps none.
func inspectSnapshot(id string, content snapshotContent) (string, error) {
	if content.overLimit {
		return "", nil
	}
	files := content.files
	if files == nil {
		files = []snapshotFile{}
	}
	snapshot, err := encodeSnapshot(files)
	if err != nil {
		return "", fmt.Errorf("credential.manager: encoding the snapshot of %s: %w", id, err)
	}
	return snapshot, nil
}

// inspectWrite writes the new digest and the outcome on condition that the
// row still holds the digest read before, and reports whether it did. A
// change of state or reason raises the sequence of every holder that uses the
// credential and stages its events in the same transaction.
func (k *dirKeeper) inspectWrite(ctx context.Context, tenantID string, row credentialRow, content snapshotContent, outcome inspectOutcome) (bool, error) {
	m := k.m
	columns := map[string]any{
		"content_digest":     content.digest,
		"content_changed_at": gorm.Expr(m.stmts.Now),
		"version":            gorm.Expr("version + 1"),
	}
	maps.Copy(columns, outcome.columns)
	stateChanged := outcome.state != row.State || outcome.reason != row.InvalidReason
	won := false
	err := m.transact(tenant.CrossTenant(ctx), func(tx *gorm.DB) error {
		res := tx.Model(&credentialRow{}).
			Where("tenant_id = ? AND id = ? AND content_digest = ? AND deleting = ?", tenantID, row.ID, row.ContentDigest, false).
			Updates(columns)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		won = true
		if stateChanged {
			holders, err := inspectHolders(tx, tenantID, row.ID)
			if err != nil {
				return err
			}
			if len(holders) > 0 {
				if err = m.changes.bump(tx, tenantID, holders); err != nil {
					return err
				}
			}
			if outcome.state == string(credential.StateInvalid) {
				err = m.changes.stage(tx, event.Event{
					Type:     credential.EventCredentialInvalidated,
					TenantID: tenantID,
					Payload:  credential.CredentialInvalidated{CredentialID: row.ID, Reason: outcome.reason},
				})
				if err != nil {
					return err
				}
			}
		}
		if outcome.accountChanged {
			return m.changes.stage(tx, event.Event{
				Type:     credential.EventAccountChanged,
				TenantID: tenantID,
				Payload:  credential.AccountChanged{CredentialID: row.ID},
			})
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("credential.manager: recording the content of credential %s: %w", row.ID, err)
	}
	return won, nil
}

// inspectHolders returns the holders whose uses point at the credential,
// ordered and without repeats.
func inspectHolders(tx *gorm.DB, tenantID, id string) ([]credential.Holder, error) {
	var uses []useRow
	err := tx.Model(&useRow{}).
		Distinct("holder_kind", "holder_id").
		Where("tenant_id = ? AND credential_id = ?", tenantID, id).
		Order("holder_kind, holder_id").
		Find(&uses).Error
	if err != nil {
		return nil, err
	}
	holders := make([]credential.Holder, 0, len(uses))
	for _, u := range uses {
		holders = append(holders, credential.Holder{Kind: u.HolderKind, ID: u.HolderID})
	}
	return holders, nil
}
