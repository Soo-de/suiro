package core

import (
	"cmp"
	"maps"
	"net/netip"
	"slices"

	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
)

var (
	everyIPv4      = netip.MustParsePrefix("0.0.0.0/0")
	linkLocalBlock = netip.MustParsePrefix("169.254.0.0/16")
)

// node is an endpoint of the graph with what evaluation needs of it.
type node struct {
	model.Endpoint
	// workload is nil for a network endpoint.
	workload *workload
	// classSets holds the addresses of each class of a network endpoint, in
	// the order of Classes.
	classSets []sets.AddrSet
	// cutOff says a limit on the endpoint cuts off every pair with it.
	cutOff bool
	// slot is the network class slot of a network endpoint's first class (see
	// block).
	slot int
	// serviceGates are the gates of Endpoint.Services, in the same order.
	serviceGates []model.GateOrigin
	// ports are a workload's named container ports.
	ports           map[namedPortKey]uint16
	ingress, egress filterStep
	// mismatched are the ports a Service reaches from another port number,
	// recorded only where that matters to enforcement.
	mismatched []portNumber
	// reasons are those of the endpoint step on every path with this end;
	// exposed adds one on paths from the internet.
	reasons []model.ReasonCode
	exposed bool
}

// limitNeeds is what the input needs of the limits that are known before any
// pair is evaluated.
type limitNeeds struct {
	endpoints, rules int
	// prefixes is the most prefixes any endpoint within the limits needs.
	prefixes int
}

// namedPortKey is what a named port names a container port by.
type namedPortKey struct {
	protocol model.Protocol
	name     string
}

// portNames indexes a workload's named container ports; the first
// declaration of a name wins.
func portNames(w *workload) map[namedPortKey]uint16 {
	out := map[namedPortKey]uint16{}
	for _, p := range w.Ports {
		key := namedPortKey{p.Protocol, p.Name}
		if _, taken := out[key]; p.Name != "" && !taken {
			out[key] = p.Port
		}
	}
	return out
}

// buildEndpoints resolves every endpoint, sorted by Key (step 3), and cuts
// the network endpoints into placement classes, as far as the limits allow.
func buildEndpoints(space sets.Space, m merged, profile model.ClusterProfile, limits model.Limits) (
	[]*node, limitNeeds,
) {
	nodes := workloadNodes(space, m, profile.PodCIDRs)
	nodes = append(nodes, networkNodes(space, profile)...)
	slices.SortFunc(nodes, func(a, b *node) int { return cmp.Compare(a.Key, b.Key) })

	need := limitNeeds{endpoints: len(nodes)}
	for _, g := range m.gates {
		if g.Type == model.GateFilter {
			need.rules += len(g.Rules)
		}
	}
	cuts := rulePrefixes(space, m.gates)
	for i, n := range nodes {
		n.cutOff = i >= limits.Endpoints
		if n.workload != nil || n.cutOff || need.rules > limits.Rules {
			continue
		}
		partly := partlyCovering(n.classSets[0], cuts)
		need.prefixes = max(need.prefixes, len(partly))
		if len(partly) > limits.PrefixesPerEndpoint {
			n.cutOff = true
			continue
		}
		split(n, partly)
	}
	return nodes, need
}

// workloadNodes makes one endpoint per workload, with its Services and the
// single cluster class. Its cost is O(workloads × Services of the namespace).
func workloadNodes(space sets.Space, m merged, podCIDRs []netip.Prefix) []*node {
	services := map[string][]model.Gate{}
	for _, g := range m.gates {
		if g.Type == model.GateTransform && g.Target.Pods != nil {
			services[g.Target.Pods.Namespace] = append(services[g.Target.Pods.Namespace], g)
		}
	}
	pods := space.Addrs(podCIDRs...).Prefixes()
	out := make([]*node, len(m.workloads))
	for i := range m.workloads {
		w := &m.workloads[i]
		selecting, serviceGates := endpointServices(w, services[w.Namespace])
		out[i] = &node{workload: w, serviceGates: serviceGates, Endpoint: model.Endpoint{
			Key:       w.Key,
			Kind:      model.EndpointKindWorkload,
			Name:      w.Name,
			Namespace: w.Namespace,
			Labels:    maps.Clone(w.PodLabels),
			Services:  selecting,
			Classes:   []model.PlacementClass{{Name: model.ClassCluster, Addresses: slices.Clone(pods)}},
			Source:    w.source,
			Object:    model.ObjectKey(w.Key),
		}}
	}
	return out
}

