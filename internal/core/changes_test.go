package core_test

import (
	"context"
	"encoding/json"
	"net/netip"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The expectations follow model.Change and the contract of step 5.

// testDiff analyzes b1 under l1 as the stored Before (ID 42) and b2 under l2
// against it.
func testDiff(t testing.TB, b1 model.Bundle, l1 model.Limits, b2 model.Bundle, l2 model.Limits) testutil.Listed {
	t.Helper()
	before := analyzeLimits(t, b1, l1)
	before.ID = testBeforeID
	m := before.ToModel(t)
	b2.Before = &m
	return analyzeLimits(t, b2, l2)
}

func testDiffRoomy(t testing.TB, b1, b2 model.Bundle) testutil.Listed {
	t.Helper()
	return testDiff(t, b1, roomy(), b2, roomy())
}

// testChangesOf returns the Changes from source to destination, in result order.
func testChangesOf(a testutil.Listed, source, destination model.EndpointKey) []model.Change {
	var out []model.Change
	for _, c := range a.Changes {
		if c.Key.Source == source && c.Key.Destination == destination {
			out = append(out, c)
		}
	}
	return out
}

// testChangeAt returns the one Change of the pair that covers the port.
func testChangeAt(t testing.TB, a testutil.Listed, source, destination model.EndpointKey, protocol model.Protocol, port uint16) (model.Change, bool) {
	t.Helper()
	var found []model.Change
	for _, c := range testChangesOf(a, source, destination) {
		if c.Key.Ports.Protocol == protocol && c.Key.Ports.From <= port && port <= c.Key.Ports.To {
			found = append(found, c)
		}
	}
	if len(found) > 1 {
		t.Fatalf("%s → %s %s/%d: %d changes cover it", source, destination, protocol, port, len(found))
	}
	if len(found) == 0 {
		return model.Change{}, false
	}
	return found[0], true
}

// testClassPair is the pair of the first classes of source and destination in a.
func testClassPair(t testing.TB, a testutil.Listed, source, destination model.EndpointKey) model.ClassPair {
	t.Helper()
	return model.ClassPair{
		Source:      endpoint(t, a, source).Classes[0],
		Destination: endpoint(t, a, destination).Classes[0],
	}
}

// testLists returns the five lists of c by name.
func testLists(c model.Change) map[string][]model.ClassPair {
	return map[string][]model.ClassPair{
		"opened": c.Opened, "closed": c.Closed, "possiblyOpened": c.PossiblyOpened,
		"possiblyClosed": c.PossiblyClosed, "undetermined": c.Undetermined,
	}
}

// wantOnly checks that c lists exactly pairs in the named list and nothing else.
func wantOnly(t testing.TB, c model.Change, list string, pairs ...model.ClassPair) {
	t.Helper()
	for name, got := range testLists(c) {
		if name == list {
			if !reflect.DeepEqual(got, pairs) {
				t.Errorf("%s: %s = %+v, want %+v", c.Key, name, got, pairs)
			}
		} else if len(got) != 0 {
			t.Errorf("%s: %s = %+v, want empty", c.Key, name, got)
		}
	}
}

// testWebAPIDocs are the two workloads the cases are about.
func testWebAPIDocs(more ...string) []string {
	return append([]string{deploy("default", "web", "", ""), deploy("default", "api", "", "")}, more...)
}

func testLab(t testing.TB, more ...string) model.Bundle {
	t.Helper()
	return lab(t, testWebAPIDocs(more...)...)
}

func TestChangesBaseAndPurity(t *testing.T) {
	b1 := testLab(t)
	b2 := testLab(t, denyIngress("default"))
	before := testBefore(t, b1)
	after := testWithBefore(t, b2, before)
	a := analyze(t, after)
	if a.Base != testBeforeID {
		t.Errorf("Base %d, want %d", a.Base, testBeforeID)
	}
	if len(a.Changes) == 0 {
		t.Fatal("no Changes")
	}
	if !reflect.DeepEqual(testutil.List(t, *after.Before), testBefore(t, b1)) {
		t.Error("Analyze modified the Before")
	}

	t.Run("byte-equal JSON", func(t *testing.T) {
		x, err1 := json.Marshal(a)
		y, err2 := json.Marshal(analyze(t, testWithBefore(t, b2, testBefore(t, b1))))
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		if string(x) != string(y) {
			t.Error("two runs differ")
		}
	})
	t.Run("GOMAXPROCS", func(t *testing.T) {
		defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
		one, _ := json.Marshal(analyze(t, testWithBefore(t, b2, testBefore(t, b1))))
		runtime.GOMAXPROCS(8)
		many, _ := json.Marshal(analyze(t, testWithBefore(t, b2, testBefore(t, b1))))
		if string(one) != string(many) {
			t.Error("results differ between GOMAXPROCS 1 and 8")
		}
	})
	t.Run("result shares nothing with Before", func(t *testing.T) {
		bf := testBefore(t, b1)
		passed := testWithBefore(t, b2, bf)
		pre := analyze(t, passed)
		for _, c := range pre.Changes {
			for _, l := range testLists(c) {
				for _, cp := range l {
					for _, ad := range [][]netip.Prefix{cp.Source.Addresses, cp.Destination.Addresses} {
						for i := range ad {
							ad[i] = netip.Prefix{}
						}
					}
					for _, sg := range [][]string{cp.Source.SecurityGroups, cp.Destination.SecurityGroups} {
						for i := range sg {
							sg[i] = "mutated"
						}
					}
				}
			}
		}
		if !reflect.DeepEqual(testutil.List(t, *passed.Before), testBefore(t, b1)) {
			t.Error("changing a Change's classes changed the Before")
		}
	})
	t.Run("only Base and Changes differ from no Before", func(t *testing.T) {
		with := analyze(t, testWithBefore(t, b2, testBefore(t, b1)))
		plain := analyze(t, b2)
		with.Base, with.Changes, with.Transition = 0, nil, nil
		plain.Base, plain.Changes = 0, nil
		if !reflect.DeepEqual(with, plain) {
			t.Error("a compared Before changed a field other than Base and Changes")
		}
	})
	t.Run("no Before", func(t *testing.T) {
		plain := analyze(t, b2)
		if plain.Base != 0 || len(plain.Changes) != 0 {
			t.Errorf("Base %d, %d Changes, want none", plain.Base, len(plain.Changes))
		}
	})
}

func TestSelfCompare(t *testing.T) {
	b := testLab(t, ingressPorts("default", "in", "api", "{port: 80}"))
	a := testDiffRoomy(t, b, b)
	if a.Base != testBeforeID || len(a.Changes) != 0 {
		t.Errorf("Base %d, Changes %+v, want Base %d and none", a.Base, a.Changes, testBeforeID)
	}
}

func TestSelfCompareCutOff(t *testing.T) {
	b := testLab(t)
	cut := roomy()
	cut.Evaluations = 1
	a := testDiff(t, b, cut, b, cut)
	if a.Base != testBeforeID {
		t.Errorf("Base %d", a.Base)
	}
	if len(a.Changes) != len(a.Paths) || len(a.Paths) == 0 {
		t.Fatalf("%d Changes for %d paths, want one each", len(a.Changes), len(a.Paths))
	}
	for i, c := range a.Changes {
		if c.Key != a.Paths[i].Key {
			t.Errorf("Change %d is %s, want %s", i, c.Key, a.Paths[i].Key)
		}
		if c.Before != model.Unknown || c.After != model.Unknown {
			t.Errorf("%s: %s → %s, want unknown on both", c.Key, c.Before, c.After)
		}
		if len(c.Undetermined) == 0 || len(c.Opened)+len(c.Closed)+len(c.PossiblyOpened)+len(c.PossiblyClosed) != 0 {
			t.Errorf("%s: %+v, want Undetermined pairs only", c.Key, c)
		}
	}
}

func TestChangeClosedAndOpened(t *testing.T) {
	open := testLab(t)
	closed := testLab(t, denyIngress("default"))

	t.Run("closed", func(t *testing.T) {
		a := testDiffRoomy(t, open, closed)
		cs := testChangesOf(a, web, api)
		if len(cs) != 2 {
			t.Fatalf("%d web→api Changes, want 2 (tcp, udp)", len(cs))
		}
		for _, c := range cs {
			if c.Before != model.Allow || c.After != model.Deny {
				t.Errorf("%s: %s → %s, want allow → deny", c.Key, c.Before, c.After)
			}
			wantOnly(t, c, "closed", testClassPair(t, a, web, api))
		}
	})
	t.Run("opened", func(t *testing.T) {
		a := testDiffRoomy(t, closed, open)
		cs := testChangesOf(a, web, api)
		if len(cs) != 2 {
			t.Fatalf("%d web→api Changes, want 2", len(cs))
		}
		for _, c := range cs {
			if c.Before != model.Deny || c.After != model.Allow {
				t.Errorf("%s: %s → %s, want deny → allow", c.Key, c.Before, c.After)
			}
			wantOnly(t, c, "opened", testClassPair(t, a, web, api))
		}
	})
}

func TestChangePorts(t *testing.T) {
	in := func(ports string) model.Bundle { return testLab(t, ingressPorts("default", "in", "api", ports)) }

	t.Run("one port added", func(t *testing.T) {
		a := testDiffRoomy(t, in("{port: 80}"), in("{port: 80}, {port: 81}"))
		cs := testChangesOf(a, web, api)
		if len(cs) != 1 {
			t.Fatalf("%d web→api Changes %+v, want 1", len(cs), cs)
		}
		if want := pathKey(web, api, model.ProtocolTCP, 81, 81); cs[0].Key != want {
			t.Errorf("key %s, want %s", cs[0].Key, want)
		}
		wantOnly(t, cs[0], "opened", testClassPair(t, a, web, api))
		if _, ok := testChangeAt(t, a, web, api, model.ProtocolTCP, 80); ok {
			t.Error("a Change at tcp/80")
		}
		if _, ok := testChangeAt(t, a, web, api, model.ProtocolUDP, 81); ok {
			t.Error("a Change for udp")
		}
	})
	t.Run("shifted range", func(t *testing.T) {
		a := testDiffRoomy(t, in("{port: 80, endPort: 90}"), in("{port: 85, endPort: 95}"))
		cs := testChangesOf(a, web, api)
		if len(cs) != 2 {
			t.Fatalf("%d web→api Changes %+v, want 2", len(cs), cs)
		}
		cp := testClassPair(t, a, web, api)
		if want := pathKey(web, api, model.ProtocolTCP, 80, 84); cs[0].Key != want {
			t.Errorf("first key %s, want %s", cs[0].Key, want)
		}
		wantOnly(t, cs[0], "closed", cp)
		if want := pathKey(web, api, model.ProtocolTCP, 91, 95); cs[1].Key != want {
			t.Errorf("second key %s, want %s", cs[1].Key, want)
		}
		wantOnly(t, cs[1], "opened", cp)
	})
}

func TestChangeEndpointAddedAndRemoved(t *testing.T) {
	db := dep("default", "db")
	base := testLab(t)
	// db takes no ingress, so every path into it is denied on its side.
	withDB := testLab(t, deploy("default", "db", "", ""),
		policy("default", "deny-db", "podSelector: {matchLabels: {app: db}}, policyTypes: [Ingress]"))

	t.Run("added", func(t *testing.T) {
		a := testDiffRoomy(t, base, withDB)
		cs := testChangesOf(a, db, web)
		if len(cs) == 0 {
			t.Fatal("no Change for db → web")
		}
		for _, c := range cs {
			if c.Before != "" || c.After != model.Allow {
				t.Errorf("%s: %q → %q, want \"\" → allow", c.Key, c.Before, c.After)
			}
			wantOnly(t, c, "opened", testClassPair(t, a, db, web))
		}
		for _, c := range a.Changes {
			if c.Key.Destination == db {
				t.Errorf("%s: a denied path of an added endpoint is a Change: %+v", c.Key, c)
			}
		}
	})
	t.Run("removed", func(t *testing.T) {
		a := testDiffRoomy(t, withDB, base)
		cs := testChangesOf(a, db, web)
		if len(cs) == 0 {
			t.Fatal("no Change for db → web")
		}
		for _, c := range cs {
			if c.After != "" || c.Before != model.Allow {
				t.Errorf("%s: %q → %q, want allow → \"\"", c.Key, c.Before, c.After)
			}
			if len(c.Closed) != 1 {
				t.Errorf("%s: Closed %+v, want one pair", c.Key, c.Closed)
			}
		}
		for _, c := range a.Changes {
			if c.Key.Destination == db {
				t.Errorf("%s: a denied path of a removed endpoint is a Change", c.Key)
			}
		}
	})
}

func TestChangeUnknown(t *testing.T) {
	cut := roomy()
	cut.Evaluations = 1
	allow := testLab(t)
	deny := testLab(t, denyIngress("default"))

	for _, tc := range []struct {
		name     string
		b1       model.Bundle
		l1       model.Limits
		b2       model.Bundle
		l2       model.Limits
		list     string
		bef, aft model.Verdict
	}{
		{"deny to unknown", deny, roomy(), deny, cut, "possiblyOpened", model.Deny, model.Unknown},
		{"allow to unknown", allow, roomy(), allow, cut, "possiblyClosed", model.Allow, model.Unknown},
		{"unknown to allow", allow, cut, allow, roomy(), "possiblyOpened", model.Unknown, model.Allow},
		{"unknown to deny", deny, cut, deny, roomy(), "possiblyClosed", model.Unknown, model.Deny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testDiff(t, tc.b1, tc.l1, tc.b2, tc.l2)
			cs := testChangesOf(a, web, api)
			if len(cs) == 0 {
				t.Fatal("no web→api Change")
			}
			for _, c := range cs {
				if c.Before != tc.bef || c.After != tc.aft {
					t.Errorf("%s: %s → %s, want %s → %s", c.Key, c.Before, c.After, tc.bef, tc.aft)
				}
				wantOnly(t, c, tc.list, testClassPair(t, a, web, api))
			}
		})
	}
}

