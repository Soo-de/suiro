package collector

import (
	"container/heap"
	"context"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// phase is where an entry's read stands.
type phase int

const (
	phaseIdle phase = iota
	phaseQueued
	phaseResolving
	phaseReading
)

// reportAfterFailures is how many failed reads in a row it takes to report
// the error of a source that has a complete read.
const reportAfterFailures = 3

// entry is one watched source. All fields are guarded by Service.mu.
type entry struct {
	src model.Source // own copy
	// group names the sources a pause applies to together; "" = none.
	group string
	// full is set while a full read is owed: at creation and by Refresh, cleared only by a published read.
	full  bool
	phase phase

	due   time.Time
	seq   uint64
	index int // position in the poll heap; -1 outside it

	cancel  context.CancelFunc // of the running read
	removed bool
	// failures counts the failed reads since the last successful one.
	failures int

	state   model.SourceState
	reason  model.ReasonCode
	message string
	reads   map[model.ReadKey]model.Snapshot
	status  model.SourceStatus // last built
}

// newEntry returns a connecting entry for src, which it keeps.
func (s *Service) newEntry(src model.Source) *entry {
	e := &entry{
		src:   src,
		full:  true,
		index: -1,
		state: model.SourceConnecting,
		reads: make(map[model.ReadKey]model.Snapshot),
	}
	if s.group != nil {
		e.group = s.group(src)
	}
	e.status = buildStatus(e)
	return e
}

// enqueue puts e last in the queue of reads to start. The caller holds s.mu
// and signals s.cond.
func (s *Service) enqueue(e *entry) {
	e.phase = phaseQueued
	s.queue = append(s.queue, e)
}

// retire ends e: its running read is canceled and nothing more is published
// or emitted for it. The caller holds s.mu.
func (s *Service) retire(e *entry) {
	e.removed = true
	s.unschedule(e)
	if e.cancel != nil {
		e.cancel()
	}
}

// touch rebuilds e's status and, when it changed, marks e for the watcher.
// The caller holds s.mu.
func (s *Service) touch(e *entry) {
	st := buildStatus(e)
	if statusEqual(e.status, st) {
		return
	}
	e.status = st
	s.markDirty(e.src.ID)
}

// worker runs reads one at a time until Close.
func (s *Service) worker() {
	defer s.wg.Done()
	for {
		e, ctx, src := s.next()
		if e == nil {
			return
		}
		s.attempt(ctx, e, src)
	}
}

// next blocks until a live entry is queued, marks it resolving and returns
// it with its read's ctx and the definition to read; it returns nil after Close.
func (s *Service) next() (*entry, context.Context, model.Source) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		for len(s.queue) == 0 && !s.closed {
			s.cond.Wait()
		}
		if s.closed {
			return nil, nil, model.Source{}
		}
		e := s.queue[0]
		s.queue[0] = nil
		s.queue = s.queue[1:]
		if e.removed {
			continue
		}
		if until, wait := s.paused(e); wait {
			s.schedule(e, until)
			continue
		}
		e.phase = phaseResolving
		ctx, cancel := context.WithCancel(s.ctx)
		e.cancel = cancel
		return e, ctx, e.src
	}
}

// attempt is one read of e: resolve the target revision, then read at it.
// Reader calls run without s.mu. A result for a retired entry or after
// Close is dropped, except that its pause still applies to the group.
// No ReadAt starts while the group is paused.
func (s *Service) attempt(ctx context.Context, e *entry, src model.Source) {
	revision, err := s.reader.Resolve(ctx, src)

	s.mu.Lock()
	if s.stale(e) {
		s.pauseFor(e, err)
		s.release(e)
		s.mu.Unlock()
		return
	}
	if err != nil {
		s.fail(e, err)
		s.mu.Unlock()
		return
	}
	// Another source paused the group while this Resolve ran: the attempt ends
	// with the status and an owed full read as they were.
	if until, wait := s.paused(e); wait {
		s.release(e)
		s.schedule(e, until)
		s.mu.Unlock()
		return
	}
	if s.upToDate(e, revision) {
		s.skip(e)
		s.mu.Unlock()
		return
	}
	e.phase = phaseReading
	s.mu.Unlock()

	snap, err := s.reader.ReadAt(ctx, src, revision)

	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.stale(e):
		s.pauseFor(e, err)
		s.release(e)
	case err != nil:
		s.fail(e, err)
	default:
		s.publish(e, snap)
	}
}

// stale reports that nothing may be published or emitted for e any more.
// The caller holds s.mu.
func (s *Service) stale(e *entry) bool { return s.closed || e.removed }

// release frees e's read ctx. The caller holds s.mu.
func (s *Service) release(e *entry) {
	if e.cancel != nil {
		e.cancel()
		e.cancel = nil
	}
}

// publish stores a complete read as e's target read and clears every error.
// A published read settles the full read that was owed. The caller holds s.mu.
func (s *Service) publish(e *entry, snap model.Snapshot) {
	e.reads[model.ReadKey{Source: e.src.ID}] = snap
	e.full = false
	s.succeed(e)
}

