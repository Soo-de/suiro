package core

import (
	"context"
	"fmt"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
)

// windowPairs is the most pairs evaluated before their sources are compared
// and judged, unless one source alone has more.
const windowPairs = 1 << 16

// run takes steps 4 to 6 over every computed pair and hands each source that
// has a path or a change to emit, in key order: its paths, empty for a source
// only the before side has, and its changes, both in path order. paths is valid
// only during the call. before is empty and c nil when no before side is
// compared, and g is left ready to close.
//
// Pairs are evaluated in parallel, a window of whole sources at a time, and
// only one window of paths and one source of before are held; which pairs are cut
// off does not depend on scheduling. run returns one problem per limit reached, or
// the error of ctx once it is done, of reading before or of emit. Beyond the
// pairs' own cost (see spans) and those of comparer.source, judging.visit and emit
// it is O(endpoints² + paths on both sides).
func (p *prepared) run(
	ctx context.Context, limits model.Limits, before beforeRows, c *comparer, g *judging,
	emit func(source model.EndpointKey, paths []model.Path, changes []model.Change) error,
) ([]sourced, error) {
	pairs := p.computedPairs()
	cut, over, err := p.plan(ctx, pairs, limits)
	if err != nil {
		return nil, err
	}
	w := walk{before: before, comparer: c, judging: g, emit: emit}
	mostRanges := 0
	for len(pairs) > 0 {
		n := wholeSources(pairs, windowPairs)
		ranges, err := p.window(ctx, pairs[:n], cut[:n], limits, &w)
		if err != nil {
			return nil, err
		}
		mostRanges = max(mostRanges, ranges)
		pairs, cut = pairs[n:], cut[n:]
	}
	if err := w.finish(ctx); err != nil {
		return nil, err
	}
	return limitProblems(limits, p.needs, mostRanges, over), nil
}

// wholeSources is the length of the longest prefix of pairs that is within
// limit and ends with a source's last pair, or else of the first source's.
func wholeSources(pairs []pair, limit int) int {
	if len(pairs) <= limit {
		return len(pairs)
	}
	n := limit
	for n > 0 && pairs[n-1].source == pairs[n].source {
		n--
	}
	if n == 0 {
		return firstSource(pairs)
	}
	return n
}

// firstSource is the number of leading pairs that share a source.
func firstSource(pairs []pair) int {
	n := 1
	for n < len(pairs) && pairs[n].source == pairs[0].source {
		n++
	}
	return n
}

// window evaluates pairs, which are those of whole sources, hands each source
// to w and returns the most port ranges one of them needed.
func (p *prepared) window(ctx context.Context, pairs []pair, cut []bool, limits model.Limits, w *walk) (int, error) {
	results := make([][]model.Path, len(pairs))
	ranges := make([]int, len(pairs))
	err := parallel(ctx, len(pairs), func(i int) {
		s, d := p.nodes[pairs[i].source], p.nodes[pairs[i].destination]
		if !cut[i] {
			results[i] = p.evaluatePair(s, d)
			ranges[i] = len(results[i])
		}
		if cut[i] || ranges[i] > limits.PortRangesPerPair {
			results[i] = p.cutOffPaths(s, d)
		}
	})
	if err != nil {
		return 0, err
	}
	mostRanges := 0
	for _, n := range ranges {
		mostRanges = max(mostRanges, n)
	}
	var paths []model.Path // of one source, reused
	for len(pairs) > 0 {
		n := firstSource(pairs)
		paths = paths[:0]
		for _, r := range results[:n] {
			paths = append(paths, r...)
		}
		if err := w.source(ctx, p.nodes[pairs[0].source].Key, paths); err != nil {
			return 0, err
		}
		pairs, results = pairs[n:], results[n:]
	}
	return mostRanges, nil
}

// beforeRows are the packed paths of the before side's sources still to come, in
// ascending order.
type beforeRows struct {
	dictionary *pathset.Dictionary
	packets    []model.PathPacket
}

// next is the first source still to come; ok is false when none is left.
func (b *beforeRows) next() (source model.EndpointKey, ok bool) {
	if len(b.packets) == 0 {
		return "", false
	}
	return b.packets[0].Source, true
}

// take unpacks the paths of source if it is the next one, else returns none.
func (b *beforeRows) take(source model.EndpointKey) ([]model.Path, error) {
	if next, ok := b.next(); !ok || next != source {
		return nil, nil
	}
	paths, err := b.dictionary.ReadPaths(b.packets[0])
	b.packets = b.packets[1:]
	return paths, err
}

// walk compares, judges and emits the sources of both sides in key order.
type walk struct {
	before   beforeRows
	comparer *comparer
	judging  *judging
	emit     func(model.EndpointKey, []model.Path, []model.Change) error
}

// source takes the source keyed key with its after paths, and first every
// source sorting before it that only the before side has.
func (w *walk) source(ctx context.Context, key model.EndpointKey, after []model.Path) error {
	for {
		gone, ok := w.before.next()
		if !ok || gone >= key {
			break
		}
		if err := w.next(ctx, gone, nil); err != nil {
			return err
		}
	}
	return w.next(ctx, key, after)
}

// finish takes the sources that are left, which only the before side has.
func (w *walk) finish(ctx context.Context) error {
	for {
		gone, ok := w.before.next()
		if !ok {
			return nil
		}
		if err := w.next(ctx, gone, nil); err != nil {
			return err
		}
	}
}

func (w *walk) next(ctx context.Context, key model.EndpointKey, after []model.Path) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	before, err := w.before.take(key)
	if err != nil {
		return fmt.Errorf("before side: %w", err)
	}
	// A packet of the before side may hold changes only.
	if len(before) == 0 && len(after) == 0 {
		return nil
	}
	rows := sourceRows{source: key, before: before, after: after}
	if w.comparer != nil {
		rows.changes = w.comparer.source(rows.before, after)
	}
	w.judging.visit(rows)
	if len(after) == 0 && len(rows.changes) == 0 {
		return nil
	}
	return w.emit(key, after, rows.changes)
}
