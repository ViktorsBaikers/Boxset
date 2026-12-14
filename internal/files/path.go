package files

// One current rooted-route diagnosis: what this exact path is right now —
// its case and normalization semantics, hardlink and recycle-bin routing,
// and the device+inode identity a later probe can compare against. A
// diagnosis is dated evidence, not authority: a changed identity means the
// route must be re-probed before any affected work trusts it again.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

type PathReport struct {
	RootPath     string `json:"rootPath"`
	ObservedAt   int64  `json:"observedAt"`
	State        string `json:"state"` // available | read_only | unavailable
	Case         string `json:"case"`  // sensitive | insensitive | unknown
	Normalize    string `json:"normalize"`
	Hardlink     string `json:"hardlink"` // supported | unsupported | unknown
	BinRename    string `json:"binRename"`
	InodeStable  bool   `json:"inodeStable"`
	Device       uint64 `json:"device,omitempty"`
	Inode        uint64 `json:"inode,omitempty"`
	RootDigest   string `json:"rootDigest,omitempty"`
	Writable     bool   `json:"writable"`
	Evidence     string `json:"evidence,omitempty"`
	SelfSameFile bool   `json:"selfSameFile,omitempty"`
}

// DiagnosePath probes one rooted path live and reports its current route
// evidence. Probe files are created inside the root and removed again; a
// root that refuses writes reports read_only with the write-dependent
// facts unknown instead of guessed. An unopenable or non-directory path
// reports unavailable — never an empty success.
func (s *Service) DiagnosePath(ctx context.Context, rootPath string) (PathReport, error) {
	out := PathReport{
		RootPath: rootPath, ObservedAt: s.now().Unix(),
		State: "unavailable", Case: "unknown", Normalize: "unknown",
		Hardlink: "unknown", BinRename: "unknown",
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	pre, preErr := os.Stat(rootPath)
	if preErr == nil && !pre.IsDir() {
		out.Evidence = "not_a_directory"
		return out, nil
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			out.Evidence = "permission_denied"
		} else {
			out.Evidence = "root_unavailable"
		}
		return out, nil
	}
	defer func() { _ = root.Close() }()
	// Identity comes from the pinned rooted handle, not a second unrooted
	// stat: if the path was recreated between the two stats, the rooted
	// facts and the path facts describe different directories and no
	// probe is trusted (changed root pauses the work before any effect).
	info, err := root.Stat(".")
	if err != nil {
		out.Evidence = "root_unavailable"
		return out, nil
	}
	if !info.IsDir() {
		out.Evidence = "not_a_directory"
		return out, nil
	}
	if preErr == nil && !os.SameFile(pre, info) {
		out.Evidence = "root_changed"
		return out, nil
	}
	out.State = "available"
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		out.Device = uint64(st.Dev)
		out.Inode = uint64(st.Ino)
		out.RootDigest = rootDigest(rootPath, out.Device, out.Inode, birthTime(rootPath))
	}
	// Self-collision: the root compared to itself by identity, the same
	// SameFile semantics placement relies on.
	if again, err := root.Stat("."); err == nil {
		out.SelfSameFile = os.SameFile(info, again)
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	probe, err := probeName()
	if err != nil {
		out.Evidence = "probe_failed"
		return out, nil
	}
	if err := root.WriteFile(probe, []byte("probe"), 0o600); err != nil {
		out.Writable = false
		if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) {
			out.State = "read_only"
			out.Evidence = "not_writable"
		} else {
			out.Evidence = "probe_failed"
		}
		return out, nil
	}
	defer func() { _ = root.Remove(probe) }()
	out.Writable = true

	upper := strings.ToUpper(probe)
	if upper == probe {
		upper = probe + "x"
	}
	out.Case = "sensitive"
	if caseOnly, _ := root.Stat(upper); caseOnly != nil {
		out.Case = "insensitive"
	}

	composed := probe + "é"
	decomposed := probe + "e\u0301"
	if err := root.WriteFile(composed, []byte("n"), 0o600); err == nil {
		decomposedInfo, _ := root.Stat(decomposed)
		out.Normalize = "none"
		if decomposedInfo != nil {
			out.Normalize = "nfd"
		}
		_ = root.Remove(composed)
	}

	link := probe + ".link"
	if err := root.Link(probe, link); err == nil {
		out.Hardlink = "supported"
		srcInfo, _ := root.Stat(probe)
		linkInfo, _ := root.Lstat(link)
		if srcInfo != nil && linkInfo != nil {
			if a, ok := srcInfo.Sys().(*syscall.Stat_t); ok {
				if b, ok := linkInfo.Sys().(*syscall.Stat_t); ok && a != nil && b != nil {
					out.InodeStable = uint64(a.Dev) == uint64(b.Dev) && uint64(a.Ino) == uint64(b.Ino)
				}
			}
		}
		_ = root.Remove(link)
	} else {
		out.Hardlink = "unsupported"
	}

	const bin = ".boxset-recycle"
	// Bin route is the actual device of the bin entry, not the mkdir
	// outcome: a pre-existing bin that is a file, or a symlink to another
	// filesystem, must not read as same_filesystem (an ErrExist mkdir
	// says nothing about where renames into it would land).
	if err := root.Mkdir(bin, 0o700); err == nil {
		out.BinRename = "same_filesystem"
	} else if errors.Is(err, fs.ErrExist) {
		out.BinRename = "unknown"
		if binInfo, serr := root.Stat(bin); serr == nil && binInfo.IsDir() {
			out.BinRename = "same_filesystem"
			if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
				if bt, bok := binInfo.Sys().(*syscall.Stat_t); bok && bt != nil {
					if uint64(bt.Dev) != uint64(st.Dev) {
						out.BinRename = "cross_filesystem"
					}
				} else {
					out.BinRename = "unknown"
				}
			}
		} else if serr == nil {
			out.BinRename = "unsupported"
		}
	} else if errors.Is(err, syscall.EXDEV) {
		out.BinRename = "cross_filesystem"
	} else {
		out.BinRename = "unsupported"
	}
	return out, nil
}

