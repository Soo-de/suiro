package core

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
)

// rule is one filter rule ready to be matched.
type rule struct {
	ports []model.PortRange
	named []model.NamedPort
	peers []peer
	// gate is the filter gate the rule belongs to.
	gate model.GateID
	// object and origin are the policy and the place of the rule in it.
	object model.ObjectKey
	origin model.Origin
}

// peer is a rule's peer; block is set for a prefix peer.
type peer struct {
	model.Peer
	block *block
}

// block is what an ipBlock, its cidr less its except blocks, matches.
type block struct {
	// pod is the match against any pod.
	pod match
	// network says, by network class slot, whether the block holds the class.
	// It is exact for every class that is evaluated, which prefix cuts keep
	// wholly inside or outside.
	network []bool
}

// filterStep is the policies of one direction that select one workload.
type filterStep struct {
	// gates are the policies in ID order; one without rules still isolates.
	gates []model.GateOrigin
	rules []*rule
}

// cniVPC is the ClusterProfile.CNI of the AWS VPC CNI.
const cniVPC = "vpc-cni"

// podIndex compiles the rules and selects each workload's.
type podIndex struct {
	space sets.Space
	// pods is the pod address space, empty when unknown.
	pods    sets.AddrSet
	toggle  model.Toggle
	classes []sets.AddrSet
	blocks  map[string]*block
}

// indexTargets gives every workload node its policy rules, port names and
// mismatched ports, and records the labels of the workload namespaces. It
// also returns the egress rules of every policy, selected or not. Its cost is
// O(workloads × policies of the namespace + distinct ipBlocks × network
// classes).
func (p *prepared) indexTargets(space sets.Space) (egress []*rule) {
	x := &podIndex{
		space:  space,
		pods:   space.Addrs(p.profile.PodCIDRs...),
		toggle: p.profile.IPBlockAppliesToPods,
		blocks: map[string]*block{},
	}
	for _, n := range p.nodes {
		if n.workload == nil {
			n.slot = len(x.classes)
			x.classes = append(x.classes, n.classSets...)
		}
	}
	policies := map[string][]policy{}
	for _, g := range p.gates {
		if g.Type != model.GateFilter || g.Layer != model.LayerKubernetes || g.Target.Pods == nil {
			continue
		}
		compiled := x.policy(g)
		if g.Direction == model.Egress {
			egress = append(egress, compiled.rules...)
		}
		policies[g.Target.Pods.Namespace] = append(policies[g.Target.Pods.Namespace], compiled)
	}
	p.views = map[string]labelView{}
	for _, n := range p.nodes {
		if n.workload == nil {
			continue
		}
		p.views[n.Namespace] = p.labels.view(n.Namespace)
		n.ports = portNames(n.workload)
		n.selectPolicies(policies[n.Namespace])
		if p.profile.CNI == cniVPC {
			n.mismatched = mismatchedPorts(n.Services)
		}
	}
	return egress
}

// policy is a compiled filter gate.
type policy struct {
	direction model.Direction
	selector  model.LabelSelector
	origin    model.GateOrigin
	rules     []*rule
}

func (x *podIndex) policy(g model.Gate) policy {
	out := policy{direction: g.Direction, selector: g.Target.Pods.Selector, origin: gateOrigin(g)}
	for _, r := range g.Rules {
		compiled := &rule{ports: r.Ports, named: r.NamedPorts, gate: g.ID, object: g.Object, origin: r.Origin}
		for _, q := range r.Peers {
			c := peer{Peer: q}
			if q.Prefix.IsValid() {
				c.block = x.block(q)
			}
			compiled.peers = append(compiled.peers, c)
		}
		out.rules = append(out.rules, compiled)
	}
	return out
}

func gateOrigin(g model.Gate) model.GateOrigin {
	return model.GateOrigin{ID: g.ID, Object: g.Object, Origin: g.Origin}
}

