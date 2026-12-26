package memory

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

const defaultPageLimit = 200

// Store keeps analyses and reads in memory. Create it with New.
type Store struct {
	clock func() time.Time

	mu sync.RWMutex
	// records holds the analysis with ID i+1 at index i.
	records []*record
	// baselines, attempts and pullRequests name the ID each Latest method
	// returns; attempts covers baselines of every status.
	baselines    map[string]model.AnalysisID
	attempts     map[string]model.AnalysisID
	pullRequests map[pullRequestKey]model.AnalysisID
	// reads holds each key's reads in the order saved, never an empty list;
	// bodies holds what they share by digest.
	reads  map[model.ReadKey][]*readEntry
	bodies map[model.Digest]readBody
}

var _ store.AnalysisStore = (*Store)(nil)
var _ store.ReadStore = (*Store)(nil)

// record is one saved analysis; it never changes once it is in the store.
type record struct {
	// data is the analysis as JSON, without ID, CreatedAt and Paths, so that
	// every read decodes its own copy.
	data      []byte
	createdAt time.Time
	// paths and ends serve Paths.
	paths []model.Path
	ends  map[model.EndpointKey]end
}

// end is what a PathFilter asks about one end of a path.
type end struct {
	// namespace is set for a workload only.
	namespace  string
	nodeGroups []string
}

type pullRequestKey struct {
	environment, repoURL string
	number               int
}

// New returns an empty store whose CreatedAt times come from clock.
func New(clock func() time.Time) *Store {
	return &Store{
		clock:        clock,
		baselines:    map[string]model.AnalysisID{},
		attempts:     map[string]model.AnalysisID{},
		pullRequests: map[pullRequestKey]model.AnalysisID{},
		reads:        map[model.ReadKey][]*readEntry{},
		bodies:       map[model.Digest]readBody{},
	}
}

// SaveAnalysis stores a copy of a and returns its new ID, larger than every
// earlier one. The ID and CreatedAt of a are ignored. It stores nothing and
// errors when a fails a.Validate.
func (s *Store) SaveAnalysis(ctx context.Context, a model.Analysis) (model.AnalysisID, error) {
	if err := done(ctx); err != nil {
		return 0, err
	}
	if err := a.Validate(); err != nil {
		return 0, fmt.Errorf("memory: save analysis: %w", err)
	}
	r, saved, err := newRecord(a)
	if err != nil {
		return 0, fmt.Errorf("memory: save analysis: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// Taken under the lock, so CreatedAt follows ID order.
	r.createdAt = s.clock().UTC().Truncate(time.Microsecond)
	s.records = append(s.records, r)
	id := model.AnalysisID(len(s.records))
	s.index(id, saved)
	return id, nil
}

// newRecord copies a into a record and returns the decoded copy, without the
// paths, as well.
func newRecord(a model.Analysis) (*record, model.Analysis, error) {
	pathData, err := json.Marshal(a.Paths)
	if err != nil {
		return nil, model.Analysis{}, err
	}
	var paths []model.Path
	if err := json.Unmarshal(pathData, &paths); err != nil {
		return nil, model.Analysis{}, err
	}
	a.ID, a.CreatedAt, a.Paths = 0, time.Time{}, nil
	data, err := json.Marshal(a)
	if err != nil {
		return nil, model.Analysis{}, err
	}
	var saved model.Analysis
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, model.Analysis{}, err
	}
	return &record{data: data, paths: paths, ends: endsOf(saved.Endpoints)}, saved, nil
}

func endsOf(endpoints []model.Endpoint) map[model.EndpointKey]end {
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
	return ends
}

// index makes id the latest of whatever a counts for; s.mu is held.
func (s *Store) index(id model.AnalysisID, a model.Analysis) {
	switch a.Kind {
	case model.AnalysisBaseline:
		s.attempts[a.Environment] = id
		if a.Status == model.AnalysisDone || a.Status == model.AnalysisPartial {
			s.baselines[a.Environment] = id
		}
	case model.AnalysisPullRequest:
		if a.PullRequest == nil {
			return
		}
		s.pullRequests[pullRequestKey{a.Environment, a.PullRequest.RepoURL, a.PullRequest.Number}] = id
	}
}

// Analysis returns the analysis with this ID, without its paths, or
// store.ErrNotFound. The Latest methods leave the paths out too.
func (s *Store) Analysis(ctx context.Context, id model.AnalysisID) (model.Analysis, error) {
	if err := done(ctx); err != nil {
		return model.Analysis{}, err
	}
	r, err := s.record(id)
	if err != nil {
		return model.Analysis{}, err
	}
	return r.analysis(id)
}

// LatestBaseline returns the environment's newest done or partial baseline,
// or store.ErrNotFound.
func (s *Store) LatestBaseline(ctx context.Context, environment string) (model.Analysis, error) {
	if err := done(ctx); err != nil {
		return model.Analysis{}, err
	}
	s.mu.RLock()
	id, ok := s.baselines[environment]
	s.mu.RUnlock()
	if !ok {
		return model.Analysis{}, fmt.Errorf("memory: no baseline of %q: %w", environment, store.ErrNotFound)
	}
	return s.Analysis(ctx, id)
}

// LatestBaselineAttempt returns the environment's newest baseline analysis,
// whatever its status, or store.ErrNotFound.
func (s *Store) LatestBaselineAttempt(ctx context.Context, environment string) (model.Analysis, error) {
	if err := done(ctx); err != nil {
		return model.Analysis{}, err
	}
	s.mu.RLock()
	id, ok := s.attempts[environment]
	s.mu.RUnlock()
	if !ok {
		return model.Analysis{}, fmt.Errorf("memory: no baseline analysis of %q: %w", environment, store.ErrNotFound)
	}
	return s.Analysis(ctx, id)
}

// LatestPullRequest returns the newest analysis of one pull request in
// environment, whatever its status, or store.ErrNotFound.
func (s *Store) LatestPullRequest(ctx context.Context, environment, repoURL string, number int) (model.Analysis, error) {
	if err := done(ctx); err != nil {
		return model.Analysis{}, err
	}
	s.mu.RLock()
	id, ok := s.pullRequests[pullRequestKey{environment, repoURL, number}]
	s.mu.RUnlock()
	if !ok {
		return model.Analysis{}, fmt.Errorf("memory: no analysis of pull request %s#%d in %q: %w",
			repoURL, number, environment, store.ErrNotFound)
	}
	return s.Analysis(ctx, id)
}

// Paths returns one page of the paths of analysis id that f keeps, in
// canonical order, after p.After. A zero p.Limit means 200. It errors on a
// negative limit, and with store.ErrNotFound on an unknown ID.
//
// Finding the start costs O(log paths). Each scanned path then costs map
// lookups and a pass over f's lists and its ends' node groups. The scan
// stops at the first kept path past the page, and stays within f.Source's
// paths when that is set.
func (s *Store) Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error) {
	if err := done(ctx); err != nil {
		return store.PathPage{}, err
	}
	if p.Limit < 0 {
		return store.PathPage{}, errors.New("memory: negative page limit")
	}
	r, err := s.record(id)
	if err != nil {
		return store.PathPage{}, err
	}
	limit := cmp.Or(p.Limit, defaultPageLimit)

	page := store.PathPage{Paths: []model.Path{}}
	for _, path := range r.paths[start(r.paths, f.Source, p.After):] {
		if f.Source != "" && path.Key.Source != f.Source {
			break
		}
		if !r.keeps(f, path) {
			continue
		}
		if len(page.Paths) == limit {
			page.More = true
			break
		}
		path.Reasons = slices.Clone(path.Reasons)
		page.Paths = append(page.Paths, path)
	}
	return page, nil
}

