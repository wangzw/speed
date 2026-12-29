package wire

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// ErrNotRegular reports that a path does not name a regular file, or that its last
// component is a symbolic link.
var ErrNotRegular = errors.New("wire: not a regular file")

// OpenRegular opens path with O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC added to flag and answers
// ErrNotRegular unless the opened file is a regular file. A symbolic link, a FIFO, a
// socket and a directory are all refused.
//
// Only the last component is guarded: a symbolic link in a directory above it is still
// followed. The open never blocks on a FIFO, and the file type is checked on the opened
// descriptor, so it cannot change between the check and the use.
func OpenRegular(path string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, perm) //nolint:gosec // G304: the caller names the path; the last component is guarded by O_NOFOLLOW and the type check.
	if err != nil {
		switch {
		case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.ENXIO), errors.Is(err, syscall.EISDIR):
			return nil, fmt.Errorf("%w: %s", ErrNotRegular, path)
		}
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %s", ErrNotRegular, path)
	}
	return f, nil
}
