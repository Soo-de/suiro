package inputs

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// maxFallbackHops is the most analyses fallbackNamespaces reads, the first
// included.
const maxFallbackHops = 16

// usableNamespaces returns the namespaces of s's objects, sorted, without
// repeats and without "", nil when none, and whether s is usable: no problem
// of input level. An unusable s gives (nil, false, nil).
func usableNamespaces(s model.Snapshot) ([]string, bool, error) {
	if slices.ContainsFunc(s.Problems, isInputLevel) {
		return nil, false, nil
	}
	list, err := objectNamespaces(s)
	if err != nil {
		return nil, false, err
	}
	list = slices.DeleteFunc(list, func(ns string) bool { return ns == "" })
	return sortedSet(list), true, nil
}

// fallbackNamespaces finds, for each source in need, the namespaces of its
// newest usable input along the Before links (beforeID: Base, else the
// analysis a before-outdated problem names) from first (the analysis the
// current Bundle is compared with). A source counts as resolved by a usable
// input even when that has no namespaced object. The result holds only
// resolved sources; the walk stops when need is empty, at an analysis with no
// Before, after maxFallbackHops analyses, or at a missing analysis. Cost: one
// Analysis read per hop and one Snapshot read per needed input of it.
func (s *Service) fallbackNamespaces(ctx context.Context, first model.Analysis, need []model.SourceID) (map[model.SourceID][]string, error) {
	want := make(map[model.SourceID]bool, len(need))
	for _, id := range need {
		want[id] = true
	}
	found := make(map[model.SourceID][]string)
	a := first
	for hop := 1; len(want) > 0; hop++ {
		for _, ref := range a.Inputs {
			id := ref.Key.Source
			if ref.Key.PullRequest != 0 || !want[id] {
				continue
			}
			snap, err := s.readStore.Snapshot(ctx, ref.Key, ref.Digest)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			list, usable, err := usableNamespaces(snap)
			if err != nil {
				return nil, fmt.Errorf("inputs: fallback namespaces from analysis %d: %w", a.ID, err)
			}
			if usable {
				found[id] = list
				delete(want, id)
			}
		}
		before := beforeID(a)
		if len(want) == 0 || before == 0 || hop >= maxFallbackHops {
			break
		}
		next, err := s.analyses.Analysis(ctx, before)
		if errors.Is(err, store.ErrNotFound) {
			break
		}
		if err != nil {
			return nil, err
		}
		a = next
	}
	return found, nil
}
