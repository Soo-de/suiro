package aws

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/Soo-de/suiro/internal/model"
)

// routeTables emits one gate per table that some subnet uses, or that is a main
// table.
func (t *translation) routeTables() {
	var tables []item[routeTableBody]
	named := map[string]bool{} // subnets with an explicit association
	for _, rt := range t.in.routeTables {
		if rt.body.VpcId == "" {
			t.invalid(rt.object, "")
			continue
		}
		tables = append(tables, rt)
		for _, a := range rt.body.Associations {
			named[a.SubnetId] = true
		}
	}
	implicit := map[string][]string{} // VPC ID -> subnets no table names
	for _, s := range t.fragment.Network.Subnets {
		if !named[s.ID] {
			implicit[s.VPC] = append(implicit[s.VPC], s.ID)
		}
	}
	for _, rt := range tables {
		t.routeTable(rt, implicit)
	}
}

func (t *translation) routeTable(rt item[routeTableBody], implicit map[string][]string) {
	var subnets []string
	main, gateway := false, false
	for _, a := range rt.body.Associations {
		if a.SubnetId != "" {
			subnets = append(subnets, a.SubnetId)
		}
		main = main || a.Main
		gateway = gateway || a.GatewayId != ""
	}
	if main {
		subnets = append(subnets, implicit[rt.body.VpcId]...)
	}
	if gateway {
		t.flag(rt.object, model.ReasonGatewayRouteTable, "", "what enters the VPC through the gateway follows this table")
	}
	var target model.GateTarget
	switch {
	case len(subnets) > 0:
		target.Subnets = sortedUnique(subnets)
	case main:
		target.MainOf = rt.body.VpcId
	default:
		return // no subnet's traffic follows it
	}
	g := model.Gate{
		ID: model.GateID(rt.object.Key), Layer: model.LayerCloudNetwork, Type: model.GateRoute,
		Target: target, Object: rt.object.Key, Origin: rt.object.Origin,
	}
	for i, r := range rt.body.Routes {
		locator := fmt.Sprintf("Routes[%d]", i)
		route := model.Route{
			Target:     t.routeTarget(r),
			Active:     r.State != "blackhole",
			Propagated: r.Origin == "EnableVgwRoutePropagation" || r.Origin == "Advertisement",
			Origin:     at(rt.object, locator),
		}
		switch {
		case r.DestinationCidrBlock != nil && r.DestinationCidrBlock.IsValid():
			route.Destination = r.DestinationCidrBlock.Prefix
		case r.DestinationPrefixListId != "":
			route.DestinationPrefixList = r.DestinationPrefixListId
		default:
			t.flag(rt.object, model.ReasonRuleOutsideModel, locator, "the route has no IPv4 destination")
			continue
		}
		g.Routes = append(g.Routes, route)
	}
	t.fragment.Gates = append(t.fragment.Gates, g)
}

// routeTarget is r's next hop. A state AWS does not document, or an active route
// to a NAT gateway that is gone, keeps the ID under the kind that decides no path.
func (t *translation) routeTarget(r route) model.RouteTarget {
	target := nextHop(r)
	unknownState := r.State != "active" && r.State != "blackhole"
	goneNAT := target.Kind == model.RouteNATGateway && r.State == "active" && t.goneNAT[target.ID]
	if unknownState || goneNAT {
		target.Kind = model.RouteOther
	}
	return target
}

// nextHop reads the target fields of a route; the first that applies wins.
func nextHop(r route) model.RouteTarget {
	to := func(kind model.RouteTargetKind, id string) model.RouteTarget {
		return model.RouteTarget{Kind: kind, ID: id}
	}
	switch {
	case r.GatewayId == "local":
		return to(model.RouteLocal, "")
	case strings.HasPrefix(r.GatewayId, "igw-"):
		return to(model.RouteInternetGateway, r.GatewayId)
	case strings.HasPrefix(r.GatewayId, "vpce-"):
		return to(model.RouteGatewayEndpoint, r.GatewayId)
	case r.GatewayId != "":
		return to(model.RouteOther, r.GatewayId)
	case r.NatGatewayId != "":
		return to(model.RouteNATGateway, r.NatGatewayId)
	case r.TransitGatewayId != "":
		return to(model.RouteTransitGateway, r.TransitGatewayId)
	case r.VpcPeeringConnectionId != "":
		return to(model.RoutePeering, r.VpcPeeringConnectionId)
	case r.InstanceId != "":
		return to(model.RouteInstance, r.InstanceId)
	case r.NetworkInterfaceId != "":
		return to(model.RouteInterface, r.NetworkInterfaceId)
	}
	return to(model.RouteOther, cmp.Or(r.LocalGatewayId, r.CarrierGatewayId))
}
