package api

import (
	"cmp"
	"maps"
	"slices"

	"github.com/Soo-de/suiro/internal/model"
)

// Summarize returns a's getAnalysis body with edges as its Edges, as
// EdgeCounter.Edges returns them. It reads nothing from a.Paths. Every list in
// the result is non-nil.
func Summarize(a model.Analysis, edges []Edge) AnalysisSummary {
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
		Edges:            nonNil(edges),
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

// EdgeCounter counts paths per (source group, destination group), so that they
// can be counted in parts without being held together.
type EdgeCounter struct {
	// namespaces holds the group of the endpoints that are in one.
	namespaces map[model.EndpointKey]string
	counts     map[edgeKey]*VerdictCounts
}

// NewEdgeCounter returns a counter that groups ends by endpoints: a workload
// by its namespace, every other end by its own key.
func NewEdgeCounter(endpoints []model.Endpoint) *EdgeCounter {
	namespaces := make(map[model.EndpointKey]string, len(endpoints))
	for _, e := range endpoints {
		if e.Kind == model.EndpointKindWorkload && e.Namespace != "" {
			namespaces[e.Key] = e.Namespace
		}
	}
	return &EdgeCounter{namespaces: namespaces, counts: map[edgeKey]*VerdictCounts{}}
}

// Add counts paths. It may be called any number of times, with paths in any
// grouping and order; it keeps none of them.
func (c *EdgeCounter) Add(paths []model.Path) {
	for _, p := range paths {
		key := edgeKey{c.groupOf(p.Key.Source), c.groupOf(p.Key.Destination)}
		v := c.counts[key]
		if v == nil {
			v = &VerdictCounts{}
			c.counts[key] = v
		}
		switch p.Verdict {
		case model.Allow:
			v.Allow++
		case model.Deny:
			v.Deny++
		case model.PlacementDependent:
			v.Placement++
		default:
			v.Unknown++
		}
	}
}

func (c *EdgeCounter) groupOf(k model.EndpointKey) EdgeGroup {
	if ns, ok := c.namespaces[k]; ok {
		return EdgeGroup{Namespace: ns}
	}
	return EdgeGroup{Endpoint: k}
}

// Edges returns the counts so far, sorted as AnalysisSummary.Edges documents;
// never nil.
func (c *EdgeCounter) Edges() []Edge {
	edges := make([]Edge, 0, len(c.counts))
	for _, k := range slices.SortedFunc(maps.Keys(c.counts), compareEdgeKeys) {
		edges = append(edges, Edge{Source: k.source, Destination: k.destination, Verdicts: *c.counts[k]})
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
