package model_test

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

// testRowEndpoints are a, b and d with one class and c with two, so a → b has
// one class pair and a → c two; SameNode adds a pair per shared location.
func testRowEndpoints() []model.Endpoint {
	one := place("ng1/subnet-a", "ng1", "subnet-a", "10.0.1.0/24")
	two := place("ng1/subnet-b", "ng1", "subnet-b", "10.0.2.0/24")
	return []model.Endpoint{workload("a", one), workload("b", one), workload("c", one, two), workload("d", one)}
}

func testRowKey(source, destination model.EndpointKey, from, to uint16) model.PathKey {
	return model.PathKey{
		Source: source, Destination: destination,
		Ports: model.PortRange{Protocol: model.ProtocolTCP, From: from, To: to},
	}
}

func testRowPath(source, destination model.EndpointKey, from, to uint16) model.Path {
	return model.Path{Key: testRowKey(source, destination, from, to), Verdict: model.Allow}
}

// testRowValid returns fresh rows of source a that hold every invariant.
func testRowValid() ([]model.Path, []model.Change) {
	placed := testRowPath("a", "c", 1, 9)
	placed.Verdict, placed.SameNode, placed.Outcomes = model.PlacementDependent, true, "PBP"
	unknown := testRowPath("a", "d", 1, 9)
	unknown.Verdict = model.Unknown
	low, high := model.ReasonHostNetwork, model.ReasonPolicyEnforcementUnknown
	if low > high {
		low, high = high, low
	}
	unknown.Reasons = []model.ReasonCode{low, high}

	pair := func(name string) model.ClassPair {
		c := place(name, "ng1", name, "10.0.1.0/24", "10.0.3.0/24")
		c.SecurityGroups = []string{"sg-1", "sg-2"}
		d := place(name, "ng1", name, "10.0.1.0/24", "10.0.3.0/24")
		d.SecurityGroups = []string{"sg-1", "sg-2"}
		return model.ClassPair{Source: c, Destination: d}
	}
	pairs := func() []model.ClassPair { return []model.ClassPair{pair("s1"), pair("s2")} }
	change := func(destination model.EndpointKey) model.Change {
		return model.Change{
			Key: testRowKey("a", destination, 1, 9), Opened: pairs(), Closed: pairs(),
			PossiblyOpened: pairs(), PossiblyClosed: pairs(), Undetermined: pairs(),
		}
	}
	paths := []model.Path{testRowPath("a", "b", 1, 9), testRowPath("a", "b", 10, 20), placed, unknown}
	// A change may name an endpoint the analysis no longer has.
	return paths, []model.Change{change("b"), change("gone")}
}

