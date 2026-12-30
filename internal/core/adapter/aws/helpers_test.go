package aws_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/core/adapter/aws"
	"github.com/Soo-de/suiro/internal/model"
)

const (
	testSource  = model.SourceID("aws/lab")
	testCluster = "lab"
	testVPCID   = "vpc-1"
)

// testMap is a body, or a part of one, in the kept shape.
type testMap = map[string]any

func testIDField(kind model.ObjectKind) string {
	switch kind {
	case model.KindVPC:
		return "VpcId"
	case model.KindSubnet:
		return "SubnetId"
	case model.KindSecurityGroup:
		return "GroupId"
	case model.KindNetworkACL:
		return "NetworkAclId"
	case model.KindRouteTable:
		return "RouteTableId"
	case model.KindNetworkInterface:
		return "NetworkInterfaceId"
	case model.KindNATGateway:
		return "NatGatewayId"
	case model.KindInstance:
		return "InstanceId"
	case model.KindDBInstance:
		return "DBInstanceIdentifier"
	case model.KindEKSCluster:
		return "Name"
	case model.KindNodegroup:
		return "NodegroupName"
	case model.KindEKSAddon:
		return "AddonName"
	case model.KindFargateProfile:
		return "FargateProfileName"
	}
	return ""
}

func testKey(kind model.ObjectKind, id string) model.ObjectKey {
	return model.NewObjectKey(kind, "", id)
}

func testOrigin(id string) model.Origin {
	return model.Origin{Source: testSource, Resource: id}
}

func testAt(id, locator string) model.Origin {
	o := testOrigin(id)
	o.Locator = locator
	return o
}

// testRaw is an object whose Body is taken as written.
func testRaw(kind model.ObjectKind, id, body string) model.Object {
	return model.Object{Kind: kind, Key: testKey(kind, id), Origin: testOrigin(id), Body: json.RawMessage(body)}
}

