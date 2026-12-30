package aws_test

import (
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

func testSG(id string, ingress, egress []any) model.Object {
	return testObj(model.KindSecurityGroup, id, testMap{
		"GroupName": "name-" + id, "VpcId": testVPCID,
		"IpPermissions": ingress, "IpPermissionsEgress": egress,
	})
}

func testPerm(protocol string, from, to int, cidrs ...string) testMap {
	return testMap{"IpProtocol": protocol, "FromPort": from, "ToPort": to, "IpRanges": testEach("CidrIp", cidrs...)}
}

func testSGGate(id string, d model.Direction, rules ...model.Rule) model.Gate {
	key := testKey(model.KindSecurityGroup, id)
	return model.Gate{
		ID: model.NewGateID(key, d), Layer: model.LayerCloudInstance, Type: model.GateFilter, Direction: d,
		Semantics: model.FilterSemantics{Stateful: true},
		Target:    model.GateTarget{SecurityGroup: id},
		Rules:     rules, Object: key, Origin: testOrigin(id),
	}
}

func testAllow(id, locator string, ports model.PortRange, peers ...model.Peer) model.Rule {
	return model.Rule{Action: model.ActionAllow, Peers: peers, Ports: []model.PortRange{ports}, Origin: testAt(id, locator)}
}

func testTCP(from, to uint16) model.PortRange {
	return model.PortRange{Protocol: model.ProtocolTCP, From: from, To: to}
}

func testUDP(from, to uint16) model.PortRange {
	return model.PortRange{Protocol: model.ProtocolUDP, From: from, To: to}
}

func testCIDRPeer(s string) model.Peer { return model.Peer{Prefix: testPrefix(s)} }

// testWantGate compares one gate of f whole.
func testWantGate(t *testing.T, f model.Fragment, want model.Gate) {
	t.Helper()
	testEqual(t, "gate "+string(want.ID), testMustGate(t, f, want.ID), want)
}

// Criterion 11.
func TestSecurityGroupWithoutRules(t *testing.T) {
	f := testRun(t, testSG("sg-a", []any{}, []any{}), testObj(model.KindSecurityGroup, "sg-b", nil))
	testWantProblems(t, f)
	if len(f.Gates) != 4 {
		t.Fatalf("gates = %s, want 4", testJSON(t, f.Gates))
	}
	for _, id := range []string{"sg-a", "sg-b"} {
		testWantGate(t, f, testSGGate(id, model.Ingress))
		testWantGate(t, f, testSGGate(id, model.Egress))
	}
}

// Criterion 12.
func TestSecurityGroupPeersPortsAndLocators(t *testing.T) {
	everyForm := testMap{
		"IpProtocol":       "-1",
		"IpRanges":         testEach("CidrIp", "192.168.0.0/16", "10.0.0.0/8"),
		"UserIdGroupPairs": testEach("GroupId", "sg-z", "sg-a"),
		"PrefixListIds":    testEach("PrefixListId", "pl-2", "pl-1"),
	}
	f := testRun(t, testSG("sg-a",
		[]any{
			everyForm,
			testPerm("tcp", 80, 81, "10.0.0.0/8"),
			testPerm("6", 443, 443, "10.0.0.0/8"),
			testPerm("udp", 53, 53, "10.0.0.0/8"),
			testPerm("17", 0, 65535, "10.0.0.0/8"),
		},
		[]any{
			testPerm("tcp", 5432, 5432, "10.1.0.0/16"),
			testMap{"IpProtocol": "-1", "UserIdGroupPairs": testEach("GroupId", "sg-a")},
		},
	))
	testWantProblems(t, f)
	ten := testCIDRPeer("10.0.0.0/8")
	testWantGate(t, f, testSGGate("sg-a", model.Ingress,
		testAllow("sg-a", "IpPermissions[0]", model.AllPorts(),
			testCIDRPeer("192.168.0.0/16"), ten,
			model.Peer{SecurityGroup: "sg-z"}, model.Peer{SecurityGroup: "sg-a"},
			model.Peer{PrefixList: "pl-2"}, model.Peer{PrefixList: "pl-1"}),
		testAllow("sg-a", "IpPermissions[1]", testTCP(80, 81), ten),
		testAllow("sg-a", "IpPermissions[2]", testTCP(443, 443), ten),
		testAllow("sg-a", "IpPermissions[3]", testUDP(53, 53), ten),
		testAllow("sg-a", "IpPermissions[4]", testUDP(0, 65535), ten),
	))
	testWantGate(t, f, testSGGate("sg-a", model.Egress,
		testAllow("sg-a", "IpPermissionsEgress[0]", testTCP(5432, 5432), testCIDRPeer("10.1.0.0/16")),
		testAllow("sg-a", "IpPermissionsEgress[1]", model.AllPorts(), model.Peer{SecurityGroup: "sg-a"}),
	))
}

// Criterion 13.
func TestSecurityGroupRulesOutsideModel(t *testing.T) {
	v6 := testEach("CidrIpv6", "2001:db8::/32")
	mixed := testPerm("tcp", 22, 22, "10.0.0.0/8")
	mixed["Ipv6Ranges"] = v6
	f := testRun(t, testSG("sg-a",
		[]any{
			testPerm("icmp", 8, 0, "10.0.0.0/8"),
			testPerm("tcp", 80, 80, "10.0.0.0/8"),
			testMap{"IpProtocol": "tcp", "FromPort": 80, "ToPort": 80, "Ipv6Ranges": v6},
			testPerm("132", 80, 80, "10.0.0.0/8"),
			mixed,
		},
		[]any{
			testMap{"IpProtocol": "-1", "Ipv6Ranges": v6},
		},
	))
	rule := func(locator string) testProblem {
		return testProblemOf(model.ReasonRuleOutsideModel, model.KindSecurityGroup, "sg-a", locator)
	}
	testWantProblems(t, f,
		rule("IpPermissions[0]"), rule("IpPermissions[2]"), rule("IpPermissions[3]"), rule("IpPermissionsEgress[0]"))
	testWantGate(t, f, testSGGate("sg-a", model.Ingress,
		testAllow("sg-a", "IpPermissions[1]", testTCP(80, 80), testCIDRPeer("10.0.0.0/8")),
		testAllow("sg-a", "IpPermissions[4]", testTCP(22, 22), testCIDRPeer("10.0.0.0/8")),
	))
	testWantGate(t, f, testSGGate("sg-a", model.Egress))
}

// Criteria 14 and 43.
func TestSecurityGroupPortErrors(t *testing.T) {
	ranges := testEach("CidrIp", "10.0.0.0/8")
	cases := map[string]testMap{
		"tcp without from": {"IpProtocol": "tcp", "ToPort": 80, "IpRanges": ranges},
		"tcp without to":   {"IpProtocol": "tcp", "FromPort": 80, "IpRanges": ranges},
		"udp without both": {"IpProtocol": "udp", "IpRanges": ranges},
		"6 without both":   {"IpProtocol": "6", "IpRanges": ranges},
		"17 from above to": {"IpProtocol": "17", "FromPort": 90, "ToPort": 80, "IpRanges": ranges},
		"port too high":    testPerm("tcp", 80, 65536, "10.0.0.0/8"),
		"port negative":    testPerm("udp", -1, 80, "10.0.0.0/8"),
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			f := testRun(t,
				testSG("sg-bad", []any{testPerm("tcp", 1, 1, "10.0.0.0/8")}, []any{bad}),
				testSG("sg-good", []any{}, []any{}),
			)
			testWantProblems(t, f, testInvalid(model.KindSecurityGroup, "sg-bad", "IpPermissionsEgress[0]"))
			if got := testGatesOf(f, testKey(model.KindSecurityGroup, "sg-bad")); len(got) != 0 {
				t.Errorf("gates of the invalid group: %v", got)
			}
			testWantGate(t, f, testSGGate("sg-good", model.Ingress))
			testWantGate(t, f, testSGGate("sg-good", model.Egress))
		})
	}
}

