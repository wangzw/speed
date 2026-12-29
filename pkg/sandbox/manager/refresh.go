package manager

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// lostCauseUnknown is the log cause of a command the supervisor had already
// declared lost before the call, which leaves no cause behind.
const lostCauseUnknown = "unknown"

// supervisorRefresher is the commandRefresher that asks the supervisor. Besides
// the errors commandRefresher names, refresh answers ErrStateConflict when the
// sandbox is no longer running by the time the supervisor has to be placed
// again.
type supervisorRefresher struct{ m *manager }

func newCommandRefresher(m *manager) commandRefresher { return supervisorRefresher{m: m} }

// storedCommandClock is what the database holds of one command at the moment
// the grace is judged.
type storedCommandClock struct {
	ID          string `gorm:"column:id"`
	State       string `gorm:"column:state"`
	AttemptedAt int64  `gorm:"column:attempted_at"`
	Now         int64  `gorm:"column:now_ms"`
}

// storedCommandResult is the result columns of one command row.
type storedCommandResult struct {
	ID         string `gorm:"column:id"`
	State      string `gorm:"column:state"`
	Reason     string `gorm:"column:reason"`
	ExitCode   int64  `gorm:"column:exit_code"`
	OOMKilled  bool   `gorm:"column:oom_killed"`
	FinishedAt *int64 `gorm:"column:finished_at"`
}

func (r supervisorRefresher) refresh(ctx context.Context, sb sandboxRow, running []commandRow) ([]commandRow, error) {
	if sb.State != rowStateRunning || len(running) == 0 {
		return running, nil
	}
	rows := slices.Clone(running)
	grace := max(r.m.tunables.startGrace(ctx), r.m.tunables.execTimeout(ctx))

	var failure error
	for batch := range slices.Chunk(rows, wire.MaxStatusCommands) {
		if failure = r.refreshBatch(ctx, sb, batch, grace); failure != nil {
			break
		}
	}

	if err := r.reread(ctx, sb, rows); err != nil && failure == nil {
		failure = err
	}
	return rows, failure
}

// refreshBatch asks about the commands of one batch that are still running in
// the database and lands the ones the supervisor reports ended.
func (r supervisorRefresher) refreshBatch(ctx context.Context, sb sandboxRow, batch []commandRow,
	grace time.Duration,
) error {
	queries, err := r.queries(ctx, sb, batch, grace)
	if err != nil || len(queries) == 0 {
		return err
	}
	request := wire.StatusRequest{Commands: queries}
	var reply wire.StatusResponse
	err = r.m.caller.call(ctx, sb, supervisorCall{
		Sub:  string(wire.SubStatus),
		Send: headerOnlySend(request),
		Recv: r.m.simpleReplyRecv(ctx, sb.ID, wire.SubStatus, &reply),
	})
	if err != nil {
		return err
	}
	if err = r.matchReply(ctx, sb.ID, queries, reply.Commands); err != nil {
		return err
	}
	return r.land(ctx, sb, reply.Commands)
}

// queries reads the commands' stored state and attempt time in one statement
// and builds the status queries of those still running, each with its grace
// judged against the database's clock.
func (r supervisorRefresher) queries(ctx context.Context, sb sandboxRow, batch []commandRow,
	grace time.Duration,
) ([]wire.StatusQuery, error) {
	ids := make([]any, len(batch))
	for i, row := range batch {
		ids[i] = row.ID
	}
	var stored []storedCommandClock
	err := r.m.db.WithContext(ctx).Raw(
		`SELECT id, state, attempted_at, `+r.m.stmts.Now+` AS now_ms FROM `+commandsTable+
			` WHERE tenant_id = ? AND sandbox_id = ? AND id IN (`+placeholders(len(ids))+`)`,
		append([]any{string(sb.TenantID), sb.ID}, ids...)...).Scan(&stored).Error
	if err != nil {
		return nil, fmt.Errorf("sandbox %s: reading command attempts: %w", sb.ID, err)
	}
	byID := make(map[string]storedCommandClock, len(stored))
	for _, s := range stored {
		byID[s.ID] = s
	}
	var queries []wire.StatusQuery
	for _, row := range batch {
		s, ok := byID[row.ID]
		if !ok || s.State != rowCommandRunning {
			continue
		}
		queries = append(queries, wire.StatusQuery{
			ID:        row.ID,
			PastGrace: time.Duration(s.Now-s.AttemptedAt)*time.Millisecond > grace,
		})
	}
	return queries, nil
}

