package model

import (
	"net/netip"
	"slices"
)

// Protocol is a transport protocol of the connection space. The connection
// space is TCP and UDP over IPv4. An element of a rule for another protocol
// (an ICMP or SCTP port, another IP protocol number) touches no connection
// in it, so adapters drop that element; a rule left without ports is dropped
// whole with ReasonRuleOutsideModel, never kept as a rule for every port.
type Protocol string

const (
	ProtocolTCP Protocol = "tcp"
	ProtocolUDP Protocol = "udp"
	// ProtocolAll means every modeled protocol, today TCP and UDP; when a
	// protocol joins the model, ProtocolAll grows with it and
	// AlgorithmVersion is raised. It appears only in
	// rules whose source says "every protocol" ("-1" in AWS). An omitted
	// Kubernetes protocol is TCP, the API server's default, never
	// ProtocolAll.
	ProtocolAll Protocol = "all"
)

// PortRange is an inclusive range of destination ports of one protocol,
// From ≤ To. Every port of a protocol is From 0, To 65535.
type PortRange struct {
	Protocol Protocol `json:"protocol"`
	From     uint16   `json:"from"`
	To       uint16   `json:"to"`
}

// AllPorts is every port of every modeled protocol: the explicit form a rule
// uses for "all ports", never an empty Ports list.
func AllPorts() PortRange { return PortRange{Protocol: ProtocolAll, From: 0, To: 65535} }

// NamedPort is a NetworkPolicy or Service port given by name. It is resolved
// against the destination workload's ContainerPort names; a name no
// container declares matches nothing (ReasonNamedPortUnresolved warns).
type NamedPort struct {
	Protocol Protocol `json:"protocol"`
	Name     string   `json:"name"`
}

// LabelSelector is a Kubernetes label selector: every MatchLabels pair and
// every MatchExpressions requirement must hold. An empty selector matches
// everything; where a nil selector means something else, the field that
// holds it says so.
type LabelSelector struct {
	MatchLabels      map[string]string  `json:"matchLabels,omitempty"`
	MatchExpressions []LabelRequirement `json:"matchExpressions,omitempty"`
}

// LabelRequirement is one selector expression. Operator is In, NotIn,
// Exists or DoesNotExist; node selector terms also allow Gt and Lt.
type LabelRequirement struct {
	Key      string   `json:"key"`
	Operator string   `json:"operator"`
	Values   []string `json:"values,omitempty"`
}

// Workload is the set of pods one controller (Deployment, StatefulSet,
// DaemonSet, ReplicaSet, Job, CronJob) or a standalone Pod creates, as git
// declares it. It is an endpoint before core resolves its placement.
type Workload struct {
	// Key is the controller's ObjectKey; it is also the endpoint's key.
	Key       EndpointKey       `json:"key"`
	Kind      ObjectKind        `json:"kind"`
	Namespace string            `json:"namespace"`
	Name      string            `json:"name"`
	PodLabels map[string]string `json:"podLabels,omitempty"`
	Ports     []ContainerPort   `json:"ports,omitempty"`
	Placement Placement         `json:"placement"`
	// HostNetwork pods share the node's network namespace; NetworkPolicy
	// does not hold for them as written (ReasonHostNetwork).
	HostNetwork bool   `json:"hostNetwork,omitempty"`
	Origin      Origin `json:"origin"`
}

// ContainerPort is one port a container declares.
type ContainerPort struct {
	Container string   `json:"container"`
	Name      string   `json:"name,omitempty"`
	Port      uint16   `json:"port"`
	Protocol  Protocol `json:"protocol"`
	// HostPort also exposes the port on the node's address, a path the
	// model does not follow (ReasonHostPort).
	HostPort uint16 `json:"hostPort,omitempty"`
}

