package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"

	"github.com/vislake/speed/pkg/clock"
	"github.com/vislake/speed/pkg/credential"
	sbx "github.com/vislake/speed/pkg/sandbox"
)

const (
	// runnerLabel marks a temporary sandbox of a Run; Sweep lists by it.
	runnerLabel      = "credential.sandbox.runner"
	runnerLabelValue = "1"
	// runnerDeadlineLabel holds the Unix milliseconds, in decimal, after which
	// no Run can still be using the sandbox. Other replicas read it, so the key
	// and the format stay as they are.
	runnerDeadlineLabel = "credential.sandbox.deadline"
	// runnerDeadlineMargin is added to the run's timeout to get the deadline.
	runnerDeadlineMargin = 5 * time.Minute
	// runnerDestroyTimeout bounds the Destroy that follows a Run.
	runnerDestroyTimeout = 30 * time.Second
	// runnerPollInterval is how long Run waits before asking again for a
	// command that is still running once its output is read.
	runnerPollInterval = 500 * time.Millisecond
	// runnerMaxStalledReads is how many output streams in a row may break
	// without delivering a byte before Run gives up on the output.
	runnerMaxStalledReads = 5
)

var _ credential.Runner = (*product)(nil)

// Run runs spec's command in a temporary sandbox of the tenant of ctx and
// returns the exit code. The sandbox is destroyed however the run ends.
func (p *product) Run(ctx context.Context, spec credential.RunSpec) (int, error) {
	decl, err := p.runnerDeclaration(ctx, spec)
	if err != nil {
		return 0, err
	}
	created, err := p.sandboxes.Create(ctx, decl)
	if created.ID != "" {
		defer p.runnerDestroy(ctx, created.ID)
	}
	if err != nil {
		return 0, fmt.Errorf("credential.sandbox: creating the temporary sandbox: %w", err)
	}
	if created.ID == "" {
		return 0, errors.New("credential.sandbox: the temporary sandbox was created without an ID")
	}
	return p.runnerExecute(ctx, created.ID, spec)
}

// runnerDeclaration checks spec and builds the declaration of its temporary
// sandbox.
func (p *product) runnerDeclaration(ctx context.Context, spec credential.RunSpec) (sbx.Declaration, error) {
	if spec.Timeout <= 0 {
		return sbx.Declaration{}, fmt.Errorf("credential.sandbox: the run's timeout %v is not positive", spec.Timeout)
	}
	if !runnerIsID(spec.User.UID) || !runnerIsID(spec.User.GID) {
		return sbx.Declaration{}, fmt.Errorf("credential.sandbox: the run's user %d:%d is out of range", spec.User.UID, spec.User.GID)
	}
	if p.mountSource == "" {
		return sbx.Declaration{}, fmt.Errorf("credential.sandbox: no mount source is configured, so no directory can be mounted: %w", credential.ErrUnsupported)
	}
	if err := p.sameTenant(ctx, spec.Dir.Tenant); err != nil {
		return sbx.Declaration{}, err
	}
	subPath, err := subPathOf(spec.Dir)
	if err != nil {
		return sbx.Declaration{}, err
	}
	deadline := p.clock.Now().Add(spec.Timeout + runnerDeadlineMargin)
	return sbx.Declaration{
		Image: spec.Image,
		User:  sbx.User{UID: uint32(spec.User.UID), GID: uint32(spec.User.GID)}, //nolint:gosec // G115: runnerIsID has bounded both to the uint32 range.
		Mounts: []sbx.Mount{{
			Source:  p.mountSource,
			SubPath: subPath,
			Target:  spec.Target,
		}},
		Labels: map[string]string{
			runnerLabel:         runnerLabelValue,
			runnerDeadlineLabel: strconv.FormatInt(deadline.UnixMilli(), 10),
		},
	}, nil
}

// runnerIsID reports whether n fits a uint32 user or group ID.
func runnerIsID(n int) bool {
	return n >= 0 && int64(n) <= math.MaxUint32
}

