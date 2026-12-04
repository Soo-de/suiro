package render

import (
	"context"
	"os/exec"

	"github.com/Soo-de/suiro/internal/rpc"
)

// Command exposes the worker command of one job to the isolation tests.
func Command(s *Service, ctx context.Context, dir string) *exec.Cmd { return s.command(ctx, dir) }

// DenyNetwork exposes the network guard to the isolation tests.
var DenyNetwork = denyNetwork

// ErrNoNetwork is the error the network tripwires return.
var ErrNoNetwork = errNoNetwork

// RaceEnabled reports whether this is a race build.
const RaceEnabled = raceEnabled

// StackFrames exposes the filter that picks stack frames out of a crash report.
var StackFrames = stackFrames

// SetExecutable makes s start path, instead of this program, as the worker of
// its jobs, so tests can stand in a worker that ends a given way.
func SetExecutable(s *Service, path string) { s.executable = path }

// WorkerEnd is how a worker process ended, as the classification sees it.
type WorkerEnd struct {
	ExitCode int    // -1 when the worker never ran or a signal ended it
	SIGKILL  bool   // a SIGKILL ended it
	TimedOut bool   // the job's deadline passed
	Stdout   []byte // what the parent read, at most MessageLimit+1 bytes
	Stderr   []byte // what the parent read, at most 64 KiB
}

// Classify returns what Render returns for req when its worker ended as end
// and the caller's context is still live.
func Classify(s *Service, req rpc.RenderRequest, end WorkerEnd) rpc.RenderResult {
	res, f := s.classify(workerEnd{
		exitCode: end.ExitCode, sigkill: end.SIGKILL, timedOut: end.TimedOut,
		stdout: end.Stdout, stderr: end.Stderr,
	})
	if f != nil {
		return failed(req.Source, f)
	}
	return res
}
