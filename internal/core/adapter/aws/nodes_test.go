package aws_test

import (
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

const (
	testAppASG     = "eks-app-asg"
	testConfirmed  = "aws:eks:cluster-name"
	testASGTag     = "aws:autoscaling:groupName"
	testNGTag      = "eks:nodegroup-name"
	testPoolTag    = "eks:kubernetes-node-pool-name"
	testKarpenter  = "karpenter.sh/nodepool"
	testENICluster = "cluster.k8s.amazonaws.com/name"
	testENINode    = "node.k8s.amazonaws.com/instance_id"
)

func testInstance(id, subnet string, groups, enis []string, tags ...string) model.Object {
	return testObj(model.KindInstance, id, testMap{
		"SubnetId": subnet, "VpcId": testVPCID,
		"SecurityGroups":    testEach("GroupId", groups...),
		"NetworkInterfaces": testEach("NetworkInterfaceId", enis...),
		"Tags":              testTags(tags...),
	})
}

// testENIBody is an interface attached to instance, "" for unattached.
func testENIBody(subnet, instance string, groups []string, tags ...string) testMap {
	body := testMap{
		"SubnetId": subnet, "VpcId": testVPCID, "InterfaceType": "interface",
		"Groups": testEach("GroupId", groups...), "TagSet": testTags(tags...),
	}
	if instance != "" {
		body["Attachment"] = testMap{"InstanceId": instance}
	}
	return body
}

func testENI(id, subnet, instance string, groups []string, tags ...string) model.Object {
	return testObj(model.KindNetworkInterface, id, testENIBody(subnet, instance, groups, tags...))
}

// testMember is an instance with one interface, "eni-" plus its ID.
func testMember(id, subnet string, groups []string, tags ...string) []model.Object {
	return []model.Object{
		testInstance(id, subnet, groups, []string{"eni-" + id}, tags...),
		testENI("eni-"+id, subnet, id, groups),
	}
}

func testNodegroup(name string, subnets []string, asgs []string, extra testMap) model.Object {
	body := testMap{
		"ClusterName": testCluster, "Subnets": subnets,
		"Resources": testMap{"AutoScalingGroups": testEach("Name", asgs...)},
	}
	for k, v := range extra {
		body[k] = v
	}
	return testObj(model.KindNodegroup, name, body)
}

func testNodeGroups(f model.Fragment) []model.NodeGroup {
	if f.Profile == nil {
		return nil
	}
	return f.Profile.NodeGroups
}

func testGroup(t *testing.T, f model.Fragment, name string) model.NodeGroup {
	t.Helper()
	for _, g := range testNodeGroups(f) {
		if g.Name == name {
			return g
		}
	}
	t.Fatalf("no node group %q in %s", name, testJSON(t, f.Profile))
	return model.NodeGroup{}
}

func testInterface(t *testing.T, f model.Fragment, id string) model.Interface {
	t.Helper()
	for _, i := range f.Network.Interfaces {
		if i.ID == id {
			return i
		}
	}
	t.Fatalf("no interface %q in %s", id, testJSON(t, f.Network.Interfaces))
	return model.Interface{}
}

func testWantNames(t *testing.T, f model.Fragment, want ...string) {
	t.Helper()
	got := []string{}
	for _, g := range testNodeGroups(f) {
		got = append(got, g.Name)
	}
	testEqual(t, "node group names", got, append([]string{}, want...))
}

// testWantNode checks that the instance is a node of group and no resource.
func testWantNode(t *testing.T, f model.Fragment, instance, group string) {
	t.Helper()
	i := testInterface(t, f, "eni-"+instance)
	if i.Kind != model.InterfaceNode || i.NodeGroup != group || i.Instance != instance {
		t.Errorf("interface of %s: kind %q, node group %q, instance %q; want node, %q", instance, i.Kind, i.NodeGroup, i.Instance, group)
	}
	for _, r := range f.Resources {
		if r.Name == instance {
			t.Errorf("node %s is a resource", instance)
		}
	}
}

func testWantEndpoint(t *testing.T, f model.Fragment, instance string) {
	t.Helper()
	if i := testInterface(t, f, "eni-"+instance); i.Kind != model.InterfaceInstance || i.NodeGroup != "" {
		t.Errorf("interface of %s: kind %q, node group %q; want instance", instance, i.Kind, i.NodeGroup)
	}
	for _, r := range f.Resources {
		if r.Key == model.EndpointKey("aws:instance/"+instance) {
			return
		}
	}
	t.Errorf("%s is not a resource: %s", instance, testJSON(t, f.Resources))
}

func testAppGroup(extra testMap) model.Object {
	return testNodegroup("app", []string{"subnet-a"}, []string{testAppASG}, extra)
}

// Criteria 23 and 24: each sign alone makes a node, and three of them confirm
// it.
func TestNodeSigns(t *testing.T) {
	cases := []struct {
		name        string
		tags        []string
		eniTags     []string
		group       string
		unconfirmed bool
	}{
		{"eks:cluster-name", []string{"eks:cluster-name", testCluster}, nil, "nodes/self-managed", true},
		{"aws:eks:cluster-name", []string{testConfirmed, testCluster}, nil, "nodes/self-managed", false},
		{"eks:eks-cluster-name", []string{"eks:eks-cluster-name", testCluster}, nil, "nodes/self-managed", true},
		{"owned", []string{"kubernetes.io/cluster/lab", "owned"}, nil, "nodes/self-managed", true},
		{"any value", []string{"kubernetes.io/cluster/lab", ""}, nil, "nodes/self-managed", true},
		{"interface tag", nil, []string{testENICluster, testCluster}, "nodes/self-managed", false},
		{"autoscaling group", []string{testASGTag, testAppASG}, nil, "app", false},
		{"weak sign, confirmed by the cluster tag", []string{"eks:cluster-name", testCluster, testConfirmed, testCluster}, nil, "nodes/self-managed", false},
		{"weak sign, confirmed by the interface", []string{"eks:cluster-name", testCluster}, []string{testENICluster, testCluster}, "nodes/self-managed", false},
		{"weak sign, confirmed by the group", []string{"kubernetes.io/cluster/lab", "owned", testASGTag, testAppASG}, nil, "app", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := testRun(t,
				testClusterObj(nil), testAppGroup(nil),
				testInstance("i-1", "subnet-a", []string{"sg-a"}, []string{"eni-i-1"}, c.tags...),
				testENI("eni-i-1", "subnet-a", "i-1", []string{"sg-a"}, c.eniTags...),
			)
			testWantNode(t, f, "i-1", c.group)
			if len(f.Resources) != 0 {
				t.Errorf("resources = %s, want none", testJSON(t, f.Resources))
			}
			var want []testProblem
			if c.unconfirmed {
				want = append(want, testProblemOf(model.ReasonNodeUnconfirmed, model.KindInstance, "i-1", ""))
			}
			testWantProblems(t, f, want...)
		})
	}
}

