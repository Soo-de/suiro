package collector

import (
	"cmp"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// SortProblems puts ps in canonical order, in place, and returns nil for an
// empty list, as problems arrive over gRPC.
func SortProblems(ps []model.Problem) []model.Problem {
	if len(ps) == 0 {
		return nil
	}
	slices.SortStableFunc(ps, compareProblem)
	return ps
}

// compareProblem is the canonical order of problems (see model's package
// comment). model keeps its copy unexported; a drift here changes only list
// order, never the digest, which sorts by itself.
func compareProblem(a, b model.Problem) int {
	return cmp.Or(
		cmp.Compare(a.Reason, b.Reason),
		cmp.Compare(a.Subject, b.Subject),
		compareOrigin(a.Origin, b.Origin),
		cmp.Compare(a.Message, b.Message),
	)
}

// compareOrigin orders a missing origin first, then by Source, File, Line,
// Resource and Locator.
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
