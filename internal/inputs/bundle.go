package inputs

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/version"
)

// BundleInput is what Assemble builds a model.Bundle from.
type BundleInput struct {
	Kind        model.AnalysisKind
	Environment string
	// PullRequest is set iff Kind is pr.
	PullRequest *model.PullRequest
	Sources     []model.Source   // any order
	Snapshots   []model.Snapshot // at most one per source, any order
	// UsedNamespaces holds extra namespaces per git source (the server's
	// fallback); nil in local mode.
	UsedNamespaces map[model.SourceID][]string
	Problems       []model.Problem // found before assembly
	Profile        model.ClusterProfile
	Rules          model.RuleSet
	Before         *model.Analysis
}

// Assemble builds the Bundle of in, fingerprinted under l, in the order
// model.Bundle states, and adds model.ReasonSourceUnread for every source
// that has no snapshot and no input-level problem naming it. It does no I/O,
// reads no clock and leaves in unchanged, so equal input in any list order
// gives an equal Bundle. It errors on input no Bundle can hold: no or
// repeated sources, a source of another environment, a snapshot that does
// not fit the sources or the kind, or an object body it cannot read. Cost
// O(n log n) in the sources, snapshots, objects and problems.
func Assemble(in BundleInput, l model.Limits) (model.Bundle, error) {
	if err := checkKind(in); err != nil {
		return model.Bundle{}, err
	}
	sources, byID, err := sortedSources(in)
	if err != nil {
		return model.Bundle{}, err
	}
	snapshots, read, err := sortedSnapshots(in, byID)
	if err != nil {
		return model.Bundle{}, err
	}
	used, err := usedNamespaces(sources, read, in.UsedNamespaces)
	if err != nil {
		return model.Bundle{}, err
	}
	b := model.Bundle{
		Kind:             in.Kind,
		Environment:      in.Environment,
		Sources:          sources,
		Snapshots:        snapshots,
		UsedNamespaces:   used,
		Problems:         bundleProblems(in.Problems, sources, read),
		Profile:          in.Profile,
		Rules:            in.Rules,
		Before:           in.Before,
		ToolVersion:      version.Version,
		SchemaVersion:    model.SchemaVersion,
		AlgorithmVersion: model.AlgorithmVersion,
	}
	if in.PullRequest != nil {
		pr := *in.PullRequest
		b.PullRequest = &pr
	}
	if b.Fingerprint, err = model.ComputeFingerprint(b, l); err != nil {
		return model.Bundle{}, fmt.Errorf("inputs: bundle fingerprint: %w", err)
	}
	return b, nil
}

func checkKind(in BundleInput) error {
	if in.Kind != model.AnalysisBaseline && in.Kind != model.AnalysisPullRequest {
		return fmt.Errorf("inputs: bundle kind %q is neither %q nor %q", in.Kind, model.AnalysisBaseline, model.AnalysisPullRequest)
	}
	if (in.PullRequest != nil) != (in.Kind == model.AnalysisPullRequest) {
		return fmt.Errorf("inputs: a pull request must be set for kind %q and for no other", model.AnalysisPullRequest)
	}
	return nil
}

// sortedSources returns the sources by ID and indexed by it.
func sortedSources(in BundleInput) ([]model.Source, map[model.SourceID]model.Source, error) {
	if len(in.Sources) == 0 {
		return nil, nil, errors.New("inputs: bundle has no sources")
	}
	byID := make(map[model.SourceID]model.Source, len(in.Sources))
	for _, s := range in.Sources {
		if _, dup := byID[s.ID]; dup {
			return nil, nil, fmt.Errorf("inputs: source %q appears twice", s.ID)
		}
		if s.Environment != in.Environment {
			return nil, nil, fmt.Errorf("inputs: source %q is of environment %q, not %q", s.ID, s.Environment, in.Environment)
		}
		byID[s.ID] = s
	}
	sources := slices.Clone(in.Sources)
	slices.SortFunc(sources, func(a, b model.Source) int { return cmp.Compare(a.ID, b.ID) })
	return sources, byID, nil
}

