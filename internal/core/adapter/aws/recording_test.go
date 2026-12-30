package aws_test

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/awsread/recorded"
	"github.com/Soo-de/suiro/internal/model"
)

const (
	testLabVPC = "vpc-06a6e90b9f2823e5e"

	testSubnetPods  = "subnet-0a2e24fa6d0fe74a6"
	testSubnetAppB  = "subnet-0a70546666cce1071"
	testSubnetAppA  = "subnet-0d65d424572dad324"
	testSubnetDBB   = "subnet-02062b8fa28974742"
	testSubnetDBA   = "subnet-0ccaafdecb1af265d"
	testGroupBase   = "sg-02efac7f043527daf"
	testGroupApp    = "sg-067edcf8dcf46a7f6"
	testGroupData   = "sg-04b25cef443760fc0"
	testGroupDB     = "sg-0acfc17cb40a49370"
	testMainTable   = "rtb-032c03cf195f13852"
	testPublicTable = "rtb-00f7953d4fad32394"
	testDBTable     = "rtb-02823cf1a81d9a805"
)

// testLab replays the recording of the EKS lab through the reader and the
// adapter.
func testLab(t *testing.T) model.Fragment {
	t.Helper()
	data, err := os.ReadFile("../../../awsread/testdata/lab-eks.json")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := recorded.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	r, err := awsread.NewReader(awsread.Config{Clients: rec.Clients, ReadTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	source := rec.AWSSource("eu-central-1")
	res, err := r.Read(context.Background(), model.Source{ID: testSource, Kind: model.SourceAWS, AWS: &source})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Problems) != 0 {
		t.Fatalf("reader problems: %s", testJSON(t, res.Problems))
	}
	return testTranslate(t, model.Snapshot{
		Key: model.ReadKey{Source: testSource}, ContractVersion: model.ContractVersion, Objects: res.Objects,
	})
}

// Criteria 1 to 10.
func TestLabRecording(t *testing.T) {
	f := testLab(t)

	t.Run("1 no problem", func(t *testing.T) {
		testWantProblems(t, f)
	})

	t.Run("2 counts", func(t *testing.T) {
		kinds := map[model.ObjectKind]int{}
		for _, g := range f.Gates {
			kind, _, _, err := g.Object.Parse()
			if err != nil {
				t.Fatal(err)
			}
			kinds[kind]++
		}
		testEqual(t, "gates by object kind", kinds, map[model.ObjectKind]int{
			model.KindSecurityGroup: 14, model.KindNetworkACL: 6, model.KindRouteTable: 3,
		})
		testEqual(t, "gates", len(f.Gates), 23)
		if len(f.Network.VPCs) != 1 || f.Network.VPCs[0].ID != testLabVPC {
			t.Fatalf("vpcs = %s", testJSON(t, f.Network.VPCs))
		}
		testEqual(t, "VPC CIDRs", f.Network.VPCs[0].CIDRs, testPrefixes("10.42.0.0/16"))
		testEqual(t, "subnets", len(f.Network.Subnets), 5)
		testEqual(t, "NAT gateways", len(f.Network.NATGateways), 0)
	})

	t.Run("3 route tables", func(t *testing.T) {
		gate := func(table string) model.Gate {
			return testMustGate(t, f, model.GateID(testKey(model.KindRouteTable, table)))
		}
		routes := func(g model.Gate) []string {
			out := []string{}
			for _, r := range g.Routes {
				out = append(out, r.Destination.String()+" "+string(r.Target.Kind)+" "+r.Target.ID)
			}
			slices.Sort(out)
			return out
		}
		testEqual(t, "main target", gate(testMainTable).Target, model.GateTarget{MainOf: testLabVPC})
		public := gate(testPublicTable)
		testEqual(t, "public target", public.Target, testSubnets(testSubnetPods, testSubnetAppB, testSubnetAppA))
		testEqual(t, "public routes", routes(public), []string{
			"0.0.0.0/0 internet-gateway igw-035ac8d1478ccb3ef", "10.42.0.0/16 local ",
		})
		db := gate(testDBTable)
		testEqual(t, "database target", db.Target, testSubnets(testSubnetDBB, testSubnetDBA))
		testEqual(t, "database routes", routes(db), []string{"10.42.0.0/16 local "})
	})

	t.Run("4 network ACL", func(t *testing.T) {
		g := testMustGate(t, f, model.NewGateID(testKey(model.KindNetworkACL, "acl-0397e0d528298dfa4"), model.Ingress))
		testEqual(t, "target", g.Target, testSubnets(testSubnetAppB))
		if len(g.Rules) < 2 {
			t.Fatalf("rules = %s", testJSON(t, g.Rules))
		}
		first, second := g.Rules[0], g.Rules[1]
		if first.Order != 100 || first.Action != model.ActionDeny || !slices.Equal(first.Ports, []model.PortRange{testTCP(7070, 7070)}) {
			t.Errorf("first rule = %s, want deny tcp 7070 at 100", testJSON(t, first))
		}
		if second.Order != 200 || second.Action != model.ActionAllow || !slices.Equal(second.Ports, []model.PortRange{model.AllPorts()}) {
			t.Errorf("second rule = %s, want allow every port at 200", testJSON(t, second))
		}
	})

	t.Run("5 pod use", func(t *testing.T) {
		got := map[string]model.PodUse{}
		for _, s := range f.Network.Subnets {
			got[s.ID] = s.PodUse
		}
		testEqual(t, "PodUse", got, map[string]model.PodUse{
			testSubnetPods: model.PodUseIncluded, testSubnetAppB: "", testSubnetAppA: "", testSubnetDBB: "", testSubnetDBA: "",
		})
	})

	t.Run("6 interfaces", func(t *testing.T) {
		testEqual(t, "interfaces", len(f.Network.Interfaces), 11)
		kinds := map[model.InterfaceKind]int{}
		for _, i := range f.Network.Interfaces {
			kinds[i.Kind]++
			if i.Kind == model.InterfaceNode && (len(i.PrivateIPs) != 1 || !i.PodAddresses ||
				(i.NodeGroup != "suiro-lab-app" && i.NodeGroup != "suiro-lab-data")) {
				t.Errorf("node interface = %s", testJSON(t, i))
			}
		}
		testEqual(t, "kinds", kinds, map[model.InterfaceKind]int{
			model.InterfaceNode: 8, model.InterfaceDatabase: 1, model.InterfaceOther: 2,
		})
	})

	t.Run("7 node groups", func(t *testing.T) {
		testEqual(t, "node groups", testNodeGroups(f), []model.NodeGroup{
			{
				Name: "suiro-lab-app", Subnets: []string{testSubnetAppB, testSubnetAppA}, Complete: true,
				SecurityGroups: []string{testGroupBase, testGroupApp}, Labels: map[string]string{"group": "app"},
			},
			{
				Name: "suiro-lab-data", Subnets: []string{testSubnetAppA}, Complete: true,
				SecurityGroups: []string{testGroupBase, testGroupData}, Labels: map[string]string{"group": "data"},
			},
		})
	})

	t.Run("8 pod subnet", func(t *testing.T) {
		found := false
		for _, i := range f.Network.Interfaces {
			found = found || (i.NodeGroup == "suiro-lab-app" && i.Subnet == testSubnetPods)
		}
		if !found {
			t.Errorf("no suiro-lab-app interface in %s", testSubnetPods)
		}
		if slices.Contains(testGroup(t, f, "suiro-lab-app").Subnets, testSubnetPods) {
			t.Errorf("suiro-lab-app lists %s", testSubnetPods)
		}
	})

	t.Run("9 database", func(t *testing.T) {
		if len(f.Resources) != 1 {
			t.Fatalf("resources = %s, want the database alone", testJSON(t, f.Resources))
		}
		r := f.Resources[0]
		if r.Kind != model.ResourceDatabase || r.Name != "suiro-lab-database" || r.Key != "aws:database/suiro-lab-database" {
			t.Errorf("resource = %s", testJSON(t, r))
		}
		testEqual(t, "subnets", r.Subnets, []string{testSubnetDBB})
		testEqual(t, "security groups", r.SecurityGroups, []string{testGroupDB})
		testEqual(t, "interfaces", r.Interfaces, []string{})
	})

	t.Run("10 profile", func(t *testing.T) {
		if f.Profile == nil {
			t.Fatal("no profile")
		}
		p := *f.Profile
		p.NodeGroups = nil
		testEqual(t, "profile", p, model.ClusterProfile{
			CNI: "vpc-cni", CNIVersion: "v1.23.3-eksbuild.2",
			NetworkPolicyEnforcement: model.ToggleOn,
			PodCIDRs:                 testPrefixes("10.42.0.0/16"),
		})
		if p.ExcludeSNATCIDRs != nil || p.FargateProfiles != nil {
			t.Errorf("excluded CIDRs %v and Fargate %v, want unset", p.ExcludeSNATCIDRs, p.FargateProfiles)
		}
	})
}
