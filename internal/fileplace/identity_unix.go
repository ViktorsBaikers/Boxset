//go:build !windows

package fileplace

import (
	"io/fs"
	"syscall"
)

// fileIdentityNums extracts device, inode, and link count from info's
// platform stat, or ok=false when the stat carries no unix identity.
func fileIdentityNums(info fs.FileInfo) (dev, ino uint64, nlink uint32, ok bool) {
	st, is := info.Sys().(*syscall.Stat_t)
	if !is || st == nil {
		return 0, 0, 0, false
	}
	return uint64(st.Dev), uint64(st.Ino), uint32(st.Nlink), true
}
