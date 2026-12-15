//go:build !linux

package files

// statxBtime is linux-only; elsewhere no birth time is claimed and the
// caller falls back to an empty digest component.
func statxBtime(string) (sec, nsec int64, ok bool) {
	return 0, 0, false
}
