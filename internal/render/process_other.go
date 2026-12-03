//go:build !unix

package render

import (
	"errors"
	"os"
	"syscall"
)

func killedBySIGKILL(*os.ProcessState) bool { return false }

var errNotUnix = errors.New("render: worker isolation needs a Unix system")

// checkPlatform errors, so no Service exists here and the rest never runs.
func checkPlatform() error { return errNotUnix }

func sysProcAttr() *syscall.SysProcAttr { return nil }

func killGroup(int) error { return errNotUnix }

func limitData(uint64) error { return errNotUnix }

func denySockets() error { return errNotUnix }
