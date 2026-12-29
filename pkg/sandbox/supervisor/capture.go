//go:build linux

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// captureFileMode is the mode of a new segment file.
const captureFileMode = 0o600

// captureConfig names the command whose streams a captureSet writes.
type captureConfig struct {
	// Root is the record directory's root.
	Root string
	// CommandID names the command directory under Root/commands.
	CommandID string
	// Limit is the byte total the segments of every command in the sandbox may
	// reach before a new segment makes room by deleting sealed ones.
	Limit int64
	// NoOutput keeps the streams from writing any segment; bytes only count.
	NoOutput bool
}

// captureSet is the pair of stream writers of one command. A command with a
// terminal writes everything to Stdout and leaves Stderr unused.
type captureSet struct {
	Stdout *captureStream
	Stderr *captureStream
}

func newCaptureSet(cfg captureConfig) *captureSet {
	return &captureSet{
		Stdout: newCaptureStream(cfg, wire.StdoutDir),
		Stderr: newCaptureStream(cfg, wire.StderrDir),
	}
}

// Discard deletes the segments of both streams and stops either from writing
// another. It is idempotent.
func (c *captureSet) Discard() {
	c.Stdout.Discard()
	c.Stderr.Discard()
}

// Close closes the segments being written.
func (c *captureSet) Close() {
	c.Stdout.Close()
	c.Stderr.Close()
}

// captureStream writes one output stream as segment files named by the offset
// of their first byte. The stream directory is created by the caller; the
// writer never creates, removes or replaces it.
//
// The offset is the count of every byte the stream has read: written, dropped
// after a failure or for lack of room, not recorded because of NoOutput, and
// read after a discard. A failed write or a dropped byte seals the segment, and
// the next byte opens a segment at the new offset. Write never reports an error,
// so the reading loop never stops.
type captureStream struct {
	mu        sync.Mutex
	root      string
	dir       string
	limit     int64
	noOutput  bool
	discarded bool
	total     int64
	cur       *os.File
	curPath   string
	curSize   int64
	// write is the file write; tests replace it to fail.
	write func(f *os.File, p []byte) (int, error)
}

func newCaptureStream(cfg captureConfig, name string) *captureStream {
	return &captureStream{
		root:     cfg.Root,
		dir:      filepath.Join(wire.CommandDir(cfg.Root, cfg.CommandID), name),
		limit:    cfg.Limit,
		noOutput: cfg.NoOutput,
		write:    func(f *os.File, p []byte) (int, error) { return f.Write(p) },
	}
}

// Write records p and always answers len(p) and nil.
func (s *captureStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		if s.noOutput || s.discarded {
			s.total += int64(len(p))
			break
		}
		if s.cur == nil && !s.openSegment() {
			s.total += int64(len(p))
			break
		}
		chunk := min(int64(len(p)), wire.SegmentSize-s.curSize)
		w, err := s.write(s.cur, p[:chunk])
		w = max(0, min(w, int(chunk)))
		s.total += int64(w)
		s.curSize += int64(w)
		if err == nil && int64(w) < chunk {
			err = io.ErrShortWrite
		}
		if err != nil {
			s.total += chunk - int64(w)
			s.sealCurrent()
		} else if s.curSize >= wire.SegmentSize {
			s.sealCurrent()
		}
		p = p[chunk:]
	}
	return n, nil
}

// Length is the number of bytes the stream has read.
func (s *captureStream) Length() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.total
}

// Close closes the segment being written.
func (s *captureStream) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeCurrent()
}

// Discard deletes the stream's segment files, keeping the directory, and
// stops further segments. It is idempotent.
func (s *captureStream) Discard() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discarded = true
	s.closeCurrent()
	if !captureIsDir(s.dir) {
		return
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if _, err := wire.ParseSegmentName(e.Name()); err != nil {
			continue
		}
		path := filepath.Join(s.dir, e.Name())
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			_ = os.Remove(path)
		}
	}
}

