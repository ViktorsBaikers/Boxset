//go:build linux

package child

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/ViktorsBaikers/Boxset/internal/logs"
	"golang.org/x/sys/unix"
)

const childEntry = "__boxset-child"
const protocolVersion = 1
const configLimit = 64 << 10
const frameLimit = 1024

type launchFixtureKey struct{}

type launchFixture struct {
	executable  string
	endpoints   func(int, int, int)
	checks      *ownerChecks
	acceptReady func()
	pipe        func() (*os.File, *os.File, error)
	self        func() (string, error)
	wait        func(*exec.Cmd) error
	fcntl       func(uintptr, int, int) (int, error)
	passcred    func(int, int, int, int) error
	observe     func(string, int, context.Context)
	drain       func()
}

type ownerChecks struct {
	prctl   func(int, uintptr, uintptr, uintptr, uintptr) error
	readInt func(int, uintptr, uintptr, uintptr, uintptr) (int, error)
	capget  func(*unix.CapUserHeader, *unix.CapUserData) error
	policy  func() ([]byte, error)
}

func nativeOwnerChecks() ownerChecks {
	return ownerChecks{prctl: unix.Prctl, readInt: unix.PrctlRetInt, capget: unix.Capget, policy: readManagedPolicy}
}

type childConfig struct {
	Version   int
	Role      string
	Spec      Spec
	Deadline  int64
	Directory string
	Input     bool
}

type childFrame struct {
	Version                 int
	Role                    string
	Phase                   string
	AttemptID               AttemptID
	Exit                    int
	TimedOut                bool
	Completion              CompletionState
	StartupDeadlineUnixNano int64
	CleanupDeadlineUnixNano int64
	exitKnown               bool
	timeoutKnown            bool
	boundary                string
}

func (f childFrame) MarshalJSON() ([]byte, error) {
	type plainFrame childFrame
	if f.Phase != "terminal" {
		return json.Marshal(plainFrame(f))
	}
	boundary := f.boundary
	if boundary == "" {
		boundary = "none"
	}
	return json.Marshal(struct {
		plainFrame
		ExitKnown          bool   `json:"exit_known"`
		TimeoutKnown       bool   `json:"timeout_known"`
		DiagnosticBoundary string `json:"diagnostic_boundary"`
	}{plainFrame(f), f.exitKnown, f.timeoutKnown, boundary})
}

func (f *childFrame) UnmarshalJSON(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return ErrCompletionUnknown
	}
	var frame childFrame
	var seen uint16
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok {
			return ErrCompletionUnknown
		}
		var bit uint16
		var target any
		switch key {
		case "Version":
			bit, target = 1, &frame.Version
		case "Role":
			bit, target = 2, &frame.Role
		case "Phase":
			bit, target = 4, &frame.Phase
		case "AttemptID":
			bit, target = 8, &frame.AttemptID
		case "Exit":
			bit, target = 16, &frame.Exit
		case "TimedOut":
			bit, target = 32, &frame.TimedOut
		case "Completion":
			bit, target = 64, &frame.Completion
		case "StartupDeadlineUnixNano":
			bit, target = 128, &frame.StartupDeadlineUnixNano
		case "CleanupDeadlineUnixNano":
			bit, target = 256, &frame.CleanupDeadlineUnixNano
		case "exit_known":
			bit = 512
		case "timeout_known":
			bit = 1024
		case "diagnostic_boundary":
			bit = 2048
		default:
			return ErrCompletionUnknown
		}
		if seen&bit != 0 {
			return ErrCompletionUnknown
		}
		seen |= bit
		value, err := decoder.Token()
		if err != nil {
			return err
		}
		if target != nil {
			switch target := target.(type) {
			case *int:
				number, ok := value.(json.Number)
				if !ok {
					return ErrCompletionUnknown
				}
				n, err := strconv.ParseInt(string(number), 10, strconv.IntSize)
				if err != nil {
					return err
				}
				*target = int(n)
			case *int64:
				number, ok := value.(json.Number)
				if !ok {
					return ErrCompletionUnknown
				}
				n, err := number.Int64()
				if err != nil {
					return err
				}
				*target = n
			case *bool:
				flag, ok := value.(bool)
				if !ok {
					return ErrCompletionUnknown
				}
				*target = flag
			case *string:
				text, ok := value.(string)
				if !ok {
					return ErrCompletionUnknown
				}
				*target = text
			case *CompletionState:
				text, ok := value.(string)
				if !ok {
					return ErrCompletionUnknown
				}
				*target = CompletionState(text)
			case *AttemptID:
				if value != json.Delim('[') {
					return ErrCompletionUnknown
				}
				for i := range target {
					value, err := decoder.Token()
					number, ok := value.(json.Number)
					if err != nil || !ok {
						return ErrCompletionUnknown
					}
					n, err := strconv.ParseUint(string(number), 10, 8)
					if err != nil {
						return err
					}
					target[i] = byte(n)
				}
				if value, err := decoder.Token(); err != nil || value != json.Delim(']') {
					return ErrCompletionUnknown
				}
			}
			continue
		}
		if bit == 2048 {
			boundary, ok := value.(string)
			if !ok || !validSourceBoundary(boundary) {
				return ErrCompletionUnknown
			}
			if boundary != "none" {
				frame.boundary = boundary
			}
		} else {
			known, ok := value.(bool)
			if !ok {
				return ErrCompletionUnknown
			}
			if bit == 512 {
				frame.exitKnown = known
			} else {
				frame.timeoutKnown = known
			}
		}
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return ErrCompletionUnknown
	}
	if _, err := decoder.Token(); err != io.EOF {
		return ErrCompletionUnknown
	}
	if frame.Phase == "terminal" {
		if seen != 4095 || frame.Role != "managed" {
			return ErrCompletionUnknown
		}
	} else if seen != 511 {
		return ErrCompletionUnknown
	}
	*f = frame
	return nil
}

