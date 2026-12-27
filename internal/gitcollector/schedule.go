package gitcollector

import (
	"container/heap"
	"context"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/Soo-de/suiro/internal/githubapp"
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

// published is a complete read and the definition it was read from.
type published struct {
	snap model.Snapshot
	git  model.GitSource
}

// entry is one watched source. All fields are guarded by Service.mu.
type entry struct {
	src model.Source // own copy
	// account is "host/owner" of the repository, lower-case; "" when the URL does not parse.
	account string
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
	reads   map[model.ReadKey]published
	status  model.SourceStatus // last built
}

// newEntry returns a connecting entry for src, which it keeps.
func newEntry(src model.Source) *entry {
	e := &entry{
		src:   src,
		full:  true,
		index: -1,
		state: model.SourceConnecting,
		reads: make(map[model.ReadKey]published),
	}
	if repo, err := githubapp.ParseRepoURL(src.Git.RepoURL); err == nil {
		e.account = repo.Host + "/" + strings.ToLower(repo.Owner)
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
		if until, wait := s.rateLimited(e); wait {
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
// Close is dropped, except that its rate limit still pauses the account.
// No ReadAt starts while the account is paused.
func (s *Service) attempt(ctx context.Context, e *entry, src model.Source) {
	sha, err := s.reader.Resolve(ctx, src)

	s.mu.Lock()
	if s.stale(e) {
		s.pause(e, err)
		s.release(e)
		s.mu.Unlock()
		return
	}
	if err != nil {
		s.fail(e, err)
		s.mu.Unlock()
		return
	}
	// Another source's rate limit arrived while this Resolve ran: the attempt
	// ends with the status and an owed full read as they were.
	if until, wait := s.rateLimited(e); wait {
		s.release(e)
		s.schedule(e, until)
		s.mu.Unlock()
		return
	}
	if s.upToDate(e, sha) {
		s.skip(e)
		s.mu.Unlock()
		return
	}
	e.phase = phaseReading
	s.mu.Unlock()

	snap, err := s.reader.ReadAt(ctx, src, sha)

	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.stale(e):
		s.pause(e, err)
		s.release(e)
	case err != nil:
		s.fail(e, err)
	default:
		s.publish(e, src, snap)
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
func (s *Service) publish(e *entry, src model.Source, snap model.Snapshot) {
	key := model.ReadKey{Source: e.src.ID}
	e.reads[key] = published{snap: snap, git: *src.Git}
	e.full = false
	e.state, e.reason, e.message = model.SourceConnected, "", ""
	s.finish(e, nil)
}

// upToDate reports that a poll resolving to sha has nothing to read: no full
// read is owed and the stored target read is of sha and of e's definition.
// The caller holds s.mu.
func (s *Service) upToDate(e *entry, sha string) bool {
	if e.full {
		return false
	}
	p, ok := e.reads[model.ReadKey{Source: e.src.ID}]
	return ok && p.snap.Revision == sha && reflect.DeepEqual(p.git, *e.src.Git)
}

// skip ends a poll that found the stored read current; an earlier error is
// cleared, because the source answered. The caller holds s.mu.
func (s *Service) skip(e *entry) {
	e.state, e.reason, e.message = model.SourceConnected, "", ""
	s.finish(e, nil)
}

// fail records a failed attempt. The state follows failure, except that a
// source with a complete read keeps its status until reportAfterFailures in a
// row. The stored reads stay as they were, and a rate limit pauses the account
// whether or not it is reported. The caller holds s.mu.
func (s *Service) fail(e *entry, err error) {
	e.failures++
	if len(e.reads) == 0 || e.failures >= reportAfterFailures {
		e.state, e.reason = failure(err)
		e.message = err.Error()
	}
	s.finish(e, err)
}

// finish ends an attempt: e's status is rebuilt and announced if it changed,
// and its next poll is one PollInterval away, or later while its account
// waits out a rate limit. A nil err, a successful read, resets the count of
// failures. The caller holds s.mu.
func (s *Service) finish(e *entry, err error) {
	if err == nil {
		e.failures = 0
	}
	s.release(e)
	s.touch(e)
	due := s.clock.Now().Add(s.poll)
	if until := s.pause(e, err); until.After(due) {
		due = until
	}
	s.schedule(e, due)
}

// pause applies a rate limit in err to e's account, where the latest end of
// overlapping limits holds, and returns this limit's end; it returns zero for
// any other err. The caller holds s.mu.
func (s *Service) pause(e *entry, err error) time.Time {
	var limit *githubapp.RateLimitError
	if !errors.As(err, &limit) {
		return time.Time{}
	}
	until := s.clock.Now().Add(limit.RetryAfter)
	if e.account != "" && until.After(s.backoff[e.account]) {
		s.backoff[e.account] = until
	}
	return until
}

// rateLimited reports whether e's account must wait, and until when. A wait
// that has ended is forgotten. The caller holds s.mu.
func (s *Service) rateLimited(e *entry) (time.Time, bool) {
	until, ok := s.backoff[e.account]
	if !ok || e.account == "" {
		return time.Time{}, false
	}
	if until.After(s.clock.Now()) {
		return until, true
	}
	delete(s.backoff, e.account)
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