func TestChangeInternetAddresses(t *testing.T) {
	egress := func(block string) model.Bundle { return testLab(t, egressTo("out", block)) }
	space := sets.NewIntervalSpace()
	pfx := netip.MustParsePrefix

	t.Run("hole punched in everything", func(t *testing.T) {
		a := testDiffRoomy(t, egress("{cidr: 0.0.0.0/0}"), egress("{cidr: 0.0.0.0/0, except: [8.8.8.0/24]}"))
		cs := testChangesOf(a, web, model.EndpointInternet)
		if len(cs) == 0 {
			t.Fatal("no web→internet Change")
		}
		for _, c := range cs {
			if len(c.Closed) != 1 || len(c.Opened)+len(c.PossiblyOpened)+len(c.PossiblyClosed)+len(c.Undetermined) != 0 {
				t.Fatalf("%s: %+v, want one Closed pair", c.Key, c)
			}
			if got := c.Closed[0].Destination.Addresses; !slices.Equal(got, []netip.Prefix{pfx("8.8.8.0/24")}) {
				t.Errorf("%s: destination addresses %v, want [8.8.8.0/24]", c.Key, got)
			}
			if c.Closed[0].Source.Name != endpoint(t, a, web).Classes[0].Name {
				t.Errorf("%s: source %+v, want web's class", c.Key, c.Closed[0].Source)
			}
		}
	})
	t.Run("narrower except", func(t *testing.T) {
		a := testDiffRoomy(t, egress("{cidr: 0.0.0.0/0, except: [8.8.0.0/16]}"),
			egress("{cidr: 0.0.0.0/0, except: [8.8.8.0/24]}"))
		rest := space.Addrs(pfx("8.8.0.0/16")).Diff(space.Addrs(pfx("8.8.8.0/24"))).Prefixes()
		cs := testChangesOf(a, web, model.EndpointInternet)
		if len(cs) == 0 {
			t.Fatal("no web→internet Change")
		}
		for _, c := range cs {
			if len(c.Opened) != 1 || len(c.Closed)+len(c.PossiblyOpened)+len(c.PossiblyClosed)+len(c.Undetermined) != 0 {
				t.Fatalf("%s: %+v, want one Opened pair", c.Key, c)
			}
			if got := c.Opened[0].Destination.Addresses; !slices.Equal(got, rest) {
				t.Errorf("%s: destination addresses %v, want %v", c.Key, got, rest)
			}
		}
	})
}