func validSourceBoundary(boundary string) bool {
	switch boundary {
	case "none",
		"BC-ART-SRC:execution:child:spec:shape:shape",
		"BC-ART-SRC:execution:child:spec:argument:shape",
		"BC-ART-SRC:execution:child:start:input_file:identity",
		"BC-ART-SRC:execution:child:start:context:status",
		"BC-ART-SRC:execution:child:owner:dumpable_set:status",
		"BC-ART-SRC:execution:child:owner:dumpable_read:identity",
		"BC-ART-SRC:execution:child:owner:capability_read:read",
		"BC-ART-SRC:execution:child:owner:ptrace_capability:identity",
		"BC-ART-SRC:execution:child:restrictions:ptracer_clear:status",
		"BC-ART-SRC:execution:child:restrictions:no_new_privileges:status",
		"BC-ART-SRC:execution:child:restrictions:privileges_readback:identity",
		"BC-ART-SRC:execution:child:policy:read:read",
		"BC-ART-SRC:execution:child:policy:value:shape",
		"BC-ART-SRC:execution:child:socket:create:status",
		"BC-ART-SRC:execution:child:socket:passcred:status",
		"BC-ART-SRC:execution:child:poll:context:status",
		"BC-ART-SRC:execution:child:poll:syscall:status",
		"BC-ART-SRC:execution:child:poll:invalid_fd:identity",
		"BC-ART-SRC:execution:child:send:unnamed_before:identity",
		"BC-ART-SRC:execution:child:send:frame_size:bounds",
		"BC-ART-SRC:execution:child:send:context:status",
		"BC-ART-SRC:execution:child:send:complete_message:status",
		"BC-ART-SRC:execution:child:exhausted:extra_message:shape",
		"BC-ART-SRC:execution:child:receive:context:status",
		"BC-ART-SRC:execution:child:receive:message_read:read",
		"BC-ART-SRC:execution:child:receive:authenticated_message:identity",
		"BC-ART-SRC:execution:child:receive:rights_count:identity",
		"BC-ART-SRC:execution:child:receive:frame_decode:shape",
		"BC-ART-SRC:execution:child:receive:frame_identity:identity",
		"BC-ART-SRC:execution:child:receive:handoff_deadline:bounds",
		"BC-ART-SRC:execution:child:receive:unexpected_deadline:shape",
		"BC-ART-SRC:execution:child:launch:config_size:bounds",
		"BC-ART-SRC:execution:child:launch:input_descriptor:status",
		"BC-ART-SRC:execution:child:launch:input_flags:identity",
		"BC-ART-SRC:execution:child:launch:input_duplicate:status",
		"BC-ART-SRC:execution:child:launch:executable:read",
		"BC-ART-SRC:execution:child:launch:output_pipe:status",
		"BC-ART-SRC:execution:child:launch:guardian_start:status",
		"BC-ART-SRC:execution:child:launch:ready_observation:status",
		"BC-ART-SRC:execution:child:launch:passcred_disable:status",
		"BC-ART-SRC:execution:child:launch:config_pipe:status",
		"BC-ART-SRC:execution:child:launch:result_pipe:status",
		"BC-ART-SRC:execution:child:launch:liveness_pipe:status",
		"BC-ART-SRC:execution:child:launch:handoff_descriptor:status",
		"BC-ART-SRC:execution:child:launch:config_write_deadline:status",
		"BC-ART-SRC:execution:child:launch:config_write:write",
		"BC-ART-SRC:execution:child:launch:result_read_deadline:status",
		"BC-ART-SRC:execution:child:launch:configured_ready:identity",
		"BC-ART-SRC:execution:child:launch:startup_cancellation:status",
		"BC-ART-SRC:execution:child:launch:pre_effect_wait:status",
		"BC-ART-SRC:execution:child:rights:count:shape",
		"BC-ART-SRC:execution:child:rights:stat:read",
		"BC-ART-SRC:execution:child:rights:alias:identity",
		"BC-ART-SRC:execution:child:rights:flags:identity",
		"BC-ART-SRC:execution:child:rights:fifo_mode:identity",
		"BC-ART-SRC:execution:child:rights:input_mode:identity",
		"BC-ART-SRC:execution:child:frame:encode:bounds",
		"BC-ART-SRC:execution:child:frame:write:write",
		"BC-ART-SRC:execution:child:frame:decode:shape",
		"BC-ART-SRC:execution:child:frame:identity:identity",
		"BC-ART-SRC:execution:child:finish:terminal_deadline:identity",
		"BC-ART-SRC:execution:child:finish:trailing_frame:shape",
		"BC-ART-SRC:execution:child:finish:guardian_wait:status",
		"BC-ART-SRC:execution:child:finish:output_join:status",
		"BC-ART-SRC:execution:child:finish:guardian_status:status",
		"BC-ART-SRC:execution:child:finish:nonquiescent:identity",
		"BC-ART-SRC:execution:child:tree:initial_context:status",
		"BC-ART-SRC:execution:child:tree:target_start:status",
		"BC-ART-SRC:execution:child:tree:target_pidfd:status",
		"BC-ART-SRC:execution:child:tree:group_signal:status",
		"BC-ART-SRC:execution:child:tree:cleanup_wait:status",
		"BC-ART-SRC:execution:child:tree:target_wait:status",
		"BC-ART-SRC:execution:child:children:task_open:read",
		"BC-ART-SRC:execution:child:children:task_inventory:bounds",
		"BC-ART-SRC:execution:child:children:task_name:shape",
		"BC-ART-SRC:execution:child:children:children_open:read",
		"BC-ART-SRC:execution:child:children:children_read:bounds",
		"BC-ART-SRC:execution:child:children:pid_shape:shape",
		"BC-ART-SRC:execution:child:children:child_inventory:bounds",
		"BC-ART-SRC:execution:child:reap:context:status",
		"BC-ART-SRC:execution:child:reap:wait_any:status",
		"BC-ART-SRC:execution:child:reap:empty_observation:identity",
		"BC-ART-SRC:execution:child:reap:pin:status",
		"BC-ART-SRC:execution:child:reap:signal:status",
		"BC-ART-SRC:execution:child:reap:pinned_wait:status":
		return true
	}
	return false
}

// PrepareManagedOwner protects every private endpoint for the owner's lifetime.
func PrepareManagedOwner() error { return prepareManagedOwnerWith(nativeOwnerChecks()) }

func prepareManagedOwnerWith(checks ownerChecks) error {
	if err := checks.prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:owner:dumpable_set:status")
	}
	return verifyOwnerWith(checks)
}

func verifyOwner() error { return verifyOwnerWith(nativeOwnerChecks()) }

func verifyOwnerWith(checks ownerChecks) error {
	v, err := checks.readInt(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	if err != nil || v != 0 {
		return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:owner:dumpable_read:identity")
	}
	var caps [2]unix.CapUserData
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	if err := checks.capget(&header, &caps[0]); err != nil {
		return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:owner:capability_read:read")
	}
	mask := uint32(1) << uint(unix.CAP_SYS_PTRACE)
	if (caps[0].Effective|caps[0].Permitted|caps[0].Inheritable)&mask != 0 {
		return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:owner:ptrace_capability:identity")
	}
	return nil
}

func launchRestrictions(managed bool) error {
	return launchRestrictionsWith(managed, nativeOwnerChecks())
}

func launchRestrictionsWith(managed bool, checks ownerChecks) error {
	if err := verifyOwnerWith(checks); err != nil {
		return errors.Join(err, errors.New("owner_not_prepared"))
	}
	if err := checks.prctl(unix.PR_SET_PTRACER, 0, 0, 0, 0); err != nil {
		return sourceFailure(errors.Join(ErrJobUnavailable, errors.New("ptracer_clear")), "BC-ART-SRC:execution:child:restrictions:ptracer_clear:status")
	}
	if err := checks.prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return sourceFailure(errors.Join(ErrJobUnavailable, errors.New("no_new_privileges")), "BC-ART-SRC:execution:child:restrictions:no_new_privileges:status")
	}
	v, err := checks.readInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil || v != 1 {
		return sourceFailure(errors.Join(ErrJobUnavailable, errors.New("no_new_privileges_readback")), "BC-ART-SRC:execution:child:restrictions:privileges_readback:identity")
	}
	if managed {
		return managedPolicyWith(checks.policy)
	}
	return nil
}

