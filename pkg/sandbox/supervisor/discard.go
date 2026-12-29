//go:build linux

package main

import (
	"context"
	"errors"
	"io/fs"
	"os"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

func init() { register(wire.SubDiscard, discardHandler) }

// discardHandler answers a discard call: an empty request header and an end frame in, a
// SimpleResponse and an end frame out. The answer is ok in every case it answers: it is
// idempotent.
//
// A command whose ctl socket accepts is told to discard through it; a connection that drops after
// the request went out is judged again until the retry budget is used up. When nobody accepts and
// the command has a claim or a status, its supervisor process is gone or the command has ended,
// so the call deletes the segments of both streams itself, regular files only. A command without
// a directory or claim has nothing to delete. A lost status is never written here. Standard
// error never names the command.
func discardHandler(ctx context.Context, inv invocation) int {
	return discardCall(ctx, inv, lostDefaultTiming)
}

// discardCall is discardHandler with the retry budget's timing given, so a test can scale it.
func discardCall(ctx context.Context, inv invocation, timing lostTiming) int {
	if !cancelReadRequest(inv.Stdin, &wire.DiscardRequest{}) {
		complain(inv.Stderr, "supervisor: discard: unreadable request\n")
		return cancelFailed
	}
	ctx, stop := cancelOnStdinHangup(ctx, inv.Stdin)
	defer stop()
	budget := lostNewBudget(ctx, timing)
	defer budget.Close()

	if err := discardRun(budget, inv.Root, inv.CommandID); err != nil {
		complain(inv.Stderr, "supervisor: discard: the output could not be discarded\n")
		return cancelFailed
	}
	return cancelAnswer(inv, "discard")
}

// discardRun discards the command's recorded output.
func discardRun(budget *lostBudget, root, id string) error {
	dir, err := lostOpenDir(root, id)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	}
	defer func() { _ = dir.Close() }()

	for {
		_, err = ctlCall(budget.ctx, dir, wire.CtlRequest{Op: wire.CtlDiscard})
		switch {
		case err == nil:
			return nil
		case errors.Is(err, errCtlCallBroken):
			if _, ended, serr := lostReadStatus(dir); serr == nil && ended {
				return discardDeleteSegments(dir)
			}
			if !budget.wait() {
				return err
			}
		case errors.Is(err, errCtlCallUnreachable):
			return discardUnreached(dir)
		default:
			return err
		}
	}
}

// discardUnreached discards a command nobody serves. A status that reads or a claim that exists
// means the supervisor process is gone or the command has ended, so its segments are deleted; no
// claim means the command never started. A claim that cannot be opened with no status to show the
// command ended leaves its state unknown.
func discardUnreached(dir *os.File) error {
	_, ended, serr := lostReadStatus(dir)
	claimed, cerr := lostHasClaim(dir)
	switch {
	case serr == nil && ended, cerr == nil && claimed:
		return discardDeleteSegments(dir)
	case cerr == nil:
		return nil
	}
	return cerr
}

// discardDeleteSegments removes every segment both streams have. A segment that is already gone
// does not matter.
func discardDeleteSegments(dir *os.File) error {
	for _, stream := range []string{wire.StdoutDir, wire.StderrDir} {
		segs, err := streamSegList(dir, stream)
		if err != nil {
			return err
		}
		for _, s := range segs {
			if err := os.Remove(lostPath(dir, stream, s.Name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}
