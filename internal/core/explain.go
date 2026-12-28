package core

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// explainable is a prepared environment with what one pair needs to know of
// the others.
type explainable struct {
	*prepared
	// cutFrom is prepared.cutFrom under the analyzer's limits.
	cutFrom pair
}

// explain returns the detail of the path keyed k, or ErrNoPath when Analyze
// returns no path with that key. It evaluates only the pair of k and writes
// nothing to p. Its cost is O(log endpoints + the pair's own cost (see spans) +
// class pairs × (cuts × rules/64 + rules log rules + mappings)).
func (p *explainable) explain(ctx context.Context, k model.PathKey, limits model.Limits) (model.PathDetail, error) {
	none := model.PathDetail{}
	if err := ctx.Err(); err != nil {
		return none, err
	}
	noPath := fmt.Errorf("%s: %w", k, ErrNoPath)
	source, sourceFound := p.node(k.Source)
	destination, destinationFound := p.node(k.Destination)
	if !sourceFound || !destinationFound || !computed(p.nodes[source], p.nodes[destination]) {
		return none, noPath
	}
	s, d := p.nodes[source], p.nodes[destination]
	cut := p.limited(s, d, limits) || comparePairs(pair{source, destination}, p.cutFrom) >= 0
	var e evaluation
	var spans []span
	if !cut {
		e = p.newEvaluation(s, d)
		spans = e.spans(true)
	}
	var out model.PathDetail
	found := false
	if cut || len(spans) > limits.PortRangesPerPair {
		out, found = p.cutOffDetail(s, d, k)
	} else if i := slices.IndexFunc(spans, func(s span) bool { return s.ports == k.Ports }); i >= 0 {
		out, found = e.detail(spans[i]), true
	}
	if err := ctx.Err(); err != nil {
		return none, err
	}
	if !found {
		return none, noPath
	}
	return out, nil
}

// node returns the place of the endpoint keyed key among the sorted nodes.
func (p *prepared) node(key model.EndpointKey) (int, bool) {
	return slices.BinarySearchFunc(p.nodes, key, func(n *node, k model.EndpointKey) int {
		return cmp.Compare(n.Key, k)
	})
}

// cutOffDetail is the detail of a pair a limit cuts off, false when k is none
// of its paths. No step is evaluated, so every class pair has no gates.
func (p *prepared) cutOffDetail(s, d *node, k model.PathKey) (model.PathDetail, bool) {
	paths := p.cutOffPaths(s, d)
	i := slices.IndexFunc(paths, func(path model.Path) bool { return path.Key == k })
	if i < 0 {
		return model.PathDetail{}, false
	}
	out := model.PathDetail{Key: k, Verdict: paths[i].Verdict, Reasons: paths[i].Reasons}
	for source := range s.Classes {
		for destination := range d.Classes {
			out.Classes = append(out.Classes, model.ClassResult{
				Pair:    classPair(s, d, source, destination),
				Outcome: outcomeOf(letterUndetermined),
				Gates:   []model.GateResult{},
			})
		}
	}
	return out, true
}

// classPair is class i of s with class j of d, sharing no memory with them.
func classPair(s, d *node, i, j int) model.ClassPair {
	source, destination := s.Classes[i], d.Classes[j]
	source.Addresses = slices.Clone(source.Addresses)
	destination.Addresses = slices.Clone(destination.Addresses)
	return model.ClassPair{Source: source, Destination: destination}
}

func outcomeOf(letter byte) model.Outcome {
	switch letter {
	case letterPass:
		return model.Pass
	case letterBlock:
		return model.Block
	}
	return model.Undetermined
}

// detail is the path of one span with the chain of every class pair, in pair
// order. The span must have kept its rule sets.
func (e *evaluation) detail(sp span) model.PathDetail {
	path := e.summary(sp.group)
	out := model.PathDetail{
		Key:     model.PathKey{Source: e.source.Key, Destination: e.destination.Key, Ports: sp.ports},
		Verdict: path.Verdict,
		Reasons: path.Reasons,
	}
	for i := range e.source.Classes {
		for j := range e.destination.Classes {
			out.Classes = append(out.Classes, e.classResult(sp, i, j))
		}
	}
	out.GateOrigins = e.gateOrigins(sp.ports)
	return out
}

// classResult is the chain from source class i to destination class j, its
// steps in path order. Its slices are its own.
func (e *evaluation) classResult(sp span, i, j int) model.ClassResult {
	steps := e.classSteps(sp.group, i, j)
	before, egress, ingress, after := steps[0], steps[1], steps[2], steps[3]
	outcome := chain(steps[:]...)
	if len(e.covered) > 0 {
		outcome = letterUndetermined
	}
	gates := []model.GateResult{}
	if before != nil {
		gates = append(gates, endpointStep(e.source.Key, *before))
	}
	if service := serviceStep(e.destination, sp.ports); service != nil {
		gates = append(gates, *service)
	}
	if egress != nil {
		g := filterResult(model.Egress, e.source.egress, *egress)
		// The mismatch bit follows the last rule's (see coverage).
		mismatch := len(e.source.egress.rules) + e.ingressRules()
		g.Rules = e.egress.decided(j, sp.covered, 0, mismatch, egress.outcome)
		gates = append(gates, g)
	}
	if ingress != nil {
		g := filterResult(model.Ingress, e.destination.ingress, *ingress)
		g.Rules = e.ingress.decided(i, sp.covered, len(e.source.egress.rules), -1, ingress.outcome)
		gates = append(gates, g)
	}
	if after != nil {
		gates = append(gates, endpointStep(e.destination.Key, *after))
	}
	return model.ClassResult{
		Pair:    classPair(e.source, e.destination, i, j),
		Outcome: outcomeOf(outcome),
		Gates:   gates,
	}
}

