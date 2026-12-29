//go:build linux

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// lostReason is the Reason of a status the supervisor program writes for a command whose session
// holds no process and that no supervisor process serves.
const lostReason = "lost"

// lostDirMode is the mode of the command directory and of the commands directory above it, the
// same that run gives them.
const lostDirMode os.FileMode = 0o750

// lostFileLimit bounds what is read from a status or proc file, which the sandbox can rewrite.
const lostFileLimit = 64 << 10

var errLostOversize = errors.New("record file is too large")

// lostTiming is the retry budget of one call that judges commands.
type lostTiming struct {
	// Total is the deadline of the whole call, counted from its start and shared by every
	// command it judges.
	Total time.Duration
	// Interval is the pause between two checks.
	Interval time.Duration
}

// lostDefaultTiming keeps a call well inside the 30s default of exec-timeout.
var lostDefaultTiming = lostTiming{Total: 10 * time.Second, Interval: 100 * time.Millisecond}

// lostBudget is the retry budget of one call. It ends when its time is used up or the caller's
// context ends.
type lostBudget struct {
	ctx      context.Context
	cancel   context.CancelFunc
	interval time.Duration
}

// lostNewBudget starts a budget under ctx. The caller calls Close when the call is done.
func lostNewBudget(ctx context.Context, t lostTiming) *lostBudget {
	ctx, cancel := context.WithTimeout(ctx, t.Total)
	return &lostBudget{ctx: ctx, cancel: cancel, interval: t.Interval}
}

// Close releases the budget's timer.
func (b *lostBudget) Close() { b.cancel() }

// wait pauses for one interval and reports whether another check is allowed.
func (b *lostBudget) wait() bool {
	if b.ctx.Err() != nil {
		return false
	}
	timer := time.NewTimer(b.interval)
	defer timer.Stop()
	select {
	case <-b.ctx.Done():
		return false
	case <-timer.C:
		return b.ctx.Err() == nil
	}
}

// lostOutcome is what the judgement found.
type lostOutcome int

const (
	// lostRunning: the command is running, or the judgement could not be confirmed.
	lostRunning lostOutcome = iota
	// lostEnded: the command has a status.
	lostEnded
	// lostNotStarted: the command has no claim.
	lostNotStarted
)

// lostVerdict is the result of judging one command.
type lostVerdict struct {
	Outcome lostOutcome
	// Status is set when Outcome is lostEnded.
	Status wire.Status
	// Cause is wire.LostCauseSupervisorGone when this call wrote the lost status, else empty.
	Cause string
}

// lostJudge judges commands against a record directory.
type lostJudge struct {
	Budget *lostBudget
	// Probe tells whether anyone accepts on the command's ctl socket; ctlCallProbe in production.
	Probe func(ctx context.Context, dir *os.File) (bool, error)
}

// lostDecide judges the command with the production probe. See lostJudge.decide.
func lostDecide(ctx context.Context, b *lostBudget, root, id string) lostVerdict {
	return lostJudge{Budget: b, Probe: ctlCallProbe}.decide(ctx, root, id)
}

// decide judges one command, in this order: a readable status ends it; a ctl socket that accepts
// means it runs; after a refused connection the status is read once more; no claim means it never
// started; otherwise the supervisor process is gone, so the processes of the command's session
// that carry its marker are killed and a lost status is written. A missing proc file counts as a
// session with no marked process: run writes proc before it creates the claim, so no supervisor
// process ever started the command. A command whose state cannot be confirmed (a record file that
// cannot be opened, a proc file that does not parse, a process that survives the kill, the budget
// used up) is reported as running and nothing is written. A status that appears before the lost
// one is written is returned instead, with no cause.
func (j lostJudge) decide(ctx context.Context, root, id string) lostVerdict {
	dir, err := lostOpenDir(root, id)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return lostVerdict{Outcome: lostNotStarted}
	case err != nil:
		return lostVerdict{}
	}
	defer func() { _ = dir.Close() }()

	st, ok, err := lostReadStatus(dir)
	if err != nil {
		return lostVerdict{}
	}
	if ok {
		return lostVerdict{Outcome: lostEnded, Status: st}
	}
	accepted, err := j.Probe(ctx, dir)
	if err != nil || accepted {
		return lostVerdict{}
	}
	st, ok, err = lostReadStatus(dir)
	if err != nil {
		return lostVerdict{}
	}
	if ok {
		return lostVerdict{Outcome: lostEnded, Status: st}
	}
	claimed, err := lostHasClaim(dir)
	if err != nil {
		return lostVerdict{}
	}
	if !claimed {
		return lostVerdict{Outcome: lostNotStarted}
	}
	st, wrote, ok := j.settle(dir)
	if !ok {
		return lostVerdict{}
	}
	v := lostVerdict{Outcome: lostEnded, Status: st}
	if wrote {
		v.Cause = wire.LostCauseSupervisorGone
	}
	return v
}