// Placement is what limits where a workload's pods can run; core derives
// the workload's placement classes from it and the node groups.
type Placement struct {
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// NodeTerms are the required node affinity terms; a node must match at
	// least one. Preferred terms do not limit placement and are not kept.
	NodeTerms   []NodeSelectorTerm `json:"nodeTerms,omitempty"`
	Tolerations []Toleration       `json:"tolerations,omitempty"`
	// NodeName pins the pods to one node, which git cannot map to a node
	// group (ReasonPlacementUnknown).
	NodeName string `json:"nodeName,omitempty"`
	// PodAffinity and PodAntiAffinity are the required terms only; they
	// decide whether two workloads can share a node.
	PodAffinity     []PodAffinityTerm `json:"podAffinity,omitempty"`
	PodAntiAffinity []PodAffinityTerm `json:"podAntiAffinity,omitempty"`
}

// NodeSelectorTerm holds when every requirement holds on the node's labels.
type NodeSelectorTerm struct {
	MatchExpressions []LabelRequirement `json:"matchExpressions"`
}

// Toleration lets pods run on nodes with a matching taint.
type Toleration struct {
	Key      string `json:"key,omitempty"`
	Operator string `json:"operator,omitempty"`
	Value    string `json:"value,omitempty"`
	Effect   string `json:"effect,omitempty"`
}

// PodAffinityTerm is a required pod (anti-)affinity term.
type PodAffinityTerm struct {
	LabelSelector     *LabelSelector `json:"labelSelector,omitempty"`
	Namespaces        []string       `json:"namespaces,omitempty"`
	NamespaceSelector *LabelSelector `json:"namespaceSelector,omitempty"`
	TopologyKey       string         `json:"topologyKey"`
}

// Namespace is a Kubernetes namespace and the labels namespaceSelectors
// match. A source declares a namespace when it holds a Namespace object for
// it; an object uses a namespace when its metadata.namespace names it.
//
// A namespace's labels come from the first of these that has it:
//  1. a Namespace object a git source declares, at the revision the
//     analysis reads that source, so a pull request's change counts; it
//     wins over the cluster, which shows the state before deployment;
//  2. the latest read of the cluster (a SourceCluster snapshot), unless it
//     is stale (ReasonClusterReadStale) or an input-level problem of the
//     cluster source makes it unusable;
//  3. ClusterProfile.NamespaceLabels, entered by an admin.
//
// Two git sources that declare one namespace with different labels make its
// labels unknown (ReasonNamespaceLabelsConflict); equal labels are no
// conflict. The automatic kubernetes.io/metadata.name label is always
// known; a namespace none of the three has has no other known label
// (ReasonNamespaceLabelsUnknown).
type Namespace struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
	Origin Origin            `json:"origin"`
}

// Network is the AWS topology one aws snapshot describes.
type Network struct {
	VPCs        []VPC        `json:"vpcs,omitempty"`
	Subnets     []Subnet     `json:"subnets,omitempty"`
	Interfaces  []Interface  `json:"interfaces,omitempty"`
	NATGateways []NATGateway `json:"natGateways,omitempty"`
}

// VPC is an AWS VPC and its IPv4 CIDRs; traffic inside them follows the
// local route.
type VPC struct {
	ID     string         `json:"id"`
	CIDRs  []netip.Prefix `json:"cidrs"`
	Origin Origin         `json:"origin"`
}

// Subnet is an AWS subnet.
type Subnet struct {
	ID   string       `json:"id"`
	VPC  string       `json:"vpc"`
	CIDR netip.Prefix `json:"cidr"`
	Zone string       `json:"zone"`
	// MapPublicIP says instances launched here get a public IPv4 address.
	MapPublicIP bool `json:"mapPublicIP,omitempty"`
	// PodUse restates the subnet's tags; what they do depends on
	// ClusterProfile.CNIVersion. From v1.22.2, excluded and other-cluster give
	// new pods no address, even on nodes of the subnet. Before it, or with the
	// version unknown, both must be read as included: an older VPC CNI takes
	// any subnet that has the tag, whatever its value. "" is an untagged
	// subnet: pods take addresses there only on nodes of the subnet or on
	// interfaces already in it. In every case pods that already have an address
	// keep it.
	PodUse PodUse `json:"podUse,omitempty"`
	Origin Origin `json:"origin"`
}

