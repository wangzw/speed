package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
	"github.com/vislake/speed/pkg/tenant"
)

// Run implements sandbox.Sandboxes. It records the command in the sandbox's
// transaction, then asks the supervisor to start it. A failed or unfinished
// call leaves the row running and returns the command with the error.
func (m *manager) Run(ctx context.Context, id string, spec sandbox.CommandSpec) (cmd sandbox.Command, err error) {
	defer func() { m.recordOperation(ctx, "Run", err) }()
	if err = validateRunSpec(spec); err != nil {
		return sandbox.Command{}, err
	}
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return sandbox.Command{}, err
	}
	spec.Timeout = runTimeoutCeil(spec.Timeout)
	timeout := spec.Timeout
	if timeout == 0 && !spec.NoTimeout {
		if timeout, err = m.tunables.commandTimeout(ctx); err != nil {
			return sandbox.Command{}, fmt.Errorf("%w: reading command-timeout: %w", sandbox.ErrRuntimeUnavailable, err)
		}
		timeout = runTimeoutCeil(timeout)
	}
	grace := m.tunables.cancelGrace(ctx)
	limit := m.tunables.recordLimit(ctx)
	if err = checkRunHeaderSize(spec, timeout, grace, limit); err != nil {
		return sandbox.Command{}, err
	}

	row, generation, err := m.recordCommand(ctx, tenantID, id, spec, timeout)
	if err != nil {
		return sandbox.Command{}, err
	}
	cmd, err = row.view()
	if err != nil || row.State == rowCommandFinished {
		return cmd, err
	}
	return cmd, m.startCommand(ctx, tenantID, row, spec, generation, grace, limit)
}

// validateRunSpec rejects a spec the supervisor would refuse, before anything
// is stored.
func validateRunSpec(spec sandbox.CommandSpec) error {
	switch {
	case len(spec.Argv) == 0:
		return fmt.Errorf("%w: argv is empty", sandbox.ErrInvalidRequest)
	case spec.TTY != nil && (spec.TTY.Rows == 0 || spec.TTY.Cols == 0):
		return fmt.Errorf("%w: the terminal needs at least one row and one column", sandbox.ErrInvalidRequest)
	case spec.Timeout < 0:
		return fmt.Errorf("%w: timeout %s is negative", sandbox.ErrInvalidRequest, spec.Timeout)
	case spec.NoTimeout && spec.Timeout != 0:
		return fmt.Errorf("%w: timeout %s is given together with no-timeout", sandbox.ErrInvalidRequest, spec.Timeout)
	case spec.Dir != "" && !path.IsAbs(spec.Dir):
		return fmt.Errorf("%w: dir is not an absolute path", sandbox.ErrInvalidRequest)
	}
	for key := range spec.Env {
		if key == "" || strings.Contains(key, "=") {
			return fmt.Errorf("%w: an environment name is empty or contains \"=\"", sandbox.ErrInvalidRequest)
		}
	}
	if err := newRunRequest(spec, 0, 1, 1, 1).Validate(); err != nil {
		return fmt.Errorf("%w: %w", sandbox.ErrInvalidRequest, err)
	}
	return nil
}

// runTimeoutCeil rounds a positive timeout up to whole milliseconds, the unit
// it is stored and sent in, so that no positive timeout becomes zero, which
// means no limit.
func runTimeoutCeil(d time.Duration) time.Duration {
	whole := d.Truncate(time.Millisecond)
	if whole < d && whole <= math.MaxInt64-time.Millisecond {
		whole += time.Millisecond
	}
	return whole
}

// checkRunHeaderSize rejects a spec whose request header cannot be sent. The
// generation is estimated at its largest value.
func checkRunHeaderSize(spec sandbox.CommandSpec, timeout, grace time.Duration, limit int64) error {
	payload, err := wire.EncodeMessage(newRunRequest(spec, math.MaxInt64, timeout, grace, limit))
	if err != nil {
		return fmt.Errorf("%w: %w", sandbox.ErrInvalidRequest, err)
	}
	if len(payload) > wire.MaxHeaderPayload {
		return fmt.Errorf("%w: the command is too large to send", sandbox.ErrInvalidRequest)
	}
	return nil
}

