//go:build integration && unix

package local

import (
	"io/fs"
	"syscall"
)

func init() { journeyFileOwner = unixFileOwner }

func unixFileOwner(info fs.FileInfo) (uint32, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}
