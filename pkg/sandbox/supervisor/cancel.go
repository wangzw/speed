//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

const (
	// cancelFailed is the exit code of a cancel or discard call that failed as a call: an
	// unreadable request, a broken pipe, a command whose state could not be confirmed.
	cancelFailed = 1
	// cancelReason is the Reason of the status of a command cancelled before it started.
	cancelReason = "cancelled"
	// cancelAttempts is the most times one call judges the command after a lost claim race or a
	// state it could not confirm. A dropped ctl connection is not counted: it is judged again for
	// as long as the retry budget lasts.
	cancelAttempts = 4
)

var errCancelUnconfirmed = errors.New("the command's state could not be confirmed")

func init() { register(wire.SubCancel, cancelHandler) }

// cancelHandler answers a cancel call: an empty request header and an end frame in, a
// SimpleResponse and an end frame out. The answer is ok whenever the command is cancelled, has
// ended, or was never started and now never will be; repeated and late cancels are no-ops.
//
// A command that holds a ctl socket someone accepts on is sent a cancel through it. A command with
// no claim gets a claim and a cancelled status, so a later run finds the directory taken. A command
// whose supervisor process is gone is settled as lost. A ctl connection that drops after the
// request went out is judged again until the command has a status or the retry budget is used up;
// a state that cannot be confirmed within the budget fails the call. Standard error never names
// the command.
func cancelHandler(ctx context.Context, inv invocation) int {
	return cancelRun(ctx, inv, lostDefaultTiming)
}

// cancelRun is cancelHandler with the retry budget's timing given, so a test can scale it.
func cancelRun(ctx context.Context, inv invocation, timing lostTiming) int {
	if !cancelReadRequest(inv.Stdin, &wire.CancelRequest{}) {
		complain(inv.Stderr, "supervisor: cancel: unreadable request\n")
		return cancelFailed
	}
	ctx, stop := cancelOnStdinHangup(ctx, inv.Stdin)
	defer stop()
	budget := lostNewBudget(ctx, timing)
	defer budget.Close()

	job := cancelJob{Root: inv.Root, ID: inv.CommandID, Claim: lostClaim}
	if err := job.run(ctx, budget); err != nil {
		complain(inv.Stderr, "supervisor: cancel: the command could not be cancelled\n")
		return cancelFailed
	}
	return cancelAnswer(inv, "cancel")
}

// cancelJob is one command's cancellation.
type cancelJob struct {
	Root, ID string
	// Claim makes the command's claim; lostClaim in production.
	Claim func(root, id string) (dir *os.File, created bool, err error)
}

// run cancels the command, judging it again when a concurrent start, a ctl that came up or went
// away, or a ctl connection that dropped changes the state under it. A dropped connection is
// judged again for as long as the budget lasts; the other changes at most cancelAttempts times.
func (j cancelJob) run(ctx context.Context, budget *lostBudget) error {
	for changes := 0; ; {
		retry, err := j.attempt(ctx, budget)
		if err == nil || !retry {
			return err
		}
		if !errors.Is(err, errCtlCallBroken) {
			if changes++; changes >= cancelAttempts {
				return err
			}
		}
		if !budget.wait() {
			return err
		}
	}
}

// attempt judges the command once. retry tells that a new judgement may end differently.
func (j cancelJob) attempt(ctx context.Context, budget *lostBudget) (retry bool, err error) {
	dir, err := lostOpenDir(j.Root, j.ID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return j.beforeStart()
	case err != nil:
		return false, err
	}
	defer func() { _ = dir.Close() }()

	if _, ended, serr := lostReadStatus(dir); serr != nil || ended {
		return false, serr
	}
	_, err = ctlCall(budget.ctx, dir, wire.CtlRequest{Op: wire.CtlCancel})
	switch {
	case err == nil:
		return false, nil
	case errors.Is(err, errCtlCallBroken):
		return true, err
	case !errors.Is(err, errCtlCallUnreachable):
		return false, err
	}

	switch v := lostDecide(ctx, budget, j.Root, j.ID); v.Outcome {
	case lostEnded:
		return false, nil
	case lostNotStarted:
		return j.beforeStart()
	}
	return true, errCancelUnconfirmed
}

// beforeStart claims the command and writes its cancelled status, so it never starts. A claim
// that someone else made first means the command is starting: judge it again. A status written
// by someone else after the claim stays, and the cancel is done.
func (j cancelJob) beforeStart() (retry bool, err error) {
	dir, created, err := j.Claim(j.Root, j.ID)
	if err != nil {
		return false, err
	}
	defer func() { _ = dir.Close() }()
	if !created {
		return true, errCancelUnconfirmed
	}
	_, _, err = lostWriteStatus(dir, wire.Status{Reason: cancelReason, FinishedAt: time.Now().UTC()})
	return false, err
}

// cancelReadRequest reads the request header into req and the end frame behind it.
func cancelReadRequest(r io.Reader, req wire.Message) bool {
	head, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || head.Kind != wire.KindHeader {
		return false
	}
	if wire.DecodeMessage(head.Payload, req) != nil {
		return false
	}
	end, err := wire.ReadFrame(r, 0)
	return err == nil && end.Kind == wire.KindEnd
}

// cancelAnswer writes the ok SimpleResponse and the end frame, and returns the exit code. sub
// names the subcommand in the diagnostic.
func cancelAnswer(inv invocation, sub string) int {
	payload, err := wire.EncodeMessage(wire.SimpleResponse{Code: wire.CodeOK})
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindHeader, Payload: payload})
	}
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindEnd})
	}
	if err != nil {
		complain(inv.Stderr, "supervisor: %s: cannot write the answer\n", sub)
		return cancelFailed
	}
	return 0
}
