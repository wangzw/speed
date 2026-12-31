//go:build unix

package local

import (
	"io/fs"
	"os"
	"syscall"
)

const (
	// localSupported reports whether this platform runs local environments.
	localSupported = true
	// maxSocketPath is the longest unix socket path this platform accepts, in
	// bytes; the address keeps one byte for its terminating NUL.
	maxSocketPath = len(syscall.RawSockaddrUnix{}.Path) - 1
)

// ownedByProcess reports whether info, as os.Lstat or os.Stat returned it,
// describes a file owned by the process's uid.
func ownedByProcess(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int64(st.Uid) == int64(os.Getuid())
}