func managedPolicy() error {
	return managedPolicyWith(readManagedPolicy)
}

func readManagedPolicy() ([]byte, error) {
	f, err := os.Open("/proc/sys/kernel/yama/ptrace_scope")
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, 16))
	_ = f.Close()
	return raw, err
}

func managedPolicyWith(read func() ([]byte, error)) error {
	raw, err := read()
	if err != nil {
		return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:policy:read:read")
	}
	if len(raw) > 2 || (string(raw) != "1\n" && string(raw) != "2\n" && string(raw) != "3\n" && string(raw) != "1" && string(raw) != "2" && string(raw) != "3") {
		return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:policy:value:shape")
	}
	return nil
}

func startManaged(ctx context.Context, spec Spec, input *os.File) (*Proc, error) {
	ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
	config := childConfig{Version: protocolVersion, Role: "managed", Spec: spec, Input: input != nil}
	deadline, _ := ctx.Deadline()
	config.Deadline = deadline.UnixNano()
	p, err := launchGuardian(ctx, cancel, config, input)
	if err != nil {
		cancel()
		return nil, err
	}
	return p, nil
}

func startCrashDiagnostic(ctx context.Context, dir string, input *os.File) (*Proc, error) {
	ctx, cancel := context.WithCancel(ctx)
	p, err := launchGuardian(ctx, cancel, childConfig{Version: protocolVersion, Role: "diagnostic", Directory: dir, Input: true}, input)
	if err != nil {
		cancel()
		return nil, err
	}
	return p, nil
}

func privatePair() ([2]int, error) { return privatePairWith(unix.Socketpair, unix.SetsockoptInt) }

func privatePairWith(pairFn func(int, int, int) ([2]int, error), passcred func(int, int, int, int) error) ([2]int, error) {
	pair, err := pairFn(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		return pair, sourceFailure(err, "BC-ART-SRC:execution:child:socket:create:status")
	}
	err = passcred(pair[0], unix.SOL_SOCKET, unix.SO_PASSCRED, 1)
	if err != nil {
		_ = unix.Close(pair[0])
		_ = unix.Close(pair[1])
		err = sourceFailure(err, "BC-ART-SRC:execution:child:socket:passcred:status")
	}
	return pair, err
}

func unnamed(fd int) bool {
	var address unix.RawSockaddrUnix
	length := uint32(unsafe.Sizeof(address))
	_, _, err := unix.Syscall(unix.SYS_GETSOCKNAME, uintptr(fd), uintptr(unsafe.Pointer(&address)), uintptr(unsafe.Pointer(&length)))
	return err == 0 && length == uint32(unsafe.Offsetof(address.Path)) && address.Family == unix.AF_UNIX
}

func socketWait(ctx context.Context, fd int, event int16) error {
	return socketWaitWith(ctx, fd, event, unix.Poll)
}

func socketWaitWith(ctx context.Context, fd int, event int16, pollFn func([]unix.PollFd, int) (int, error)) error {
	for {
		if err := ctx.Err(); err != nil {
			return sourceFailure(err, "BC-ART-SRC:execution:child:poll:context:status")
		}
		wait := 100
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return sourceFailure(context.DeadlineExceeded, "BC-ART-SRC:execution:child:poll:context:status")
			}
			wait = min(wait, max(1, int(remaining/time.Millisecond)))
		}
		poll := []unix.PollFd{{Fd: int32(fd), Events: event}}
		n, err := pollFn(poll, wait)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return sourceFailure(err, "BC-ART-SRC:execution:child:poll:syscall:status")
		}
		if n > 0 {
			if poll[0].Revents&unix.POLLNVAL != 0 {
				return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:poll:invalid_fd:identity")
			}
			return nil
		}
	}
}

func sendBootstrap(ctx context.Context, fd int, frame childFrame, rights []int) error {
	if !unnamed(fd) {
		return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:send:unnamed_before:identity")
	}
	raw, err := frame.MarshalJSON()
	if err != nil || len(raw) == 0 || len(raw) > frameLimit {
		return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:send:frame_size:bounds")
	}
	oob := unix.UnixCredentials(&unix.Ucred{Pid: int32(os.Getpid()), Uid: uint32(os.Geteuid()), Gid: uint32(os.Getegid())})
	if len(rights) > 0 {
		oob = append(oob, unix.UnixRights(rights...)...)
	}
	for {
		if err := ctx.Err(); err != nil {
			return sourceFailure(err, "BC-ART-SRC:execution:child:send:context:status")
		}
		n, err := unix.SendmsgN(fd, raw, oob, nil, unix.MSG_NOSIGNAL)
		if err == unix.EAGAIN || err == unix.EINTR {
			if err = socketWait(ctx, fd, unix.POLLOUT); err != nil {
				return err
			}
			continue
		}
		if err != nil || n != len(raw) || !unnamed(fd) {
			return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:send:complete_message:status")
		}
		return nil
	}
}

func bootstrapExhausted(fd int, allowEOF bool) error {
	var payload [1]byte
	n, _, flags, _, err := unix.Recvmsg(fd, payload[:], nil, unix.MSG_PEEK|unix.MSG_DONTWAIT|unix.MSG_CMSG_CLOEXEC)
	if err == unix.EAGAIN {
		return nil
	}
	if err != nil || n > 0 || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 || !allowEOF {
		return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:exhausted:extra_message:shape")
	}
	return nil
}

