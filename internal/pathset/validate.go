package pathset

import (
	"fmt"

	"github.com/Soo-de/suiro/internal/model"
)

// Validate reports the first broken invariant of a with its paths and changes,
// or nil: those of a.Validate first, then a dictionary or packet that cannot be
// read, sources that are not strictly ascending, and what model.RowCheck reports
// of each source in turn. The zero PathSet is an error, since it means that the
// rows were not read. It unpacks every row, one source at a time.
func Validate(a model.Analysis) error {
	if err := a.Validate(); err != nil {
		return err
	}
	d, err := Open(a.Paths.Format, a.Paths.Dictionary)
	if err != nil {
		return err
	}
	for i := 1; i < len(a.Paths.Packets); i++ {
		if err := ascending(a.Paths.Packets[i-1].Source, a.Paths.Packets[i].Source); err != nil {
			return err
		}
	}
	// The packets are ascending, and Walk requires the dictionary to list exactly
	// their sources, but perhaps in another order.
	for i := 1; i < len(d.sources); i++ {
		if err := ascending(d.sources[i-1].source, d.sources[i].source); err != nil {
			return err
		}
	}
	check := model.NewRowCheck(a.Endpoints)
	return d.Walk(a.Paths.Packets, func(_ model.EndpointKey, paths []model.Path, changes []model.Change) error {
		return check.Source(paths, changes)
	})
}

func ascending(previous, source model.EndpointKey) error {
	if source <= previous {
		return fmt.Errorf("pathset: source %q after %q: out of order or repeated", source, previous)
	}
	return nil
}
