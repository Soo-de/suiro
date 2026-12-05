package inputs

import (
	"context"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// watchState is one collector's watch list and the Watch running on it.
type watchState struct {
	list []model.Source // sorted by ID
	// gen counts the lists; a status of a Watch on an earlier one is dropped.
	gen    uint64
	cancel context.CancelFunc // of the running Watch; nil when none runs
	wake   chan struct{}      // buffered; ends the wait between two Watches
}

// watchLists splits sources, sorted by ID, into each collector's list.
func watchLists(sources []model.Source) [collectorCount][]model.Source {
	var lists [collectorCount][]model.Source
	for _, src := range sources {
		col := collectorOf(src.Kind)
		lists[col] = append(lists[col], src)
	}
	return lists
}

// watch keeps one Watch running on collector col until ctx is done: it starts
// the next one at once after the list is replaced, and a heartbeat after one
// that ended on its own.
func (r *Reads) watch(ctx context.Context, col int) {
	w := &r.watches[col]
	for ctx.Err() == nil {
		r.mu.Lock()
		// A pending wake is for the list taken here. Draining under mu keeps
		// one sent for a later list.
		select {
		case <-w.wake:
		default:
		}
		list := make([]model.Source, len(w.list))
		for i, src := range w.list {
			list[i] = ownSource(src)
		}
		gen := w.gen
		wctx, cancel := context.WithCancel(ctx)
		w.cancel = cancel
		r.mu.Unlock()

		err := r.collectors[col].Watch(wctx, list, func(st model.SourceStatus) {
			r.handle(wctx, col, gen, st)
		})

		r.mu.Lock()
		w.cancel = nil
		replaced := w.gen != gen
		r.mu.Unlock()
		cancel()

		if ctx.Err() != nil {
			return
		}
		if replaced {
			continue
		}
		r.log.Warn("collector watch ended", "collector", collectorName(col), "err", err)
		select {
		case <-ctx.Done():
		case <-w.wake:
		case <-r.clock.After(r.heartbeat):
		}
	}
}

// handle takes one status of the Watch that collector col runs on list gen.
func (r *Reads) handle(_ context.Context, col int, gen uint64, st model.SourceStatus) {
	environment, changed := r.record(col, gen, st)
	if changed {
		r.notify(environment)
	}
}

// record stores st. changed says that the State, Reason or Message of its
// source differ from before; it is false for a status that is dropped.
func (r *Reads) record(col int, gen uint64, st model.SourceStatus) (environment string, changed bool) {
	st.Reads, st.LastCompleteRead = nil, time.Time{}

	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.current(col, gen, st.Source)
	if e == nil {
		return "", false
	}
	old := e.status
	changed = old == nil || old.State != st.State || old.Reason != st.Reason || old.Message != st.Message
	e.status = &st
	return e.src.Environment, changed
}

// current returns the entry of source id for the Watch that collector col
// runs on list gen; nil when that list was replaced or does not hold id. The
// caller holds mu.
func (r *Reads) current(col int, gen uint64, id model.SourceID) *sourceEntry {
	if r.watches[col].gen != gen {
		return nil
	}
	e := r.entries[id]
	if e == nil || collectorOf(e.src.Kind) != col {
		return nil
	}
	return e
}

func (r *Reads) notify(environment string) {
	if r.changed != nil {
		r.changed(environment)
	}
}

func collectorName(col int) string {
	if col == gitCollector {
		return "git"
	}
	return "cloud"
}
