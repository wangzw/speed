package log

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// ArchivesInWriteOrder returns the files of the file destination whose active file is path: its
// archives and then path itself, oldest write first. Each element is a path inside the directory
// of path. The active file is omitted when it does not exist. Only archives named by this
// module's own rotation are listed; directories and any other file are left out.
//
// Archives are ordered by modification time, then by the stamp in the name, then by the sequence
// number in the name, the last two compared as numbers. The name keys only break ties between
// equal modification times. A tool that copies archives without their modification times, or
// resets them, defeats the primary key, and the order is then not guaranteed.
//
// The result is a snapshot taken without the destination's lock. A file renamed or deleted by a
// concurrent rotation or prune after it was listed may be missing when the caller opens it. A
// directory that cannot be read is returned as an error, wrapping fs.ErrNotExist when it is
// absent, and no partial list is returned.
func ArchivesInWriteOrder(path string) ([]string, error) {
	dir, prefix, ext := splitLogPath(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	type dated struct {
		archiveFile
		mtime time.Time
	}
	current := filepath.Base(path)
	var archives []dated
	hasCurrent := false
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == current {
			hasCurrent = true
			continue
		}
		a, ok := parseArchiveName(dir, prefix, ext, name)
		if !ok {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		archives = append(archives, dated{archiveFile: a, mtime: info.ModTime()})
	}
	slices.SortFunc(archives, func(a, b dated) int {
		return cmp.Or(
			a.mtime.Compare(b.mtime),
			a.stamp.Compare(b.stamp),
			cmp.Compare(a.seq, b.seq),
		)
	})
	ordered := make([]string, 0, len(archives)+1)
	for _, a := range archives {
		ordered = append(ordered, a.name)
	}
	if hasCurrent {
		ordered = append(ordered, filepath.Join(dir, current))
	}
	return ordered, nil
}
