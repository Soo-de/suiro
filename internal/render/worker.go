package render

import (
	"context"
	"os/exec"
)

// WorkerMain runs a render worker and exits when the program was started as
// one; otherwise it returns at once. Every program that builds a Service, and
// the TestMain of tests that render, call it first.
func WorkerMain() {}

// command returns the worker process for one job whose directory is dir.
func (s *Service) command(ctx context.Context, dir string) *exec.Cmd {
	panic("render: not implemented")
}
