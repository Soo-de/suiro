// Package aws implements core.Adapter for AWS network objects. It restates
// them as model gates with AWS semantics: Security Groups are stateful,
// additive allow lists; Network ACLs are stateless, numbered, first-match
// rule lists per direction; route tables decide whether a path exists at
// all. It also emits the topology (VPCs, subnets, interfaces, NAT gateways),
// the AWS-side endpoints, and the cluster profile values EKS reveals (node
// groups, VPC CNI settings, Fargate profiles). It restates and core decides:
// it writes no VPC CNI default, and what AWS does not tell stays unknown or
// becomes a problem.
//
// An RDS DB instance becomes a model.ResourceDatabase endpoint placed by its
// own record: the subnets of its subnet group in its zones, and its VPC
// Security Groups. Its interfaces are not matched to it. An EC2 instance
// becomes a model.ResourceInstance endpoint named by its instance ID, whose
// interfaces are the ones its record names, unless it is a node of the
// cluster. A node is never an endpoint, only a place where workloads run,
// mapped to its node group and the Security Groups it carries. Nodes are
// told by several signs: cluster name tags of EKS, Kubernetes and the VPC
// CNI, and the autoscaling groups of the managed node groups.
//
// Protocol "-1" becomes model.ProtocolAll. IPv6 fields are not kept, so a
// Security Group rule left with no IPv4 range, group or prefix list, a
// Network ACL entry without a CidrBlock and a route without an IPv4
// destination were IPv6 and are dropped, as are rules of protocols outside
// the model; a rule dropped that way raises model.ReasonRuleOutsideModel.
//
// Some objects can affect no connection and leave neither output nor problem:
// a Network ACL no subnet uses, a route table that no subnet or gateway uses
// and that is not the main table, a deleted or failed NAT gateway no active
// route names, an instance without an interface, and a node group when the
// snapshot has no cluster object, or only an invalid one. The EKS cluster
// object has no output of its own.
//
// These kept fields have no output either: GroupName, IsDefault, the EKS
// Version, ServiceIpv4Cidr, the cluster's subnets and security groups,
// RemoteAccessSecurityGroup, ENABLE_PREFIX_DELEGATION, and a database's
// Endpoint.Port and PubliclyAccessible.
package aws