func receiveBootstrap(ctx context.Context, fd int, pid int, role, phase string, rightsCount int) (frame childFrame, rights []int, err error) {
	payload := make([]byte, frameLimit+1)
	oob := make([]byte, unix.CmsgSpace(unix.SizeofUcred)+unix.CmsgSpace(4*4))
	var n, control, flags int
	for {
		if err = ctx.Err(); err != nil {
			return frame, nil, sourceFailure(err, "BC-ART-SRC:execution:child:receive:context:status")
		}
		n, control, flags, _, err = unix.Recvmsg(fd, payload, oob, unix.MSG_CMSG_CLOEXEC)
		if err != unix.EAGAIN && err != unix.EINTR {
			break
		}
		if err = socketWait(ctx, fd, unix.POLLIN); err != nil {
			return frame, nil, err
		}
	}
	if err != nil {
		return frame, nil, sourceFailure(err, "BC-ART-SRC:execution:child:receive:message_read:read")
	}
	rights, cred, arrays, valid := parseBootstrapControl(oob[:control])
	defer func() {
		if err != nil {
			for _, right := range rights {
				_ = unix.Close(right)
			}
			rights = nil
		}
	}()
	if !valid || cred == nil || cred.Pid != int32(pid) || cred.Uid != uint32(os.Geteuid()) || cred.Gid != uint32(os.Getegid()) || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 || n < 1 || n > frameLimit || !unnamed(fd) {
		return frame, rights, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:receive:authenticated_message:identity")
	}
	wantRights := len(rights) == rightsCount || rightsCount == 3 && len(rights) == 4
	if rightsCount == 0 && (arrays != 0 || len(rights) != 0) || rightsCount > 0 && (arrays != 1 || !wantRights) {
		return frame, rights, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:receive:rights_count:identity")
	}
	if err = decodeStrict(payload[:n], &frame); err != nil {
		return frame, rights, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:receive:frame_decode:shape")
	}
	if frame.Version != protocolVersion || frame.Role != role || frame.Phase != phase || frame.AttemptID != (AttemptID{}) || frame.Completion != "" || frame.Exit != 0 || frame.TimedOut || frame.CleanupDeadlineUnixNano != 0 {
		return frame, rights, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:receive:frame_identity:identity")
	}
	if phase == "handoff" {
		if frame.StartupDeadlineUnixNano <= time.Now().UnixNano() {
			return frame, rights, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:receive:handoff_deadline:bounds")
		}
	} else if frame.StartupDeadlineUnixNano != 0 {
		return frame, rights, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:receive:unexpected_deadline:shape")
	}
	return frame, rights, nil
}

func parseBootstrapControl(oob []byte) (rights []int, cred *unix.Ucred, arrays int, valid bool) {
	control := len(oob)
	valid = true
	credentials, messages := 0, 0
	for offset := 0; offset < control; {
		if control-offset < unix.CmsgLen(0) {
			valid = false
			break
		}
		header := *(*unix.Cmsghdr)(unsafe.Pointer(&oob[offset]))
		length := int(header.Len)
		if length < unix.CmsgLen(0) || length > control-offset {
			valid = false
			break
		}
		body := oob[offset+unix.CmsgLen(0) : offset+length]
		messages++
		if header.Level != unix.SOL_SOCKET {
			valid = false
		}
		switch header.Type {
		case unix.SCM_RIGHTS:
			arrays++
			for i := 0; i+4 <= len(body); i += 4 {
				rights = append(rights, int(int32(binary.NativeEndian.Uint32(body[i:i+4]))))
			}
			if len(body)%4 != 0 || len(body) == 0 || len(body) > 16 {
				valid = false
			}
		case unix.SCM_CREDENTIALS:
			credentials++
			if len(body) != unix.SizeofUcred {
				valid = false
			} else {
				value := *(*unix.Ucred)(unsafe.Pointer(&body[0]))
				cred = &value
			}
		default:
			valid = false
		}
		offset += unix.CmsgSpace(len(body))
	}
	return rights, cred, arrays, valid && messages <= 2 && credentials == 1
}

func decodeStrict(raw []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return ErrJobUnavailable
	}
	return nil
}

func pipeFrame(file *os.File, frame childFrame) error {
	raw, err := frame.MarshalJSON()
	if err != nil || len(raw)+1 > frameLimit {
		return sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:frame:encode:bounds")
	}
	raw = append(raw, '\n')
	n, err := file.Write(raw)
	if err != nil || n != len(raw) {
		return sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:frame:write:write")
	}
	return nil
}

func readFrame(reader *bufio.Reader, role, phase string, attempt AttemptID) (childFrame, error) {
	var frame childFrame
	raw, err := reader.ReadSlice('\n')
	if err != nil || len(raw) > frameLimit || decodeStrict(raw, &frame) != nil {
		return frame, sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:frame:decode:shape")
	}
	if frame.Version != protocolVersion || frame.Role != role || frame.Phase != phase || frame.AttemptID != attempt {
		return frame, sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:frame:identity:identity")
	}
	return frame, nil
}