func testEntry(number int, egress bool, protocol, action, cidr string) testMap {
	e := testMap{"RuleNumber": number, "Egress": egress, "Protocol": protocol, "RuleAction": action}
	if cidr != "" {
		e["CidrBlock"] = cidr
	}
	return e
}

func testPorts(e testMap, from, to int) testMap {
	e["PortRange"] = testMap{"From": from, "To": to}
	return e
}

func testACL(id string, subnets []string, entries ...testMap) model.Object {
	return testObj(model.KindNetworkACL, id, testMap{
		"VpcId": testVPCID, "Associations": testEach("SubnetId", subnets...), "Entries": testList(entries...),
	})
}

func testACLGate(id string, d model.Direction, subnets []string, rules ...model.Rule) model.Gate {
	key := testKey(model.KindNetworkACL, id)
	return model.Gate{
		ID: model.NewGateID(key, d), Layer: model.LayerCloudNetwork, Type: model.GateFilter, Direction: d,
		Semantics: model.FilterSemantics{Ordered: true},
		Target:    model.GateTarget{Subnets: subnets},
		Rules:     rules, Object: key, Origin: testOrigin(id),
	}
}

func testEntryRule(id, locator string, order int, action model.Action, cidr string, ports model.PortRange) model.Rule {
	return model.Rule{
		Action: action, Order: order, Peers: []model.Peer{testCIDRPeer(cidr)},
		Ports: []model.PortRange{ports}, Origin: testAt(id, locator),
	}
}

