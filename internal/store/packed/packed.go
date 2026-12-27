package packed

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
)

const (
	defaultPageLimit = 200
	// Sources are fetched in batches of 1, 4, 16, then maxBatch.
	maxBatch = 64
)

// CheckKeys refuses an endpoint key that is not valid UTF-8. A store calls it
// before a save: it keeps endpoints as JSON, which would change the key while the
// packets keep it, and filters would miss it.
func CheckKeys(endpoints []model.Endpoint) error {
	for _, e := range endpoints {
		if !utf8.ValidString(string(e.Key)) {
			return fmt.Errorf("packed: endpoint key %q is not valid UTF-8", e.Key)
		}
	}
	return nil
}

// Validate errors when a fails pathset.Validate, which unpacks every row, and
// otherwise returns a's counts, taken in the same pass. A failed analysis
// counts nothing.
func Validate(a model.Analysis) (store.AnalysisCounts, error) {
	var c store.AnalysisCounts
	err := pathset.ValidateEach(a, func(paths []model.Path) {
		for _, p := range paths {
			switch p.Verdict {
			case model.Allow:
				c.Allow++
			case model.Deny:
				c.Deny++
			case model.PlacementDependent:
				c.Placement++
			default:
				c.Unknown++
			}
		}
	})
	if err != nil || a.Status == model.AnalysisFailed {
		return store.AnalysisCounts{}, err
	}
	for _, f := range a.Findings {
		if f.New {
			c.NewFindings++
		}
	}
	return c, nil
}

// Analysis is one analysis opened for reading its paths. It is immutable and
// safe for concurrent use.
type Analysis struct {
	dictionary *pathset.Dictionary
	// sources are those that have a packet, ascending.
	sources []model.EndpointKey
	ends    map[model.EndpointKey]end
}

// end is what a PathFilter asks about one end of a path.
type end struct {
	// namespace is set for a workload only.
	namespace  string
	nodeGroups []string
}

// Open opens the dictionary of s, whose Packets it does not read, for an
// analysis with these endpoints. It errors as pathset.Open does.
func Open(endpoints []model.Endpoint, s model.PathSet) (*Analysis, error) {
	d, err := pathset.Open(s.Format, s.Dictionary)
	if err != nil {
		return nil, err
	}
	sources := d.Sources()
	slices.Sort(sources)
	ends := make(map[model.EndpointKey]end, len(endpoints))
	for _, e := range endpoints {
		var x end
		if e.Kind == model.EndpointKindWorkload {
			x.namespace = e.Namespace
		}
		for _, c := range e.Classes {
			if c.NodeGroup != "" {
				x.nodeGroups = append(x.nodeGroups, c.NodeGroup)
			}
		}
		ends[e.Key] = x
	}
	return &Analysis{dictionary: d, sources: sources, ends: ends}, nil
}

// CheckSources errors, wrapping pathset.ErrDamaged, unless stored, the sources
// a store holds packets of in any order, are exactly those the dictionary lists.
// A store calls it so that the dictionary of another analysis cannot hide rows.
func (a *Analysis) CheckSources(stored []model.EndpointKey) error {
	if !slices.Equal(slices.Sorted(slices.Values(stored)), a.sources) {
		return fmt.Errorf("packed: %w: the dictionary lists %d sources, not those of the %d stored packets",
			pathset.ErrDamaged, len(a.sources), len(stored))
	}
	return nil
}