func launchGuardian(ctx context.Context, cancel context.CancelFunc, config childConfig, input *os.File) (proc *Proc, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	managed := config.Role == "managed"
	fixture, _ := ctx.Value(launchFixtureKey{}).(launchFixture)
	pipe, executable, wait := os.Pipe, os.Executable, (*exec.Cmd).Wait
	if fixture.pipe != nil {
		pipe = fixture.pipe
	}
	if fixture.self != nil {
		executable = fixture.self
	}
	if fixture.wait != nil {
		wait = fixture.wait
	}
	fcntl, passcred := unix.FcntlInt, unix.SetsockoptInt
	if fixture.fcntl != nil {
		fcntl = fixture.fcntl
	}
	if fixture.passcred != nil {
		passcred = fixture.passcred
	}
	checks := nativeOwnerChecks()
	if fixture.checks != nil {
		checks = *fixture.checks
	}
	if err := launchRestrictionsWith(managed, checks); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(config)
	if err != nil || len(raw) > configLimit {
		return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:config_size:bounds")
	}
	startup, cancelStartup := context.WithTimeout(ctx, waitDelay)
	defer cancelStartup()
	deadline, _ := startup.Deadline()
	pair, err := privatePair()
	if err != nil {
		return nil, sourceFailure(ErrJobUnavailable, sourceBoundary(err))
	}
	socket := os.NewFile(uintptr(pair[0]), "owner bootstrap")
	remote := os.NewFile(uintptr(pair[1]), "child bootstrap")
	owned := []*os.File{socket, remote}
	defer func() {
		for _, file := range owned {
			_ = file.Close()
		}
	}()
	var inputCopy *os.File
	if input != nil {
		inputFD, e := fileDescriptor(input)
		if e != nil {
			return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:input_descriptor:status")
		}
		flags, e := fcntl(uintptr(inputFD), unix.F_GETFL, 0)
		if e != nil || flags&unix.O_PATH != 0 || flags&unix.O_ACCMODE == unix.O_WRONLY {
			return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:input_flags:identity")
		}
		fd, e := fcntl(uintptr(inputFD), unix.F_DUPFD_CLOEXEC, 0)
		if e != nil {
			return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:input_duplicate:status")
		}
		inputCopy = os.NewFile(uintptr(fd), "child input")
		owned = append(owned, inputCopy)
	}
	self, err := executable()
	if err != nil {
		return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:executable:read")
	}
	if fixture.executable != "" {
		self = fixture.executable
	}
	outputRead, outputWrite, err := pipe()
	if err != nil {
		return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:output_pipe:status")
	}
	owned = append(owned, outputWrite)
	out := &capture{limit: Cap}
	drained := make(chan struct{})
	go func() {
		_, _ = io.Copy(out, outputRead)
		_ = outputRead.Close()
		if fixture.drain != nil {
			fixture.drain()
		}
		close(drained)
	}()
	cmd := exec.Command(self, childEntry, "1", "3", config.Role)
	cmd.Env = []string{Marker}
	cmd.Stdout, cmd.Stderr = outputWrite, outputWrite
	cmd.ExtraFiles = []*os.File{remote}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = outputWrite.Close()
		_ = outputRead.Close()
		<-drained
		return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:guardian_start:status")
	}
	_ = outputWrite.Close()
	_ = remote.Close()
	waited := make(chan error, 1)
	var waitOnce sync.Once
	startWait := func() { waitOnce.Do(func() { go func() { waited <- wait(cmd) }() }) }
	var resultRead, liveWrite *os.File
	var reader *bufio.Reader
	finishManaged := func(p *Proc, startupErr error) {
		finishDeadline := time.Unix(0, config.Deadline).Add(waitDelay)
		stop := context.AfterFunc(ctx, func() { _ = liveWrite.Close(); _ = resultRead.SetReadDeadline(time.Now().Add(waitDelay)) })
		terminal, frameErr := childFrame{Exit: -1}, startupErr
		if frameErr == nil {
			terminal, frameErr = readFrame(reader, "managed", "terminal", config.Spec.AttemptID)
		}
		cleanupEnd := minTime(finishDeadline, time.Now().Add(waitDelay))
		if frameErr == nil && terminal.CleanupDeadlineUnixNano > 0 {
			cleanupEnd = minTime(cleanupEnd, time.Unix(0, terminal.CleanupDeadlineUnixNano))
			_ = resultRead.SetReadDeadline(cleanupEnd)
		}
		if frameErr == nil && (terminal.StartupDeadlineUnixNano != 0 || terminal.Completion == TreeQuiescent && terminal.CleanupDeadlineUnixNano <= 0 || terminal.Completion != TreeQuiescent && terminal.Completion != CompletionUnknown || terminal.Exit < -1 || terminal.Exit > 255) {
			frameErr = sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:finish:terminal_deadline:identity")
		}
		result := Result{Exit: terminal.Exit, TimedOut: terminal.TimedOut, Completion: Completion{AttemptID: config.Spec.AttemptID, State: CompletionUnknown}}
		if frameErr == nil {
			result.exitKnown, result.timeoutKnown, result.boundary = terminal.exitKnown, terminal.timeoutKnown, terminal.boundary
		}
		if fixture.observe != nil {
			fixture.observe("terminal", cmd.Process.Pid, ctx)
		}
		if frameErr == nil {
			if _, err := reader.ReadByte(); err != io.EOF {
				frameErr = sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:finish:trailing_frame:shape")
			}
		}
		stop()
		_ = liveWrite.Close()
		_ = resultRead.Close()
		if frameErr != nil || terminal.Completion != TreeQuiescent {
			_ = outputRead.Close()
		}
		if frameErr != nil && (result.boundary == "" || result.boundary == "none") {
			result.boundary = sourceBoundary(frameErr)
		}
		var waitErr error
		select {
		case waitErr = <-waited:
			if waitErr != nil && (result.boundary == "" || result.boundary == "none") {
				result.boundary = "BC-ART-SRC:execution:child:finish:guardian_status:status"
			}
		case <-time.After(max(0, time.Until(cleanupEnd))):
			_ = cmd.Process.Kill()
			frameErr = sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:finish:guardian_wait:status")
		}
		if frameErr != nil && (result.boundary == "" || result.boundary == "none") {
			result.boundary = sourceBoundary(frameErr)
		}
		_ = outputRead.SetReadDeadline(cleanupEnd)
		select {
		case <-drained:
		case <-time.After(max(0, time.Until(cleanupEnd))):
			_ = outputRead.Close()
			if fixture.observe != nil {
				fixture.observe("output-join", cmd.Process.Pid, ctx)
			}
			<-drained
			frameErr = sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:finish:output_join:status")
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.TimedOut, result.timeoutKnown = true, true
		}
		if frameErr == nil && waitErr == nil && terminal.Completion == TreeQuiescent {
			result.Completion.State = TreeQuiescent
		} else {
			if frameErr == nil {
				boundary := "BC-ART-SRC:execution:child:finish:nonquiescent:identity"
				if waitErr != nil {
					boundary = "BC-ART-SRC:execution:child:finish:guardian_status:status"
				}
				frameErr = sourceFailure(ErrCompletionUnknown, boundary)
			}
		}
		p.finish(result, frameErr)
	}
	started := false
	effectsPossible := false
	defer func() {
		if !started {
			if managed && effectsPossible {
				// Owner EOF must reach the guardian before its cleanup bound expires.
				_ = liveWrite.Close()
				startWait()
				proc = &Proc{ctx: ctx, cancel: cancel, cmd: cmd, out: out, done: make(chan struct{})}
				failure := sourceFailure(ErrCompletionUnknown, sourceBoundary(err))
				err = nil
				go finishManaged(proc, failure)
				return
			}
			_ = cmd.Process.Kill()
			startWait()
			_ = outputRead.Close()
			select {
			case <-waited:
			case <-time.After(waitDelay):
				boundary := sourceBoundary(err)
				if boundary == "none" {
					boundary = "BC-ART-SRC:execution:child:launch:pre_effect_wait:status"
				}
				err = sourceFailure(ErrCompletionUnknown, boundary)
			}
			<-drained
		}
	}()
	if _, _, err := receiveBootstrap(startup, pair[0], cmd.Process.Pid, config.Role, "bootstrap-ready", 0); err != nil {
		return nil, sourceFailure(errors.Join(ErrJobUnavailable, errors.New("child_bootstrap_ready")), "BC-ART-SRC:execution:child:launch:ready_observation:status")
	}
	if err := bootstrapExhausted(pair[0], false); err != nil {
		return nil, err
	}
	if err := launchRestrictionsWith(managed, checks); err != nil {
		return nil, err
	}
	if err := passcred(pair[0], unix.SOL_SOCKET, unix.SO_PASSCRED, 0); err != nil {
		return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:passcred_disable:status")
	}
	configRead, configWrite, err := pipe()
	if err != nil {
		return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:config_pipe:status")
	}
	owned = append(owned, configRead, configWrite)
	var resultWrite *os.File
	resultRead, resultWrite, err = pipe()
	if err != nil {
		return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:result_pipe:status")
	}
	owned = append(owned, resultRead, resultWrite)
	var liveRead *os.File
	second := inputCopy
	if managed {
		liveRead, liveWrite, err = pipe()
		if err != nil {
			return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:liveness_pipe:status")
		}
		owned = append(owned, liveRead, liveWrite)
		second = liveRead
	}
	transferred := []*os.File{configRead, second, resultWrite}
	if managed && inputCopy != nil {
		transferred = append(transferred, inputCopy)
	}
	rights := make([]int, len(transferred))
	for i, file := range transferred {
		rights[i], err = fileDescriptor(file)
		if err != nil {
			return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:handoff_descriptor:status")
		}
	}
	if err := validateRights(rights, managed); err != nil {
		return nil, err
	}
	if err := sendBootstrap(startup, pair[0], childFrame{Version: protocolVersion, Role: config.Role, Phase: "handoff", StartupDeadlineUnixNano: deadline.UnixNano()}, rights); err != nil {
		return nil, sourceFailure(ErrJobUnavailable, sourceBoundary(err))
	}
	_ = socket.Close()
	_ = configRead.Close()
	_ = resultWrite.Close()
	if liveRead != nil {
		_ = liveRead.Close()
	}
	if inputCopy != nil {
		_ = inputCopy.Close()
	}
	if fixture.observe != nil {
		fixture.observe("handoff", cmd.Process.Pid, ctx)
	}
	if err := configWrite.SetWriteDeadline(deadline); err != nil {
		return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:config_write_deadline:status")
	}
	stopCancel := context.AfterFunc(startup, func() { _ = configWrite.Close(); _ = resultRead.Close() })
	defer stopCancel()
	effectsPossible = true
	if n, err := configWrite.Write(raw); err != nil || n != len(raw) {
		return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:config_write:write")
	}
	_ = configWrite.Close()
	if err := resultRead.SetReadDeadline(deadline); err != nil {
		return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:result_read_deadline:status")
	}
	reader = bufio.NewReaderSize(resultRead, frameLimit+1)
	if fixture.acceptReady != nil {
		fixture.acceptReady()
	}
	ready, err := readFrame(reader, config.Role, "configured-ready", config.Spec.AttemptID)
	if err != nil || ready.Completion != "" || ready.Exit != 0 || ready.TimedOut || ready.StartupDeadlineUnixNano != 0 || ready.CleanupDeadlineUnixNano != 0 {
		return nil, sourceFailure(errors.Join(ErrJobUnavailable, errors.New("child_configured_ready")), "BC-ART-SRC:execution:child:launch:configured_ready:identity")
	}
	if fixture.observe != nil {
		fixture.observe("configured", cmd.Process.Pid, ctx)
	}
	if !stopCancel() {
		return nil, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:launch:startup_cancellation:status")
	}
	if fixture.endpoints != nil && liveWrite != nil {
		liveFD, e := fileDescriptor(liveWrite)
		if e != nil {
			return nil, ErrJobUnavailable
		}
		resultFD, e := fileDescriptor(resultRead)
		if e != nil {
			return nil, ErrJobUnavailable
		}
		fixture.endpoints(cmd.Process.Pid, liveFD, resultFD)
	}
	// Only these endpoints survive startup in the owner; all sender aliases close.
	kept := owned[:0]
	for _, file := range owned {
		if file != resultRead && file != liveWrite {
			kept = append(kept, file)
		}
	}
	owned = kept
	p := &Proc{ctx: ctx, cancel: cancel, cmd: cmd, out: out, done: make(chan struct{})}
	started = true
	startWait()
	if !managed {
		_ = resultRead.Close()
		go p.finishDiagnostic(waited, outputRead, drained)
		return p, nil
	}
	_ = resultRead.SetReadDeadline(time.Unix(0, config.Deadline).Add(waitDelay))
	go finishManaged(p, nil)
	return p, nil
}