func TestChangePodCIDRs(t *testing.T) {
	p1 := testutil.LabProfile()
	p2 := testutil.LabProfile()
	p2.PodCIDRs = []netip.Prefix{netip.MustParsePrefix("10.245.0.0/16")}
	docs := func(more ...string) []string { return testWebAPIDocs(more...) }

	t.Run("outcomes unchanged", func(t *testing.T) {
		a := testDiffRoomy(t, app(t, p1, docs()...), app(t, p2, docs()...))
		if cs := testChangesOf(a, web, api); len(cs) != 0 {
			t.Errorf("web→api Changes %+v, want none", cs)
		}
	})
	t.Run("outcomes changed", func(t *testing.T) {
		a := testDiffRoomy(t, app(t, p1, docs()...), app(t, p2, docs(denyIngress("default"))...))
		cs := testChangesOf(a, web, api)
		if len(cs) == 0 {
			t.Fatal("no web→api Change")
		}
		want := testClassPair(t, a, web, api)
		if got := want.Source.Addresses; !slices.Equal(got, p2.PodCIDRs) {
			t.Fatalf("after class addresses %v, want %v", got, p2.PodCIDRs)
		}
		for _, c := range cs {
			wantOnly(t, c, "closed", want)
		}
	})
}

func TestChangesSwapSides(t *testing.T) {
	in := func(ports string, more ...string) model.Bundle {
		return testLab(t, append([]string{ingressPorts("default", "in", "api", ports)}, more...)...)
	}
	db := deploy("default", "db", "", "")
	cut := roomy()
	cut.Evaluations = 1
	b1, b2 := in("{port: 80, endPort: 90}"), in("{port: 85, endPort: 95}", db)

	swapped := map[string]string{"opened": "closed", "closed": "opened",
		"possiblyOpened": "possiblyClosed", "possiblyClosed": "possiblyOpened", "undetermined": "undetermined"}
	for _, tc := range []struct {
		name   string
		l1, l2 model.Limits
	}{{"roomy", roomy(), roomy()}, {"cut before", cut, roomy()}, {"cut after", roomy(), cut}} {
		t.Run(tc.name, func(t *testing.T) {
			fwd := testDiff(t, b1, tc.l1, b2, tc.l2)
			rev := testDiff(t, b2, tc.l2, b1, tc.l1)
			if len(fwd.Changes) == 0 {
				t.Fatal("no Changes")
			}
			keys := func(a testutil.Listed) []model.PathKey {
				var out []model.PathKey
				for _, c := range a.Changes {
					out = append(out, c.Key)
				}
				return out
			}
			if !slices.Equal(keys(fwd), keys(rev)) {
				t.Fatalf("keys differ:\n%v\n%v", keys(fwd), keys(rev))
			}
			for i, f := range fwd.Changes {
				r := rev.Changes[i]
				if f.Before != r.After || f.After != r.Before {
					t.Errorf("%s: %q → %q against %q → %q", f.Key, f.Before, f.After, r.Before, r.After)
				}
				rl := testLists(r)
				for name, l := range testLists(f) {
					if !slices.EqualFunc(l, rl[swapped[name]], func(x, y model.ClassPair) bool { return reflect.DeepEqual(x, y) }) {
						t.Errorf("%s: %s %+v, reverse %s %+v", f.Key, name, l, swapped[name], rl[swapped[name]])
					}
				}
			}
		})
	}
}

