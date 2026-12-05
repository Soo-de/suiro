package gitcollector

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"slices"

	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
)

// failure maps a failed read attempt to the source's state: GitHub refusing
// access is an access error, everything else (rate limit, missing revision,
// timeout, render, network) is a read error. Only the first carries a Reason.
func failure(err error) (model.SourceState, model.ReasonCode) {
	if errors.Is(err, githubapp.ErrNotInstalled) || errors.Is(err, githubapp.ErrSuspended) || errors.Is(err, ErrAccessDenied) {
		return model.SourceAccessError, model.ReasonAccessDenied
	}
	return model.SourceReadError, ""
}

// buildStatus returns e's status from its state and stored reads: the target
// branch first, then pull requests by number. Reads is nil and
// LastCompleteRead zero while e has no complete read.
func buildStatus(e *entry) model.SourceStatus {
	st := model.SourceStatus{Source: e.src.ID, State: e.state, Reason: e.reason, Message: e.message}
	if len(e.reads) == 0 {
		return st
	}
	keys := make([]model.ReadKey, 0, len(e.reads))
	for k := range e.reads {
		keys = append(keys, k)
	}
	// The target key has PullRequest 0, so it sorts first.
	slices.SortFunc(keys, func(a, b model.ReadKey) int { return cmp.Compare(a.PullRequest, b.PullRequest) })
	st.Reads = make([]model.ReadVersion, 0, len(keys))
	for _, k := range keys {
		snap := e.reads[k].snap
		rv := model.ReadVersion{Revision: snap.Revision, Digest: snap.Digest, CompletedAt: snap.ReadFinishedAt}
		if k.PullRequest != 0 && snap.PullRequest != nil {
			pr := *snap.PullRequest
			rv.PullRequest = &pr
		}
		st.Reads = append(st.Reads, rv)
		if snap.ReadFinishedAt.After(st.LastCompleteRead) {
			st.LastCompleteRead = snap.ReadFinishedAt
		}
	}
	return st
}

// statusEqual reports whether a and b announce the same thing; times compare
// by instant, not by representation.
func statusEqual(a, b model.SourceStatus) bool {
	if a.Source != b.Source || a.State != b.State || a.Reason != b.Reason || a.Message != b.Message ||
		!a.LastCompleteRead.Equal(b.LastCompleteRead) || len(a.Reads) != len(b.Reads) {
		return false
	}
	for i, x := range a.Reads {
		y := b.Reads[i]
		if x.Revision != y.Revision || x.Digest != y.Digest || !x.CompletedAt.Equal(y.CompletedAt) {
			return false
		}
		if (x.PullRequest == nil) != (y.PullRequest == nil) || (x.PullRequest != nil && *x.PullRequest != *y.PullRequest) {
			return false
		}
	}
	return true
}

// cloneStatus returns a copy of st that shares no memory with it.
func cloneStatus(st model.SourceStatus) model.SourceStatus {
	st.Reads = slices.Clone(st.Reads)
	for i := range st.Reads {
		if pr := st.Reads[i].PullRequest; pr != nil {
			c := *pr
			st.Reads[i].PullRequest = &c
		}
	}
	return st
}

// cloneSnapshot returns a copy of s that shares no memory with it and keeps
// nil and empty slices as they were.
func cloneSnapshot(s model.Snapshot) model.Snapshot {
	if s.PullRequest != nil {
		pr := *s.PullRequest
		s.PullRequest = &pr
	}
	s.Objects = slices.Clone(s.Objects)
	for i := range s.Objects {
		s.Objects[i].Body = json.RawMessage(bytes.Clone(s.Objects[i].Body))
	}
	s.Problems = slices.Clone(s.Problems)
	for i := range s.Problems {
		if o := s.Problems[i].Origin; o != nil {
			c := *o
			s.Problems[i].Origin = &c
		}
	}
	return s
}
