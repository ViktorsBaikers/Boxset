package fileplace

import (
	"io/fs"

	"golang.org/x/sys/windows"
)

// fileIdentityNums extracts volume serial, file index, and link count
// from info's handle information, or ok=false when it carries none.
func fileIdentityNums(info fs.FileInfo) (dev, ino uint64, nlink uint32, ok bool) {
	st, is := info.Sys().(*windows.ByHandleFileInformation)
	if !is || st == nil {
		return 0, 0, 0, false
	}
	return uint64(st.VolumeSerialNumber),
		uint64(st.FileIndexHigh)<<32 | uint64(st.FileIndexLow),
		st.NumberOfLinks, true
}