// settle ends the command's marked processes and writes its lost status. It returns the status the
// command has and whether this call wrote it.
func (j lostJudge) settle(dir *os.File) (st wire.Status, wrote, ok bool) {
	var proc *wire.Proc
	p, err := lostReadFile(dir, wire.ProcFile)
	switch {
	case err == nil:
		decoded, derr := wire.DecodeProc(p)
		if derr != nil {
			return wire.Status{}, false, false
		}
		proc = &decoded
	case !errors.Is(err, fs.ErrNotExist):
		return wire.Status{}, false, false
	}
	self := os.Getpid()
	for clean := 0; clean < 2; {
		var members []int
		if proc != nil {
			var merr error
			if members, merr = wire.SessionMembers(proc.SessionID, proc.Marker); merr != nil {
				return wire.Status{}, false, false
			}
		}
		if len(members) == 0 {
			clean++
		} else {
			clean = 0
			for _, pid := range members {
				if pid == self {
					continue
				}
				if kerr := syscall.Kill(pid, syscall.SIGKILL); kerr != nil && !errors.Is(kerr, syscall.ESRCH) {
					return wire.Status{}, false, false
				}
			}
		}
		if clean < 2 && !j.Budget.wait() {
			return wire.Status{}, false, false
		}
	}
	st, wrote, err = lostWriteLost(dir)
	return st, wrote, err == nil
}

// lostOpenDir opens the command directory without following a symbolic link. Every file under
// it is then reached through lostPath, never through the directory's full path.
func lostOpenDir(root, id string) (*os.File, error) {
	return os.OpenFile(wire.CommandDir(root, id), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
}

// lostPath names a file under the open directory dir through its descriptor. The caller keeps dir
// open while it uses the path.
func lostPath(dir *os.File, parts ...string) string {
	return filepath.Join(append([]string{"/proc/self/fd/" + strconv.Itoa(int(dir.Fd()))}, parts...)...)
}

// lostReadFile reads a small regular file of the command directory. A missing file is
// fs.ErrNotExist; a link, FIFO or directory is wire.ErrNotRegular.
func lostReadFile(dir *os.File, name string) ([]byte, error) {
	f, err := wire.OpenRegular(lostPath(dir, name), os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	p, err := io.ReadAll(io.LimitReader(f, lostFileLimit+1))
	if err != nil {
		return nil, err
	}
	if len(p) > lostFileLimit {
		return nil, errLostOversize
	}
	return p, nil
}

// lostReadStatus reads the command's status. A status that is missing, too large or does not
// decode counts as absent (ok false); a status that cannot be opened for another reason is an error.
func lostReadStatus(dir *os.File) (st wire.Status, ok bool, err error) {
	p, err := lostReadFile(dir, wire.StatusFile)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, errLostOversize):
		return wire.Status{}, false, nil
	case err != nil:
		return wire.Status{}, false, err
	}
	st, derr := wire.DecodeStatus(p)
	if derr != nil {
		return wire.Status{}, false, nil
	}
	return st, true, nil
}

