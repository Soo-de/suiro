package recorded

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/model"
)

const (
	clusterFile    = "eks-describe-cluster.json"
	nodegroupFiles = "eks-describe-nodegroup-*.json"
	addonFile      = "eks-describe-addon-vpc-cni.json"
	fargateFiles   = "eks-describe-fargate-profile-*.json"

	noAccount = "000000000000"
)

var accountNumber = regexp.MustCompile(`^[0-9]{12}$`)

var (
	// replacements is the documentation block public addresses are rewritten into.
	replacements   = netip.MustParsePrefix("203.0.113.0/24")
	specialPurpose = model.SpecialPurposeIPv4()
)

// scrubber reads the raw files and remembers the account numbers they hold.
type scrubber struct {
	raw      fs.FS
	accounts map[string]bool
	// replaced maps each public address met to what the document holds instead.
	replaced map[netip.Addr]netip.Addr
	lists    []listed
	err      error
}

// isPublic reports whether p reaches outside the special-purpose blocks.
func isPublic(p netip.Prefix) bool {
	return !slices.ContainsFunc(specialPurpose, func(block netip.Prefix) bool {
		return block.Bits() <= p.Bits() && block.Contains(p.Addr())
	})
}

// replaceAddress rewrites the public address holder[name], if there is one.
func (s *scrubber) replaceAddress(file string, holder map[string]any, name string) error {
	text, _ := holder[name].(string)
	if text == "" {
		return nil
	}
	addr, err := netip.ParseAddr(text)
	if err != nil || !addr.Is4() {
		return fmt.Errorf("recorded: %s holds a public address that is not IPv4", file)
	}
	if !isPublic(netip.PrefixFrom(addr, addr.BitLen())) {
		return nil
	}
	to, known := s.replaced[addr]
	if !known {
		if len(s.replaced) == 1<<(32-replacements.Bits()) {
			return fmt.Errorf("recorded: %s: more public addresses than %s holds", file, replacements)
		}
		block := replacements.Addr().As4()
		block[3] = byte(len(s.replaced) & 0xff) // below the size of the /24
		to = netip.AddrFrom4(block)
		s.replaced[addr] = to
	}
	holder[name] = to.String()
	return nil
}

// replaceAddresses rewrites the public addresses of body, the reduced form of o.
func (s *scrubber) replaceAddresses(o object, body map[string]any) error {
	var list, name string
	switch o.kind {
	case model.KindInstance:
		return s.replaceAddress(o.file, body, "PublicIpAddress")
	case model.KindNetworkInterface:
		list, name = "PrivateIpAddresses", "Association"
	case model.KindNATGateway:
		list = "NatGatewayAddresses"
	default:
		return nil
	}
	elements, _ := body[list].([]any)
	for _, element := range elements {
		holder, _ := element.(map[string]any)
		if name != "" {
			holder, _ = holder[name].(map[string]any)
		}
		if err := s.replaceAddress(o.file, holder, "PublicIp"); err != nil {
			return err
		}
	}
	return nil
}

