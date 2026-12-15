//go:build linux

package identify

import (
	"os"
	"syscall"
)

// openMaterial opens the verified regular file without following a
// final-component symlink swapped in after the Lstat check.
func openMaterial(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}
