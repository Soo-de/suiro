package render

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// sysProcAttr puts a worker in its own process group and has the kernel kill
// it if the parent dies.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}

// limitData sets RLIMIT_DATA to n bytes, or to the hard limit if lower.
func limitData(n uint64) error {
	var old unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_DATA, &old); err != nil {
		return err
	}
	n = min(n, old.Max)
	return unix.Setrlimit(unix.RLIMIT_DATA, &unix.Rlimit{Cur: n, Max: n})
}