// hasPublicRange reports whether a string under v is, or lists with commas, a
// CIDR with public addresses, 0.0.0.0/0 aside.
func hasPublicRange(v any) bool {
	switch v := v.(type) {
	case map[string]any:
		for _, field := range v {
			if hasPublicRange(field) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(v, hasPublicRange)
	case string:
		for part := range strings.SplitSeq(v, ",") {
			p, err := netip.ParsePrefix(strings.TrimSpace(part))
			everything := p.Bits() == 0 && p.Addr().IsUnspecified()
			if err == nil && p.Addr().Is4() && !everything && isPublic(p) {
				return true
			}
		}
	}
	return false
}

// decode reads the file name into answer. Its errors name the file only, since
// a decoder's own may quote the content.
func (s *scrubber) decode(name string, answer any) error {
	data, err := fs.ReadFile(s.raw, name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("recorded: %s is missing: %w", name, fs.ErrNotExist)
	case err != nil:
		return fmt.Errorf("recorded: %s cannot be read", name)
	}
	var tree any
	if json.Unmarshal(data, &tree) != nil || json.Unmarshal(data, answer) != nil {
		return fmt.Errorf("recorded: %s is not the expected JSON answer", name)
	}
	s.collect(tree)
	return nil
}

// collect notes every account number under v: a string of 12 digits, or 12
// digits between two colons, as in an ARN.
func (s *scrubber) collect(v any) {
	switch v := v.(type) {
	case map[string]any:
		for key, field := range v {
			s.collect(key)
			s.collect(field)
		}
	case []any:
		for _, element := range v {
			s.collect(element)
		}
	case string:
		parts := strings.Split(v, ":")
		for i, part := range parts {
			inside := i > 0 && i < len(parts)-1
			if (inside || len(parts) == 1) && accountNumber.MatchString(part) {
				s.accounts[part] = true
			}
		}
	}
}

// blank returns v with every collected account number written as zeros.
func (s *scrubber) blank(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, field := range v {
			out[s.blankString(key)] = s.blank(field)
		}
		return out
	case []any:
		for i, element := range v {
			v[i] = s.blank(element)
		}
	case string:
		return s.blankString(v)
	}
	return v
}

func (s *scrubber) blankString(text string) string {
	for account := range s.accounts {
		text = strings.ReplaceAll(text, account, noAccount)
	}
	return text
}

// object is one item of an answer, not yet reduced.
type object struct {
	kind model.ObjectKind
	file string
	id   *string
	item any
}

func objects[T any](kind model.ObjectKind, file string, items []T, id func(T) *string) []object {
	out := make([]object, len(items))
	for i, item := range items {
		out[i] = object{kind, file, id(item), item}
	}
	return out
}

// listed is the objects of one list of the document.
type listed struct {
	name    string
	objects []object
}

// addList decodes file as an A, adds its items to the document as the list name
// and returns them. It does nothing after a failure, which s.err keeps.
func addList[A, T any](s *scrubber, name, file string, kind model.ObjectKind, items func(*A) []T, id func(T) *string) []T {
	answer := new(A)
	if s.err == nil {
		s.err = s.decode(file, answer)
	}
	if s.err != nil {
		return nil
	}
	all := items(answer)
	s.lists = append(s.lists, listed{name, objects(kind, file, all, id)})
	return all
}