func TestExplainIgnoresComparedBefore(t *testing.T) {
	b1 := testLab(t, ingressPorts("default", "in", "api", "{port: 80}"))
	b2 := testLab(t, ingressPorts("default", "in", "api", "{port: 80}, {port: 81}"))
	an := newAnalyzerWith(t, adapters(), roomy())
	// Keys come from the after side's paths: Explain accepts only a key
	// that is exactly one path.
	var keys []model.PathKey
	var untouched *model.PathKey
	for _, p := range analyze(t, b2).Paths {
		k := p.Key
		r := k.Ports
		webAPITCP := k.Source == web && k.Destination == api && r.Protocol == model.ProtocolTCP
		if webAPITCP && r.From <= 81 && 81 <= r.To {
			keys = append(keys, k) // contains the changed piece
		} else if untouched == nil && !webAPITCP {
			untouched = &k // no Change touches this pair
		}
	}
	if untouched != nil {
		keys = append(keys, *untouched)
	}
	if len(keys) != 2 {
		t.Fatalf("found %d keys to explain, want 2", len(keys))
	}
	for _, k := range keys {
		plain, err := tryExplain(context.Background(), t, an, b2, k)
		if err != nil {
			t.Fatal(err)
		}
		with, err := tryExplain(context.Background(), t, an, testWithBefore(t, b2, testBefore(t, b1)), k)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(plain, with) {
			t.Errorf("%s: Explain differs with a compared Before", k)
		}
	}
}

