package pathset_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
)

// testValidSources are the sources of testValidAnalysis, ascending.
var testValidSources = []model.EndpointKey{"a", "b", "c"}

// testValidRows gives each source two paths and one change: paths[2i] and
// paths[2i+1] and changes[i] are source i's.
func testValidRows() ([]model.Path, []model.Change) {
	var paths []model.Path
	var changes []model.Change
	for _, s := range testValidSources {
		first := true
		for _, d := range testValidSources {
			if d == s {
				continue
			}
			key := model.PathKey{Source: s, Destination: d, Ports: model.PortRange{Protocol: model.ProtocolTCP, To: 65535}}
			paths = append(paths, model.Path{Key: key, Verdict: model.Allow})
			if first {
				changes = append(changes, model.Change{Key: key, Before: model.Deny, After: model.Allow})
				first = false
			}
		}
	}
	return paths, changes
}

func testValidHeader() model.Analysis {
	a := model.Analysis{Kind: model.AnalysisBaseline, Status: model.AnalysisDone, Base: 1, Fingerprint: "f"}
	for _, k := range testValidSources {
		a.Endpoints = append(a.Endpoints, model.Endpoint{
			Key: k, Kind: model.EndpointKindWorkload, Name: string(k),
			Classes: []model.PlacementClass{{Name: model.ClassCluster}},
		})
	}
	return a
}

func testPacked(t *testing.T, header model.Analysis, paths []model.Path, changes []model.Change) model.PathSet {
	t.Helper()
	set, err := pathset.Pack(header, paths, changes)
	if err != nil {
		t.Fatalf("setup: pack: %v", err)
	}
	return set
}

func testValidAnalysis(t *testing.T) model.Analysis {
	t.Helper()
	a := testValidHeader()
	paths, changes := testValidRows()
	a.Paths = testPacked(t, a, paths, changes)
	return a
}

// testWritten packs the paths source by source in the order given, which the
// writer does not judge.
func testWritten(t *testing.T, header model.Analysis, order []model.EndpointKey, paths []model.Path) model.PathSet {
	t.Helper()
	w := pathset.NewWriter(header)
	for _, s := range order {
		var of []model.Path
		for _, p := range paths {
			if p.Key.Source == s {
				of = append(of, p)
			}
		}
		if err := w.Add(s, of, nil); err != nil {
			t.Fatalf("setup: add %q: %v", s, err)
		}
	}
	set, err := w.Finish()
	if err != nil {
		t.Fatalf("setup: finish: %v", err)
	}
	return set
}

func wantInvalid(t *testing.T, a model.Analysis, parts ...string) {
	t.Helper()
	err := pathset.Validate(a)
	if err == nil {
		t.Fatal("Validate = nil, want an error")
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("Validate = %q, want it to hold %q", err, part)
		}
	}
}

func TestValidateAcceptsValidSets(t *testing.T) {
	if err := pathset.Validate(testValidAnalysis(t)); err != nil {
		t.Errorf("rows: %v", err)
	}
	empty := testValidHeader()
	empty.Paths = testPacked(t, empty, nil, nil)
	if err := pathset.Validate(empty); err != nil {
		t.Errorf("no rows: %v", err)
	}
}