// Criterion 23: the interface tag of a secondary interface is a sign too.
func TestNodeSignOnSecondaryInterface(t *testing.T) {
	f := testRun(t,
		testClusterObj(nil),
		testInstance("i-1", "subnet-a", []string{"sg-a"}, []string{"eni-i-1", "eni-second"}),
		testENI("eni-i-1", "subnet-a", "i-1", []string{"sg-a"}),
		testENI("eni-second", "subnet-a", "i-1", []string{"sg-a"}, testENICluster, testCluster),
	)
	testWantProblems(t, f)
	testWantNode(t, f, "i-1", "nodes/self-managed")
	if i := testInterface(t, f, "eni-second"); i.Kind != model.InterfaceNode || i.NodeGroup != "nodes/self-managed" {
		t.Errorf("secondary interface = %s", testJSON(t, i))
	}
}

// Criterion 25.
func TestOtherClusterAndNoCluster(t *testing.T) {
	objects := append(testMember("i-other", "subnet-a", []string{"sg-a"},
		testConfirmed, "elsewhere", "eks:cluster-name", "elsewhere", "kubernetes.io/cluster/elsewhere", "owned"),
		testAppGroup(nil))
	t.Run("another cluster", func(t *testing.T) {
		f := testRun(t, append(objects, testClusterObj(nil))...)
		testWantProblems(t, f)
		testWantEndpoint(t, f, "i-other")
		testWantNames(t, f, "app")
	})
	t.Run("no cluster object", func(t *testing.T) {
		all := append(testMember("i-ours", "subnet-a", []string{"sg-a"}, testConfirmed, testCluster, testASGTag, testAppASG), objects...)
		f := testRun(t, all...)
		testWantProblems(t, f)
		testWantEndpoint(t, f, "i-ours")
		testWantEndpoint(t, f, "i-other")
		if f.Profile != nil {
			t.Errorf("Profile = %s, want nil", testJSON(t, f.Profile))
		}
	})
}

