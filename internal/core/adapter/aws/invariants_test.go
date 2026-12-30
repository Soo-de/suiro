package aws_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/aws"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

func TestKind(t *testing.T) {
	if got := aws.New().Kind(); got != model.SourceAWS {
		t.Errorf("Kind() = %q, want %q", got, model.SourceAWS)
	}
}

// Criterion 42.
func TestEmptySnapshot(t *testing.T) {
	f := testRun(t)
	testEqual(t, "fragment", f, model.Fragment{Source: testSource})
}

// Criterion 42: a malformed body, or one without its ID, is reported and the
// other objects are still translated.
func TestInvalidObjects(t *testing.T) {
	cases := []struct {
		name string
		kind model.ObjectKind
		body string
	}{
		{"VPC type", model.KindVPC, `{"VpcId":"bad","CidrBlock":5}`},
		{"VPC CIDR", model.KindVPC, `{"VpcId":"bad","CidrBlock":"10.0.0.0"}`},
		{"VPC association CIDR", model.KindVPC, `{"VpcId":"bad","CidrBlock":"10.0.0.0/16","CidrBlockAssociationSet":[{"CidrBlock":"x"}]}`},
		{"VPC without CIDR", model.KindVPC, `{"VpcId":"bad"}`},
		{"VPC without ID", model.KindVPC, `{"CidrBlock":"10.0.0.0/16"}`},
		{"subnet CIDR", model.KindSubnet, `{"SubnetId":"bad","VpcId":"v","CidrBlock":"x","AvailabilityZone":"z"}`},
		{"subnet without VPC", model.KindSubnet, `{"SubnetId":"bad","CidrBlock":"10.0.0.0/24","AvailabilityZone":"z"}`},
		{"subnet without CIDR", model.KindSubnet, `{"SubnetId":"bad","VpcId":"v","AvailabilityZone":"z"}`},
		{"subnet without zone", model.KindSubnet, `{"SubnetId":"bad","VpcId":"v","CidrBlock":"10.0.0.0/24"}`},
		{"subnet without ID", model.KindSubnet, `{"VpcId":"v","CidrBlock":"10.0.0.0/24","AvailabilityZone":"z"}`},
		{"group type", model.KindSecurityGroup, `{"GroupId":"bad","IpPermissions":{}}`},
		{"group CIDR", model.KindSecurityGroup, `{"GroupId":"bad","IpPermissions":[{"IpProtocol":"-1","IpRanges":[{"CidrIp":"x"}]}]}`},
		{"group without ID", model.KindSecurityGroup, `{"IpPermissions":[]}`},
		{"ACL type", model.KindNetworkACL, `{"NetworkAclId":"bad","Associations":[{"SubnetId":"s"}],"Entries":"x"}`},
		{"ACL without ID", model.KindNetworkACL, `{"Associations":[{"SubnetId":"s"}],"Entries":[]}`},
		{"route table type", model.KindRouteTable, `{"RouteTableId":"bad","VpcId":"v","Routes":{}}`},
		{"route destination", model.KindRouteTable, `{"RouteTableId":"bad","VpcId":"v","Associations":[{"SubnetId":"s"}],"Routes":[{"DestinationCidrBlock":"x","State":"active"}]}`},
		{"route table without VPC", model.KindRouteTable, `{"RouteTableId":"bad","Associations":[{"SubnetId":"s"}]}`},
		{"route table without ID", model.KindRouteTable, `{"VpcId":"v","Associations":[{"SubnetId":"s"}]}`},
		{"interface type", model.KindNetworkInterface, `{"NetworkInterfaceId":"bad","SubnetId":"s","RequesterManaged":"yes"}`},
		{"interface address", model.KindNetworkInterface, `{"NetworkInterfaceId":"bad","SubnetId":"s","PrivateIpAddresses":[{"PrivateIpAddress":"x"}]}`},
		{"interface public address", model.KindNetworkInterface, `{"NetworkInterfaceId":"bad","SubnetId":"s","PrivateIpAddresses":[{"PrivateIpAddress":"10.0.0.1","Association":{"PublicIp":"x"}}]}`},
		{"interface prefix", model.KindNetworkInterface, `{"NetworkInterfaceId":"bad","SubnetId":"s","Ipv4Prefixes":[{"Ipv4Prefix":"x"}]}`},
		{"interface without subnet", model.KindNetworkInterface, `{"NetworkInterfaceId":"bad"}`},
		{"interface without ID", model.KindNetworkInterface, `{"SubnetId":"s"}`},
		{"NAT type", model.KindNATGateway, `{"NatGatewayId":"bad","SubnetId":5}`},
		{"NAT address", model.KindNATGateway, `{"NatGatewayId":"bad","SubnetId":"s","NatGatewayAddresses":[{"PublicIp":"x"}]}`},
		{"NAT without subnet", model.KindNATGateway, `{"NatGatewayId":"bad"}`},
		{"NAT without ID", model.KindNATGateway, `{"SubnetId":"s"}`},
		{"instance type", model.KindInstance, `{"InstanceId":"bad","NetworkInterfaces":"x"}`},
		{"instance without ID", model.KindInstance, `{"NetworkInterfaces":[{"NetworkInterfaceId":"e"}]}`},
		{"database type", model.KindDBInstance, `{"DBInstanceIdentifier":"bad","MultiAZ":"no"}`},
		{"database without members", model.KindDBInstance, `{"DBInstanceIdentifier":"bad","DBSubnetGroup":{"Subnets":[]}}`},
		{"database without subnet group", model.KindDBInstance, `{"DBInstanceIdentifier":"bad"}`},
		{"database without ID", model.KindDBInstance, `{"DBSubnetGroup":{"Subnets":[{"SubnetIdentifier":"s"}]}}`},
		{"cluster type", model.KindEKSCluster, `{"Name":"bad","ComputeConfig":{"Enabled":"x"}}`},
		{"cluster without name", model.KindEKSCluster, `{}`},
		{"node group type", model.KindNodegroup, `{"NodegroupName":"bad","Subnets":"x"}`},
		{"node group without name", model.KindNodegroup, `{"Subnets":["s"]}`},
		{"add-on type", model.KindEKSAddon, `{"AddonName":"vpc-cni","AddonVersion":5}`},
		{"add-on without name", model.KindEKSAddon, `{"AddonVersion":"v1"}`},
		{"Fargate type", model.KindFargateProfile, `{"FargateProfileName":"bad","Selectors":"x"}`},
		{"Fargate without name", model.KindFargateProfile, `{"Selectors":[]}`},
		// An IPv6 value in an IPv4 field does not parse either.
		{"VPC IPv6 CIDR", model.KindVPC, `{"VpcId":"bad","CidrBlock":"2001:db8::/56"}`},
		{"subnet IPv6 CIDR", model.KindSubnet, `{"SubnetId":"bad","VpcId":"v","CidrBlock":"2001:db8::/64","AvailabilityZone":"z"}`},
		{"group IPv6 CIDR", model.KindSecurityGroup, `{"GroupId":"bad","IpPermissions":[{"IpProtocol":"-1","IpRanges":[{"CidrIp":"2001:db8::/32"}]}]}`},
		{"ACL IPv6 CIDR", model.KindNetworkACL, `{"NetworkAclId":"bad","Associations":[{"SubnetId":"s"}],"Entries":[{"RuleNumber":100,"Protocol":"-1","RuleAction":"allow","CidrBlock":"2001:db8::/32"}]}`},
		{"route IPv6 destination", model.KindRouteTable, `{"RouteTableId":"bad","VpcId":"v","Associations":[{"SubnetId":"s"}],"Routes":[{"DestinationCidrBlock":"::/0","State":"active"}]}`},
		{"interface IPv6 private address", model.KindNetworkInterface, `{"NetworkInterfaceId":"bad","SubnetId":"s","PrivateIpAddresses":[{"PrivateIpAddress":"2001:db8::1"}]}`},
		{"interface IPv6 public address", model.KindNetworkInterface, `{"NetworkInterfaceId":"bad","SubnetId":"s","PrivateIpAddresses":[{"PrivateIpAddress":"10.0.0.1","Association":{"PublicIp":"2001:db8::1"}}]}`},
		{"interface IPv6 prefix", model.KindNetworkInterface, `{"NetworkInterfaceId":"bad","SubnetId":"s","Ipv4Prefixes":[{"Ipv4Prefix":"2001:db8::/80"}]}`},
		{"NAT IPv6 address", model.KindNATGateway, `{"NatGatewayId":"bad","SubnetId":"s","NatGatewayAddresses":[{"PublicIp":"2001:db8::1"}]}`},
		{"not JSON", model.KindVPC, `{`},
		{"not an object", model.KindSubnet, `[]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id := "bad"
			if c.kind == model.KindEKSAddon {
				id = "vpc-cni"
			}
			good := testVPC("vpc-good", "10.0.0.0/16")
			s := testSnap(good, testRaw(c.kind, id, c.body))
			if c.name == "not JSON" {
				// Such a snapshot cannot be marshalled, so the shared checks do not apply.
				f, err := aws.New().Translate(context.Background(), s)
				if err != nil {
					t.Fatalf("Translate: %v", err)
				}
				testWantProblems(t, f, testInvalid(c.kind, id, ""))
				testEqual(t, "vpcs", len(f.Network.VPCs), 1)
				return
			}
			// A node group is read only beside a cluster.
			if c.kind == model.KindNodegroup {
				s = testSnap(good, testRaw(c.kind, id, c.body), testClusterObj(nil))
			}
			f := testTranslate(t, s)
			testWantProblems(t, f, testInvalid(c.kind, id, ""))
			if len(f.Network.VPCs) != 1 || f.Network.VPCs[0].ID != "vpc-good" {
				t.Errorf("vpcs = %s, want vpc-good alone", testJSON(t, f.Network.VPCs))
			}
			if n := len(f.Gates) + len(f.Resources) + len(f.Network.Subnets) + len(f.Network.Interfaces) + len(f.Network.NATGateways); n != 0 {
				t.Errorf("something is left of the invalid object: %s", testJSON(t, f))
			}
			if f.Profile != nil {
				t.Errorf("profile = %s, want nil", testJSON(t, f.Profile))
			}
		})
	}
}

// Criterion 42.
func TestUnknownKind(t *testing.T) {
	kind := model.ObjectKind("aws:ec2/TransitGateway")
	f := testRun(t, testRaw(kind, "tgw-1", `{}`), testVPC(testVPCID, "10.0.0.0/16"))
	testWantProblems(t, f, testProblemOf(model.ReasonKindUnrecognized, kind, "tgw-1", ""))
	testEqual(t, "vpcs", len(f.Network.VPCs), 1)
}

// Criterion 42.
func TestTranslateErrors(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	vpc := testVPC(testVPCID, "10.0.0.0/16")
	foreign := testRaw(model.KindNamespace, "default", `{"metadata":{"name":"default"}}`)
	cases := []struct {
		name string
		ctx  context.Context
		s    model.Snapshot
	}{
		{"canceled", canceled, testSnap(vpc)},
		{"canceled, empty", canceled, testSnap()},
		{"a Kubernetes object", context.Background(), testSnap(vpc, foreign)},
		{"an expectation", context.Background(), testSnap(vpc, testRaw(model.KindExpectation, "e", `{}`))},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, err := aws.New().Translate(c.ctx, c.s)
			if err == nil {
				t.Error("no error")
			}
			if !reflect.DeepEqual(f, model.Fragment{}) {
				t.Errorf("a partial fragment: %s", testJSON(t, f))
			}
		})
	}
}

// Criterion 43: what leaves no trace and no problem.
func TestSilentObjects(t *testing.T) {
	f := testRun(t,
		testACL("acl-unused", nil),
		testRTB("rtb-unused", []any{}),
		testObj(model.KindNATGateway, "nat-deleted", testMap{"SubnetId": "s", "State": "deleted"}),
		testObj(model.KindNATGateway, "nat-failed", testMap{"SubnetId": "s", "State": "failed"}),
		testInstance("i-bare", "s", []string{"sg-a"}, nil),
		testNodegroup("app", []string{"s"}, []string{"asg"}, nil),
	)
	testEqual(t, "fragment", f, model.Fragment{Source: testSource})
}

// Criterion 43: an interface keeps the ID of an instance that was not read.
func TestInterfaceOfUnreadInstance(t *testing.T) {
	f := testRun(t, testENI("eni-1", "s", "i-gone", []string{"sg-a"}))
	if i := testInterface(t, f, "eni-1"); i.Instance != "i-gone" {
		t.Errorf("Instance = %q", i.Instance)
	}
}

// Criterion 46: AWS sources stay refused even with the adapter present.
func TestCoreRefusesAWSSources(t *testing.T) {
	s := testSnap(testVPC(testVPCID, "10.0.0.0/16"))
	digest, err := model.ComputeDigest(s)
	if err != nil {
		t.Fatal(err)
	}
	s.Digest = digest
	analyzer, err := core.NewAnalyzer([]core.Adapter{aws.New()}, sets.NewIntervalSpace, core.Options{Limits: model.Limits{
		Endpoints: 1000, Rules: 1000, PrefixesPerEndpoint: 1000, PortRangesPerPair: 1000, Evaluations: 1000000,
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = analyzer.Analyze(context.Background(), testutil.NewBundle("lab").AWS(s).Build(t))
	if err == nil {
		t.Fatal("Analyze took an aws source")
	}
	t.Logf("refused: %v", err)
}
