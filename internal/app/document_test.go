package app

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testDocumentDiff reports how document differs from analysis with its packed
// Paths written as the two lists, in names, types, tags and order.
func testDocumentDiff(document, analysis reflect.Type) error {
	type field struct {
		name string
		typ  reflect.Type
		tag  string
	}
	var want, got []field
	for i := range analysis.NumField() {
		f := analysis.Field(i)
		if f.Name == "Transition" {
			continue // No part of the JSON.
		}
		if f.Name != "Paths" {
			want = append(want, field{f.Name, f.Type, string(f.Tag)})
			continue
		}
		want = append(want,
			field{"Paths", reflect.TypeFor[[]model.Path](), `json:"paths"`},
			field{"Changes", reflect.TypeFor[[]model.Change](), `json:"changes,omitempty"`})
	}
	for i := range document.NumField() {
		f := document.Field(i)
		got = append(got, field{f.Name, f.Type, string(f.Tag)})
	}
	for i := range max(len(want), len(got)) {
		if i >= len(want) || i >= len(got) || want[i] != got[i] {
			return fmt.Errorf("field %d differs:\ngot  %v\nwant %v", i, got[min(i, len(got)):], want[min(i, len(want)):])
		}
	}
	return nil
}

func TestDocumentHasEveryFieldOfTheAnalysis(t *testing.T) {
	analysis := reflect.TypeFor[model.Analysis]()
	if err := testDocumentDiff(reflect.TypeFor[analysisDocument](), analysis); err != nil {
		t.Error(err)
	}
	// A field added to model.Analysis alone must show.
	var fields []reflect.StructField
	for i := range analysis.NumField() {
		fields = append(fields, analysis.Field(i))
	}
	fields = append(fields, reflect.StructField{Name: "Added", Type: reflect.TypeFor[string](), Tag: `json:"added"`})
	if err := testDocumentDiff(reflect.TypeFor[analysisDocument](), reflect.StructOf(fields)); err == nil {
		t.Error("the comparison passes an analysis with one more field")
	}
}

// testFullAnalysis has every field set, so that one left out of the document
// shows in its JSON.
func testFullAnalysis(t *testing.T) testutil.Listed {
	t.Helper()
	key := model.PathKey{Source: "a", Destination: "b", Ports: model.PortRange{Protocol: model.ProtocolTCP, To: 65535}}
	workload := func(k model.EndpointKey) model.Endpoint {
		return model.Endpoint{
			Key: k, Kind: model.EndpointKindWorkload, Name: string(k),
			Classes: []model.PlacementClass{{Name: model.ClassCluster}},
		}
	}
	l := testutil.Listed{Analysis: model.Analysis{
		ID: 9, Base: 8, Kind: model.AnalysisPullRequest, Environment: "lab", PullRequest: &model.PullRequest{Number: 3},
		Status: model.AnalysisDone, Fingerprint: "f", ToolVersion: "v", SchemaVersion: 2, AlgorithmVersion: 1,
		RuleSetVersion: 4, CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC),
		Inputs:         []model.SnapshotRef{{Key: model.ReadKey{Source: "s"}, Digest: "d"}},
		Sources:        []model.AnalyzedSource{{ID: "s", Definition: "d", KeptTagKeys: []string{"team"}}},
		UsedNamespaces: map[model.SourceID][]string{"s": {"shop"}},
		Profile:        model.ClusterProfile{CNI: "calico"},
		Endpoints:      []model.Endpoint{workload("a"), workload("b")},
		Findings:       []model.Finding{{Rule: "r", Subject: "s"}},
		Problems:       []model.Problem{{Reason: model.ReasonSourceStale, Subject: "s"}},
		Unexamined:     []model.Unexamined{model.UnexaminedIPv6},
		Limits:         model.Limits{Endpoints: 5},
	},
		Paths:   []model.Path{{Key: key, Verdict: model.Allow}},
		Changes: []model.Change{{Key: key, Before: model.Deny, After: model.Allow}},
	}
	header := reflect.ValueOf(l.Analysis)
	for i := range header.NumField() {
		if name := header.Type().Field(i).Name; name != "Paths" && name != "Transition" && header.Field(i).IsZero() {
			t.Fatalf("setup: %s is not set", name)
		}
	}
	return l
}

func testDocumentJSON(t *testing.T, a model.Analysis) string {
	t.Helper()
	document, err := newAnalysisDocument(a)
	if err != nil {
		t.Fatalf("newAnalysisDocument: %v", err)
	}
	data, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The JSON is that of the analysis with its lists: every field, in its order.
func TestDocumentJSON(t *testing.T) {
	full := testFullAnalysis(t)
	without := func(spoil func(l *testutil.Listed)) testutil.Listed {
		l := testFullAnalysis(t)
		spoil(&l)
		return l
	}
	for name, l := range map[string]testutil.Listed{
		"everything": full,
		"no changes": without(func(l *testutil.Listed) { l.Changes = nil }),
		"no paths":   without(func(l *testutil.Listed) { l.Paths = []model.Path{} }),
		"no rows":    without(func(l *testutil.Listed) { l.Paths, l.Changes = []model.Path{}, nil }),
	} {
		t.Run(name, func(t *testing.T) {
			got := testDocumentJSON(t, l.ToModel(t))
			want, err := json.Marshal(l)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("got  %s\nwant %s", got, want)
			}
			if len(l.Paths) == 0 && !strings.Contains(got, `"paths":[]`) {
				t.Errorf(`no "paths":[] in %s`, got)
			}
			if len(l.Changes) == 0 && strings.Contains(got, `"changes"`) {
				t.Errorf("a changes key without changes: %s", got)
			}
		})
	}
}