func (s *captureStream) closeCurrent() {
	if s.cur != nil {
		_ = s.cur.Close()
		s.cur = nil
	}
}

// sealCurrent closes the current segment so that the next byte opens another.
// A segment that holds nothing is removed instead of left behind.
func (s *captureStream) sealCurrent() {
	s.closeCurrent()
	if s.curSize == 0 {
		_ = os.Remove(s.curPath)
	}
}

// openSegment makes room and creates the segment at the current offset. It
// answers false when the segment cannot be had, and the caller drops the bytes.
func (s *captureStream) openSegment() bool {
	if !captureIsDir(s.dir) {
		return false
	}
	if !captureReclaim(s.root, s.dir, s.limit) {
		return false
	}
	path := filepath.Join(s.dir, wire.SegmentName(s.total))
	f, err := wire.OpenRegular(path, os.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL, captureFileMode)
	if err != nil {
		return false
	}
	s.cur, s.curPath, s.curSize = f, path, 0
	return true
}

func captureIsDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// captureSegment is one segment file found under the record directory.
type captureSegment struct {
	path   string
	offset int64
	size   int64
	mtime  time.Time
	sealed bool
}

// captureScan lists the segment files of every command under root: regular
// files with a name wire.ParseSegmentName accepts, in a stream directory that
// is a directory of its own and not a link. Everything else is ignored. A
// segment of ownDir counts as having a later segment, because the caller is
// about to create one there.
func captureScan(root, ownDir string) ([]captureSegment, error) {
	commands, err := os.ReadDir(filepath.Join(root, wire.CommandsDir))
	if err != nil {
		return nil, err
	}
	var segs []captureSegment
	for _, c := range commands {
		cmdDir := filepath.Join(root, wire.CommandsDir, c.Name())
		if !captureIsDir(cmdDir) {
			continue
		}
		_, statusErr := os.Lstat(filepath.Join(cmdDir, wire.StatusFile))
		statusWritten := statusErr == nil
		for _, stream := range [...]string{wire.StdoutDir, wire.StderrDir} {
			dir := filepath.Join(cmdDir, stream)
			if !captureIsDir(dir) {
				continue
			}
			segs = append(segs, captureScanStream(dir, dir == ownDir, statusWritten)...)
		}
	}
	return segs, nil
}

func captureScanStream(dir string, hasLaterAlways, statusWritten bool) []captureSegment {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var segs []captureSegment
	var last int64 = -1
	for _, e := range entries {
		offset, err := wire.ParseSegmentName(e.Name())
		if err != nil {
			continue
		}
		path := filepath.Join(dir, e.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		segs = append(segs, captureSegment{path: path, offset: offset, size: info.Size(), mtime: info.ModTime()})
		last = max(last, offset)
	}
	for i := range segs {
		segs[i].sealed = wire.Sealed(segs[i].size, hasLaterAlways || segs[i].offset < last, statusWritten)
	}
	return segs
}

// captureReclaim deletes sealed segments, oldest modification time first and
// the smaller offset first among equal times, until the segments of the whole
// sandbox plus one more segment fit in limit. It answers false when sealed
// segments run out before that.
func captureReclaim(root, ownDir string, limit int64) bool {
	segs, err := captureScan(root, ownDir)
	if err != nil {
		return false
	}
	var total int64
	var sealed []captureSegment
	for _, seg := range segs {
		total += seg.size
		if seg.sealed {
			sealed = append(sealed, seg)
		}
	}
	if total+wire.SegmentSize <= limit {
		return true
	}
	sort.Slice(sealed, func(i, j int) bool {
		a, b := sealed[i], sealed[j]
		if !a.mtime.Equal(b.mtime) {
			return a.mtime.Before(b.mtime)
		}
		if a.offset != b.offset {
			return a.offset < b.offset
		}
		return a.path < b.path
	})
	for _, seg := range sealed {
		if err := os.Remove(seg.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			continue
		}
		total -= seg.size
		if total+wire.SegmentSize <= limit {
			return true
		}
	}
	return false
}
