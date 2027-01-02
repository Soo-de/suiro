package inputs

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// reloadLoop scans the registrations folder once per reload interval until
// ctx is done.
func (r *Reads) reloadLoop(ctx context.Context) {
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
			if r.setFolderError(err.Error()) {
				r.log.Warn("registrations folder unreadable", "dir", r.dir, "err", err)
			}
			continue
		}
		r.reload(scanned)
		// Cleared once the files are published, so the list never looks current
		// too early.
		r.setFolderError("")
	}
}

// setFolderError records why the last scan failed and reports whether the
// text is new.
func (r *Reads) setFolderError(text string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	differs := r.folderErr != text
	r.folderErr = text
	return differs
}

// reload takes a scan. It updates the file list on any change and brings
// the records into force when they differ from those in force, or when
// another file now supplies one of them.
func (r *Reads) reload(scanned []scannedFile) {
	change, events := r.folder.update(scanned)
	r.logEvents(events)
	if !change.files {
		return
	}
	var regs *Registrations
	if change.edited || change.moved {
		// derive fails only on a repoURL that parseRegistration refuses, so
		// this does not fire.
		var err error
		if regs, err = r.folder.records(); err != nil {
			r.log.Error("registrations not reloaded", "dir", r.dir, "err", err)
			return
		}
	}
	files := r.folder.list()
	r.mu.Lock()
	r.files = files
	r.mu.Unlock()
	// Only reloadLoop writes r.regs, so it is read here without mu.
	if regs == nil || !change.moved && reflect.DeepEqual(r.regs, regs) {
		return
	}
	environments := r.apply(regs, r.sourcesOf(regs))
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
	now := r.now()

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
		r.watches[col].replace(lists[col], now)
	}
	return environments
}

// sameDefinition reports whether a and b have a collector read the same.
func sameDefinition(a, b model.Source) bool {
	return a.Kind == b.Kind && reflect.DeepEqual(a.Git, b.Git) && reflect.DeepEqual(a.AWS, b.AWS) &&
		reflect.DeepEqual(a.Cluster, b.Cluster) && reflect.DeepEqual(a.KeptTagKeys, b.KeptTagKeys)
}

// replace takes list if it differs: it ends the running Watch, or the wait
// for the next one. A first source starts the wait for news at now. The caller
// holds mu.
func (w *watchState) replace(list []model.Source, now time.Time) {
	if reflect.DeepEqual(w.list, list) {
		return
	}
	if len(w.list) == 0 {
		w.since = now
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
