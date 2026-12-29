package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"gorm.io/gorm"

	"github.com/vislake/speed/pkg/sandbox"
	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// errRunStaleGeneration is what the reply-code mapping answers for a run the
// supervisor refused on a generation mismatch. It wraps no sentinel; Run decides
// what the caller sees.
var errRunStaleGeneration = errors.New("sandbox.manager: the supervisor refused the run on a stale generation")

// replyCodes lists the codes each subcommand answered with a simple reply may
// carry. Any other code is a malformed reply.
var replyCodes = map[wire.Subcommand][]wire.Code{
	wire.SubRun:     {wire.CodeOK, wire.CodeStaleGeneration},
	wire.SubResize:  {wire.CodeOK, wire.CodeNoTTY, wire.CodeInvalid, wire.CodeFinished},
	wire.SubCancel:  {wire.CodeOK},
	wire.SubDiscard: {wire.CodeOK},
}

// visibleCommand reads a command of the context's tenant, with its decrypted
// columns, and the row of the sandbox it belongs to, without the sandbox's
// encrypted columns. A command that does not exist, belongs to another tenant
// or sits under a missing or destroyed sandbox answers ErrCommandNotFound; a
// suspended sandbox does not hide its commands.
func (m *manager) visibleCommand(ctx context.Context, commandID string) (commandRow, sandboxRow, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return commandRow{}, sandboxRow{}, err
	}
	session := m.db.WithContext(ctx)
	var cmd commandRow
	err = session.Where("tenant_id = ? AND id = ?", tenantID, commandID).Take(&cmd).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return commandRow{}, sandboxRow{}, sandbox.ErrCommandNotFound
	}
	if err != nil {
		return commandRow{}, sandboxRow{}, fmt.Errorf("sandbox.manager: reading command %s: %w", commandID, err)
	}
	var sb sandboxRow
	err = session.Omit("env").Where("tenant_id = ? AND id = ?", tenantID, cmd.SandboxID).Take(&sb).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && sb.State == rowStateDestroyed) {
		return commandRow{}, sandboxRow{}, sandbox.ErrCommandNotFound
	}
	if err != nil {
		return commandRow{}, sandboxRow{}, fmt.Errorf("sandbox.manager: reading sandbox %s: %w", cmd.SandboxID, err)
	}
	return cmd, sb, nil
}

// headerOnlySend returns a Send that writes the header frame of a request and
// its end frame. Every call starts over, so a retry sends the same bytes.
func headerOnlySend(header wire.Message) func(ctx context.Context, w io.Writer) error {
	return func(_ context.Context, w io.Writer) error {
		payload, err := wire.EncodeMessage(header)
		if err != nil {
			return err
		}
		if err = wire.WriteFrame(w, wire.Frame{Kind: wire.KindHeader, Payload: payload}); err != nil {
			return err
		}
		return wire.WriteFrame(w, wire.Frame{Kind: wire.KindEnd})
	}
}

// malformedReply logs the Warn for a reply whose payload does not fit the
// protocol and returns the error that wraps ErrRuntimeUnavailable. The log
// carries no part of the reply.
func (m *manager) malformedReply(ctx context.Context, sandboxID string, sub wire.Subcommand, detail error) error {
	m.logger.WarnContext(ctx, "sandbox supervisor reply is malformed",
		"sandbox_id", sandboxID, "subcommand", string(sub), "cause", "malformed")
	return fmt.Errorf("%w: malformed %s reply: %w", sandbox.ErrRuntimeUnavailable, sub, detail)
}

// simpleReplyRecv returns the Recv of a call whose reply is one header frame
// followed by the end frame; the header is decoded into reply. Any other order
// of frames, a header that does not decode or validate, and a frame after the
// end frame are malformed replies.
func (m *manager) simpleReplyRecv(ctx context.Context, sandboxID string, sub wire.Subcommand,
	reply wire.Message,
) func(f frame) error {
	var sawHeader, sawEnd bool
	return func(f frame) error {
		kind := wire.Kind(f.Kind)
		switch {
		case sawEnd:
			return m.malformedReply(ctx, sandboxID, sub, errors.New("a frame follows the end frame"))
		case kind == wire.KindHeader && !sawHeader:
			if err := wire.DecodeMessage(f.Payload, reply); err != nil {
				return m.malformedReply(ctx, sandboxID, sub, err)
			}
			sawHeader = true
		case kind == wire.KindEnd && sawHeader:
			sawEnd = true
		default:
			return m.malformedReply(ctx, sandboxID, sub, fmt.Errorf("unexpected frame kind %q", f.Kind))
		}
		return nil
	}
}

// replyCodeErr maps the code of a simple reply to the error the method answers.
// ok is nil; no-tty and finished are ErrStateConflict; invalid is
// ErrInvalidRequest; stale-generation is errRunStaleGeneration. A code the
// subcommand does not answer is a malformed reply.
func (m *manager) replyCodeErr(ctx context.Context, sandboxID string, sub wire.Subcommand, code wire.Code) error {
	if !slices.Contains(replyCodes[sub], code) {
		return m.malformedReply(ctx, sandboxID, sub, fmt.Errorf("code %q", string(code)))
	}
	switch code {
	case wire.CodeOK:
		return nil
	case wire.CodeStaleGeneration:
		return errRunStaleGeneration
	case wire.CodeInvalid:
		return fmt.Errorf("%w: the supervisor rejected the %s request", sandbox.ErrInvalidRequest, sub)
	default:
		return fmt.Errorf("%w: the supervisor answered %q to %s", sandbox.ErrStateConflict, string(code), sub)
	}
}
