package files

import "golang.org/x/sys/windows"

// freeBytes reads the volume's current free bytes for path, or nil
// when the kernel cannot say (unknown, never zero).
func freeBytes(path string) *int64 {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	var free uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, nil, nil); err != nil {
		return nil
	}
	v := int64(free)
	return &v
}
