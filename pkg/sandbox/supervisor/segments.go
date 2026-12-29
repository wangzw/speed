//go:build linux

package main

import (
	"cmp"
	"errors"
	"math"
	"os"
	"slices"
	"syscall"

	"github.com/vislake/speed/pkg/sandbox/internal/wire"
)

// streamSeg is one segment file of an output stream.
type streamSeg struct {
	Name   string
	Offset int64
	// Size is the file's size when it was listed.
	Size int64
}

// streamSegList lists the segments of stream (wire.StdoutDir or wire.StderrDir) under the command
// directory dir, in ascending offset order. Only regular files with a canonical segment name count;
// symbolic links, FIFOs, directories and any other name are untrusted input and are skipped, and a
// stream directory that is missing, a symbolic link or not a directory lists nothing.
func streamSegList(dir *os.File, stream string) ([]streamSeg, error) {
	d, err := os.OpenFile(lostPath(dir, stream), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = d.Close() }()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var segs []streamSeg
	for _, e := range entries {
		offset, perr := wire.ParseSegmentName(e.Name())
		if perr != nil || !e.Type().IsRegular() {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			continue
		}
		segs = append(segs, streamSeg{Name: e.Name(), Offset: offset, Size: info.Size()})
	}
	slices.SortFunc(segs, func(a, b streamSeg) int { return cmp.Compare(a.Offset, b.Offset) })
	return segs, nil
}

// streamSegEnd returns the end of the last segment, or 0 when there is none. An end past
// math.MaxInt64, which only a segment name the sandbox made up can give, is capped there.
func streamSegEnd(segs []streamSeg) int64 {
	if len(segs) == 0 {
		return 0
	}
	last := segs[len(segs)-1]
	if last.Size > math.MaxInt64-last.Offset {
		return math.MaxInt64
	}
	return last.Offset + last.Size
}
