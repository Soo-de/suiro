package awsread_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	rdstypes "github.com/aws/aws-sdk-go-v2/service/rds/types"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/model"
)

func wantReduce(t *testing.T, kind model.ObjectKind, v any) []byte {
	t.Helper()
	got, err := awsread.Reduce(kind, v)
	if err != nil {
		t.Fatalf("Reduce(%s): %v", kind, err)
	}
	return got
}

func wantJSON(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("%v in %s", err, raw)
	}
	return v
}

func wantBody(t *testing.T, kind model.ObjectKind, v any, want string) {
	t.Helper()
	got := wantReduce(t, kind, v)
	if !reflect.DeepEqual(wantJSON(t, got), wantJSON(t, []byte(want))) {
		t.Errorf("Reduce(%s) =\n%s\nwant\n%s", kind, got, want)
	}
}

// Criteria 4 to 8 and 10: unset fields are absent, answered false, 0, "" and
// empty lists stay.
func TestReduceKeepsAnsweredValues(t *testing.T) {
	s := aws.String
	tests := []struct {
		name string
		kind model.ObjectKind
		in   any
		want string
	}{
		{"vpc IsDefault false", model.KindVPC,
			ec2types.Vpc{VpcId: s("vpc-1"), IsDefault: aws.Bool(false)},
			`{"VpcId":"vpc-1","IsDefault":false}`},
		{"subnet MapPublicIpOnLaunch false", model.KindSubnet,
			ec2types.Subnet{SubnetId: s("subnet-1"), MapPublicIpOnLaunch: aws.Bool(false)},
			`{"SubnetId":"subnet-1","MapPublicIpOnLaunch":false}`},
		{"interface RequesterManaged false, unset type", model.KindNetworkInterface,
			ec2types.NetworkInterface{NetworkInterfaceId: s("eni-1"), RequesterManaged: aws.Bool(false)},
			`{"NetworkInterfaceId":"eni-1","RequesterManaged":false}`},
		{"database PubliclyAccessible false", model.KindDBInstance,
			rdstypes.DBInstance{DBInstanceIdentifier: s("db"), PubliclyAccessible: aws.Bool(false)},
			`{"DBInstanceIdentifier":"db","PubliclyAccessible":false}`},
		{"rule FromPort and ToPort 0", model.KindSecurityGroup,
			ec2types.SecurityGroup{GroupId: s("sg-1"), IpPermissions: []ec2types.IpPermission{
				{IpProtocol: s("icmp"), FromPort: aws.Int32(0), ToPort: aws.Int32(0)}}},
			`{"GroupId":"sg-1","IpPermissions":[{"IpProtocol":"icmp","FromPort":0,"ToPort":0}]}`},
		{"protocol -1 without ports", model.KindSecurityGroup,
			ec2types.SecurityGroup{GroupId: s("sg-1"), IpPermissions: []ec2types.IpPermission{{IpProtocol: s("-1")}}},
			`{"GroupId":"sg-1","IpPermissions":[{"IpProtocol":"-1"}]}`},
		{"empty egress list", model.KindSecurityGroup,
			ec2types.SecurityGroup{GroupId: s("sg-1"), IpPermissionsEgress: []ec2types.IpPermission{}},
			`{"GroupId":"sg-1","IpPermissionsEgress":[]}`},
		{"missing egress list", model.KindSecurityGroup,
			ec2types.SecurityGroup{GroupId: s("sg-1")},
			`{"GroupId":"sg-1"}`},
		{"empty string is kept", model.KindSecurityGroup,
			ec2types.SecurityGroup{GroupId: s("sg-1"), GroupName: s("")},
			`{"GroupId":"sg-1","GroupName":""}`},
		{"unset enums are absent", model.KindNATGateway,
			ec2types.NatGateway{NatGatewayId: s("nat-1")},
			`{"NatGatewayId":"nat-1"}`},
		{"empty label and taint without value", model.KindNodegroup,
			ekstypes.Nodegroup{NodegroupName: s("ng"), Labels: map[string]string{"role": ""},
				Taints: []ekstypes.Taint{{Key: s("dedicated"), Effect: ekstypes.TaintEffectNoSchedule}}},
			`{"NodegroupName":"ng","Labels":{"role":""},"Taints":[{"Key":"dedicated","Effect":"NO_SCHEDULE"}]}`},
		{"add-on without configuration", model.KindEKSAddon,
			ekstypes.Addon{AddonName: s("vpc-cni")},
			`{"AddonName":"vpc-cni"}`},
		{"add-on with plain text configuration", model.KindEKSAddon,
			ekstypes.Addon{AddonName: s("vpc-cni"), ConfigurationValues: s("just some text")},
			`{"AddonName":"vpc-cni","ConfigurationValues":null}`},
		{"add-on with a JSON list", model.KindEKSAddon,
			ekstypes.Addon{AddonName: s("vpc-cni"), ConfigurationValues: s(`["a"]`)},
			`{"AddonName":"vpc-cni","ConfigurationValues":null}`},
		{"add-on with unparsable text", model.KindEKSAddon,
			ekstypes.Addon{AddonName: s("vpc-cni"), ConfigurationValues: s("{a: [")},
			`{"AddonName":"vpc-cni","ConfigurationValues":null}`},
		{"add-on with a YAML object", model.KindEKSAddon,
			ekstypes.Addon{AddonName: s("vpc-cni"), ConfigurationValues: s("enableNetworkPolicy: \"true\"\nother: x\n")},
			`{"AddonName":"vpc-cni","ConfigurationValues":{"enableNetworkPolicy":"true"}}`},
		{"ingress and egress entries with one number", model.KindNetworkACL,
			ec2types.NetworkAcl{NetworkAclId: s("acl-1"), Entries: []ec2types.NetworkAclEntry{
				{RuleNumber: aws.Int32(100), Egress: aws.Bool(false)},
				{RuleNumber: aws.Int32(100), Egress: aws.Bool(true)}}},
			// false sorts before true in the elements' JSON text.
			`{"NetworkAclId":"acl-1","Entries":[{"Egress":false,"RuleNumber":100},{"Egress":true,"RuleNumber":100}]}`},
		{"lists under ConfigurationValues keep their order", model.KindEKSAddon,
			ekstypes.Addon{AddonName: s("vpc-cni"), ConfigurationValues: s(`{"enableNetworkPolicy":["b","a"]}`)},
			`{"AddonName":"vpc-cni","ConfigurationValues":{"enableNetworkPolicy":["b","a"]}}`},
		{"Reduce takes no tag keys", model.KindInstance,
			ec2types.Instance{InstanceId: s("i-1"), Tags: []ec2types.Tag{
				{Key: s("team"), Value: s("x")}, {Key: s("eks:cluster-name"), Value: s("lab")}}},
			`{"InstanceId":"i-1","Tags":[{"Key":"eks:cluster-name","Value":"lab"}]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { wantBody(t, tt.kind, tt.in, tt.want) })
	}
}

func TestReduceErrors(t *testing.T) {
	_, err := awsread.Reduce(model.KindEKSAddon, ekstypes.Addon{
		AddonName: aws.String("vpc-cni"), ConfigurationValues: aws.String(`{"enableNetworkPolicy":1e300}`),
	})
	if !errors.Is(err, model.ErrNumberTooLarge) || err.Error() != model.ErrNumberTooLarge.Error() {
		t.Errorf("number beyond 2^53: got %v, want model.ErrNumberTooLarge unchanged", err)
	}
	for _, tt := range []struct {
		name string
		kind model.ObjectKind
		in   any
	}{
		{"not encodable", model.KindVPC, make(chan int)},
		{"not an object", model.KindVPC, "vpc"},
		{"kind without an entry", "aws:ec2/Unknown", ec2types.Vpc{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := awsread.Reduce(tt.kind, tt.in)
			want := "awsread: a " + string(tt.kind) + " could not be reduced"
			if err == nil || err.Error() != want || got != nil {
				t.Errorf("got %s, %v; want the error %q alone", got, err, want)
			}
		})
	}
}

// wantShuffled returns the same VPC with every list in one order or the other.
func wantShuffled(reversed bool) fakeData {
	s := aws.String
	d := testFull()
	g := &d.groups[0]
	g.IpPermissions = []ec2types.IpPermission{
		{IpProtocol: s("tcp"), FromPort: aws.Int32(80), ToPort: aws.Int32(80),
			IpRanges:         []ec2types.IpRange{{CidrIp: s("10.1.0.0/16")}, {CidrIp: s("10.2.0.0/16")}},
			PrefixListIds:    []ec2types.PrefixListId{{PrefixListId: s("pl-1")}, {PrefixListId: s("pl-2")}},
			UserIdGroupPairs: []ec2types.UserIdGroupPair{{GroupId: s("sg-0a")}, {GroupId: s("sg-0b")}}},
		{IpProtocol: s("udp"), FromPort: aws.Int32(53), ToPort: aws.Int32(53)},
	}
	g.IpPermissionsEgress = []ec2types.IpPermission{{IpProtocol: s("-1")}, {IpProtocol: s("tcp")}}
	d.groups = append(d.groups, ec2types.SecurityGroup{GroupId: s("sg-0b"), VpcId: s("vpc-0aaa")})
	d.subnets = append(d.subnets, ec2types.Subnet{SubnetId: s("subnet-0b"), VpcId: s("vpc-0aaa")})
	d.acls[0].Entries = append(d.acls[0].Entries,
		ec2types.NetworkAclEntry{RuleNumber: aws.Int32(100), Egress: aws.Bool(true)},
		ec2types.NetworkAclEntry{RuleNumber: aws.Int32(32767), Egress: aws.Bool(false)})
	d.acls[0].Associations = append(d.acls[0].Associations, ec2types.NetworkAclAssociation{SubnetId: s("subnet-0b")})
	d.routes[0].Associations = append(d.routes[0].Associations, ec2types.RouteTableAssociation{SubnetId: s("subnet-0b")})
	d.enis[0].PrivateIpAddresses = []ec2types.NetworkInterfacePrivateIpAddress{
		{PrivateIpAddress: s("10.0.1.4")}, {PrivateIpAddress: s("10.0.1.5")}}
	d.enis[0].Groups = append(d.enis[0].Groups, ec2types.GroupIdentifier{GroupId: s("sg-0b")})
	d.enis[0].Ipv4Prefixes = []ec2types.Ipv4PrefixSpecification{{Ipv4Prefix: s("10.0.1.16/28")}, {Ipv4Prefix: s("10.0.1.32/28")}}
	d.cluster.ResourcesVpcConfig.SubnetIds = []string{"subnet-0a", "subnet-0b"}
	d.nodegroups[0].Subnets = []string{"subnet-0a", "subnet-0b"}
	d.dbs[0].DBSubnetGroup.Subnets = append(d.dbs[0].DBSubnetGroup.Subnets, rdstypes.Subnet{SubnetIdentifier: s("subnet-0b")})
	if !reversed {
		return d
	}
	p := &d.groups[0].IpPermissions[0]
	slices.Reverse(p.IpRanges)
	slices.Reverse(p.PrefixListIds)
	slices.Reverse(p.UserIdGroupPairs)
	slices.Reverse(d.groups[0].IpPermissions)
	slices.Reverse(d.groups[0].IpPermissionsEgress)
	slices.Reverse(d.groups)
	slices.Reverse(d.subnets)
	slices.Reverse(d.acls[0].Entries)
	slices.Reverse(d.acls[0].Associations)
	slices.Reverse(d.routes[0].Associations)
	slices.Reverse(d.routes[0].Routes)
	slices.Reverse(d.enis[0].PrivateIpAddresses)
	slices.Reverse(d.enis[0].Groups)
	slices.Reverse(d.enis[0].Ipv4Prefixes)
	slices.Reverse(d.instances[0].Tags)
	slices.Reverse(d.dbs[0].TagList)
	slices.Reverse(d.dbs[0].DBSubnetGroup.Subnets)
	slices.Reverse(d.cluster.ResourcesVpcConfig.SubnetIds)
	slices.Reverse(d.nodegroups[0].Subnets)
	return d
}

// wantSorted fails for a list outside ConfigurationValues that is not ordered
// by the JSON text of its elements.
func wantSorted(t *testing.T, path string, v any) {
	t.Helper()
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			if k != "ConfigurationValues" {
				wantSorted(t, path+"."+k, e)
			}
		}
	case []any:
		texts := make([]string, len(v))
		for i, e := range v {
			var b bytes.Buffer
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(e); err != nil {
				t.Fatal(err)
			}
			texts[i] = strings.TrimSuffix(b.String(), "\n")
			wantSorted(t, path+"[]", e)
		}
		if !slices.IsSorted(texts) {
			t.Errorf("%s is not sorted: %q", path, texts)
		}
	}
}

// Criterion 9.
func TestReadOrderDoesNotChangeTheDigest(t *testing.T) {
	src := testSource()
	src.KeptTagKeys = []string{"team"}
	var results [2]awsread.Result
	var digests [2]model.Digest
	for i := range results {
		res, err := testRead(t, fakeNew(wantShuffled(i == 1)), src)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		d, err := model.ComputeDigest(model.Snapshot{Objects: res.Objects, Problems: res.Problems})
		if err != nil {
			t.Fatal(err)
		}
		results[i], digests[i] = res, d
	}
	if len(results[0].Objects) != len(results[1].Objects) {
		t.Fatalf("%d and %d objects", len(results[0].Objects), len(results[1].Objects))
	}
	for i, o := range results[0].Objects {
		other := results[1].Objects[i]
		if o.Key != other.Key || !bytes.Equal(o.Body, other.Body) {
			t.Errorf("%s:\n%s\n%s: %s", o.Key, o.Body, other.Key, other.Body)
		}
		wantSorted(t, string(o.Key), wantJSON(t, o.Body))
	}
	if digests[0] != digests[1] {
		t.Errorf("digests differ: %s and %s", digests[0], digests[1])
	}
}

// Pod addresses of a node's interface come and go without changing the digest.
func TestReadPodAddressesDoNotChangeTheDigest(t *testing.T) {
	s := aws.String
	digest := func(t *testing.T, tagged bool, pods ...string) model.Digest {
		t.Helper()
		d := testFull()
		eni := &d.enis[0]
		if tagged {
			eni.TagSet = []ec2types.Tag{{Key: s("node.k8s.amazonaws.com/instance_id"), Value: s("i-0a")}}
		}
		eni.PrivateIpAddresses = []ec2types.NetworkInterfacePrivateIpAddress{
			{PrivateIpAddress: s("10.0.1.10"), Primary: aws.Bool(true)}}
		for _, ip := range pods {
			eni.PrivateIpAddresses = append(eni.PrivateIpAddresses,
				ec2types.NetworkInterfacePrivateIpAddress{PrivateIpAddress: s(ip), Primary: aws.Bool(false)})
		}
		eni.Ipv4Prefixes = []ec2types.Ipv4PrefixSpecification{{Ipv4Prefix: s(pods[0] + "/32")}}
		res, err := testRead(t, fakeNew(d), testSource())
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		got, err := model.ComputeDigest(model.Snapshot{Objects: res.Objects, Problems: res.Problems})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first, second := []string{"10.0.1.11", "10.0.1.12", "10.0.1.13"}, []string{"10.0.1.21", "10.0.1.22"}
	if a, b := digest(t, true, first...), digest(t, true, second...); a != b {
		t.Errorf("tagged interface: digests %s and %s differ", a, b)
	}
	if a, b := digest(t, false, first...), digest(t, false, second...); a == b {
		t.Errorf("untagged interface: both digests are %s", a)
	}
}

// Every object of a read, with its key, origin and order.
func TestReadObjects(t *testing.T) {
	res, err := testRead(t, fakeNew(testFull()), testSource())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	ids := map[model.ObjectKind]string{
		model.KindVPC: "vpc-0aaa", model.KindSubnet: "subnet-0a", model.KindRouteTable: "rtb-0a",
		model.KindSecurityGroup: "sg-0a", model.KindNetworkACL: "acl-0a", model.KindNetworkInterface: "eni-0a",
		model.KindNATGateway: "nat-0a", model.KindInstance: "i-0a", model.KindDBInstance: "orders",
		model.KindEKSCluster: "lab", model.KindNodegroup: "ng-a", model.KindEKSAddon: "vpc-cni",
	}
	var want []model.ObjectKey
	for kind, id := range ids {
		want = append(want, model.NewObjectKey(kind, "", id))
	}
	slices.Sort(want)
	var got []model.ObjectKey
	for _, o := range res.Objects {
		got = append(got, o.Key)
		id := ids[o.Kind]
		if o.Key != model.NewObjectKey(o.Kind, "", id) {
			t.Errorf("key of a %s: %s", o.Kind, o.Key)
		}
		if o.Origin != (model.Origin{Source: "aws/prod", Resource: id}) {
			t.Errorf("%s: origin %+v", o.Key, o.Origin)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("keys %q\nwant %q", got, want)
	}
	if len(res.Problems) != 0 {
		t.Errorf("problems %+v", res.Problems)
	}
}

// Criterion 11.
func TestReadDropsWhatIsNotKept(t *testing.T) {
	tests := []struct {
		name       string
		keys       []string
		kept, gone []string
	}{
		{"no tag keys", nil, []string{"eks:cluster-name", "eks:nodegroup-name"}, []string{"payments", "orders-team"}},
		{"team kept", []string{"team"}, []string{"eks:cluster-name", "eks:nodegroup-name", "payments", "orders-team"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := testSource()
			src.KeptTagKeys = tt.keys
			res, err := testRead(t, fakeNew(testFull()), src)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			var all strings.Builder
			for _, o := range res.Objects {
				all.Write(o.Body)
				all.WriteByte('\n')
			}
			text := all.String()
			banned := []string{"SENTINEL", "OwnerId", "UserId\"", "RequesterId", "arn:aws", testAccount, "Description"}
			for _, s := range append(banned, tt.gone...) {
				if strings.Contains(text, s) {
					t.Errorf("a body holds %q:\n%s", s, text)
				}
			}
			for _, s := range tt.kept {
				if !strings.Contains(text, s) {
					t.Errorf("no body holds %q:\n%s", s, text)
				}
			}
		})
	}
}
