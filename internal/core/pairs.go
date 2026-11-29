package core

import (
	"context"
	"encoding/binary"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Soo-de/suiro/internal/model"
)

const lastPort = 65535

// pathProtocols are the protocols the paths of a pair partition, in path
// order.
var pathProtocols = [...]model.Protocol{model.ProtocolTCP, model.ProtocolUDP}

// pair is two endpoints, by their place in the sorted endpoints.
type pair struct{ source, destination int }

// computed reports whether the paths from s to d are computed (see
// model.Analysis.Paths); without an AWS layer there is no AWS resource for a
// network to reach.
func computed(s, d *node) bool {
	return s != d && (s.workload != nil || d.workload != nil) && s.Kind != model.EndpointKindLinkLocal
}

// computedPairs returns every computed pair in canonical order.
func (p *prepared) computedPairs() []pair {
	var out []pair
	for i, s := range p.nodes {
		for j, d := range p.nodes {
			if computed(s, d) {
				out = append(out, pair{i, j})
			}
		}
	}
	return out
}

// paths returns the paths of every computed pair in canonical order (step 4)
// and one problem per limit reached. Pairs are evaluated in parallel; which
// are cut off does not depend on scheduling. It returns ctx's error, and no
// paths, once ctx is done. Beyond the pairs' own cost (see spans) it is
// O(endpoints² + paths).
func (p *prepared) paths(ctx context.Context, limits model.Limits) ([]model.Path, []sourced, error) {
	pairs := p.computedPairs()
	cut, over, err := p.plan(ctx, pairs, limits)
	if err != nil {
		return nil, nil, err
	}

	results := make([][]model.Path, len(pairs))
	ranges := make([]int, len(pairs))
	err = parallel(ctx, len(pairs), func(i int) {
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
		return nil, nil, err
	}
	mostRanges := 0
	for _, n := range ranges {
		mostRanges = max(mostRanges, n)
	}
	return slices.Concat(results...), limitProblems(limits, p.needs, mostRanges, over), nil
}

// plan says which of pairs a limit cuts off before they are evaluated, and
// the evaluations needed up to the first that the budget does not fit (0
// when all fit). A pair's cut depends only on the pairs before it, so a
// prefix of the computed pairs gives the same answers as all of them. It
// returns ctx's error once ctx is done. O(Σ portCuts over pairs).
func (p *prepared) plan(ctx context.Context, pairs []pair, limits model.Limits) (cut []bool, over int, err error) {
	cut = make([]bool, len(pairs))
	need := make([]int, len(pairs))
	err = parallel(ctx, len(pairs), func(i int) {
		s, d := p.nodes[pairs[i].source], p.nodes[pairs[i].destination]
		cut[i] = p.needs.rules > limits.Rules || s.cutOff || d.cutOff
		if !cut[i] {
			need[i] = evaluations(s, d)
		}
	})
	if err != nil {
		return nil, 0, err
	}
	return cut, spend(limits.Evaluations, need, cut), nil
}

// parallel calls do for every index below n, on up to GOMAXPROCS goroutines.
// It stops starting calls once ctx is done and then returns ctx's error.
func parallel(ctx context.Context, n int, do func(i int)) error {
	var next atomic.Int64
	var workers sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), n) {
		workers.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				do(i)
			}
		})
	}
	workers.Wait()
	return ctx.Err()
}

// evaluations is the chain evaluations a pair needs: every port range its
// rules cut, before equal neighbors are merged, times its class pairs.
func evaluations(s, d *node) int {
	ranges := 0
	for _, starts := range portCuts(s, d) {
		ranges += len(starts)
	}
	return ranges * len(s.Classes) * len(d.Classes)
}

// spend gives the budget to the pairs not yet cut off, in order. The first
// that does not fit and every later one are cut off; it then returns the
// evaluations needed up to that pair, else 0.
func spend(budget int, need []int, cut []bool) int {
	spent := 0
	for i, n := range need {
		if cut[i] {
			continue
		}
		if n > budget-spent {
			for j := i; j < len(cut); j++ {
				cut[j] = true
			}
			return spent + n
		}
		spent += n
	}
	return 0
}