// runnerExecute runs the command in the sandbox id, follows its output to the
// end and answers how it ended.
func (p *product) runnerExecute(ctx context.Context, id string, spec credential.RunSpec) (int, error) {
	started, err := p.sandboxes.Run(ctx, id, sbx.CommandSpec{Argv: spec.Argv, Env: spec.Env, Timeout: spec.Timeout})
	if err != nil {
		return 0, fmt.Errorf("credential.sandbox: starting the command in sandbox %s: %w", id, err)
	}
	if err = p.runnerDrainOutput(ctx, id, started.ID); err != nil {
		return 0, err
	}
	done, err := p.runnerAwaitFinished(ctx, id, started.ID)
	if err != nil {
		return 0, err
	}
	if done.Reason != sbx.ReasonExited {
		return 0, fmt.Errorf("credential.sandbox: command %s in sandbox %s ended by %s, not by exiting", done.ID, id, done.Reason)
	}
	return done.ExitCode, nil
}

// runnerDrainOutput follows the command's standard output to its end and
// discards it. A stream that breaks is reopened where it stopped.
func (p *product) runnerDrainOutput(ctx context.Context, sandboxID, commandID string) error {
	var offset int64
	stalled := 0
	for {
		reader, err := p.sandboxes.Output(ctx, commandID, sbx.OutputQuery{Stream: sbx.Stdout, Offset: offset, Follow: true})
		if err != nil {
			return fmt.Errorf("credential.sandbox: opening the output of command %s in sandbox %s: %w", commandID, sandboxID, err)
		}
		_, err = io.Copy(io.Discard, reader)
		next := reader.Offset()
		_ = reader.Close()
		switch {
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return fmt.Errorf("credential.sandbox: reading the output of command %s in sandbox %s: %w", commandID, sandboxID, ctx.Err())
		case !errors.Is(err, sbx.ErrRuntimeUnavailable):
			return fmt.Errorf("credential.sandbox: reading the output of command %s in sandbox %s: %w", commandID, sandboxID, err)
		}
		if next > offset {
			stalled = 0
		} else if stalled++; stalled >= runnerMaxStalledReads {
			return fmt.Errorf("credential.sandbox: the output of command %s in sandbox %s broke %d times without progress: %w", commandID, sandboxID, stalled, err)
		}
		offset = max(offset, next)
	}
}

// runnerAwaitFinished asks for the command until it is finished, waiting
// runnerPollInterval between the asks.
func (p *product) runnerAwaitFinished(ctx context.Context, sandboxID, commandID string) (sbx.Command, error) {
	for {
		cmd, err := p.sandboxes.Command(ctx, commandID)
		if err != nil {
			return sbx.Command{}, fmt.Errorf("credential.sandbox: reading command %s of sandbox %s: %w", commandID, sandboxID, err)
		}
		if cmd.State == sbx.CommandFinished {
			return cmd, nil
		}
		timer := p.clock.NewTimer(runnerPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return sbx.Command{}, fmt.Errorf("credential.sandbox: waiting for command %s of sandbox %s: %w", commandID, sandboxID, ctx.Err())
		case <-timer.C():
		}
	}
}

// runnerDestroy destroys the temporary sandbox id with a context that keeps
// ctx's values but not its cancellation. A failure is logged and left to Sweep.
func (p *product) runnerDestroy(ctx context.Context, id string) {
	destroyCtx, cancel := clock.WithTimeout(context.WithoutCancel(ctx), p.clock, runnerDestroyTimeout)
	defer cancel()
	err := p.sandboxes.Destroy(destroyCtx, id)
	if err == nil || errors.Is(err, sbx.ErrSandboxNotFound) {
		return
	}
	p.logger.Warn("credential.sandbox: destroying the temporary sandbox failed, Sweep will retry",
		"sandbox_id", id, "cause", err)
}
