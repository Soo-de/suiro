package core

import (
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
)

// compared returns b.Before when the analysis compares it, and nil when
// there is none or the Bundle marks it outdated.
func compared(b model.Bundle) *model.Analysis {
	if b.Before == nil {
		return nil
	}
	for _, p := range b.Problems {
		if p.Reason == model.ReasonBeforeOutdated {
			return nil
		}
	}
	return b.Before
}

// checkBefore errors when a cannot serve as the before side. The error is
// plain on purpose: ErrVersion tells callers a Bundle's own versions are not
// this build's, while a Before of another version is for inputs to mark
// outdated. It returns the opened dictionary of a's paths. Cost: unpacking every
// row twice, O(endpoints + paths + changes).
func checkBefore(a *model.Analysis) (*pathset.Dictionary, error) {
	fail := func(format string, args ...any) (*pathset.Dictionary, error) {
		return nil, fmt.Errorf("before side %d: %s", a.ID, fmt.Sprintf(format, args...))
	}
	switch {
	case a.ID == 0:
		return nil, errors.New("before side has no ID")
	case a.SchemaVersion != model.SchemaVersion || a.AlgorithmVersion != model.AlgorithmVersion:
		return fail("schema %d, algorithm %d", a.SchemaVersion, a.AlgorithmVersion)
	case a.Status != model.AnalysisDone && a.Status != model.AnalysisPartial:
		return fail("status %q", a.Status)
	}
	if err := pathset.Validate(*a); err != nil {
		return fail("%v", err)
	}
	d, err := pathset.Open(a.Paths.Format, a.Paths.Dictionary)
	if err != nil {
		return fail("%v", err)
	}
	err = d.Walk(a.Paths.Packets, func(_ model.EndpointKey, paths []model.Path, _ []model.Change) error {
		return checkPairs(paths)
	})
	if err != nil {
		return fail("%v", err)
	}
	return d, nil
}

// checkPairs errors unless the paths of every pair of one source cover tcp and
// udp, each 0-65535 in contiguous ranges, and no other protocol, and agree on
// SameNode. pathset.Validate checks neither; the port cut relies on the first
// and the class pair indexes, built once per pair, on the second.
func checkPairs(paths []model.Path) error {
	protocols := [...]model.Protocol{model.ProtocolTCP, model.ProtocolUDP}
	for i := 0; i < len(paths); {
		k := paths[i].Key
		next := uint32(0) // first port the current protocol still needs
		at := 0           // index into protocols
		j := i
		for ; j < len(paths) && paths[j].Key.Source == k.Source && paths[j].Key.Destination == k.Destination; j++ {
			if paths[j].SameNode != paths[i].SameNode {
				return fmt.Errorf("paths of %s → %s disagree on SameNode", k.Source, k.Destination)
			}
			r := paths[j].Key.Ports
			if at >= len(protocols) || r.Protocol != protocols[at] || uint32(r.From) != next || r.To < r.From {
				return fmt.Errorf("paths of %s → %s do not partition the ports", k.Source, k.Destination)
			}
			if r.To == lastPort {
				at, next = at+1, 0
			} else {
				next = uint32(r.To) + 1
			}
		}
		if at != len(protocols) {
			return fmt.Errorf("paths of %s → %s do not partition the ports", k.Source, k.Destination)
		}
		i = j
	}
	return nil
}

// findingKey is what identifies a finding across two analyses.
type findingKey struct {
	kind                   model.FindingKind
	rule, subject, locator string
}

func keyOf(f model.Finding) findingKey {
	return findingKey{f.Kind, f.Rule, f.Subject, f.Origin.Locator}
}

// rank orders statuses: satisfied (or none) < unverifiable < violated.
func rank(s model.ExpectationStatus) int {
	switch s {
	case model.Violated:
		return 2
	case model.Unverifiable:
		return 1
	}
	return 0
}

