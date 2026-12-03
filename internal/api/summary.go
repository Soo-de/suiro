package api

import (
	"cmp"
	"maps"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// Summarize returns a's getAnalysis body, its paths counted per group pair.
// Every list in the result is non-nil and Edges are sorted by source group,
// then destination group (see AnalysisSummary.Edges). Cost: O(endpoints +
// paths + edges·log edges).
func Summarize(a model.Analysis) AnalysisSummary {
	return AnalysisSummary{
		ID:               a.ID,
		Kind:             a.Kind,
		Environment:      a.Environment,
		Status:           a.Status,
		CreatedAt:        a.CreatedAt,
		Fingerprint:      a.Fingerprint,
		ToolVersion:      a.ToolVersion,
		SchemaVersion:    a.SchemaVersion,
		AlgorithmVersion: a.AlgorithmVersion,
		RuleSetVersion:   a.RuleSetVersion,
		Inputs:           nonNil(a.Inputs),
		Profile:          a.Profile,
		Limits:           a.Limits,
		Unexamined:       nonNil(a.Unexamined),
		Endpoints:        nonNil(a.Endpoints),
		Edges:            countEdges(a),
		Findings:         nonNil(a.Findings),
		Problems:         nonNil(a.Problems),
	}
}

func nonNil[S ~[]E, E any](s S) S {
	if s == nil {
		return S{}
	}
	return s
}

type edgeKey struct{ source, destination EdgeGroup }

// countEdges counts a's paths per (source group, destination group).
func countEdges(a model.Analysis) []Edge {
	namespaces := make(map[model.EndpointKey]string, len(a.Endpoints))
	for _, e := range a.Endpoints {
		if e.Kind == model.EndpointKindWorkload && e.Namespace != "" {
			namespaces[e.Key] = e.Namespace
		}
	}
	groupOf := func(k model.EndpointKey) EdgeGroup {
		if ns, ok := namespaces[k]; ok {
			return EdgeGroup{Namespace: ns}
		}
		return EdgeGroup{Endpoint: k}
	}

	counts := map[edgeKey]*VerdictCounts{}
	for _, p := range a.Paths {
		key := edgeKey{groupOf(p.Key.Source), groupOf(p.Key.Destination)}
		c := counts[key]
		if c == nil {
			c = &VerdictCounts{}
			counts[key] = c
		}
		switch p.Verdict {
		case model.Allow:
			c.Allow++
		case model.Deny:
			c.Deny++
		case model.PlacementDependent:
			c.Placement++
		default:
			c.Unknown++
		}
	}

	edges := make([]Edge, 0, len(counts))
	for _, k := range slices.SortedFunc(maps.Keys(counts), compareEdgeKeys) {
		edges = append(edges, Edge{Source: k.source, Destination: k.destination, Verdicts: *counts[k]})
	}
	return edges
}

func compareEdgeKeys(a, b edgeKey) int {
	return cmp.Or(compareGroups(a.source, b.source), compareGroups(a.destination, b.destination))
}

// compareGroups puts namespace groups before endpoint groups, each by name.
func compareGroups(a, b EdgeGroup) int {
	if (a.Namespace != "") != (b.Namespace != "") {
		if a.Namespace != "" {
			return -1
		}
		return 1
	}
	return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Endpoint, b.Endpoint))
}