func fileDescriptor(file *os.File) (int, error) {
	raw, err := file.SyscallConn()
	if err != nil {
		return 0, err
	}
	var fd int
	err = raw.Control(func(value uintptr) { fd = int(value) })
	return fd, err
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (p *Proc) finishDiagnostic(waited <-chan error, output *os.File, drained <-chan struct{}) {
	var err error
	var cleanupEnd time.Time
	select {
	case err = <-waited:
		cleanupEnd = time.Now().Add(waitDelay)
	case <-p.ctx.Done():
		cleanupEnd = time.Now().Add(waitDelay)
		_ = p.cmd.Process.Kill()
		select {
		case err = <-waited:
		case <-time.After(max(0, time.Until(cleanupEnd))):
			err = ErrCompletionUnknown
		}
	}
	_ = output.SetReadDeadline(cleanupEnd)
	select {
	case <-drained:
	case <-time.After(max(0, time.Until(cleanupEnd))):
		_ = output.Close()
		<-drained
		err = ErrCompletionUnknown
	}
	result := Result{Exit: 0}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		result.Exit = exit.ExitCode()
		err = nil
	}
	p.finish(result, err)
}

func validateRights(rights []int, managed bool) error {
	if len(rights) != 3 && (!managed || len(rights) != 4) {
		return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:rights:count:shape")
	}
	seen := make(map[[2]uint64]bool, len(rights))
	for i, fd := range rights {
		var stat unix.Stat_t
		if unix.Fstat(fd, &stat) != nil {
			return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:rights:stat:read")
		}
		identity := [2]uint64{uint64(stat.Dev), stat.Ino}
		if seen[identity] {
			return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:rights:alias:identity")
		}
		seen[identity] = true
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
		if err != nil || flags&unix.O_PATH != 0 {
			return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:rights:flags:identity")
		}
		if i < 3 {
			mode := unix.O_RDONLY
			if i == 2 {
				mode = unix.O_WRONLY
			}
			if stat.Mode&unix.S_IFMT != unix.S_IFIFO || flags&unix.O_ACCMODE != mode {
				return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:rights:fifo_mode:identity")
			}
		} else if flags&unix.O_ACCMODE == unix.O_WRONLY {
			return sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:rights:input_mode:identity")
		}
	}
	return nil
}

// Enter is called explicitly before the owning binary's ordinary CLI or tests.
func Enter(args []string) (bool, int) {
	return enter(args, nil)
}

func enter(args []string, observe func(string, []int)) (bool, int) {
	if len(args) == 0 || args[0] != childEntry {
		return false, 0
	}
	if len(args) != 4 || args[1] != "1" || args[2] != "3" || (args[3] != "managed" && args[3] != "diagnostic") || len(os.Environ()) != 1 || os.Getenv(Name) != "1" {
		return true, 2
	}
	if runGuardian(args[3], observe) != nil {
		return true, 3
	}
	return true, 0
}