// storedFindings is the worst status of Before.Findings under each key, nil
// when no Before is compared.
type storedFindings map[findingKey]model.ExpectationStatus

func newStoredFindings(findings []model.Finding) storedFindings {
	s := make(storedFindings, len(findings))
	for _, f := range findings {
		k := keyOf(f)
		if rank(f.Status) >= rank(s[k]) {
			s[k] = f.Status
		}
	}
	return s
}

// worse reports whether f is worse than the stored finding of its key, a
// missing one counting as satisfied. Without a Before every finding is.
func (s storedFindings) worse(f model.Finding) bool {
	return s == nil || rank(f.Status) > rank(s[keyOf(f)])
}

// pairBefore is what New of a forbidden rule's findings on one pair is judged
// against.
type pairBefore struct {
	// paths are Before's paths of the pair.
	paths []model.Path
	// ports are those the rule forbids on the pair when it is resolved over
	// Before's endpoints, nil when it does not pick the pair there.
	ports []model.PortRange
	// changes are those of the pair's source, in path order.
	changes []model.Change
}

// newPath judges one forbidden finding piece by piece, the pieces being its
// ports within the rule's, cut where Before's paths of the pair are. Before's
// paths of a pair are sorted and contiguous, so it binary-searches the first
// one overlapping f and visits only those that do. Cost O(log P + (m+1) × R +
// m × log C) for P Before paths of the pair, m of them overlapping f, R port
// ranges of the rule on either side and C changes of the source.
func (b pairBefore) newPath(f model.Finding, ports []model.PortRange) bool {
	k := f.Paths[0]
	total := portCount(k.Ports, ports)
	covered := 0
	first := sort.Search(len(b.paths), func(i int) bool {
		p := b.paths[i].Key.Ports
		return p.Protocol > k.Ports.Protocol || (p.Protocol == k.Ports.Protocol && p.To >= k.Ports.From)
	})
	for _, q := range b.paths[first:] {
		if q.Key.Ports.Protocol != k.Ports.Protocol || q.Key.Ports.From > k.Ports.To {
			break
		}
		r, ok := intersect(k.Ports, q.Key.Ports)
		if !ok {
			continue
		}
		n := portCount(r, ports)
		if n == 0 {
			continue
		}
		covered += n
		if rank(f.Status) > b.rank(q) || b.opened(model.PathKey{Source: k.Source, Destination: k.Destination, Ports: r}) {
			return true
		}
	}
	// A piece no Before path covers counts as satisfied before.
	return covered < total
}

// rank is that of the rule's status on q, a path of Before; a path it did not
// select there counts as satisfied.
func (b pairBefore) rank(q model.Path) int {
	if !overlapsAny(q.Key.Ports, b.ports) {
		return 0
	}
	return rank(forbiddenStatus(q))
}

// opened reports whether the Change of k has an Opened or PossiblyOpened
// pair.
func (b pairBefore) opened(k model.PathKey) bool {
	i, found := slices.BinarySearchFunc(b.changes, k, func(c model.Change, k model.PathKey) int {
		return comparePathKey(c.Key, k)
	})
	return found && b.changes[i].Key == k && len(b.changes[i].Opened)+len(b.changes[i].PossiblyOpened) > 0
}

// intersect is the overlap of two ranges of one protocol.
func intersect(a, b model.PortRange) (model.PortRange, bool) {
	if a.Protocol != b.Protocol || a.To < b.From || b.To < a.From {
		return model.PortRange{}, false
	}
	return model.PortRange{Protocol: a.Protocol, From: max(a.From, b.From), To: min(a.To, b.To)}, true
}

// portCount is the number of ports of r within ports, which are disjoint.
// Cost O(len(ports)).
func portCount(r model.PortRange, ports []model.PortRange) int {
	n := 0
	for _, q := range ports {
		if o, ok := intersect(r, q); ok {
			n += int(o.To) - int(o.From) + 1
		}
	}
	return n
}
