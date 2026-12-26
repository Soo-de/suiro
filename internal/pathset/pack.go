package pathset

import (
	"fmt"

	"github.com/Soo-de/suiro/internal/model"
)

// Pack packs paths and changes as those of a, of which only Fingerprint and
// Base are read (see NewWriter). The set holds one packet per source that has a
// path or a change, in ascending source order. Both lists must be in strict
// PathKey order; what Writer.Add refuses is refused here too.
func Pack(a model.Analysis, paths []model.Path, changes []model.Change) (model.PathSet, error) {
	w := NewWriter(a)
	var previous model.EndpointKey
	for first := true; len(paths) > 0 || len(changes) > 0; first = false {
		// The next source is the lower of the two lists' heads.
		var source model.EndpointKey
		switch {
		case len(changes) == 0:
			source = paths[0].Key.Source
		case len(paths) == 0:
			source = changes[0].Key.Source
		default:
			source = min(paths[0].Key.Source, changes[0].Key.Source)
		}
		// Writer.Add sees only one source's rows, so their order across
		// sources is checked here.
		if !first && source <= previous {
			return model.PathSet{}, fmt.Errorf("pathset: source %q after %q is not in PathKey order", source, previous)
		}
		previous = source

		n := 0
		for n < len(paths) && paths[n].Key.Source == source {
			n++
		}
		m := 0
		for m < len(changes) && changes[m].Key.Source == source {
			m++
		}
		if err := w.Add(source, paths[:n], changes[:m]); err != nil {
			return model.PathSet{}, err
		}
		paths, changes = paths[n:], changes[m:]
	}
	return w.Finish()
}

// Unpack returns every path and change of s, source by source in the order of
// its dictionary, so that a set of Pack gives back its two lists. A list is nil
// when empty. Rows share reasons and class pair lists, so callers must not
// modify them. It errors, returning no rows, as Open and Walk do.
func Unpack(s model.PathSet) (paths []model.Path, changes []model.Change, err error) {
	d, err := Open(s.Format, s.Dictionary)
	if err != nil {
		return nil, nil, err
	}
	order, err := d.arrange(s.Packets)
	if err != nil {
		return nil, nil, err
	}
	if n := d.Totals().Paths; n > 0 {
		paths = make([]model.Path, 0, min(n, 1<<20))
	}
	var r reader
	for _, p := range order {
		if err := r.read(d, *p); err != nil {
			return nil, nil, err
		}
		paths = append(paths, r.paths...)
		changes = append(changes, r.changes...)
		// The changes kept point into these pairs.
		r.pairs = nil
	}
	return nilIfEmpty(paths), nilIfEmpty(changes), nil
}
