package core

import (
	"context"
	"math"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// keptIdle is how long a prepared environment stays after its last use.
const keptIdle = time.Hour

// keptSize is the most endpoints plus filter rules the kept environments hold
// together: 28,000 at a Go memory limit of 900 MiB and in proportion to it,
// 28,000 when no limit is set. One weighs about 2.6 KiB as measured (994
// endpoints and 1,815 rules: 7.2 MiB), so 28,000 is about 70 MiB, under a
// tenth of that limit.
func keptSize(memoryLimit int64) int {
	const size, at = 28000, 900 << 20
	if memoryLimit == math.MaxInt64 {
		return size
	}
	return int(float64(memoryLimit) / at * size)
}

// explainable is a prepared environment with what one pair needs to know of
// the others. It is never written to once built and reaches no sets.Space and
// none of its sets, so any number of goroutines may explain from it.
type explainable struct {
	*prepared
	// limits are those it was built under, and firstCut is what
	// prepared.cutFrom returns for them.
	limits   model.Limits
	firstCut pair
}

// size is what an environment counts toward keptSize.
func (x *explainable) size() int { return len(x.nodes) + x.needs.rules }

// prepareExplainable prepares b, which passed check, for Explain. One runs at
// a time, which bounds the memory building takes; the wait ends with ctx.
func (a *analyzer) prepareExplainable(ctx context.Context, b model.Bundle) (*explainable, error) {
	select {
	case a.building <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-a.building }()
	p, err := a.prepare(ctx, b)
	if err != nil {
		return nil, err
	}
	limits := a.opts.Limits
	firstCut, err := p.cutFrom(ctx, limits)
	if err != nil {
		return nil, err
	}
	p.releaseSets()
	return &explainable{prepared: p, limits: limits, firstCut: firstCut}, nil
}

// releaseSets drops the Space and every set it built: sets never cross
// goroutines (see sets.Space), and explain reads none.
func (p *prepared) releaseSets() {
	p.space = nil
	for _, n := range p.nodes {
		n.classSets = nil
	}
}
