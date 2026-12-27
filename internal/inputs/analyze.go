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

// takeSlot waits for a slot, in the order of asking: the runtime queues the
// senders of a full channel. It reports false, holding none, once ctx is done or
// stopping returns an error; after true the caller frees it with <-s.slot.
func (s *Service) takeSlot(ctx context.Context, stopping func() error) bool {
	select {
	case s.slot <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	// Both cases may have been ready at once. A stop also cancels the workers
	// one by one, so another's slot can come free before ctx is done.
	if ctx.Err() != nil || stopping() != nil {
		<-s.slot
		return false
	}
	return true
}

// analyze runs the analyzer on b under the analysis deadline. The caller holds
// a slot.
func (s *Service) analyze(ctx context.Context, b model.Bundle) (model.Analysis, error) {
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

// saveFailed logs why Analyze of b failed and stores the failed record, with
// what it changed from prior. It does nothing once ctx is done, so a stopped run
// leaves no record.
func (s *Service) saveFailed(ctx context.Context, b model.Bundle, prior priorBaseline, err error) {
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
		err = s.recordChanges(ctx, b, prior, &record)
	}
	if err == nil {
		_, err = s.analyses.SaveAnalysis(ctx, record)
	}
	if err != nil && ctx.Err() == nil {
		s.log.Error("saving the failed baseline failed", "environment", b.Environment, "err", err)
	}
}