// PodUse is how a subnet's tags direct the VPC CNI.
type PodUse string

const (
	PodUseIncluded     PodUse = "included"      // pods of nodes in the same zone can take addresses here
	PodUseExcluded     PodUse = "excluded"      // tagged 0
	PodUseOtherCluster PodUse = "other-cluster" // tagged for pods, but only of other clusters
)

// InterfaceKind is what an elastic network interface belongs to.
type InterfaceKind string

const (
	InterfaceNode         InterfaceKind = "node"
	InterfaceDatabase     InterfaceKind = "database"
	InterfaceLoadBalancer InterfaceKind = "load-balancer"
	InterfaceNATGateway   InterfaceKind = "nat-gateway"
	InterfaceVPCEndpoint  InterfaceKind = "vpc-endpoint"
	InterfaceInstance     InterfaceKind = "instance"
	// InterfaceOther: AWS names a use the model has no endpoint for (an EKS
	// control plane, a Lambda function).
	InterfaceOther InterfaceKind = "other"
	// InterfaceUnknown: nothing AWS says tells what uses the interface
	// (ReasonInterfaceUseUnknown).
	InterfaceUnknown InterfaceKind = "unknown"
)

// Interface is an elastic network interface: where Security Groups attach
// and where an AWS endpoint's addresses live.
type Interface struct {
	ID             string   `json:"id"`
	Subnet         string   `json:"subnet"`
	SecurityGroups []string `json:"securityGroups"`
	// PrivateIPs are its addresses, without the pod addresses PodAddresses
	// speaks of.
	PrivateIPs []netip.Addr `json:"privateIPs"`
	// PodAddresses says a VPC CNI, of this or another cluster, gives pods
	// addresses on this interface. They are not kept, so a rule that covers
	// only part of the subnet cannot be decided from PrivateIPs.
	PodAddresses bool `json:"podAddresses,omitempty"`
	// Prefixes are prefixes delegated to the interface; none are kept where
	// PodAddresses is set.
	Prefixes []netip.Prefix `json:"prefixes,omitempty"`
	// PublicIPs are the public addresses of PrivateIPs. On a node, one beyond
	// the primary address belongs to a pod.
	PublicIPs []netip.Addr  `json:"publicIPs,omitempty"`
	Kind      InterfaceKind `json:"kind"`
	// Instance is the attached EC2 instance, if any.
	Instance string `json:"instance,omitempty"`
	// NodeGroup is the NodeGroup.Name of the node the interface is attached to;
	// "" on any other interface, and on a node's whose node is not known.
	NodeGroup string `json:"nodeGroup,omitempty"`
	Origin    Origin `json:"origin"`
}

// NATGateway is an AWS NAT gateway. A public one lets its subnet's
// neighbors reach the internet and accepts nothing initiated from outside.
type NATGateway struct {
	ID        string       `json:"id"`
	Subnet    string       `json:"subnet"`
	Public    bool         `json:"public"`
	PublicIPs []netip.Addr `json:"publicIPs,omitempty"`
	Origin    Origin       `json:"origin"`
}

// ResourceKind is the kind of an AWS-side endpoint.
type ResourceKind string

const (
	ResourceDatabase     ResourceKind = "database"
	ResourceLoadBalancer ResourceKind = "load-balancer"
	// ResourceInstance is an EC2 instance that is not a node of the
	// cluster. A node is never an endpoint, only a place where workloads
	// run.
	ResourceInstance ResourceKind = "instance"
	ResourceOther    ResourceKind = "other"
)

