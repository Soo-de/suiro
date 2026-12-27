package core

import (
	"context"
	"fmt"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
)

// VerdictChanges returns what Analyze would set in Transition: From, Added and
// Verdicts. Added are the endpoints only after has, ascending, nil when none.
// Verdicts holds, packed as Changes with only Key, Before and After, every port
// range whose verdict differs between the two results, except paths with an
// added endpoint, neighbouring ranges with the same pair of verdicts joined; the
// zero PathSet when none does. Unlike Analysis changes it also lists a
// difference that comes only from a placement added or removed. before may come
// from another version of the analysis; after must be a result of this build's
// Analyze, whose ports partition and whose sources ascend, which is not checked
// again. It errors, returning nil, when before fails pathset.ValidateBefore,
// when after's paths cannot be read or ctx is done.
// Cost: unpacking before twice and after once, one source at a time.
func VerdictChanges(ctx context.Context, before, after model.Analysis) (*model.Transition, error) {
	fail := func(err error) (*model.Transition, error) {
		return nil, fmt.Errorf("core: verdict changes: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	old, err := pathset.ValidateBefore(before)
	if err != nil {
		return fail(fmt.Errorf("before side: %w", err))
	}
	current, err := pathset.Open(after.Paths.Format, after.Paths.Dictionary)
	if err != nil {
		return fail(fmt.Errorf("after side: %w", err))
	}
	out := newVerdictList(before, after)
	w := walk{
		before: beforeRows{dictionary: old, packets: before.Paths.Packets},
		visit: func(source model.EndpointKey, before, after []model.Path) error {
			out.start(source)
			for b, a := range pairsOf(before, after) {
				out.pair(destinationOf(b, a), b, cut(b, a))
			}
			return out.pack(source)
		},
	}
	err = current.Walk(after.Paths.Packets, func(source model.EndpointKey, paths []model.Path, _ []model.Change) error {
		return w.source(ctx, source, paths)
	})
	if err != nil {
		return fail(err)
	}
	if err := w.finish(ctx); err != nil {
		return fail(err)
	}
	transition, err := out.transition()
	if err != nil {
		return fail(err)
	}
	// ctx may have ended with no source left to notice it.
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	return transition, nil
}

// appendVerdicts appends to out the pieces whose verdict differs, in the order
// given, which must be PathKey order. A piece that continues the last entry
// with the same two verdicts extends it. Cost O(pieces).
func appendVerdicts(out []model.Change, pieces []piece) []model.Change {
	for _, p := range pieces {
		// Decided before the Change is built: most pieces are equal, and it is
		// large. A side without the path always differs.
		if p.before != nil && p.after != nil && p.before.Verdict == p.after.Verdict {
			continue
		}
		c := p.change()
		if n := len(out); n > 0 && continues(out[n-1], c) {
			out[n-1].Key.Ports.To = c.Key.Ports.To
			continue
		}
		out = append(out, c)
	}
	return out
}

// continues reports whether next starts right after last and says the same.
func continues(last, next model.Change) bool {
	a, b := last.Key, next.Key
	return a.Source == b.Source && a.Destination == b.Destination && a.Ports.Protocol == b.Ports.Protocol &&
		last.Before == next.Before && last.After == next.After &&
		// In int: 65535 + 1 wraps in the port's own type.
		int(a.Ports.To)+1 == int(b.Ports.From)
}

// verdictList gathers what a Transition lists, one source at a time: start,
// pair for each of the source's pairs, then pack. It opens its pathset.Writer at
// the first entry, so without any it costs nothing and the set is zero.
type verdictList struct {
	before model.AnalysisID
	// after is the result the entries lead to; it names the set.
	after model.Analysis
	// known are the before side's endpoints.
	known     map[model.EndpointKey]bool
	newSource bool           // the source under way is not in known
	entries   []model.Change // of one source, reused
	w         *pathset.Writer
}

func newVerdictList(before, after model.Analysis) *verdictList {
	known := make(map[model.EndpointKey]bool, len(before.Endpoints))
	for _, e := range before.Endpoints {
		known[e.Key] = true
	}
	return &verdictList{before: before.ID, after: after, known: known}
}

func (v *verdictList) start(source model.EndpointKey) {
	v.newSource = !v.known[source]
	v.entries = v.entries[:0]
}

// pair adds the pieces of one pair whose verdict differs; before are the before
// side's paths of the pair. A pair with an added endpoint adds none: it had no
// path before.
func (v *verdictList) pair(destination model.EndpointKey, before []model.Path, pieces []piece) {
	// The destination is looked up only for a pair the before side lacks.
	if len(before) == 0 && (v.newSource || !v.known[destination]) {
		return
	}
	v.entries = appendVerdicts(v.entries, pieces)
}

// pack packs the entries of the source under way, none included.
func (v *verdictList) pack(source model.EndpointKey) error {
	if len(v.entries) == 0 {
		return nil
	}
	if v.w == nil {
		v.w = pathset.NewWriter(v.after)
	}
	return v.w.Add(source, nil, v.entries)
}

func (v *verdictList) transition() (*model.Transition, error) {
	out := &model.Transition{From: v.before}
	for _, e := range v.after.Endpoints {
		if !v.known[e.Key] {
			out.Added = append(out.Added, e.Key)
		}
	}
	if v.w == nil {
		return out, nil
	}
	set, err := v.w.Finish()
	if err != nil {
		return nil, err
	}
	out.Verdicts = set
	return out, nil
}