// Criteria 26 and 27: the group of a node, first match.
func TestNodeGroupRows(t *testing.T) {
	cases := []struct {
		name     string
		tags     []string
		group    string
		complete bool
	}{
		{"read group's autoscaling group", []string{testASGTag, testAppASG, testNGTag, "ghost", testPoolTag, "general", testKarpenter, "pool"}, "app", true},
		{"autoscaling group wins over another read group's tag", []string{testASGTag, testAppASG, testNGTag, "data"}, "app", true},
		{"unread node group", []string{testASGTag, "other-asg", testNGTag, "ghost", testPoolTag, "general", testKarpenter, "pool"}, "ghost", false},
		{"auto mode pool", []string{testASGTag, "other-asg", testPoolTag, "general", testKarpenter, "pool"}, "nodes/auto-mode", false},
		{"karpenter", []string{testASGTag, "other-asg", testKarpenter, "pool"}, "karpenter/pool", false},
		{"autoscaling", []string{testASGTag, "other-asg"}, "autoscaling/other-asg", false},
		{"self-managed", nil, "nodes/self-managed", false},
		{"read group's tag without autoscaling group", []string{testNGTag, "app"}, "nodes/self-managed", false},
		{"read group's tag in another autoscaling group", []string{testNGTag, "app", testASGTag, "other-asg"}, "autoscaling/other-asg", false},
		{"read group's tag with a pool", []string{testNGTag, "app", testKarpenter, "pool"}, "karpenter/pool", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			objects := testMember("i-1", "subnet-z", []string{"sg-a"}, append([]string{testConfirmed, testCluster}, c.tags...)...)
			f := testRun(t, append(objects,
				testClusterObj(nil), testAppGroup(nil),
				testNodegroup("data", []string{"subnet-b"}, []string{"eks-data-asg"}, nil))...)
			testWantProblems(t, f)
			testWantNode(t, f, "i-1", c.group)

			app := testGroup(t, f, "app")
			testEqual(t, "app subnets", app.Subnets, []string{"subnet-a"})
			if !app.Complete || !testGroup(t, f, "data").Complete {
				t.Error("a read node group is not complete")
			}
			g := testGroup(t, f, c.group)
			if g.Complete != c.complete {
				t.Errorf("%s: complete = %v, want %v", c.group, g.Complete, c.complete)
			}
			if c.group == "app" {
				testEqual(t, "app security groups", g.SecurityGroups, []string{"sg-a"})
				testWantNames(t, f, "app", "data")
				return
			}
			testEqual(t, c.group+" subnets", g.Subnets, []string{"subnet-z"})
			testEqual(t, c.group+" security groups", g.SecurityGroups, []string{"sg-a"})
			testEqual(t, "app security groups", app.SecurityGroups, []string{})
			if got := len(testNodeGroups(f)); got != 3 {
				t.Errorf("node groups = %s, want app, data and %s", testJSON(t, testNodeGroups(f)), c.group)
			}
		})
	}
}

// Criteria 26 and 28.
func TestNodeGroupSubnetsOfSelfManagedNodes(t *testing.T) {
	var objects []model.Object
	for id, subnet := range map[string]string{"i-1": "subnet-b", "i-2": "subnet-a", "i-3": "subnet-b"} {
		objects = append(objects, testMember(id, subnet, []string{"sg-b", "sg-a"}, testConfirmed, testCluster)...)
	}
	f := testRun(t, append(objects, testClusterObj(nil))...)
	testWantProblems(t, f)
	testEqual(t, "node groups", testNodeGroups(f), []model.NodeGroup{
		{Name: "nodes/self-managed", Subnets: []string{"subnet-a", "subnet-b"}, SecurityGroups: []string{"sg-a", "sg-b"}},
	})
}

