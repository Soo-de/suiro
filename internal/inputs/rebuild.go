package inputs

import (
	"context"
	"errors"
	"fmt"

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
	keptTagKeys := analyzedTagKeys(a)
	for i, sv := range view.Sources {
		sources[i] = sv.Source
		if sv.Source.Kind == model.SourceAWS {
			sources[i].KeptTagKeys = sortedSet(keptTagKeys(sv.Source.ID))
		}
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
	b, err := Assemble(BundleInput{
		Kind:           model.AnalysisBaseline,
		Environment:    a.Environment,
		Sources:        sources,
		Snapshots:      snapshots,
		UsedNamespaces: a.UsedNamespaces,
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

// analyzedTagKeys gives the tag keys a was made with for an aws source, which may no
// longer be those of the profile in force. A record without Sources has them
// only in its profile.
func analyzedTagKeys(a model.Analysis) func(model.SourceID) []string {
	if a.Sources == nil {
		return func(model.SourceID) []string { return a.Profile.KeptTagKeys }
	}
	byID := make(map[model.SourceID][]string, len(a.Sources))
	for _, src := range a.Sources {
		byID[src.ID] = src.KeptTagKeys
	}
	return func(id model.SourceID) []string { return byID[id] }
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
		snap, err := s.loadRead(ctx, ref.Key, ref.Digest)
		if lostRead(err) {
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
