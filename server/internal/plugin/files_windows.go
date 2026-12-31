package plugin

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// FlushFileBuffers on a successfully opened read-only directory handle
// commonly returns ACCESS_DENIED on NTFS. Never suppress an open, stat,
// close, regular-file sync or other I/O failure.
func unsupportedDirSync(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_HANDLE) ||
		errors.Is(err, windows.ERROR_INVALID_FUNCTION) ||
		errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

func tryStageLock(f *os.File) (bool, error) {
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}
