package inputs

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
)

// priorBaseline is the baseline a new result is recorded against.
type priorBaseline struct {
	// analysis is nil when no baseline is in force.
	analysis *model.Analysis
	// opaque says that its document cannot be read, so that only its ID holds.
	opaque bool
}

// recordChanges gives a, about to be saved, what only inputs knows of it: the
// sources of b and its Transition from prior. A comparison that fails is logged
// and recorded as model.Transition.Incomparable. It errors when ctx is done or a
// source cannot be digested, and a must then not be saved.
func (s *Service) recordChanges(ctx context.Context, b model.Bundle, prior priorBaseline, a *model.Analysis) error {
	sources, err := analyzedSources(b.Sources)
	if err != nil {
		return err
	}
	a.Sources = sources
	before, failed := prior.analysis, a.Status == model.AnalysisFailed
	switch {
	case before == nil:
		a.Transition = &model.Transition{}
	case prior.opaque:
		a.Transition = &model.Transition{
			From: before.ID, Causes: []model.Cause{{Kind: model.CauseUnknown}}, Incomparable: !failed,
		}
	case failed:
		a.Transition = &model.Transition{From: before.ID, Causes: causes(*before, *a)}
	default:
		// The analyzer has one only when it compared before.
		if a.Transition == nil {
			t, err := core.VerdictChanges(ctx, *before, *a)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				s.log.Warn("comparing with the baseline failed", "environment", b.Environment, "before", before.ID, "err", err)
				t = &model.Transition{From: before.ID, Incomparable: true}
			}
			a.Transition = t
		}
		a.Transition.Causes = causes(*before, *a)
	}
	return nil
}

// analyzedSources returns what a result keeps of sources, in their order; nil
// for nil, which registrationCauses reads as not recorded.
func analyzedSources(sources []model.Source) ([]model.AnalyzedSource, error) {
	if sources == nil {
		return nil, nil
	}
	out := make([]model.AnalyzedSource, len(sources))
	for i, src := range sources {
		var err error
		if out[i], err = model.NewAnalyzedSource(src); err != nil {
			return nil, fmt.Errorf("inputs: source %q: %w", src.ID, err)
		}
	}
	return out, nil
}

// causes lists every input found to differ between two results of one
// environment, sorted by kind, then subject; nil when none.
func causes(before, after model.Analysis) []model.Cause {
	out := slices.Concat(commitCauses(before.Inputs, after.Inputs), sourceCauses(before.Problems, after.Problems))
	registrations, keptTagKeys := registrationCauses(before.Sources, after.Sources)
	out = append(out, registrations...)

	settings := func(subject, from, to string) {
		out = append(out, model.Cause{Kind: model.CauseSettings, Subject: subject, Before: from, After: to})
	}
	if before.Limits != after.Limits {
		settings("limits", "", "")
	}
	if keptTagKeys || adminProfilesDiffer(before.Profile, after.Profile) {
		settings("profile", "", "")
	}
	if before.RuleSetVersion != after.RuleSetVersion {
		settings("rules", strconv.FormatInt(before.RuleSetVersion, 10), strconv.FormatInt(after.RuleSetVersion, 10))
	}
	if before.SchemaVersion != after.SchemaVersion || before.AlgorithmVersion != after.AlgorithmVersion {
		out = append(out, model.Cause{Kind: model.CauseVersion, Before: before.ToolVersion, After: after.ToolVersion})
	}

	slices.SortStableFunc(out, func(a, b model.Cause) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Subject, b.Subject))
	})
	// One source can be read under several keys.
	out = slices.CompactFunc(out, func(a, b model.Cause) bool { return a.Kind == b.Kind && a.Subject == b.Subject })
	if len(out) == 0 {
		return nil
	}
	return out
}

// commitCauses names the sources whose content differs under a read both sides
// used.
func commitCauses(before, after []model.SnapshotRef) []model.Cause {
	old := make(map[model.ReadKey]model.SnapshotRef, len(before))
	for _, ref := range before {
		old[ref.Key] = ref
	}
	var out []model.Cause
	for _, ref := range after {
		if was, ok := old[ref.Key]; ok && was.Digest != ref.Digest {
			out = append(out, model.Cause{
				Kind: model.CauseCommit, Subject: string(ref.Key.Source), Before: was.Revision, After: ref.Revision,
			})
		}
	}
	return out
}

// sourceCauses names the sources whose read problems differ.
func sourceCauses(before, after []model.Problem) []model.Cause {
	was, is := readProblems(before), readProblems(after)
	var out []model.Cause
	add := func(subject string) {
		if was[subject] != is[subject] {
			out = append(out, model.Cause{Kind: model.CauseSource, Subject: subject, Before: was[subject], After: is[subject]})
		}
	}
	for subject := range was {
		add(subject)
	}
	for subject := range is {
		if _, seen := was[subject]; !seen {
			add(subject)
		}
	}
	return out
}

// readProblems joins, by source, the codes that say its read is missing, old or
// refused.
func readProblems(ps []model.Problem) map[string]string {
	codes := make(map[string][]string)
	for _, p := range ps {
		switch p.Reason {
		case model.ReasonSourceUnread, model.ReasonSourceStale,
			model.ReasonAWSReadStale, model.ReasonClusterReadStale,
			model.ReasonContractVersionUnknown, model.ReasonDigestMismatch:
			codes[p.Subject] = append(codes[p.Subject], string(p.Reason))
		}
	}
	joined := make(map[string]string, len(codes))
	for subject, list := range codes {
		joined[subject] = strings.Join(sortedSet(list), ",")
	}
	return joined
}

// registrationCauses names the sources registered, removed or redefined, and
// reports apart whether a kept source's KeptTagKeys differ, which come from the
// profile. It derives nothing when a side did not record its sources.
func registrationCauses(before, after []model.AnalyzedSource) (out []model.Cause, keptTagKeys bool) {
	if before == nil || after == nil {
		return nil, false
	}
	removed := make(map[model.SourceID]model.AnalyzedSource, len(before))
	for _, src := range before {
		removed[src.ID] = src
	}
	changed := func(id model.SourceID) {
		out = append(out, model.Cause{Kind: model.CauseRegistration, Subject: string(id)})
	}
	for _, src := range after {
		was, ok := removed[src.ID]
		if !ok {
			changed(src.ID)
			continue
		}
		delete(removed, src.ID)
		keptTagKeys = keptTagKeys || !slices.Equal(was.KeptTagKeys, src.KeptTagKeys)
		if was.Definition != src.Definition {
			changed(src.ID)
		}
	}
	for id := range removed {
		changed(id)
	}
	return out, keptTagKeys
}

// adminProfilesDiffer compares what the admin entered of two profiles. A field
// either side read from AWS is left out of both: a failed record holds the admin
// profile alone, a finished analysis the merged one.
func adminProfilesDiffer(before, after model.ClusterProfile) bool {
	entered := func(field string) bool {
		return before.Sources[field] != model.ProfileFromAWS && after.Sources[field] != model.ProfileFromAWS
	}
	was, errWas := adminPart(before, entered)
	is, errIs := adminPart(after, entered)
	return errWas != nil || errIs != nil || !sameJSON(was, is)
}

// sameJSON compares a and b as a stored document would hold them, where a nil
// and an empty omitempty list are alike. What cannot be encoded counts as
// different.
func sameJSON(a, b any) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && bytes.Equal(x, y)
}
