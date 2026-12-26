package packed

import (
	"slices"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// keeps reports whether every set field of f holds for p.
func (a *Analysis) keeps(f store.PathFilter, p model.Path) bool {
	k := p.Key
	source, destination := a.ends[k.Source], a.ends[k.Destination]
	inNodeGroups := func(e end) bool {
		return slices.ContainsFunc(e.nodeGroups, func(g string) bool { return slices.Contains(f.NodeGroups, g) })
	}
	return (len(f.Namespaces) == 0 || inList(f.Namespaces, source.namespace) || inList(f.Namespaces, destination.namespace)) &&
		(len(f.NodeGroups) == 0 || inNodeGroups(source) || inNodeGroups(destination)) &&
		(len(f.SourceNamespaces) == 0 || inList(f.SourceNamespaces, source.namespace)) &&
		(len(f.DestinationNamespaces) == 0 || inList(f.DestinationNamespaces, destination.namespace)) &&
		(f.Endpoint == "" || k.Source == f.Endpoint || k.Destination == f.Endpoint) &&
		(f.Source == "" || k.Source == f.Source) &&
		(f.Destination == "" || k.Destination == f.Destination) &&
		(f.Ports == nil || overlap(*f.Ports, k.Ports)) &&
		(len(f.Verdicts) == 0 || slices.Contains(f.Verdicts, p.Verdict))
}

// inList reports whether namespace, empty for an end that is no workload, is
// one of list.
func inList(list []string, namespace string) bool {
	return namespace != "" && slices.Contains(list, namespace)
}

// overlap reports whether the filter's ports and a path's share a port.
func overlap(filter, path model.PortRange) bool {
	return (filter.Protocol == model.ProtocolAll || filter.Protocol == path.Protocol) &&
		filter.From <= path.To && path.From <= filter.To
}
