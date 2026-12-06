package inputs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// ErrNotRebuildable is wrapped when a stored analysis can no longer give back
// the Bundle it was analyzed from.
var ErrNotRebuildable = errors.New("inputs: the analysis can no longer be rebuilt")

// Rebuild returns the Bundle a was analyzed from, for core.Analyzer.Explain,
// with a's versions. It wraps ErrNotRebuildable when a is not a done or partial
// baseline, ran under other limits, or when what is stored and registered no
// longer gives a.Fingerprint. Other errors are the stores'.
func (s *Service) Rebuild(ctx context.Context, a model.Analysis) (model.Bundle, error) {
	if a.Kind != model.AnalysisBaseline {
		return model.Bundle{}, fmt.Errorf("%w: analysis %d is a %s analysis; only baselines are rebuilt", ErrNotRebuildable, a.ID, a.Kind)
	}
	if a.Status != model.AnalysisDone && a.Status != model.AnalysisPartial {
		return model.Bundle{}, fmt.Errorf("%w: analysis %d has status %s; only done and partial baselines are rebuilt", ErrNotRebuildable, a.ID, a.Status)
	}
	if a.Limits != s.limits {
		return model.Bundle{}, fmt.Errorf("%w: analysis %d ran under other limits than the service's", ErrNotRebuildable, a.ID)
	}
	return s.rebuild(ctx, a, s.limits)
}

// rebuild restores a's Bundle from its stored inputs, the registrations in
// force and the stores, and fingerprints it under l. It writes nothing.
func (s *Service) rebuild(ctx context.Context, a model.Analysis, l model.Limits) (model.Bundle, error) {
	view, err := s.reads.View(a.Environment)
	if err != nil {
		return model.Bundle{}, fmt.Errorf("%w: %w", ErrNotRebuildable, err)
	}
	sources := make([]model.Source, len(view.Sources))
	registered := make(map[model.SourceID]bool, len(view.Sources))
	for i, sv := range view.Sources {
		sources[i] = sv.Source
		registered[sv.Source.ID] = true
	}
	snapshots, err := s.rebuildSnapshots(ctx, a, registered)
	if err != nil {
		return model.Bundle{}, err
	}
	profile, err := adminPart(a.Profile, func(field string) bool {
		return a.Profile.Sources[field] == model.ProfileFromAdmin
	})
	if err != nil {
		return model.Bundle{}, fmt.Errorf("%w: %w", ErrNotRebuildable, err)
	}
	rules, err := s.ruleSetAt(ctx, a.RuleSetVersion)
	if err != nil {
		return model.Bundle{}, fmt.Errorf("inputs: rebuild analysis %d: %w", a.ID, err)
	}
	extra, err := s.rebuildFallback(ctx, a, sources, snapshots)
	if err != nil {
		return model.Bundle{}, err
	}
	b, err := Assemble(BundleInput{
		Kind:           model.AnalysisBaseline,
		Environment:    a.Environment,
		Sources:        sources,
		Snapshots:      snapshots,
		UsedNamespaces: extra,
		Problems:       inputsProblems(a.Problems),
		Profile:        profile,
		Rules:          rules,
	}, l)
	if err != nil {
		return model.Bundle{}, fmt.Errorf("%w: %w", ErrNotRebuildable, err)
	}
	// Assemble stamps this build's versions; the Bundle carries a's.
	b.ToolVersion, b.SchemaVersion, b.AlgorithmVersion = a.ToolVersion, a.SchemaVersion, a.AlgorithmVersion
	fp, err := model.ComputeFingerprint(b, l)
	if err != nil {
		return model.Bundle{}, fmt.Errorf("%w: %w", ErrNotRebuildable, err)
	}
	if fp != a.Fingerprint {
		return model.Bundle{}, fmt.Errorf("%w: analysis %d has fingerprint %s; its rebuilt inputs give %s", ErrNotRebuildable, a.ID, a.Fingerprint, fp)
	}
	b.Fingerprint = fp
	return b, nil
}

