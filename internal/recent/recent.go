package recent

import (
	"container/list"
	"context"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// runTimeout bounds one run, however long its callers are willing to wait.
const runTimeout = time.Minute

// Runs shares one run per key among the callers that ask while it runs.
// The zero value is ready; safe for concurrent use.
type Runs[V any] struct {
	group singleflight.Group
}

// Do returns the value and error of the run of key, starting run unless one is
// running; then run is not called. The context run receives keeps ctx's values
// but not its cancellation or deadline, and ends one minute after the start. A
// caller whose ctx ends leaves with ctx's error while the run goes on; with a
// ctx already ended, nothing starts. A panic in run is returned as an error
// that carries the panic value and stack.
func (r *Runs[V]) Do(ctx context.Context, key string, run func(context.Context) (V, error)) (V, error) {
	var zero V
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	ended := r.group.DoChan(key, func() (any, error) {
		runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runTimeout)
		defer cancel()
		return contain(runCtx, run)
	})
	select {
	case res := <-ended:
		v, _ := res.Val.(V)
		return v, res.Err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

// contain calls run and turns its panic into an error: singleflight would
// otherwise end the process with it.
func contain[V any](ctx context.Context, run func(context.Context) (V, error)) (v V, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("recent: panic: %v\n\n%s", p, debug.Stack())
		}
	}()
	return run(ctx)
}

// Cache keeps the values used last and builds through a Runs.
// The zero value with fields set is ready; safe for concurrent use.
// The fields must not change once it is in use.
type Cache[V any] struct {
	Bound int           // most total size kept; the last used stays even when larger
	Size  func(V) int   // nil: each value counts 1
	Idle  time.Duration // 0: no time limit

	runs Runs[V]

	mu sync.Mutex
	// used holds an *entry[V] per kept value, the most recently used first.
	used  list.List
	byKey map[string]*list.Element
	total int
}

type entry[V any] struct {
	key    string
	value  V
	size   int
	usedAt time.Time
	expiry *time.Timer // nil without Idle
}

// Get returns the value of key, even when ctx has ended, if it is kept.
// Otherwise it runs build as Runs.Do does, sharing it and its error, and keeps
// the value unless build fails; that also happens when every caller has left.
func (c *Cache[V]) Get(ctx context.Context, key string, build func(context.Context) (V, error)) (V, error) {
	if v, ok := c.lookup(key); ok {
		return v, nil
	}
	return c.runs.Do(ctx, key, func(ctx context.Context) (V, error) {
		// A run that ended since the lookup above may have kept it.
		if v, ok := c.lookup(key); ok {
			return v, nil
		}
		v, err := build(ctx)
		if err == nil {
			c.keep(key, v)
		}
		return v, err
	})
}

// Drop forgets the kept value of key, so that the next Get builds it again. A
// build that is running is not affected: it is still shared and kept.
func (c *Cache[V]) Drop(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if at, ok := c.byKey[key]; ok {
		c.remove(at)
	}
}

// lookup returns the kept value of key and counts that as a use.
func (c *Cache[V]) lookup(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	at, ok := c.byKey[key]
	if !ok {
		var zero V
		return zero, false
	}
	c.used.MoveToFront(at)
	e := at.Value.(*entry[V])
	if e.expiry != nil {
		e.usedAt = time.Now()
		e.expiry.Reset(c.Idle)
	}
	return e.value, true
}

// keep adds the value of key and drops the least recently used until the rest
// fits under Bound.
func (c *Cache[V]) keep(key string, v V) {
	e := &entry[V]{key: key, value: v, size: 1}
	if c.Size != nil {
		e.size = c.Size(v)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if at, ok := c.byKey[key]; ok {
		c.remove(at)
	}
	if c.byKey == nil {
		c.byKey = make(map[string]*list.Element)
	}
	c.byKey[key] = c.used.PushFront(e)
	c.total += e.size
	if c.Idle > 0 {
		e.usedAt = time.Now()
		e.expiry = time.AfterFunc(c.Idle, func() { c.expire(e) })
	}
	for c.total > c.Bound && c.used.Len() > 1 {
		c.remove(c.used.Back())
	}
}

// expire drops e if it is still kept and was not used for Idle.
func (c *Cache[V]) expire(e *entry[V]) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// The timer may have fired just before a use reset it, or before e was
	// replaced.
	if at, ok := c.byKey[e.key]; ok && at.Value == e && time.Since(e.usedAt) >= c.Idle {
		c.remove(at)
	}
}

// remove forgets one kept value; c.mu is held.
func (c *Cache[V]) remove(at *list.Element) {
	e := c.used.Remove(at).(*entry[V])
	delete(c.byKey, e.key)
	c.total -= e.size
	if e.expiry != nil {
		e.expiry.Stop()
	}
}