// matchReply checks that the reply answers every query in order and that a
// lost cause appears only on a lost command.
func (r supervisorRefresher) matchReply(ctx context.Context, sandboxID string, queries []wire.StatusQuery,
	got []wire.CommandStatus,
) error {
	if len(got) != len(queries) {
		return r.m.malformedReply(ctx, sandboxID, wire.SubStatus,
			fmt.Errorf("%d answers to %d queries", len(got), len(queries)))
	}
	for i, status := range got {
		if status.ID != queries[i].ID {
			return r.m.malformedReply(ctx, sandboxID, wire.SubStatus,
				fmt.Errorf("answer %d names a different command than the query", i))
		}
		if status.LostCause != "" && (status.Status == nil || status.Status.Reason != string(sandbox.ReasonLost)) {
			return r.m.malformedReply(ctx, sandboxID, wire.SubStatus,
				fmt.Errorf("answer %d carries a lost cause on a command that is not lost", i))
		}
	}
	return nil
}

// land writes each ended command with a conditional UPDATE, counts the rows
// this call changed by reason and logs the ones that were lost.
func (r supervisorRefresher) land(ctx context.Context, sb sandboxRow, statuses []wire.CommandStatus) error {
	landed := map[sandbox.Reason]int64{}
	defer func() {
		for reason, n := range landed {
			r.m.recordCommandsFinished(ctx, reason, n)
		}
	}()
	session := r.m.db.WithContext(ctx)
	for _, status := range statuses {
		if status.Status == nil {
			continue
		}
		ended := *status.Status
		finishedAt := ended.FinishedAt.UnixMilli()
		result := session.Exec(`UPDATE `+commandsTable+` SET state = 'finished', reason = ?, exit_code = ?,`+
			` oom_killed = ?, finished_at = CASE WHEN ? < started_at OR ? > `+r.m.stmts.Now+
			` THEN `+r.m.stmts.Now+` ELSE ? END`+
			` WHERE tenant_id = ? AND id = ? AND state = 'running'`,
			ended.Reason, int64(ended.ExitCode), ended.OOMKilled, finishedAt, finishedAt, finishedAt,
			string(sb.TenantID), status.ID)
		if result.Error != nil {
			return fmt.Errorf("sandbox %s: landing command %s: %w", sb.ID, status.ID, result.Error)
		}
		if result.RowsAffected == 0 {
			continue
		}
		reason := sandbox.Reason(ended.Reason)
		landed[reason]++
		if reason == sandbox.ReasonLost {
			r.m.logger.WarnContext(ctx, "sandbox command lost",
				"sandbox_id", sb.ID, "command_id", status.ID, "cause", lostCauseOf(status))
		}
	}
	return nil
}

func lostCauseOf(status wire.CommandStatus) string {
	if status.LostCause == "" {
		return lostCauseUnknown
	}
	return status.LostCause
}

// reread replaces the result columns of rows with what the database holds now.
func (r supervisorRefresher) reread(ctx context.Context, sb sandboxRow, rows []commandRow) error {
	index := make(map[string]int, len(rows))
	for i, row := range rows {
		index[row.ID] = i
	}
	session := r.m.db.WithContext(ctx)
	var errs []error
	for chunk := range slices.Chunk(rows, wire.MaxStatusCommands) {
		ids := make([]any, len(chunk))
		for i, row := range chunk {
			ids[i] = row.ID
		}
		var stored []storedCommandResult
		err := session.Raw(
			`SELECT id, state, reason, exit_code, oom_killed, finished_at FROM `+commandsTable+
				` WHERE tenant_id = ? AND sandbox_id = ? AND id IN (`+placeholders(len(ids))+`)`,
			append([]any{string(sb.TenantID), sb.ID}, ids...)...).Scan(&stored).Error
		if err != nil {
			errs = append(errs, fmt.Errorf("sandbox %s: rereading commands: %w", sb.ID, err))
			continue
		}
		for _, s := range stored {
			row := &rows[index[s.ID]]
			row.State, row.Reason, row.ExitCode, row.OOMKilled, row.FinishedAt =
				s.State, s.Reason, s.ExitCode, s.OOMKilled, s.FinishedAt
		}
	}
	return errors.Join(errs...)
}

// placeholders returns n comma-separated statement parameters.
func placeholders(n int) string {
	return "?" + strings.Repeat(", ?", n-1)
}
