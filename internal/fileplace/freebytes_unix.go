//go:build !windows && !darwin && !freebsd && !openbsd && !netbsd

package fileplace

import "syscall"

// freeBytes reports bytes available to unprivileged users on path's
// filesystem, or -1 when the kernel cannot say.
func freeBytes(path string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
