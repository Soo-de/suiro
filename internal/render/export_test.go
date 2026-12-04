package render

import (
	"context"
	"os/exec"
)

// Command exposes the worker command of one job to the isolation tests.
func Command(s *Service, ctx context.Context, dir string) *exec.Cmd { return s.command(ctx, dir) }

// DenyNetwork exposes the network guard to the isolation tests.
var DenyNetwork = denyNetwork

// ErrNoNetwork is the error the network tripwires return.
var ErrNoNetwork = errNoNetwork

// RaceEnabled reports whether this is a race build.
const RaceEnabled = raceEnabled
