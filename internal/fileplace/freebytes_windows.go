package fileplace

import "golang.org/x/sys/windows"

// freeBytes reports bytes available to unprivileged users on path's
// volume, or -1 when the kernel cannot say.
func freeBytes(path string) int64 {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return -1
	}
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, nil, nil); err != nil {
		return -1
	}
	return int64(free)
}
