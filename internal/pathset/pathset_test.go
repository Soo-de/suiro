package pathset

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
)

func pack(t testing.TB, sources []Source) Set {
	t.Helper()
	w := NewWriter(model.Analysis{})
	for _, s := range sources {
		if err := w.Add(s.Key, s.Paths, s.Changes); err != nil {
			t.Fatal(err)
		}
	}
	set, err := w.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func open(t testing.TB, set Set) *Dictionary {
	t.Helper()
	d, err := Open(set.Format, set.Dictionary)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// asJSON is the form a round trip is judged in. An empty top-level list reads
// back as nil.
func asJSON(t testing.TB, paths []model.Path, changes []model.Change) string {
	t.Helper()
	b, err := json.Marshal([]any{nilIfEmpty(paths), nilIfEmpty(changes)})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// checkRoundTrip reads sources back both ways and compares.
func checkRoundTrip(t *testing.T, sources []Source) {
	t.Helper()
	set := pack(t, sources)
	d := open(t, set)

	want := Totals{Packets: len(sources)}
	for i, s := range sources {
		want.Paths += len(s.Paths)
		want.Changes += len(s.Changes)
		paths, changes, err := d.Read(set.Packets[i])
		if err != nil {
			t.Fatal(err)
		}
		if got, in := asJSON(t, paths, changes), asJSON(t, s.Paths, s.Changes); got != in {
			t.Fatalf("Read(%q)\n got %.2000s\nwant %.2000s", s.Key, got, in)
		}
	}
	if set.Totals != want || d.Totals() != want {
		t.Fatalf("totals: set %+v, dictionary %+v, want %+v", set.Totals, d.Totals(), want)
	}

	reversed := slices.Clone(set.Packets)
	slices.Reverse(reversed)
	i := 0
	err := d.Walk(reversed, func(k model.EndpointKey, paths []model.Path, changes []model.Change) error {
		s := sources[i]
		i++
		if k != s.Key {
			return fmt.Errorf("source %q, want %q", k, s.Key)
		}
		if asJSON(t, paths, changes) != asJSON(t, s.Paths, s.Changes) {
			return fmt.Errorf("source %q differs", k)
		}
		return nil
	})
	if err != nil || i != len(sources) {
		t.Fatalf("Walk: %d sources, %v", i, err)
	}
}

// edgeSources holds the values an encoding tends to lose.
func edgeSources() []Source {
	port := func(p model.Protocol, from, to uint16) model.PortRange {
		return model.PortRange{Protocol: p, From: from, To: to}
	}
	key := func(dst model.EndpointKey, r model.PortRange) model.PathKey {
		return model.PathKey{Source: "a", Destination: dst, Ports: r}
	}
	null := model.PlacementClass{Name: "null"}
	empty := model.PlacementClass{Name: "empty", Addresses: []netip.Prefix{}, SecurityGroups: []string{}}
	odd := model.PlacementClass{Name: "ağ → \x00", Addresses: []netip.Prefix{
		{}, netip.MustParsePrefix("fd00::/8"), netip.MustParsePrefix("::ffff:10.0.0.1/128"), netip.MustParsePrefix("10.1.2.3/8"),
	}}
	return []Source{
		{Key: "a", Paths: []model.Path{
			{Key: key("c", port(model.ProtocolTCP, 0, 65535)), Verdict: model.Allow},
			{Key: key("c", port(model.ProtocolUDP, 0, 65535)), Verdict: model.Deny, Reasons: []model.ReasonCode{}},
			{Key: key("d", port(model.ProtocolAll, 7, 3)), Verdict: "", SameNode: true},
			{Key: key("d", port("sctp", 1, 1)), Verdict: "other", Outcomes: "PB"},
		}, Changes: []model.Change{
			{Key: key("b", port(model.ProtocolTCP, 1, 2)), Opened: []model.ClassPair{{Source: null, Destination: empty}}},
			{Key: key("c", port(model.ProtocolTCP, 1, 2)), Closed: []model.ClassPair{}, Undetermined: []model.ClassPair{{Source: odd, Destination: null, SameNode: true}}},
		}},
		{Key: "", Paths: []model.Path{}, Changes: []model.Change{}},
		{Key: "only-changes", Changes: []model.Change{
			{Key: model.PathKey{Source: "only-changes", Destination: "nowhere else", Ports: allTCP()}, Before: model.Allow},
		}},
	}
}

func TestRoundTrip(t *testing.T) {
	tests := []struct {
		name  string
		shape Shape
		seeds uint64
	}{
		{"nothing", Shape{}, 1},
		{"kubernetes", Shape{Endpoints: 30}, 5},
		{"kubernetes with changes", Shape{Endpoints: 30, Changes: true}, 5},
		{"aws", Shape{Endpoints: 25, AWS: true, Patterns: 200}, 5},
		{"aws with changes", Shape{Endpoints: 25, AWS: true, Patterns: 200, Changes: true}, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for seed := range tt.seeds {
				checkRoundTrip(t, Generate(tt.shape, seed))
			}
		})
	}
	t.Run("edge values", func(t *testing.T) { checkRoundTrip(t, edgeSources()) })
}

func TestSameInputSameBytes(t *testing.T) {
	shape := Shape{Endpoints: 20, AWS: true, Patterns: 50, Changes: true}
	a, b := pack(t, Generate(shape, 3)), pack(t, Generate(shape, 3))
	if !bytes.Equal(a.Dictionary, b.Dictionary) {
		t.Error("dictionaries differ")
	}
	for i := range a.Packets {
		if !bytes.Equal(a.Packets[i].Data, b.Packets[i].Data) {
			t.Errorf("packet %d differs", i)
		}
	}
}

func TestWriterRefuses(t *testing.T) {
	path := func(src, dst model.EndpointKey, from uint16) model.Path {
		return model.Path{Key: model.PathKey{Source: src, Destination: dst, Ports: model.PortRange{Protocol: model.ProtocolTCP, From: from, To: from}}, Verdict: model.Allow}
	}
	change := func(src, dst model.EndpointKey) model.Change {
		return model.Change{Key: model.PathKey{Source: src, Destination: dst, Ports: allTCP()}}
	}
	badPrefix := change("s", "d")
	badPrefix.Closed = []model.ClassPair{{Source: model.PlacementClass{
		Addresses: []netip.Prefix{netip.PrefixFrom(netip.MustParseAddr("10.0.0.1"), 99)},
	}}}
	tests := []struct {
		name    string
		source  model.EndpointKey
		paths   []model.Path
		changes []model.Change
	}{
		{"source twice", "first", nil, nil},
		{"path of another source", "s", []model.Path{path("t", "d", 1)}, nil},
		{"destinations out of order", "s", []model.Path{path("s", "e", 1), path("s", "d", 1)}, nil},
		{"ports out of order", "s", []model.Path{path("s", "d", 2), path("s", "d", 1)}, nil},
		{"same key twice", "s", []model.Path{path("s", "d", 1), path("s", "d", 1)}, nil},
		{"change of another source", "s", nil, []model.Change{change("t", "d")}},
		{"changes out of order", "s", nil, []model.Change{change("s", "e"), change("s", "d")}},
		{"invalid prefix", "s", []model.Path{path("s", "d", 1)}, []model.Change{badPrefix}},
	}
	first := Source{Key: "first", Paths: []model.Path{path("first", "d", 1)}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := NewWriter(model.Analysis{})
			if err := w.Add(first.Key, first.Paths, nil); err != nil {
				t.Fatal(err)
			}
			if err := w.Add(tt.source, tt.paths, tt.changes); err == nil {
				t.Fatal("no error")
			}
			got, err := w.Finish()
			if err != nil {
				t.Fatal(err)
			}
			// A refused source leaves nothing behind.
			want := pack(t, []Source{first})
			if !bytes.Equal(got.Dictionary, want.Dictionary) || got.Totals != want.Totals {
				t.Error("the refusal changed the writer")
			}
		})
	}
	t.Run("after Finish", func(t *testing.T) {
		w := NewWriter(model.Analysis{})
		if _, err := w.Finish(); err != nil {
			t.Fatal(err)
		}
		if err := w.Add("s", nil, nil); err == nil {
			t.Error("Add: no error")
		}
		if _, err := w.Finish(); err == nil {
			t.Error("Finish: no error")
		}
	})
}