// Resource is an AWS-side endpoint (a database, a load balancer, a server)
// made of one or more interfaces, or placed by its own record. Each interface,
// or each of Subnets, is one of its placement classes, the way a node group is
// for a workload.
type Resource struct {
	Key        EndpointKey  `json:"key"`
	Kind       ResourceKind `json:"kind"`
	Name       string       `json:"name"`
	Interfaces []string     `json:"interfaces"`
	// Subnets and SecurityGroups place a resource whose interfaces AWS does not
	// name (a database): it is in one of Subnets and carries SecurityGroups.
	// Interfaces is then empty.
	Subnets        []string `json:"subnets,omitempty"`
	SecurityGroups []string `json:"securityGroups,omitempty"`
	// Tags are the tags the snapshot holds of the RDS or EC2 instance the
	// resource is: those under ClusterProfile.KeptTagKeys and, for an EC2
	// instance, the ones that tell a node (see KeptFields). Core copies only
	// the former to Endpoint.Tags. Nil for a resource made of interfaces alone.
	Tags   map[string]string `json:"tags,omitempty"`
	Origin Origin            `json:"origin"`
}

// NodeGroup is a group of nodes pods can be placed on. Subnets are where its
// nodes start; their pods can also take addresses in other subnets of the same
// zone (see Subnet.PodUse).
// Name is the EKS managed node group's name. The aws adapter names other nodes
// "karpenter/<pool>", "autoscaling/<group>", "nodes/auto-mode" or
// "nodes/self-managed"; no EKS name holds a "/".
type NodeGroup struct {
	Name    string   `json:"name"`
	Subnets []string `json:"subnets"`
	// Complete says Subnets lists every subnet a node of the group can start
	// in: an EKS managed group, whose nodes are only those of its autoscaling
	// group. False means that is not known.
	Complete bool `json:"complete,omitempty"`
	// SecurityGroups are the groups on the nodes' interfaces; without pod
	// Security Groups, pods use them. Empty means unknown: no node to read them
	// from, or nodes that share none. Where nodes differ, only the ones all of
	// them carry (ReasonNodeSecurityGroupsMixed).
	SecurityGroups []string `json:"securityGroups"`
	// Labels and Taints are the ones set through EKS; a node can have more, so
	// a missing one is not known to be absent.
	Labels map[string]string `json:"labels,omitempty"`
	Taints []Taint           `json:"taints,omitempty"`
}

// FargateProfile runs the pods any of its selectors matches on Fargate, each on
// its own machine.
type FargateProfile struct {
	Name      string            `json:"name"`
	Selectors []FargateSelector `json:"selectors,omitempty"`
}

// FargateSelector matches pods of Namespace that carry every label. Namespace,
// label keys and label values may hold the wildcards * and ?.
type FargateSelector struct {
	Namespace string            `json:"namespace"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// Taint keeps pods without a matching Toleration off a node group.
type Taint struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect"`
}

// Toggle is a three-valued setting: on, off or unknown. Unknown is never
// read as either: an empty field is never taken as a setting.
type Toggle string

const (
	ToggleUnknown Toggle = ""
	ToggleOn      Toggle = "on"
	ToggleOff     Toggle = "off"
)

// ProfileSource says where a cluster profile value came from, so results
// can name their assumptions.
type ProfileSource string

const (
	ProfileFromAWS   ProfileSource = "aws"
	ProfileFromAdmin ProfileSource = "admin"
)