func TestComparedBeforeBuildsOneSpace(t *testing.T) {
	b1, b2 := testLab(t), testLab(t, denyIngress("default"))
	calls := 0
	counting := func() sets.Space {
		calls++
		return sets.NewIntervalSpace()
	}
	an, err := core.NewAnalyzer(adapters(), counting, core.Options{Limits: roomy()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := try(context.Background(), t, an, testWithBefore(t, b2, testBefore(t, b1))); err != nil {
		t.Fatal(err)
	}
	// testBefore builds its own analyzers; only this one counts.
	if calls != 1 {
		t.Errorf("newSpace called %d times, want 1", calls)
	}
}

// testScribble overwrites every class list of every Change in place, so a
// class that shares memory with another row or with a stored Before would show.
func testScribble(changes []model.Change) {
	for _, c := range changes {
		for _, l := range testLists(c) {
			for _, cp := range l {
				for _, pc := range []model.PlacementClass{cp.Source, cp.Destination} {
					for i := range pc.Addresses {
						pc.Addresses[i] = netip.Prefix{}
					}
					for i := range pc.SecurityGroups {
						pc.SecurityGroups[i] = "mutated"
					}
				}
			}
		}
	}
}

// The listed classes of a removed endpoint are the Before's own.
func TestChangeOfRemovedEndpointSharesNothingWithBefore(t *testing.T) {
	base := testLab(t)
	withDB := testLab(t, deploy("default", "db", "", ""),
		policy("default", "deny-db", "podSelector: {matchLabels: {app: db}}, policyTypes: [Ingress]"))

	bf := testBefore(t, withDB)
	passed := testWithBefore(t, base, bf)
	res, err := try(context.Background(), t, newAnalyzerWith(t, adapters(), roomy()), passed)
	if err != nil {
		t.Fatal(err)
	}
	a := testutil.List(t, res)
	if len(testChangesOf(a, dep("default", "db"), web)) == 0 {
		t.Fatal("no Change for the removed db")
	}
	testScribble(a.Changes)
	// The rows of the result itself: its dictionary, packets and their list.
	clear(res.Paths.Dictionary)
	for _, p := range res.Paths.Packets {
		clear(p.Data)
	}
	clear(res.Paths.Packets)
	if !reflect.DeepEqual(testutil.List(t, *passed.Before), testBefore(t, withDB)) {
		t.Error("changing the classes listed for a removed endpoint changed the Before")
	}
}

// testDests returns the destination Addresses of the pairs, in list order.
func testDests(list []model.ClassPair) [][]netip.Prefix {
	var out [][]netip.Prefix
	for _, p := range list {
		out = append(out, p.Destination.Addresses)
	}
	return out
}

// A list with several class pairs follows model's class pair order: by
// class, whose Addresses compare as lists, each prefix by address. The cases
// check that order for several pairs in one list; they do not check that
// pairs are reordered after alignment (see
// TestChangeListsPairsOfSeveralPoliciesInOrder).
func TestChangeListsSeveralClassPairsInOrder(t *testing.T) {
	egress := func(block string) model.Bundle { return testLab(t, egressTo("out", block)) }
	space := sets.NewIntervalSpace()
	pfx := netip.MustParsePrefix
	one := func(p string) []netip.Prefix { return []netip.Prefix{pfx(p)} }

	t.Run("two holes opened, one closed", func(t *testing.T) {
		// Before denies 1/8 and 200/8; after denies 50/8 only.
		a := testDiffRoomy(t, egress("{cidr: 0.0.0.0/0, except: [200.0.0.0/8, 1.0.0.0/8]}"),
			egress("{cidr: 0.0.0.0/0, except: [50.0.0.0/8]}"))
		cs := testChangesOf(a, web, model.EndpointInternet)
		if len(cs) == 0 {
			t.Fatal("no web→internet Change")
		}
		for _, c := range cs {
			want := [][]netip.Prefix{one("1.0.0.0/8"), one("200.0.0.0/8")}
			if got := testDests(c.Opened); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: Opened %v, want %v", c.Key, got, want)
			}
			if got := testDests(c.Closed); !reflect.DeepEqual(got, [][]netip.Prefix{one("50.0.0.0/8")}) {
				t.Errorf("%s: Closed %v, want [50.0.0.0/8]", c.Key, got)
			}
			if len(c.PossiblyOpened)+len(c.PossiblyClosed)+len(c.Undetermined) != 0 {
				t.Errorf("%s: %+v, want Opened and Closed only", c.Key, c)
			}
		}
	})
	t.Run("overlap parts of two before classes", func(t *testing.T) {
		// Before denies 8.8.8.0/24 and 1.1.1.0/24; after denies 8.8.8.0/25.
		a := testDiffRoomy(t, egress("{cidr: 0.0.0.0/0, except: [8.8.8.0/24, 1.1.1.0/24]}"),
			egress("{cidr: 0.0.0.0/0, except: [8.8.8.0/25]}"))
		rest := space.Addrs(pfx("8.8.8.0/24")).Diff(space.Addrs(pfx("8.8.8.0/25"))).Prefixes()
		want := [][]netip.Prefix{one("1.1.1.0/24"), rest}
		cs := testChangesOf(a, web, model.EndpointInternet)
		if len(cs) == 0 {
			t.Fatal("no web→internet Change")
		}
		for _, c := range cs {
			if got := testDests(c.Opened); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: Opened %v, want %v", c.Key, got, want)
			}
			if len(c.Closed)+len(c.PossiblyOpened)+len(c.PossiblyClosed)+len(c.Undetermined) != 0 {
				t.Errorf("%s: %+v, want Opened only", c.Key, c)
			}
		}
	})
	t.Run("swapped sides give the same order in the opposite list", func(t *testing.T) {
		a := testDiffRoomy(t, egress("{cidr: 0.0.0.0/0, except: [8.8.8.0/25]}"),
			egress("{cidr: 0.0.0.0/0, except: [8.8.8.0/24, 1.1.1.0/24]}"))
		rest := space.Addrs(pfx("8.8.8.0/24")).Diff(space.Addrs(pfx("8.8.8.0/25"))).Prefixes()
		want := [][]netip.Prefix{one("1.1.1.0/24"), rest}
		cs := testChangesOf(a, web, model.EndpointInternet)
		if len(cs) == 0 {
			t.Fatal("no web→internet Change")
		}
		for _, c := range cs {
			if got := testDests(c.Closed); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: Closed %v, want %v", c.Key, got, want)
			}
		}
	})
}

