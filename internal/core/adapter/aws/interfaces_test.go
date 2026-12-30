package aws_test

import (
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// Criteria 31 and 32: the kind of an interface, first match.
func TestInterfaceKinds(t *testing.T) {
	const (
		elb   = "ELB app/web/0123456789abcdef"
		eks   = "Amazon EKS lab"
		rds   = "RDSNetworkInterface"
		other = "interface"
	)
	ours := []string{testENICluster, testCluster}
	type c struct {
		name        string
		attached    string
		ifType      string
		managed     bool
		description string
		tags        []string
		kind        model.InterfaceKind
		group       string
	}
	cases := []c{
		{"on a node, whatever else", "i-node", "nat_gateway", true, rds, nil, model.InterfaceNode, "nodes/self-managed"},
		{"on another instance", "i-other", "load_balancer", true, elb, nil, model.InterfaceInstance, ""},
		{"on an unread instance, ours", "i-gone", "load_balancer", true, elb, ours, model.InterfaceNode, ""},
		{"on an unread instance", "i-gone", "nat_gateway", false, "", nil, model.InterfaceUnknown, ""},
		{"on an unread instance of another cluster", "i-gone", other, false, "", []string{testENICluster, "elsewhere"}, model.InterfaceUnknown, ""},
		{"nat_gateway", "", "nat_gateway", true, elb, ours, model.InterfaceNATGateway, ""},
		{"natGateway", "", "natGateway", false, "", nil, model.InterfaceNATGateway, ""},
		{"load_balancer", "", "load_balancer", false, "", ours, model.InterfaceLoadBalancer, ""},
		{"network_load_balancer", "", "network_load_balancer", true, rds, nil, model.InterfaceLoadBalancer, ""},
		{"gateway_load_balancer", "", "gateway_load_balancer", false, "", nil, model.InterfaceLoadBalancer, ""},
		{"vpc_endpoint", "", "vpc_endpoint", true, elb, nil, model.InterfaceVPCEndpoint, ""},
		{"gateway_load_balancer_endpoint", "", "gateway_load_balancer_endpoint", false, "", nil, model.InterfaceVPCEndpoint, ""},
		{"ELB application", "", other, true, elb, ours, model.InterfaceLoadBalancer, ""},
		{"ELB network", "", other, true, "ELB net/web/0123456789abcdef", nil, model.InterfaceLoadBalancer, ""},
		{"ELB classic", "", other, true, "ELB classic-web", nil, model.InterfaceLoadBalancer, ""},
		{"RDS", "", other, true, rds, ours, model.InterfaceDatabase, ""},
		{"EKS control plane", "", other, true, eks, ours, model.InterfaceOther, ""},
		{"tagged", "", other, false, "", ours, model.InterfaceNode, ""},
		{"ELB not requester managed", "", other, false, elb, nil, model.InterfaceUnknown, ""},
		{"RDS not requester managed", "", other, false, rds, nil, model.InterfaceUnknown, ""},
		{"EKS not requester managed", "", other, false, eks, nil, model.InterfaceUnknown, ""},
		{"requester managed without description", "", other, true, "", nil, model.InterfaceUnknown, ""},
		{"plain", "", other, false, "", nil, model.InterfaceUnknown, ""},
		{"efa", "", "efa", false, "", nil, model.InterfaceUnknown, ""},
		{"efa-only", "", "efa-only", false, "", nil, model.InterfaceUnknown, ""},
		{"a type nobody knows", "", "something_new", false, "", nil, model.InterfaceUnknown, ""},
	}
	for _, kind := range []string{"lambda", "efs", "evs", "quicksight", "transit_gateway", "api_gateway_managed",
		"global_accelerator_managed", "iot_rules_managed", "aws_codestar_connections_managed", "ec2_instance_connect_endpoint"} {
		cases = append(cases, c{kind, "", kind, true, elb, ours, model.InterfaceOther, ""})
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := testENIBody("subnet-a", c.attached, []string{"sg-a"}, c.tags...)
			body["InterfaceType"] = c.ifType
			body["RequesterManaged"] = c.managed
			if c.description != "" {
				body["Description"] = c.description
			}
			objects := append(testMember("i-node", "subnet-a", []string{"sg-a"}, testConfirmed, testCluster),
				testMember("i-other", "subnet-a", []string{"sg-a"})...)
			f := testRun(t, append(objects, testClusterObj(nil), testObj(model.KindNetworkInterface, "eni-x", body))...)

			i := testInterface(t, f, "eni-x")
			if i.Kind != c.kind || i.NodeGroup != c.group || i.Instance != c.attached {
				t.Errorf("kind %q, node group %q, instance %q; want %q, %q, %q", i.Kind, i.NodeGroup, i.Instance, c.kind, c.group, c.attached)
			}
			var want []testProblem
			if c.kind == model.InterfaceUnknown {
				want = append(want, testProblemOf(model.ReasonInterfaceUseUnknown, model.KindNetworkInterface, "eni-x", ""))
			}
			testWantProblems(t, f, want...)
		})
	}
}