func TestUnknownFormat(t *testing.T) {
	set := pack(t, edgeSources())
	for _, format := range []int{0, Format + 1} {
		if _, err := Open(format, set.Dictionary); !errors.Is(err, ErrUnknownFormat) {
			t.Errorf("Open(%d): %v", format, err)
		}
	}
}

func TestSharedEffectIsExpandedOnce(t *testing.T) {
	pair := []model.ClassPair{{Source: model.PlacementClass{Name: "a"}, Destination: model.PlacementClass{Name: "b"}}}
	var changes []model.Change
	for _, dst := range []model.EndpointKey{"d", "e"} {
		changes = append(changes, model.Change{Key: model.PathKey{Source: "s", Destination: dst, Ports: allTCP()}, Closed: pair})
	}
	set := pack(t, []Source{{Key: "s", Changes: changes}})
	_, got, err := open(t, set).Read(set.Packets[0])
	if err != nil {
		t.Fatal(err)
	}
	if &got[0].Closed[0] != &got[1].Closed[0] {
		t.Error("equal effects do not share their pairs")
	}
}

// Walk reuses one buffer for the class pairs of all packets. Here the second
// packet first builds an effect the first did not have, over the place where the
// first one's was, and then needs that one again.
func TestWalkRebuildsPairsForEveryPacket(t *testing.T) {
	change := func(src, dst model.EndpointKey, class string) model.Change {
		return model.Change{
			Key: model.PathKey{Source: src, Destination: dst, Ports: allTCP()},
			Closed: []model.ClassPair{{
				Source: model.PlacementClass{Name: class}, Destination: model.PlacementClass{Name: class},
			}},
		}
	}
	checkRoundTrip(t, []Source{
		{Key: "a", Changes: []model.Change{change("a", "x", "first")}},
		{Key: "b", Changes: []model.Change{change("b", "x", "second"), change("b", "y", "first")}},
	})
}

