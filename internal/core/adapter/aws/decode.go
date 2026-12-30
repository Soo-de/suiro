package aws

import (
	"encoding/json"
	"fmt"
	"net/netip"

	"github.com/Soo-de/suiro/internal/model"
)

// The body types read the AWS SDK's PascalCase field names.

// cidr is an IPv4 prefix; anything else, "" included, fails to decode.
type cidr struct{ netip.Prefix }

func (c *cidr) UnmarshalText(text []byte) error {
	p, err := netip.ParsePrefix(string(text))
	if err != nil || !p.Addr().Is4() {
		return fmt.Errorf("not an IPv4 prefix: %q", text)
	}
	c.Prefix = p
	return nil
}

// address is an IPv4 address; anything else, "" included, fails to decode.
type address struct{ netip.Addr }

func (a *address) UnmarshalText(text []byte) error {
	ip, err := netip.ParseAddr(string(text))
	if err != nil || !ip.Is4() {
		return fmt.Errorf("not an IPv4 address: %q", text)
	}
	a.Addr = ip
	return nil
}

type tag struct{ Key, Value string }

// tagMap returns the tags by key, never nil.
func tagMap(tags []tag) map[string]string {
	m := make(map[string]string, len(tags))
	for _, t := range tags {
		m[t.Key] = t.Value
	}
	return m
}

type identified interface{ id() string }

type item[T any] struct {
	object model.Object
	body   T
}

// objects holds the decoded bodies, each list in ObjectKey order.
type objects struct {
	vpcs           []item[vpcBody]
	subnets        []item[subnetBody]
	natGateways    []item[natGatewayBody]
	securityGroups []item[securityGroupBody]
	acls           []item[aclBody]
	routeTables    []item[routeTableBody]
	clusters       []item[clusterBody]
}

// load adds o to list, or flags it when its body does not decode or lacks its
// own ID.
func load[T identified](t *translation, o model.Object, list *[]item[T]) {
	var body T
	if err := json.Unmarshal(o.Body, &body); err != nil || body.id() == "" {
		t.invalid(o, "")
		return
	}
	*list = append(*list, item[T]{object: o, body: body})
}

type vpcBody struct {
	VpcId                   string
	CidrBlock               cidr
	CidrBlockAssociationSet []struct{ CidrBlock cidr }
}

func (b vpcBody) id() string { return b.VpcId }

type subnetBody struct {
	SubnetId            string
	VpcId               string
	CidrBlock           cidr
	AvailabilityZone    string
	MapPublicIpOnLaunch bool
	Tags                []tag
}

func (b subnetBody) id() string { return b.SubnetId }

type natGatewayBody struct {
	NatGatewayId        string
	SubnetId            string
	ConnectivityType    string
	State               string
	NatGatewayAddresses []struct{ PublicIp, PrivateIp *address }
}

func (b natGatewayBody) id() string { return b.NatGatewayId }

type clusterBody struct {
	Name                    string
	KubernetesNetworkConfig struct{ IpFamily string }
	ComputeConfig           struct{ Enabled bool }
}

func (b clusterBody) id() string { return b.Name }

type securityGroupBody struct {
	GroupId             string
	IpPermissions       []permission
	IpPermissionsEgress []permission
}

func (b securityGroupBody) id() string { return b.GroupId }

type permission struct {
	IpProtocol       string
	FromPort, ToPort *int
	IpRanges         []struct{ CidrIp *cidr }
	UserIdGroupPairs []struct{ GroupId string }
	PrefixListIds    []struct{ PrefixListId string }
}

type aclBody struct {
	NetworkAclId string
	Associations []struct{ SubnetId string }
	Entries      []aclEntry
}

func (b aclBody) id() string { return b.NetworkAclId }

type aclEntry struct {
	RuleNumber *int
	Egress     bool
	Protocol   string
	RuleAction string
	CidrBlock  *cidr
	PortRange  *struct{ From, To *int }
}

type routeTableBody struct {
	RouteTableId string
	VpcId        string
	Associations []struct {
		Main      bool
		SubnetId  string
		GatewayId string
	}
	Routes []route
}

func (b routeTableBody) id() string { return b.RouteTableId }

type route struct {
	DestinationCidrBlock    *cidr
	DestinationPrefixListId string
	GatewayId               string
	NatGatewayId            string
	TransitGatewayId        string
	VpcPeeringConnectionId  string
	NetworkInterfaceId      string
	InstanceId              string
	LocalGatewayId          string
	CarrierGatewayId        string
	State                   string
	Origin                  string
}