// upToDate reports that a poll resolving to revision has nothing to read: no
// full read is owed and the stored target read is of that revision. A changed
// definition has a new entry, so the stored read is always of e's definition.
// The caller holds s.mu.
func (s *Service) upToDate(e *entry, revision string) bool {
	if e.full || revision == "" {
		return false
	}
	snap, ok := e.reads[model.ReadKey{Source: e.src.ID}]
	return ok && snap.Revision == revision
}

// skip ends a poll that found the stored read current; an earlier error is
// cleared, because the source answered. The caller holds s.mu.
func (s *Service) skip(e *entry) { s.succeed(e) }

// succeed ends a successful attempt, which starts the count of failures
// again. The caller holds s.mu.
func (s *Service) succeed(e *entry) {
	e.state, e.reason, e.message = model.SourceConnected, "", ""
	e.failures = 0
	s.finish(e, 0)
}

// fail records a failed attempt. The state follows Config.Failure, except
// that a source with a complete read keeps its status until
// reportAfterFailures in a row. The stored reads stay as they were, and a
// pause applies whether or not it is reported. The caller holds s.mu.
func (s *Service) fail(e *entry, err error) {
	f := s.failure(err)
	e.failures++
	if len(e.reads) == 0 || e.failures >= reportAfterFailures {
		e.state, e.reason = f.State, f.Reason
		e.message = err.Error()
	}
	s.finish(e, f.RetryAfter)
}

// finish ends an attempt: e's status is rebuilt and announced if it changed,
// and its next poll is one PollInterval away, or later when the attempt asks
// to wait longer. The caller holds s.mu.
func (s *Service) finish(e *entry, retryAfter time.Duration) {
	s.release(e)
	s.touch(e)
	due := s.clock.Now().Add(s.poll)
	if until := s.pause(e, retryAfter); until.After(due) {
		due = until
	}
	s.schedule(e, due)
}

// pauseFor applies the pause a dropped attempt asked for, if it failed. The
// caller holds s.mu.
func (s *Service) pauseFor(e *entry, err error) {
	if err != nil {
		s.pause(e, s.failure(err).RetryAfter)
	}
}

// pause applies a positive retryAfter to e's group, where the latest end of
// overlapping pauses holds, and returns this pause's end; it returns zero
// otherwise. The caller holds s.mu.
func (s *Service) pause(e *entry, retryAfter time.Duration) time.Time {
	if retryAfter <= 0 {
		return time.Time{}
	}
	until := s.clock.Now().Add(retryAfter)
	if e.group != "" && until.After(s.backoff[e.group]) {
		s.backoff[e.group] = until
	}
	return until
}

// paused reports whether e's group must wait, and until when. A wait that has
// ended is forgotten. The caller holds s.mu.
func (s *Service) paused(e *entry) (time.Time, bool) {
	until, ok := s.backoff[e.group]
	if !ok {
		return time.Time{}, false
	}
	if until.After(s.clock.Now()) {
		return until, true
	}
	delete(s.backoff, e.group)
	return time.Time{}, false
}

// schedule makes idle e wait in the poll heap until due. The caller holds s.mu.
func (s *Service) schedule(e *entry, due time.Time) {
	e.phase = phaseIdle
	e.due = due
	s.seq++
	e.seq = s.seq
	heap.Push(&s.polls, e)
	s.poke()
}

// unschedule takes e out of the poll heap if it is in it. The caller holds s.mu.
func (s *Service) unschedule(e *entry) {
	if e.index >= 0 {
		heap.Remove(&s.polls, e.index)
		s.poke()
	}
}

// poke tells the scheduler that the earliest poll may have changed.
func (s *Service) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// scheduler moves entries whose poll is due into the read queue and sleeps
// on one clock timer for the earliest of the rest. Cost: O(log n) per poll.
func (s *Service) scheduler() {
	defer s.wg.Done()
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		now := s.clock.Now()
		moved := false
		for len(s.polls) > 0 && !s.polls[0].due.After(now) {
			s.enqueue(heap.Pop(&s.polls).(*entry))
			moved = true
		}
		armed := len(s.polls) > 0
		var at time.Time
		if armed {
			at = s.polls[0].due
		}
		s.mu.Unlock()
		if moved {
			s.cond.Broadcast()
		}

		var fire <-chan time.Time
		stopTimer := func() {}
		if armed {
			fire, stopTimer = s.clock.Timer(at)
		}
		select {
		case <-fire:
		case <-s.wake:
		case <-s.stop:
		}
		stopTimer()
	}
}

// pollHeap is a min-heap of idle entries ordered by (due, seq); each entry
// keeps its position in index.
type pollHeap []*entry

func (h pollHeap) Len() int { return len(h) }

func (h pollHeap) Less(i, j int) bool {
	if !h[i].due.Equal(h[j].due) {
		return h[i].due.Before(h[j].due)
	}
	return h[i].seq < h[j].seq
}

func (h pollHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index = i
	h[j].index = j
}

func (h *pollHeap) Push(x any) {
	e := x.(*entry)
	e.index = len(*h)
	*h = append(*h, e)
}

func (h *pollHeap) Pop() any {
	old := *h
	n := len(old)
	e := old[n-1]
	old[n-1] = nil
	e.index = -1
	*h = old[:n-1]
	return e
}