// rebuildSnapshots loads the bodies of a's inputs, which must all be target
// branch reads of registered sources.
func (s *Service) rebuildSnapshots(ctx context.Context, a model.Analysis, registered map[model.SourceID]bool) ([]model.Snapshot, error) {
	snapshots := make([]model.Snapshot, 0, len(a.Inputs))
	for _, ref := range a.Inputs {
		if ref.Key.PullRequest != 0 {
			return nil, fmt.Errorf("%w: analysis %d has an input of pull request %d", ErrNotRebuildable, a.ID, ref.Key.PullRequest)
		}
		if !registered[ref.Key.Source] {
			return nil, fmt.Errorf("%w: source %q of analysis %d is no longer registered", ErrNotRebuildable, ref.Key.Source, a.ID)
		}
		snap, err := s.readStore.Snapshot(ctx, ref.Key, ref.Digest)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: %w", ErrNotRebuildable, err)
		}
		if err != nil {
			return nil, fmt.Errorf("inputs: rebuild analysis %d: %w", a.ID, err)
		}
		snap.Revision = ref.Revision
		snapshots = append(snapshots, snap)
	}
	return snapshots, nil
}

// rebuildFallback returns the UsedNamespaces the Bundle of a took from before
// it, for the git sources whose own input is absent or unusable.
func (s *Service) rebuildFallback(ctx context.Context, a model.Analysis, sources []model.Source, snapshots []model.Snapshot) (map[model.SourceID][]string, error) {
	usable := make(map[model.SourceID]bool, len(snapshots))
	for _, snap := range snapshots {
		_, ok, err := usableNamespaces(snap)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNotRebuildable, err)
		}
		usable[snap.Key.Source] = ok
	}
	var need []model.SourceID
	for _, src := range sources {
		if src.Kind == model.SourceGit && !usable[src.ID] {
			need = append(need, src.ID)
		}
	}
	id := beforeID(a)
	if len(need) == 0 || id == 0 {
		return nil, nil
	}
	first, err := s.analyses.Analysis(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inputs: rebuild analysis %d: %w", a.ID, err)
	}
	found, err := s.fallbackNamespaces(ctx, first, need)
	if err != nil {
		return nil, fmt.Errorf("inputs: rebuild analysis %d: %w", a.ID, err)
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

// inputsProblems returns copies of the problems whose code only inputs raises
// (core copies Bundle.Problems into an analysis unchanged and raises none of
// them itself), which are the input problems of the Bundle. Codes this build
// does not know are dropped.
func inputsProblems(ps []model.Problem) []model.Problem {
	reasons := model.Reasons()
	var out []model.Problem
	for _, p := range ps {
		by := reasons[p.Reason].RaisedBy
		if len(by) != 1 || by[0] != model.ProducerInputs {
			continue
		}
		if p.Origin != nil {
			o := *p.Origin
			p.Origin = &o
		}
		out = append(out, p)
	}
	return out
}

// beforeID is the analysis a's Bundle was compared with, or would have been:
// its Base, else the one named by a before-outdated problem; 0 when none.
func beforeID(a model.Analysis) model.AnalysisID {
	if a.Base != 0 {
		return a.Base
	}
	i := slices.IndexFunc(a.Problems, func(p model.Problem) bool { return p.Reason == model.ReasonBeforeOutdated })
	if i < 0 {
		return 0
	}
	n, err := strconv.ParseInt(a.Problems[i].Subject, 10, 64)
	if err != nil {
		return 0
	}
	return model.AnalysisID(n)
}

// ruleSetAt returns the rule set of version v. Version 0 is no rules and asks
// no store, because RuleSet(0) means the current version.
func (s *Service) ruleSetAt(ctx context.Context, v int64) (model.RuleSet, error) {
	if v == 0 {
		return model.RuleSet{}, nil
	}
	if s.rules == nil {
		return model.RuleSet{}, fmt.Errorf("%w: rule set version %d is asked for but no rule store is configured", ErrNotRebuildable, v)
	}
	rs, err := s.rules.RuleSet(ctx, v)
	if errors.Is(err, store.ErrNotFound) {
		return model.RuleSet{}, fmt.Errorf("%w: %w", ErrNotRebuildable, err)
	}
	if err != nil {
		return model.RuleSet{}, err
	}
	if rs.Version != v {
		return model.RuleSet{}, fmt.Errorf("%w: rule set version %d was asked for and %d returned", ErrNotRebuildable, v, rs.Version)
	}
	return rs, nil
}
