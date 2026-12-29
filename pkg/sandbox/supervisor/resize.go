//go:build linux

package main

import (
	"context"
	"errors"
	"io/fs"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func init() { register(wire.SubResize, resizeHandler) }

// resizeHandler answers a resize call: the request header and an end frame in, a SimpleResponse
// and an end frame out. The size goes to the command's ctl socket and ctl's Code comes back
// unchanged. A command without a ctl socket answers finished when it has a status or is judged
// lost, and no-tty when it was never started; a connection that breaks after the request went out
// answers finished when the command has a status by then, and is otherwise sent again within the
// retry budget. Standard input ending after the request was read stops the call and fails it
// without an answer.
func resizeHandler(ctx context.Context, inv invocation) int {
	return resizeRun(ctx, inv, lostDefaultTiming)
}

// resizeRun is resizeHandler with the retry budget's timing given, so a test can scale it.
func resizeRun(ctx context.Context, inv invocation, timing lostTiming) int {
	var req wire.ResizeRequest
	if !inputReadHeader(inv.Stdin, &req) {
		complain(inv.Stderr, "supervisor: resize: unreadable request\n")
		return inputFailed
	}
	if end, err := wire.ReadFrame(inv.Stdin, 0); err != nil || end.Kind != wire.KindEnd {
		complain(inv.Stderr, "supervisor: resize: unreadable request\n")
		return inputFailed
	}
	ctx, stop := cancelOnStdinHangup(ctx, inv.Stdin)
	defer stop()
	dir, err := lostOpenDir(inv.Root, inv.CommandID)
	if errors.Is(err, fs.ErrNotExist) {
		return resizeAnswer(inv, wire.CodeNoTTY)
	}
	if err != nil {
		complain(inv.Stderr, "supervisor: resize: cannot open the command's record\n")
		return inputFailed
	}
	defer func() { _ = dir.Close() }()
	budget := lostNewBudget(ctx, timing)
	defer budget.Close()

	code, err := inputOneShot(ctx, budget, dir, inv, wire.CtlRequest{Op: wire.CtlResize, TTY: req.TTY}, wire.CodeNoTTY, true)
	if err != nil {
		complain(inv.Stderr, "supervisor: resize: the call failed\n")
		return inputFailed
	}
	return resizeAnswer(inv, code)
}

func resizeAnswer(inv invocation, code wire.Code) int {
	return inputWriteAnswer(inv, wire.SimpleResponse{Code: code})
}
