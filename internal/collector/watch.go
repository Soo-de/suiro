package collector

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// watcher is the one active Watch. err is set before ended is closed.
type watcher struct {
	changed chan struct{} // capacity 1: something is dirty
	ended   chan struct{}
	err     error
}

// Watch implements rpc.Collector.Watch: "Watch replaces the collector's
// watch list with sources and streams their status until ctx is done or the
// stream breaks". It returns ctx.Err() on cancellation, ErrWatchReplaced
// when a newer Watch took over and ErrClosed after Close; a rejected list
// (ErrInvalidSource), a done ctx or a closed Service leave the list and the
// active Watch untouched. Cost: O(n_old + n_new) plus O(log n) per retired
// entry.
func (s *Service) Watch(ctx context.Context, sources []model.Source, emit func(model.SourceStatus)) error {
	list, err := s.validateSources(sources)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	w := &watcher{changed: make(chan struct{}, 1), ended: make(chan struct{})}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	start := s.clock.Now()
	s.replace(list)
	if old := s.watcher; old != nil {
		s.end(old, ErrWatchReplaced)
	}
	s.watcher = w
	s.clearDirty()
	batch := s.allStatuses()
	s.mu.Unlock()

	s.cond.Broadcast()
	return s.stream(ctx, w, emit, batch, start)
}

// validateSources checks that every source has its own unique ID, a kind in
// Config.Kinds and exactly the settings of that kind, and returns private
// copies of them in order.
func (s *Service) validateSources(sources []model.Source) ([]model.Source, error) {
	out := make([]model.Source, 0, len(sources))
	seen := make(map[model.SourceID]struct{}, len(sources))
	for i, src := range sources {
		var why string
		switch {
		case src.ID == "":
			return nil, fmt.Errorf("%w: source #%d has an empty ID", ErrInvalidSource, i)
		case !slices.Contains(s.kinds, src.Kind):
			why = fmt.Sprintf("kind is %q, want one of %q", src.Kind, s.kinds)
		case !hasOwnSettings(src):
			why = fmt.Sprintf("want the %s settings and no other", src.Kind)
		}
		if _, dup := seen[src.ID]; why == "" && dup {
			why = "ID is listed twice"
		}
		if why != "" {
			return nil, fmt.Errorf("%w: source %q: %s", ErrInvalidSource, src.ID, why)
		}
		seen[src.ID] = struct{}{}
		out = append(out, cloneSource(src))
	}
	return out, nil
}

// hasOwnSettings reports that exactly the settings pointer of src's kind is set.
func hasOwnSettings(src model.Source) bool {
	git, aws, cluster := src.Git != nil, src.AWS != nil, src.Cluster != nil
	switch src.Kind {
	case model.SourceGit:
		return git && !aws && !cluster
	case model.SourceAWS:
		return aws && !git && !cluster
	case model.SourceCluster:
		return cluster && !git && !aws
	}
	return false
}

// cloneSource copies src and everything it points to, with empty lists as
// nil so that nil and empty compare equal in a definition check.
func cloneSource(src model.Source) model.Source {
	src.Git = clonePtr(src.Git)
	if src.Git != nil {
		src.Git.Helm = clonePtr(src.Git.Helm)
		if h := src.Git.Helm; h != nil {
			h.ValueFiles = cloneList(h.ValueFiles)
			h.Parameters = cloneList(h.Parameters)
		}
	}
	src.AWS = clonePtr(src.AWS)
	src.Cluster = clonePtr(src.Cluster)
	src.KeptTagKeys = cloneList(src.KeptTagKeys)
	return src
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	c := *p
	return &c
}

// sameDefinition reports that a and b, two copies by cloneSource, are read
// the same way. Tag keys change what an aws read keeps and nothing else.
func sameDefinition(a, b model.Source) bool {
	return a.Kind == b.Kind && reflect.DeepEqual(a.Git, b.Git) && reflect.DeepEqual(a.AWS, b.AWS) &&
		reflect.DeepEqual(a.Cluster, b.Cluster) &&
		(a.Kind != model.SourceAWS || slices.Equal(a.KeptTagKeys, b.KeptTagKeys))
}

func cloneList[T any](l []T) []T {
	if len(l) == 0 {
		return nil
	}
	return slices.Clone(l)
}

