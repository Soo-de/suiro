package inputs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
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
	if found {
		if before, compare, outdated, err = s.beforeSide(ctx, env, latest); err != nil {
			return false
		}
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

// beforeSide chooses what a run is compared with, given latest, the baseline in
// force: latest itself when it can be compared with, else its inputs analyzed
// again. When that fails too, before is latest, compare is false and outdated
// holds the problem that says so. It errors only when ctx is done.
func (s *Service) beforeSide(ctx context.Context, env string, latest model.Analysis) (before *model.Analysis, compare bool, outdated []model.Problem, err error) {
	unusable := checkBaseline(latest)
	if unusable == nil {
		return &latest, true, nil, nil
	}
	// Another build's result is expected after an upgrade; a refused one is not.
	if !errors.Is(unusable, errOtherBuild) {
		s.log.Warn("before cannot be read", "environment", env, "before", latest.ID, "err", unusable)
	}
	again, err := s.reanalyze(ctx, latest)
	if ctx.Err() != nil {
		return nil, false, nil, ctx.Err()
	}
	if err != nil {
		s.log.Warn("before is outdated", "environment", env, "before", latest.ID, "err", err)
		return &latest, false, []model.Problem{outdatedProblem(latest, unusable)}, nil
	}
	s.log.Info("before analyzed again", "environment", env, "before", latest.ID, "analysis", again.ID)
	return &again, true, nil, nil
}

// reanalyze analyzes the inputs of the stored baseline before again with this
// build, with no Before, and saves the result so that it can be compared with.
// It errors when before can no longer be rebuilt, takes namespaces from an
// earlier baseline, or the analysis or the save fails; it never stores a failed
// record and saves nothing once ctx is done.
func (s *Service) reanalyze(ctx context.Context, before model.Analysis) (model.Analysis, error) {
	b, err := s.rebuild(ctx, before, before.Limits)
	if err != nil {
		return model.Analysis{}, err
	}
	// Without a Before and with Base 0, Rebuild could not restore namespaces
	// taken from an earlier baseline, so such a Bundle is not analyzed again.
	for _, id := range unusableGit(BundleInput{Sources: b.Sources, Snapshots: b.Snapshots}) {
		if len(b.UsedNamespaces[id]) > 0 {
			return model.Analysis{}, fmt.Errorf("inputs: baseline %d takes namespaces from an earlier baseline", before.ID)
		}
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
	if err := ctx.Err(); err != nil {
		return model.Analysis{}, err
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

// latestBaseline returns the environment's baseline in force with its packed
// paths and changes; found is false when there is none. It errors when the store
// cannot give the whole set; what the set holds is for checkBaseline.
func (s *Service) latestBaseline(ctx context.Context, env string) (a model.Analysis, found bool, err error) {
	a, err = s.analyses.LatestBaseline(ctx, env)
	if errors.Is(err, store.ErrNotFound) {
		return model.Analysis{}, false, nil
	}
	if err != nil {
		return model.Analysis{}, false, err
	}
	if a.Paths, err = s.analyses.PathSet(ctx, a.ID); err != nil {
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
	var err error
	for _, sv := range view.Sources {
		in.Sources = append(in.Sources, sv.Source)
		if sv.Digest == "" {
			continue
		}
		var snap model.Snapshot
		snap, err = s.readStore.Snapshot(ctx, model.ReadKey{Source: sv.Source.ID}, sv.Digest)
		if errors.Is(err, store.ErrNotFound) {
			s.log.Warn("held read missing from the store", "environment", w.env, "source", sv.Source.ID, "digest", sv.Digest)
			continue
		}
		if err != nil {
			return BundleInput{}, err
		}
		in.Snapshots = append(in.Snapshots, snap)
	}
	if in.UsedNamespaces, err = s.fallback(ctx, in); err != nil {
		return BundleInput{}, err
	}
	profile := s.profiles[w.env]
	if s.profileStore != nil {
		if profile, err = s.profileStore.Profile(ctx, w.env); err != nil {
			return BundleInput{}, err
		}
	}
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

// fallback returns the namespaces that git sources without a usable read
// keep from their newest usable one (see model.Bundle.UsedNamespaces): one
// fallbackNamespaces walk from before, the same walk Rebuild runs from the
// Bundle's before, so the two agree. Only non-empty lists are returned; nil
// when none, and always nil without a before.
func (s *Service) fallback(ctx context.Context, in BundleInput) (map[model.SourceID][]string, error) {
	need := unusableGit(in)
	if in.Before == nil || len(need) == 0 {
		return nil, nil
	}
	found, err := s.fallbackNamespaces(ctx, *in.Before, need)
	if err != nil {
		return nil, err
	}
	var extra map[model.SourceID][]string
	for id, list := range found {
		if len(list) == 0 {
			continue
		}
		if extra == nil {
			extra = make(map[model.SourceID][]string, len(found))
		}
		extra[id] = list
	}
	return extra, nil
}

// unusableGit lists the git sources of in whose snapshot is absent or
// unusable, in source order.
func unusableGit(in BundleInput) []model.SourceID {
	usable := make(map[model.SourceID]bool, len(in.Snapshots))
	for _, snap := range in.Snapshots {
		// A body that cannot be read is left to Assemble, which reports it.
		_, ok, err := usableNamespaces(snap)
		usable[snap.Key.Source] = ok || err != nil
	}
	var need []model.SourceID
	for _, src := range in.Sources {
		if src.Kind == model.SourceGit && !usable[src.ID] {
			need = append(need, src.ID)
		}
	}
	return need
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

// errOtherBuild: a result of another schema or algorithm version.
var errOtherBuild = errors.New("inputs: analysis of another schema or algorithm")

// checkBaseline returns nil when a can be compared with: errOtherBuild for
// another version, otherwise what pathset.ValidateBefore refuses. Cost: unpacking
// every row of an analysis of this build.
func checkBaseline(a model.Analysis) error {
	if a.SchemaVersion != model.SchemaVersion || a.AlgorithmVersion != model.AlgorithmVersion {
		return errOtherBuild
	}
	_, err := pathset.ValidateBefore(a)
	return err
}

// outdatedProblem marks a as a Before that this build could not analyze
// again; unusable is what checkBaseline said of it.
func outdatedProblem(a model.Analysis, unusable error) model.Problem {
	msg := fmt.Sprintf("baseline %d could not be read, nor analyzed again with this build", a.ID)
	if errors.Is(unusable, errOtherBuild) {
		msg = fmt.Sprintf("baseline %d (schema %d, algorithm %d) could not be analyzed again with this build", a.ID, a.SchemaVersion, a.AlgorithmVersion)
	}
	return model.Problem{Reason: model.ReasonBeforeOutdated, Subject: strconv.FormatInt(int64(a.ID), 10), Message: msg}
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