// Criterion 32: a database interface is known with or without its instance.
func TestDatabaseInterfaceWithInstance(t *testing.T) {
	body := testENIBody("subnet-a", "", []string{"sg-db"})
	body["RequesterManaged"] = true
	body["Description"] = "RDSNetworkInterface"
	f := testRun(t,
		testSubnet("subnet-a", "10.0.1.0/24", "a"),
		testObj(model.KindNetworkInterface, "eni-db", body),
		testDB("db", "a", "", false, []string{"subnet-a"}),
	)
	testWantProblems(t, f)
	if i := testInterface(t, f, "eni-db"); i.Kind != model.InterfaceDatabase {
		t.Errorf("kind = %q", i.Kind)
	}
}

// Criterion 33.
func TestPodSecurityGroupInterfaces(t *testing.T) {
	cases := []struct {
		name, ifType, attached string
		kind                   model.InterfaceKind
		pod, unknown           bool
	}{
		{"trunk on our node", "trunk", "i-node", model.InterfaceNode, true, false},
		{"trunk on another instance", "trunk", "i-other", model.InterfaceInstance, false, false},
		{"trunk unattached", "trunk", "", model.InterfaceUnknown, false, true},
		{"branch unattached", "branch", "", model.InterfaceUnknown, true, true},
		{"branch on our node", "branch", "i-node", model.InterfaceNode, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := testENIBody("subnet-a", c.attached, []string{"sg-a"})
			body["InterfaceType"] = c.ifType
			objects := append(testMember("i-node", "subnet-a", []string{"sg-a"}, testConfirmed, testCluster),
				testMember("i-other", "subnet-a", []string{"sg-a"})...)
			f := testRun(t, append(objects, testClusterObj(nil), testObj(model.KindNetworkInterface, "eni-x", body))...)
			if i := testInterface(t, f, "eni-x"); i.Kind != c.kind {
				t.Errorf("kind = %q, want %q", i.Kind, c.kind)
			}
			var want []testProblem
			if c.pod {
				want = append(want, testProblemOf(model.ReasonPodSecurityGroups, model.KindNetworkInterface, "eni-x", ""))
			}
			if c.unknown {
				want = append(want, testProblemOf(model.ReasonInterfaceUseUnknown, model.KindNetworkInterface, "eni-x", ""))
			}
			testWantProblems(t, f, want...)
			if f.Profile != nil && f.Profile.PodSecurityGroups != model.ToggleUnknown {
				t.Errorf("PodSecurityGroups = %q, want unknown", f.Profile.PodSecurityGroups)
			}
		})
	}
}

func testAddress(private, public string, primary bool) testMap {
	a := testMap{"PrivateIpAddress": private, "Primary": primary}
	if public != "" {
		a["Association"] = testMap{"PublicIp": public}
	}
	return a
}

