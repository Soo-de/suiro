package inputs

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// watchState is one collector's watch list and the Watch running on it.
type watchState struct {
	list []model.Source // sorted by ID
	// gen counts the lists; a status of a Watch on an earlier one is dropped.
	gen    uint64
	cancel context.CancelFunc // of the running Watch; nil when none runs
	wake   chan struct{}      // buffered; ends the wait between two Watches

	// For telling whether the collector is silent, see silence.go.
	heardAt  time.Time // of the latest news; zero before the first
	since    time.Time // when the wait for news began; zero before Run
	fetching bool      // a fetch runs inside emit
	silenced bool      // a Watch was closed for silence, nothing heard since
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
// the next one at once after the list is replaced or the Watch is closed for
// silence, and a heartbeat after one that ended on its own.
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
		wctx, cancel := context.WithCancelCause(ctx)
		w.cancel = func() { cancel(nil) }
		r.mu.Unlock()

		var guard sync.WaitGroup
		// A collector with no sources has nothing to say.
		if len(list) > 0 {
			opened := r.now()
			guard.Go(func() { r.guard(wctx, cancel, col, opened) })
		}
		err := r.collectors[col].Watch(wctx, list, func(st model.SourceStatus) {
			r.hear(col)
			r.handle(wctx, col, gen, st)
		})

		r.mu.Lock()
		w.cancel = nil
		replaced := w.gen != gen
		r.mu.Unlock()
		// The first cancel sets the cause, so the guard's stays if it made one.
		cancel(nil)
		guard.Wait()

		if ctx.Err() != nil {
			return
		}
		if replaced {
			continue
		}
		if errors.Is(context.Cause(wctx), errSilent) {
			r.warnSilent(col)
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

// handle takes one status of the Watch that collector col runs on list gen,
// and fetches the read it announces if that one is new. ctx is the Watch's.
func (r *Reads) handle(ctx context.Context, col int, gen uint64, st model.SourceStatus) {
	news := r.record(col, gen, st)
	if news.changed {
		r.notify(news.environment)
	}
	if news.fetch != nil {
		r.pause(col)
		r.fetch(ctx, col, gen, st.Source, *news.fetch)
		r.resume(col)
	}
}

// statusNews is what one status calls for; zero for a status that is dropped.
type statusNews struct {
	environment string
	changed     bool               // the source's State, Reason or Message differ
	fetch       *model.ReadVersion // the announced read to fetch, if any
}

// record stores st and says what it calls for.
func (r *Reads) record(col int, gen uint64, st model.SourceStatus) statusNews {
	target, announced := targetRead(st)
	st.Reads, st.LastCompleteRead = nil, time.Time{}

	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.current(col, gen, st.Source)
	if e == nil {
		return statusNews{}
	}
	old := e.status
	news := statusNews{
		environment: e.src.Environment,
		changed:     old == nil || old.State != st.State || old.Reason != st.Reason || old.Message != st.Message,
	}
	e.status = &st
	if announced && e.wants(target) {
		news.fetch = &target
	}
	return news
}

// wants reports whether the announced read v is worth fetching: not the held
// one (unless reads of the source age and v completed later), and not the
// announcement that last led to a rejected snapshot.
func (e *sourceEntry) wants(v model.ReadVersion) bool {
	if e.held != nil && e.held.digest == v.Digest {
		if _, ok := ages(e.src.Kind); !ok || !v.CompletedAt.After(e.held.readAt) {
			return false
		}
	}
	return e.rejected == nil || e.rejected.announced.Digest != v.Digest ||
		!e.rejected.announced.CompletedAt.Equal(v.CompletedAt)
}

// fetch gets the latest snapshot of source id, which announced led to, then
// saves and holds it, or records why it is rejected. A failure changes
// nothing, so the next status tries again.
func (r *Reads) fetch(ctx context.Context, col int, gen uint64, id model.SourceID, announced model.ReadVersion) {
	log := r.log.With("collector", collectorName(col), "source", id)
	key := model.ReadKey{Source: id}
	snap, err := r.collectors[col].GetSnapshot(ctx, key)
	if err != nil {
		switch {
		case ctx.Err() != nil:
		case errors.Is(err, rpc.ErrNoCompleteRead), errors.Is(err, rpc.ErrUnknownSource):
			log.Debug("no snapshot to fetch", "err", err)
		default:
			log.Warn("snapshot fetch failed", "err", err)
		}
		return
	}
	r.hear(col)

	problem, err := checkSnapshot(key, snap)
	if err != nil {
		log.Warn("snapshot fetch failed", "err", err)
		return
	}
	if problem != nil {
		if r.update(col, gen, id, func(e *sourceEntry) bool {
			e.rejected = &rejection{announced: announced, problem: *problem}
			return true
		}) {
			log.Warn("read rejected", "digest", snap.Digest, "err", problem.Message)
		}
		return
	}

	if err := r.store.SaveRead(ctx, snap); err != nil {
		if ctx.Err() == nil {
			log.Error("saving a read failed", "digest", snap.Digest, "err", err)
		}
		return
	}
	held := newHeldRead(id, snap)
	var confirmed bool
	applied := r.update(col, gen, id, func(e *sourceEntry) bool {
		held.stale = r.outdated(e.src.Kind, held.readAt, r.now())
		confirmed = e.confirmedBy(held)
		e.held, e.rejected = held, nil
		return !confirmed
	})
	switch {
	case !applied:
	case confirmed:
		log.Debug("read confirmed", "digest", snap.Digest)
	default:
		log.Info("read accepted", "digest", snap.Digest, "revision", snap.Revision)
	}
}

// confirmedBy reports whether holding next instead changes only the time of
// the held read.
func (e *sourceEntry) confirmedBy(next *heldRead) bool {
	return e.rejected == nil && e.held != nil && e.held.digest == next.digest &&
		e.held.revision == next.revision && e.held.stale == next.stale
}

// update applies change to the entry of source id under mu, unless the Watch's
// list was replaced, and reports whether it did. When change says that the View
// differs in more than a read time, the environment is reported as changed.
func (r *Reads) update(col int, gen uint64, id model.SourceID, change func(*sourceEntry) bool) bool {
	r.mu.Lock()
	e := r.current(col, gen, id)
	if e == nil {
		r.mu.Unlock()
		return false
	}
	differs := change(e)
	environment := e.src.Environment
	r.mu.Unlock()
	if differs {
		r.notify(environment)
	}
	return true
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
