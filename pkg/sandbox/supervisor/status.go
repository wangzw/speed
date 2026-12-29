//go:build linux

package main

import (
	"context"
	"io"
	"os"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// statusFailed is the exit code of a status call that failed as a call: an unreadable request or
// a response that could not be written.
const statusFailed = 1

// statusClaimAttempts is the most times one command is judged: every judgement after the first
// follows a start that won the race for the command's claim.
const statusClaimAttempts = 3

func init() { register(wire.SubStatus, statusHandler) }

// statusEnv holds what a status call takes from outside, so a test can replace it.
type statusEnv struct {
	timing lostTiming
	probe  func(ctx context.Context, dir *os.File) (bool, error)
	claim  func(root, id string) (*os.File, bool, error)
}

var statusDefaultEnv = statusEnv{timing: lostDefaultTiming, probe: ctlCallProbe, claim: lostClaim}

// statusHandler answers a status call: a StatusRequest and an end frame in, a StatusResponse and
// an end frame out, with one entry per queried command in the request's order.
//
// Each command is judged on its own by lostJudge.decide, and an error on one command leaves it
// reported as running. The retry budget of lostDefaultTiming is shared by all commands of the
// call and ends when standard input closes; the call then fails, and no command is judged or
// claimed after that. A command with no claim is declared lost, with cause
// wire.LostCauseNotStarted, only when its query says PastGrace; the command directory and the
// claim are then created, so a concurrent start either wins and the command is judged again or
// loses. Without PastGrace nothing is created. A command whose supervisor process is gone gets
// the cause wire.LostCauseSupervisorGone. A status someone else writes before the lost one is
// reported instead, with no cause.
func statusHandler(ctx context.Context, inv invocation) int {
	return statusRun(ctx, inv, statusDefaultEnv)
}

func statusRun(ctx context.Context, inv invocation, env statusEnv) int {
	req, ok := statusReadRequest(inv.Stdin)
	if !ok {
		complain(inv.Stderr, "supervisor: status: unreadable request\n")
		return statusFailed
	}
	ctx, stop := cancelOnStdinHangup(ctx, inv.Stdin)
	defer stop()
	budget := lostNewBudget(ctx, env.timing)
	defer budget.Close()
	judge := lostJudge{Budget: budget, Probe: env.probe}

	resp := wire.StatusResponse{Commands: make([]wire.CommandStatus, 0, len(req.Commands))}
	for _, q := range req.Commands {
		c, err := statusJudge(ctx, judge, env, inv.Root, q)
		if err != nil {
			complain(inv.Stderr, "supervisor: status: standard input closed\n")
			return statusFailed
		}
		resp.Commands = append(resp.Commands, c)
	}
	payload, err := wire.EncodeMessage(resp)
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindHeader, Payload: payload})
	}
	if err == nil {
		err = wire.WriteFrame(inv.Stdout, wire.Frame{Kind: wire.KindEnd})
	}
	if err != nil {
		complain(inv.Stderr, "supervisor: status: cannot write the answer\n")
		return statusFailed
	}
	return 0
}

// statusReadRequest reads the request header and the end frame behind it.
func statusReadRequest(r io.Reader) (wire.StatusRequest, bool) {
	var req wire.StatusRequest
	head, err := wire.ReadFrame(r, wire.MaxHeaderPayload)
	if err != nil || head.Kind != wire.KindHeader {
		return req, false
	}
	if wire.DecodeMessage(head.Payload, &req) != nil {
		return req, false
	}
	end, err := wire.ReadFrame(r, 0)
	if err != nil || end.Kind != wire.KindEnd {
		return req, false
	}
	return req, true
}

// statusJudge reports one queried command. It fails only when ctx has ended, before the command
// is judged or claimed.
func statusJudge(ctx context.Context, judge lostJudge, env statusEnv, root string, q wire.StatusQuery) (wire.CommandStatus, error) {
	running := wire.CommandStatus{ID: q.ID, Running: true}
	for range statusClaimAttempts {
		if err := ctx.Err(); err != nil {
			return wire.CommandStatus{}, err
		}
		v := judge.decide(ctx, root, q.ID)
		switch v.Outcome {
		case lostEnded:
			return statusEnded(q.ID, v.Status, v.Cause), nil
		case lostNotStarted:
			if !q.PastGrace {
				return running, nil
			}
			if err := ctx.Err(); err != nil {
				return wire.CommandStatus{}, err
			}
			dir, created, err := env.claim(root, q.ID)
			if err != nil {
				return running, nil
			}
			if !created {
				_ = dir.Close()
				continue
			}
			st, wrote, err := lostWriteLost(dir)
			_ = dir.Close()
			switch {
			case err != nil:
				return running, nil
			case !wrote:
				return statusEnded(q.ID, st, ""), nil
			}
			return statusEnded(q.ID, st, wire.LostCauseNotStarted), nil
		default:
			return running, nil
		}
	}
	return running, nil
}

func statusEnded(id string, st wire.Status, cause string) wire.CommandStatus {
	return wire.CommandStatus{ID: id, Status: &st, LostCause: cause}
}
