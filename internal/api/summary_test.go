package api_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

func summaryNS(name string) api.EdgeGroup { return api.EdgeGroup{Namespace: name} }

func summaryEP(key model.EndpointKey) api.EdgeGroup { return api.EdgeGroup{Endpoint: key} }

func summaryEdge(src, dst api.EdgeGroup, allow, deny, placement, unknown int) api.Edge {
	return api.Edge{
		Source: src, Destination: dst,
		Verdicts: api.VerdictCounts{Allow: allow, Deny: deny, Placement: placement, Unknown: unknown},
	}
}

func summaryPath(src, dst model.EndpointKey, port uint16, v model.Verdict) model.Path {
	return model.Path{
		Key: model.PathKey{
			Source: src, Destination: dst,
			Ports: model.PortRange{Protocol: model.ProtocolTCP, From: port, To: port},
		},
		Verdict: v,
	}
}

// summarizeWhole is the summary of a with all its paths counted at once.
func summarizeWhole(a testutil.Listed) api.AnalysisSummary {
	c := api.NewEdgeCounter(a.Endpoints)
	c.Add(a.Paths)
	return api.Summarize(a.Analysis, c.Edges())
}

func TestSummarizeLab(t *testing.T) {
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	a := storetest.Lab()
	a.ID = 7
	a.CreatedAt = at
	got := summarizeWhole(a)

	if got.ID != 7 || !got.CreatedAt.Equal(at) {
		t.Errorf("id, createdAt = %v, %v; want 7, %v", got.ID, got.CreatedAt, at)
	}
	shared := []struct {
		name      string
		got, want any
	}{
		{"Kind", got.Kind, a.Kind},
		{"Environment", got.Environment, a.Environment},
		{"Status", got.Status, a.Status},
		{"Fingerprint", got.Fingerprint, a.Fingerprint},
		{"ToolVersion", got.ToolVersion, a.ToolVersion},
		{"SchemaVersion", got.SchemaVersion, a.SchemaVersion},
		{"AlgorithmVersion", got.AlgorithmVersion, a.AlgorithmVersion},
		{"RuleSetVersion", got.RuleSetVersion, a.RuleSetVersion},
		{"Inputs", got.Inputs, a.Inputs},
		{"Profile", got.Profile, a.Profile},
		{"Limits", got.Limits, a.Limits},
		{"Unexamined", got.Unexamined, a.Unexamined},
		{"Endpoints", got.Endpoints, a.Endpoints},
	}
	for _, s := range shared {
		if !reflect.DeepEqual(s.got, s.want) {
			t.Errorf("%s = %+v, want %+v", s.name, s.got, s.want)
		}
	}

	const internet = model.EndpointInternet
	want := []api.Edge{
		summaryEdge(summaryNS("data"), summaryNS("shop"), 0, 1, 0, 0),
		summaryEdge(summaryNS("shop"), summaryNS("data"), 1, 0, 1, 1),
		summaryEdge(summaryNS("shop"), summaryNS("shop"), 1, 0, 1, 0),
		summaryEdge(summaryNS("shop"), summaryEP(internet), 1, 0, 0, 0),
		summaryEdge(summaryEP(internet), summaryNS("data"), 0, 1, 0, 0),
		summaryEdge(summaryEP(internet), summaryNS("shop"), 1, 0, 0, 0),
	}
	if !reflect.DeepEqual(got.Edges, want) {
		t.Errorf("edges = %+v\nwant   %+v", got.Edges, want)
	}
}

func TestSummarizeEdgeCountsSumToPaths(t *testing.T) {
	a := storetest.Lab()
	got := summarizeWhole(a)
	total := 0
	for _, e := range got.Edges {
		v := e.Verdicts
		total += v.Allow + v.Deny + v.Placement + v.Unknown
	}
	if total != len(a.Paths) {
		t.Errorf("edge counts sum to %d, want %d paths", total, len(a.Paths))
	}
}

func TestSummarizeSortsEndpointGroupsByName(t *testing.T) {
	a := storetest.Lab()
	a.Endpoints = append(a.Endpoints, model.Endpoint{
		Key: model.EndpointExternalPrivate, Kind: model.EndpointKindExternalPrivate, Name: "external-private",
	})
	a.Paths = append(a.Paths, summaryPath(model.EndpointExternalPrivate, storetest.LabDB, 5432, model.Deny))
	got := summarizeWhole(a)

	const internet = model.EndpointInternet
	want := []api.Edge{
		summaryEdge(summaryNS("data"), summaryNS("shop"), 0, 1, 0, 0),
		summaryEdge(summaryNS("shop"), summaryNS("data"), 1, 0, 1, 1),
		summaryEdge(summaryNS("shop"), summaryNS("shop"), 1, 0, 1, 0),
		summaryEdge(summaryNS("shop"), summaryEP(internet), 1, 0, 0, 0),
		summaryEdge(summaryEP(model.EndpointExternalPrivate), summaryNS("data"), 0, 1, 0, 0),
		summaryEdge(summaryEP(internet), summaryNS("data"), 0, 1, 0, 0),
		summaryEdge(summaryEP(internet), summaryNS("shop"), 1, 0, 0, 0),
	}
	if !reflect.DeepEqual(got.Edges, want) {
		t.Errorf("edges = %+v\nwant   %+v", got.Edges, want)
	}
}

