package files

import (
	"io/fs"

	"golang.org/x/sys/windows"
)

// statNums extracts volume serial, file index, and link count from
// info's handle information, or ok=false when it carries none.
func statNums(info fs.FileInfo) (dev, ino uint64, nlink uint32, ok bool) {
	st, is := info.Sys().(*windows.ByHandleFileInformation)
	if !is || st == nil {
		return 0, 0, 0, false
	}
	return uint64(st.VolumeSerialNumber),
		uint64(st.FileIndexHigh)<<32 | uint64(st.FileIndexLow),
		st.NumberOfLinks, true
}