// ClusterProfile is the cluster settings an analysis rests on. Values read
// from AWS win; an admin fills what AWS cannot tell, and an admin value
// that disagrees with a read one raises ReasonProfileConflict.
type ClusterProfile struct {
	// CNI is the network plugin: "vpc-cni", "calico", "cilium"; "" unknown.
	CNI string `json:"cni,omitempty"`
	// CNIVersion is the version EKS reports for the VPC CNI add-on
	// ("v1.23.3-eksbuild.2"); "" is unknown, as for a CNI installed without the
	// add-on.
	CNIVersion string `json:"cniVersion,omitempty"`
	// SubnetDiscovery off: new interfaces are made only in the node's own
	// subnet, but pods keep using interfaces already in another. Unknown:
	// tagged subnets are possible places. It exists from v1.18.0.
	SubnetDiscovery Toggle `json:"subnetDiscovery,omitempty"`
	// NetworkPolicyEnforcement says whether NetworkPolicies are enforced at
	// all. The VPC CNI does not enforce them by default. An aws snapshot
	// reveals only on: with the VPC CNI's agent off, another plugin may
	// enforce them.
	NetworkPolicyEnforcement Toggle `json:"networkPolicyEnforcement,omitempty"`
	// NetworkPolicyMode is the VPC CNI mode, "standard" or "strict".
	NetworkPolicyMode string `json:"networkPolicyMode,omitempty"`
	PodSecurityGroups Toggle `json:"podSecurityGroups,omitempty"`
	// ExternalSNAT off (the VPC CNI default) means pod traffic leaving the
	// VPC takes the node's address and Security Groups, except toward
	// ExcludeSNATCIDRs; on means it keeps the pod's address. Unknown makes
	// the steps after the VPC boundary Undetermined (ReasonSNATUnknown).
	ExternalSNAT Toggle `json:"externalSNAT,omitempty"`
	// ExcludeSNATCIDRs are destinations outside the VPC toward which the VPC
	// CNI does not translate (AWS_VPC_K8S_CNI_EXCLUDE_SNAT_CIDRS, for
	// peered or transit networks). It matters only with ExternalSNAT off,
	// where an empty list means none: an entered profile that sets off must
	// write the list, even empty.
	ExcludeSNATCIDRs []netip.Prefix `json:"excludeSNATCIDRs,omitempty"`
	CustomNetworking Toggle         `json:"customNetworking,omitempty"`
	// EphemeralPorts are the client ports pods use for outgoing
	// connections, which stateless filters must let back in. Nil means the
	// Linux default 32768-60999.
	EphemeralPorts *PortRange `json:"ephemeralPorts,omitempty"`
	// NodeGroups are the places pods can run. Nil means unknown
	// (ReasonPlacementUnknown) when the environment has an AWS layer, and
	// does not matter when it has none. The list itself is never known to be
	// complete from AWS: a Karpenter pool or self-managed group with no running
	// node is not in it.
	NodeGroups []NodeGroup `json:"nodeGroups,omitempty"`
	// FargateProfiles: nil means none, or none read.
	FargateProfiles []FargateProfile `json:"fargateProfiles,omitempty"`
	// PodCIDRs are the ranges pod addresses come from; nil means unknown
	// (ReasonPodAddressesUnknown). An admin enters them where the cluster
	// sets them (a kubeadm pod network CIDR); with the VPC CNI, pods take
	// VPC addresses, which the aws snapshot reveals.
	PodCIDRs []netip.Prefix `json:"podCIDRs,omitempty"`
	// IPBlockAppliesToPods says whether a NetworkPolicy ipBlock matches pod
	// addresses at all, which Kubernetes leaves to the network plugin;
	// unknown makes such matches Undetermined
	// (ReasonIPBlockPodMatchUnknown).
	IPBlockAppliesToPods Toggle `json:"ipBlockAppliesToPods,omitempty"`
	// NotInternet are public ranges the organization uses internally. They
	// leave EndpointInternet and join the external private address space.
	// Nil adds none.
	NotInternet []netip.Prefix `json:"notInternet,omitempty"`
	// PrivateNetworks name parts of the external private address space (an
	// office VPN, a peered network), each its own endpoint
	// "external-private:<Name>"; the rest stays in EndpointExternalPrivate.
	// Nil names none.
	PrivateNetworks []NamedNetwork `json:"privateNetworks,omitempty"`
	// LinkLocalNetworks name parts of the link-local block (the instance
	// metadata service at 169.254.169.254/32), each its own endpoint
	// "link-local:<Name>"; the rest stays in EndpointLinkLocal. Nil names
	// none.
	LinkLocalNetworks []NamedNetwork `json:"linkLocalNetworks,omitempty"`
	// NamespaceLabels are labels an admin enters by namespace name, the last
	// of the sources Namespace lists: used only for a namespace that no git
	// source declares and no usable cluster read holds, as when the cluster
	// cannot be read or its read is stale. Nil adds none.
	NamespaceLabels map[string]map[string]string `json:"namespaceLabels,omitempty"`
	// KeptTagKeys are the AWS tag keys whose tags cloud-collector keeps on
	// the RDS and EC2 instances it reads, so EndpointSelector.Tags can match
	// them; every other tag, except the ones KeptFields lists, is dropped
	// before it leaves cloud-collector. Tags can hold anything, so nil adds
	// none and adding one is the admin's choice. inputs passes the list to
	// cloud-collector (Source.KeptTagKeys), and like the whole profile it is
	// part of the fingerprint. Sorted and without repeats.
	KeptTagKeys []string `json:"keptTagKeys,omitempty"`
	// Sources names, per JSON field name above, where its value came from.
	// It is set in the merged profile an analysis assumed
	// (Analysis.Profile); in an admin-entered profile every value is the
	// admin's.
	Sources map[string]ProfileSource `json:"sources,omitempty"`
}

