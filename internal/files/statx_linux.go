//go:build linux

package files

import (
	"runtime"
	"syscall"
	"unsafe"
)

const (
	statxBtimeMask   = 0x00000fff // STATX_BASIC_STATS|STATX_BTIME (overlayfs fills btime only with basic stats present)
	statxBtimeBit    = 0x00000800 // STATX_BTIME presence bit in the returned mask
	statxBufSize     = 256        // sizeof(struct statx)
	statxBtimeOffset = 80         // offsetof(struct statx, stx_btime): atime,btime,ctime,mtime order
)

// statxBtime issues a raw SYS_statx for STATX_BTIME. The stdlib syscall
// package exports no Statx, and x/sys/unix.Statx exists only on Linux, so
// the syscall is issued directly; it fails (fallback "") where unsupported.
func statxBtime(path string) (sec, nsec int64, ok bool) {
	num, known := statxSyscallNumber()
	if !known {
		return 0, 0, false
	}
	buf := make([]byte, statxBufSize)
	pathPtr, err := syscall.BytePtrFromString(path)
	if err != nil {
		return 0, 0, false
	}
	_, _, errno := syscall.Syscall6(num, uintptr(^uintptr(99)), uintptr(unsafe.Pointer(pathPtr)), 0, statxBtimeMask, uintptr(unsafe.Pointer(&buf[0])), 0) // AT_FDCWD=-100
	if errno != 0 {
		return 0, 0, false
	}
	mask := binaryLittleUint32(buf[0:4])
	if mask&statxBtimeBit == 0 {
		return 0, 0, false
	}
	sec = int64(binaryLittleUint64(buf[statxBtimeOffset : statxBtimeOffset+8]))
	nsec = int64(binaryLittleUint32(buf[statxBtimeOffset+8 : statxBtimeOffset+12]))
	return sec, nsec, true
}

func statxSyscallNumber() (uintptr, bool) {
	switch runtime.GOARCH {
	case "amd64":
		return 332, true // SYS_statx
	case "arm64":
		return 383, true
	default:
		return 0, false
	}
}
