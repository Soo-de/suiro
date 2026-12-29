package collector

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// The problem messages of a read over a limit. They are fixed, so the same
// read gives the same snapshot digest.
const (
	msgTooManyObjects = "more objects than the snapshot object limit"
	msgSnapshotTooBig = "snapshot over the message size limit"
)

// Read is what one complete read of a source's live state or target branch
// found.
type Read struct {
	Source            model.SourceID
	Revision          string
	Started, Finished time.Time
	Objects           []model.Object
	Problems          []model.Problem
}

// Snapshot returns r's snapshot: times in UTC with the finish never before the
// start, Objects sorted by key and Problems in canonical order (each nil when
// none), and the digest. It errors on two objects with one key and on a body
// model.ComputeDigest refuses. It leaves r's slices as they are.
func (r Read) Snapshot() (model.Snapshot, error) {
	started, finished := r.Started.UTC(), r.Finished.UTC()
	if finished.Before(started) {
		finished = started
	}
	s := model.Snapshot{
		Key:             model.ReadKey{Source: r.Source},
		Revision:        r.Revision,
		ContractVersion: model.ContractVersion,
		ReadStartedAt:   started,
		ReadFinishedAt:  finished,
		Problems:        SortProblems(slices.Clone(r.Problems)),
	}
	if len(r.Objects) > 0 {
		s.Objects = slices.Clone(r.Objects)
		slices.SortStableFunc(s.Objects, func(a, b model.Object) int { return cmp.Compare(a.Key, b.Key) })
		for i := 1; i < len(s.Objects); i++ {
			if s.Objects[i].Key == s.Objects[i-1].Key {
				return model.Snapshot{}, errors.New("collector: two objects with the same key")
			}
		}
	}
	digest, err := model.ComputeDigest(s)
	if err != nil {
		return model.Snapshot{}, fmt.Errorf("collector: snapshot: %w", err)
	}
	s.Digest = digest
	return s, nil
}

// Limits bound what one snapshot may hold.
type Limits struct{ Objects, Message int }

// Snapshot is r.Snapshot within l. A read with more objects than l.Objects, or
// whose snapshot is longer than l.Message bytes as JSON, is published with no
// objects and only a model.ReasonSnapshotLimit problem, never cut short.
func (l Limits) Snapshot(r Read) (model.Snapshot, error) {
	over := func(msg string) (model.Snapshot, error) {
		r.Objects = nil
		r.Problems = []model.Problem{{Reason: model.ReasonSnapshotLimit, Subject: string(r.Source), Message: msg}}
		return r.Snapshot()
	}
	if len(r.Objects) > l.Objects {
		return over(msgTooManyObjects)
	}
	s, err := r.Snapshot()
	if err != nil {
		return model.Snapshot{}, err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return model.Snapshot{}, fmt.Errorf("collector: snapshot: %w", err)
	}
	if len(b) > l.Message {
		return over(msgSnapshotTooBig)
	}
	return s, nil
}
