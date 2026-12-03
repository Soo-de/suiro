//go:build unix && !linux

package render

import "syscall"

// sysProcAttr puts a worker in its own process group.
func sysProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

// limitData does nothing: only the memory watchdog bounds a job here.
func limitData(uint64) error { return nil }

// denySockets does nothing: only denyNetwork's tripwires apply here.
func denySockets() error { return nil }
