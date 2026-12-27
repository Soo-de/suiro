package core

import (
	"cmp"
	"iter"
	"slices"

	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
)

// comparer takes step 5: the Changes between the before and the after half (see
// model.Change), one source at a time. It reads only the stored summaries and
// builds address sets on space, so it never runs beside a step that reads
// space. Aligning costs O(before classes × after classes) set operations once
// per endpoint.
type comparer struct {
	space         sets.Space
	before, after map[model.EndpointKey][]model.PlacementClass
	// parts caches align per endpoint.
	parts map[model.EndpointKey][]part
}

func newComparer(space sets.Space, before, after []model.Endpoint) *comparer {
	return &comparer{
		space:  space,
		before: classesByKey(before),
		after:  classesByKey(after),
		parts:  make(map[model.EndpointKey][]part),
	}
}

// source returns the Changes of one source in path order, nil when nothing
// changed, and hands each pair to verdicts, from the paths each half has of it,
// none included. Both are sorted and partition each pair's ports. It costs, for
// every pair, O((paths on both sides) × source parts × destination parts).
func (c *comparer) source(before, after []model.Path, verdicts *verdictList) []model.Change {
	var changes []model.Change
	for b, a := range pairsOf(before, after) {
		pieces := cut(b, a)
		verdicts.pair(destinationOf(b, a), b, pieces)
		changes = append(changes, c.pair(b, a, pieces)...)
	}
	slices.SortFunc(changes, func(a, b model.Change) int { return comparePathKey(a.Key, b.Key) })
	return changes
}

// pairsOf yields the paths each half has of every pair of one source, in pair
// order; a half without the pair yields none.
func pairsOf(before, after []model.Path) iter.Seq2[[]model.Path, []model.Path] {
	return func(yield func([]model.Path, []model.Path) bool) {
		before, after := before, after
		for len(before) > 0 || len(after) > 0 {
			// Take the earlier pair; both when equal.
			order := 0
			switch {
			case len(after) == 0:
				order = -1
			case len(before) == 0:
				order = 1
			default:
				order = cmp.Compare(before[0].Key.Destination, after[0].Key.Destination)
			}
			var b, a []model.Path
			if order <= 0 {
				b, before = pairRun(before)
			}
			if order >= 0 {
				a, after = pairRun(after)
			}
			if !yield(b, a) {
				return
			}
		}
	}
}

// destinationOf is the destination of a pair that at least one half has.
func destinationOf(before, after []model.Path) model.EndpointKey {
	if len(before) == 0 {
		return after[0].Key.Destination
	}
	return before[0].Key.Destination
}

// pairRun splits the leading run of paths of one pair off paths.
func pairRun(paths []model.Path) (run, rest []model.Path) {
	n := 1
	for n < len(paths) && paths[n].Key.Source == paths[0].Key.Source && paths[n].Key.Destination == paths[0].Key.Destination {
		n++
	}
	return paths[:n], paths[n:]
}

func classesByKey(endpoints []model.Endpoint) map[model.EndpointKey][]model.PlacementClass {
	m := make(map[model.EndpointKey][]model.PlacementClass, len(endpoints))
	for _, e := range endpoints {
		m[e.Key] = e.Classes
	}
	return m
}

func (c *comparer) align(k model.EndpointKey) []part {
	if p, ok := c.parts[k]; ok {
		return p
	}
	p := align(c.space, c.before[k], c.after[k])
	c.parts[k] = p
	return p
}

// half is one half of a pair: its paths and where each class pair's outcome
// sits in Path.Outcomes. A half without paths has none and counts as Block.
type half struct {
	paths    []model.Path
	at, twin [][]int
}

func newHalf(paths []model.Path, source, destination []model.PlacementClass) half {
	s := half{paths: paths}
	if len(paths) > 0 {
		s.at, s.twin = pairIndexes(source, destination, paths[0].SameNode)
	}
	return s
}

// outcome is the outcome of the class pair of classes i and j in p, and
// false when the half has no such class pair.
func (s half) outcome(p *model.Path, i, j int, sameNode bool) (byte, bool) {
	if p == nil || i < 0 || j < 0 {
		return 0, false
	}
	k := s.at[i][j]
	if sameNode {
		if k = s.twin[i][j]; k < 0 {
			return 0, false
		}
	}
	return outcomeAt(*p, k), true
}

// piece is one port range of a pair with the path of each half that covers it.
type piece struct {
	before, after *model.Path
	ports         model.PortRange
}

// change is the piece as a Change with only Key, Before and After.
func (p piece) change() model.Change {
	var c model.Change
	if p.before != nil {
		c.Key, c.Before = p.before.Key, p.before.Verdict
	}
	if p.after != nil {
		c.Key, c.After = p.after.Key, p.after.Verdict
	}
	c.Key.Ports = p.ports
	return c
}