// Page returns one page of the paths that f keeps, in canonical order, after
// p.After. A zero p.Limit means 200, and a negative one is an error. The rows,
// their Reasons included, are the caller's.
//
// packets is asked for the packets of some sources, in ascending order, and
// must return exactly those, in any order; its error is returned wrapped.
// Anything else it returns, and a packet that is damaged or of another
// analysis, is an error wrapping pathset.ErrDamaged, with no rows.
//
// Only the packets of sources that can match are read: those at or after
// p.After's, narrowed by f.Source and f.SourceNamespaces, in batches of 1, 4,
// 16, then 64 until limit+1 rows are kept. So a page costs the packets of the
// sources up to the first kept row past it, at most one batch more fetched,
// and decoding every path of each packet it looks at (its changes are only
// checked); a filter that few paths pass reads all candidate packets.
func (a *Analysis) Page(f store.PathFilter, p store.Page,
	packets func([]model.EndpointKey) ([]model.PathPacket, error),
) (store.PathPage, error) {
	if p.Limit < 0 {
		return store.PathPage{}, errors.New("packed: negative page limit")
	}
	limit := cmp.Or(p.Limit, defaultPageLimit)

	page := store.PathPage{Paths: []model.Path{}}
	candidates := a.candidates(f, p.After)
	for size := 1; len(candidates) > 0; size = min(size*4, maxBatch) {
		batch := candidates[:min(size, len(candidates))]
		candidates = candidates[len(batch):]
		got, err := fetch(batch, packets)
		if err != nil {
			return store.PathPage{}, err
		}
		for _, packet := range got {
			paths, err := a.dictionary.ReadPaths(packet)
			if err != nil {
				return store.PathPage{}, fmt.Errorf("packed: %w", err)
			}
			if a.collect(&page, after(paths, p.After), f, limit) {
				return page, nil
			}
		}
	}
	return page, nil
}

// candidates are the sources whose packets can hold a row of the page.
func (a *Analysis) candidates(f store.PathFilter, cursor model.PathKey) []model.EndpointKey {
	from, _ := slices.BinarySearch(a.sources, cursor.Source)
	sources := a.sources[from:]
	if f.Source != "" {
		at, found := slices.BinarySearch(sources, f.Source)
		if !found {
			return nil
		}
		sources = sources[at : at+1]
	}
	if len(f.SourceNamespaces) == 0 {
		return sources
	}
	var out []model.EndpointKey
	for _, s := range sources {
		if inList(f.SourceNamespaces, a.ends[s].namespace) {
			out = append(out, s)
		}
	}
	return out
}

// fetch returns the packets of exactly the sources of batch, in its order.
func fetch(batch []model.EndpointKey,
	packets func([]model.EndpointKey) ([]model.PathPacket, error),
) ([]model.PathPacket, error) {
	got, err := packets(slices.Clone(batch))
	if err != nil {
		return nil, fmt.Errorf("packed: %w", err)
	}
	if len(got) != len(batch) {
		return nil, fmt.Errorf("packed: %w: %d packets, want %d", pathset.ErrDamaged, len(got), len(batch))
	}
	out := make([]model.PathPacket, len(batch))
	seen := make([]bool, len(batch))
	for _, packet := range got {
		at, found := slices.BinarySearch(batch, packet.Source)
		if !found || seen[at] {
			return nil, fmt.Errorf("packed: %w: unexpected or repeated packet of %q", pathset.ErrDamaged, packet.Source)
		}
		out[at], seen[at] = packet, true
	}
	return out, nil
}

// after drops the rows at or before the cursor from one source's paths.
func after(paths []model.Path, cursor model.PathKey) []model.Path {
	next, found := slices.BinarySearchFunc(paths, cursor, func(p model.Path, k model.PathKey) int {
		// PathKey order, as package model states it.
		return cmp.Or(
			cmp.Compare(p.Key.Source, k.Source),
			cmp.Compare(p.Key.Destination, k.Destination),
			cmp.Compare(p.Key.Ports.Protocol, k.Ports.Protocol),
			cmp.Compare(p.Key.Ports.From, k.Ports.From),
		)
	})
	if found {
		next++
	}
	return paths[next:]
}

// collect adds the rows f keeps to page. It reports true once a kept row is
// found past limit, which page.More then says.
func (a *Analysis) collect(page *store.PathPage, paths []model.Path, f store.PathFilter, limit int) bool {
	for _, path := range paths {
		if !a.keeps(f, path) {
			continue
		}
		if len(page.Paths) == limit {
			page.More = true
			return true
		}
		// The dictionary shares the reasons between rows.
		path.Reasons = slices.Clone(path.Reasons)
		page.Paths = append(page.Paths, path)
	}
	return false
}