func TestDocumentRefusesUnreadableRows(t *testing.T) {
	for name, spoil := range map[string]func(s *model.PathSet){
		"rows not read":  func(s *model.PathSet) { *s = model.PathSet{} },
		"missing packet": func(s *model.PathSet) { s.Packets = nil },
		"damaged packet": func(s *model.PathSet) { d := s.Packets[0].Data; d[len(d)/2] ^= 0xff },
		"unknown format": func(s *model.PathSet) { s.Format++ },
	} {
		t.Run(name, func(t *testing.T) {
			a := testFullAnalysis(t).ToModel(t)
			testDocumentJSON(t, a)
			spoil(&a.Paths)
			if document, err := newAnalysisDocument(a); err == nil {
				t.Errorf("no error, %d paths", len(document.Paths))
			}
		})
	}
}

// The before side of a bundle file is read as strictly as the rest, although
// local mode then ignores it.
func TestBundleBeforeIsReadStrictly(t *testing.T) {
	first := func(v any) map[string]any { return v.([]any)[0].(map[string]any) }
	for field, in := range map[string]func(before map[string]any) map[string]any{
		"beforeExtra": func(b map[string]any) map[string]any { return b },
		"pathExtra":   func(b map[string]any) map[string]any { return first(b["paths"]) },
		"changeExtra": func(b map[string]any) map[string]any { return first(b["changes"]) },
	} {
		t.Run(field, func(t *testing.T) {
			b := testValidBundle(t)
			before := testFullAnalysis(t).ToModel(t)
			b.Before = &before
			var root map[string]any
			if err := json.Unmarshal(testutil.BundleJSON(t, b), &root); err != nil {
				t.Fatal(err)
			}
			in(root["before"].(map[string]any))[field] = "x"
			wantRejected(t, testMarshal(t, root), []string{field}, nil)
		})
	}
}

// The transition is for the store alone: no JSON of an analysis shows it.
func TestTransitionIsNoPartOfTheDocument(t *testing.T) {
	a := testFullAnalysis(t).ToModel(t)
	plain := testDocumentJSON(t, a)
	plainModel := string(testMarshal(t, a))
	a.Transition = &model.Transition{
		From:         7,
		Causes:       []model.Cause{{Kind: model.CauseCommit, Subject: "transition-marker"}},
		Incomparable: true,
	}
	if got := testDocumentJSON(t, a); got != plain {
		t.Errorf("the transition changed the document:\n%s", got)
	}
	if got := string(testMarshal(t, a)); got != plainModel {
		t.Errorf("the transition changed the analysis JSON:\n%s", got)
	}
}

// Sources stands between inputs and usedNamespaces, and is left out when nil.
func TestDocumentSources(t *testing.T) {
	a := testFullAnalysis(t).ToModel(t)
	got := testDocumentJSON(t, a)
	inputs := strings.Index(got, `"inputs":`)
	sources := strings.Index(got, `"sources":[{`)
	used := strings.Index(got, `"usedNamespaces":`)
	if inputs < 0 || sources < inputs || used < sources {
		t.Errorf("inputs at %d, sources at %d, usedNamespaces at %d in %s", inputs, sources, used, got)
	}
	a.Sources = nil
	if got := testDocumentJSON(t, a); strings.Contains(got, `"sources":`) {
		t.Errorf("a sources key without sources: %s", got)
	}
}

// Causes are stored as JSON; empty descriptions are left out.
func TestCausesJSON(t *testing.T) {
	for _, tc := range []struct {
		cause model.Cause
		want  string
	}{
		{model.Cause{Kind: model.CauseUnknown}, `{"kind":"unknown"}`},
		{model.Cause{Kind: model.CauseSettings, Subject: "limits"}, `{"kind":"settings","subject":"limits"}`},
		{
			model.Cause{Kind: model.CauseCommit, Subject: "s", Before: "a", After: "b"},
			`{"kind":"commit","subject":"s","before":"a","after":"b"}`,
		},
	} {
		if got := string(testMarshal(t, tc.cause)); got != tc.want {
			t.Errorf("got %s, want %s", got, tc.want)
		}
	}
}

// The list of analyses does not show sources.
func TestAnalysisSummaryHasNoSources(t *testing.T) {
	if _, ok := reflect.TypeFor[api.AnalysisSummary]().FieldByName("Sources"); ok {
		t.Error("api.AnalysisSummary has Sources")
	}
}