// Two ipBlock destinations opened on one port give one Change with two pairs,
// ordered by destination address.
func TestChangeListsPairsOfSeveralPoliciesInOrder(t *testing.T) {
	rule := func(name, cidr, port string) string {
		return policy("default", name, "podSelector: {matchLabels: {app: web}}, policyTypes: [Egress], egress: [{to: [{ipBlock: {cidr: "+cidr+"}}], ports: [{port: "+port+"}]}]")
	}
	dns := rule("dns", "8.8.8.0/24", "53")
	b1 := testLab(t, dns)
	b2 := testLab(t, dns, rule("web-a", "8.8.8.0/24", "80"), rule("web-b", "9.9.9.0/24", "80"))
	want := [][]netip.Prefix{{netip.MustParsePrefix("8.8.8.0/24")}, {netip.MustParsePrefix("9.9.9.0/24")}}

	check := func(t *testing.T, a testutil.Listed, list func(model.Change) []model.ClassPair) {
		t.Helper()
		c, ok := testChangeAt(t, a, web, model.EndpointInternet, model.ProtocolTCP, 80)
		if !ok {
			t.Fatal("no web→internet Change at tcp/80")
		}
		if got := testDests(list(c)); !reflect.DeepEqual(got, want) {
			t.Errorf("destinations %v, want %v", got, want)
		}
		if n := len(c.Opened) + len(c.Closed) + len(c.PossiblyOpened) + len(c.PossiblyClosed) + len(c.Undetermined); n != 2 {
			t.Errorf("%d pairs in all lists, want the two of one list: %+v", n, c)
		}
	}
	t.Run("opened", func(t *testing.T) {
		check(t, testDiffRoomy(t, b1, b2), func(c model.Change) []model.ClassPair { return c.Opened })
	})
	t.Run("swapped is closed", func(t *testing.T) {
		check(t, testDiffRoomy(t, b2, b1), func(c model.Change) []model.ClassPair { return c.Closed })
	})
}

