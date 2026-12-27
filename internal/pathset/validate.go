package pathset

import (
	"fmt"
	"math"

	"github.com/Soo-de/suiro/internal/model"
)

// Validate reports the first broken invariant of a with its paths and changes,
// or nil: those of a.Validate first, then a dictionary or packet that cannot be
// read, sources that are not strictly ascending, and what model.RowCheck reports
// of each source in turn. The zero PathSet is an error, since it means that the
// rows were not read. It unpacks every row, one source at a time. A result to
// compare with must also pass ValidateBefore.
func Validate(a model.Analysis) error {
	_, err := validate(a, nil)
	return err
}

// ValidateEach is Validate, also handing the paths of each source to each once
// they passed. each must not keep the slice; it may have seen some sources
// before an error.
func ValidateEach(a model.Analysis, each func([]model.Path)) error {
	_, err := validate(a, func(paths []model.Path) error {
		each(paths)
		return nil
	})
	return err
}

// ValidateBefore is Validate for a previous result to compare with: it also
// errors unless the paths of every pair partition the ports of both protocols
// and agree on SameNode, which a stored result need not. It returns the opened
// dictionary of a's paths, nil on error.
func ValidateBefore(a model.Analysis) (*Dictionary, error) {
	return validate(a, checkPairs)
}

// validate is Validate, also putting the paths of each source, once they passed
// model.RowCheck, through more unless it is nil.
func validate(a model.Analysis, more func([]model.Path) error) (*Dictionary, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	d, err := Open(a.Paths.Format, a.Paths.Dictionary)
	if err != nil {
		return nil, err
	}
	for i := 1; i < len(a.Paths.Packets); i++ {
		if err := ascending(a.Paths.Packets[i-1].Source, a.Paths.Packets[i].Source); err != nil {
			return nil, err
		}
	}
	// The packets are ascending, and Walk requires the dictionary to list exactly
	// their sources, but perhaps in another order.
	for i := 1; i < len(d.sources); i++ {
		if err := ascending(d.sources[i-1].source, d.sources[i].source); err != nil {
			return nil, err
		}
	}
	check := model.NewRowCheck(a.Endpoints)
	err = d.Walk(a.Paths.Packets, func(_ model.EndpointKey, paths []model.Path, changes []model.Change) error {
		if err := check.Source(paths, changes); err != nil || more == nil {
			return err
		}
		return more(paths)
	})
	if err != nil {
		return nil, err
	}
	return d, nil
}

// checkPairs errors unless the paths of every pair of one source cover tcp and
// udp, each 0-65535 in contiguous ranges, and no other protocol, and agree on
// SameNode. The comparison of core relies on both: its port cut on the first,
// and its class pair indexes, built once per pair, on the second.
func checkPairs(paths []model.Path) error {
	protocols := [...]model.Protocol{model.ProtocolTCP, model.ProtocolUDP}
	for i := 0; i < len(paths); {
		k := paths[i].Key
		next := uint32(0) // first port the current protocol still needs
		at := 0           // index into protocols
		j := i
		for ; j < len(paths) && paths[j].Key.Source == k.Source && paths[j].Key.Destination == k.Destination; j++ {
			if paths[j].SameNode != paths[i].SameNode {
				return fmt.Errorf("paths of %s → %s disagree on SameNode", k.Source, k.Destination)
			}
			r := paths[j].Key.Ports
			if at >= len(protocols) || r.Protocol != protocols[at] || uint32(r.From) != next || r.To < r.From {
				return fmt.Errorf("paths of %s → %s do not partition the ports", k.Source, k.Destination)
			}
			if r.To == math.MaxUint16 {
				at, next = at+1, 0
			} else {
				next = uint32(r.To) + 1
			}
		}
		if at != len(protocols) {
			return fmt.Errorf("paths of %s → %s do not partition the ports", k.Source, k.Destination)
		}
		i = j
	}
	return nil
}

func ascending(previous, source model.EndpointKey) error {
	if source <= previous {
		return fmt.Errorf("pathset: source %q after %q: out of order or repeated", source, previous)
	}
	return nil
}
