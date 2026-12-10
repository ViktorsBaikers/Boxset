//go:build unix

package install

import "syscall"

// availableDiskBytes reports the bytes available to the caller on the volume
// that holds dir. The value is the filesystem's free-block count, not a
// guess based on existing file sizes.
func availableDiskBytes(dir string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	if stat.Bsize <= 0 {
		return 0, nil
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}