func testEncodeBody(body testMap) string {
	data, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// testObj is an object whose body carries its ID and passes through the
// reducer, as the reader's would.
func testObj(kind model.ObjectKind, id string, body testMap) model.Object {
	full := testMap{testIDField(kind): id}
	for k, v := range body {
		full[k] = v
	}
	reduced, err := model.ReduceBody(kind, json.RawMessage(testEncodeBody(full)))
	if err != nil {
		panic(err)
	}
	return testRaw(kind, id, string(reduced))
}

// testAsIs is testObj without the reducer.
func testAsIs(kind model.ObjectKind, id string, body testMap) model.Object {
	full := testMap{testIDField(kind): id}
	for k, v := range body {
		full[k] = v
	}
	return testRaw(kind, id, testEncodeBody(full))
}

func testSnap(objects ...model.Object) model.Snapshot {
	objects = slices.Clone(objects)
	slices.SortFunc(objects, func(a, b model.Object) int { return cmp.Compare(a.Key, b.Key) })
	if objects == nil {
		objects = []model.Object{}
	}
	return model.Snapshot{Key: model.ReadKey{Source: testSource}, ContractVersion: model.ContractVersion, Objects: objects}
}

func testJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func testRun(t *testing.T, objects ...model.Object) model.Fragment {
	t.Helper()
	return testTranslate(t, testSnap(objects...))
}

// testTranslate translates s and holds the result to the invariants every
// fragment shares.
func testTranslate(t *testing.T, s model.Snapshot) model.Fragment {
	t.Helper()
	before := testJSON(t, s)
	bodies := make([][]byte, len(s.Objects))
	for i, o := range s.Objects {
		bodies[i] = bytes.Clone(o.Body)
	}
	a := aws.New()
	f, err := a.Translate(context.Background(), s)
	if err != nil {
		t.Fatalf("Translate: %v", err)
	}
	for i, o := range s.Objects {
		if !bytes.Equal(o.Body, bodies[i]) {
			t.Errorf("%s: Translate changed the body", o.Key)
		}
	}
	if after := testJSON(t, s); after != before {
		t.Errorf("Translate changed the snapshot:\n%s\n%s", before, after)
	}

	reversed := s
	reversed.Objects = slices.Clone(s.Objects)
	slices.Reverse(reversed.Objects)
	rotated := s
	if n := len(s.Objects); n > 1 {
		rotated.Objects = append(slices.Clone(s.Objects[n/2:]), s.Objects[:n/2]...)
	}
	for name, other := range map[string]model.Snapshot{"again": s, "reversed": reversed, "rotated": rotated} {
		g, err := a.Translate(context.Background(), other)
		if err != nil {
			t.Fatalf("Translate, %s: %v", name, err)
		}
		if !reflect.DeepEqual(f, g) {
			t.Errorf("%s run differs:\n%s\n%s", name, testJSON(t, f), testJSON(t, g))
		}
	}

	if err := f.Validate(); err != nil {
		t.Errorf("Validate: %v", err)
	}
	if f.Source != s.Key.Source {
		t.Errorf("Source = %q, want %q", f.Source, s.Key.Source)
	}
	if len(f.Workloads)+len(f.Namespaces)+len(f.Expectations) != 0 {
		t.Errorf("an aws fragment holds workloads, namespaces or expectations: %s", testJSON(t, f))
	}
	if encoded := testJSON(t, f); strings.Contains(encoded, ":null") {
		t.Errorf("a list that is always written is nil: %s", encoded)
	}
	testCheckSorted(t, f)
	testCheckOrigins(t, s, f)
	testCheckProblems(t, s, f)
	testCheckAccounted(t, s, f)
	return f
}

func testStrictlySorted[S ~[]E, E any](s S, compare func(a, b E) int) bool {
	for i := 1; i < len(s); i++ {
		if compare(s[i-1], s[i]) >= 0 {
			return false
		}
	}
	return true
}

func testCheckSorted(t *testing.T, f model.Fragment) {
	t.Helper()
	check := func(list string, sorted bool) {
		t.Helper()
		if !sorted {
			t.Errorf("%s: not sorted or repeated: %s", list, testJSON(t, f))
		}
	}
	ids := func(list string, s []string) {
		t.Helper()
		check(list, testStrictlySorted(s, strings.Compare))
	}
	prefixes := func(list string, s []netip.Prefix) {
		t.Helper()
		check(list, slices.IsSortedFunc(s, netip.Prefix.Compare))
	}
	n := f.Network
	check("vpcs", testStrictlySorted(n.VPCs, func(a, b model.VPC) int { return cmp.Compare(a.ID, b.ID) }))
	check("subnets", testStrictlySorted(n.Subnets, func(a, b model.Subnet) int { return cmp.Compare(a.ID, b.ID) }))
	check("interfaces", testStrictlySorted(n.Interfaces, func(a, b model.Interface) int { return cmp.Compare(a.ID, b.ID) }))
	check("natGateways", testStrictlySorted(n.NATGateways, func(a, b model.NATGateway) int { return cmp.Compare(a.ID, b.ID) }))
	check("resources", testStrictlySorted(f.Resources, func(a, b model.Resource) int { return cmp.Compare(a.Key, b.Key) }))
	check("gates", testStrictlySorted(f.Gates, func(a, b model.Gate) int { return cmp.Compare(a.ID, b.ID) }))
	check("problems", slices.IsSortedFunc(f.Problems, func(a, b model.Problem) int {
		var x, y model.Origin
		if a.Origin != nil {
			x = *a.Origin
		}
		if b.Origin != nil {
			y = *b.Origin
		}
		return cmp.Or(cmp.Compare(a.Reason, b.Reason), cmp.Compare(a.Subject, b.Subject),
			cmp.Compare(x.Locator, y.Locator), cmp.Compare(a.Message, b.Message))
	}))
	for _, v := range n.VPCs {
		prefixes(v.ID+" CIDRs", v.CIDRs)
		check(v.ID+" CIDRs repeated", len(slices.Compact(slices.Clone(v.CIDRs))) == len(v.CIDRs))
	}
	for _, i := range n.Interfaces {
		ids(i.ID+" securityGroups", i.SecurityGroups)
		check(i.ID+" privateIPs", slices.IsSortedFunc(i.PrivateIPs, netip.Addr.Compare))
		check(i.ID+" publicIPs", slices.IsSortedFunc(i.PublicIPs, netip.Addr.Compare))
		prefixes(i.ID+" prefixes", i.Prefixes)
	}
	for _, g := range n.NATGateways {
		check(g.ID+" publicIPs", slices.IsSortedFunc(g.PublicIPs, netip.Addr.Compare))
	}
	for _, r := range f.Resources {
		ids(string(r.Key)+" interfaces", r.Interfaces)
		ids(string(r.Key)+" subnets", r.Subnets)
		ids(string(r.Key)+" securityGroups", r.SecurityGroups)
	}
	for _, g := range f.Gates {
		ids(string(g.ID)+" subnets", g.Target.Subnets)
	}
	if p := f.Profile; p != nil {
		check("nodeGroups", testStrictlySorted(p.NodeGroups, func(a, b model.NodeGroup) int { return cmp.Compare(a.Name, b.Name) }))
		check("fargateProfiles", testStrictlySorted(p.FargateProfiles, func(a, b model.FargateProfile) int { return cmp.Compare(a.Name, b.Name) }))
		for _, g := range p.NodeGroups {
			ids(g.Name+" subnets", g.Subnets)
			ids(g.Name+" securityGroups", g.SecurityGroups)
		}
		prefixes("podCIDRs", p.PodCIDRs)
		prefixes("excludeSNATCIDRs", p.ExcludeSNATCIDRs)
		if p.Sources != nil {
			t.Errorf("Profile.Sources = %v, want nil: the adapter sets none", p.Sources)
		}
	}
}

// testCheckOrigins checks that everything emitted points at its object.
func testCheckOrigins(t *testing.T, s model.Snapshot, f model.Fragment) {
	t.Helper()
	objects := make(map[model.ObjectKey]model.Object, len(s.Objects))
	for _, o := range s.Objects {
		objects[o.Key] = o
	}
	check := func(kind model.ObjectKind, id string, got model.Origin) {
		t.Helper()
		o, ok := objects[testKey(kind, id)]
		switch {
		case !ok:
			t.Errorf("%s %s is emitted without an object", kind, id)
		case got != o.Origin:
			t.Errorf("%s %s: origin %+v, want %+v", kind, id, got, o.Origin)
		}
	}
	for _, v := range f.Network.VPCs {
		check(model.KindVPC, v.ID, v.Origin)
	}
	for _, v := range f.Network.Subnets {
		check(model.KindSubnet, v.ID, v.Origin)
	}
	for _, v := range f.Network.Interfaces {
		check(model.KindNetworkInterface, v.ID, v.Origin)
	}
	for _, v := range f.Network.NATGateways {
		check(model.KindNATGateway, v.ID, v.Origin)
	}
	for _, r := range f.Resources {
		kind := model.KindInstance
		if r.Kind == model.ResourceDatabase {
			kind = model.KindDBInstance
		}
		check(kind, r.Name, r.Origin)
	}
	for _, g := range f.Gates {
		o, ok := objects[g.Object]
		if !ok {
			t.Errorf("gate %s: object %q is not in the snapshot", g.ID, g.Object)
			continue
		}
		if g.Origin != o.Origin {
			t.Errorf("gate %s: origin %+v, want %+v", g.ID, g.Origin, o.Origin)
		}
		for _, r := range g.Rules {
			testCheckElementOrigin(t, g.ID, r.Origin, o.Origin)
		}
		for _, r := range g.Routes {
			testCheckElementOrigin(t, g.ID, r.Origin, o.Origin)
		}
	}
}

func testCheckElementOrigin(t *testing.T, gate model.GateID, got, object model.Origin) {
	t.Helper()
	if got.Locator == "" {
		t.Errorf("gate %s: an element without a locator", gate)
	}
	got.Locator = object.Locator
	if got != object {
		t.Errorf("gate %s: element origin %+v, want %+v plus a locator", gate, got, object)
	}
}

// testCheckProblems checks each problem's producer, subject and origin.
func testCheckProblems(t *testing.T, s model.Snapshot, f model.Fragment) {
	t.Helper()
	origins := make(map[string]model.Origin, len(s.Objects))
	known := make(map[model.Origin]bool, len(s.Objects))
	for _, o := range s.Objects {
		origins[string(o.Key)] = o.Origin
		known[o.Origin] = true
	}
	for _, p := range f.Problems {
		if !slices.Contains(model.Reasons()[p.Reason].RaisedBy, model.ProducerAdapter) {
			t.Errorf("reason %q is not one the adapter raises", p.Reason)
		}
		if p.Origin == nil {
			t.Errorf("problem %s of %s: no origin", p.Reason, p.Subject)
			continue
		}
		got := *p.Origin
		got.Locator = ""
		switch p.Reason {
		case model.ReasonIPFamilyUnsupported:
			if p.Subject != string(s.Key.Source) || !known[got] {
				t.Errorf("problem %s: subject %q, origin %+v", p.Reason, p.Subject, *p.Origin)
			}
		case model.ReasonNodeSecurityGroupsMixed:
			if !known[got] {
				t.Errorf("problem %s of %s: origin %+v is no object's", p.Reason, p.Subject, *p.Origin)
			}
		default:
			if want, ok := origins[p.Subject]; !ok || got != want {
				t.Errorf("problem %s: subject %q, origin %+v", p.Reason, p.Subject, *p.Origin)
			}
		}
	}
}

// testCheckAccounted checks that every object ends in the fragment, in a
// problem, or is on the closed list of objects that leave no trace.
func testCheckAccounted(t *testing.T, s model.Snapshot, f model.Fragment) {
	t.Helper()
	seen := make(map[model.ObjectKey]bool)
	for _, g := range f.Gates {
		seen[g.Object] = true
	}
	for _, v := range f.Network.VPCs {
		seen[testKey(model.KindVPC, v.ID)] = true
	}
	for _, v := range f.Network.Subnets {
		seen[testKey(model.KindSubnet, v.ID)] = true
	}
	for _, v := range f.Network.NATGateways {
		seen[testKey(model.KindNATGateway, v.ID)] = true
	}
	nodeSubnets := make(map[string]bool)
	for _, v := range f.Network.Interfaces {
		seen[testKey(model.KindNetworkInterface, v.ID)] = true
		if v.Kind == model.InterfaceNode && v.Instance != "" {
			seen[testKey(model.KindInstance, v.Instance)] = true
		}
	}
	for _, r := range f.Resources {
		kind := model.KindInstance
		if r.Kind == model.ResourceDatabase {
			kind = model.KindDBInstance
		}
		seen[testKey(kind, r.Name)] = true
	}
	if p := f.Profile; p != nil {
		for _, g := range p.NodeGroups {
			seen[testKey(model.KindNodegroup, g.Name)] = true
			for _, id := range g.Subnets {
				nodeSubnets[id] = true
			}
		}
		for _, g := range p.FargateProfiles {
			seen[testKey(model.KindFargateProfile, g.Name)] = true
		}
		if p.CNI != "" {
			seen[testKey(model.KindEKSAddon, p.CNI)] = true
		}
	}
	for _, p := range f.Problems {
		seen[model.ObjectKey(p.Subject)] = true
	}

	invalid := make(map[model.ObjectKey]bool)
	for _, p := range f.Problems {
		if p.Reason == model.ReasonObjectInvalid {
			invalid[model.ObjectKey(p.Subject)] = true
		}
	}
	cluster := false
	for _, o := range s.Objects {
		cluster = cluster || (o.Kind == model.KindEKSCluster && !invalid[o.Key])
	}
	for _, o := range s.Objects {
		if seen[o.Key] {
			continue
		}
		var body struct {
			SubnetID     string `json:"SubnetId"`
			State        string
			Associations []struct {
				Main      bool
				SubnetID  string `json:"SubnetId"`
				GatewayID string `json:"GatewayId"`
			}
			NetworkInterfaces []any
		}
		_ = json.Unmarshal(o.Body, &body)
		silent := false
		switch o.Kind {
		case model.KindEKSCluster:
			silent = true
		case model.KindNodegroup:
			silent = !cluster
		case model.KindNetworkACL:
			silent = len(body.Associations) == 0
		case model.KindRouteTable:
			silent = true
			for _, a := range body.Associations {
				silent = silent && !a.Main && a.SubnetID == "" && a.GatewayID == ""
			}
		case model.KindNATGateway:
			silent = body.State == "deleted" || body.State == "failed"
		case model.KindInstance:
			// A node with no interface object shows only in its group's subnets.
			silent = len(body.NetworkInterfaces) == 0 || nodeSubnets[body.SubnetID]
		}
		if !silent {
			t.Errorf("%s is in neither the fragment nor a problem", o.Key)
		}
	}
}

// testProblem is what a test states about a problem; its message is free.
type testProblem struct {
	reason  model.ReasonCode
	subject string
	locator string
}

func testInvalid(kind model.ObjectKind, id, locator string) testProblem {
	return testProblem{model.ReasonObjectInvalid, string(testKey(kind, id)), locator}
}

func testProblemOf(reason model.ReasonCode, kind model.ObjectKind, id, locator string) testProblem {
	return testProblem{reason, string(testKey(kind, id)), locator}
}

func testWantProblems(t *testing.T, f model.Fragment, want ...testProblem) {
	t.Helper()
	got := make([]testProblem, 0, len(f.Problems))
	for _, p := range f.Problems {
		q := testProblem{reason: p.Reason, subject: p.Subject}
		if p.Origin != nil {
			q.locator = p.Origin.Locator
		}
		got = append(got, q)
	}
	order := func(a, b testProblem) int {
		return cmp.Or(cmp.Compare(a.reason, b.reason), cmp.Compare(a.subject, b.subject), cmp.Compare(a.locator, b.locator))
	}
	want = slices.Clone(want)
	slices.SortFunc(want, order)
	slices.SortFunc(got, order)
	if !slices.Equal(got, want) {
		t.Errorf("problems (reason subject locator)\n got: %v\nwant: %v", got, want)
	}
}

func testGate(f model.Fragment, id model.GateID) (model.Gate, bool) {
	for _, g := range f.Gates {
		if g.ID == id {
			return g, true
		}
	}
	return model.Gate{}, false
}

func testMustGate(t *testing.T, f model.Fragment, id model.GateID) model.Gate {
	t.Helper()
	g, ok := testGate(f, id)
	if !ok {
		t.Fatalf("no gate %s in %s", id, testJSON(t, f))
	}
	return g
}

// testGatesOf returns the IDs of the gates made of the object.
func testGatesOf(f model.Fragment, key model.ObjectKey) []model.GateID {
	var out []model.GateID
	for _, g := range f.Gates {
		if g.Object == key {
			out = append(out, g.ID)
		}
	}
	return out
}

// testEqual compares the JSON forms, which treat a nil and an empty omitted
// list alike.
func testEqual(t *testing.T, what string, got, want any) {
	t.Helper()
	if g, w := testJSON(t, got), testJSON(t, want); g != w {
		t.Errorf("%s\n got: %s\nwant: %s", what, g, w)
	}
}

func testPrefix(s string) netip.Prefix { return netip.MustParsePrefix(s) }

func testPrefixes(s ...string) []netip.Prefix {
	out := []netip.Prefix{}
	for _, p := range s {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}

func testAddrs(s ...string) []netip.Addr {
	out := []netip.Addr{}
	for _, a := range s {
		out = append(out, netip.MustParseAddr(a))
	}
	return out
}

func testList(items ...testMap) []any {
	out := []any{}
	for _, i := range items {
		out = append(out, i)
	}
	return out
}

// testEach lists one {field: id} map per ID, the shape AWS gives ID lists.
func testEach(field string, ids ...string) []any {
	out := []any{}
	for _, id := range ids {
		out = append(out, testMap{field: id})
	}
	return out
}

// testTags lists tags from key, value pairs.
func testTags(pairs ...string) []any {
	out := []any{}
	for pair := range slices.Chunk(pairs, 2) {
		out = append(out, testMap{"Key": pair[0], "Value": pair[len(pair)-1]})
	}
	return out
}

func testSubnet(id, cidr, zone string, tags ...string) model.Object {
	return testObj(model.KindSubnet, id, testMap{
		"VpcId": testVPCID, "CidrBlock": cidr, "AvailabilityZone": zone, "Tags": testTags(tags...),
	})
}

func testVPC(id string, cidrs ...string) model.Object {
	return testObj(model.KindVPC, id, testMap{
		"CidrBlock": cidrs[0], "CidrBlockAssociationSet": testEach("CidrBlock", cidrs...),
	})
}