func TestValidateRefusesBrokenSets(t *testing.T) {
	flip := func(data []byte) []byte {
		data = slices.Clone(data)
		data[len(data)/2] ^= 0xff
		return data
	}
	tests := []struct {
		name  string
		spoil func(t *testing.T, a *model.Analysis)
		parts []string
	}{
		{"the zero set", func(_ *testing.T, a *model.Analysis) { a.Paths = model.PathSet{} }, nil},
		{"an unknown format", func(_ *testing.T, a *model.Analysis) { a.Paths.Format++ }, []string{"format"}},
		{"no dictionary", func(_ *testing.T, a *model.Analysis) { a.Paths.Dictionary = nil }, nil},
		{"a damaged dictionary", func(_ *testing.T, a *model.Analysis) { a.Paths.Dictionary = flip(a.Paths.Dictionary) }, nil},
		{"the first packet missing", func(_ *testing.T, a *model.Analysis) { a.Paths.Packets = a.Paths.Packets[1:] }, nil},
		{"the last packet missing", func(_ *testing.T, a *model.Analysis) { a.Paths.Packets = a.Paths.Packets[:2] }, nil},
		{"every packet missing", func(_ *testing.T, a *model.Analysis) { a.Paths.Packets = nil }, nil},
		{"a damaged packet", func(_ *testing.T, a *model.Analysis) {
			a.Paths.Packets[2].Data = flip(a.Paths.Packets[2].Data)
		}, []string{`"c"`}},
		{"a packet twice", func(_ *testing.T, a *model.Analysis) {
			a.Paths.Packets = append(a.Paths.Packets, a.Paths.Packets[2])
		}, nil},
		{"a packet in another's place", func(_ *testing.T, a *model.Analysis) { a.Paths.Packets[1] = a.Paths.Packets[0] }, nil},
		{"a packet of another analysis", func(t *testing.T, a *model.Analysis) {
			other := testValidHeader()
			other.Fingerprint = "g"
			paths, changes := testValidRows()
			a.Paths.Packets[1] = testPacked(t, other, paths, changes).Packets[1]
		}, []string{`"b"`}},
		{"packets out of order", func(_ *testing.T, a *model.Analysis) {
			p := a.Paths.Packets
			p[0], p[1] = p[1], p[0]
		}, []string{"order"}},
		{"sources written out of order", func(t *testing.T, a *model.Analysis) {
			paths, _ := testValidRows()
			a.Paths = testWritten(t, *a, []model.EndpointKey{"b", "a", "c"}, paths)
		}, []string{"order", `"a"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := testValidAnalysis(t)
			if err := pathset.Validate(a); err != nil {
				t.Fatalf("setup: %v", err)
			}
			tt.spoil(t, &a)
			wantInvalid(t, a, tt.parts...)
		})
	}
}

// Rows that break an invariant are packed all the same, so only Validate can
// refuse them. Its error names the source and the row's index within it.
func TestValidateChecksEveryPacketsRows(t *testing.T) {
	tests := []struct {
		name  string
		spoil func(paths []model.Path, changes []model.Change)
		parts []string
	}{
		{"a bad verdict in the first source", func(p []model.Path, _ []model.Change) { p[1].Verdict = model.PlacementDependent },
			[]string{`"a"`, "paths[1]", "verdict"}},
		{"a bad verdict in the last source", func(p []model.Path, _ []model.Change) { p[5].Verdict = model.PlacementDependent },
			[]string{`"c"`, "paths[1]", "verdict"}},
		{"an end that is no endpoint", func(p []model.Path, _ []model.Change) { p[3].Key.Destination = "z" },
			[]string{`"b"`, "paths[1]", "not among the endpoints"}},
		{"a bad change", func(_ []model.Path, c []model.Change) { c[1].Opened = []model.ClassPair{{SameNode: true}, {}} },
			[]string{`"b"`, "changes[0]", "opened"}},
		{"two bad sources, the lower one reported", func(p []model.Path, _ []model.Change) {
			p[2].Verdict, p[4].Verdict = model.PlacementDependent, model.PlacementDependent
		}, []string{`"b"`, "paths[0]"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := testValidHeader()
			paths, changes := testValidRows()
			tt.spoil(paths, changes)
			a.Paths = testPacked(t, a, paths, changes)
			wantInvalid(t, a, tt.parts...)
		})
	}
}

// The header is judged first, then the sources.
func TestValidateReportsTheHeaderFirst(t *testing.T) {
	a := testValidHeader()
	paths, changes := testValidRows()
	paths[0].Verdict = model.PlacementDependent
	a.Paths = testPacked(t, a, paths, changes)
	wantInvalid(t, a, `"a"`, "paths[0]")

	a.Endpoints[1], a.Endpoints[2] = a.Endpoints[2], a.Endpoints[1]
	wantInvalid(t, a, "endpoints")
	if err := pathset.Validate(a); err != nil && strings.Contains(err.Error(), "paths[0]") {
		t.Errorf("Validate = %q, want the header's error", err)
	}
}