// cutOffPaths are the paths a pair gets in place of its own once a limit cuts
// it off: every port of each protocol, Unknown.
func (p *prepared) cutOffPaths(s, d *node) []model.Path {
	reasons := union([]model.ReasonCode{model.ReasonAnalysisLimit}, p.overrides.input.of(s, d))
	out := make([]model.Path, len(pathProtocols))
	for i, protocol := range pathProtocols {
		out[i] = model.Path{
			Key: model.PathKey{
				Source: s.Key, Destination: d.Key,
				Ports: model.PortRange{Protocol: protocol, From: 0, To: lastPort},
			},
			Verdict: model.Unknown,
			Reasons: slices.Clone(reasons),
		}
	}
	return out
}

// limitProblems is one problem per limit the input exceeds; evaluations is 0
// when every pair fit the budget.
func limitProblems(limits model.Limits, needs limitNeeds, portRanges, evaluations int) []sourced {
	var out []sourced
	reached := func(name string, limit, need int, format string) {
		if need > limit {
			out = append(out, sourced{Problem: model.Problem{
				Reason: model.ReasonAnalysisLimit, Subject: name,
				Message: fmt.Sprintf("limit %d; "+format, limit, need),
			}})
		}
	}
	reached("endpoints", limits.Endpoints, needs.endpoints, "the input has %d endpoints")
	reached("rules", limits.Rules, needs.rules, "the input has %d filter rules")
	reached("prefixesPerEndpoint", limits.PrefixesPerEndpoint, needs.prefixes, "an endpoint needs %d")
	reached("portRangesPerPair", limits.PortRangesPerPair, portRanges, "a pair needs %d")
	reached("evaluations", limits.Evaluations, evaluations, "the input needs at least %d")
	return out
}

// bitset is a set of small numbers: the rules that cover a port range.
type bitset []uint64

func (b bitset) set(i int)      { b[i/64] |= 1 << (i % 64) }
func (b bitset) has(i int) bool { return b[i/64]&(1<<(i%64)) != 0 }

// with returns b joined with c, which is as long as b unless b is nil. It
// may change b, never c.
func (b bitset) with(c bitset) bitset {
	if b == nil {
		return slices.Clone(c)
	}
	for i, w := range c {
		b[i] |= w
	}
	return b
}

func (b bitset) key() string {
	out := make([]byte, 0, 8*len(b))
	for _, w := range b {
		out = binary.LittleEndian.AppendUint64(out, w)
	}
	return string(out)
}

// pairRules are the rules that can decide a pair, in the numbering of its
// bitsets: the source's egress rules, then the destination's ingress rules.
func pairRules(s, d *node) []*rule {
	return slices.Concat(s.egress.rules, d.ingress.rules)
}

// mismatchesOf returns the ports of d that a port mismatch cuts out on the
// way from s: none unless some policy guards the egress of s.
func mismatchesOf(s, d *node) []portNumber {
	if len(s.egress.gates) == 0 {
		return nil
	}
	return d.mismatched
}

// resolved returns the port ranges of r toward d: its numbered ranges and its
// named ports as d declares them. A name d does not declare matches nothing.
func resolved(r *rule, d *node) []model.PortRange {
	if len(r.named) == 0 {
		return r.ports
	}
	out := slices.Clone(r.ports)
	for _, name := range r.namedOnce() {
		if port, ok := d.ports[name]; ok {
			out = append(out, model.PortRange{Protocol: name.protocol, From: port, To: port})
		}
	}
	return out
}

// portCuts returns, per protocol of pathProtocols, the sorted first ports of
// the ranges whose ports every rule of the pair treats alike. Its cost is
// O(r log r) in the port ranges of the pair's rules.
func portCuts(s, d *node) (cuts [len(pathProtocols)][]int) {
	for i := range cuts {
		cuts[i] = []int{0}
	}
	add := func(protocol model.Protocol, from, to int) {
		for i, q := range pathProtocols {
			if protocol == q || protocol == model.ProtocolAll {
				cuts[i] = append(cuts[i], from, to+1)
			}
		}
	}
	for _, r := range pairRules(s, d) {
		for _, ports := range resolved(r, d) {
			add(ports.Protocol, int(ports.From), int(ports.To))
		}
	}
	for _, m := range mismatchesOf(s, d) {
		add(m.protocol, int(m.port), int(m.port))
	}
	for i := range cuts {
		slices.Sort(cuts[i])
		cuts[i] = slices.Compact(cuts[i])
		if cuts[i][len(cuts[i])-1] > lastPort {
			cuts[i] = cuts[i][:len(cuts[i])-1]
		}
	}
	return cuts
}