func TestConcurrentRead(t *testing.T) {
	sources := Generate(Shape{Endpoints: 15, AWS: true, Patterns: 20, Changes: true}, 1)
	set := pack(t, sources)
	d := open(t, set)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for i, p := range set.Packets {
				paths, changes, err := d.Read(p)
				if err != nil || asJSON(t, paths, changes) != asJSON(t, sources[i].Paths, sources[i].Changes) {
					t.Errorf("Read(%q): %v", p.Source, err)
					return
				}
			}
			err := d.Walk(set.Packets, func(model.EndpointKey, []model.Path, []model.Change) error {
				_ = d.Sources()
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestWalkStopsOnCallerError(t *testing.T) {
	set := pack(t, edgeSources())
	stop, calls := errors.New("stop"), 0
	err := open(t, set).Walk(set.Packets, func(model.EndpointKey, []model.Path, []model.Change) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Errorf("Walk: %v after %d calls", err, calls)
	}
}

// A field added to what a packet holds would be dropped silently until the
// layout, Format and edgeSources take it in.
func TestModelFieldsAreAllPacked(t *testing.T) {
	for v, want := range map[reflect.Type]int{
		reflect.TypeFor[model.Path](): 5, reflect.TypeFor[model.Change](): 8,
		reflect.TypeFor[model.PathKey](): 3, reflect.TypeFor[model.PortRange](): 3,
		reflect.TypeFor[model.ClassPair](): 3, reflect.TypeFor[model.PlacementClass](): 6,
	} {
		if got := v.NumField(); got != want {
			t.Errorf("%s has %d fields, the layout packs %d", v, got, want)
		}
	}
}