// replace swaps in the new list in one pass: an unchanged definition keeps
// its entry (and takes the new copy), a changed or new ID gets a fresh entry
// queued for reading, and an ID that is gone is retired. The caller holds s.mu.
func (s *Service) replace(list []model.Source) {
	entries := make(map[model.SourceID]*entry, len(list))
	order := make([]model.SourceID, 0, len(list))
	for _, src := range list {
		old := s.entries[src.ID]
		if old != nil && sameDefinition(old.src, src) {
			old.src = src
			entries[src.ID] = old
		} else {
			if old != nil {
				s.retire(old)
			}
			e := s.newEntry(src)
			entries[src.ID] = e
			s.enqueue(e)
		}
		order = append(order, src.ID)
	}
	for id, old := range s.entries {
		if _, kept := entries[id]; !kept {
			s.retire(old)
		}
	}
	s.entries = entries
	s.order = order
}

// end ends the watcher w with err. The caller holds s.mu, and w is s.watcher.
func (s *Service) end(w *watcher, err error) {
	w.err = err
	close(w.ended)
}

// detach makes w no longer the active watcher, if it still is: polls go on
// and the next Watch starts from the current statuses.
func (s *Service) detach(w *watcher) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watcher == w {
		s.watcher = nil
		s.clearDirty()
	}
}

// markDirty records that id's status changed and wakes the active watcher.
// The caller holds s.mu.
func (s *Service) markDirty(id model.SourceID) {
	if s.watcher == nil {
		return
	}
	if _, ok := s.dirtySet[id]; !ok {
		s.dirtySet[id] = struct{}{}
		s.dirty = append(s.dirty, id)
	}
	select {
	case s.watcher.changed <- struct{}{}:
	default:
	}
}

// clearDirty forgets pending changes. The caller holds s.mu.
func (s *Service) clearDirty() {
	s.dirty = s.dirty[:0]
	clear(s.dirtySet)
}

// allStatuses returns copies of every status in list order. The caller holds s.mu.
func (s *Service) allStatuses() []model.SourceStatus {
	out := make([]model.SourceStatus, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, cloneStatus(s.entries[id].status))
	}
	return out
}

// takeDirty returns copies of the statuses that changed since the last
// batch, and nothing when w is no longer the active watcher.
func (s *Service) takeDirty(w *watcher) []model.SourceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watcher != w {
		return nil
	}
	out := make([]model.SourceStatus, 0, len(s.dirty))
	for _, id := range s.dirty {
		if e := s.entries[id]; e != nil {
			out = append(out, cloneStatus(e.status))
		}
	}
	s.clearDirty()
	return out
}

// takeAll is a heartbeat batch: every status, and nothing when w is no
// longer the active watcher.
func (s *Service) takeAll(w *watcher) []model.SourceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watcher != w {
		return nil
	}
	s.clearDirty()
	return s.allStatuses()
}

// interrupted returns why w's stream must stop: its end, or ctx.
func interrupted(ctx context.Context, w *watcher) error {
	select {
	case <-w.ended:
		return w.err
	default:
	}
	return ctx.Err()
}

// stream emits batch, then every change, and a heartbeat of all sources
// once per Heartbeat, from the caller's goroutine, one emit at a time. The
// wait between emits ends the stream at once, and an emit in progress
// finishes first. Interruption is checked before each emit, so one emit may
// still start after the stream was ended: a stream that a newer Watch
// replaced can overlap that Watch's first emits.
func (s *Service) stream(ctx context.Context, w *watcher, emit func(model.SourceStatus), batch []model.SourceStatus, start time.Time) error {
	next := start.Add(s.heartbeat)
	beat, stopBeat := s.clock.Timer(next)
	defer func() { stopBeat() }()
	for {
		for _, st := range batch {
			if err := interrupted(ctx, w); err != nil {
				s.detach(w)
				return err
			}
			emit(st)
		}
		select {
		case <-ctx.Done():
			s.detach(w)
			return ctx.Err()
		case <-w.ended:
			return w.err
		case <-w.changed:
			batch = s.takeDirty(w)
		case <-beat:
			batch = s.takeAll(w)
			stopBeat()
			// One round however many beats were missed; rounds stay whole
			// Heartbeats from the Watch's start.
			next = next.Add(s.heartbeat)
			if late := s.clock.Now().Sub(next); late >= 0 {
				next = next.Add(late - late%s.heartbeat + s.heartbeat)
			}
			beat, stopBeat = s.clock.Timer(next)
		}
	}
}