// block returns what the ipBlock of q matches, computed once per distinct
// block.
func (x *podIndex) block(q model.Peer) *block {
	var key strings.Builder
	key.WriteString(q.Prefix.String())
	for _, e := range q.Except {
		key.WriteString(" " + e.String())
	}
	if b, ok := x.blocks[key.String()]; ok {
		return b
	}
	addrs := x.space.Addrs(q.Prefix).Diff(x.space.Addrs(q.Except...))
	b := &block{pod: x.podMatch(addrs), network: make([]bool, len(x.classes))}
	for i, class := range x.classes {
		b.network[i] = !class.IsEmpty() && class.Diff(addrs).IsEmpty()
	}
	x.blocks[key.String()] = b
	return b
}

// podMatch is whether an ipBlock of these addresses matches a pod, whose
// address is not known before deployment.
func (x *podIndex) podMatch(addrs sets.AddrSet) match {
	switch {
	case x.toggle == model.ToggleOff:
		return matchNo
	case x.pods.IsEmpty():
		return maybeBecause(model.ReasonPodAddressesUnknown)
	case addrs.Intersect(x.pods).IsEmpty():
		return matchNo
	case x.toggle != model.ToggleOn:
		return maybeBecause(model.ReasonIPBlockPodMatchUnknown)
	case x.pods.Diff(addrs).IsEmpty():
		return matchYes
	}
	return maybeBecause(model.ReasonPodAddressesUnknown)
}

// selectPolicies adds to the steps of a workload node the policies of its
// namespace that select it.
func (n *node) selectPolicies(policies []policy) {
	labels := labelView{labels: n.Labels}
	for _, q := range policies {
		if labels.selects(q.selector).t != yes {
			continue
		}
		step := &n.ingress
		if q.direction == model.Egress {
			step = &n.egress
		}
		step.gates = append(step.gates, q.origin)
		step.rules = append(step.rules, q.rules...)
	}
}

// portNumber is one port of one protocol.
type portNumber struct {
	protocol model.Protocol
	port     uint16
}

// mismatchedPorts returns the target ports that some Service reaches from a
// port of another number.
func mismatchedPorts(services []model.EndpointService) []portNumber {
	var out []portNumber
	for _, s := range services {
		for _, m := range s.Mappings {
			if m.TargetPort != 0 && m.TargetPort != m.Port {
				out = append(out, portNumber{m.Protocol, m.TargetPort})
			}
		}
	}
	return out
}

// unresolvedPorts warns for every named port of a rule that matches nothing:
// on ingress for each selected workload lacking it, on egress when no
// workload at all declares it. O(workloads × named ports of their rules).
func (p *prepared) unresolvedPorts(egress []*rule) []sourced {
	var out []sourced
	declared := map[namedPortKey]bool{}
	for _, n := range p.nodes {
		for name := range n.ports {
			declared[name] = true
		}
		out = append(out, n.undeclaredIngress()...)
	}
	for _, r := range egress {
		for _, name := range r.namedOnce() {
			if !declared[name] {
				out = append(out, r.unresolved(name, "no workload declares a"))
			}
		}
	}
	return out
}

// undeclaredIngress warns for each named port of an ingress rule selecting
// the workload that it does not declare.
func (n *node) undeclaredIngress() []sourced {
	var out []sourced
	for _, r := range n.ingress.rules {
		for _, name := range r.namedOnce() {
			if _, ok := n.ports[name]; !ok {
				out = append(out, r.unresolved(name, "workload "+string(n.Key)+" declares no"))
			}
		}
	}
	return out
}

// namedOnce returns the named ports of r without repeats.
func (r *rule) namedOnce() []namedPortKey {
	var out []namedPortKey
	for _, p := range r.named {
		for _, protocol := range protocolsOf(p.Protocol) {
			if key := (namedPortKey{protocol, p.Name}); !slices.Contains(out, key) {
				out = append(out, key)
			}
		}
	}
	return out
}

func (r *rule) unresolved(name namedPortKey, who string) sourced {
	origin := r.origin
	return sourced{model.Problem{
		Reason: model.ReasonNamedPortUnresolved, Subject: string(r.object),
		Message: fmt.Sprintf("%s %s port named %q", who, name.protocol, name.name),
		Origin:  &origin,
	}, origin.Source}
}

// protocolsOf returns the modeled protocols p stands for.
func protocolsOf(p model.Protocol) []model.Protocol {
	if p == model.ProtocolAll {
		return []model.Protocol{model.ProtocolTCP, model.ProtocolUDP}
	}
	return []model.Protocol{p}
}
