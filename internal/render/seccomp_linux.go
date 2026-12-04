//go:build linux && (amd64 || arm64)

package render

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Offsets in struct seccomp_data; both architectures are little-endian, so
// the low word of the first argument comes first.
const (
	offNr   = 0
	offArch = 4
	offArg0 = 16
)

// x32Bit marks the x32 system call numbers, which amd64 also accepts.
const x32Bit = 0x40000000

// denySockets makes every socket and socket pair except Unix-domain ones fail
// with EACCES, and io_uring_setup too (a ring can open connections without
// socket), on every thread of the process; every other system call stays
// allowed.
func denySockets() error {
	filter := socketFilter()
	prog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]} //nolint:gosec // a handful of instructions

	// no_new_privs belongs to a thread, and installing the filter needs it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("render: no_new_privs: %w", err)
	}
	r, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER,
		unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&prog))) //nolint:gosec // the kernel ABI takes a pointer
	if errno != 0 {
		return fmt.Errorf("render: seccomp: %w", errno)
	}
	// With TSYNC a positive result names a thread that could not be synced.
	if r != 0 {
		return errors.New("render: seccomp: threads could not be synchronized")
	}
	return nil
}

// jumpTo says where a conditional jump of the filter goes.
type jumpTo int

const (
	toNext  jumpTo = iota // the instruction after it
	toSkip                // the second instruction after it
	toDeny                // the final EACCES return
	toAllow               // the final ALLOW return
)

// filterStep is one instruction; a jump also says where each outcome goes.
type filterStep struct {
	ins             unix.SockFilter
	isJump          bool
	onTrue, onFalse jumpTo
}

// socketFilter is the BPF program for the architecture this program was built
// for; the call numbers come from the build, so it takes no architecture. A
// call made under another architecture's numbering is refused, and on amd64 so
// is any x32 call number.
func socketFilter() []unix.SockFilter {
	const (
		load = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		jeq  = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jge  = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
		ret  = unix.BPF_RET | unix.BPF_K
	)
	arch := uint32(unix.AUDIT_ARCH_AARCH64)
	if runtime.GOARCH == "amd64" {
		arch = unix.AUDIT_ARCH_X86_64
	}

	steps := []filterStep{
		{ins: unix.SockFilter{Code: load, K: offArch}},
		{ins: unix.SockFilter{Code: jeq, K: arch}, isJump: true, onTrue: toNext, onFalse: toDeny},
		{ins: unix.SockFilter{Code: load, K: offNr}},
	}
	if runtime.GOARCH == "amd64" {
		steps = append(steps, filterStep{ins: unix.SockFilter{Code: jge, K: x32Bit}, isJump: true, onTrue: toDeny, onFalse: toNext})
	}
	// io_uring_setup is tested before the argument load, which replaces the
	// call number in the accumulator.
	steps = append(steps,
		filterStep{ins: unix.SockFilter{Code: jeq, K: unix.SYS_IO_URING_SETUP}, isJump: true, onTrue: toDeny, onFalse: toNext},
		filterStep{ins: unix.SockFilter{Code: jeq, K: unix.SYS_SOCKET}, isJump: true, onTrue: toSkip, onFalse: toNext},
		filterStep{ins: unix.SockFilter{Code: jeq, K: unix.SYS_SOCKETPAIR}, isJump: true, onTrue: toNext, onFalse: toAllow},
		filterStep{ins: unix.SockFilter{Code: load, K: offArg0}},
		filterStep{ins: unix.SockFilter{Code: jeq, K: unix.AF_UNIX}, isJump: true, onTrue: toAllow, onFalse: toDeny},
		filterStep{ins: unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EACCES)}},
		filterStep{ins: unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW}},
	)

	// A jump counts the instructions it skips, so offsets come from the
	// positions of the two final returns instead of being written by hand.
	denyAt, allowAt := len(steps)-2, len(steps)-1
	offset := func(from int, to jumpTo) uint8 {
		switch to {
		case toSkip:
			return 1
		case toDeny:
			return uint8(denyAt - from - 1) //nolint:gosec // a handful of instructions
		case toAllow:
			return uint8(allowAt - from - 1) //nolint:gosec // a handful of instructions
		}
		return 0
	}
	filter := make([]unix.SockFilter, len(steps))
	for i, st := range steps {
		filter[i] = st.ins
		if st.isJump {
			filter[i].Jt, filter[i].Jf = offset(i, st.onTrue), offset(i, st.onFalse)
		}
	}
	return filter
}