// ec2Lists reads the EC2 and RDS answers, which every recording has, and
// returns the VPC ID with them.
func (s *scrubber) ec2Lists() ([]listed, string, error) {
	const vpcFile = "ec2-describe-vpcs.json"
	vpcs := addList(s, "Vpcs", vpcFile, model.KindVPC,
		func(o *ec2.DescribeVpcsOutput) []ec2types.Vpc { return o.Vpcs },
		func(o ec2types.Vpc) *string { return o.VpcId })
	var vpcID string
	if len(vpcs) == 1 {
		vpcID = aws.ToString(vpcs[0].VpcId)
	}
	addList(s, "Subnets", "ec2-describe-subnets.json", model.KindSubnet,
		func(o *ec2.DescribeSubnetsOutput) []ec2types.Subnet { return o.Subnets },
		func(o ec2types.Subnet) *string { return o.SubnetId })
	addList(s, "RouteTables", "ec2-describe-route-tables.json", model.KindRouteTable,
		func(o *ec2.DescribeRouteTablesOutput) []ec2types.RouteTable { return o.RouteTables },
		func(o ec2types.RouteTable) *string { return o.RouteTableId })
	addList(s, "SecurityGroups", "ec2-describe-security-groups.json", model.KindSecurityGroup,
		func(o *ec2.DescribeSecurityGroupsOutput) []ec2types.SecurityGroup { return o.SecurityGroups },
		func(o ec2types.SecurityGroup) *string { return o.GroupId })
	addList(s, "NetworkAcls", "ec2-describe-network-acls.json", model.KindNetworkACL,
		func(o *ec2.DescribeNetworkAclsOutput) []ec2types.NetworkAcl { return o.NetworkAcls },
		func(o ec2types.NetworkAcl) *string { return o.NetworkAclId })
	addList(s, "NetworkInterfaces", "ec2-describe-network-interfaces.json", model.KindNetworkInterface,
		func(o *ec2.DescribeNetworkInterfacesOutput) []ec2types.NetworkInterface { return o.NetworkInterfaces },
		func(o ec2types.NetworkInterface) *string { return o.NetworkInterfaceId })
	addList(s, "NatGateways", "ec2-describe-nat-gateways.json", model.KindNATGateway,
		func(o *ec2.DescribeNatGatewaysOutput) []ec2types.NatGateway { return o.NatGateways },
		func(o ec2types.NatGateway) *string { return o.NatGatewayId })
	addList(s, "Instances", "ec2-describe-instances.json", model.KindInstance,
		func(o *ec2.DescribeInstancesOutput) []ec2types.Instance {
			var flat []ec2types.Instance
			for _, r := range o.Reservations {
				flat = append(flat, r.Instances...)
			}
			return flat
		},
		func(o ec2types.Instance) *string { return o.InstanceId })
	// The RDS call cannot filter, so this answer holds every VPC's databases.
	addList(s, "DBInstances", "rds-describe-db-instances.json", model.KindDBInstance,
		func(o *rds.DescribeDBInstancesOutput) []rdstypes.DBInstance {
			var inVPC []rdstypes.DBInstance
			for _, db := range o.DBInstances {
				if db.DBSubnetGroup != nil && aws.ToString(db.DBSubnetGroup.VpcId) == vpcID {
					inVPC = append(inVPC, db)
				}
			}
			return inVPC
		},
		func(o rdstypes.DBInstance) *string { return o.DBInstanceIdentifier })
	if s.err == nil && len(vpcs) != 1 {
		return nil, "", fmt.Errorf("recorded: %s does not hold exactly one VPC", vpcFile)
	}
	return s.lists, vpcID, s.err
}

// fargateProfiles reads the profile answers there are, which need cluster.
func (s *scrubber) fargateProfiles(cluster *object) ([]object, error) {
	names, err := fs.Glob(s.raw, fargateFiles)
	if err != nil {
		return nil, fmt.Errorf("recorded: list %s: %w", fargateFiles, err)
	}
	var profiles []object
	for _, name := range names {
		var answer struct{ FargateProfile *ekstypes.FargateProfile }
		if err := s.decode(name, &answer); err != nil {
			return nil, err
		}
		if cluster == nil || answer.FargateProfile == nil {
			return nil, fmt.Errorf("recorded: %s has no %s beside it or no Fargate profile", name, clusterFile)
		}
		profiles = append(profiles, object{
			model.KindFargateProfile, name, answer.FargateProfile.FargateProfileName, answer.FargateProfile,
		})
	}
	return profiles, nil
}

// eksObjects reads the cluster, add-on and node group answers there are. The
// cluster and the add-on are nil without their file.
func (s *scrubber) eksObjects(vpcID string) (cluster, addon *object, nodegroups []object, err error) {
	var described struct{ Cluster *ekstypes.Cluster }
	switch err := s.decode(clusterFile, &described); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, nil, nil, err
	default:
		c := described.Cluster
		if c == nil || c.ResourcesVpcConfig == nil || aws.ToString(c.ResourcesVpcConfig.VpcId) != vpcID {
			return nil, nil, nil, fmt.Errorf("recorded: %s does not describe a cluster of the VPC", clusterFile)
		}
		cluster = &object{model.KindEKSCluster, clusterFile, c.Name, c}
	}

	names, err := fs.Glob(s.raw, nodegroupFiles)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("recorded: list %s: %w", nodegroupFiles, err)
	}
	for _, name := range names {
		var answer struct{ Nodegroup *ekstypes.Nodegroup }
		if err := s.decode(name, &answer); err != nil {
			return nil, nil, nil, err
		}
		if cluster == nil || answer.Nodegroup == nil {
			return nil, nil, nil, fmt.Errorf("recorded: %s has no %s beside it or no node group", name, clusterFile)
		}
		nodegroups = append(nodegroups,
			object{model.KindNodegroup, name, answer.Nodegroup.NodegroupName, answer.Nodegroup})
	}

	var answer struct{ Addon *ekstypes.Addon }
	switch err := s.decode(addonFile, &answer); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, nil, nil, err
	case cluster == nil || answer.Addon == nil:
		return nil, nil, nil, fmt.Errorf("recorded: %s has no %s beside it or no add-on", addonFile, clusterFile)
	default:
		addon = &object{model.KindEKSAddon, addonFile, answer.Addon.AddonName, answer.Addon}
	}
	return cluster, addon, nodegroups, nil
}