func TestRowCheckAcceptsValidRows(t *testing.T) {
	check := model.NewRowCheck(testRowEndpoints())
	paths, changes := testRowValid()
	for name, err := range map[string]error{
		"both": check.Source(paths, changes), "paths only": check.Source(paths, nil),
		"changes only": check.Source(nil, changes), "nothing": check.Source(nil, nil),
		"another source after": check.Source([]model.Path{testRowPath("b", "a", 1, 9)}, nil),
	} {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The count of class pairs follows the destination and SameNode from one path
// to the next.
func TestRowCheckCountsClassPairsPerPair(t *testing.T) {
	placed := func(destination model.EndpointKey, from uint16, sameNode bool, outcomes string) model.Path {
		p := testRowPath("a", destination, from, from)
		p.Verdict, p.SameNode, p.Outcomes = model.PlacementDependent, sameNode, outcomes
		return p
	}
	tests := []struct {
		name  string
		paths []model.Path
		index string // of the broken path; "" when all are valid
	}{
		{"destination changes", []model.Path{placed("c", 1, false, "PB"), placed("d", 1, true, "PB")}, ""},
		{"stale count of another destination", []model.Path{placed("c", 1, false, "PB"), placed("d", 1, false, "PB")}, "paths[1]"},
		{"SameNode changes", []model.Path{placed("c", 1, false, "PB"), placed("c", 2, true, "PBP")}, ""},
		{"stale count without SameNode", []model.Path{placed("c", 1, false, "PB"), placed("c", 2, true, "PB")}, "paths[1]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := model.NewRowCheck(testRowEndpoints()).Source(tt.paths, nil)
			switch {
			case tt.index == "":
				if err != nil {
					t.Errorf("Source = %v, want nil", err)
				}
			case err == nil || !strings.Contains(err.Error(), tt.index) || !strings.Contains(err.Error(), "outcomes"):
				t.Errorf("Source = %v, want an error about the outcomes of %s", err, tt.index)
			}
		})
	}
}

type testRows struct {
	paths   []model.Path
	changes []model.Change
}

type testBrokenRows struct {
	name  string
	spoil func(r *testRows)
	want  []string // parts of the error
}

// testBrokenPathRows break one rule of the paths, or of which rows a call holds.
func testBrokenPathRows() []testBrokenRows {
	outcomes := func(verdict model.Verdict, letters string) func(r *testRows) {
		return func(r *testRows) { r.paths[2].Verdict, r.paths[2].Outcomes = verdict, letters }
	}
	return []testBrokenRows{
		{"a path of another source", func(r *testRows) { r.paths[3].Key.Source = "b" }, []string{"paths[3]", "another source"}},
		{"a change of another source", func(r *testRows) { r.changes[1].Key.Source = "b" }, []string{"changes[1]", "another source"}},
		{"changes of another source than the paths", func(r *testRows) {
			r.changes[0].Key.Source, r.changes[1].Key.Source = "b", "b"
		}, []string{"changes[0]", "another source"}},
		{"paths swapped", func(r *testRows) { r.paths[0], r.paths[1] = r.paths[1], r.paths[0] }, []string{"paths[1]", "order"}},
		{"a path key twice", func(r *testRows) {
			r.paths[1].Key = r.paths[0].Key
			r.paths[1].Key.Ports.To = 100
		}, []string{"paths[1]", "tied"}},
		{"changes swapped", func(r *testRows) { r.changes[0], r.changes[1] = r.changes[1], r.changes[0] }, []string{"changes[1]", "order"}},
		{"a change key twice", func(r *testRows) { r.changes[1].Key = r.changes[0].Key }, []string{"changes[1]", "tied"}},
		{"destination not among the endpoints", func(r *testRows) { r.paths[3].Key.Destination = "e" }, []string{"paths[3]", "not among the endpoints"}},
		{"an unknown outcome letter", outcomes(model.PlacementDependent, "PBX"), []string{"paths[2]", "letter"}},
		{"too few outcome letters", outcomes(model.PlacementDependent, "PB"), []string{"paths[2]", "class pairs"}},
		{"too many outcome letters", outcomes(model.PlacementDependent, "PBPP"), []string{"paths[2]", "class pairs"}},
		{"outcomes all the same", outcomes(model.Allow, "PPP"), []string{"paths[2]", "all the same"}},
		{"verdict against the outcomes", outcomes(model.Allow, "PBP"), []string{"paths[2]", "verdict"}},
		{"unknown outcomes as placement dependent", outcomes(model.PlacementDependent, "PUP"), []string{"paths[2]", "verdict"}},
		{"placement dependent without outcomes", outcomes(model.PlacementDependent, ""), []string{"paths[2]", "without outcomes"}},
		{"no verdict", outcomes("", ""), []string{"paths[2]", "without outcomes"}},
		{"reasons out of order", func(r *testRows) {
			p := r.paths[3].Reasons
			p[0], p[1] = p[1], p[0]
		}, []string{"paths[3]", "reasons"}},
		{"a reason twice", func(r *testRows) { r.paths[3].Reasons[1] = r.paths[3].Reasons[0] }, []string{"paths[3]", "reasons"}},
		{"an input reason on an allowed path", func(r *testRows) {
			r.paths[0].Reasons = []model.ReasonCode{model.ReasonSourceUnread}
		}, []string{"paths[0]", "input-level"}},
	}
}

// testBrokenChangeRows break the order of every list a change holds.
func testBrokenChangeRows() []testBrokenRows {
	lists := map[string]func(c *model.Change) []model.ClassPair{
		"opened":         func(c *model.Change) []model.ClassPair { return c.Opened },
		"closed":         func(c *model.Change) []model.ClassPair { return c.Closed },
		"possiblyOpened": func(c *model.Change) []model.ClassPair { return c.PossiblyOpened },
		"possiblyClosed": func(c *model.Change) []model.ClassPair { return c.PossiblyClosed },
		"undetermined":   func(c *model.Change) []model.ClassPair { return c.Undetermined },
	}
	ends := map[string]func(p *model.ClassPair) *model.PlacementClass{
		"source":      func(p *model.ClassPair) *model.PlacementClass { return &p.Source },
		"destination": func(p *model.ClassPair) *model.PlacementClass { return &p.Destination },
	}
	var out []testBrokenRows
	for name, list := range lists {
		out = append(out,
			testBrokenRows{name + " pairs swapped", func(r *testRows) {
				p := list(&r.changes[1])
				p[0], p[1] = p[1], p[0]
			}, []string{"changes[1]", name}},
			testBrokenRows{name + " pair twice", func(r *testRows) {
				p := list(&r.changes[1])
				p[1] = p[0]
			}, []string{"changes[1]", name}},
		)
		for end, class := range ends {
			out = append(out,
				testBrokenRows{name + " " + end + " addresses out of order", func(r *testRows) {
					a := class(&list(&r.changes[1])[0]).Addresses
					a[0], a[1] = netip.MustParsePrefix("10.0.3.0/24"), netip.MustParsePrefix("10.0.1.0/24")
				}, []string{"changes[1]", end, "addresses"}},
				testBrokenRows{name + " " + end + " security groups twice", func(r *testRows) {
					g := class(&list(&r.changes[1])[0]).SecurityGroups
					g[1] = g[0]
				}, []string{"changes[1]", end, "securityGroups"}},
			)
		}
	}
	return out
}

// Every error names the source and the row's index in its list.
func TestRowCheckRefusesBrokenRows(t *testing.T) {
	for _, tt := range append(testBrokenPathRows(), testBrokenChangeRows()...) {
		t.Run(tt.name, func(t *testing.T) {
			var r testRows
			r.paths, r.changes = testRowValid()
			check := model.NewRowCheck(testRowEndpoints())
			if err := check.Source(r.paths, r.changes); err != nil {
				t.Fatalf("setup: %v", err)
			}
			tt.spoil(&r)
			err := check.Source(r.paths, r.changes)
			if err == nil {
				t.Fatal("Source = nil, want an error")
			}
			for _, part := range append([]string{`"a"`}, tt.want...) {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("Source = %q, want it to hold %q", err, part)
				}
			}
		})
	}
}

// A source that is not an endpoint, or an end without a class, is refused.
func TestRowCheckRefusesUnusableEnds(t *testing.T) {
	endpoints := testRowEndpoints()
	endpoints[1].Classes = nil // b
	for name, tt := range map[string]struct {
		path model.Path
		want string
	}{
		"source not among the endpoints": {testRowPath("e", "a", 1, 9), "not among the endpoints"},
		"destination without any class":  {testRowPath("a", "b", 1, 9), "no placement class"},
		"source without any class":       {testRowPath("b", "a", 1, 9), "no placement class"},
	} {
		err := model.NewRowCheck(endpoints).Source([]model.Path{tt.path}, nil)
		if err == nil || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "paths[0]") ||
			!strings.Contains(err.Error(), `"`+string(tt.path.Key.Source)+`"`) {
			t.Errorf("%s: Source = %v", name, err)
		}
	}
}
