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
	"github.com/Soo-de/suiro/internal/store/packed"
)

const defaultAnalysisLimit = 200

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
	// listed is what Analyses returns.
	listed store.AnalysisRecord
	// set serves PathSet and holds the packets, in ascending source order, that
	// opened, the set's dictionary, reads for Paths.
	set    model.PathSet
	opened *packed.Analysis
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
// errors when a fails pathset.Validate, which unpacks every row, or has an
// endpoint key that is not valid UTF-8.
func (s *Store) SaveAnalysis(ctx context.Context, a model.Analysis) (model.AnalysisID, error) {
	if err := done(ctx); err != nil {
		return 0, err
	}
	counts, err := packed.Validate(a)
	if err != nil {
		return 0, fmt.Errorf("memory: save analysis: %w", err)
	}
	if err := packed.CheckKeys(a.Endpoints); err != nil {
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
	id := model.AnalysisID(len(s.records) + 1)
	r.listed = listed(id, r.createdAt, saved, counts)
	s.records = append(s.records, r)
	s.index(id, saved)
	return id, nil
}

// listed is the short record of a, saved under id.
func listed(id model.AnalysisID, createdAt time.Time, a model.Analysis, c store.AnalysisCounts) store.AnalysisRecord {
	r := store.AnalysisRecord{
		ID: id, CreatedAt: createdAt, Environment: a.Environment, Kind: a.Kind, Status: a.Status,
		ToolVersion: a.ToolVersion, Compared: a.Base != 0, AnalysisCounts: c,
	}
	if pr := a.PullRequest; pr != nil {
		r.RepoURL, r.PullRequest = pr.RepoURL, pr.Number
	}
	return r
}

// newRecord copies a into a record and returns the decoded copy, without the
// paths, as well.
func newRecord(a model.Analysis) (*record, model.Analysis, error) {
	set := cloneSet(a.Paths)
	a.ID, a.CreatedAt = 0, time.Time{}
	data, err := json.Marshal(a)
	if err != nil {
		return nil, model.Analysis{}, err
	}
	var saved model.Analysis
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, model.Analysis{}, err
	}
	opened, err := packed.Open(saved.Endpoints, set)
	if err != nil {
		return nil, model.Analysis{}, err
	}
	return &record{data: data, set: set, opened: opened}, saved, nil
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

// Analysis returns the analysis with this ID, without its paths and changes, or
// store.ErrNotFound. The Latest methods leave them out too.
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

// Analyses returns the short records f keeps, newest first, below before; 0
// starts at the newest. A zero limit means 200, and a negative one is an error.
// It walks the records backwards until the page is full.
func (s *Store) Analyses(ctx context.Context, f store.AnalysisFilter, before model.AnalysisID, limit int) (store.AnalysisPage, error) {
	if err := done(ctx); err != nil {
		return store.AnalysisPage{}, err
	}
	if limit < 0 {
		return store.AnalysisPage{}, errors.New("memory: negative analysis limit")
	}
	limit = cmp.Or(limit, defaultAnalysisLimit)

	s.mu.RLock()
	defer s.mu.RUnlock()
	// The record with ID i+1 is at index i.
	end := int64(len(s.records))
	if before != 0 {
		end = min(end, int64(before)-1)
	}
	page := store.AnalysisPage{Records: []store.AnalysisRecord{}}
	for i := end - 1; i >= 0; i-- {
		r := s.records[i].listed
		if !keeps(f, r) {
			continue
		}
		if len(page.Records) == limit {
			page.More = true
			break
		}
		page.Records = append(page.Records, r)
	}
	return page, nil
}

// keeps reports whether f keeps r.
func keeps(f store.AnalysisFilter, r store.AnalysisRecord) bool {
	return (f.Environment == "" || r.Environment == f.Environment) &&
		(f.Kind == "" || r.Kind == f.Kind) &&
		(f.RepoURL == "" || r.RepoURL == f.RepoURL) &&
		(f.PullRequest == 0 || r.PullRequest == f.PullRequest) &&
		(!f.Completed || r.Status == model.AnalysisDone || r.Status == model.AnalysisPartial)
}

// Paths returns one page of the paths of analysis id that f keeps, in
// canonical order, after p.After. A zero p.Limit means 200. It errors on a
// negative limit, and with store.ErrNotFound on an unknown ID.
//
// The dictionary was opened by the save; the packets a call reads and the rows
// it decodes are those of packed.Analysis.Page.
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
	page, err := r.opened.Page(f, p, func(sources []model.EndpointKey) ([]model.PathPacket, error) {
		if err := done(ctx); err != nil {
			return nil, err
		}
		return r.packets(sources), nil
	})
	if err != nil {
		return store.PathPage{}, fmt.Errorf("memory: analysis %d: %w", id, err)
	}
	return page, nil
}

// PathSet returns a copy of the paths and changes of analysis id in packed
// form, or store.ErrNotFound.
func (s *Store) PathSet(ctx context.Context, id model.AnalysisID) (model.PathSet, error) {
	if err := done(ctx); err != nil {
		return model.PathSet{}, err
	}
	r, err := s.record(id)
	if err != nil {
		return model.PathSet{}, err
	}
	return cloneSet(r.set), nil
}

// cloneSet copies set with every byte it holds.
func cloneSet(set model.PathSet) model.PathSet {
	set.Dictionary = slices.Clone(set.Dictionary)
	set.Packets = slices.Clone(set.Packets)
	for i := range set.Packets {
		set.Packets[i].Data = slices.Clone(set.Packets[i].Data)
	}
	return set
}

// packets returns the record's packets of sources, leaving out those it lacks.
func (r *record) packets(sources []model.EndpointKey) []model.PathPacket {
	out := make([]model.PathPacket, 0, len(sources))
	for _, source := range sources {
		at, found := slices.BinarySearchFunc(r.set.Packets, source, func(p model.PathPacket, k model.EndpointKey) int {
			return cmp.Compare(p.Source, k)
		})
		if found {
			out = append(out, r.set.Packets[at])
		}
	}
	return out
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

// SaveSourceStates keeps nothing; it errors only when ctx is done.
func (s *Store) SaveSourceStates(ctx context.Context, _ string, _ []store.SourceStatus) error {
	return done(ctx)
}

// done returns ctx's error, wrapped, once ctx is done.
func done(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("memory: %w", err)
	}
	return nil
}