// endpointServices returns the Services among gates that select w, sorted by
// name, with their target ports resolved for w, and the gate of each.
func endpointServices(w *workload, gates []model.Gate) ([]model.EndpointService, []model.GateOrigin) {
	type selected struct {
		service model.EndpointService
		gate    model.GateOrigin
	}
	var found []selected
	labels := labelView{labels: w.PodLabels}
	names := portNames(w)
	for _, g := range gates {
		if labels.selects(g.Target.Pods.Selector).t != yes {
			continue
		}
		name := string(g.Object)
		if _, namespace, object, err := g.Object.Parse(); err == nil {
			name = namespace + "/" + object
		}
		service := model.EndpointService{Name: name, Mappings: resolveMappings(g.Mappings, names)}
		found = append(found, selected{service, gateOrigin(g)})
	}
	slices.SortStableFunc(found, func(a, b selected) int { return cmp.Compare(a.service.Name, b.service.Name) })
	var out []model.EndpointService
	var origins []model.GateOrigin
	for _, f := range found {
		out = append(out, f.service)
		origins = append(origins, f.gate)
	}
	return out, origins
}

// resolveMappings returns the mappings with each target port resolved against
// a workload's port names, sorted by protocol and port, never nil.
func resolveMappings(mappings []model.PortMapping, names map[namedPortKey]uint16) []model.PortMapping {
	out := make([]model.PortMapping, len(mappings))
	for i, p := range mappings {
		switch {
		case p.TargetPortName != "":
			p.TargetPort = names[namedPortKey{p.Protocol, p.TargetPortName}]
		case p.TargetPort == 0:
			p.TargetPort = p.Port
		}
		out[i] = p
	}
	slices.SortStableFunc(out, func(a, b model.PortMapping) int {
		return cmp.Or(cmp.Compare(a.Protocol, b.Protocol), cmp.Compare(a.Port, b.Port))
	})
	return out
}

// networkNodes makes the internet and the external private and link-local
// networks, each with its address space as one class.
func networkNodes(space sets.Space, profile model.ClusterProfile) []*node {
	pods := space.Addrs(profile.PodCIDRs...)
	notInternet := space.Addrs(profile.NotInternet...)
	internet := space.Addrs(everyIPv4).
		Diff(space.Addrs(model.SpecialPurposeIPv4()...)).Diff(notInternet).Diff(pods)
	private := space.Addrs(model.PrivateIPv4()...).Union(notInternet).Diff(pods)
	linkLocal := space.Addrs(linkLocalBlock).Diff(pods)

	out := []*node{networkNode(model.EndpointInternet, model.EndpointKindInternet, internet)}
	out = append(out, namedNodes(space, model.EndpointExternalPrivate, model.EndpointKindExternalPrivate,
		private, profile.PrivateNetworks)...)
	return append(out, namedNodes(space, model.EndpointLinkLocal, model.EndpointKindLinkLocal,
		linkLocal, profile.LinkLocalNetworks)...)
}

