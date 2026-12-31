//go:build windows

package local

import (
	"io/fs"
	"syscall"
)

const (
	// localSupported reports whether this platform runs local environments.
	localSupported = false
	// maxSocketPath is the longest unix socket path this platform accepts, in
	// bytes; the address keeps one byte for its terminating NUL.
	maxSocketPath = len(syscall.RawSockaddrUnix{}.Path) - 1
)

// ownedByProcess reports whether info describes a file owned by the process;
// this platform has no uid to compare, so it answers false.
func ownedByProcess(fs.FileInfo) bool { return false }
