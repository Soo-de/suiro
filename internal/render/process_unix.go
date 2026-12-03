//go:build unix

package render

import "syscall"

// checkPlatform errors where a worker cannot be isolated.
func checkPlatform() error { return nil }

// killGroup kills every process of the group that pid leads.
func killGroup(pid int) error { return syscall.Kill(-pid, syscall.SIGKILL) }