// Pieces are never merged. "differing verdicts" pins two adjacent ports whose
// Changes differ in verdict (tcp/81 before deny, tcp/82 before placement);
// "equal Changes" pins two adjacent ports whose Changes are equal in all but
// the port, which must stay two Changes.
func TestChangePiecesAreNotMerged(t *testing.T) {
	t.Run("equal Changes", testPiecesEqual)
	t.Run("differing verdicts", testPiecesDiffer)
}

func testPiecesEqual(t *testing.T) {
	rule := func(name, cidr, port string) string {
		return policy("default", name, "podSelector: {matchLabels: {app: web}}, policyTypes: [Egress], egress: [{to: [{ipBlock: {cidr: "+cidr+"}}], ports: [{port: "+port+"}]}]")
	}
	common := []string{rule("a81", "1.1.1.0/24", "81"), rule("a82", "9.9.9.0/24", "82")}
	b1 := testLab(t, common...)
	b2 := testLab(t, append([]string{rule("n81", "8.8.8.0/24", "81"), rule("n82", "8.8.8.0/24", "82")}, common...)...)

	a := testDiffRoomy(t, b1, b2)
	var tcp []model.Change
	for _, c := range testChangesOf(a, web, model.EndpointInternet) {
		if c.Key.Ports.Protocol == model.ProtocolTCP {
			tcp = append(tcp, c)
		}
	}
	if len(tcp) != 2 {
		t.Fatalf("%d web→internet tcp Changes %+v, want 2", len(tcp), tcp)
	}
	for i, port := range []uint16{81, 82} {
		c := tcp[i]
		if want := pathKey(web, model.EndpointInternet, model.ProtocolTCP, port, port); c.Key != want {
			t.Errorf("Change %d is %s, want %s", i, c.Key, want)
		}
		if c.Before != model.PlacementDependent || c.After != model.PlacementDependent {
			t.Errorf("%s: before %q after %q, want placement on both", c.Key, c.Before, c.After)
		}
		if got := testDests(c.Opened); !reflect.DeepEqual(got, [][]netip.Prefix{{netip.MustParsePrefix("8.8.8.0/24")}}) {
			t.Errorf("%s: Opened %v, want [8.8.8.0/24]", c.Key, got)
		}
		if len(c.Closed)+len(c.PossiblyOpened)+len(c.PossiblyClosed)+len(c.Undetermined) != 0 {
			t.Errorf("%s: %+v, want Opened only", c.Key, c)
		}
	}
}