// Criterion 15.
func TestNetworkACLGates(t *testing.T) {
	const all = "0.0.0.0/0"
	f := testRun(t, testACL("acl-a", []string{"subnet-b", "subnet-a"},
		testEntry(32767, false, "-1", "deny", all),
		testEntry(200, false, "-1", "allow", all),
		testPorts(testEntry(100, false, "6", "deny", "10.0.0.0/8"), 7070, 7070),
		testPorts(testEntry(100, true, "17", "allow", "10.1.0.0/16"), 1024, 65535),
		testEntry(32767, true, "-1", "deny", all),
	))
	testWantProblems(t, f)
	subnets := []string{"subnet-a", "subnet-b"}
	testWantGate(t, f, testACLGate("acl-a", model.Ingress, subnets,
		testEntryRule("acl-a", "ingress/100", 100, model.ActionDeny, "10.0.0.0/8", testTCP(7070, 7070)),
		testEntryRule("acl-a", "ingress/200", 200, model.ActionAllow, all, model.AllPorts()),
		testEntryRule("acl-a", "*", 32767, model.ActionDeny, all, model.AllPorts()),
	))
	testWantGate(t, f, testACLGate("acl-a", model.Egress, subnets,
		testEntryRule("acl-a", "egress/100", 100, model.ActionAllow, "10.1.0.0/16", testUDP(1024, 65535)),
		testEntryRule("acl-a", "*", 32767, model.ActionDeny, all, model.AllPorts()),
	))
	if len(f.Gates) != 2 {
		t.Errorf("gates = %s, want 2", testJSON(t, f.Gates))
	}
}

// Criterion 15: an entry outside the model is dropped and reported.
func TestNetworkACLEntriesOutsideModel(t *testing.T) {
	v6 := testEntry(110, false, "-1", "allow", "")
	v6["Ipv6CidrBlock"] = "2001:db8::/32"
	f := testRun(t, testACL("acl-a", []string{"subnet-a"},
		v6,
		testEntry(120, false, "1", "allow", "10.0.0.0/8"),
		testEntry(130, true, "132", "deny", "10.0.0.0/8"),
		testEntry(32767, false, "-1", "deny", "0.0.0.0/0"),
	))
	entry := func(locator string) testProblem {
		return testProblemOf(model.ReasonRuleOutsideModel, model.KindNetworkACL, "acl-a", locator)
	}
	testWantProblems(t, f, entry("ingress/110"), entry("ingress/120"), entry("egress/130"))
	testWantGate(t, f, testACLGate("acl-a", model.Ingress, []string{"subnet-a"},
		testEntryRule("acl-a", "*", 32767, model.ActionDeny, "0.0.0.0/0", model.AllPorts())))
	testWantGate(t, f, testACLGate("acl-a", model.Egress, []string{"subnet-a"}))
}

