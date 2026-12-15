//go:build !linux

package identify

import "os"

// openMaterial is unreachable in an admitted production probe on this
// platform (the packaged admission targets linux only); keep the plain
// open so the package builds everywhere.
func openMaterial(path string) (*os.File, error) {
	return os.Open(path)
}
