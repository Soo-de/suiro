package core_test

// The expectations follow the contract of core.VerdictChanges. The expected
// list is computed here from the maps the test builds (wantDiff), never from
// the function under test.

import (
	"context"
	"errors"
	"math/rand/v2"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testSeg is one path of a pair and protocol: it starts after the previous
// one and ends at to.
type testSeg struct {
	to uint16
	v  model.Verdict
	// outcomes is set for a PlacementDependent path, and may tell two of them
	// apart.
	outcomes string
}

type testRowKey struct {
	source, destination model.EndpointKey
	protocol            model.Protocol
}

// testMap is one side of a comparison: workload endpoints with their numbers
// of placement classes, and the paths of every ordered pair of them. A pair
// and protocol not in rows is one Deny path.
type testMap struct {
	classes map[model.EndpointKey]int
	rows    map[testRowKey][]testSeg
}

// testNewMap has the endpoints, each with two classes.
func testNewMap(endpoints ...model.EndpointKey) testMap {
	m := testMap{classes: map[model.EndpointKey]int{}, rows: map[testRowKey][]testSeg{}}
	for _, e := range endpoints {
		m.classes[e] = 2
	}
	return m
}

func (m testMap) set(t testing.TB, source, destination model.EndpointKey, protocol model.Protocol, segs string) testMap {
	t.Helper()
	m.rows[testRowKey{source, destination, protocol}] = testSegs(t, segs)
	return m
}

// testSegs reads "79=D,80=A,65535=D": the last port and the verdict of each
// path, A allow, D deny, U unknown, P placement dependent.
func testSegs(t testing.TB, text string) []testSeg {
	t.Helper()
	var out []testSeg
	for _, part := range strings.Split(text, ",") {
		port, letter, _ := strings.Cut(part, "=")
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			t.Fatalf("setup: %q", part)
		}
		v, ok := map[string]model.Verdict{"A": model.Allow, "D": model.Deny, "U": model.Unknown, "P": model.PlacementDependent}[letter]
		if !ok {
			t.Fatalf("setup: %q", part)
		}
		out = append(out, testSeg{to: uint16(n), v: v})
	}
	return out
}

