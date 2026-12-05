package gitcollector

import (
	"context"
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
		e.phase = phaseResolving
		ctx, cancel := context.WithCancel(s.ctx)
		e.cancel = cancel
		return e, ctx, e.src
	}
}

// attempt is one read of e: resolve the target revision, then read at it.
// Reader calls run without s.mu. A result for a retired entry or after
// Close is dropped.
func (s *Service) attempt(ctx context.Context, e *entry, src model.Source) {
	sha, err := s.reader.Resolve(ctx, src)

	s.mu.Lock()
	if s.stale(e) {
		s.release(e)
		s.mu.Unlock()
		return
	}
	if err != nil {
		s.fail(e, err)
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
	s.finish(e)
}

// fail records a failed attempt: the state follows failure and the stored
// reads stay as they were. The caller holds s.mu.
func (s *Service) fail(e *entry, err error) {
	e.state, e.reason = failure(err)
	e.message = err.Error()
	s.finish(e)
}

// finish ends an attempt: e's status is rebuilt and announced if it changed,
// and e is idle again. The caller holds s.mu.
func (s *Service) finish(e *entry) {
	s.release(e)
	e.phase = phaseIdle
	s.touch(e)
	e.due = s.clock.Now().Add(s.poll)
}
