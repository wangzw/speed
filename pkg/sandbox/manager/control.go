package manager

import (
	"context"
	"fmt"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// Cancel asks the supervisor to stop a running command. A command that has
// finished is left alone, whatever the sandbox's state. After the supervisor
// accepts, it asks for the command's state once so a command cancelled before
// it started is recorded promptly; that call's error is ignored.
func (m *manager) Cancel(ctx context.Context, commandID string) (err error) {
	defer func() { m.recordOperation(ctx, "Cancel", err) }()
	cmd, sb, err := m.visibleCommand(ctx, commandID)
	if err != nil {
		return err
	}
	if cmd.State == rowCommandFinished {
		return nil
	}
	if sb.State != rowStateRunning {
		return controlConflict("cancel", sb.State)
	}
	if err = m.controlCall(ctx, sb, cmd, wire.SubCancel, wire.CancelRequest{}); err != nil {
		return err
	}
	_, _ = m.refresher.refresh(ctx, sb, []commandRow{cmd})
	return nil
}

// Resize changes the terminal size of a running command that has a terminal.
func (m *manager) Resize(ctx context.Context, commandID string, size sandbox.TerminalSize) (err error) {
	defer func() { m.recordOperation(ctx, "Resize", err) }()
	request := wire.ResizeRequest{TTY: wire.TTYSize{Rows: size.Rows, Cols: size.Cols}}
	if err = request.Validate(); err != nil {
		return fmt.Errorf("%w: %w", sandbox.ErrInvalidRequest, err)
	}
	cmd, sb, err := m.visibleCommand(ctx, commandID)
	if err != nil {
		return err
	}
	switch {
	case cmd.TTY == nil:
		return fmt.Errorf("%w: command %s has no terminal", sandbox.ErrStateConflict, commandID)
	case cmd.State == rowCommandFinished:
		return fmt.Errorf("%w: command %s has finished", sandbox.ErrStateConflict, commandID)
	case sb.State != rowStateRunning:
		return controlConflict("resize", sb.State)
	}
	return m.controlCall(ctx, sb, cmd, wire.SubResize, request)
}

// DiscardOutput deletes the recorded output of a command, finished or not.
func (m *manager) DiscardOutput(ctx context.Context, commandID string) (err error) {
	defer func() { m.recordOperation(ctx, "DiscardOutput", err) }()
	cmd, sb, err := m.visibleCommand(ctx, commandID)
	if err != nil {
		return err
	}
	if sb.State != rowStateRunning {
		return controlConflict("discard the output of", sb.State)
	}
	return m.controlCall(ctx, sb, cmd, wire.SubDiscard, wire.DiscardRequest{})
}

// controlCall sends a header-only request for the command and maps the reply
// code to the method's error.
func (m *manager) controlCall(ctx context.Context, sb sandboxRow, cmd commandRow, sub wire.Subcommand,
	header wire.Message,
) error {
	var reply wire.SimpleResponse
	err := m.caller.call(ctx, sb, supervisorCall{
		Sub:       string(sub),
		CommandID: cmd.ID,
		Send:      headerOnlySend(header),
		Recv:      m.simpleReplyRecv(ctx, sb.ID, sub, &reply),
	})
	if err != nil {
		return err
	}
	return m.replyCodeErr(ctx, sb.ID, sub, reply.Code)
}

func controlConflict(what, state string) error {
	return fmt.Errorf("%w: cannot %s a command of a %s sandbox", sandbox.ErrStateConflict, what, state)
}
