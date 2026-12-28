package api

import (
	"context"
	"math"
)

// keptEdges is the total size of the edge counts kept between summaries; one
// analysis counts 1 + its edges, so that one without paths counts too.
const keptEdges = 100_000

// memoryPerTurn is the Go memory limit that allows one more summary run.
const memoryPerTurn = 450 << 20

// turns bounds how many summary runs work at once. Make it with make(turns, n).
type turns chan struct{}

// take waits for a turn and returns nil once it is taken; when ctx ends first,
// or has ended, it takes none and returns ctx's error.
func (t turns) take(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case t <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// give returns a turn that take gave.
func (t turns) give() { <-t }

// summaryTurns is one turn per 450 MiB of Go memory limit, at least 2 and at
// most max(2, cpus); 2 when no limit is set (math.MaxInt64).
func summaryTurns(memoryLimit int64, cpus int) int {
	if memoryLimit == math.MaxInt64 {
		return 2
	}
	return max(2, int(min(memoryLimit/memoryPerTurn, int64(cpus))))
}
