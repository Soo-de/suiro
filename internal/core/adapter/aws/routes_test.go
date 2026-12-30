package aws_test

import (
	"fmt"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

func testRTB(id string, associations []any, routes ...testMap) model.Object {
	return testObj(model.KindRouteTable, id, testMap{
		"VpcId": testVPCID, "Associations": associations, "Routes": testList(routes...),
	})
}

func testUses(subnets ...string) []any {
	out := []any{}
	for _, s := range subnets {
		out = append(out, testMap{"Main": false, "SubnetId": s})
	}
	return out
}

func testMainWith(subnets ...string) []any {
	return append([]any{testMap{"Main": true}}, testUses(subnets...)...)
}

func testRoute(destination, field, id string) testMap {
	r := testMap{"DestinationCidrBlock": destination, "State": "active", "Origin": "CreateRoute"}
	if field != "" {
		r[field] = id
	}
	return r
}

func testRouteGate(id string, target model.GateTarget, routes ...model.Route) model.Gate {
	key := testKey(model.KindRouteTable, id)
	return model.Gate{
		ID: model.GateID(key), Layer: model.LayerCloudNetwork, Type: model.GateRoute,
		Target: target, Routes: routes, Object: key, Origin: testOrigin(id),
	}
}

func testSubnets(ids ...string) model.GateTarget { return model.GateTarget{Subnets: ids} }

// Criterion 16.
func TestMainRouteTableSubnets(t *testing.T) {
	f := testRun(t,
		testSubnet("subnet-a", "10.0.1.0/24", "z"),
		testSubnet("subnet-b", "10.0.2.0/24", "z"),
		testSubnet("subnet-c", "10.0.3.0/24", "z"),
		testSubnet("subnet-d", "10.0.4.0/24", "z"),
		testObj(model.KindSubnet, "subnet-e", testMap{"VpcId": "vpc-2", "CidrBlock": "10.9.1.0/24", "AvailabilityZone": "z"}),
		testRTB("rtb-main", testMainWith("subnet-c")),
		testRTB("rtb-own", testUses("subnet-d")),
	)
	testWantProblems(t, f)
	testWantGate(t, f, testRouteGate("rtb-main", testSubnets("subnet-a", "subnet-b", "subnet-c")))
	testWantGate(t, f, testRouteGate("rtb-own", testSubnets("subnet-d")))
	if len(f.Gates) != 2 {
		t.Errorf("gates = %s, want 2", testJSON(t, f.Gates))
	}
}

// Criterion 16.
func TestMainRouteTableWithoutSubnets(t *testing.T) {
	f := testRun(t,
		testSubnet("subnet-a", "10.0.1.0/24", "z"),
		testRTB("rtb-main", testMainWith()),
		testRTB("rtb-own", testUses("subnet-a")),
		testRTB("rtb-unused", []any{}),
	)
	testWantProblems(t, f)
	testWantGate(t, f, testRouteGate("rtb-main", model.GateTarget{MainOf: testVPCID}))
	if got := testGatesOf(f, testKey(model.KindRouteTable, "rtb-unused")); len(got) != 0 {
		t.Errorf("gates of the unused table: %v", got)
	}
}

// Criterion 17.
func TestGatewayRouteTable(t *testing.T) {
	gateway := testMap{"Main": false, "GatewayId": "igw-1"}
	f := testRun(t,
		testRTB("rtb-edge", []any{gateway}),
		testRTB("rtb-both", append([]any{gateway}, testUses("subnet-a")...)),
	)
	testWantProblems(t, f,
		testProblemOf(model.ReasonGatewayRouteTable, model.KindRouteTable, "rtb-edge", ""),
		testProblemOf(model.ReasonGatewayRouteTable, model.KindRouteTable, "rtb-both", ""))
	testWantGate(t, f, testRouteGate("rtb-both", testSubnets("subnet-a")))
	if len(f.Gates) != 1 {
		t.Errorf("gates = %s, want only rtb-both", testJSON(t, f.Gates))
	}
}

// Criteria 16 and 17: a main table on a gateway, with no subnet.
func TestMainGatewayRouteTableWithoutSubnets(t *testing.T) {
	f := testRun(t, testRTB("rtb-main", []any{
		testMap{"Main": true},
		testMap{"Main": false, "GatewayId": "igw-1"},
	}))
	testWantProblems(t, f, testProblemOf(model.ReasonGatewayRouteTable, model.KindRouteTable, "rtb-main", ""))
	testWantGate(t, f, testRouteGate("rtb-main", model.GateTarget{MainOf: testVPCID}))
}

// Criterion 20: only deleted and failed NAT gateways are gone.
func TestRouteToDeletingNATGateway(t *testing.T) {
	got, f := testRoutesOf(t, []testMap{testRoute("0.0.0.0/0", "NatGatewayId", "nat-1")},
		testObj(model.KindNATGateway, "nat-1", testMap{"SubnetId": "subnet-a", "ConnectivityType": "public", "State": "deleting"}))
	testWantProblems(t, f)
	testEqual(t, "routes", got, []model.Route{testWantRoute("0.0.0.0/0", model.RouteNATGateway, "nat-1", 0)})
	testEqual(t, "natGateways", f.Network.NATGateways, []model.NATGateway{
		{ID: "nat-1", Subnet: "subnet-a", Public: true, Origin: testOrigin("nat-1")},
	})
}

// testRoutesOf translates one table with the routes beside the other objects.
func testRoutesOf(t *testing.T, routes []testMap, others ...model.Object) ([]model.Route, model.Fragment) {
	t.Helper()
	f := testRun(t, append(others, testRTB("rtb-a", testUses("subnet-a"), routes...))...)
	return testMustGate(t, f, model.GateID(testKey(model.KindRouteTable, "rtb-a"))).Routes, f
}

func testWantRoute(destination string, kind model.RouteTargetKind, id string, index int) model.Route {
	return model.Route{
		Destination: testPrefix(destination), Target: model.RouteTarget{Kind: kind, ID: id},
		Active: true, Origin: testAt("rtb-a", fmt.Sprintf("Routes[%d]", index)),
	}
}

// Criterion 18.
func TestRouteTargets(t *testing.T) {
	cases := []struct {
		field, id string
		kind      model.RouteTargetKind
		want      string
	}{
		{"GatewayId", "local", model.RouteLocal, ""},
		{"GatewayId", "igw-1", model.RouteInternetGateway, "igw-1"},
		{"GatewayId", "vpce-1", model.RouteGatewayEndpoint, "vpce-1"},
		{"GatewayId", "vgw-1", model.RouteOther, "vgw-1"},
		{"NatGatewayId", "nat-1", model.RouteNATGateway, "nat-1"},
		{"TransitGatewayId", "tgw-1", model.RouteTransitGateway, "tgw-1"},
		{"VpcPeeringConnectionId", "pcx-1", model.RoutePeering, "pcx-1"},
		{"InstanceId", "i-1", model.RouteInstance, "i-1"},
		{"NetworkInterfaceId", "eni-1", model.RouteInterface, "eni-1"},
		{"LocalGatewayId", "lgw-1", model.RouteOther, "lgw-1"},
		{"CarrierGatewayId", "cagw-1", model.RouteOther, "cagw-1"},
		{"", "", model.RouteOther, ""},
	}
	var routes []testMap
	var want []model.Route
	for i, c := range cases {
		destination := fmt.Sprintf("10.%d.0.0/16", i)
		routes = append(routes, testRoute(destination, c.field, c.id))
		want = append(want, testWantRoute(destination, c.kind, c.want, i))
	}
	both := testRoute("10.100.0.0/16", "InstanceId", "i-2")
	both["NetworkInterfaceId"] = "eni-2"
	routes = append(routes, both)
	want = append(want, testWantRoute("10.100.0.0/16", model.RouteInstance, "i-2", len(cases)))

	got, f := testRoutesOf(t, routes)
	testWantProblems(t, f)
	testEqual(t, "routes", got, want)
}

// Criterion 18.
func TestRouteDestinations(t *testing.T) {
	prefixList := testMap{"DestinationPrefixListId": "pl-1", "GatewayId": "vpce-1", "State": "active", "Origin": "CreateRoute"}
	v6 := testMap{"DestinationIpv6CidrBlock": "::/0", "GatewayId": "igw-1", "State": "active", "Origin": "CreateRoute"}
	got, f := testRoutesOf(t, []testMap{v6, prefixList, testRoute("0.0.0.0/0", "GatewayId", "igw-1")})
	testWantProblems(t, f, testProblemOf(model.ReasonRuleOutsideModel, model.KindRouteTable, "rtb-a", "Routes[0]"))
	testEqual(t, "routes", got, []model.Route{
		{DestinationPrefixList: "pl-1", Target: model.RouteTarget{Kind: model.RouteGatewayEndpoint, ID: "vpce-1"}, Active: true, Origin: testAt("rtb-a", "Routes[1]")},
		testWantRoute("0.0.0.0/0", model.RouteInternetGateway, "igw-1", 2),
	})
}

// Criterion 19.
func TestRouteStatesAndOrigins(t *testing.T) {
	route := func(destination, state, origin string) testMap {
		return testMap{"DestinationCidrBlock": destination, "GatewayId": "vgw-1", "State": state, "Origin": origin}
	}
	peering := testRoute("10.3.0.0/16", "VpcPeeringConnectionId", "pcx-1")
	peering["State"] = "pending"
	got, f := testRoutesOf(t, []testMap{
		route("10.1.0.0/16", "blackhole", "CreateRoute"),
		route("10.2.0.0/16", "active", "EnableVgwRoutePropagation"),
		route("10.2.0.0/16", "active", "CreateRoute"),
		peering,
		route("10.4.0.0/16", "active", "Advertisement"),
		route("10.5.0.0/16", "active", "CreateRouteTable"),
	})
	testWantProblems(t, f)
	blackhole := testWantRoute("10.1.0.0/16", model.RouteOther, "vgw-1", 0)
	blackhole.Active = false
	propagated := testWantRoute("10.2.0.0/16", model.RouteOther, "vgw-1", 1)
	propagated.Propagated = true
	advertised := testWantRoute("10.4.0.0/16", model.RouteOther, "vgw-1", 4)
	advertised.Propagated = true
	testEqual(t, "routes", got, []model.Route{
		blackhole,
		propagated,
		testWantRoute("10.2.0.0/16", model.RouteOther, "vgw-1", 2),
		testWantRoute("10.3.0.0/16", model.RouteOther, "pcx-1", 3),
		advertised,
		testWantRoute("10.5.0.0/16", model.RouteOther, "vgw-1", 5),
	})
}

// Criterion 20.
func TestRoutesToGoneNATGateways(t *testing.T) {
	nat := func(id, state string) model.Object {
		return testObj(model.KindNATGateway, id, testMap{"SubnetId": "subnet-a", "ConnectivityType": "public", "State": state})
	}
	blackhole := testRoute("10.4.0.0/16", "NatGatewayId", "nat-deleted")
	blackhole["State"] = "blackhole"
	got, f := testRoutesOf(t, []testMap{
		testRoute("10.1.0.0/16", "NatGatewayId", "nat-deleted"),
		testRoute("10.2.0.0/16", "NatGatewayId", "nat-failed"),
		testRoute("10.3.0.0/16", "NatGatewayId", "nat-up"),
		blackhole,
		testRoute("10.5.0.0/16", "NatGatewayId", "nat-unread"),
	}, nat("nat-deleted", "deleted"), nat("nat-failed", "failed"), nat("nat-up", "available"))
	testWantProblems(t, f)
	gone := testWantRoute("10.4.0.0/16", model.RouteNATGateway, "nat-deleted", 3)
	gone.Active = false
	testEqual(t, "routes", got, []model.Route{
		testWantRoute("10.1.0.0/16", model.RouteOther, "nat-deleted", 0),
		testWantRoute("10.2.0.0/16", model.RouteOther, "nat-failed", 1),
		testWantRoute("10.3.0.0/16", model.RouteNATGateway, "nat-up", 2),
		gone,
		testWantRoute("10.5.0.0/16", model.RouteNATGateway, "nat-unread", 4),
	})
	if len(f.Network.NATGateways) != 1 || f.Network.NATGateways[0].ID != "nat-up" {
		t.Errorf("natGateways = %s, want only nat-up", testJSON(t, f.Network.NATGateways))
	}
}