// sortedSnapshots returns the snapshots by key and indexed by their source.
func sortedSnapshots(in BundleInput, sources map[model.SourceID]model.Source) ([]model.Snapshot, map[model.SourceID]model.Snapshot, error) {
	read := make(map[model.SourceID]model.Snapshot, len(in.Snapshots))
	for _, s := range in.Snapshots {
		id := s.Key.Source
		if _, ok := sources[id]; !ok {
			return nil, nil, fmt.Errorf("inputs: snapshot of unlisted source %q", id)
		}
		if _, dup := read[id]; dup {
			return nil, nil, fmt.Errorf("inputs: two snapshots of source %q", id)
		}
		// A baseline has no pull request, so only the target branch fits.
		if n := s.Key.PullRequest; n != 0 && (in.PullRequest == nil || n != in.PullRequest.Number) {
			return nil, nil, fmt.Errorf("inputs: snapshot of source %q is of pull request %d", id, n)
		}
		read[id] = s
	}
	snapshots := make([]model.Snapshot, len(in.Snapshots))
	copy(snapshots, in.Snapshots)
	// One snapshot per source, so the source orders the keys.
	slices.SortFunc(snapshots, func(a, b model.Snapshot) int { return cmp.Compare(a.Key.Source, b.Key.Source) })
	return snapshots, read, nil
}

// usedNamespaces joins, per git source, the namespaces of its usable
// snapshot's objects with extra's (see model.Bundle.UsedNamespaces); nil
// when no source has one.
func usedNamespaces(sources []model.Source, read map[model.SourceID]model.Snapshot,
	extra map[model.SourceID][]string,
) (map[model.SourceID][]string, error) {
	var used map[model.SourceID][]string
	for _, src := range sources {
		if src.Kind != model.SourceGit {
			continue
		}
		list := slices.Clone(extra[src.ID])
		if s, ok := read[src.ID]; ok && usableRead(s) {
			own, err := objectNamespaces(s)
			if err != nil {
				return nil, err
			}
			list = append(list, own...)
		}
		list = slices.DeleteFunc(list, func(ns string) bool { return ns == "" })
		if list = sortedSet(list); list == nil {
			continue
		}
		if used == nil {
			used = make(map[model.SourceID][]string)
		}
		used[src.ID] = list
	}
	return used, nil
}

// objectNamespaces lists the metadata.namespace of s's Kubernetes objects,
// "" for an object without one.
func objectNamespaces(s model.Snapshot) ([]string, error) {
	out := make([]string, 0, len(s.Objects))
	for _, o := range s.Objects {
		if o.Kind == model.KindExpectation {
			continue
		}
		var body struct {
			Metadata struct {
				Namespace string `json:"namespace"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(o.Body, &body); err != nil {
			return nil, fmt.Errorf("inputs: object %q of source %q: read its namespace: %w", o.Key, s.Key.Source, err)
		}
		out = append(out, body.Metadata.Namespace)
	}
	return out, nil
}

// usableRead reports whether no input-level problem marks s.
func usableRead(s model.Snapshot) bool {
	return !slices.ContainsFunc(s.Problems, isInputLevel)
}

func isInputLevel(p model.Problem) bool {
	return model.LevelOf(p.Reason) == model.LevelInput
}

// bundleProblems is found plus a source-unread for every unread source no
// input-level problem names, ordered by reason and subject; nil when empty.
func bundleProblems(found []model.Problem, sources []model.Source, read map[model.SourceID]model.Snapshot) []model.Problem {
	named := make(map[string]bool, len(found))
	for _, p := range found {
		if isInputLevel(p) {
			named[p.Subject] = true
		}
	}
	out := slices.Clone(found)
	for _, src := range sources {
		if _, ok := read[src.ID]; !ok && !named[string(src.ID)] {
			out = append(out, model.Problem{Reason: model.ReasonSourceUnread, Subject: string(src.ID)})
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, compareProblem)
	return out
}

// compareProblem orders by reason and subject, then by the rest so that the
// order given never shows.
func compareProblem(a, b model.Problem) int {
	return cmp.Or(
		cmp.Compare(a.Reason, b.Reason),
		cmp.Compare(a.Subject, b.Subject),
		compareOrigin(a.Origin, b.Origin),
		cmp.Compare(a.Message, b.Message),
	)
}

// compareOrigin orders a missing origin first, then by its fields.
func compareOrigin(a, b *model.Origin) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return cmp.Or(
		cmp.Compare(a.Source, b.Source),
		cmp.Compare(a.File, b.File),
		cmp.Compare(a.Line, b.Line),
		cmp.Compare(a.Resource, b.Resource),
		cmp.Compare(a.Locator, b.Locator),
	)
}
