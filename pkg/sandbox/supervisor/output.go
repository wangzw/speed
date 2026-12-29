//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"
	"time"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

const (
	// outputFailed is the exit code of an output call that failed as a call: an unreadable
	// request, a caller that is gone, a write or read error.
	outputFailed = 1
	// outputPollInterval is the pause between two passes over the record while the call waits for
	// the stream to grow, for the command to start, or for the stream lock.
	outputPollInterval = 20 * time.Millisecond
	// outputLivenessInterval is how often a waiting call checks that the supervisor process is
	// still there; the check is the lost judgement, which writes a lost status when it is not.
	outputLivenessInterval = 500 * time.Millisecond
)

var (
	errOutputGone  = errors.New("the caller is gone")
	errOutputWrite = errors.New("cannot write the answer")
	errOutputRead  = errors.New("cannot read the stream")
)

func init() { register(wire.SubOutput, outputHandler) }

// outputHandler answers an output call: the request header and an end frame in, then data frames
// whose payload is the stream offset of the bytes (8 bytes big-endian) followed by the bytes, and
// an end frame once the stream is read to its end. After the end frame of the request, standard
// input stays open; when it closes the call stops at once, without an end frame and without
// deleting anything more.
//
// The reader of one stream at a time holds an exclusive flock on the stream directory; a later
// call waits for it, polling so that a closed standard input still ends the wait. A stream
// directory that does not exist yet is not locked, and the lock is tried again on every pass.
//
// Reading starts in the segment that holds the requested offset. When the requested offset is
// before the oldest byte left, or segments in front are removed while the call reads, the call
// continues at the next byte that exists and the frame offsets show the jump. When bytes at the
// end of the stream are gone, a data frame without bytes whose offset is the total length in the
// status comes before the end frame. Only sealed segments (wire.Sealed) are deleted: those wholly
// before the position, each one right after it is written out, and the last one once the status
// is written. Delivery counts as the write; no acknowledgement is waited for. Entries that are not
// regular files with a canonical segment name are ignored, and a segment that cannot be opened is
// treated as removed.
//
// Without Follow the call ends at the end of the data present. With Follow it waits, polling
// every outputPollInterval, until the command's status exists and nothing is left to deliver. A
// command without a claim is only waited for. Once a claim exists without a status, every
// outputLivenessInterval the call judges whether the supervisor process is gone, and if it is
// writes the lost status, which ends the wait on the next pass.
func outputHandler(ctx context.Context, inv invocation) int {
	req, ok := outputReadRequest(inv.Stdin)
	if !ok {
		complain(inv.Stderr, "supervisor: output: unreadable request\n")
		return outputFailed
	}
	ctx, stop := cancelOnStdinHangup(ctx, inv.Stdin)
	defer stop()

	c := &outputCall{inv: inv, req: req, ctx: ctx, pos: req.Offset, bad: map[int64]struct{}{}}
	defer c.unlock()
	if err := c.run(); err != nil {
		complain(inv.Stderr, "supervisor: output: %v\n", err)
		return outputFailed
	}
	return 0
}