func testPiecesDiffer(t *testing.T) {
	egressRule := func(name, cidr, ports string) string {
		return policy("default", name, "podSelector: {matchLabels: {app: web}}, policyTypes: [Egress], egress: [{to: [{ipBlock: {cidr: "+cidr+"}}], ports: ["+ports+"]}]")
	}
	common := []string{egressRule("all80", "0.0.0.0/0", "{port: 80}"), egressRule("one", "1.1.1.0/24", "{port: 82}")}
	b1 := testLab(t, common...)
	b2 := testLab(t, append([]string{egressRule("dns", "8.8.8.0/24", "{port: 81}, {port: 82}")}, common...)...)

	a := testDiffRoomy(t, b1, b2)
	var tcp []model.Change
	for _, c := range testChangesOf(a, web, model.EndpointInternet) {
		if c.Key.Ports.Protocol == model.ProtocolTCP {
			tcp = append(tcp, c)
		}
	}
	if len(tcp) != 2 {
		t.Fatalf("%d web→internet tcp Changes %+v, want 2", len(tcp), tcp)
	}
	for i, port := range []uint16{81, 82} {
		if want := pathKey(web, model.EndpointInternet, model.ProtocolTCP, port, port); tcp[i].Key != want {
			t.Errorf("Change %d is %s, want %s", i, tcp[i].Key, want)
		}
		if got := testDests(tcp[i].Opened); !reflect.DeepEqual(got, [][]netip.Prefix{{netip.MustParsePrefix("8.8.8.0/24")}}) {
			t.Errorf("%s: Opened %v, want [8.8.8.0/24]", tcp[i].Key, got)
		}
		if len(tcp[i].Closed)+len(tcp[i].PossiblyOpened)+len(tcp[i].PossiblyClosed)+len(tcp[i].Undetermined) != 0 {
			t.Errorf("%s: %+v, want Opened only", tcp[i].Key, tcp[i])
		}
	}
}