// Criteria 28 and 29.
func TestManagedGroupWithoutNodes(t *testing.T) {
	taint := func(key, value, effect string) testMap {
		return testMap{"Key": key, "Value": value, "Effect": effect}
	}
	f := testRun(t, testClusterObj(nil), testNodegroup("app", []string{"subnet-b", "subnet-a"}, []string{testAppASG}, testMap{
		"Labels": testMap{"group": "app", "tier": "1"},
		"Taints": testList(taint("z", "1", "NO_SCHEDULE"), taint("a", "", "NO_EXECUTE"), taint("m", "2", "PREFER_NO_SCHEDULE")),
	}))
	testWantProblems(t, f)
	testEqual(t, "node groups", testNodeGroups(f), []model.NodeGroup{{
		Name: "app", Subnets: []string{"subnet-a", "subnet-b"}, Complete: true, SecurityGroups: []string{},
		Labels: map[string]string{"group": "app", "tier": "1"},
		Taints: []model.Taint{
			{Key: "z", Value: "1", Effect: "NoSchedule"},
			{Key: "a", Effect: "NoExecute"},
			{Key: "m", Value: "2", Effect: "PreferNoSchedule"},
		},
	}})
}

// Criterion 28.
func TestAutoModeGroupWithoutNodes(t *testing.T) {
	f := testRun(t, testClusterObj(testMap{"ComputeConfig": testMap{"Enabled": true}}))
	testWantProblems(t, f)
	testEqual(t, "node groups", testNodeGroups(f), []model.NodeGroup{
		{Name: "nodes/auto-mode", Subnets: []string{}, SecurityGroups: []string{}},
	})

	off := testRun(t, testClusterObj(testMap{"ComputeConfig": testMap{"Enabled": false}}))
	testWantNames(t, off)

	objects := testMember("i-1", "subnet-a", []string{"sg-a"}, testConfirmed, testCluster, testPoolTag, "general")
	with := testRun(t, append(objects, testClusterObj(testMap{"ComputeConfig": testMap{"Enabled": true}}))...)
	testEqual(t, "node groups with a node", testNodeGroups(with), []model.NodeGroup{
		{Name: "nodes/auto-mode", Subnets: []string{"subnet-a"}, SecurityGroups: []string{"sg-a"}},
	})
}

// Criterion 29: an invalid node group counts as one that was not read.
func TestUnknownTaintEffect(t *testing.T) {
	bad := testAppGroup(testMap{"Taints": testList(
		testMap{"Key": "a", "Effect": "NO_SCHEDULE"},
		testMap{"Key": "b", "Effect": "NoSchedule"},
	)})
	invalid := testInvalid(model.KindNodegroup, "app", "Taints[1]")

	t.Run("without nodes", func(t *testing.T) {
		f := testRun(t, testClusterObj(nil), bad)
		testWantProblems(t, f, invalid)
		testWantNames(t, f)
	})
	t.Run("node with the group's tag", func(t *testing.T) {
		objects := testMember("i-1", "subnet-z", []string{"sg-a"}, testConfirmed, testCluster, testNGTag, "app", testASGTag, testAppASG)
		f := testRun(t, append(objects, testClusterObj(nil), bad)...)
		testWantProblems(t, f, invalid)
		testWantNode(t, f, "i-1", "app")
		testEqual(t, "node groups", testNodeGroups(f), []model.NodeGroup{
			{Name: "app", Subnets: []string{"subnet-z"}, SecurityGroups: []string{"sg-a"}},
		})
	})
	t.Run("node by its autoscaling group only", func(t *testing.T) {
		objects := testMember("i-1", "subnet-z", []string{"sg-a"}, testConfirmed, testCluster, testASGTag, testAppASG)
		f := testRun(t, append(objects, testClusterObj(nil), bad)...)
		testWantProblems(t, f, invalid)
		testWantNode(t, f, "i-1", "autoscaling/"+testAppASG)
	})
	t.Run("the invalid group is no node sign", func(t *testing.T) {
		objects := testMember("i-1", "subnet-z", []string{"sg-a"}, testASGTag, testAppASG)
		f := testRun(t, append(objects, testClusterObj(nil), bad)...)
		testWantProblems(t, f, invalid)
		testWantEndpoint(t, f, "i-1")
	})
}

