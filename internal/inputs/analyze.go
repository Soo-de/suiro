package inputs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
)

// analyze runs the analyzer on b under the Service's one slot and the
// analysis deadline. It returns ctx.Err() when ctx ends while waiting for the
// slot; the deadline starts only once the slot is taken.
func (s *Service) analyze(ctx context.Context, b model.Bundle) (model.Analysis, error) {
	select {
	case s.slot <- struct{}{}:
	case <-ctx.Done():
		return model.Analysis{}, ctx.Err()
	}
	defer func() { <-s.slot }()
	actx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.analyzer.Analyze(actx, b)
}

// failedRecord is the stored record of a Bundle whose analysis did not
// finish: the Bundle's header, inputs, profile and problems, no endpoints,
// paths or unexamined pairs, and l as its limits. timedOut adds
// model.ReasonAnalysisTimeout to the problems.
func failedRecord(b model.Bundle, l model.Limits, timeout time.Duration, timedOut bool) (model.Analysis, error) {
	refs := make([]model.SnapshotRef, len(b.Snapshots))
	for i, snap := range b.Snapshots {
		refs[i] = model.SnapshotRef{Key: snap.Key, Revision: snap.Revision, Digest: snap.Digest}
	}
	problems := cloneProblems(b.Problems)
	if timedOut {
		problems = append(problems, model.Problem{
			Reason:  model.ReasonAnalysisTimeout,
			Subject: b.Environment,
			Message: fmt.Sprintf("the analysis did not finish within %s", timeout),
		})
		slices.SortFunc(problems, compareProblem)
	}
	if len(problems) == 0 {
		problems = nil
	}
	a := model.Analysis{
		Kind:             b.Kind,
		Environment:      b.Environment,
		PullRequest:      b.PullRequest,
		Status:           model.AnalysisFailed,
		Fingerprint:      b.Fingerprint,
		ToolVersion:      b.ToolVersion,
		SchemaVersion:    b.SchemaVersion,
		AlgorithmVersion: b.AlgorithmVersion,
		RuleSetVersion:   b.Rules.Version,
		Inputs:           refs,
		Profile:          b.Profile,
		Endpoints:        []model.Endpoint{},
		Unexamined:       []model.Unexamined{},
		Problems:         problems,
		Limits:           l,
	}
	var err error
	a.Paths, err = pathset.Pack(a, nil, nil)
	return a, err
}

// saveFailed logs why Analyze of b failed and stores the failed record. It
// does nothing once ctx is done, so a stopped run leaves no record.
func (s *Service) saveFailed(ctx context.Context, b model.Bundle, err error) {
	if ctx.Err() != nil {
		return
	}
	timedOut := errors.Is(err, context.DeadlineExceeded)
	if timedOut {
		s.log.Warn("baseline timed out", "environment", b.Environment, "timeout", s.timeout)
	} else {
		s.log.Error("baseline failed", "environment", b.Environment, "err", err)
	}
	record, err := failedRecord(b, s.limits, s.timeout, timedOut)
	if err == nil {
		_, err = s.analyses.SaveAnalysis(ctx, record)
	}
	if err != nil && ctx.Err() == nil {
		s.log.Error("saving the failed baseline failed", "environment", b.Environment, "err", err)
	}
}
