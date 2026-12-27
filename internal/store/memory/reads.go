package memory

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// readEntry is one saved read without its body; only lastComplete changes
// once it is in the store.
type readEntry struct {
	pullRequest     *model.PullRequest
	revision        string
	digest          model.Digest
	contractVersion int
	startedAt       time.Time
	finishedAt      time.Time
	lastComplete    time.Time
}

// readBody is what is stored once per digest.
type readBody struct {
	objects  []model.Object
	problems []model.Problem
}

// SaveRead records snap as given, with no validation and no time truncation.
// When the key's last saved read has the same digest and contract version, only
// that read's LastCompleteReadAt is set, to snap.ReadFinishedAt; otherwise a
// new read is added. The first body saved under a digest is the one kept, and nothing is
// ever removed. With a done ctx it stores nothing.
func (s *Store) SaveRead(ctx context.Context, snap model.Snapshot) error {
	if err := done(ctx); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	history := s.reads[snap.Key]
	if n := len(history); n > 0 && history[n-1].digest == snap.Digest &&
		history[n-1].contractVersion == snap.ContractVersion {
		history[n-1].lastComplete = snap.ReadFinishedAt
		return nil
	}
	if _, ok := s.bodies[snap.Digest]; !ok {
		s.bodies[snap.Digest] = readBody{cloneObjects(snap.Objects), cloneProblems(snap.Problems)}
	}
	s.reads[snap.Key] = append(history, &readEntry{
		pullRequest:     clonePointer(snap.PullRequest),
		revision:        snap.Revision,
		digest:          snap.Digest,
		contractVersion: snap.ContractVersion,
		startedAt:       snap.ReadStartedAt,
		finishedAt:      snap.ReadFinishedAt,
		lastComplete:    snap.ReadFinishedAt,
	})
	return nil
}

// LatestReads returns the last saved read of every key, sorted by Key.Source
// then Key.PullRequest; nil when nothing is saved. ReadAt is that read's
// ReadFinishedAt, and LastCompleteReadAt is as SaveRead last set it.
func (s *Store) LatestReads(ctx context.Context) ([]store.ReadRecord, error) {
	if err := done(ctx); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	var records []store.ReadRecord
	for key, history := range s.reads {
		e := history[len(history)-1]
		records = append(records, store.ReadRecord{
			Key:                key,
			PullRequest:        clonePointer(e.pullRequest),
			Revision:           e.revision,
			Digest:             e.digest,
			ContractVersion:    e.contractVersion,
			ReadAt:             e.finishedAt,
			LastCompleteReadAt: e.lastComplete,
		})
	}
	slices.SortFunc(records, func(a, b store.ReadRecord) int {
		return cmp.Or(
			cmp.Compare(a.Key.Source, b.Key.Source),
			cmp.Compare(a.Key.PullRequest, b.Key.PullRequest),
		)
	})
	return records, nil
}

// Snapshot returns the last saved read of key whose digest is d: Key,
// PullRequest, Revision, ContractVersion and the read times are that read's,
// Objects and Problems are those of the body kept for d, Body bytes
// unchanged. It wraps store.ErrNotFound when key has no read with digest d.
// It costs O(reads of key) plus the size of the body.
func (s *Store) Snapshot(ctx context.Context, key model.ReadKey, d model.Digest) (model.Snapshot, error) {
	if err := done(ctx); err != nil {
		return model.Snapshot{}, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, e := range slices.Backward(s.reads[key]) {
		if e.digest != d {
			continue
		}
		body := s.bodies[d]
		return model.Snapshot{
			Key:             key,
			PullRequest:     clonePointer(e.pullRequest),
			Revision:        e.revision,
			ContractVersion: e.contractVersion,
			Digest:          d,
			ReadStartedAt:   e.startedAt,
			ReadFinishedAt:  e.finishedAt,
			Objects:         cloneObjects(body.objects),
			Problems:        cloneProblems(body.problems),
		}, nil
	}
	return model.Snapshot{}, fmt.Errorf("memory: no read of %q (pull request %d) with digest %s: %w",
		key.Source, key.PullRequest, d, store.ErrNotFound)
}

// cloneObjects copies objects with their bodies, byte for byte.
func cloneObjects(objects []model.Object) []model.Object {
	c := slices.Clone(objects)
	for i := range c {
		c[i].Body = bytes.Clone(c[i].Body)
	}
	return c
}

// cloneProblems copies problems with their origins.
func cloneProblems(problems []model.Problem) []model.Problem {
	c := slices.Clone(problems)
	for i := range c {
		c[i].Origin = clonePointer(c[i].Origin)
	}
	return c
}

// clonePointer copies what p points to; it is enough for a type that holds no
// references.
func clonePointer[T any](p *T) *T {
	if p == nil {
		return nil
	}
	c := *p
	return &c
}