// start is the index of the first path after the key after and, when source
// is set, not before that source's paths.
func start(paths []model.Path, source model.EndpointKey, after model.PathKey) int {
	next, found := slices.BinarySearchFunc(paths, after, func(p model.Path, k model.PathKey) int {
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
	if source == "" {
		return next
	}
	first, _ := slices.BinarySearchFunc(paths, source, func(p model.Path, k model.EndpointKey) int {
		return cmp.Compare(p.Key.Source, k)
	})
	return max(next, first)
}

// keeps reports whether every set field of f holds for p.
func (r *record) keeps(f store.PathFilter, p model.Path) bool {
	k := p.Key
	source, destination := r.ends[k.Source], r.ends[k.Destination]
	inNamespaces := func(e end) bool {
		return e.namespace != "" && slices.Contains(f.Namespaces, e.namespace)
	}
	inNodeGroups := func(e end) bool {
		return slices.ContainsFunc(e.nodeGroups, func(g string) bool { return slices.Contains(f.NodeGroups, g) })
	}
	return (len(f.Namespaces) == 0 || inNamespaces(source) || inNamespaces(destination)) &&
		(len(f.NodeGroups) == 0 || inNodeGroups(source) || inNodeGroups(destination)) &&
		(len(f.SourceNamespaces) == 0 || slices.Contains(f.SourceNamespaces, source.namespace) && source.namespace != "") &&
		(len(f.DestinationNamespaces) == 0 || slices.Contains(f.DestinationNamespaces, destination.namespace) && destination.namespace != "") &&
		(f.Endpoint == "" || k.Source == f.Endpoint || k.Destination == f.Endpoint) &&
		(f.Source == "" || k.Source == f.Source) &&
		(f.Destination == "" || k.Destination == f.Destination) &&
		(f.Ports == nil || overlap(*f.Ports, k.Ports)) &&
		(len(f.Verdicts) == 0 || slices.Contains(f.Verdicts, p.Verdict))
}

// overlap reports whether the filter's ports and a path's share a port.
func overlap(filter, path model.PortRange) bool {
	return (filter.Protocol == model.ProtocolAll || filter.Protocol == path.Protocol) &&
		filter.From <= path.To && path.From <= filter.To
}

func (s *Store) record(id model.AnalysisID) (*record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if id < 1 || int64(id) > int64(len(s.records)) {
		return nil, fmt.Errorf("memory: analysis %d: %w", id, store.ErrNotFound)
	}
	return s.records[id-1], nil
}

// analysis decodes a copy of the record, stored under id.
func (r *record) analysis(id model.AnalysisID) (model.Analysis, error) {
	var a model.Analysis
	if err := json.Unmarshal(r.data, &a); err != nil {
		return model.Analysis{}, fmt.Errorf("memory: analysis %d: %w", id, err)
	}
	a.ID, a.CreatedAt = id, r.createdAt
	return a, nil
}

// done returns ctx's error, wrapped, once ctx is done.
func done(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	return nil
}
