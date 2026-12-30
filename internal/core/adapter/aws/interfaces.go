package aws

import (
	"net/netip"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

// nodeInterfaceTag marks, whatever its value, an interface that carries pod
// addresses.
const nodeInterfaceTag = "node.k8s.amazonaws.com/instance_id"

func (t *translation) interfaces(n nodes) {
	instances := make(map[string]bool, len(t.in.instances))
	for _, i := range t.in.instances {
		instances[i.body.InstanceId] = true
	}
	for _, i := range t.in.interfaces {
		b := i.body
		out := model.Interface{
			ID: b.NetworkInterfaceId, Subnet: b.SubnetId, SecurityGroups: b.securityGroups(),
			Kind: classify(b, n, instances), Instance: b.instance(), Origin: i.object.Origin,
		}
		var private, public []netip.Addr
		for _, a := range b.PrivateIpAddresses {
			if a.PrivateIpAddress != nil && a.PrivateIpAddress.IsValid() {
				private = append(private, a.PrivateIpAddress.Addr)
			}
			if a.Association != nil && a.Association.PublicIp != nil && a.Association.PublicIp.IsValid() {
				public = append(public, a.Association.PublicIp.Addr)
			}
		}
		out.PrivateIPs = sortedAddresses(private)
		if public != nil {
			out.PublicIPs = sortedAddresses(public)
		}
		_, out.PodAddresses = tagMap(b.TagSet)[nodeInterfaceTag]
		if !out.PodAddresses {
			var prefixes []netip.Prefix
			for _, p := range b.Ipv4Prefixes {
				if p.Ipv4Prefix != nil && p.Ipv4Prefix.IsValid() {
					prefixes = append(prefixes, p.Ipv4Prefix.Prefix)
				}
			}
			if prefixes != nil {
				out.Prefixes = sortedPrefixes(prefixes)
			}
		}
		group, onNode := n.group[out.Instance]
		out.NodeGroup = group
		if out.Kind == model.InterfaceUnknown {
			t.flag(i.object, model.ReasonInterfaceUseUnknown, "", "nothing says what uses the interface")
		}
		if b.InterfaceType == "branch" || b.InterfaceType == "trunk" && onNode {
			t.flag(i.object, model.ReasonPodSecurityGroups, "", "the interface serves Security Groups for pods")
		}
		t.fragment.Network.Interfaces = append(t.fragment.Network.Interfaces, out)
	}
}

// classify tells what uses an interface. The order of the tests matters: what it
// is attached to says more than its type, and its type more than its
// description. instances holds the IDs of the snapshot's instances.
func classify(ni interfaceBody, n nodes, instances map[string]bool) model.InterfaceKind {
	ours := n.cluster != "" && tagMap(ni.TagSet)[eniClusterTag] == n.cluster
	if id := ni.instance(); id != "" {
		_, node := n.group[id]
		switch {
		case node:
			return model.InterfaceNode
		case instances[id]:
			return model.InterfaceInstance
		case ours:
			return model.InterfaceNode
		}
		return model.InterfaceUnknown
	}
	switch ni.InterfaceType {
	case "nat_gateway", "natGateway":
		return model.InterfaceNATGateway
	case "load_balancer", "network_load_balancer", "gateway_load_balancer":
		return model.InterfaceLoadBalancer
	case "vpc_endpoint", "gateway_load_balancer_endpoint":
		return model.InterfaceVPCEndpoint
	case "lambda", "efs", "evs", "quicksight", "transit_gateway", "api_gateway_managed",
		"global_accelerator_managed", "iot_rules_managed", "aws_codestar_connections_managed",
		"ec2_instance_connect_endpoint":
		return model.InterfaceOther
	}
	// Anyone can write a description; only a service's own is read.
	if ni.RequesterManaged {
		switch {
		case strings.HasPrefix(ni.Description, "ELB "):
			return model.InterfaceLoadBalancer
		case ni.Description == "RDSNetworkInterface":
			return model.InterfaceDatabase
		case strings.HasPrefix(ni.Description, "Amazon EKS "):
			return model.InterfaceOther
		}
	}
	if ours {
		return model.InterfaceNode
	}
	return model.InterfaceUnknown
}
