package model

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
)

// RowCheck checks the paths and changes of an analysis, one source at a time,
// against its endpoints. It is not safe for concurrent use.
type RowCheck struct {
	classes map[EndpointKey][]PlacementClass
}

// NewRowCheck returns a check against endpoints, whose class lists it shares.
func NewRowCheck(endpoints []Endpoint) *RowCheck {
	c := &RowCheck{classes: make(map[EndpointKey][]PlacementClass, len(endpoints))}
	for _, e := range endpoints {
		c.classes[e.Key] = e.Classes
	}
	return c
}

// Source reports the first broken invariant of all the rows of one source, or
// nil: both lists hold that source only and are strictly in PathKey order, both
// ends of every path are among the endpoints, every path's Outcomes is empty or
// has one letter per class pair, not all the same, and agrees with its Verdict
// and Reasons as Verdict defines, and every list in a row is in canonical order.
// An error names the source and the row's index in its list. The order of the
// sources is the caller's to check. Cost: linear in the rows, plus one class
// count per run of paths between one pair of endpoints.
func (c *RowCheck) Source(paths []Path, changes []Change) error {
	var source EndpointKey
	switch {
	case len(paths) > 0:
		source = paths[0].Key.Source
	case len(changes) > 0:
		source = changes[0].Key.Source
	default:
		return nil
	}
	return within(c.source(source, paths, changes), "model: source %q", source)
}

func (c *RowCheck) source(source EndpointKey, paths []Path, changes []Change) error {
	err := errors.Join(
		ascending("paths", paths, comparePath),
		ascending("changes", changes, compareChange),
	)
	if err != nil {
		return err
	}
	if err := c.paths(source, paths); err != nil {
		return err
	}
	return each("changes", changes, func(x Change) error {
		if x.Key.Source != source {
			return fmt.Errorf("of another source, %q", x.Key.Source)
		}
		return checkChangeLists(x)
	})
}

// paths checks every path of source against the classes of its endpoints.
func (c *RowCheck) paths(source EndpointKey, paths []Path) error {
	classes, hasSource := c.classes[source]
	// Paths of one pair of endpoints are adjacent, so the last count is reused
	// until the destination or SameNode changes.
	n := 0
	for i := range paths {
		p := &paths[i]
		if p.Key.Source != source {
			return fmt.Errorf("paths[%d] (%s): of another source", i, p.Key)
		}
		if i == 0 || p.Key.Destination != paths[i-1].Key.Destination || p.SameNode != paths[i-1].SameNode {
			destination, hasDestination := c.classes[p.Key.Destination]
			if !hasSource || !hasDestination {
				return fmt.Errorf("paths[%d] (%s): an end is not among the endpoints", i, p.Key)
			}
			n = countClassPairs(classes, destination, p.SameNode)
		}
		if err := checkPath(p, n); err != nil {
			return within(err, "paths[%d] (%s)", i, p.Key)
		}
	}
	return nil
}

func checkChangeLists(c Change) error {
	return errors.Join(
		checkPairs("opened", c.Opened),
		checkPairs("closed", c.Closed),
		checkPairs("possiblyOpened", c.PossiblyOpened),
		checkPairs("possiblyClosed", c.PossiblyClosed),
		checkPairs("undetermined", c.Undetermined),
	)
}

func checkPairs(list string, pairs []ClassPair) error {
	if err := ascending(list, pairs, comparePair); err != nil {
		return err
	}
	return each(list, pairs, func(p ClassPair) error {
		return errors.Join(
			within(checkClassLists(p.Source), "source"),
			within(checkClassLists(p.Destination), "destination"),
		)
	})
}

// countClassPairs returns how many class pairs a path between the two ends
// has (see Path).
func countClassPairs(source, destination []PlacementClass, sameNode bool) int {
	n := len(source) * len(destination)
	if !sameNode {
		return n
	}
	type location struct{ nodeGroup, subnet string }
	at := make(map[location]int, len(destination))
	for _, d := range destination {
		at[location{d.NodeGroup, d.Subnet}]++
	}
	for _, s := range source {
		n += at[location{s.NodeGroup, s.Subnet}]
	}
	return n
}

// checkPath checks p, which has n class pairs.
func checkPath(p *Path, n int) error {
	if n == 0 {
		return errors.New("an end has no placement class")
	}
	if err := ascending("reasons", p.Reasons, cmp.Compare[ReasonCode]); err != nil {
		return err
	}
	inputLevel := slices.ContainsFunc(p.Reasons, func(c ReasonCode) bool { return LevelOf(c) == LevelInput })
	if inputLevel && (p.Verdict != Unknown || p.Outcomes != "") {
		return errors.New("an input-level reason needs verdict unknown and no outcomes")
	}
	if p.Outcomes != "" {
		return checkOutcomes(p.Outcomes, p.Verdict, n)
	}
	if p.Verdict != Allow && p.Verdict != Deny && p.Verdict != Unknown {
		return fmt.Errorf("verdict %q without outcomes", p.Verdict)
	}
	return nil
}

// checkOutcomes checks a non-empty Path.Outcomes against its verdict.
func checkOutcomes(outcomes string, verdict Verdict, n int) error {
	var pass, block, undetermined int
	for _, letter := range outcomes {
		switch letter {
		case 'P':
			pass++
		case 'B':
			block++
		case 'U':
			undetermined++
		default:
			return fmt.Errorf("outcomes: unknown letter %q", letter)
		}
	}
	switch total := pass + block + undetermined; {
	case total != n:
		return fmt.Errorf("outcomes: %d letters for %d class pairs", total, n)
	case pass == total || block == total || undetermined == total:
		return errors.New("outcomes: all the same, so they must be empty")
	}
	want := Unknown
	if pass > 0 && block > 0 {
		want = PlacementDependent
	}
	if verdict != want {
		return fmt.Errorf("verdict %q, but the outcomes give %q", verdict, want)
	}
	return nil
}