// newRunRequest builds the run header. Only the spec's own environment is sent;
// the image's and the declaration's are already in the compute instance.
func newRunRequest(spec sandbox.CommandSpec, generation int64, timeout, grace time.Duration,
	limit int64,
) wire.RunRequest {
	req := wire.RunRequest{
		Generation:  generation,
		Argv:        spec.Argv,
		Dir:         spec.Dir,
		Env:         spec.Env,
		Timeout:     timeout,
		CancelGrace: grace,
		RecordLimit: limit,
		NoOutput:    spec.NoOutput,
		Stdin:       spec.Stdin,
	}
	if req.Env == nil {
		req.Env = map[string]string{}
	}
	if spec.TTY != nil {
		req.TTY = &wire.TTYSize{Rows: spec.TTY.Rows, Cols: spec.TTY.Cols}
	}
	return req
}

// recordCommand stores the command, or finds the row the spec's idempotency key
// already names, and returns it with the sandbox's generation. A row that
// exists must carry the same spec.
func (m *manager) recordCommand(ctx context.Context, tenantID, sandboxID string, spec sandbox.CommandSpec,
	timeout time.Duration,
) (commandRow, int64, error) {
	var wanted, row commandRow
	var generation int64
	// Touching the sandbox row serializes the Runs on one sandbox, so a later
	// call finds the existing row at the key lookup; re-reading the key in a
	// second transaction after a unique violation is only a fallback.
	err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var now int64
		var err error
		if generation, now, err = m.touchRunningSandbox(tx, tenantID, sandboxID); err != nil {
			return err
		}
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("sandbox.manager: generating a command id: %w", err)
		}
		if wanted, err = newCommandRow(tenant.ID(tenantID), id.String(), sandboxID, spec, timeout, now); err != nil {
			return err
		}
		if spec.IdempotencyKey != "" {
			found, findErr := findKeyedCommand(tx, tenantID, sandboxID, spec.IdempotencyKey)
			if findErr == nil {
				row = found
				return nil
			}
			if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}
		}
		row = wanted
		return tx.Create(&row).Error
	})
	if errors.Is(err, gorm.ErrDuplicatedKey) && spec.IdempotencyKey != "" {
		err = m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var findErr error
			if generation, _, findErr = m.touchRunningSandbox(tx, tenantID, sandboxID); findErr != nil {
				return findErr
			}
			row, findErr = findKeyedCommand(tx, tenantID, sandboxID, spec.IdempotencyKey)
			return findErr
		})
	}
	if err != nil {
		return commandRow{}, 0, runCommandErr(sandboxID, err)
	}
	if row.ID != wanted.ID && !sameCommand(wanted, row) {
		return commandRow{}, 0, fmt.Errorf("%w: the idempotency key names a different command", sandbox.ErrIdempotencyConflict)
	}
	return row, generation, nil
}

// findKeyedCommand reads the command of a sandbox that holds the idempotency
// key.
func findKeyedCommand(tx *gorm.DB, tenantID, sandboxID, key string) (commandRow, error) {
	var row commandRow
	err := tx.Where("tenant_id = ? AND sandbox_id = ? AND idempotency_key = ?", tenantID, sandboxID, key).
		Take(&row).Error
	return row, err
}

// runCommandErr leaves a sentinel error as it is and wraps any other error as
// an internal one.
func runCommandErr(sandboxID string, err error) error {
	for _, s := range sentinelOutcomes {
		if errors.Is(err, s.err) {
			return err
		}
	}
	return fmt.Errorf("sandbox %s: recording a command: %w", sandboxID, err)
}