// NamedNetwork is a named part of an address space with a catch-all
// endpoint: of the external private space, when its Prefixes lie in
// PrivateIPv4 or ClusterProfile.NotInternet, or of the link-local block.
// Name is a DNS label (RFC 1123: 1 to 63 lowercase letters, digits and
// "-", starting and ending with a letter or digit), unique among the
// networks of its space; a profile with another name is rejected when it
// is saved, which keeps endpoint keys free of spaces (see EndpointKey).
type NamedNetwork struct {
	Name     string         `json:"name"`
	Prefixes []netip.Prefix `json:"prefixes"`
}

// SpecialPurposeIPv4 returns, sorted, the IPv4 blocks that are never the
// internet: the blocks the IANA IPv4 Special-Purpose Address Registry marks
// not globally reachable, less the blocks inside them it marks reachable,
// and multicast. ClusterProfile.NotInternet extends it per environment.
func SpecialPurposeIPv4() []netip.Prefix { return slices.Clone(specialPurposeIPv4) }

var specialPurposeIPv4 = prefixes(
	"0.0.0.0/8",      // this network
	"10.0.0.0/8",     // private use
	"100.64.0.0/10",  // shared address space
	"127.0.0.0/8",    // loopback
	"169.254.0.0/16", // link local
	"172.16.0.0/12",  // private use
	// IETF protocol assignments, 192.0.0.0/24, without 192.0.0.9/32 and
	// 192.0.0.10/32, which the registry marks globally reachable.
	"192.0.0.0/29", "192.0.0.8/32", "192.0.0.11/32", "192.0.0.12/30",
	"192.0.0.16/28", "192.0.0.32/27", "192.0.0.64/26", "192.0.0.128/25",
	"192.0.2.0/24",    // documentation
	"192.88.99.2/32",  // 6a44 relay anycast
	"192.168.0.0/16",  // private use
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // documentation
	"203.0.113.0/24",  // documentation
	"224.0.0.0/4",     // multicast
	"240.0.0.0/4",     // reserved, with the limited broadcast address
)

// PrivateIPv4 returns, sorted, the private address space an external
// private network can use: the RFC 1918 blocks and the RFC 6598 shared
// address space.
func PrivateIPv4() []netip.Prefix { return slices.Clone(privateIPv4) }

var privateIPv4 = prefixes("10.0.0.0/8", "100.64.0.0/10", "172.16.0.0/12", "192.168.0.0/16")

func prefixes(s ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(s))
	for i, p := range s {
		out[i] = netip.MustParsePrefix(p)
	}
	return out
}