func runGuardian(role string, observe func(string, []int)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	parent := os.Getppid()
	if parent <= 1 {
		return ErrJobUnavailable
	}
	parentFD, err := unix.PidfdOpen(parent, 0)
	if err != nil {
		return errors.Join(ErrJobUnavailable, errors.New("guardian_parent_pidfd"))
	}
	defer func() { _ = unix.Close(parentFD) }()
	if os.Getppid() != parent {
		return ErrJobUnavailable
	}
	if err := PrepareManagedOwner(); err != nil {
		return errors.Join(err, errors.New("guardian_prepare"))
	}
	if err := launchRestrictions(role == "managed"); err != nil {
		return err
	}
	if role == "managed" {
		if unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) != nil {
			return errors.Join(ErrJobUnavailable, errors.New("guardian_set_subreaper"))
		}
		var value int32
		e := unix.Prctl(unix.PR_GET_CHILD_SUBREAPER, uintptr(unsafe.Pointer(&value)), 0, 0, 0)
		if e != nil || value != 1 {
			return errors.Join(ErrJobUnavailable, errors.New("guardian_read_subreaper"))
		}
		if _, err := ownedChildren(); err != nil {
			return err
		}
	}
	socket := os.NewFile(3, "guardian bootstrap")
	defer func() { _ = socket.Close() }()
	fd := 3
	if !unnamed(fd) {
		return ErrJobUnavailable
	}
	if observe != nil {
		observe("bootstrap", []int{fd})
	}
	value, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PASSCRED)
	if err != nil || value != 0 {
		return errors.Join(ErrJobUnavailable, errors.New("guardian_passcred"))
	}
	startup, cancel := context.WithTimeout(context.Background(), waitDelay)
	defer cancel()
	if err := sendBootstrap(startup, fd, childFrame{Version: protocolVersion, Role: role, Phase: "bootstrap-ready"}, nil); err != nil {
		return err
	}
	if unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PASSCRED, 1) != nil {
		return ErrJobUnavailable
	}
	handoff, rights, err := receiveBootstrap(startup, fd, parent, role, "handoff", 3)
	if err != nil {
		return err
	}
	if validateRights(rights, role == "managed") != nil {
		for _, right := range rights {
			_ = unix.Close(right)
		}
		return ErrJobUnavailable
	}
	for _, right := range rights {
		if err := unix.SetNonblock(right, true); err != nil {
			for _, fd := range rights {
				_ = unix.Close(fd)
			}
			return ErrJobUnavailable
		}
	}
	files := make([]*os.File, len(rights))
	for i, right := range rights {
		files[i] = os.NewFile(uintptr(right), "guardian handoff")
	}
	defer func() {
		for _, file := range files {
			_ = file.Close()
		}
	}()
	if err := bootstrapExhausted(fd, true); err != nil {
		return err
	}
	_ = socket.Close()
	deadline := time.Unix(0, handoff.StartupDeadlineUnixNano)
	if own, ok := startup.Deadline(); ok {
		deadline = minTime(deadline, own)
	}
	if files[0].SetReadDeadline(deadline) != nil {
		return ErrJobUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(files[0], configLimit+1))
	if err != nil || len(raw) > configLimit {
		return ErrJobUnavailable
	}
	_ = files[0].Close()
	var config childConfig
	if decodeStrict(raw, &config) != nil || config.Version != protocolVersion || config.Role != role {
		return ErrJobUnavailable
	}
	if role == "diagnostic" {
		if len(rights) != 3 || !config.Input || config.Directory == "" || len(config.Directory) > 4096 || strings.ContainsRune(config.Directory, 0) || config.Spec.Path != "" || config.Spec.Dir != "" || len(config.Spec.Args) != 0 || config.Spec.AttemptID != (AttemptID{}) || config.Spec.Timeout != 0 {
			return ErrJobUnavailable
		}
		if observe != nil {
			observe("diagnostic-protected", []int{rights[1], rights[2]})
		}
		if err := pipeFrame(files[2], childFrame{Version: protocolVersion, Role: role, Phase: "configured-ready"}); err != nil {
			return err
		}
		_ = files[2].Close()
		return logs.Monitor(config.Directory, files[1])
	}
	if validateSpec(config.Spec) != nil || config.Directory != "" || config.Input != (len(rights) == 4) || config.Deadline <= time.Now().UnixNano() {
		return ErrJobUnavailable
	}
	deadline = time.Unix(0, config.Deadline)
	ctx, cancelRun := context.WithDeadline(context.Background(), deadline)
	defer cancelRun()
	watching := make(chan struct{})
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		close(watching)
		var one [1]byte
		_, _ = files[1].Read(one[:])
		cancelRun()
	}()
	<-watching
	defer func() { _ = files[1].Close(); <-joined }()
	if observe != nil {
		observe("before-release", nil)
	}
	parentPoll := []unix.PollFd{{Fd: int32(parentFD), Events: unix.POLLIN}}
	n, err := unix.Poll(parentPoll, 0)
	if err != nil || n != 0 || launchRestrictions(true) != nil {
		return ErrJobUnavailable
	}
	if err := pipeFrame(files[2], childFrame{Version: protocolVersion, Role: role, Phase: "configured-ready", AttemptID: config.Spec.AttemptID}); err != nil {
		return err
	}
	if observe != nil {
		observe("protected", []int{rights[1], rights[2]})
	}
	var input *os.File
	if config.Input {
		input = files[3]
	}
	result, completeErr := superviseTree(ctx, config.Spec, input, observe)
	state := TreeQuiescent
	if completeErr != nil {
		state = CompletionUnknown
	}
	cleanupDeadline := int64(0)
	if !result.cleanupDeadline.IsZero() {
		cleanupDeadline = result.cleanupDeadline.UnixNano()
	}
	return pipeFrame(files[2], childFrame{Version: protocolVersion, Role: role, Phase: "terminal", AttemptID: config.Spec.AttemptID, Exit: result.Exit, TimedOut: result.TimedOut, Completion: state, CleanupDeadlineUnixNano: cleanupDeadline, exitKnown: result.exitKnown, timeoutKnown: result.timeoutKnown, boundary: result.boundary})
}

func superviseTree(ctx context.Context, spec Spec, input *os.File, observe func(string, []int)) (Result, error) {
	return superviseObservedTree(ctx, spec, input, observe, nativeTreeObservation())
}

