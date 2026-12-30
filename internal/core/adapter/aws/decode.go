package aws

import (
	"encoding/json"
	"fmt"
	"net/netip"

	"github.com/Soo-de/suiro/internal/model"
)

// The body types read the AWS SDK's PascalCase field names. Some address fields
// are never read: they are declared so that an unparsable value makes the
// object invalid.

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

	interfaces      []item[interfaceBody]
	instances       []item[instanceBody]
	nodegroups      []item[nodegroupBody]
	addons          []item[addonBody]
	fargateProfiles []item[fargateBody]
	databases       []item[databaseBody]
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

type interfaceBody struct {
	NetworkInterfaceId string
	SubnetId           string
	InterfaceType      string
	RequesterManaged   bool
	Description        string
	Groups             []struct{ GroupId string }
	PrivateIpAddresses []struct {
		PrivateIpAddress *address
		Association      *struct{ PublicIp *address }
	}
	Ipv4Prefixes []struct{ Ipv4Prefix *cidr }
	Attachment   *struct{ InstanceId string }
	TagSet       []tag
}

func (b interfaceBody) id() string { return b.NetworkInterfaceId }

// instance is the ID of the EC2 instance b is attached to, "" for none.
func (b interfaceBody) instance() string {
	if b.Attachment == nil {
		return ""
	}
	return b.Attachment.InstanceId
}

func (b interfaceBody) securityGroups() []string {
	ids := []string{}
	for _, g := range b.Groups {
		ids = append(ids, g.GroupId)
	}
	return sortedUnique(ids)
}

type instanceBody struct {
	InstanceId        string
	SubnetId          string
	PrivateIpAddress  *address
	PublicIpAddress   *address
	SecurityGroups    []struct{ GroupId string }
	NetworkInterfaces []struct{ NetworkInterfaceId string }
	Tags              []tag
}

func (b instanceBody) id() string { return b.InstanceId }

func (b instanceBody) securityGroups() []string {
	ids := []string{}
	for _, g := range b.SecurityGroups {
		ids = append(ids, g.GroupId)
	}
	return sortedUnique(ids)
}

// interfaceIDs lists the interfaces the instance's own body names.
func (b instanceBody) interfaceIDs() []string {
	var ids []string
	for _, n := range b.NetworkInterfaces {
		if n.NetworkInterfaceId != "" {
			ids = append(ids, n.NetworkInterfaceId)
		}
	}
	return sortedUnique(ids)
}

type nodegroupBody struct {
	NodegroupName string
	Subnets       []string
	Labels        map[string]string
	Taints        []struct{ Key, Value, Effect string }
	Resources     *struct {
		AutoScalingGroups []struct{ Name string }
	}
}

func (b nodegroupBody) id() string { return b.NodegroupName }

type addonBody struct {
	AddonName    string
	AddonVersion string
	// Raw, so that a setting of the wrong form loses only itself.
	ConfigurationValues json.RawMessage
}

func (b addonBody) id() string { return b.AddonName }

type fargateBody struct {
	FargateProfileName string
	Selectors          []struct {
		Namespace string
		Labels    map[string]string
	}
}

func (b fargateBody) id() string { return b.FargateProfileName }

type databaseBody struct {
	DBInstanceIdentifier      string
	AvailabilityZone          string
	SecondaryAvailabilityZone string
	MultiAZ                   bool
	VpcSecurityGroups         []struct{ VpcSecurityGroupId string }
	DBSubnetGroup             *struct {
		Subnets []struct{ SubnetIdentifier string }
	}
	TagList []tag
}

func (b databaseBody) id() string { return b.DBInstanceIdentifier }

// members lists the subnets of the database's subnet group.
func (b databaseBody) members() []string {
	var ids []string
	if b.DBSubnetGroup != nil {
		for _, s := range b.DBSubnetGroup.Subnets {
			if s.SubnetIdentifier != "" {
				ids = append(ids, s.SubnetIdentifier)
			}
		}
	}
	return sortedUnique(ids)
}
