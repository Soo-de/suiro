package aws

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
)

// New returns the adapter for model.SourceAWS snapshots.
func New() core.Adapter { return adapter{} }

type adapter struct{}

func (adapter) Kind() model.SourceKind { return model.SourceAWS }

// Translate decodes every object once and then translates, looking up what one
// object says about another in maps built once, so its cost is linear in the
// size of the snapshot plus sorting. It does not modify s.
func (adapter) Translate(ctx context.Context, s model.Snapshot) (model.Fragment, error) {
	fail := func(err error) (model.Fragment, error) {
		return model.Fragment{}, fmt.Errorf("aws: translate %s: %w", s.Key.Source, err)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	// The whole snapshot is checked first: one of another kind yields no
	// partial fragment.
	for _, o := range s.Objects {
		if !strings.HasPrefix(string(o.Kind), "aws:") {
			return fail(fmt.Errorf("object %s does not belong in an aws snapshot", o.Key))
		}
	}
	// A copy in key order, so the result does not depend on the order read.
	objs := slices.Clone(s.Objects)
	slices.SortFunc(objs, func(a, b model.Object) int {
		return cmp.Or(cmp.Compare(a.Key, b.Key), bytes.Compare(a.Body, b.Body))
	})
	t := translation{fragment: model.Fragment{Source: s.Key.Source}, goneNAT: map[string]bool{}}
	for _, o := range objs {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		t.decode(o)
	}
	t.topology()
	t.securityGroups()
	t.networkACLs()
	t.routeTables() // after topology: needs the subnets and the gone NAT gateways
	// Invalid objects are removed before anything looks them up.
	t.checkNodegroups()
	t.checkInterfaces()
	n := findNodes(t.in)
	for _, o := range n.unconfirmed {
		t.flag(o, model.ReasonNodeUnconfirmed, "", "only tags anyone can set say this instance is a node")
	}
	t.profile(t.nodeGroups(n))
	t.interfaces(n)
	t.resources(n)
	t.sort()
	return t.fragment, nil
}

// translation collects the fragment of one snapshot.
type translation struct {
	fragment model.Fragment
	in       objects
	// goneNAT holds the IDs of the deleted and failed NAT gateways.
	goneNAT map[string]bool
}

// decode files o under its kind, to be translated once every object is read.
func (t *translation) decode(o model.Object) {
	switch o.Kind {
	case model.KindVPC:
		load(t, o, &t.in.vpcs)
	case model.KindSubnet:
		load(t, o, &t.in.subnets)
	case model.KindSecurityGroup:
		load(t, o, &t.in.securityGroups)
	case model.KindNetworkACL:
		load(t, o, &t.in.acls)
	case model.KindRouteTable:
		load(t, o, &t.in.routeTables)
	case model.KindNATGateway:
		load(t, o, &t.in.natGateways)
	case model.KindNetworkInterface:
		load(t, o, &t.in.interfaces)
	case model.KindInstance:
		load(t, o, &t.in.instances)
	case model.KindNodegroup:
		load(t, o, &t.in.nodegroups)
	case model.KindEKSAddon:
		load(t, o, &t.in.addons)
	case model.KindFargateProfile:
		load(t, o, &t.in.fargateProfiles)
	case model.KindDBInstance:
		load(t, o, &t.in.databases)
	case model.KindEKSCluster:
		load(t, o, &t.in.clusters)
	default:
		t.flag(o, model.ReasonKindUnrecognized, "", "unrecognized kind")
	}
}

// at is o's origin, narrowed to the element locator names.
func at(o model.Object, locator string) model.Origin {
	origin := o.Origin
	origin.Locator = locator
	return origin
}

// flag adds a problem about o; locator names the element, "" the whole object.
func (t *translation) flag(o model.Object, reason model.ReasonCode, locator, message string) {
	t.problem(o, reason, string(o.Key), locator, message)
}

// problem is flag for a reason whose Subject is not the object's key.
func (t *translation) problem(o model.Object, reason model.ReasonCode, subject, locator, message string) {
	origin := at(o, locator)
	t.fragment.Problems = append(t.fragment.Problems,
		model.Problem{Reason: reason, Subject: subject, Message: message, Origin: &origin})
}

// invalid flags o as unusable. The caller adds nothing else for o.
func (t *translation) invalid(o model.Object, locator string) {
	t.flag(o, model.ReasonObjectInvalid, locator, "the body does not describe an object of this kind")
}

// checkInterfaces drops the interfaces that lack a subnet.
func (t *translation) checkInterfaces() {
	t.in.interfaces = slices.DeleteFunc(t.in.interfaces, func(i item[interfaceBody]) bool {
		if i.body.SubnetId != "" {
			return false
		}
		t.invalid(i.object, "")
		return true
	})
}

// sortedUnique returns the values of in, sorted, without repeats and never nil.
func sortedUnique[T cmp.Ordered](in []T) []T {
	out := append([]T{}, in...)
	slices.Sort(out)
	return slices.Compact(out)
}

func sortedAddresses(in []netip.Addr) []netip.Addr {
	out := append([]netip.Addr{}, in...)
	slices.SortFunc(out, netip.Addr.Compare)
	return slices.Compact(out)
}

func sortedPrefixes(in []netip.Prefix) []netip.Prefix {
	out := append([]netip.Prefix{}, in...)
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		return cmp.Or(a.Addr().Compare(b.Addr()), cmp.Compare(a.Bits(), b.Bits()))
	})
	return slices.Compact(out)
}

// sort puts every list of the fragment in its canonical order.
func (t *translation) sort() {
	f := &t.fragment
	n := &f.Network
	slices.SortStableFunc(n.VPCs, func(a, b model.VPC) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortStableFunc(n.Subnets, func(a, b model.Subnet) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortStableFunc(n.Interfaces, func(a, b model.Interface) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortStableFunc(n.NATGateways, func(a, b model.NATGateway) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortStableFunc(f.Resources, func(a, b model.Resource) int { return cmp.Compare(a.Key, b.Key) })
	slices.SortStableFunc(f.Gates, func(a, b model.Gate) int { return cmp.Compare(a.ID, b.ID) })
	// Every problem the adapter raises has an Origin.
	slices.SortStableFunc(f.Problems, func(a, b model.Problem) int {
		return cmp.Or(
			cmp.Compare(a.Reason, b.Reason),
			cmp.Compare(a.Subject, b.Subject),
			cmp.Compare(a.Origin.Locator, b.Origin.Locator),
			cmp.Compare(a.Message, b.Message),
		)
	})
}