// stepOutcome is a step of gate with the outcome of s and, when it is
// Undetermined, the least of its reasons.
func stepOutcome(gate model.GateRef, s stepResult) model.GateResult {
	out := model.GateResult{Gate: gate, Outcome: outcomeOf(s.outcome)}
	if s.outcome == letterUndetermined && len(s.reasons) > 0 {
		out.Reason = s.reasons[0]
	}
	return out
}

// endpointStep is core's own step for the endpoint keyed key.
func endpointStep(key model.EndpointKey, s stepResult) model.GateResult {
	return stepOutcome(model.GateRef{
		Layer: model.LayerKubernetes, Type: model.GateFilter,
		Members: []model.GateID{model.GateID("endpoint:" + string(key))},
	}, s)
}

// filterResult is the step of one direction's policies, without its rules.
func filterResult(direction model.Direction, step filterStep, s stepResult) model.GateResult {
	members := make([]model.GateID, len(step.gates))
	for i, g := range step.gates {
		members[i] = g.ID
	}
	return stepOutcome(model.GateRef{
		Layer: model.LayerKubernetes, Type: model.GateFilter, Direction: direction, Members: members,
	}, s)
}

// decided lists the rules behind a step's outcome toward one far class on a
// span whose rule sets are covered: the matching rules of a Pass, the
// undetermined ones of an Undetermined step, none when the outcome does not
// rest on rules. Rules are numbered from offset in the sets; sets holding
// mismatchBit (-1: none) are decided by the port mismatch instead.
// O(sets × rules/64 + rules log rules).
func (x *side) decided(class int, covered []bitset, offset, mismatchBit int, outcome byte) []model.RuleRef {
	if x.settled != nil || outcome == letterBlock {
		return nil
	}
	wanted := yes
	if outcome == letterUndetermined {
		wanted = maybe
	}
	var used bitset
	for _, set := range covered {
		if mismatchBit < 0 || !set.has(mismatchBit) {
			used = used.with(set)
		}
	}
	if used == nil {
		return nil
	}
	var out []model.RuleRef
	for i, r := range x.rules {
		if used.has(offset+i) && x.peers[i][class].t == wanted {
			out = append(out, model.RuleRef{Gate: r.gate, Origin: r.origin})
		}
	}
	slices.SortFunc(out, compareRuleRef)
	return slices.Compact(out)
}

// serviceStep is the step of the Services selecting d on a path over ports,
// nil when none of them maps a port into that range.
func serviceStep(d *node, ports model.PortRange) *model.GateResult {
	var mappings []model.MappingRef
	for i, s := range d.Services {
		mappings = append(mappings, mappingsInto(d.serviceGates[i].ID, s.Mappings, ports)...)
	}
	if len(mappings) == 0 {
		return nil
	}
	slices.SortFunc(mappings, compareMappingRef)
	members := make([]model.GateID, len(d.serviceGates))
	for i, g := range d.serviceGates {
		members[i] = g.ID
	}
	slices.Sort(members)
	return &model.GateResult{
		Gate:     model.GateRef{Layer: model.LayerKubernetes, Type: model.GateTransform, Members: members},
		Outcome:  model.Pass,
		Mappings: mappings,
	}
}

// mappingsInto returns the mappings of one Service whose resolved target port
// lies in ports.
func mappingsInto(gate model.GateID, mappings []model.PortMapping, ports model.PortRange) []model.MappingRef {
	var out []model.MappingRef
	for _, m := range mappings {
		if m.Protocol == ports.Protocol && m.TargetPort != 0 && ports.From <= m.TargetPort && m.TargetPort <= ports.To {
			out = append(out, model.MappingRef{Gate: gate, Mapping: m})
		}
	}
	return out
}

// gateOrigins names every policy and Service on the steps of a path over
// ports, once each and sorted by ID; nil when there is none.
func (e *evaluation) gateOrigins(ports model.PortRange) []model.GateOrigin {
	var out []model.GateOrigin
	if e.egress != nil {
		out = append(out, e.source.egress.gates...)
	}
	if e.ingress != nil {
		out = append(out, e.destination.ingress.gates...)
	}
	if serviceStep(e.destination, ports) != nil {
		out = append(out, e.destination.serviceGates...)
	}
	slices.SortFunc(out, func(a, b model.GateOrigin) int { return cmp.Compare(a.ID, b.ID) })
	return slices.CompactFunc(out, func(a, b model.GateOrigin) bool { return a.ID == b.ID })
}