// body is o as the document holds it: reduced, with account numbers blanked.
func (s *scrubber) body(o object) (any, error) {
	if aws.ToString(o.id) == "" {
		return nil, fmt.Errorf("recorded: %s holds an object without an ID", o.file)
	}
	reduced, err := awsread.Reduce(o.kind, o.item)
	if err != nil {
		return nil, fmt.Errorf("recorded: %s: %w", o.file, err)
	}
	dec := json.NewDecoder(bytes.NewReader(reduced))
	dec.UseNumber()
	var tree map[string]any
	if err := dec.Decode(&tree); err != nil {
		return nil, fmt.Errorf("recorded: %s could not be reduced", o.file)
	}
	blanked := s.blank(tree).(map[string]any)
	if err := s.replaceAddresses(o, blanked); err != nil {
		return nil, err
	}
	if hasPublicRange(blanked) {
		return nil, fmt.Errorf("recorded: %s holds a public CIDR", o.file)
	}
	// The SDK holds ConfigurationValues as a string. An unreadable one is null
	// here, and the text "null" reduces to null again.
	if values, ok := blanked["ConfigurationValues"]; ok && o.kind == model.KindEKSAddon {
		text, err := json.Marshal(values)
		if err != nil {
			return nil, fmt.Errorf("recorded: %s could not be reduced", o.file)
		}
		blanked["ConfigurationValues"] = string(text)
	}
	return blanked, nil
}

// Scrub turns the raw files of one deploy/aws-lab/record.sh run, at the root
// of raw, into the document Load reads. It holds only what awsread.Reduce
// keeps of each object a read would take, with account numbers written as
// 000000000000. Every public IPv4 address of an instance, interface or NAT
// gateway is written as one of 203.0.113.0/24, the same one for the same
// address. It errors when those run out, and when a kept CIDR is a public
// range other than 0.0.0.0/0. An error names the file, never its content.
func Scrub(raw fs.FS) ([]byte, error) {
	s := &scrubber{raw: raw, accounts: map[string]bool{}, replaced: map[netip.Addr]netip.Addr{}}
	lists, vpcID, err := s.ec2Lists()
	if err != nil {
		return nil, err
	}
	cluster, addon, nodegroups, err := s.eksObjects(vpcID)
	if err != nil {
		return nil, err
	}
	profiles, err := s.fargateProfiles(cluster)
	if err != nil {
		return nil, err
	}
	lists = append(lists, listed{"Nodegroups", nodegroups})
	// A document without profiles has no field for them.
	if len(profiles) > 0 {
		lists = append(lists, listed{"FargateProfiles", profiles})
	}
	// Bodies are made only now, when every account number is known.
	doc := map[string]any{}
	for _, l := range lists {
		bodies := make([]any, 0, len(l.objects))
		for _, o := range l.objects {
			body, err := s.body(o)
			if err != nil {
				return nil, err
			}
			bodies = append(bodies, body)
		}
		doc[l.name] = bodies
	}
	for name, o := range map[string]*object{"Cluster": cluster, "Addon": addon} {
		if o == nil {
			continue
		}
		if doc[name], err = s.body(*o); err != nil {
			return nil, err
		}
	}

	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, fmt.Errorf("recorded: write the document: %w", err)
	}
	return out.Bytes(), nil
}
