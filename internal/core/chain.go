package core

import "github.com/Soo-de/suiro/internal/model"

// The letters of model.Path.Outcomes, which a step's outcome uses too.
const (
	letterPass         byte = 'P'
	letterBlock        byte = 'B'
	letterUndetermined byte = 'U'
)

// stepResult is one chain step's outcome; reasons are set, sorted and
// without repeats, only on an Undetermined one.
type stepResult struct {
	outcome byte
	reasons []model.ReasonCode
}

var (
	stepPass  = stepResult{outcome: letterPass}
	stepBlock = stepResult{outcome: letterBlock}
)

func stepUnknown(reasons ...model.ReasonCode) stepResult {
	return stepResult{outcome: letterUndetermined, reasons: reasons}
}

// matchPeer is whether q matches one class of the far end.
func (p *prepared) matchPeer(q peer, far *node, class int) match {
	switch {
	case q.All:
		return matchYes
	case q.Pods != nil:
		return p.matchPods(*q.Pods, far)
	case q.block != nil && far.workload != nil:
		return q.block.pod
	case q.block != nil:
		return matchIf(q.block.network[far.slot+class])
	case q.SecurityGroup != "":
		return maybeBecause(model.ReasonSecurityGroupUnresolved)
	case q.PrefixList != "":
		return maybeBecause(model.ReasonPrefixListUnresolved)
	}
	return matchNo
}

// matchPods is whether a pod peer matches far: both of its selectors must.
func (p *prepared) matchPods(q model.PodPeer, far *node) match {
	if far.workload == nil {
		return matchNo
	}
	out := matchIf(far.Namespace == q.Namespace)
	if q.NamespaceSelector != nil {
		out = p.views[far.Namespace].selects(*q.NamespaceSelector)
	}
	if q.PodSelector != nil && out.t != no {
		out = out.and(labelView{labels: far.Labels}.selects(*q.PodSelector))
	}
	return out
}

// side is one filter step of a pair: the policies of one end, matched against
// each class of the other.
type side struct {
	rules []*rule
	// peers[r][c] is whether some peer of rule r matches far class c.
	peers [][]match
	// settled, when set, is the step's result on every port, whatever the
	// rules say.
	settled *stepResult
	// unknownEnforcement makes a step that would block Undetermined.
	unknownEnforcement bool
}

// newSide prepares the step of target's policies against far. Its cost is
// O(rules × far classes × peers).
func (p *prepared) newSide(target, far *node, step filterStep) *side {
	s := &side{
		rules:              step.rules,
		unknownEnforcement: p.profile.NetworkPolicyEnforcement == model.ToggleUnknown,
	}
	unsupported := union(p.overrides.policyKind.all, p.overrides.policyKind.namespaces[target.Namespace])
	switch {
	case len(unsupported) > 0:
		r := stepUnknown(unsupported...)
		s.settled = &r
	case p.profile.NetworkPolicyEnforcement == model.ToggleOff || len(step.gates) == 0:
		s.settled = &stepPass
	case onHostNetwork(target) || onHostNetwork(far):
		r := stepUnknown(model.ReasonHostNetwork)
		s.settled = &r
	default:
		s.peers = make([][]match, len(s.rules))
		for i, r := range s.rules {
			s.peers[i] = p.matchRule(r, far)
		}
	}
	return s
}

// matchRule is, per class of far, whether some peer of r matches it.
func (p *prepared) matchRule(r *rule, far *node) []match {
	out := make([]match, len(far.Classes))
	for class := range out {
		for _, q := range r.peers {
			if out[class] = out[class].or(p.matchPeer(q, far, class)); out[class].t == yes {
				break
			}
		}
	}
	return out
}

func onHostNetwork(n *node) bool { return n.workload != nil && n.workload.HostNetwork }

// evaluate is the step's result toward one far class on ports that the rules
// in covered, numbered from offset, include. mismatched says a Service
// reaches those ports from another port number. O(rules).
func (s *side) evaluate(class int, covered bitset, offset int, mismatched bool) stepResult {
	switch {
	case s.settled != nil:
		return *s.settled
	case mismatched:
		return stepUnknown(model.ReasonServicePortMismatch)
	}
	value := matchNo
	for i := range s.rules {
		if covered.has(offset + i) {
			if value = value.or(s.peers[i][class]); value.t == yes {
				return stepPass
			}
		}
	}
	switch {
	case value.t == maybe:
		return stepUnknown(value.why...)
	case s.unknownEnforcement:
		return stepUnknown(model.ReasonPolicyEnforcementUnknown)
	}
	return stepBlock
}

// chain is the strong Kleene AND of steps; a nil step does not apply.
func chain(steps ...*stepResult) byte {
	out := letterPass
	for _, s := range steps {
		switch {
		case s == nil:
		case s.outcome == letterBlock:
			return letterBlock
		case s.outcome == letterUndetermined:
			out = letterUndetermined
		}
	}
	return out
}