// cut splits the ports of a pair where either half's paths end.
func cut(before, after []model.Path) []piece {
	var out []piece
	switch {
	case len(after) == 0:
		for i := range before {
			out = append(out, piece{before: &before[i], ports: before[i].Key.Ports})
		}
		return out
	case len(before) == 0:
		for i := range after {
			out = append(out, piece{after: &after[i], ports: after[i].Key.Ports})
		}
		return out
	}
	i, j := 0, 0
	for i < len(before) && j < len(after) {
		b, a := before[i].Key.Ports, after[j].Key.Ports
		if b.Protocol != a.Protocol {
			// Both sides partition tcp then udp, so this does not happen.
			if b.Protocol < a.Protocol {
				i++
			} else {
				j++
			}
			continue
		}
		out = append(out, piece{&before[i], &after[j], model.PortRange{
			Protocol: b.Protocol, From: max(b.From, a.From), To: min(b.To, a.To),
		}})
		switch {
		case b.To < a.To:
			i++
		case b.To > a.To:
			j++
		default:
			i++
			j++
		}
	}
	return out
}

// pair returns the Changes of one source/destination pair from the pieces cut
// of its two halves; bg or ag is empty when that half does not compute it.
func (c *comparer) pair(bg, ag []model.Path, pieces []piece) []model.Change {
	k := bg
	if len(k) == 0 {
		k = ag
	}
	source, destination := k[0].Key.Source, k[0].Key.Destination
	sources, destinations := c.align(source), c.align(destination)
	b := newHalf(bg, c.before[source], c.before[destination])
	a := newHalf(ag, c.after[source], c.after[destination])
	var out []model.Change
	for _, pc := range pieces {
		// Built here and not with pc.change, which copies the paths' whole key:
		// this runs for every piece.
		ch := model.Change{Key: model.PathKey{Source: source, Destination: destination, Ports: pc.ports}}
		if pc.before != nil {
			ch.Before = pc.before.Verdict
		}
		if pc.after != nil {
			ch.After = pc.after.Verdict
		}
		c.fill(&ch, pc, sources, destinations, b, a)
		if len(ch.Opened)+len(ch.Closed)+len(ch.PossiblyOpened)+len(ch.PossiblyClosed)+len(ch.Undetermined) == 0 {
			continue
		}
		for _, l := range [...][]model.ClassPair{ch.Opened, ch.Closed, ch.PossiblyOpened, ch.PossiblyClosed, ch.Undetermined} {
			slices.SortFunc(l, comparePair)
		}
		out = append(out, ch)
	}
	return out
}

// fill files every aligned class pair of one piece into ch's lists.
func (c *comparer) fill(ch *model.Change, pc piece, sources, destinations []part, b, a half) {
	for _, sp := range sources {
		for _, dp := range destinations {
			for _, sameNode := range [...]bool{false, true} {
				bo, bok := b.outcome(pc.before, sp.before, dp.before, sameNode)
				ao, aok := a.outcome(pc.after, sp.after, dp.after, sameNode)
				if !bok && !aok {
					continue
				}
				if !bok {
					bo = letterBlock
				}
				if !aok {
					ao = letterBlock
				}
				if bo == ao && bo != letterUndetermined {
					continue
				}
				file(ch, model.ClassPair{
					Source:      cloneClass(sp.class),
					Destination: cloneClass(dp.class),
					SameNode:    sameNode,
				}, bo, ao)
			}
		}
	}
}

func cloneClass(c model.PlacementClass) model.PlacementClass {
	c.Addresses = slices.Clone(c.Addresses)
	c.SecurityGroups = slices.Clone(c.SecurityGroups)
	return c
}

// file puts pair into the list its before and after outcomes call for, or
// into none when both pass or both block.
func file(c *model.Change, pair model.ClassPair, before, after byte) {
	switch [2]byte{before, after} {
	case [2]byte{letterBlock, letterPass}:
		c.Opened = append(c.Opened, pair)
	case [2]byte{letterPass, letterBlock}:
		c.Closed = append(c.Closed, pair)
	case [2]byte{letterBlock, letterUndetermined}, [2]byte{letterUndetermined, letterPass}:
		c.PossiblyOpened = append(c.PossiblyOpened, pair)
	case [2]byte{letterPass, letterUndetermined}, [2]byte{letterUndetermined, letterBlock}:
		c.PossiblyClosed = append(c.PossiblyClosed, pair)
	case [2]byte{letterUndetermined, letterUndetermined}:
		c.Undetermined = append(c.Undetermined, pair)
	}
}

// outcomeAt is the outcome of the class pair at index i of p.
func outcomeAt(p model.Path, i int) byte {
	if p.Outcomes != "" {
		return p.Outcomes[i]
	}
	switch p.Verdict {
	case model.Allow:
		return letterPass
	case model.Deny:
		return letterBlock
	}
	return letterUndetermined
}