// coverage returns, per range that starts at one of starts, the rules and
// the mismatch bit that cover it. O(ranges of the rules × starts).
func coverage(protocol model.Protocol, starts []int, rules []*rule, s, d *node) []bitset {
	words := len(rules)/64 + 1
	out := make([]bitset, len(starts))
	backing := make(bitset, words*len(starts))
	for i := range out {
		out[i] = backing[i*words : (i+1)*words]
	}
	mark := func(bit, from, to int) {
		i, _ := slices.BinarySearch(starts, from)
		for ; i < len(starts) && starts[i] <= to; i++ {
			out[i].set(bit)
		}
	}
	for bit, r := range rules {
		for _, ports := range resolved(r, d) {
			if ports.Protocol == protocol || ports.Protocol == model.ProtocolAll {
				mark(bit, int(ports.From), int(ports.To))
			}
		}
	}
	// The mismatch bit follows the last rule's.
	for _, m := range mismatchesOf(s, d) {
		if m.protocol == protocol {
			mark(len(rules), int(m.port), int(m.port))
		}
	}
	return out
}

// evaluation is one pair being evaluated.
type evaluation struct {
	source, destination *node
	// egress and ingress are nil where the end has no such step.
	egress, ingress *side
	// before and after are the endpoint steps of the source and destination,
	// nil where there is none.
	before, after *stepResult
	// covered are the input-level reasons over the whole pair.
	covered []model.ReasonCode
}

func (p *prepared) newEvaluation(s, d *node) evaluation {
	e := evaluation{source: s, destination: d, covered: p.overrides.input.of(s, d)}
	if s.workload != nil {
		e.egress = p.newSide(s, d, s.egress)
	}
	if d.workload != nil {
		e.ingress = p.newSide(d, s, d.ingress)
	}
	if len(s.reasons) > 0 {
		r := stepUnknown(s.reasons...)
		e.before = &r
	}
	reasons := d.reasons
	if d.exposed && s.Key == model.EndpointInternet {
		reasons = union(reasons, []model.ReasonCode{model.ReasonAWSControllerEffect})
	}
	if len(reasons) > 0 {
		r := stepUnknown(reasons...)
		e.after = &r
	}
	return e
}

// groupResult is what every filter step of a pair says on the port ranges one
// set of rules covers: egress per destination class, ingress per source
// class.
type groupResult struct {
	egress, ingress []stepResult
	// signature is equal for two results whose steps all have the same
	// outcomes and reasons; the endpoint steps are the same on every port.
	signature string
}

// group evaluates the filter steps for the rules in covered, once per far
// class. O(classes × rules).
func (e *evaluation) group(covered bitset) groupResult {
	var g groupResult
	var signature strings.Builder
	if e.egress != nil {
		offset := 0
		mismatched := covered.has(len(e.egress.rules) + e.ingressRules())
		g.egress = make([]stepResult, len(e.destination.Classes))
		for c := range g.egress {
			g.egress[c] = e.egress.evaluate(c, covered, offset, mismatched)
			sign(&signature, g.egress[c])
		}
	}
	signature.WriteByte('|')
	if e.ingress != nil {
		offset := len(e.source.egress.rules)
		g.ingress = make([]stepResult, len(e.source.Classes))
		for c := range g.ingress {
			g.ingress[c] = e.ingress.evaluate(c, covered, offset, false)
			sign(&signature, g.ingress[c])
		}
	}
	g.signature = signature.String()
	return g
}

func (e *evaluation) ingressRules() int { return len(e.destination.ingress.rules) }

func sign(b *strings.Builder, s stepResult) {
	b.WriteByte(s.outcome)
	for _, r := range s.reasons {
		b.WriteByte(' ')
		b.WriteString(string(r))
	}
	b.WriteByte(';')
}

