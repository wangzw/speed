//go:build windows

package sqlite

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

const lockRangeLow, lockRangeHigh = 0xffffffff, 0xffffffff

func lockFile(path string) (func() error, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	overlapped := new(windows.Overlapped)
	err = windows.LockFileEx(handle,
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, lockRangeLow, lockRangeHigh, overlapped)
	if err != nil {
		_ = windows.CloseHandle(handle)
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, errFileLocked
		}
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
	return func() error {
		unlockErr := windows.UnlockFileEx(handle, 0, lockRangeLow, lockRangeHigh, overlapped)
		closeErr := windows.CloseHandle(handle)
		return errors.Join(unlockErr, closeErr)
	}, nil
}