// pairIndexes returns, for source class i and destination class j, the
// index of their class pair in a path's Outcomes (at) and of their SameNode
// pair (twin, -1 when they do not share NodeGroup and Subnet or sameNode is
// not set), in pair order (see model.Path).
func pairIndexes(source, destination []model.PlacementClass, sameNode bool) (at, twin [][]int) {
	at, twin = make([][]int, len(source)), make([][]int, len(source))
	k := 0
	for i, s := range source {
		at[i], twin[i] = make([]int, len(destination)), make([]int, len(destination))
		for j, d := range destination {
			at[i][j] = k
			k++
			twin[i][j] = -1
			if sameNode && s.NodeGroup == d.NodeGroup && s.Subnet == d.Subnet {
				twin[i][j] = k
				k++
			}
		}
	}
	return at, twin
}

// part is one aligned piece of an endpoint's classes: the index of its class
// on each half (-1 on the half that lacks it) and the class as listed.
type part struct {
	before, after int
	class         model.PlacementClass
}

type location struct{ nodeGroup, subnet string }

func locationOf(c model.PlacementClass) location { return location{c.NodeGroup, c.Subnet} }

// align aligns the classes of one endpoint on the two sides as model.Change
// describes. Each class is in at most one whole part, or in one part per
// overlap with a class of the other half plus a part for what no overlap
// covers. O(before classes × after classes) set operations per location,
// since every class of one half is intersected with every class of the
// other at the same location.
func align(space sets.Space, before, after []model.PlacementClass) []part {
	var out []part
	usedB, usedA := make([]bool, len(before)), make([]bool, len(after))
	whole := func(bi, ai int) {
		usedB[bi], usedA[ai] = true, true
		out = append(out, part{bi, ai, after[ai]})
	}

	// Cluster and Unknown classes align by name, whole.
	for bi, b := range before {
		if b.Name != model.ClassCluster && b.Name != model.ClassUnknown {
			continue
		}
		for ai, a := range after {
			if !usedA[ai] && a.Name == b.Name {
				whole(bi, ai)
				break
			}
		}
	}
	special := func(c model.PlacementClass) bool {
		return c.Name == model.ClassCluster || c.Name == model.ClassUnknown
	}

	// Classes without addresses align whole by location.
	bare := make(map[location][]int)
	for ai, a := range after {
		if !usedA[ai] && !special(a) && len(a.Addresses) == 0 {
			bare[locationOf(a)] = append(bare[locationOf(a)], ai)
		}
	}
	for bi, b := range before {
		if usedB[bi] || special(b) || len(b.Addresses) != 0 {
			continue
		}
		if q := bare[locationOf(b)]; len(q) > 0 {
			whole(bi, q[0])
			bare[locationOf(b)] = q[1:]
		}
	}

	// The rest meet by location and address overlap.
	byLocation := make(map[location][]int)
	setA := make(map[int]sets.AddrSet)
	for ai, a := range after {
		if !usedA[ai] && !special(a) && len(a.Addresses) != 0 {
			byLocation[locationOf(a)] = append(byLocation[locationOf(a)], ai)
			setA[ai] = space.Addrs(a.Addresses...)
		}
	}
	takenB, takenA := make(map[int]sets.AddrSet), make(map[int]sets.AddrSet)
	setB := make(map[int]sets.AddrSet)
	for bi, b := range before {
		if usedB[bi] || special(b) || len(b.Addresses) == 0 {
			continue
		}
		setB[bi] = space.Addrs(b.Addresses...)
		for _, ai := range byLocation[locationOf(b)] {
			shared := setB[bi].Intersect(setA[ai])
			if shared.IsEmpty() {
				continue
			}
			class := cloneClass(after[ai])
			class.Addresses = slices.Clone(shared.Prefixes())
			out = append(out, part{bi, ai, class})
			takenB[bi] = unionOf(takenB[bi], shared)
			takenA[ai] = unionOf(takenA[ai], shared)
		}
	}

	// What no overlap took is a placement removed or added.
	for bi, b := range before {
		if !usedB[bi] {
			out = append(out, rest(b, bi, -1, setB[bi], takenB[bi]))
		}
	}
	for ai, a := range after {
		if !usedA[ai] {
			out = append(out, rest(a, -1, ai, setA[ai], takenA[ai]))
		}
	}
	return slices.DeleteFunc(out, func(p part) bool { return p.before < 0 && p.after < 0 })
}

func unionOf(a, b sets.AddrSet) sets.AddrSet {
	if a == nil {
		return b
	}
	return a.Union(b)
}

// rest is the part of class that no overlap took, listed as the class
// itself when nothing was taken. Its indexes are both -1 (dropped by align)
// when nothing is left.
func rest(class model.PlacementClass, bi, ai int, all, taken sets.AddrSet) part {
	if taken == nil {
		return part{bi, ai, class}
	}
	left := all.Diff(taken)
	if left.IsEmpty() {
		return part{-1, -1, class}
	}
	class = cloneClass(class)
	class.Addresses = slices.Clone(left.Prefixes())
	return part{bi, ai, class}
}
