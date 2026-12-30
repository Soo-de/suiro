package aws

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/Soo-de/suiro/internal/model"
)

// defaultRuleNumber is the deny every Network ACL ends with, shown as "*".
const defaultRuleNumber = 32767

var errPorts = errors.New("ports are missing, out of range or reversed")

// ports reads a rule's protocol and ports. modeled is false for a protocol
// outside the model, and err is set for a tcp or udp rule without a valid range.
func ports(protocol string, from, to *int) (r model.PortRange, modeled bool, err error) {
	var p model.Protocol
	switch protocol {
	case "-1":
		return model.AllPorts(), true, nil
	case "tcp", "6":
		p = model.ProtocolTCP
	case "udp", "17":
		p = model.ProtocolUDP
	default:
		return model.PortRange{}, false, nil
	}
	if from == nil || to == nil || *from < 0 || *to > 65535 || *from > *to {
		return model.PortRange{}, true, errPorts
	}
	return model.PortRange{Protocol: p, From: uint16(*from), To: uint16(*to)}, true, nil //nolint:gosec // checked above
}

// filterGate is the empty gate of one direction of a Security Group or ACL.
func filterGate(o model.Object, d model.Direction, layer model.Layer, s model.FilterSemantics, target model.GateTarget) model.Gate {
	return model.Gate{
		ID: model.NewGateID(o.Key, d), Layer: layer, Type: model.GateFilter, Direction: d,
		Semantics: s, Target: target, Object: o.Key, Origin: o.Origin,
	}
}

func (t *translation) securityGroups() {
	for _, g := range t.in.securityGroups {
		var dropped []string
		ingress, bad := permissions(g.object, "IpPermissions", g.body.IpPermissions, &dropped)
		var egress []model.Rule
		if bad == "" {
			egress, bad = permissions(g.object, "IpPermissionsEgress", g.body.IpPermissionsEgress, &dropped)
		}
		if bad != "" {
			t.invalid(g.object, bad)
			continue
		}
		for _, locator := range dropped {
			t.flag(g.object, model.ReasonRuleOutsideModel, locator, "the rule is for IPv6 or a protocol outside the model")
		}
		stateful := model.FilterSemantics{Stateful: true}
		target := model.GateTarget{SecurityGroup: g.body.GroupId}
		in := filterGate(g.object, model.Ingress, model.LayerCloudInstance, stateful, target)
		out := filterGate(g.object, model.Egress, model.LayerCloudInstance, stateful, target)
		in.Rules, out.Rules = ingress, egress
		t.fragment.Gates = append(t.fragment.Gates, in, out)
	}
}

// permissions turns one direction of a Security Group into rules, adding the
// locators of the dropped ones to dropped. bad is the locator of a permission
// that makes the whole group invalid, else "".
func permissions(o model.Object, list string, perms []permission, dropped *[]string) (rules []model.Rule, bad string) {
	for i, p := range perms {
		locator := fmt.Sprintf("%s[%d]", list, i)
		port, modeled, err := ports(p.IpProtocol, p.FromPort, p.ToPort)
		if err != nil {
			return nil, locator
		}
		peers := permissionPeers(p)
		if !modeled || len(peers) == 0 {
			*dropped = append(*dropped, locator)
			continue
		}
		rules = append(rules, model.Rule{
			Action: model.ActionAllow, Peers: peers, Ports: []model.PortRange{port}, Origin: at(o, locator),
		})
	}
	return rules, ""
}

// permissionPeers lists the prefixes, then the groups, then the prefix lists.
func permissionPeers(p permission) []model.Peer {
	var peers []model.Peer
	for _, r := range p.IpRanges {
		if r.CidrIp != nil && r.CidrIp.IsValid() {
			peers = append(peers, model.Peer{Prefix: r.CidrIp.Prefix})
		}
	}
	for _, g := range p.UserIdGroupPairs {
		if g.GroupId != "" {
			peers = append(peers, model.Peer{SecurityGroup: g.GroupId})
		}
	}
	for _, l := range p.PrefixListIds {
		if l.PrefixListId != "" {
			peers = append(peers, model.Peer{PrefixList: l.PrefixListId})
		}
	}
	return peers
}

// aclRules is what the entries of one Network ACL become.
type aclRules struct {
	ingress, egress []model.Rule
	dropped         []string // locators of the entries outside the model
}

// readEntries translates every entry; bad is the locator of one that makes the
// whole ACL invalid, else "".
func readEntries(o model.Object, entries []aclEntry) (rules aclRules, bad string) {
	for i, e := range entries {
		if e.RuleNumber == nil {
			return aclRules{}, fmt.Sprintf("Entries[%d]", i)
		}
		direction, number := "ingress", strconv.Itoa(*e.RuleNumber)
		if e.Egress {
			direction = "egress"
		}
		locator := direction + "/" + number
		if *e.RuleNumber == defaultRuleNumber {
			locator = "*"
		}
		action := model.Action(e.RuleAction)
		if action != model.ActionAllow && action != model.ActionDeny {
			return aclRules{}, locator
		}
		// Only the numbers AWS uses in entries, not the Security Group names.
		modeled := e.Protocol == "-1" || e.Protocol == "6" || e.Protocol == "17"
		var port model.PortRange
		if modeled {
			var from, to *int
			if e.PortRange != nil {
				from, to = e.PortRange.From, e.PortRange.To
			}
			var err error
			if port, _, err = ports(e.Protocol, from, to); err != nil {
				return aclRules{}, locator
			}
		}
		if !modeled || e.CidrBlock == nil || !e.CidrBlock.IsValid() {
			rules.dropped = append(rules.dropped, locator)
			continue
		}
		rule := model.Rule{
			Action: action, Order: *e.RuleNumber, Peers: []model.Peer{{Prefix: e.CidrBlock.Prefix}},
			Ports: []model.PortRange{port}, Origin: at(o, locator),
		}
		if e.Egress {
			rules.egress = append(rules.egress, rule)
		} else {
			rules.ingress = append(rules.ingress, rule)
		}
	}
	byOrder := func(a, b model.Rule) int { return cmp.Compare(a.Order, b.Order) }
	slices.SortStableFunc(rules.ingress, byOrder)
	slices.SortStableFunc(rules.egress, byOrder)
	return rules, ""
}

func (t *translation) networkACLs() {
	for _, a := range t.in.acls {
		rules, bad := readEntries(a.object, a.body.Entries)
		if bad != "" {
			t.invalid(a.object, bad)
			continue
		}
		var subnets []string
		for _, s := range a.body.Associations {
			if s.SubnetId != "" {
				subnets = append(subnets, s.SubnetId)
			}
		}
		if len(subnets) == 0 {
			continue // guards nothing
		}
		for _, locator := range rules.dropped {
			t.flag(a.object, model.ReasonRuleOutsideModel, locator, "the entry is for IPv6 or a protocol outside the model")
		}
		ordered := model.FilterSemantics{Ordered: true}
		target := model.GateTarget{Subnets: sortedUnique(subnets)}
		in := filterGate(a.object, model.Ingress, model.LayerCloudNetwork, ordered, target)
		out := filterGate(a.object, model.Egress, model.LayerCloudNetwork, ordered, target)
		in.Rules, out.Rules = rules.ingress, rules.egress
		t.fragment.Gates = append(t.fragment.Gates, in, out)
	}
}