// outputReadRequest reads the request header and the end frame behind it.
func outputReadRequest(r io.Reader) (wire.OutputRequest, bool) {
	var req wire.OutputRequest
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

// outputCall is the state of one output call.
type outputCall struct {
	inv invocation
	req wire.OutputRequest
	ctx context.Context
	// pos is the offset of the next byte to deliver.
	pos int64
	// lock is the stream directory held under the flock, nil until the lock is taken.
	lock *os.File
	// bad holds the offsets of segments that could not be opened.
	bad map[int64]struct{}
}

// outputPass is what one pass over the record found.
type outputPass struct {
	// missing: the command directory does not exist.
	missing bool
	// busy: another call holds the stream lock.
	busy bool
	// statusWritten: the command's status was readable before the segments were listed.
	statusWritten bool
	// length is the total length of the requested stream in that status; zero without one.
	length int64
	// progress: bytes were delivered or the position moved.
	progress bool
}

func (c *outputCall) run() error {
	lastLiveness := time.Now()
	for {
		if c.ctx.Err() != nil {
			return errOutputGone
		}
		p, err := c.pass()
		if err != nil {
			return err
		}
		switch {
		case p.busy:
		case p.missing:
			if !c.req.Follow {
				return c.end(p)
			}
		case !c.req.Follow:
			return c.end(p)
		case p.statusWritten && !p.progress:
			return c.end(p)
		}
		if p.progress {
			continue
		}
		if !p.busy && !p.missing && !p.statusWritten && time.Since(lastLiveness) >= outputLivenessInterval {
			lastLiveness = time.Now()
			c.judge()
			continue
		}
		if err := c.wait(); err != nil {
			return err
		}
	}
}

// judge runs the lost judgement for the command; a status it writes is picked up by the next pass.
func (c *outputCall) judge() {
	b := lostNewBudget(c.ctx, lostDefaultTiming)
	defer b.Close()
	_ = lostDecide(c.ctx, b, c.inv.Root, c.inv.CommandID)
}

func (c *outputCall) wait() error {
	t := time.NewTimer(outputPollInterval)
	defer t.Stop()
	select {
	case <-c.ctx.Done():
		return errOutputGone
	case <-t.C:
		return nil
	}
}

func (c *outputCall) end(p outputPass) error {
	if c.ctx.Err() != nil {
		return errOutputGone
	}
	if p.statusWritten && c.pos < p.length {
		payload := wire.EncodeOutputChunk(p.length, nil)
		if err := wire.WriteFrame(c.inv.Stdout, wire.Frame{Kind: wire.KindData, Payload: payload}); err != nil {
			return errOutputWrite
		}
		c.pos = p.length
	}
	if err := wire.WriteFrame(c.inv.Stdout, wire.Frame{Kind: wire.KindEnd}); err != nil {
		return errOutputWrite
	}
	return nil
}

func (c *outputCall) unlock() {
	if c.lock != nil {
		_ = c.lock.Close()
		c.lock = nil
	}
}

// pass runs one round: lock, status, then the segments in offset order.
func (c *outputCall) pass() (outputPass, error) {
	dir, err := lostOpenDir(c.inv.Root, c.inv.CommandID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return outputPass{missing: true}, nil
	case err != nil:
		return outputPass{}, errOutputRead
	}
	defer func() { _ = dir.Close() }()

	var p outputPass
	if c.lock == nil {
		busy, lerr := c.tryLock(dir)
		if lerr != nil {
			return p, errOutputRead
		}
		if busy {
			p.busy = true
			return p, nil
		}
	}
	// The status is read before the segments are listed: when it exists they are final.
	st, written, _ := lostReadStatus(dir)
	p.statusWritten = written
	p.length = st.StdoutLength
	if c.req.Stream == wire.StderrDir {
		p.length = st.StderrLength
	}
	segs, err := streamSegList(dir, c.req.Stream)
	if err != nil {
		return p, errOutputRead
	}
	segs = c.withoutBad(segs)
	p.progress, err = c.deliver(dir, segs, p.statusWritten)
	return p, err
}

// tryLock takes the exclusive flock on the stream directory without blocking. A stream directory
// that is missing is not locked and is tried again on the next pass.
func (c *outputCall) tryLock(dir *os.File) (busy bool, err error) {
	d, err := os.OpenFile(lostPath(dir, c.req.Stream), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
			return false, nil
		}
		return false, err
	}
	for {
		err = syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = d.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return true, nil
		}
		return false, err
	}
	c.lock = d
	return false, nil
}

func (c *outputCall) withoutBad(segs []streamSeg) []streamSeg {
	if len(c.bad) == 0 {
		return segs
	}
	kept := segs[:0:0]
	for _, s := range segs {
		if _, bad := c.bad[s.Offset]; !bad {
			kept = append(kept, s)
		}
	}
	return kept
}

// deliver writes out what the segments hold from the position on and deletes the sealed segments
// that are done. It reports whether the position moved.
func (c *outputCall) deliver(dir *os.File, segs []streamSeg, statusWritten bool) (progress bool, err error) {
	start := c.pos
	for i, seg := range segs {
		if c.ctx.Err() != nil {
			return c.pos != start, errOutputGone
		}
		sealed := func(size int64) bool { return wire.Sealed(size, i < len(segs)-1, statusWritten) }
		if seg.Offset+seg.Size <= c.pos {
			if sealed(seg.Size) {
				c.remove(dir, seg)
			}
			continue
		}
		if c.pos < seg.Offset {
			c.pos = seg.Offset
		}
		size, err := c.send(dir, seg)
		if err != nil {
			return c.pos != start, err
		}
		if size < 0 {
			continue
		}
		if sealed(size) {
			if c.ctx.Err() != nil {
				return c.pos != start, errOutputGone
			}
			c.remove(dir, seg)
		}
	}
	return c.pos != start, nil
}

// send writes the bytes of seg from the position to its current end and returns the segment's
// size then. A segment that cannot be opened is recorded as bad and gives -1.
func (c *outputCall) send(dir *os.File, seg streamSeg) (size int64, err error) {
	f, err := wire.OpenRegular(lostPath(dir, c.req.Stream, seg.Name), os.O_RDONLY, 0)
	if err != nil {
		c.bad[seg.Offset] = struct{}{}
		return -1, nil
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, wire.MaxDataPayload-8)
	for {
		if c.ctx.Err() != nil {
			return 0, errOutputGone
		}
		n, rerr := f.ReadAt(buf, c.pos-seg.Offset)
		if n > 0 {
			payload := wire.EncodeOutputChunk(c.pos, buf[:n])
			if werr := wire.WriteFrame(c.inv.Stdout, wire.Frame{Kind: wire.KindData, Payload: payload}); werr != nil {
				return 0, errOutputWrite
			}
			c.pos += int64(n)
		}
		switch {
		case errors.Is(rerr, io.EOF):
			return c.pos - seg.Offset, nil
		case rerr != nil:
			return 0, errOutputRead
		}
	}
}

// remove deletes a segment that is sealed and delivered; a failure leaves it for a later pass.
func (c *outputCall) remove(dir *os.File, seg streamSeg) {
	_ = os.Remove(lostPath(dir, c.req.Stream, seg.Name))
}
