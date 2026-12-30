package aws_test

import (
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// Criterion 21.
func TestVPCCIDRs(t *testing.T) {
	f := testRun(t,
		testObj(model.KindVPC, testVPCID, testMap{
			"CidrBlock": "10.1.0.0/16",
			"CidrBlockAssociationSet": testEach("CidrBlock",
				"100.64.0.0/16", "10.1.0.0/16", "10.0.0.0/16"),
			"IsDefault": true,
		}),
		testObj(model.KindVPC, "vpc-2", testMap{"CidrBlock": "192.168.0.0/16"}),
	)
	testWantProblems(t, f)
	testEqual(t, "vpcs", f.Network.VPCs, []model.VPC{
		{ID: testVPCID, CIDRs: testPrefixes("10.0.0.0/16", "10.1.0.0/16", "100.64.0.0/16"), Origin: testOrigin(testVPCID)},
		{ID: "vpc-2", CIDRs: testPrefixes("192.168.0.0/16"), Origin: testOrigin("vpc-2")},
	})
	if f.Profile != nil {
		t.Errorf("Profile = %s, want nil", testJSON(t, f.Profile))
	}
}

// Criterion 21.
func TestSubnetFields(t *testing.T) {
	f := testRun(t,
		testObj(model.KindSubnet, "subnet-b", testMap{
			"VpcId": testVPCID, "CidrBlock": "10.0.2.0/24", "AvailabilityZone": "eu-central-1b",
		}),
		testObj(model.KindSubnet, "subnet-a", testMap{
			"VpcId": testVPCID, "CidrBlock": "10.0.1.0/24", "AvailabilityZone": "eu-central-1a",
			"MapPublicIpOnLaunch": true,
		}),
	)
	testWantProblems(t, f)
	testEqual(t, "subnets", f.Network.Subnets, []model.Subnet{
		{ID: "subnet-a", VPC: testVPCID, CIDR: testPrefix("10.0.1.0/24"), Zone: "eu-central-1a", MapPublicIP: true, Origin: testOrigin("subnet-a")},
		{ID: "subnet-b", VPC: testVPCID, CIDR: testPrefix("10.0.2.0/24"), Zone: "eu-central-1b", Origin: testOrigin("subnet-b")},
	})
}

// Criteria 21 and 43.
func TestNATGateways(t *testing.T) {
	nat := func(id, connectivity, state string, ips ...string) model.Object {
		return testObj(model.KindNATGateway, id, testMap{
			"SubnetId": "subnet-a", "VpcId": testVPCID, "ConnectivityType": connectivity, "State": state,
			"NatGatewayAddresses": testEach("PublicIp", ips...),
		})
	}
	f := testRun(t,
		nat("nat-public", "public", "available", "203.0.113.9", "198.51.100.1"),
		nat("nat-private", "private", "available"),
		nat("nat-other", "Public", "pending"),
		nat("nat-deleted", "public", "deleted", "203.0.113.10"),
		nat("nat-failed", "public", "failed"),
	)
	testWantProblems(t, f)
	testEqual(t, "natGateways", f.Network.NATGateways, []model.NATGateway{
		{ID: "nat-other", Subnet: "subnet-a", Origin: testOrigin("nat-other")},
		{ID: "nat-private", Subnet: "subnet-a", Origin: testOrigin("nat-private")},
		{ID: "nat-public", Subnet: "subnet-a", Public: true, PublicIPs: testAddrs("198.51.100.1", "203.0.113.9"), Origin: testOrigin("nat-public")},
	})
}

func testClusterObj(body testMap) model.Object {
	return testObj(model.KindEKSCluster, testCluster, body)
}

// Criterion 22.
func TestSubnetPodUse(t *testing.T) {
	const role, ours, other = "kubernetes.io/role/cni", "cni.networking.k8s.aws/cluster/lab", "cni.networking.k8s.aws/cluster/elsewhere"
	cases := []struct {
		name            string
		tags            []string
		with, withoutIt model.PodUse
	}{
		{"untagged", nil, "", ""},
		{"zero", []string{role, "0"}, model.PodUseExcluded, model.PodUseExcluded},
		{"zero ours", []string{role, "0", ours, "shared"}, model.PodUseExcluded, model.PodUseExcluded},
		{"zero other", []string{role, "0", other, "shared"}, model.PodUseExcluded, model.PodUseExcluded},
		{"one", []string{role, "1"}, model.PodUseIncluded, model.PodUseIncluded},
		{"empty value", []string{role, ""}, model.PodUseIncluded, model.PodUseIncluded},
		{"word", []string{role, "no"}, model.PodUseIncluded, model.PodUseIncluded},
		{"for another", []string{role, "1", other, "shared"}, model.PodUseOtherCluster, model.PodUseIncluded},
		{"for ours", []string{role, "1", ours, "shared"}, model.PodUseIncluded, model.PodUseIncluded},
		{"for both", []string{role, "1", ours, "shared", other, "shared"}, model.PodUseIncluded, model.PodUseIncluded},
		{"cluster tag alone", []string{other, "shared"}, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			subnet := testSubnet("subnet-a", "10.0.1.0/24", "z", c.tags...)
			for _, in := range []struct {
				name    string
				objects []model.Object
				want    model.PodUse
			}{
				{"with cluster", []model.Object{subnet, testClusterObj(nil)}, c.with},
				{"without cluster", []model.Object{subnet}, c.withoutIt},
			} {
				f := testRun(t, in.objects...)
				testWantProblems(t, f)
				if len(f.Network.Subnets) != 1 || f.Network.Subnets[0].PodUse != in.want {
					t.Errorf("%s: subnets = %s, want PodUse %q", in.name, testJSON(t, f.Network.Subnets), in.want)
				}
			}
		})
	}
}

// Criterion 22: the tags are restated whatever the CNI version.
func TestSubnetPodUseIgnoresCNIVersion(t *testing.T) {
	subnet := testSubnet("subnet-a", "10.0.1.0/24", "z", "kubernetes.io/role/cni", "0")
	for _, version := range []string{"v1.21.0-eksbuild.1", ""} {
		objects := []model.Object{subnet, testClusterObj(nil)}
		if version != "" {
			objects = append(objects, testObj(model.KindEKSAddon, "vpc-cni", testMap{"AddonVersion": version}))
		}
		f := testRun(t, objects...)
		testWantProblems(t, f)
		if len(f.Network.Subnets) != 1 || f.Network.Subnets[0].PodUse != model.PodUseExcluded {
			t.Errorf("version %q: subnets = %s", version, testJSON(t, f.Network.Subnets))
		}
		got := ""
		if f.Profile != nil {
			got = f.Profile.CNIVersion
		}
		if got != version {
			t.Errorf("CNIVersion = %q, want %q", got, version)
		}
	}
}