// namedNodes splits all among the named networks, in profile order, and
// leaves the rest to the endpoint rest. Networks of one name are joined.
func namedNodes(space sets.Space, rest model.EndpointKey, kind model.EndpointKind, all sets.AddrSet,
	networks []model.NamedNetwork,
) []*node {
	taken := space.Addrs()
	parts := map[model.EndpointKey]sets.AddrSet{}
	var keys []model.EndpointKey
	for _, n := range networks {
		key := rest + ":" + model.EndpointKey(n.Name)
		part := space.Addrs(n.Prefixes...).Intersect(all).Diff(taken)
		taken = taken.Union(part)
		if held, ok := parts[key]; ok {
			part = part.Union(held)
		} else {
			keys = append(keys, key)
		}
		parts[key] = part
	}
	out := []*node{networkNode(rest, kind, all.Diff(taken))}
	for _, key := range keys {
		out = append(out, networkNode(key, kind, parts[key]))
	}
	return out
}

func networkNode(key model.EndpointKey, kind model.EndpointKind, addrs sets.AddrSet) *node {
	return &node{
		classSets: []sets.AddrSet{addrs},
		Endpoint: model.Endpoint{
			Key: key, Kind: kind, Name: string(key),
			Classes: []model.PlacementClass{{Name: string(key), Addresses: addrs.Prefixes()}},
		},
	}
}

// rulePrefixes returns the set of every distinct prefix an ipBlock of a
// filter gate names, as cidr or except block, in prefix order.
func rulePrefixes(space sets.Space, gates []model.Gate) []sets.AddrSet {
	var prefixes []netip.Prefix
	for _, g := range gates {
		if g.Type != model.GateFilter {
			continue
		}
		for _, r := range g.Rules {
			prefixes = appendRulePrefixes(prefixes, r)
		}
	}
	slices.SortFunc(prefixes, func(a, b netip.Prefix) int {
		return cmp.Or(a.Addr().Compare(b.Addr()), cmp.Compare(a.Bits(), b.Bits()))
	})
	prefixes = slices.Compact(prefixes)
	out := make([]sets.AddrSet, len(prefixes))
	for i, p := range prefixes {
		out[i] = space.Addrs(p)
	}
	return out
}

func appendRulePrefixes(out []netip.Prefix, r model.Rule) []netip.Prefix {
	for _, peer := range r.Peers {
		if !peer.Prefix.IsValid() {
			continue
		}
		for _, p := range append([]netip.Prefix{peer.Prefix}, peer.Except...) {
			if p.IsValid() && p.Addr().Is4() {
				out = append(out, p.Masked())
			}
		}
	}
	return out
}

// partlyCovering returns the cuts that hold some of addrs but not all of it.
// O(cuts) set operations.
func partlyCovering(addrs sets.AddrSet, cuts []sets.AddrSet) []sets.AddrSet {
	var out []sets.AddrSet
	for _, c := range cuts {
		if !addrs.Intersect(c).IsEmpty() && !addrs.Diff(c).IsEmpty() {
			out = append(out, c)
		}
	}
	return out
}

// split cuts the one class of a network endpoint by every cut, so that each
// cut holds a class wholly or not at all. O(cuts × classes) set operations.
func split(n *node, cuts []sets.AddrSet) {
	pieces := []sets.AddrSet{n.classSets[0]}
	for _, c := range cuts {
		pieces = splitBy(pieces, c)
	}
	if len(pieces) == 1 {
		return
	}
	// The pieces share no address, so their first addresses give class order.
	slices.SortFunc(pieces, func(a, b sets.AddrSet) int {
		return a.Prefixes()[0].Addr().Compare(b.Prefixes()[0].Addr())
	})
	n.classSets = pieces
	n.Classes = make([]model.PlacementClass, len(pieces))
	for i, p := range pieces {
		addresses := p.Prefixes()
		n.Classes[i] = model.PlacementClass{Name: string(n.Key) + " " + addresses[0].String(), Addresses: addresses}
	}
}

func splitBy(pieces []sets.AddrSet, cut sets.AddrSet) []sets.AddrSet {
	out := make([]sets.AddrSet, 0, len(pieces)+1)
	for _, p := range pieces {
		in, rest := p.Intersect(cut), p.Diff(cut)
		if in.IsEmpty() || rest.IsEmpty() {
			out = append(out, p)
		} else {
			out = append(out, in, rest)
		}
	}
	return out
}
