//go:build darwin || freebsd || openbsd || netbsd

package files

import "syscall"

// freeBytes reads the filesystem's current free bytes for path, or nil
// when the kernel cannot say (unknown, never zero). BSD Statfs_t has no
// Frsize; the fundamental block size is the unit.
func freeBytes(path string) *int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return nil
	}
	if st.Bsize == 0 {
		return nil
	}
	free := int64(st.Bavail) * int64(st.Bsize)
	return &free
}