// touchRunningSandbox serializes the caller with Suspend by writing the
// sandbox row, and returns its generation and the database's clock. A sandbox
// that is not running answers ErrStateConflict when suspended and
// ErrSandboxNotFound when missing or a tombstone.
func (m *manager) touchRunningSandbox(tx *gorm.DB, tenantID, sandboxID string) (generation, now int64, err error) {
	result := tx.Exec(`UPDATE `+sandboxesTable+` SET updated_at = `+m.stmts.Now+
		` WHERE tenant_id = ? AND id = ? AND state = ?`, tenantID, sandboxID, rowStateRunning)
	if result.Error != nil {
		return 0, 0, fmt.Errorf("sandbox %s: touching the sandbox: %w", sandboxID, result.Error)
	}
	if result.RowsAffected == 0 {
		var sb sandboxRow
		err = tx.Omit("env").Where("tenant_id = ? AND id = ?", tenantID, sandboxID).Take(&sb).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && sb.State == rowStateDestroyed):
			return 0, 0, sandbox.ErrSandboxNotFound
		case err != nil:
			return 0, 0, fmt.Errorf("sandbox %s: reading the sandbox: %w", sandboxID, err)
		}
		return 0, 0, fmt.Errorf("%w: the sandbox is %s", sandbox.ErrStateConflict, sb.State)
	}
	var read struct {
		Generation int64
		DBNow      int64
	}
	err = tx.Raw(`SELECT generation AS generation, `+m.stmts.Now+` AS db_now FROM `+sandboxesTable+
		` WHERE tenant_id = ? AND id = ?`, tenantID, sandboxID).Scan(&read).Error
	if err != nil {
		return 0, 0, fmt.Errorf("sandbox %s: reading the generation: %w", sandboxID, err)
	}
	return read.Generation, read.DBNow, nil
}

// sameCommand reports whether two rows carry the same spec. The environment is
// not stored and does not take part.
func sameCommand(a, b commandRow) bool {
	if (a.TTY == nil) != (b.TTY == nil) || (a.TTY != nil && *a.TTY != *b.TTY) {
		return false
	}
	return a.Argv == b.Argv && a.Dir == b.Dir && a.DeclaredTimeout == b.DeclaredTimeout &&
		a.Stdin == b.Stdin && a.NoOutput == b.NoOutput
}

// startCommand asks the supervisor to start the stored command. Every attempt,
// including a retry after the supervisor was placed again, first refreshes
// attempted_at, then sends the request with the generation read when the row
// was recorded.
func (m *manager) startCommand(ctx context.Context, tenantID string, row commandRow, spec sandbox.CommandSpec,
	generation int64, grace time.Duration, limit int64,
) error {
	header := newRunRequest(spec, generation, time.Duration(row.Timeout)*time.Millisecond, grace, limit)
	sendHeader := headerOnlySend(header)
	var reply wire.RunResponse
	sb := sandboxRow{
		Model: row.Model,
		ID:    row.SandboxID,
		State: rowStateRunning,
	}
	err := m.caller.call(ctx, sb, supervisorCall{
		Sub:       string(wire.SubRun),
		CommandID: row.ID,
		Send: func(attemptCtx context.Context, w io.Writer) error {
			if err := m.markAttempt(ctx, tenantID, row.ID); err != nil {
				return err
			}
			return sendHeader(attemptCtx, w)
		},
		Recv: m.simpleReplyRecv(ctx, row.SandboxID, wire.SubRun, &reply),
	})
	if err != nil {
		return err
	}
	err = m.replyCodeErr(ctx, row.SandboxID, wire.SubRun, reply.Code)
	if errors.Is(err, errRunStaleGeneration) {
		return fmt.Errorf("%w: the supervisor refused the run: the compute instance restarted", sandbox.ErrRuntimeUnavailable)
	}
	return err
}

// markAttempt sets attempted_at of a running command to the database's clock.
// A command that is no longer running matches no row, which does not stop the
// call.
func (m *manager) markAttempt(ctx context.Context, tenantID, commandID string) error {
	err := m.db.WithContext(ctx).Exec(`UPDATE `+commandsTable+` SET attempted_at = `+m.stmts.Now+
		` WHERE tenant_id = ? AND id = ? AND state = ?`, tenantID, commandID, rowCommandRunning).Error
	if err != nil {
		return fmt.Errorf("command %s: refreshing attempted_at: %w", commandID, err)
	}
	return nil
}
