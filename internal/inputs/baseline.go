package inputs

import (
	"cmp"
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
//
// It records the sources' states first, whether or not a baseline follows. It
// holds a slot from before the first call that loads data until it returns, so
// a waiting environment holds no loaded data.
func (s *Service) runBaseline(ctx context.Context, w *worker) (retry bool) {
	env := w.env
	view, ok := s.environmentView(env)
	if !ok {
		return false
	}
	s.recordSourceStates(ctx, view)
	if !s.hasSources(view) {
		return false
	}
	if !s.takeSlot(ctx, w.stopping) {
		return false
	}
	defer func() { <-s.slot }()
	// Read again: the reads may have changed during the wait.
	view, ok = s.environmentView(env)
	if !ok || !s.hasSources(view) {
		return false
	}
	latest, found, unreadable, err := s.latestBaseline(ctx, env)
	if err != nil {
		return s.postpone(ctx, env, err)
	}
	var before *model.Analysis
	var outdated []model.Problem
	var prior priorBaseline
	compare := false
	if found {
		prior = priorBaseline{analysis: &latest, opaque: errors.Is(unreadable, errDocumentUnreadable)}
		if before, compare, outdated, err = s.beforeSide(ctx, env, prior, unreadable); err != nil {
			return false
		}
		// A re-analysis took the place of the baseline in force.
		if before.ID != latest.ID {
			prior = priorBaseline{analysis: before}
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
		s.saveFailed(ctx, b, prior, err)
		return false
	}
	if a.Limits != s.limits {
		s.log.Error("analyzer limits differ from Config.Limits", "environment", env)
		return false
	}
	var id model.AnalysisID
	if err = s.recordChanges(ctx, b, prior, &a); err == nil {
		id, err = s.analyses.SaveAnalysis(ctx, a)
	}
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

// environmentView returns what Reads holds of env; ok is false, and logged
// unless env is unknown, when it cannot be read.
func (s *Service) environmentView(env string) (view View, ok bool) {
	view, err := s.reads.View(env)
	if err != nil {
		if !errors.Is(err, ErrUnknownEnvironment) {
			s.log.Warn("reading the environment failed", "environment", env, "err", err)
		}
		return View{}, false
	}
	return view, true
}

// hasSources reports whether there is anything to build a baseline of view
// from, and logs when there is not.
func (s *Service) hasSources(view View) bool {
	if len(view.Sources) == 0 {
		s.log.Info("environment has no sources; no baseline", "environment", view.Environment)
		return false
	}
	return true
}

// recordSourceStates saves the state of every source of view. A failure is only
// logged: the next run records what this one could not.
func (s *Service) recordSourceStates(ctx context.Context, view View) {
	err := s.analyses.SaveSourceStates(ctx, view.Environment, sourceStates(view.Sources))
	if err != nil && ctx.Err() == nil {
		s.log.Warn("recording source states failed", "environment", view.Environment, "err", err)
	}
}

// sourceStates is what is known now of each source's state.
func sourceStates(sources []SourceView) []store.SourceStatus {
	states := make([]store.SourceStatus, len(sources))
	for i, sv := range sources {
		state := sv.State
		switch state {
		case "", model.SourceConnected, model.SourceAccessError, model.SourceReadError:
		case model.SourceConnecting:
			// With a read held, only the collector restarted.
			if sv.Digest != "" {
				state = ""
			}
		default:
			state = model.SourceReadError
		}
		id := sv.Source.ID
		states[i] = store.SourceStatus{
			Source: id,
			State:  state,
			Cause: model.Cause{
				Kind: model.CauseCollector, Subject: string(id), After: cmp.Or(string(sv.Reason), sv.Message),
			},
		}
	}
	return states
}

// beforeSide chooses what a run is compared with, given latest, the baseline in
// force that inForce holds: latest itself when it can be compared with, else its
// inputs analyzed again. When that fails too, before is latest, compare is false
// and outdated holds the problem that says so. unreadable is latestBaseline's.
// It errors only when ctx is done.
func (s *Service) beforeSide(ctx context.Context, env string, inForce priorBaseline, unreadable error) (before *model.Analysis, compare bool, outdated []model.Problem, err error) {
	latest := *inForce.analysis
	unusable := unreadable
	if unusable == nil {
		unusable = checkBaseline(latest)
	}
	if unusable == nil {
		return &latest, true, nil, nil
	}
	// Another build's result is expected after an upgrade; a refused one is not.
	if !errors.Is(unusable, errOtherBuild) {
		s.log.Warn("before cannot be read", "environment", env, "before", latest.ID, "err", unusable)
	}
	again, err := s.reanalyze(ctx, inForce)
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

// reanalyze analyzes the inputs of the stored baseline prior again with this
// build, with no Before, and saves the result so that it can be compared with;
// the result returned has no Transition. It errors when prior can no longer be
// rebuilt, or the analysis or the save fails; it never stores a failed record
// and saves nothing once ctx is done.
func (s *Service) reanalyze(ctx context.Context, prior priorBaseline) (model.Analysis, error) {
	before := *prior.analysis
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
	if err := s.recordChanges(ctx, b, prior, &a); err != nil {
		return model.Analysis{}, err
	}
	if err := ctx.Err(); err != nil {
		return model.Analysis{}, err
	}
	if a.ID, err = s.analyses.SaveAnalysis(ctx, a); err != nil {
		return model.Analysis{}, err
	}
	// Saved: the next comparison must not carry its packets along.
	a.Transition = nil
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
// paths and changes; found is false when there is none. unreadable says why
// this build cannot read it, whole or in part; a then holds what could be read,
// at least its ID, and unreadable wraps errDocumentUnreadable when that is all.
// err is any other store error, worth a retry.
func (s *Service) latestBaseline(ctx context.Context, env string) (a model.Analysis, found bool, unreadable, err error) {
	a, err = s.analyses.LatestBaseline(ctx, env)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return model.Analysis{}, false, nil, nil
	case errors.Is(err, store.ErrUnreadable):
		return a, true, fmt.Errorf("%w: %w", errDocumentUnreadable, err), nil
	case err != nil:
		return model.Analysis{}, false, nil, err
	}
	paths, err := s.analyses.PathSet(ctx, a.ID)
	switch {
	case errors.Is(err, store.ErrUnreadable):
		return a, true, err, nil
	case err != nil:
		return model.Analysis{}, false, nil, err
	}
	a.Paths = paths
	return a, true, nil, nil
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
	lost := map[string]bool{} // by problem subject
	for _, sv := range view.Sources {
		in.Sources = append(in.Sources, sv.Source)
		if sv.Digest == "" {
			continue
		}
		snap, err := s.loadRead(ctx, model.ReadKey{Source: sv.Source.ID}, sv.Digest)
		if lostRead(err) {
			s.log.Warn("held read cannot be used", "environment", w.env, "source", sv.Source.ID, "digest", sv.Digest, "err", err)
			lost[string(sv.Source.ID)] = true
			continue
		}
		if err != nil {
			return BundleInput{}, err
		}
		in.Snapshots = append(in.Snapshots, snap)
	}
	// view's problems describe the lost reads as held. Assemble adds the
	// source-unread.
	in.Problems = slices.DeleteFunc(in.Problems, func(p model.Problem) bool {
		return lost[p.Subject] && ofHeldRead(p)
	})
	in.UsedNamespaces = fallback(in)
	var err error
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

// loadRead is ReadStore.Snapshot for a read that is or was held: a lost one is
// no longer held.
func (s *Service) loadRead(ctx context.Context, key model.ReadKey, d model.Digest) (model.Snapshot, error) {
	snap, err := s.readStore.Snapshot(ctx, key, d)
	if lostRead(err) {
		s.reads.drop(key.Source, d)
	}
	return snap, err
}

// fallback returns, for each git source of in without a usable read, the
// namespaces in.Before keeps of it (see model.Analysis.UsedNamespaces). Only
// non-empty lists are returned; nil when none, and always nil without a before.
func fallback(in BundleInput) map[model.SourceID][]string {
	if in.Before == nil {
		return nil
	}
	var kept map[model.SourceID][]string
	for _, id := range unusableGit(in) {
		list := in.Before.UsedNamespaces[id]
		if len(list) == 0 {
			continue
		}
		if kept == nil {
			kept = make(map[model.SourceID][]string)
		}
		kept[id] = list
	}
	return kept
}

// unusableGit lists the git sources of in whose snapshot is absent or
// unusable, in source order.
func unusableGit(in BundleInput) []model.SourceID {
	usable := make(map[model.SourceID]bool, len(in.Snapshots))
	for _, snap := range in.Snapshots {
		usable[snap.Key.Source] = usableRead(snap)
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

// errDocumentUnreadable: the store cannot decode a stored analysis.
var errDocumentUnreadable = errors.New("inputs: unreadable document")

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