// lostHasClaim reports whether the command's claim exists. A claim that is not a regular file or
// cannot be opened is an error.
func lostHasClaim(dir *os.File) (bool, error) {
	f, err := wire.OpenRegular(lostPath(dir, wire.ClaimFile), os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_ = f.Close()
	return true, nil
}

// lostClaim creates the command directory if it is missing and creates the claim file exclusively.
// It returns the opened directory, which the caller closes, and whether this call made the claim.
func lostClaim(root, id string) (dir *os.File, created bool, err error) {
	if err = os.MkdirAll(wire.CommandDir(root, id), lostDirMode); err != nil {
		return nil, false, err
	}
	dir, err = lostOpenDir(root, id)
	if err != nil {
		return nil, false, err
	}
	f, err := wire.OpenRegular(lostPath(dir, wire.ClaimFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	switch {
	case err == nil:
		_ = f.Close()
		return dir, true, nil
	case errors.Is(err, fs.ErrExist):
		return dir, false, nil
	}
	_ = dir.Close()
	return nil, false, err
}

// lostWriteStatus writes st as the command's status unless it already has one: a temporary file
// made exclusively under a random name is moved to status only where no status exists. It returns
// the status the command has and whether this call wrote it. A status already there that does not
// decode is replaced; one that cannot be read fails the write.
func lostWriteStatus(dir *os.File, st wire.Status) (got wire.Status, wrote bool, err error) {
	var suffix [8]byte
	if _, err = rand.Read(suffix[:]); err != nil {
		return wire.Status{}, false, err
	}
	tmp := wire.StatusFile + "." + hex.EncodeToString(suffix[:])
	f, err := wire.OpenRegular(lostPath(dir, tmp), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return wire.Status{}, false, fmt.Errorf("writing status: %w", err)
	}
	_, err = f.Write(wire.EncodeStatus(st))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		got, wrote, err = lostPlaceStatus(dir, tmp, st)
	}
	if !wrote {
		_ = unix.Unlinkat(int(dir.Fd()), tmp, 0)
	}
	if err != nil {
		return wire.Status{}, false, fmt.Errorf("writing status: %w", err)
	}
	return got, wrote, nil
}

// lostPlaceStatus moves the temporary file tmp, which holds st, to status if there is none. When
// a status exists it is read and returned; when it does not decode, tmp replaces it.
func lostPlaceStatus(dir *os.File, tmp string, st wire.Status) (wire.Status, bool, error) {
	fd := int(dir.Fd())
	err := lostRenameNoReplace(fd, tmp, wire.StatusFile)
	if err == nil {
		return st, true, nil
	}
	if !errors.Is(err, unix.EEXIST) {
		return wire.Status{}, false, err
	}
	existing, ok, err := lostReadStatus(dir)
	switch {
	case err != nil:
		return wire.Status{}, false, err
	case ok:
		return existing, false, nil
	}
	if err := unix.Renameat(fd, tmp, fd, wire.StatusFile); err != nil {
		return wire.Status{}, false, err
	}
	return st, true, nil
}

// lostRenameNoReplace renames from to to under the directory fd, failing with EEXIST when to exists.
// A file system without RENAME_NOREPLACE gets a hard link and an unlink instead; once the link is
// made, to is in place whether or not from could be removed.
func lostRenameNoReplace(fd int, from, to string) error {
	err := unix.Renameat2(fd, from, fd, to, unix.RENAME_NOREPLACE)
	if !errors.Is(err, unix.EINVAL) {
		return err
	}
	if err := unix.Linkat(fd, from, fd, to, 0); err != nil {
		return err
	}
	_ = unix.Unlinkat(fd, from, 0)
	return nil
}

// lostWriteLost writes a lost status whose stream lengths are the ends of the last segment each
// stream still has, unless the command already has a status. It returns the status the command
// has and whether this call wrote it.
func lostWriteLost(dir *os.File) (wire.Status, bool, error) {
	stdout, err := streamSegList(dir, wire.StdoutDir)
	if err != nil {
		return wire.Status{}, false, err
	}
	stderr, err := streamSegList(dir, wire.StderrDir)
	if err != nil {
		return wire.Status{}, false, err
	}
	return lostWriteStatus(dir, wire.Status{
		Reason:       lostReason,
		FinishedAt:   time.Now().UTC(),
		StdoutLength: streamSegEnd(stdout),
		StderrLength: streamSegEnd(stderr),
	})
}
