package inputs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/version"
)

// runBaseline builds the environment's Bundle from what Reads holds and, when
// the baseline in force does not already have its fingerprint, analyzes and
// saves it. It reports whether a store read failed and the run should be
// tried again after QuietPeriod. It saves nothing once ctx is done.
func (s *Service) runBaseline(ctx context.Context, w *worker) (retry bool) {
	env := w.env
	view, err := s.reads.View(env)
	if err != nil {
		if !errors.Is(err, ErrUnknownEnvironment) {
			s.log.Warn("reading the environment failed", "environment", env, "err", err)
		}
		return false
	}
	if len(view.Sources) == 0 {
		s.log.Info("environment has no sources; no baseline", "environment", env)
		return false
	}
	latest, found, err := s.latestBaseline(ctx, env)
	if err != nil {
		return s.postpone(ctx, env, err)
	}
	var before *model.Analysis
	var outdated []model.Problem
	compare := false
	switch {
	case !found:
	case current(latest):
		before, compare = &latest, true
	default:
		again, err := s.reanalyze(ctx, latest)
		if ctx.Err() != nil {
			return false
		}
		if err != nil {
			s.log.Warn("before is outdated", "environment", env, "before", latest.ID, "err", err)
			before, outdated = &latest, []model.Problem{outdatedProblem(latest)}
			break
		}
		s.log.Info("before analyzed again", "environment", env, "before", latest.ID, "analysis", again.ID)
		before, compare = &again, true
	}
	in, err := s.baselineInput(ctx, w, view, before)
	if err != nil {
		return s.postpone(ctx, env, err)
	}
	in.Problems = append(in.Problems, outdated...)
	b, err := Assemble(in, s.limits)
	if err != nil {
		s.log.Error("assembling the baseline failed", "environment", env, "err", err)
		return false
	}
	if compare && skip(*before, b) {
		s.log.Debug("baseline unchanged", "environment", env, "analysis", before.ID)
		return false
	}
	a, err := s.analyze(ctx, b)
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		s.saveFailed(ctx, b, err)
		return false
	}
	if a.Limits != s.limits {
		s.log.Error("analyzer limits differ from Config.Limits", "environment", env)
		return false
	}
	id, err := s.analyses.SaveAnalysis(ctx, a)
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		s.log.Error("saving the baseline failed", "environment", env, "err", err)
		return false
	}
	s.log.Info("baseline saved", "environment", env, "analysis", id, "status", a.Status, "base", a.Base)
	return false
}

// reanalyze analyzes the inputs of the stored baseline before again with this
// build, with no Before, and saves the result so that it can be compared with.
// It errors when before can no longer be rebuilt or the analysis or the save
// fails; it never stores a failed record.
func (s *Service) reanalyze(ctx context.Context, before model.Analysis) (model.Analysis, error) {
	b, err := s.rebuild(ctx, before, before.Limits)
	if err != nil {
		return model.Analysis{}, err
	}
	b.ToolVersion, b.SchemaVersion, b.AlgorithmVersion = version.Version, model.SchemaVersion, model.AlgorithmVersion
	b.Before = nil
	if b.Fingerprint, err = model.ComputeFingerprint(b, s.limits); err != nil {
		return model.Analysis{}, err
	}
	a, err := s.analyze(ctx, b)
	if err != nil {
		return model.Analysis{}, err
	}
	if a.Limits != s.limits {
		return model.Analysis{}, errors.New("inputs: analyzer limits differ from Config.Limits")
	}
	if a.ID, err = s.analyses.SaveAnalysis(ctx, a); err != nil {
		return model.Analysis{}, err
	}
	return a, nil
}

// postpone logs a failed store read and asks for a retry, unless ctx is done.
func (s *Service) postpone(ctx context.Context, env string, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	s.log.Warn("baseline postponed", "environment", env, "err", err)
	return true
}

// latestBaseline returns the environment's baseline in force; found is false
// when there is none.
func (s *Service) latestBaseline(ctx context.Context, env string) (a model.Analysis, found bool, err error) {
	a, err = s.analyses.LatestBaseline(ctx, env)
	if errors.Is(err, store.ErrNotFound) {
		return model.Analysis{}, false, nil
	}
	if err != nil {
		return model.Analysis{}, false, err
	}
	return a, true, nil
}

// baselineInput collects the BundleInput of view: the held reads from the
// read store, the admin profile, the current rules and before.
func (s *Service) baselineInput(ctx context.Context, w *worker, view View, before *model.Analysis) (BundleInput, error) {
	in := BundleInput{
		Kind:        model.AnalysisBaseline,
		Environment: w.env,
		Problems:    cloneProblems(view.Problems),
		Before:      before,
	}
	for _, sv := range view.Sources {
		in.Sources = append(in.Sources, sv.Source)
		if sv.Digest == "" {
			continue
		}
		snap, err := s.readStore.Snapshot(ctx, model.ReadKey{Source: sv.Source.ID}, sv.Digest)
		if errors.Is(err, store.ErrNotFound) {
			s.log.Warn("held read missing from the store", "environment", w.env, "source", sv.Source.ID, "digest", sv.Digest)
			continue
		}
		if err != nil {
			return BundleInput{}, err
		}
		in.Snapshots = append(in.Snapshots, snap)
	}
	profile := s.profiles[w.env]
	if s.profileStore != nil {
		var err error
		if profile, err = s.profileStore.Profile(ctx, w.env); err != nil {
			return BundleInput{}, err
		}
	}
	var err error
	if in.Profile, err = adminPart(profile, func(string) bool { return true }); err != nil {
		return BundleInput{}, err
	}
	if s.rules != nil {
		if in.Rules, err = s.rules.RuleSet(ctx, 0); err != nil {
			return BundleInput{}, err
		}
	}
	return in, nil
}

// cloneProblems copies ps and their origins; nil stays nil.
func cloneProblems(ps []model.Problem) []model.Problem {
	out := slices.Clone(ps)
	for i := range out {
		if out[i].Origin != nil {
			o := *out[i].Origin
			out[i].Origin = &o
		}
	}
	return out
}

// current reports whether a was made by this build's schema and algorithm and
// is valid, so that it can be compared with.
func current(a model.Analysis) bool {
	return a.SchemaVersion == model.SchemaVersion && a.AlgorithmVersion == model.AlgorithmVersion && a.Validate() == nil
}

// outdatedProblem marks a as a Before that this build could not analyze
// again.
func outdatedProblem(a model.Analysis) model.Problem {
	return model.Problem{
		Reason:  model.ReasonBeforeOutdated,
		Subject: strconv.FormatInt(int64(a.ID), 10),
		Message: fmt.Sprintf("baseline %d (schema %d, algorithm %d) could not be analyzed again with this build", a.ID, a.SchemaVersion, a.AlgorithmVersion),
	}
}

// skip reports whether latest already holds b's inputs: the same fingerprint
// and a finished status.
func skip(latest model.Analysis, b model.Bundle) bool {
	if latest.Fingerprint != b.Fingerprint {
		return false
	}
	switch latest.Status {
	case model.AnalysisDone, model.AnalysisPartial, model.AnalysisNoPreview:
		return true
	}
	return false
}