// classSteps are the steps of source class i toward destination class j in
// path order; a nil step does not apply.
func (e *evaluation) classSteps(g groupResult, i, j int) [4]*stepResult {
	var egress, ingress *stepResult
	if g.egress != nil {
		egress = &g.egress[j]
	}
	if g.ingress != nil {
		ingress = &g.ingress[i]
	}
	return [...]*stepResult{e.before, egress, ingress, e.after}
}

// summary is the path of one range, without its key, from the pair's steps:
// the class pairs in pair order, source class first. O(class pairs).
func (e *evaluation) summary(g groupResult) model.Path {
	sources, destinations := len(e.source.Classes), len(e.destination.Classes)
	outcomes := make([]byte, 0, sources*destinations)
	var reasons []model.ReasonCode
	for i := range sources {
		for j := range destinations {
			steps := e.classSteps(g, i, j)
			outcome := chain(steps[:]...)
			outcomes = append(outcomes, outcome)
			if outcome == letterUndetermined {
				reasons = reasonsOf(reasons, steps[:])
			}
		}
	}
	path := model.Path{Verdict: verdict(outcomes), Reasons: reasons}
	if slices.ContainsFunc(outcomes, func(o byte) bool { return o != outcomes[0] }) {
		path.Outcomes = string(outcomes)
	}
	if len(e.covered) > 0 {
		path.Verdict, path.Outcomes, path.Reasons = model.Unknown, "", union(reasons, e.covered)
	}
	path.Reasons = slices.Clone(path.Reasons)
	return path
}

// reasonsOf adds to reasons those of the Undetermined steps.
func reasonsOf(reasons []model.ReasonCode, steps []*stepResult) []model.ReasonCode {
	for _, s := range steps {
		if s != nil {
			reasons = union(reasons, s.reasons)
		}
	}
	return reasons
}

// verdict reads the class pair outcomes as model.Verdict states.
func verdict(outcomes []byte) model.Verdict {
	var pass, block, undetermined bool
	for _, o := range outcomes {
		switch o {
		case letterPass:
			pass = true
		case letterBlock:
			block = true
		default:
			undetermined = true
		}
	}
	switch {
	case pass && block:
		return model.PlacementDependent
	case pass && !undetermined:
		return model.Allow
	case block && !undetermined:
		return model.Deny
	}
	return model.Unknown
}

// span is a port range whose steps all have the same outcomes and reasons.
type span struct {
	ports model.PortRange
	group groupResult
	// covered are the rule sets of the ranges merged into the span, kept
	// only on request.
	covered []bitset
}

// spans returns the port ranges of the pair: tcp then udp, each cut only
// where some step differs. Each distinct set of covering rules is evaluated
// once, so its cost is O(r² + g × classes × r) in the pair's r rules and g
// distinct sets. keep records each span's rule sets.
func (e *evaluation) spans(keep bool) []span {
	s, d := e.source, e.destination
	rules := pairRules(s, d)
	cuts := portCuts(s, d)
	groups := map[string]groupResult{}
	var out []span
	for i, protocol := range pathProtocols {
		first := len(out)
		for j, covered := range coverage(protocol, cuts[i], rules, s, d) {
			key := covered.key()
			g, ok := groups[key]
			if !ok {
				g = e.group(covered)
				groups[key] = g
			}
			from, to := uint16(cuts[i][j]), uint16(lastPort) //nolint:gosec // a cut is a port
			if j+1 < len(cuts[i]) {
				to = uint16(cuts[i][j+1] - 1) //nolint:gosec // one below a port
			}
			if len(out) > first && g.signature == out[len(out)-1].group.signature {
				out[len(out)-1].ports.To = to
			} else {
				out = append(out, span{ports: model.PortRange{Protocol: protocol, From: from, To: to}, group: g})
			}
			if keep {
				out[len(out)-1].covered = append(out[len(out)-1].covered, covered)
			}
		}
	}
	return out
}

// evaluatePair returns the paths from s to d, one per span.
func (p *prepared) evaluatePair(s, d *node) []model.Path {
	e := p.newEvaluation(s, d)
	spans := e.spans(false)
	out := make([]model.Path, len(spans))
	for i, sp := range spans {
		out[i] = e.summary(sp.group)
		out[i].Key = model.PathKey{Source: s.Key, Destination: d.Key, Ports: sp.ports}
	}
	return out
}
