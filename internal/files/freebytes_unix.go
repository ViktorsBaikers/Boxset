//go:build !windows && !darwin && !freebsd && !openbsd && !netbsd

package files

import "syscall"

// freeBytes reads the filesystem's current free bytes for path, or nil
// when the kernel cannot say (unknown, never zero).
func freeBytes(path string) *int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return nil
	}
	if st.Frsize == 0 && st.Bsize == 0 {
		return nil
	}
	unit := int64(st.Frsize)
	if unit == 0 {
		unit = int64(st.Bsize)
	}
	free := int64(st.Bavail) * unit
	return &free
}