func superviseObservedTree(ctx context.Context, spec Spec, input *os.File, observe func(string, []int), observation treeObservation) (result Result, err error) {
	result = Result{Exit: -1}
	defer func() {
		if err != nil {
			if result.boundary == "" {
				result.boundary = sourceBoundary(err)
			}
			err = &sourceError{cause: err, result: result}
		}
	}()
	if ctx.Err() != nil {
		return result, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:tree:initial_context:status")
	}
	if err := launchRestrictions(true); err != nil {
		return result, sourceFailure(ErrJobUnavailable, sourceBoundary(err))
	}
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = []string{Marker}
	if input != nil {
		cmd.Stdin = input
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := observation.start(cmd); err != nil {
		return result, sourceFailure(ErrJobUnavailable, "BC-ART-SRC:execution:child:tree:target_start:status")
	}
	if observe != nil {
		observe("target-started", []int{cmd.Process.Pid})
	}
	fd, err := observation.pin(cmd.Process.Pid, 0)
	if err != nil {
		result.cleanupDeadline = time.Now().Add(waitDelay)
		cleanup, cancel := context.WithDeadline(context.Background(), result.cleanupDeadline)
		defer cancel()
		_ = cmd.Process.Kill()
		waited := make(chan error, 1)
		go func() { waited <- observation.targetWait(cmd) }()
		select {
		case <-waited:
			_ = reapObservedTree(cleanup, observation)
		case <-cleanup.Done():
		}
		return result, sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:tree:target_pidfd:status")
	}
	defer func() { _ = unix.Close(fd) }()
	err = observation.poll(ctx, fd, unix.POLLIN)
	observedContext := ctx.Err()
	result.TimedOut, result.timeoutKnown = errors.Is(observedContext, context.DeadlineExceeded), true
	if err != nil {
		result.boundary = sourceBoundary(err)
	}
	cleanup := time.Now().Add(waitDelay)
	result.cleanupDeadline = cleanup
	// The unreaped leader pins its numeric group until the group is signaled.
	signalErr := observation.groupSignal(-cmd.Process.Pid, unix.SIGKILL)
	if signalErr != nil && signalErr != unix.ESRCH {
		err = sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:tree:group_signal:status")
		if result.boundary == "" || result.boundary == "none" {
			result.boundary = sourceBoundary(err)
		}
	}
	if err != nil {
		_ = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)
	}
	cleanupCtx, cancel := context.WithDeadline(context.Background(), cleanup)
	defer cancel()
	if waitErr := observation.poll(cleanupCtx, fd, unix.POLLIN); waitErr != nil {
		boundary := sourceBoundary(waitErr)
		if boundary == "none" {
			boundary = "BC-ART-SRC:execution:child:tree:cleanup_wait:status"
		}
		return result, sourceFailure(ErrCompletionUnknown, boundary)
	}
	waitErr := observation.targetWait(cmd)
	var exit *exec.ExitError
	if errors.As(waitErr, &exit) {
		result.Exit = exit.ExitCode()
		result.exitKnown = true
	} else if waitErr == nil {
		result.Exit = 0
		result.exitKnown = true
	} else {
		err = sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:tree:target_wait:status")
		if result.boundary == "" || result.boundary == "none" {
			result.boundary = sourceBoundary(err)
		}
	}
	if observe != nil {
		observe("cleanup", nil)
	}
	if cleanupErr := reapObservedTree(cleanupCtx, observation); cleanupErr != nil {
		return result, sourceFailure(ErrCompletionUnknown, sourceBoundary(cleanupErr))
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		err = nil
	}
	return result, err
}

func ownedChildren() ([]int, error) { return ownedChildrenAt("/proc/self/task") }

func ownedChildrenAt(root string) ([]int, error) {
	dir, err := os.Open(root)
	if err != nil {
		return nil, sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:children:task_open:read")
	}
	tasks, err := dir.ReadDir(257)
	_ = dir.Close()
	if err != nil && err != io.EOF || len(tasks) > 256 {
		return nil, sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:children:task_inventory:bounds")
	}
	children := make([]int, 0, 32)
	remaining := 64 << 10
	seen := make(map[int]bool)
	for _, task := range tasks {
		if _, err := strconv.ParseUint(task.Name(), 10, 32); err != nil {
			return nil, sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:children:task_name:shape")
		}
		file, err := os.Open(filepath.Join(root, task.Name(), "children"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:children:children_open:read")
		}
		raw, err := io.ReadAll(io.LimitReader(file, int64(remaining+1)))
		_ = file.Close()
		if err != nil || len(raw) > remaining {
			return nil, sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:children:children_read:bounds")
		}
		remaining -= len(raw)
		for _, text := range strings.Fields(string(raw)) {
			pid, err := strconv.Atoi(text)
			if err != nil || pid <= 0 {
				return nil, sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:children:pid_shape:shape")
			}
			if !seen[pid] {
				seen[pid] = true
				children = append(children, pid)
			}
			if len(children) > 4096 {
				return nil, sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:children:child_inventory:bounds")
			}
		}
	}
	return children, nil
}

type treeObservation struct {
	children    func() ([]int, error)
	pin         func(int, int) (int, error)
	wait        func(int, *unix.WaitStatus, int, *unix.Rusage) (int, error)
	signal      func(int, unix.Signal, *unix.Siginfo, int) error
	start       func(*exec.Cmd) error
	targetWait  func(*exec.Cmd) error
	groupSignal func(int, unix.Signal) error
	poll        func(context.Context, int, int16) error
}

func nativeTreeObservation() treeObservation {
	return treeObservation{children: ownedChildren, pin: unix.PidfdOpen, wait: unix.Wait4, signal: unix.PidfdSendSignal, start: (*exec.Cmd).Start, targetWait: (*exec.Cmd).Wait, groupSignal: unix.Kill, poll: socketWait}
}

func reapTree(ctx context.Context) error { return reapObservedTree(ctx, nativeTreeObservation()) }

func reapObservedTree(ctx context.Context, observation treeObservation) error {
	for {
		if ctx.Err() != nil {
			return sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:reap:context:status")
		}
		var status unix.WaitStatus
		pid, err := observation.wait(-1, &status, unix.WNOHANG, nil)
		if err == unix.EINTR {
			continue
		}
		if err == unix.ECHILD {
			return nil
		}
		if err != nil {
			return sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:reap:wait_any:status")
		}
		if pid > 0 {
			continue
		}
		children, err := observation.children()
		if err != nil {
			return sourceFailure(ErrCompletionUnknown, sourceBoundary(err))
		}
		if len(children) == 0 {
			return sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:reap:empty_observation:identity")
		}
		for _, pid := range children {
			fd, err := observation.pin(pid, 0)
			if err != nil {
				return sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:reap:pin:status")
			}
			err = observation.signal(fd, unix.SIGKILL, nil, 0)
			if err != nil && err != unix.ESRCH {
				_ = unix.Close(fd)
				return sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:reap:signal:status")
			}
			if err == nil || err == unix.ESRCH {
				err = socketWait(ctx, fd, unix.POLLIN)
				if err != nil {
					_ = unix.Close(fd)
					return sourceFailure(ErrCompletionUnknown, sourceBoundary(err))
				}
			}
			if err == nil {
				_, err = observation.wait(pid, &status, 0, nil)
			}
			_ = unix.Close(fd)
			if err != nil {
				return sourceFailure(ErrCompletionUnknown, "BC-ART-SRC:execution:child:reap:pinned_wait:status")
			}
		}
	}
}