// Criterion 15: egress rules are sorted by rule number, not body order.
func TestNetworkACLEgressOrder(t *testing.T) {
	const all = "0.0.0.0/0"
	f := testRun(t, testACL("acl-a", []string{"subnet-a"},
		testEntry(32767, true, "-1", "deny", all),
		testEntry(300, true, "-1", "allow", "10.3.0.0/16"),
		testEntry(100, true, "-1", "deny", "10.1.0.0/16"),
		testEntry(200, true, "-1", "allow", "10.2.0.0/16"),
	))
	testWantProblems(t, f)
	testWantGate(t, f, testACLGate("acl-a", model.Egress, []string{"subnet-a"},
		testEntryRule("acl-a", "egress/100", 100, model.ActionDeny, "10.1.0.0/16", model.AllPorts()),
		testEntryRule("acl-a", "egress/200", 200, model.ActionAllow, "10.2.0.0/16", model.AllPorts()),
		testEntryRule("acl-a", "egress/300", 300, model.ActionAllow, "10.3.0.0/16", model.AllPorts()),
		testEntryRule("acl-a", "*", 32767, model.ActionDeny, all, model.AllPorts()),
	))
}

// Criterion 43: an unused Network ACL reports none of its droppable entries.
func TestNetworkACLWithoutSubnetsAndDroppableEntry(t *testing.T) {
	v6 := testEntry(110, false, "-1", "allow", "")
	v6["Ipv6CidrBlock"] = "2001:db8::/32"
	f := testRun(t, testACL("acl-a", nil, v6, testEntry(120, true, "1", "allow", "10.0.0.0/8")))
	testWantProblems(t, f)
	testEqual(t, "fragment", f, model.Fragment{Source: testSource})
}

// Criterion 43: an entry without a rule number is named by its place.
func TestNetworkACLEntryWithoutRuleNumber(t *testing.T) {
	bad := testEntry(0, false, "-1", "allow", "10.0.0.0/8")
	delete(bad, "RuleNumber")
	f := testRun(t, testACL("acl-bad", []string{"subnet-a"}, testEntry(32767, false, "-1", "deny", "0.0.0.0/0"), bad))
	testWantProblems(t, f, testInvalid(model.KindNetworkACL, "acl-bad", "Entries[1]"))
	testEqual(t, "gates", len(f.Gates), 0)
}

// Criterion 43: a Network ACL no subnet uses leaves nothing.
func TestNetworkACLWithoutSubnets(t *testing.T) {
	f := testRun(t, testACL("acl-a", nil, testEntry(100, false, "-1", "allow", "0.0.0.0/0")))
	testWantProblems(t, f)
	if len(f.Gates) != 0 {
		t.Errorf("gates = %s, want none", testJSON(t, f.Gates))
	}
}

// Criterion 43.
func TestNetworkACLInvalidEntries(t *testing.T) {
	const all = "0.0.0.0/0"
	cases := map[string]testMap{
		"tcp without ports": testEntry(100, false, "6", "allow", all),
		"udp without ports": testEntry(100, false, "17", "allow", all),
		"from above to":     testPorts(testEntry(100, false, "6", "allow", all), 90, 80),
		"port too high":     testPorts(testEntry(100, false, "6", "allow", all), 80, 70000),
		"port negative":     testPorts(testEntry(100, false, "17", "allow", all), -1, 80),
		"unknown action":    testEntry(100, false, "-1", "reject", all),
		"bad CIDR":          testEntry(100, false, "-1", "allow", "10.0.0.0/33"),
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			f := testRun(t,
				testACL("acl-bad", []string{"subnet-a"}, testEntry(50, true, "-1", "allow", all), bad),
				testACL("acl-good", []string{"subnet-b"}),
			)
			locator := "ingress/100"
			// An unparsable CIDR is a body that does not decode.
			if name == "bad CIDR" {
				locator = ""
			}
			testWantProblems(t, f, testInvalid(model.KindNetworkACL, "acl-bad", locator))
			if got := testGatesOf(f, testKey(model.KindNetworkACL, "acl-bad")); len(got) != 0 {
				t.Errorf("gates of the invalid ACL: %v", got)
			}
			if got := testGatesOf(f, testKey(model.KindNetworkACL, "acl-good")); len(got) != 2 {
				t.Errorf("gates of the valid ACL: %v", got)
			}
		})
	}
}
