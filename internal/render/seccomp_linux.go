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

// denySockets makes socket(AF_INET) and socket(AF_INET6) fail with EACCES on
// every thread of the process; every other system call stays allowed.
func denySockets() error {
	filter := socketFilter(runtime.GOARCH)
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

// socketFilter is the BPF program for goarch, amd64 or arm64. A call made
// under another architecture's numbering is refused too.
func socketFilter(goarch string) []unix.SockFilter {
	const (
		load = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		jeq  = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jge  = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
		ret  = unix.BPF_RET | unix.BPF_K
	)
	// Jumps count the instructions skipped; the program ends: allow, deny.
	arch := uint32(unix.AUDIT_ARCH_AARCH64)
	var x32 []unix.SockFilter
	if goarch == "amd64" {
		arch = unix.AUDIT_ARCH_X86_64
		x32 = []unix.SockFilter{{Code: jge, K: x32Bit, Jt: 5}}
	}
	n := uint8(len(x32)) //nolint:gosec // 0 or 1
	filter := []unix.SockFilter{
		{Code: load, K: offArch},
		{Code: jeq, K: arch, Jf: 6 + n},
		{Code: load, K: offNr},
	}
	filter = append(filter, x32...)
	return append(filter,
		unix.SockFilter{Code: jeq, K: unix.SYS_SOCKET, Jf: 3},
		unix.SockFilter{Code: load, K: offArg0},
		unix.SockFilter{Code: jeq, K: unix.AF_INET, Jt: 2},
		unix.SockFilter{Code: jeq, K: unix.AF_INET6, Jt: 1},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EACCES)},
	)
}