func (m testMap) keys() []model.EndpointKey {
	var out []model.EndpointKey
	for k := range m.classes {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// segs are the paths of one pair and protocol; nil when the side has no pair.
func (m testMap) segs(k testRowKey) []testSeg {
	_, s := m.classes[k.source]
	_, d := m.classes[k.destination]
	if !s || !d || k.source == k.destination {
		return nil
	}
	if segs, ok := m.rows[k]; ok {
		return segs
	}
	return []testSeg{{to: 65535, v: model.Deny}}
}

func testVerdictAt(segs []testSeg, port int) model.Verdict {
	for _, s := range segs {
		if port <= int(s.to) {
			return s.v
		}
	}
	return ""
}

func testProtocols() []model.Protocol { return []model.Protocol{model.ProtocolTCP, model.ProtocolUDP} }

// listed is the analysis of m with its rows, as a stored result.
func (m testMap) listed() testutil.Listed {
	l := testutil.Listed{Analysis: model.Analysis{
		ID: testBeforeID, Kind: model.AnalysisBaseline, Environment: "lab", Status: model.AnalysisDone,
		Fingerprint: "f", SchemaVersion: model.SchemaVersion, AlgorithmVersion: model.AlgorithmVersion,
		Endpoints: []model.Endpoint{},
	}, Paths: []model.Path{}}
	keys := m.keys()
	for _, k := range keys {
		e := model.Endpoint{Key: k, Kind: model.EndpointKindWorkload, Name: string(k), Namespace: "default"}
		for i := range m.classes[k] {
			group := "ng-" + string(rune('a'+i))
			e.Classes = append(e.Classes, model.PlacementClass{Name: group + "/s", NodeGroup: group, Subnet: "s"})
		}
		l.Endpoints = append(l.Endpoints, e)
	}
	for _, source := range keys {
		for _, destination := range keys {
			for _, protocol := range testProtocols() {
				from := 0
				for _, s := range m.segs(testRowKey{source, destination, protocol}) {
					p := model.Path{Key: model.PathKey{Source: source, Destination: destination,
						Ports: model.PortRange{Protocol: protocol, From: uint16(from), To: s.to}}, Verdict: s.v}
					if s.v == model.PlacementDependent {
						p.Outcomes = s.outcomes
						if p.Outcomes == "" {
							p.Outcomes = "P" + strings.Repeat("B", m.classes[source]*m.classes[destination]-1)
						}
					}
					l.Paths = append(l.Paths, p)
					from = int(s.to) + 1
				}
			}
		}
	}
	return l
}

// analysis packs m, and checks that the result is one core may compare.
func (m testMap) analysis(t testing.TB) model.Analysis {
	t.Helper()
	l := m.listed()
	if err := l.Validate(); err != nil {
		t.Fatalf("setup: %v", err)
	}
	a := l.ToModel(t)
	if _, err := pathset.ValidateBefore(a); err != nil {
		t.Fatalf("setup: %v", err)
	}
	return a
}

// added says that only after has the endpoint k.
func (m testMap) added(after testMap, k model.EndpointKey) bool {
	_, had := m.classes[k]
	_, has := after.classes[k]
	return has && !had
}

// wantDiff is the list the contract states: cut where either side is, kept
// where the verdicts differ, joined where touching ranges have the same two. A
// pair with an added endpoint has no entry.
func wantDiff(before, after testMap) []model.Change {
	all := map[model.EndpointKey]bool{}
	for k := range before.classes {
		all[k] = true
	}
	for k := range after.classes {
		all[k] = true
	}
	var keys []model.EndpointKey
	for k := range all {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []model.Change
	for _, source := range keys {
		for _, destination := range keys {
			if before.added(after, source) || before.added(after, destination) {
				continue
			}
			for _, protocol := range testProtocols() {
				k := testRowKey{source, destination, protocol}
				out = append(out, wantRowDiff(k, before.segs(k), after.segs(k))...)
			}
		}
	}
	return out
}

func wantRowDiff(k testRowKey, before, after []testSeg) []model.Change {
	if before == nil && after == nil {
		return nil
	}
	var ends []uint16
	for _, s := range slices.Concat(before, after) {
		ends = append(ends, s.to)
	}
	slices.Sort(ends)
	var out []model.Change
	// from wraps only after the range that ends at 65535, the last one.
	from := uint16(0)
	for _, to := range slices.Compact(ends) {
		b, a := testVerdictAt(before, int(to)), testVerdictAt(after, int(to))
		if b != a {
			last := len(out) - 1
			if last >= 0 && out[last].Key.Ports.To+1 == from && out[last].Before == b && out[last].After == a {
				out[last].Key.Ports.To = to
			} else {
				out = append(out, model.Change{Key: model.PathKey{Source: k.source, Destination: k.destination,
					Ports: model.PortRange{Protocol: k.protocol, From: from, To: to}}, Before: b, After: a})
			}
		}
		from = to + 1
	}
	return out
}

// testAddedKeys are the endpoints only after lists, sorted; nil when none.
func testAddedKeys(before, after []model.Endpoint) []model.EndpointKey {
	had := map[model.EndpointKey]bool{}
	for _, e := range before {
		had[e.Key] = true
	}
	var out []model.EndpointKey
	for _, e := range after {
		if !had[e.Key] {
			out = append(out, e.Key)
		}
	}
	slices.Sort(out)
	return out
}

// testWantAdded checks Added against the two endpoint lists, and that no change
// names one of them.
func testWantAdded(t testing.TB, tr *model.Transition, before, after model.Analysis) {
	t.Helper()
	want := testAddedKeys(before.Endpoints, after.Endpoints)
	if !reflect.DeepEqual(tr.Added, want) {
		t.Errorf("Added = %#v, want %#v", tr.Added, want)
	}
	for _, c := range testSetChanges(t, tr.Verdicts) {
		if slices.Contains(want, c.Key.Source) || slices.Contains(want, c.Key.Destination) {
			t.Errorf("an entry of an added endpoint: %s", c.Key)
		}
	}
}

// testVerdictsOf runs VerdictChanges and unpacks what it gives. It checks what
// holds of every result: From, Added, no causes, changes only, without class
// pair lists, in PathKey order, a packet exactly for the sources listed, and the
// zero PathSet for none.
func testVerdictsOf(t testing.TB, before, after model.Analysis) []model.Change {
	t.Helper()
	got, err := core.VerdictChanges(context.Background(), before, after)
	if err != nil {
		t.Fatalf("VerdictChanges: %v", err)
	}
	if got.From != before.ID || got.Causes != nil || got.Incomparable {
		t.Errorf("From %d (before %d), Causes %v, Incomparable %v", got.From, before.ID, got.Causes, got.Incomparable)
	}
	testWantAdded(t, got, before, after)
	return testSetChanges(t, got.Verdicts)
}

func testSetChanges(t testing.TB, set model.PathSet) []model.Change {
	t.Helper()
	if reflect.DeepEqual(set, model.PathSet{}) {
		return nil
	}
	paths, changes, err := pathset.Unpack(set)
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	if paths != nil {
		t.Fatalf("%d paths in a set of verdict changes", len(paths))
	}
	if len(changes) == 0 {
		t.Fatal("no change, but not the zero PathSet")
	}
	var sources []model.EndpointKey
	for _, c := range changes {
		for name, list := range testLists(c) {
			if len(list) != 0 {
				t.Fatalf("%s: %s pairs in a verdict change", c.Key, name)
			}
		}
		if len(sources) == 0 || sources[len(sources)-1] != c.Key.Source {
			sources = append(sources, c.Key.Source)
		}
	}
	var packets []model.EndpointKey
	for _, p := range set.Packets {
		packets = append(packets, p.Source)
	}
	if !slices.Equal(packets, sources) || !slices.IsSorted(sources) {
		t.Fatalf("packets of %v, changes of %v", packets, sources)
	}
	return changes
}

func testChangeLines(changes []model.Change) string {
	var b strings.Builder
	for _, c := range changes {
		b.WriteString("\n  " + c.Key.String() + " " + string(c.Before) + " > " + string(c.After))
	}
	return b.String()
}

func testWantChanges(t testing.TB, got, want []model.Change) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got:%s\nwant:%s", testChangeLines(got), testChangeLines(want))
	}
}

// testEntry writes one expected change.
func testEntry(source, destination model.EndpointKey, protocol model.Protocol, from, to uint16,
	before, after model.Verdict) model.Change {
	return model.Change{Key: model.PathKey{Source: source, Destination: destination,
		Ports: model.PortRange{Protocol: protocol, From: from, To: to}}, Before: before, After: after}
}

func TestVerdictChangesJoinsAndCuts(t *testing.T) {
	const tcp, udp = model.ProtocolTCP, model.ProtocolUDP
	const A, D, U = model.Allow, model.Deny, model.Unknown
	base := func() testMap { return testNewMap("a", "b", "c") }
	for _, tc := range []struct {
		name          string
		before, after testMap
		want          []model.Change
	}{
		{"equal", base().set(t, "a", "b", tcp, "79=D,80=A,65535=D"), base().set(t, "a", "b", tcp, "79=D,80=A,65535=D"), nil},
		{"equal verdicts cut differently", base().set(t, "a", "b", tcp, "79=D,80=D,65535=D"), base(), nil},
		{"one port", base(), base().set(t, "a", "b", tcp, "79=D,80=A,65535=D"),
			[]model.Change{testEntry("a", "b", tcp, 80, 80, D, A)}},
		{"cut by before, joined", base().set(t, "a", "b", tcp, "79=D,90=D,65535=D"),
			base().set(t, "a", "b", tcp, "69=D,100=A,65535=D"),
			[]model.Change{testEntry("a", "b", tcp, 70, 100, D, A)}},
		{"cut by after, joined", base().set(t, "a", "b", tcp, "69=D,100=A,65535=D"),
			base().set(t, "a", "b", tcp, "79=D,90=D,65535=D"),
			[]model.Change{testEntry("a", "b", tcp, 70, 100, A, D)}},
		{"equal range between two differing ones", base(), base().set(t, "a", "b", tcp, "79=A,80=D,90=A,65535=D"),
			[]model.Change{testEntry("a", "b", tcp, 0, 79, D, A), testEntry("a", "b", tcp, 81, 90, D, A)}},
		{"touching, other before", base().set(t, "a", "b", tcp, "79=D,90=U,65535=D"),
			base().set(t, "a", "b", tcp, "90=A,65535=D"),
			[]model.Change{testEntry("a", "b", tcp, 0, 79, D, A), testEntry("a", "b", tcp, 80, 90, U, A)}},
		{"touching, other after", base(), base().set(t, "a", "b", tcp, "79=A,90=U,65535=D"),
			[]model.Change{testEntry("a", "b", tcp, 0, 79, D, A), testEntry("a", "b", tcp, 80, 90, D, U)}},
		{"tcp to 65535 and udp from 0", base(),
			base().set(t, "a", "b", tcp, "59999=D,65535=A").set(t, "a", "b", udp, "10=A,65535=D"),
			[]model.Change{testEntry("a", "b", tcp, 60000, 65535, D, A), testEntry("a", "b", udp, 0, 10, D, A)}},
		{"both protocols whole", base(), base().set(t, "a", "b", tcp, "65535=A").set(t, "a", "b", udp, "65535=A"),
			[]model.Change{testEntry("a", "b", tcp, 0, 65535, D, A), testEntry("a", "b", udp, 0, 65535, D, A)}},
		{"two destinations", base(), base().set(t, "a", "b", tcp, "65535=A").set(t, "a", "c", tcp, "65535=A"),
			[]model.Change{testEntry("a", "b", tcp, 0, 65535, D, A), testEntry("a", "c", tcp, 0, 65535, D, A)}},
		{"two sources", base(), base().set(t, "a", "c", tcp, "65535=A").set(t, "c", "a", tcp, "65535=A"),
			[]model.Change{testEntry("a", "c", tcp, 0, 65535, D, A), testEntry("c", "a", tcp, 0, 65535, D, A)}},
		{"ports 0 and 65535", base(), base().set(t, "b", "a", udp, "0=A,65534=D,65535=A"),
			[]model.Change{testEntry("b", "a", udp, 0, 0, D, A), testEntry("b", "a", udp, 65535, 65535, D, A)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The reference the random cases rest on agrees with the hand-written list.
			testWantChanges(t, wantDiff(tc.before, tc.after), tc.want)
			testWantChanges(t, testVerdictsOf(t, tc.before.analysis(t), tc.after.analysis(t)), tc.want)
		})
	}
}

// An added endpoint is in Added and no entry names it; a removed one has every
// old verdict listed with an empty After. Allow or Deny, wherever it stands.
func TestVerdictChangesEndpointAddedAndRemoved(t *testing.T) {
	for _, extra := range []model.EndpointKey{"a", "m", "z"} {
		for _, v := range []string{"A", "D"} {
			t.Run(string(extra)+" "+v, func(t *testing.T) {
				small := testNewMap("f", "s")
				large := testNewMap("f", "s", extra)
				for _, other := range []model.EndpointKey{"f", "s"} {
					for _, p := range testProtocols() {
						large.set(t, extra, other, p, "65535="+v)
						large.set(t, other, extra, p, "65535="+v)
					}
				}
				verdict := map[string]model.Verdict{"A": model.Allow, "D": model.Deny}[v]
				var removed []model.Change
				for _, pair := range testOrderedPairs("f", "s", extra) {
					if pair[0] != extra && pair[1] != extra {
						continue
					}
					for _, p := range testProtocols() {
						removed = append(removed, testEntry(pair[0], pair[1], p, 0, 65535, verdict, ""))
					}
				}
				testWantTransitionOf(t, small.analysis(t), large.analysis(t), []model.EndpointKey{extra}, nil)
				testWantTransitionOf(t, large.analysis(t), small.analysis(t), nil, removed)
			})
		}
	}
}

// testWantTransitionOf compares what VerdictChanges gives with a written list.
func testWantTransitionOf(t testing.TB, before, after model.Analysis, added []model.EndpointKey, want []model.Change) {
	t.Helper()
	got, err := core.VerdictChanges(context.Background(), before, after)
	if err != nil {
		t.Fatalf("VerdictChanges: %v", err)
	}
	if !reflect.DeepEqual(got.Added, added) {
		t.Errorf("Added = %#v, want %#v", got.Added, added)
	}
	if len(want) == 0 && !reflect.DeepEqual(got.Verdicts, model.PathSet{}) {
		t.Errorf("Verdicts is not the zero PathSet:%s", testChangeLines(testSetChanges(t, got.Verdicts)))
	}
	testWantChanges(t, testSetChanges(t, got.Verdicts), want)
}

// Added is read from the endpoint lists alone: it names an endpoint that is only
// a destination, or has no path at all.
func TestVerdictChangesAddedWithoutItsOwnPaths(t *testing.T) {
	for _, extra := range []model.EndpointKey{"a", "m", "z"} {
		for name, drop := range map[string]func(p model.Path) bool{
			"only a destination": func(p model.Path) bool { return p.Key.Source == extra },
			"no path":            func(p model.Path) bool { return p.Key.Source == extra || p.Key.Destination == extra },
		} {
			t.Run(string(extra)+" "+name, func(t *testing.T) {
				small := testNewMap("f", "s")
				large := testNewMap("f", "s", extra).set(t, "f", extra, model.ProtocolTCP, "65535=A")
				l := large.listed()
				l.Paths = slices.DeleteFunc(l.Paths, drop)
				testWantTransitionOf(t, small.analysis(t), l.ToModel(t), []model.EndpointKey{extra}, nil)
			})
		}
	}
}

// Both ends existed: a pair only one side has paths for is listed with the other
// verdict empty.
func TestVerdictChangesPairWithoutPaths(t *testing.T) {
	m := testNewMap("a", "b").set(t, "a", "b", model.ProtocolTCP, "80=A,65535=D")
	l := m.listed()
	l.Paths = slices.DeleteFunc(l.Paths, func(p model.Path) bool { return p.Key.Source == "a" })
	without := l.ToModel(t)
	appeared := []model.Change{
		testEntry("a", "b", model.ProtocolTCP, 0, 80, "", model.Allow),
		testEntry("a", "b", model.ProtocolTCP, 81, 65535, "", model.Deny),
		testEntry("a", "b", model.ProtocolUDP, 0, 65535, "", model.Deny),
	}
	testWantTransitionOf(t, without, m.analysis(t), nil, appeared)
	testWantTransitionOf(t, m.analysis(t), without, nil, testSwapped(appeared))
}

// testOrderedPairs are all pairs of two different keys, in key order.
func testOrderedPairs(keys ...model.EndpointKey) [][2]model.EndpointKey {
	slices.Sort(keys)
	var out [][2]model.EndpointKey
	for _, s := range keys {
		for _, d := range keys {
			if s != d {
				out = append(out, [2]model.EndpointKey{s, d})
			}
		}
	}
	return out
}

func testSwapped(changes []model.Change) []model.Change {
	var out []model.Change
	for _, c := range changes {
		c.Before, c.After = c.After, c.Before
		out = append(out, c)
	}
	return out
}

// A difference that comes only from a placement added or removed is listed.
func TestVerdictChangesPlacementAdded(t *testing.T) {
	// a gains a class that blocks, beside the one that passes.
	before := testNewMap("a", "b").set(t, "a", "b", model.ProtocolTCP, "65535=A")
	after := testNewMap("a", "b")
	before.classes = map[model.EndpointKey]int{"a": 1, "b": 1}
	after.classes = map[model.EndpointKey]int{"a": 2, "b": 1}
	after.rows[testRowKey{"a", "b", model.ProtocolTCP}] = []testSeg{{to: 65535, v: model.PlacementDependent, outcomes: "PB"}}
	want := []model.Change{testEntry("a", "b", model.ProtocolTCP, 0, 65535, model.Allow, model.PlacementDependent)}
	testWantChanges(t, testVerdictsOf(t, before.analysis(t), after.analysis(t)), want)
	testWantChanges(t, testVerdictsOf(t, after.analysis(t), before.analysis(t)), testSwapped(want))
}

// Equal verdicts are not listed, whatever their class pairs do.
func TestVerdictChangesSameVerdictOtherClassPairs(t *testing.T) {
	side := func(outcomes string) testMap {
		m := testNewMap("a", "b").set(t, "a", "b", model.ProtocolTCP, "65535=U")
		m.rows[testRowKey{"a", "b", model.ProtocolUDP}] = []testSeg{{to: 65535, v: model.PlacementDependent, outcomes: outcomes}}
		return m
	}
	testWantChanges(t, testVerdictsOf(t, side("PPBB").analysis(t), side("PBUB").analysis(t)), nil)
}

// The Analysis changes of either side play no part.
func TestVerdictChangesIgnoresAnalysisChanges(t *testing.T) {
	old := testNewMap("a", "b", "c").set(t, "a", "b", model.ProtocolTCP, "80=A,65535=D")
	now := testNewMap("a", "b")
	stray := func(source model.EndpointKey) model.Change {
		return model.Change{Key: testEntry(source, "b", model.ProtocolTCP, 0, 65535, "", "").Key,
			Before: model.Deny, After: model.Allow}
	}
	before, after := old.listed(), now.listed()
	before.Changes = []model.Change{stray("a"), stray("zz-changes-only")}
	after.Changes = []model.Change{stray("0-changes-only"), stray("b"), stray("c")}
	testWantChanges(t, testVerdictsOf(t, before.ToModel(t), after.ToModel(t)), wantDiff(old, now))
	testWantChanges(t, testVerdictsOf(t, now.listed().ToModel(t), after.ToModel(t)), nil)
}

func TestVerdictChangesEmptyMaps(t *testing.T) {
	empty, two := testNewMap(), testNewMap("a", "b")
	testWantTransitionOf(t, empty.analysis(t), empty.analysis(t), nil, nil)
	testWantTransitionOf(t, empty.analysis(t), two.analysis(t), []model.EndpointKey{"a", "b"}, nil)
	testWantTransitionOf(t, two.analysis(t), empty.analysis(t), nil, wantDiff(two, empty))
}

// testRandomMap draws a map over some of the endpoints, with few port
// boundaries, so that the two sides often share or almost share them.
func testRandomMap(r *rand.Rand) testMap {
	bounds := []uint16{0, 1, 21, 22, 23, 79, 80, 81, 443, 8080, 65533, 65534}
	m := testNewMap()
	for _, k := range []model.EndpointKey{"a", "b", "c", "d", "e"} {
		if r.IntN(5) != 0 {
			m.classes[k] = 2
		}
	}
	verdicts := []model.Verdict{model.Allow, model.Deny, model.Unknown, model.PlacementDependent}
	for _, pair := range testOrderedPairs(m.keys()...) {
		for _, p := range testProtocols() {
			if r.IntN(3) == 0 {
				continue
			}
			var segs []testSeg
			for _, to := range bounds {
				if r.IntN(5) == 0 {
					segs = append(segs, testSeg{to: to, v: verdicts[r.IntN(len(verdicts))]})
				}
			}
			segs = append(segs, testSeg{to: 65535, v: verdicts[r.IntN(len(verdicts))]})
			m.rows[testRowKey{pair[0], pair[1], p}] = segs
		}
	}
	return m
}

// testApply applies the Befores of changes to after's verdict at one port.
func testApply(changes []model.Change, after testMap, k testRowKey, port int) (model.Verdict, int) {
	v, covering := testVerdictAt(after.segs(k), port), 0
	for _, c := range changes {
		p := c.Key.Ports
		if c.Key.Source == k.source && c.Key.Destination == k.destination && p.Protocol == k.protocol &&
			int(p.From) <= port && port <= int(p.To) {
			v = c.Before
			covering++
		}
	}
	return v, covering
}

// testBoundaries are the first and last port of every range of either side.
func testBoundaries(k testRowKey, sides ...testMap) []int {
	ports := []int{0, 65535}
	for _, m := range sides {
		for _, s := range m.segs(k) {
			ports = append(ports, int(s.to), min(int(s.to)+1, 65535))
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

// testBothHave are the changes between endpoints that both maps have.
func testBothHave(changes []model.Change, a, b testMap) []model.Change {
	has := func(k model.EndpointKey) bool {
		_, inA := a.classes[k]
		_, inB := b.classes[k]
		return inA && inB
	}
	var out []model.Change
	for _, c := range changes {
		if has(c.Key.Source) && has(c.Key.Destination) {
			out = append(out, c)
		}
	}
	return out
}

// Applying Added, then the Befores, to after gives before, and every entry
// differs.
func TestVerdictChangesBeforesGiveBefore(t *testing.T) {
	const seeds = 500
	for seed := range uint64(seeds) {
		r := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // test data
		before, after := testRandomMap(r), testRandomMap(r)
		if seed%10 == 0 {
			after = before
		}
		changes := testVerdictsOf(t, before.analysis(t), after.analysis(t))
		for _, c := range changes {
			if c.Before == c.After {
				t.Errorf("seed %d: %s is %q on both sides", seed, c.Key, c.Before)
			}
		}
		for _, pair := range testOrderedPairs("a", "b", "c", "d", "e") {
			for _, p := range testProtocols() {
				k := testRowKey{pair[0], pair[1], p}
				for _, port := range testBoundaries(k, before, after) {
					got, covering := testApply(changes, after, k, port)
					// An added end means there was no path; testVerdictsOf
					// checks Added and that no entry names it.
					if before.added(after, k.source) || before.added(after, k.destination) {
						got = ""
					}
					if want := testVerdictAt(before.segs(k), port); got != want || covering > 1 {
						t.Errorf("seed %d: %v port %d: applied %q (%d entries), before has %q", seed, k, port, got, covering, want)
					}
				}
			}
		}
		testWantChanges(t, changes, wantDiff(before, after))
		reverse := testVerdictsOf(t, after.analysis(t), before.analysis(t))
		testWantChanges(t, testBothHave(reverse, before, after), testSwapped(testBothHave(changes, before, after)))
		testWantChanges(t, reverse, wantDiff(after, before))
		testWantChanges(t, testVerdictsOf(t, before.analysis(t), before.analysis(t)), nil)
		if t.Failed() {
			t.Fatalf("seed %d failed", seed)
		}
	}
}

func testVerdictSides(t testing.TB) (before, after model.Analysis) {
	t.Helper()
	old := testNewMap("a", "b", "c").set(t, "a", "b", model.ProtocolTCP, "80=A,65535=D")
	now := testNewMap("a", "b", "c").set(t, "b", "c", model.ProtocolTCP, "80=A,65535=D")
	return old.analysis(t), now.analysis(t)
}

// A before of another version of the analysis is compared, while Analyze still
// refuses it.
func TestVerdictChangesOtherVersions(t *testing.T) {
	before, after := testVerdictSides(t)
	want := testVerdictsOf(t, before, after)
	for name, change := range map[string]func(a *model.Analysis){
		"schema":    func(a *model.Analysis) { a.SchemaVersion += 3 },
		"algorithm": func(a *model.Analysis) { a.AlgorithmVersion += 3 },
		"older":     func(a *model.Analysis) { a.SchemaVersion, a.AlgorithmVersion = 0, 0 },
	} {
		t.Run(name, func(t *testing.T) {
			other := before
			change(&other)
			testWantChanges(t, testVerdictsOf(t, other, after), want)
		})
	}
	b := testLab(t)
	old := testBefore(t, b)
	old.AlgorithmVersion++
	with := testWithBefore(t, b, old)
	if _, err := try(context.Background(), t, newAnalyzerWith(t, adapters(), roomy()), with); err == nil {
		t.Error("Analyze took a Before of another AlgorithmVersion")
	}
	if _, err := core.VerdictChanges(context.Background(), *with.Before, analyze(t, b).ToModel(t)); err != nil {
		t.Errorf("VerdictChanges: %v", err)
	}
}

func testWantVerdictError(t testing.TB, ctx context.Context, before, after model.Analysis) error {
	t.Helper()
	got, err := core.VerdictChanges(ctx, before, after)
	if err == nil {
		t.Error("no error")
		return nil
	}
	if !strings.HasPrefix(err.Error(), "core: verdict changes:") {
		t.Errorf("error %q without the prefix", err)
	}
	if got != nil {
		t.Error("an error with a Transition")
	}
	return err
}

func testSpoils() map[string]func(a *model.Analysis) {
	return map[string]func(a *model.Analysis){
		"unread":             func(a *model.Analysis) { a.Paths = model.PathSet{} },
		"unknown format":     func(a *model.Analysis) { a.Paths.Format++ },
		"damaged dictionary": func(a *model.Analysis) { a.Paths.Dictionary = testFlipped(a.Paths.Dictionary) },
		"damaged packet": func(a *model.Analysis) {
			a.Paths.Packets = slices.Clone(a.Paths.Packets)
			last := &a.Paths.Packets[len(a.Paths.Packets)-1]
			last.Data = testFlipped(last.Data)
		},
		"missing first packet": func(a *model.Analysis) { a.Paths.Packets = a.Paths.Packets[1:] },
		"missing last packet":  func(a *model.Analysis) { a.Paths.Packets = a.Paths.Packets[:len(a.Paths.Packets)-1] },
	}
}

func TestVerdictChangesUnreadableSides(t *testing.T) {
	for name, spoil := range testSpoils() {
		t.Run("before "+name, func(t *testing.T) {
			before, after := testVerdictSides(t)
			spoil(&before)
			_ = testWantVerdictError(t, context.Background(), before, after)
		})
		t.Run("after "+name, func(t *testing.T) {
			before, after := testVerdictSides(t)
			spoil(&after)
			_ = testWantVerdictError(t, context.Background(), before, after)
		})
	}
}

func TestVerdictChangesBeforeNotPartitioning(t *testing.T) {
	for name, spoil := range map[string]func(l *testutil.Listed){
		"a path removed": func(l *testutil.Listed) { l.Paths = l.Paths[1:] },
		"a gap":          func(l *testutil.Listed) { l.Paths[0].Key.Ports.From = 1 },
		"ends early":     func(l *testutil.Listed) { l.Paths[len(l.Paths)-1].Key.Ports.To = 65534 },
		"overlap":        func(l *testutil.Listed) { l.Paths[1].Key.Ports.From = 80 },
	} {
		t.Run(name, func(t *testing.T) {
			m := testNewMap("a", "b").set(t, "a", "b", model.ProtocolTCP, "80=A,65535=D")
			l := m.listed()
			spoil(&l)
			_ = testWantVerdictError(t, context.Background(), l.ToModel(t), m.analysis(t))
		})
	}
}

func TestVerdictChangesDoneContext(t *testing.T) {
	before, after := testVerdictSides(t)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	for name, ctx := range map[string]context.Context{"canceled": canceled, "expired": expired} {
		t.Run(name, func(t *testing.T) {
			if err := testWantVerdictError(t, ctx, before, after); !errors.Is(err, ctx.Err()) {
				t.Errorf("error %v, want one wrapping %v", err, ctx.Err())
			}
		})
	}
}

func TestVerdictChangesLeavesArgumentsAlone(t *testing.T) {
	before, after := testVerdictSides(t)
	wantBefore, wantAfter := testVerdictSides(t)
	testVerdictsOf(t, before, after)
	if !reflect.DeepEqual(before, wantBefore) || !reflect.DeepEqual(after, wantAfter) {
		t.Error("an argument was modified")
	}
}

// testAnalyzeRaw is analyzeLimits with the analysis as core gives it.
func testAnalyzeRaw(t testing.TB, b model.Bundle, limits model.Limits) model.Analysis {
	t.Helper()
	a, err := try(context.Background(), t, newAnalyzerWith(t, adapters(), limits), b)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	return a
}

// testWantTransition checks what Analyze sets when it compared before.
func testWantTransition(t testing.TB, before, a model.Analysis) {
	t.Helper()
	if a.Sources != nil {
		t.Errorf("Analyze set Sources: %v", a.Sources)
	}
	tr := a.Transition
	if tr == nil {
		t.Error("no Transition although a Before was compared")
		return
	}
	if tr.From != before.ID || tr.From != a.Base || tr.Causes != nil || tr.Incomparable {
		t.Errorf("From %d (Before %d, Base %d), Causes %v, Incomparable %v", tr.From, before.ID, a.Base, tr.Causes, tr.Incomparable)
	}
	want, err := core.VerdictChanges(context.Background(), before, a)
	if err != nil {
		t.Errorf("VerdictChanges: %v", err)
		return
	}
	testWantAdded(t, tr, before, a)
	if !reflect.DeepEqual(tr.Added, want.Added) {
		t.Errorf("Transition.Added = %v, VerdictChanges gives %v", tr.Added, want.Added)
	}
	if !reflect.DeepEqual(tr.Verdicts, want.Verdicts) {
		t.Errorf("Transition.Verdicts differ from VerdictChanges:%s\nwant:%s",
			testChangeLines(testSetChanges(t, tr.Verdicts)), testChangeLines(testSetChanges(t, want.Verdicts)))
	}
}

func TestVerdictChangesOfPinnedScenarios(t *testing.T) {
	old, now := pinnedWorlds()
	oldBundle, nowBundle := pinnedBundle(t, old), pinnedBundle(t, now)
	previous := testAnalyzeRaw(t, oldBundle, roomy())
	previous.ID = 7
	cutPrevious := testAnalyzeRaw(t, oldBundle, pinnedCut())
	cutPrevious.ID = 8

	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))
	for _, s := range []struct {
		name   string
		limits model.Limits
		before *model.Analysis
	}{
		{"no previous result", roomy(), nil},
		{"compared", roomy(), &previous},
		{"compared and cut off by limits", pinnedCut(), &previous},
		{"compared with a cut off result", roomy(), &cutPrevious},
	} {
		t.Run(s.name, func(t *testing.T) {
			b := nowBundle
			b.Before = s.before
			for _, procs := range []int{1, 8} {
				runtime.GOMAXPROCS(procs)
				a := testAnalyzeRaw(t, b, s.limits)
				if s.before == nil {
					if a.Transition != nil {
						t.Errorf("GOMAXPROCS %d: a Transition with no Before", procs)
					}
					continue
				}
				testWantTransition(t, *s.before, a)
			}
		})
	}
}

// testRandomDocs draws a few workloads and policies.
func testRandomDocs(r *rand.Rand) []string {
	names := []string{"api", "db", "web", "zed"}
	docs := []string{deploy("default", "web", "", "")}
	for _, name := range names {
		if name != "web" && r.IntN(3) != 0 {
			docs = append(docs, deploy("default", name, "", ""))
		}
	}
	if r.IntN(4) == 0 {
		docs = append(docs, denyIngress("default"))
	}
	if r.IntN(4) == 0 {
		docs = append(docs, denyEgress("default"))
	}
	for i, name := range names {
		switch r.IntN(4) {
		case 0:
			ports := []string{"{port: 80}", "{port: 80, endPort: 90}", "{port: 85, endPort: 95}", "{port: 53, protocol: UDP}"}
			docs = append(docs, ingressPorts("default", "in-"+name, name, ports[r.IntN(len(ports))]))
		case 1:
			docs = append(docs, policy("default", "out-"+strconv.Itoa(i),
				"podSelector: {matchLabels: {app: "+name+"}}, policyTypes: [Egress]"))
		}
	}
	return docs
}

// testListedVerdict is the verdict of a path list at one port; empty when none.
func testListedVerdict(a testutil.Listed, k testRowKey, port int) model.Verdict {
	for _, p := range a.Paths {
		r := p.Key.Ports
		if p.Key.Source == k.source && p.Key.Destination == k.destination && r.Protocol == k.protocol &&
			int(r.From) <= port && port <= int(r.To) {
			return p.Verdict
		}
	}
	return ""
}

func TestVerdictChangesOfGeneratedBundles(t *testing.T) {
	for seed := range uint64(40) {
		r := rand.New(rand.NewPCG(seed, 2)) //nolint:gosec // test data
		old := testAnalyzeRaw(t, lab(t, testRandomDocs(r)...), roomy())
		old.ID = testBeforeID
		b := lab(t, testRandomDocs(r)...)
		b.Before = &old
		a := testAnalyzeRaw(t, b, roomy())
		testWantTransition(t, old, a)
		if a.Transition == nil {
			t.Fatalf("seed %d", seed)
		}

		// The entries against the two results' own paths.
		before, after := testutil.List(t, old), testutil.List(t, a)
		changes := testSetChanges(t, a.Transition.Verdicts)
		rows := map[testRowKey][]int{}
		for _, p := range slices.Concat(before.Paths, after.Paths) {
			k := testRowKey{p.Key.Source, p.Key.Destination, p.Key.Ports.Protocol}
			rows[k] = append(rows[k], int(p.Key.Ports.From), int(p.Key.Ports.To))
		}
		covered := 0
		added := testAddedKeys(old.Endpoints, a.Endpoints)
		for k, ports := range rows {
			newEnd := slices.Contains(added, k.source) || slices.Contains(added, k.destination)
			for _, c := range changes {
				if c.Key.Source == k.source && c.Key.Destination == k.destination && c.Key.Ports.Protocol == k.protocol {
					covered++
				}
			}
			for _, port := range ports {
				want := testListedVerdict(before, k, port)
				got := testListedVerdict(after, k, port)
				differs := want != got && !newEnd
				entries := 0
				for _, c := range changes {
					p := c.Key.Ports
					if c.Key.Source == k.source && c.Key.Destination == k.destination && p.Protocol == k.protocol &&
						int(p.From) <= port && port <= int(p.To) {
						entries++
						if c.Before != want || c.After != got {
							t.Errorf("seed %d: %s says %q > %q at %d, the paths say %q > %q", seed, c.Key, c.Before, c.After, port, want, got)
						}
					}
				}
				if (differs && entries != 1) || (!differs && entries != 0) {
					t.Errorf("seed %d: %v port %d: %q > %q, %d entries", seed, k, port, want, got, entries)
				}
			}
		}
		if covered != len(changes) {
			t.Errorf("seed %d: %d changes, %d of them of a pair either side has", seed, len(changes), covered)
		}
		if t.Failed() {
			t.Fatalf("seed %d failed", seed)
		}
	}
}

func TestVerdictChangesTransitionWithoutComparison(t *testing.T) {
	b := testLab(t, denyIngress("default"))
	if a := testAnalyzeRaw(t, b, roomy()); a.Transition != nil || a.Sources != nil {
		t.Errorf("with no Before: Transition %+v, Sources %v", a.Transition, a.Sources)
	}
	old := testBefore(t, testLab(t))
	marked := b
	marked.Problems = []model.Problem{testOutdated(old.ID)}
	if a := testAnalyzeRaw(t, testWithBefore(t, marked, old), roomy()); a.Transition != nil {
		t.Errorf("with an outdated Before: Transition %+v", a.Transition)
	}
}

func TestVerdictChangesSelfCompare(t *testing.T) {
	cut := roomy()
	cut.Evaluations = 1
	for name, limits := range map[string]model.Limits{"roomy": roomy(), "cut off": cut} {
		t.Run(name, func(t *testing.T) {
			b := testLab(t, ingressPorts("default", "in", "api", "{port: 80}"))
			old := testAnalyzeRaw(t, b, limits)
			old.ID = testBeforeID
			b.Before = &old
			a := testAnalyzeRaw(t, b, limits)
			testWantTransition(t, old, a)
			if a.Transition != nil && !reflect.DeepEqual(a.Transition.Verdicts, model.PathSet{}) {
				t.Error("verdicts differ from itself")
			}
			// Unknown on both sides stays in Analysis changes alone.
			if name == "cut off" && len(testutil.List(t, a).Changes) == 0 {
				t.Error("setup: no Analysis changes")
			}
		})
	}
}

// A removed source whose paths were all Deny has no packet in Paths and is in
// the verdict changes; Paths has a packet exactly for a path or a change.
func TestVerdictChangesRemovedDeniedSource(t *testing.T) {
	db := dep("default", "db")
	withDB := testLab(t, deploy("default", "db", "", ""),
		policy("default", "db-out", "podSelector: {matchLabels: {app: db}}, policyTypes: [Egress]"))
	old := testAnalyzeRaw(t, withDB, roomy())
	old.ID = testBeforeID
	for _, p := range testutil.List(t, old).Paths {
		if p.Key.Source == db && p.Verdict != model.Deny {
			t.Fatalf("setup: %s is %s", p.Key, p.Verdict)
		}
	}
	b := testLab(t)
	b.Before = &old
	a := testAnalyzeRaw(t, b, roomy())
	testWantTransition(t, old, a)

	listed := testutil.List(t, a)
	wantSources := map[model.EndpointKey]bool{}
	for _, p := range listed.Paths {
		wantSources[p.Key.Source] = true
	}
	for _, c := range listed.Changes {
		wantSources[c.Key.Source] = true
	}
	got := map[model.EndpointKey]bool{}
	for _, p := range a.Paths.Packets {
		got[p.Source] = true
	}
	if !reflect.DeepEqual(got, wantSources) || got[db] {
		t.Errorf("packets of %v, rows of %v", got, wantSources)
	}
	if a.Transition == nil {
		return
	}
	if slices.Contains(a.Transition.Added, db) {
		t.Errorf("the removed %s is in Added", db)
	}
	found := 0
	for _, c := range testSetChanges(t, a.Transition.Verdicts) {
		if c.Key.Source == db {
			found++
			if c.Before != model.Deny || c.After != "" {
				t.Errorf("%s: %q > %q", c.Key, c.Before, c.After)
			}
		}
	}
	if found == 0 {
		t.Error("the removed source is not in Transition.Verdicts")
	}
}

// An added source whose paths are all Deny is in Added and has its packet in
// Paths, but no entry.
func TestVerdictChangesAddedDeniedSource(t *testing.T) {
	db := dep("default", "db")
	old := testAnalyzeRaw(t, testLab(t), roomy())
	old.ID = testBeforeID
	b := testLab(t, deploy("default", "db", "", ""),
		policy("default", "db-out", "podSelector: {matchLabels: {app: db}}, policyTypes: [Egress]"))
	b.Before = &old
	a := testAnalyzeRaw(t, b, roomy())
	testWantTransition(t, old, a)
	if a.Transition == nil {
		return
	}
	if !slices.Contains(a.Transition.Added, db) {
		t.Errorf("Added = %v, without %s", a.Transition.Added, db)
	}
	if !slices.ContainsFunc(a.Paths.Packets, func(p model.PathPacket) bool { return p.Source == db }) {
		t.Errorf("Paths has no packet of %s", db)
	}
}
