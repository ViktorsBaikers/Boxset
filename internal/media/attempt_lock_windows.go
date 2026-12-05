//go:build windows

package media

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// lockAdmission takes an exclusive non-blocking LockFileEx lock on the
// persistent admission inode. ERROR_LOCK_VIOLATION means another writer holds
// admission; every other error is surfaced so a failure never reads as busy.
func lockAdmission(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
	if err != nil {
		_ = file.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, ErrBusy
		}
		return nil, fmt.Errorf("media: admission lock %s: %w", path, err)
	}
	return file, nil
}

// processAlive reports whether pid still exists, using a process handle rather
// than a signal. Only a signaled handle or a definitively absent process proves
// it gone; access denial and every other error are indeterminate and treated as
// alive, so reconciliation never releases a live attempt.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return false
		}
		return true
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	status, err := windows.WaitForSingleObject(handle, 0)
	if err != nil {
		return true
	}
	return status == uint32(windows.WAIT_TIMEOUT)
}
