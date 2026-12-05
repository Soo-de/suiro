package inputs

import (
	"context"
	"crypto/sha256"
	"reflect"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// reloadLoop reads the registrations file once per reload interval until ctx
// is done.
func (r *Reads) reloadLoop(ctx context.Context) {
	var logged string // the read error last logged; "" after a good read
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.clock.After(r.interval):
		}
		// Both channels may have been ready.
		if ctx.Err() != nil {
			return
		}
		data, err := readRegistrations(r.file)
		if err != nil {
			if err.Error() != logged {
				logged = err.Error()
				r.log.Warn("registrations file unreadable", "file", r.file, "err", err)
			}
			continue
		}
		logged = ""
		r.reload(data)
	}
}

// reload brings data into force when it differs from the file in force, is
// not the content last refused, and loads.
func (r *Reads) reload(data []byte) {
	sum := sha256.Sum256(data)
	if r.settled(sum) {
		return
	}
	loaded, err := r.load(data)
	if err != nil {
		r.mu.Lock()
		r.refused = &sum
		r.mu.Unlock()
		r.log.Error("registrations file refused", "file", r.file, "err", err)
		return
	}
	environments := r.apply(loaded, sum)
	r.log.Info("registrations reloaded", "file", r.file)
	for _, environment := range environments {
		r.notify(environment)
	}
}

// settled reports whether content of this hash needs no further look.
func (r *Reads) settled(sum [sha256.Size]byte) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return sum == r.hash || (r.refused != nil && sum == *r.refused)
}

// apply puts f in force and replaces the list of each collector it changes.
// It returns the environments of the old and the new file, sorted.
func (r *Reads) apply(f loadedFile, sum [sha256.Size]byte) []string {
	lists := watchLists(f.sources)

	r.mu.Lock()
	defer r.mu.Unlock()
	environments := sortedSet(slices.Concat(r.regs.names, f.regs.names))
	entries := make(map[model.SourceID]*sourceEntry, len(f.sources))
	for _, src := range f.sources {
		// A read or status of another definition says nothing of this one.
		e := r.entries[src.ID]
		if e == nil || !sameDefinition(e.src, src) {
			e = &sourceEntry{}
		}
		e.src = src
		entries[src.ID] = e
	}
	r.regs, r.hash, r.refused, r.entries = f.regs, sum, nil, entries
	for col := range r.watches {
		r.watches[col].replace(lists[col])
	}
	return environments
}

// sameDefinition reports whether a and b have a collector read the same.
func sameDefinition(a, b model.Source) bool {
	return a.Kind == b.Kind && reflect.DeepEqual(a.Git, b.Git) && reflect.DeepEqual(a.AWS, b.AWS) &&
		reflect.DeepEqual(a.Cluster, b.Cluster) && reflect.DeepEqual(a.KeptTagKeys, b.KeptTagKeys)
}

// replace takes list if it differs: it ends the running Watch, or the wait
// for the next one. The caller holds mu.
func (w *watchState) replace(list []model.Source) {
	if reflect.DeepEqual(w.list, list) {
		return
	}
	w.list = list
	w.gen++
	if w.cancel != nil {
		w.cancel()
		return
	}
	select {
	case w.wake <- struct{}{}:
	default:
	}
}