// probeName is unique per diagnosis, so concurrent probes of one root
// never create, link or remove each other's probe files.
func probeName() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf(".boxset-diagnose-%d-%s", os.Getpid(), hex.EncodeToString(b[:])), nil
}

// rootDigest binds a diagnosis to the exact root identity observed: the
// raw path spelling plus device, inode and (when statx provides it) the
// directory birth time. A recreated directory at the same path yields a
// different digest — including on filesystems that reuse inode numbers
// (container overlayfs), where btime is the distinguishing input. When
// btime is unavailable the digest falls back to path+device+inode alone
// and cannot distinguish a reused inode; that residual is accepted only
// where the kernel offers no btime. A consumer comparing digests sees the
// change and reprobes instead of trusting the old route.
func rootDigest(path string, device, inode uint64, btime string) string {
	identity := path + "\x00" + strconv.FormatUint(device, 10) + "\x00" + strconv.FormatUint(inode, 10)
	if btime != "" {
		identity += "\x00b" + btime
	}
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:])
}

// birthTime reads the directory's birth time (STATX_BTIME). It returns ""
// when statx or the btime mask is unavailable. A directory's btime is
// constant for its lifetime — probe files created inside it do not
// change it — so reprobe stability is preserved.
func birthTime(path string) string {
	sec, nsec, ok := statxBtime(path)
	if !ok {
		return ""
	}
	return strconv.FormatInt(sec, 10) + "." + strconv.FormatInt(nsec, 10)
}

const (
	statxBtimeMask   = 0x00000fff // STATX_BASIC_STATS|STATX_BTIME (overlayfs fills btime only with basic stats present)
	statxBtimeBit    = 0x00000800 // STATX_BTIME presence bit in the returned mask
	statxBufSize     = 256        // sizeof(struct statx)
	statxBtimeOffset = 80         // offsetof(struct statx, stx_btime): atime,btime,ctime,mtime order
	atFDCWDValue     = -100       // AT_FDCWD
)

// statxBtime issues a raw SYS_statx for STATX_BTIME. The stdlib syscall
// package exports no Statx, and x/sys/unix.Statx exists only on Linux, so
// the syscall is issued directly: it compiles on every platform and
// simply fails (fallback "") where unsupported.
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

func binaryLittleUint32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func binaryLittleUint64(b []byte) uint64 {
	return uint64(binaryLittleUint32(b[0:4])) | uint64(binaryLittleUint32(b[4:8]))<<32
}