func TestSummarizeWorkloadWithoutNamespaceIsItsOwnGroup(t *testing.T) {
	const bare model.EndpointKey = "k8s:apps/Deployment//bare"
	a := storetest.Lab()
	a.Endpoints = append(a.Endpoints, model.Endpoint{Key: bare, Kind: model.EndpointKindWorkload, Name: "bare"})
	a.Paths = []model.Path{summaryPath(bare, storetest.LabDB, 5432, model.Allow)}
	got := summarizeWhole(a)

	want := []api.Edge{summaryEdge(summaryEP(bare), summaryNS("data"), 1, 0, 0, 0)}
	if !reflect.DeepEqual(got.Edges, want) {
		t.Errorf("edges = %+v, want %+v", got.Edges, want)
	}
}

func TestSummarizeUnknownEndpointKeyIsItsOwnGroup(t *testing.T) {
	const ghost model.EndpointKey = "k8s:apps/Deployment/shop/ghost"
	a := storetest.Lab()
	a.Paths = []model.Path{
		summaryPath(ghost, storetest.LabDB, 5432, model.Allow),
		summaryPath(storetest.LabDB, ghost, 5432, model.Deny),
	}
	got := summarizeWhole(a)

	want := []api.Edge{
		summaryEdge(summaryNS("data"), summaryEP(ghost), 0, 1, 0, 0),
		summaryEdge(summaryEP(ghost), summaryNS("data"), 1, 0, 0, 0),
	}
	if !reflect.DeepEqual(got.Edges, want) {
		t.Errorf("edges = %+v, want %+v", got.Edges, want)
	}
}

func TestSummarizeUnrecognizedVerdictCountsAsUnknown(t *testing.T) {
	a := storetest.Lab()
	a.Paths = []model.Path{summaryPath(storetest.LabDB, storetest.LabAPI, 8080, model.Verdict("bogus"))}
	got := summarizeWhole(a)

	want := []api.Edge{summaryEdge(summaryNS("data"), summaryNS("shop"), 0, 0, 0, 1)}
	if !reflect.DeepEqual(got.Edges, want) {
		t.Errorf("edges = %+v, want %+v", got.Edges, want)
	}
}

func TestSummarizeFailedHasNoNullLists(t *testing.T) {
	a := storetest.Failed()
	a.Unexamined = nil
	a.Findings = nil
	a.Inputs = nil
	data, err := json.Marshal(summarizeWhole(a))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"inputs", "unexamined", "endpoints", "edges", "findings"} {
		if got := string(fields[name]); got != "[]" {
			t.Errorf("%s = %s, want []", name, got)
		}
	}
	var problems []model.Problem
	if err := json.Unmarshal(fields["problems"], &problems); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(problems, a.Problems) || len(problems) != 1 {
		t.Errorf("problems = %+v, want %+v", problems, a.Problems)
	}
	for name, raw := range fields {
		if string(raw) == "null" {
			t.Errorf("%s encodes as null", name)
		}
	}
}

func TestSummarizeNilListsBecomeEmpty(t *testing.T) {
	got := summarizeWhole(testutil.Listed{})
	lists := map[string]bool{
		"Inputs": got.Inputs == nil, "Unexamined": got.Unexamined == nil, "Endpoints": got.Endpoints == nil,
		"Edges": got.Edges == nil, "Findings": got.Findings == nil, "Problems": got.Problems == nil,
	}
	for name, isNil := range lists {
		if isNil {
			t.Errorf("%s is nil", name)
		}
	}
}

func TestSummarizeCopiesFindingsAndProblems(t *testing.T) {
	a := storetest.Lab()
	a.Findings = []model.Finding{
		{Rule: "rule-b", Subject: "s1"},
		{Rule: "rule-a", Subject: "s2"},
	}
	a.Problems = []model.Problem{
		{Subject: "p1", Message: "m1"},
		{Subject: "p2", Message: "m2"},
	}
	got := summarizeWhole(a)

	if !reflect.DeepEqual(got.Findings, a.Findings) {
		t.Errorf("findings = %+v, want %+v", got.Findings, a.Findings)
	}
	if !reflect.DeepEqual(got.Problems, a.Problems) {
		t.Errorf("problems = %+v, want %+v", got.Problems, a.Problems)
	}
}

func TestSummarizeNonWorkloadNamespaceIsIgnored(t *testing.T) {
	a := storetest.Lab()
	a.Endpoints = append(a.Endpoints, model.Endpoint{
		Key: model.EndpointExternalPrivate, Kind: model.EndpointKindExternalPrivate, Namespace: "shop",
	})
	a.Paths = []model.Path{summaryPath(model.EndpointExternalPrivate, storetest.LabDB, 5432, model.Allow)}
	got := summarizeWhole(a)

	want := []api.Edge{summaryEdge(summaryEP(model.EndpointExternalPrivate), summaryNS("data"), 1, 0, 0, 0)}
	if !reflect.DeepEqual(got.Edges, want) {
		t.Errorf("edges = %+v, want %+v", got.Edges, want)
	}
}
