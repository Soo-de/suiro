package aws

import (
	"net/netip"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

const (
	// podSubnetTag directs the VPC CNI to use a subnet for pods, "0" not to.
	podSubnetTag = "kubernetes.io/role/cni"
	// podClusterTag, followed by a cluster name, limits podSubnetTag to it.
	podClusterTag = "cni.networking.k8s.aws/cluster/"
)

// cluster is the name of the EKS cluster object, "" without one.
func (t *translation) cluster() string {
	if len(t.in.clusters) == 0 {
		return ""
	}
	return t.in.clusters[0].body.Name
}

func (t *translation) topology() {
	t.vpcs()
	t.subnets()
	t.natGateways()
}

func (t *translation) vpcs() {
	for _, v := range t.in.vpcs {
		b := v.body
		if !b.CidrBlock.IsValid() {
			t.invalid(v.object, "")
			continue
		}
		cidrs := []netip.Prefix{b.CidrBlock.Prefix}
		for _, a := range b.CidrBlockAssociationSet {
			if a.CidrBlock.IsValid() {
				cidrs = append(cidrs, a.CidrBlock.Prefix)
			}
		}
		t.fragment.Network.VPCs = append(t.fragment.Network.VPCs,
			model.VPC{ID: b.VpcId, CIDRs: sortedPrefixes(cidrs), Origin: v.object.Origin})
	}
}

func (t *translation) subnets() {
	cluster := t.cluster()
	for _, s := range t.in.subnets {
		b := s.body
		if b.VpcId == "" || !b.CidrBlock.IsValid() || b.AvailabilityZone == "" {
			t.invalid(s.object, "")
			continue
		}
		t.fragment.Network.Subnets = append(t.fragment.Network.Subnets, model.Subnet{
			ID: b.SubnetId, VPC: b.VpcId, CIDR: b.CidrBlock.Prefix, Zone: b.AvailabilityZone,
			MapPublicIP: b.MapPublicIpOnLaunch, PodUse: podUse(b.Tags, cluster), Origin: s.object.Origin,
		})
	}
}

// podUse restates a subnet's tags; cluster is "" when the snapshot has none.
func podUse(tags []tag, cluster string) model.PodUse {
	m := tagMap(tags)
	value, tagged := m[podSubnetTag]
	switch {
	case !tagged:
		return ""
	case value == "0":
		return model.PodUseExcluded
	case cluster == "":
		return model.PodUseIncluded
	}
	others := false
	for key := range m {
		if name, ok := strings.CutPrefix(key, podClusterTag); ok {
			if name == cluster {
				return model.PodUseIncluded
			}
			others = true
		}
	}
	if others {
		return model.PodUseOtherCluster
	}
	return model.PodUseIncluded
}

// natGateways emits every gateway that exists. A deleted or failed one is only
// remembered, for the routes that still name it.
func (t *translation) natGateways() {
	for _, g := range t.in.natGateways {
		b := g.body
		if b.SubnetId == "" {
			t.invalid(g.object, "")
			continue
		}
		if b.State == "deleted" || b.State == "failed" {
			t.goneNAT[b.NatGatewayId] = true
			continue
		}
		var public []netip.Addr
		for _, a := range b.NatGatewayAddresses {
			if a.PublicIp != nil && a.PublicIp.IsValid() {
				public = append(public, a.PublicIp.Addr)
			}
		}
		if public != nil {
			public = sortedAddresses(public)
		}
		t.fragment.Network.NATGateways = append(t.fragment.Network.NATGateways, model.NATGateway{
			ID: b.NatGatewayId, Subnet: b.SubnetId, Public: b.ConnectivityType == "public",
			PublicIPs: public, Origin: g.object.Origin,
		})
	}
}
