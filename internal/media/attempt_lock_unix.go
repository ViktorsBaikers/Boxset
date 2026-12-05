//go:build unix && !aix

package media

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// lockAdmission takes an exclusive non-blocking flock on the persistent
// admission inode. EWOULDBLOCK/EAGAIN mean another writer holds admission;
// every other errno is surfaced so a broken filesystem never reads as busy.
// os.OpenFile opens close-on-exec, so an exec'd worker or guardian cannot keep
// the parent's admission locked.
func lockAdmission(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, ErrBusy
		}
		return nil, fmt.Errorf("media: admission lock %s: %w", path, err)
	}
	return file, nil
}

// processAlive reports whether pid still exists. Only ESRCH proves the process
// gone; EPERM and every other error are an indeterminate answer treated as
// alive, so reconciliation never releases a live attempt.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return true
	}
	err = process.Signal(syscall.Signal(0))
	if err == nil {
		return true
	}
	if errors.Is(err, syscall.ESRCH) || errors.Is(err, os.ErrProcessDone) {
		return false
	}
	return true
}
