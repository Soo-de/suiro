package inputs

import (
	"context"
	"maps"
	"reflect"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// reloadLoop scans the registrations folder once per reload interval until
// ctx is done.
func (r *Reads) reloadLoop(ctx context.Context) {
	var logged string // the scan error last logged; "" after a good scan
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
		scanned, err := scanRegistrations(r.fsys)
		if err != nil {
			if err.Error() != logged {
				logged = err.Error()
				r.log.Warn("registrations folder unreadable", "dir", r.dir, "err", err)
			}
			continue
		}
		logged = ""
		r.reload(scanned)
	}
}

// reload takes a scan and brings its records into force when they differ
// from those in force, or when another file now supplies one of them.
func (r *Reads) reload(scanned []scannedFile) {
	before := maps.Clone(r.folder.inForce)
	regs, events, err := r.folder.update(scanned)
	if err != nil {
		r.log.Error("registrations not reloaded", "dir", r.dir, "err", err)
		return
	}
	r.logEvents(events)
	sources, err := r.sourcesOf(regs)
	if err != nil {
		r.log.Error("registrations not reloaded", "dir", r.dir, "err", err)
		return
	}
	files := r.folder.list()
	r.mu.Lock()
	r.files = files
	same := reflect.DeepEqual(r.regs, regs) && maps.Equal(before, r.folder.inForce)
	r.mu.Unlock()
	if same {
		return
	}
	environments := r.apply(regs, sources)
	r.log.Info("registrations reloaded", "dir", r.dir)
	for _, environment := range environments {
		r.notify(environment)
	}
}

// apply puts regs and its sources, sorted by ID, in force and replaces the
// list of each collector it changes. It returns the environments in force
// before and after, sorted.
func (r *Reads) apply(regs *Registrations, sources []model.Source) []string {
	lists := watchLists(sources)

	r.mu.Lock()
	defer r.mu.Unlock()
	environments := sortedSet(slices.Concat(r.regs.names, regs.names))
	entries := make(map[model.SourceID]*sourceEntry, len(sources))
	for _, src := range sources {
		// A read or status of another definition says nothing of this one.
		e := r.entries[src.ID]
		if e == nil || !sameDefinition(e.src, src) {
			e = &sourceEntry{}
		}
		e.src = src
		entries[src.ID] = e
	}
	r.regs, r.entries = regs, entries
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
