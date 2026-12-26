package postgres

import (
	"context"
	"slices"
	"sync"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/packed"
)

// cachedAnalyses is how many opened analyses a Store keeps; one can hold tens of
// megabytes.
const cachedAnalyses = 4

// cache keeps the analyses opened last, so that requests for one analysis share
// its dictionary. The zero value is ready; it is safe for concurrent use.
type cache struct {
	mu sync.Mutex
	// opened holds the most recently used first.
	opened []cached
	// loading has a channel per analysis being opened, closed when that ends.
	loading map[model.AnalysisID]chan struct{}
}

type cached struct {
	id       model.AnalysisID
	analysis *packed.Analysis
}

// get returns analysis id, calling load when it is not kept. One load runs per
// ID at a time and the other callers wait for it, or leave with their context's
// error. A failed load is not remembered: each caller that waited for it then
// loads by itself, one at a time.
func (c *cache) get(ctx context.Context, id model.AnalysisID,
	load func() (*packed.Analysis, error),
) (*packed.Analysis, error) {
	for {
		a, wait, ours := c.claim(id)
		switch {
		case a != nil:
			return a, nil
		case ours:
			return c.fill(id, wait, load)
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// drop forgets analysis id, so that the next get loads it again.
func (c *cache) drop(id model.AnalysisID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.opened = slices.DeleteFunc(c.opened, func(e cached) bool { return e.id == id })
}

// claim returns the kept analysis, or the channel of its load; ours says the
// caller has to run that load.
func (c *cache) claim(id model.AnalysisID) (a *packed.Analysis, wait chan struct{}, ours bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := slices.IndexFunc(c.opened, func(e cached) bool { return e.id == id }); i >= 0 {
		e := c.opened[i]
		c.opened = slices.Insert(slices.Delete(c.opened, i, i+1), 0, e)
		return e.analysis, nil, false
	}
	if wait, ok := c.loading[id]; ok {
		return nil, wait, false
	}
	if c.loading == nil {
		c.loading = make(map[model.AnalysisID]chan struct{})
	}
	wait = make(chan struct{})
	c.loading[id] = wait
	return nil, wait, true
}

// fill runs the claimed load and keeps what it returns unless it fails.
func (c *cache) fill(id model.AnalysisID, wait chan struct{},
	load func() (*packed.Analysis, error),
) (a *packed.Analysis, err error) {
	// Deferred, so that no waiter is left behind if load panics.
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.loading, id)
		close(wait)
		if err == nil && a != nil {
			c.opened = slices.Insert(c.opened, 0, cached{id, a})
			c.opened = slices.Delete(c.opened, min(cachedAnalyses, len(c.opened)), len(c.opened))
		}
	}()
	return load()
}