func testAddressedENI(instance string, tags ...string) testMap {
	body := testENIBody("subnet-a", instance, []string{"sg-b", "sg-a", "sg-b"}, tags...)
	body["PrivateIpAddresses"] = testList(
		testAddress("10.0.1.200", "", false),
		testAddress("10.0.1.30", "203.0.113.7", false),
		testAddress("10.0.1.100", "198.51.100.9", true),
		testAddress("10.0.1.4", "", false),
	)
	body["Ipv4Prefixes"] = testEach("Ipv4Prefix", "10.0.1.224/28", "10.0.1.64/28")
	return body
}

// Criterion 34.
func TestInterfaceAddresses(t *testing.T) {
	want := func(id string) model.Interface {
		return model.Interface{
			ID: id, Subnet: "subnet-a", SecurityGroups: []string{"sg-a", "sg-b"},
			PrivateIPs: testAddrs("10.0.1.4", "10.0.1.30", "10.0.1.100", "10.0.1.200"),
			Prefixes:   testPrefixes("10.0.1.64/28", "10.0.1.224/28"),
			PublicIPs:  testAddrs("198.51.100.9", "203.0.113.7"),
			Kind:       model.InterfaceInstance, Instance: "i-other", Origin: testOrigin(id),
		}
	}
	other := func(eni string) model.Object {
		return testInstance("i-other", "subnet-a", []string{"sg-a"}, []string{eni}, testConfirmed, "elsewhere")
	}

	t.Run("untagged", func(t *testing.T) {
		f := testRun(t, testClusterObj(nil), other("eni-x"),
			testObj(model.KindNetworkInterface, "eni-x", testAddressedENI("i-other")))
		testWantProblems(t, f)
		testEqual(t, "interface", testInterface(t, f, "eni-x"), want("eni-x"))
	})

	tagged := want("eni-x")
	tagged.PodAddresses = true
	tagged.Prefixes = nil

	// The reducer keeps the primary and the public addresses of a tagged one.
	t.Run("tagged, as read", func(t *testing.T) {
		f := testRun(t, testClusterObj(nil), other("eni-x"), testObj(model.KindNetworkInterface, "eni-x",
			testAddressedENI("i-other", testENINode, "i-other", testENICluster, "elsewhere")))
		testWantProblems(t, f)
		reduced := tagged
		reduced.PrivateIPs = testAddrs("10.0.1.30", "10.0.1.100")
		testEqual(t, "interface", testInterface(t, f, "eni-x"), reduced)
		testEqual(t, "resources", len(f.Resources), 1)
	})

	t.Run("tagged, every address and prefix in the body", func(t *testing.T) {
		f := testRun(t, testClusterObj(nil), other("eni-x"), testAsIs(model.KindNetworkInterface, "eni-x",
			testAddressedENI("i-other", testENINode, "")))
		testWantProblems(t, f)
		testEqual(t, "interface", testInterface(t, f, "eni-x"), tagged)
	})
}

// Criterion 35.
func TestNodeSecondaryPublicAddress(t *testing.T) {
	body := testENIBody("subnet-a", "i-1", []string{"sg-a"}, testENINode, "i-1", testENICluster, testCluster)
	body["PrivateIpAddresses"] = testList(
		testAddress("10.0.1.10", "", true),
		testAddress("10.0.1.11", "203.0.113.20", false),
	)
	f := testRun(t, testClusterObj(nil),
		testInstance("i-1", "subnet-a", []string{"sg-a"}, []string{"eni-1"}, testConfirmed, testCluster),
		testObj(model.KindNetworkInterface, "eni-1", body))
	testWantProblems(t, f)
	i := testInterface(t, f, "eni-1")
	testEqual(t, "private", i.PrivateIPs, testAddrs("10.0.1.10", "10.0.1.11"))
	testEqual(t, "public", i.PublicIPs, testAddrs("203.0.113.20"))
	if !i.PodAddresses || i.Kind != model.InterfaceNode {
		t.Errorf("interface = %s", testJSON(t, i))
	}
}