func testMixed(group, resource string) (testProblem, model.Origin) {
	return testProblem{model.ReasonNodeSecurityGroupsMixed, group, ""}, testOrigin(resource)
}

// Criterion 30.
func TestMixedNodeSecurityGroups(t *testing.T) {
	ab, a, b, ac := []string{"sg-a", "sg-b"}, []string{"sg-a"}, []string{"sg-b"}, []string{"sg-a", "sg-c"}
	// By ID: eni-a, eni-second, eni-z, i-1, i-2.
	cases := []struct {
		name                          string
		i1, i2, eniA, eniSecond, eniZ []string
		shared                        []string
		firstDiffering                string
	}{
		{"same", ab, []string{"sg-b", "sg-a"}, ab, ab, ab, ab, ""},
		{"secondary interface", ab, ab, ab, ac, ab, a, "eni-second"},
		{"instance", ab, a, ab, ab, ab, a, "i-2"},
		{"an interface before its instance", ab, a, ab, ab, a, a, "eni-z"},
		{"nothing shared", a, b, a, a, a, []string{}, "i-2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := testRun(t,
				testClusterObj(nil),
				testInstance("i-1", "subnet-a", c.i1, []string{"eni-a", "eni-second"}, testConfirmed, testCluster),
				testInstance("i-2", "subnet-a", c.i2, []string{"eni-z"}, testConfirmed, testCluster),
				testENI("eni-a", "subnet-a", "i-1", c.eniA),
				testENI("eni-second", "subnet-a", "i-1", c.eniSecond),
				testENI("eni-z", "subnet-a", "i-2", c.eniZ),
			)
			testEqual(t, "security groups", testGroup(t, f, "nodes/self-managed").SecurityGroups, c.shared)
			if c.firstDiffering == "" {
				testWantProblems(t, f)
				return
			}
			problem, origin := testMixed("nodes/self-managed", c.firstDiffering)
			testWantProblems(t, f, problem)
			if len(f.Problems) == 1 && (f.Problems[0].Origin == nil || *f.Problems[0].Origin != origin) {
				t.Errorf("origin = %+v, want %+v", f.Problems[0].Origin, origin)
			}
		})
	}
}

// Criterion 30: a managed group reports under its own name.
func TestMixedSecurityGroupsOfManagedGroup(t *testing.T) {
	objects := append(testMember("i-1", "subnet-a", []string{"sg-a"}, testASGTag, testAppASG),
		testMember("i-2", "subnet-a", []string{"sg-a", "sg-b"}, testASGTag, testAppASG)...)
	f := testRun(t, append(objects, testClusterObj(nil), testAppGroup(nil))...)
	testWantProblems(t, f, testProblem{model.ReasonNodeSecurityGroupsMixed, "app", ""})
	testEqual(t, "security groups", testGroup(t, f, "app").SecurityGroups, []string{"sg-a"})
}

// Criterion 28: Auto Mode shows its group although only others have nodes.
func TestAutoModeGroupBesideOtherNodes(t *testing.T) {
	objects := testMember("i-1", "subnet-a", []string{"sg-a"}, testConfirmed, testCluster)
	f := testRun(t, append(objects, testClusterObj(testMap{"ComputeConfig": testMap{"Enabled": true}}))...)
	testWantProblems(t, f)
	testEqual(t, "node groups", testNodeGroups(f), []model.NodeGroup{
		{Name: "nodes/auto-mode", Subnets: []string{}, SecurityGroups: []string{}},
		{Name: "nodes/self-managed", Subnets: []string{"subnet-a"}, SecurityGroups: []string{"sg-a"}},
	})
}

