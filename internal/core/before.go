package core

import (
	"errors"
	"fmt"
	"sort"

	"github.com/Soo-de/suiro/internal/model"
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
// outdated. Cost O(endpoints + paths).
func checkBefore(a *model.Analysis) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("before side %d: %s", a.ID, fmt.Sprintf(format, args...))
	}
	switch {
	case a.ID == 0:
		return errors.New("before side has no ID")
	case a.SchemaVersion != model.SchemaVersion || a.AlgorithmVersion != model.AlgorithmVersion:
		return fail("schema %d, algorithm %d", a.SchemaVersion, a.AlgorithmVersion)
	case a.Status != model.AnalysisDone && a.Status != model.AnalysisPartial:
		return fail("status %q", a.Status)
	}
	if err := a.Validate(); err != nil {
		return fail("%v", err)
	}
	return checkPairs(a.Paths, fail)
}

// checkPairs errors unless the paths of every pair cover tcp and udp, each
// 0-65535 in contiguous ranges, and no other protocol, and agree on
// SameNode. Validate checks neither; the port cut relies on the first and
// the class pair indexes, built once per pair, on the second.
func checkPairs(paths []model.Path, fail func(string, ...any) error) error {
	protocols := [...]model.Protocol{model.ProtocolTCP, model.ProtocolUDP}
	for i := 0; i < len(paths); {
		k := paths[i].Key
		next := uint32(0) // first port the current protocol still needs
		at := 0           // index into protocols
		j := i
		for ; j < len(paths) && paths[j].Key.Source == k.Source && paths[j].Key.Destination == k.Destination; j++ {
			if paths[j].SameNode != paths[i].SameNode {
				return fail("paths of %s → %s disagree on SameNode", k.Source, k.Destination)
			}
			r := paths[j].Key.Ports
			if at >= len(protocols) || r.Protocol != protocols[at] || uint32(r.From) != next || r.To < r.From {
				return fail("paths of %s → %s do not partition the ports", k.Source, k.Destination)
			}
			if r.To == lastPort {
				at, next = at+1, 0
			} else {
				next = uint32(r.To) + 1
			}
		}
		if at != len(protocols) {
			return fail("paths of %s → %s do not partition the ports", k.Source, k.Destination)
		}
		i = j
	}
	return nil
}

// beforeSide is what New is judged against: the before side's paths read as
// a judge, its stored findings and the pieces the Changes say opened.
type beforeSide struct {
	judge *judge
	// stored is the worst status of Before.Findings under each key.
	stored map[findingKey]model.ExpectationStatus
	// opened holds the key of every Change with an Opened or PossiblyOpened pair.
	opened map[model.PathKey]bool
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

// newBeforeSide reads only before.Endpoints, before.Paths and
// before.Findings; sources are the Bundle's, since a stored analysis keeps
// none. Cost O(endpoints + paths + findings + changes).
func newBeforeSide(sources []model.Source, before *model.Analysis, changes []model.Change) *beforeSide {
	s := &beforeSide{
		judge:  newJudge(sources, before.Endpoints, before.Paths),
		stored: make(map[findingKey]model.ExpectationStatus, len(before.Findings)),
		opened: map[model.PathKey]bool{},
	}
	for _, f := range before.Findings {
		k := keyOf(f)
		if rank(f.Status) >= rank(s.stored[k]) {
			s.stored[k] = f.Status
		}
	}
	for _, c := range changes {
		if len(c.Opened) > 0 || len(c.PossiblyOpened) > 0 {
			s.opened[c.Key] = true
		}
	}
	return s
}

// worse reports whether f is worse than the stored finding of its key, a
// missing one counting as satisfied. Cost O(1).
func (s *beforeSide) worse(f model.Finding) bool {
	return rank(f.Status) > rank(s.stored[keyOf(f)])
}

// markForbidden sets New on the after findings found of rule e, whose
// targets are the after side's. It re-checks e with one run of forbidden
// over Before's endpoints and paths, so its cost is that run's plus that of
// newPath per finding.
func (s *beforeSide) markForbidden(e model.Expectation, found []model.Finding, targets []target) {
	prior, _, _ := s.judge.forbidden(e)
	status := map[model.PathKey]model.ExpectationStatus{}
	unmatchedBefore := map[string]bool{}
	for _, f := range prior {
		if f.Kind == model.FindingUnmatched {
			unmatchedBefore[f.Origin.Locator] = true
		} else {
			status[f.Paths[0]] = f.Status
		}
	}
	ports := make(map[model.EndpointKey][]model.PortRange, len(targets))
	for _, t := range targets {
		ports[t.key] = t.ports
	}
	for i := range found {
		f := &found[i]
		if f.Kind == model.FindingUnmatched {
			f.New = !unmatchedBefore[f.Origin.Locator]
			continue
		}
		f.New = s.newPath(*f, ports[f.Paths[0].Destination], status)
	}
}

// newPath judges one forbidden finding piece by piece, the pieces being its
// ports within the rule's, cut where Before's paths of the pair are. Before's
// paths of a pair are sorted and contiguous, so it binary-searches the first
// one overlapping f and visits only those that do. Cost O(log P + (m+1) × R)
// for P Before paths of the pair, m of them overlapping f and R rule port
// ranges.
func (s *beforeSide) newPath(f model.Finding, ports []model.PortRange, status map[model.PathKey]model.ExpectationStatus) bool {
	k := f.Paths[0]
	total := portCount(k.Ports, ports)
	covered := 0
	pair := s.judge.paths[pairKey{k.Source, k.Destination}]
	first := sort.Search(len(pair), func(i int) bool {
		p := pair[i].Key.Ports
		return p.Protocol > k.Ports.Protocol || (p.Protocol == k.Ports.Protocol && p.To >= k.Ports.From)
	})
	for _, q := range pair[first:] {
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
		if rank(f.Status) > rank(status[q.Key]) || s.opened[model.PathKey{Source: k.Source, Destination: k.Destination, Ports: r}] {
			return true
		}
	}
	// A piece no Before path covers counts as satisfied before.
	return covered < total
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
