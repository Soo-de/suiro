//go:build unix

package render

import (
	"os"
	"syscall"
)

// killedBySIGKILL reports whether the process ended by SIGKILL.
func killedBySIGKILL(state *os.ProcessState) bool {
	ws, ok := state.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == syscall.SIGKILL
}

// checkPlatform errors where a worker cannot be isolated.
func checkPlatform() error { return nil }

// killGroup kills every process of the group that pid leads.
func killGroup(pid int) error { return syscall.Kill(-pid, syscall.SIGKILL) }