// Criteria 23 and 43: only an instance with an interface can be a node.
func TestInstanceWithoutInterfaceIsNoNode(t *testing.T) {
	bare := func(id string, tags ...string) model.Object {
		return testInstance(id, "subnet-z", []string{"sg-z"}, nil, tags...)
	}
	objects := testMember("i-1", "subnet-a", []string{"sg-a"}, testConfirmed, testCluster, testASGTag, testAppASG)
	f := testRun(t, append(objects,
		testClusterObj(nil), testAppGroup(nil),
		bare("i-confirmed", testConfirmed, testCluster),
		bare("i-weak", "eks:cluster-name", testCluster),
		bare("i-asg", testASGTag, testAppASG),
		bare("i-pool", testConfirmed, testCluster, testKarpenter, "pool"),
	)...)
	testWantProblems(t, f)
	testEqual(t, "node groups", testNodeGroups(f), []model.NodeGroup{
		{Name: "app", Subnets: []string{"subnet-a"}, SecurityGroups: []string{"sg-a"}, Complete: true},
	})
	testEqual(t, "resources", len(f.Resources), 0)
}

// Criterion 23: the cluster tag counts on an attached interface of any type.
func TestNodeSignOnEFAAndTrunkInterface(t *testing.T) {
	for _, ifType := range []string{"efa", "trunk"} {
		t.Run(ifType, func(t *testing.T) {
			body := testENIBody("subnet-a", "i-1", []string{"sg-a"}, testENICluster, testCluster)
			body["InterfaceType"] = ifType
			f := testRun(t,
				testClusterObj(nil),
				testInstance("i-1", "subnet-a", []string{"sg-a"}, []string{"eni-i-1", "eni-x"}),
				testENI("eni-i-1", "subnet-a", "i-1", []string{"sg-a"}),
				testObj(model.KindNetworkInterface, "eni-x", body),
			)
			var want []testProblem
			if ifType == "trunk" {
				want = append(want, testProblemOf(model.ReasonPodSecurityGroups, model.KindNetworkInterface, "eni-x", ""))
			}
			testWantProblems(t, f, want...)
			testWantNode(t, f, "i-1", "nodes/self-managed")
			testEqual(t, "resources", len(f.Resources), 0)
		})
	}
}

// Criterion 43: an autoscaling group without a name matches no instance.
func TestUnnamedAutoScalingGroup(t *testing.T) {
	for name, group := range map[string]testMap{"no name": {}, "empty name": {"Name": ""}} {
		t.Run(name, func(t *testing.T) {
			nodegroup := testAsIs(model.KindNodegroup, "app", testMap{
				"ClusterName": testCluster, "Subnets": []string{"subnet-a"},
				"Resources": testMap{"AutoScalingGroups": testList(group)},
			})
			objects := append(testMember("i-untagged", "subnet-z", []string{"sg-a"}),
				testMember("i-empty", "subnet-z", []string{"sg-a"}, testASGTag, "")...)
			f := testRun(t, append(objects, testClusterObj(nil), nodegroup)...)
			testWantProblems(t, f)
			testWantEndpoint(t, f, "i-untagged")
			testWantEndpoint(t, f, "i-empty")
			testWantNames(t, f, "app")
			testEqual(t, "app security groups", testGroup(t, f, "app").SecurityGroups, []string{})
		})
	}
}

// Criterion 43: without a cluster object, or with only an invalid one, a node
// group leaves no trace.
func TestNodegroupWithoutCluster(t *testing.T) {
	for name, cluster := range map[string][]model.Object{
		"none":    nil,
		"invalid": {testRaw(model.KindEKSCluster, testCluster, `{"Name":7}`)},
	} {
		t.Run(name, func(t *testing.T) {
			objects := testMember("i-1", "subnet-a", []string{"sg-a"}, testConfirmed, testCluster)
			f := testRun(t, append(append(objects, testAppGroup(nil)), cluster...)...)
			var want []testProblem
			if cluster != nil {
				want = append(want, testInvalid(model.KindEKSCluster, testCluster, ""))
			}
			testWantProblems(t, f, want...)
			testWantEndpoint(t, f, "i-1")
			testWantNames(t, f)
		})
	}
}
