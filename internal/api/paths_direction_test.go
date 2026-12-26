package api_test

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

func TestListPathsDirectionalFilters(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	tests := []struct {
		name  string
		query string
		want  []model.Path
	}{
		{"source alone", "sourceNamespace=data", pathsPick(3)},
		{"destination alone", "destinationNamespace=data", pathsPick(1, 5, 6, 8)},
		{"source repeated", "sourceNamespace=data&sourceNamespace=shop", pathsPick(3, 4, 5, 6, 7, 8, 9)},
		{"destination repeated", "destinationNamespace=data&destinationNamespace=shop", pathsPick(1, 2, 3, 5, 6, 7, 8, 9)},
		{"shop to data", "sourceNamespace=shop&destinationNamespace=data", pathsPick(5, 6, 8)},
		{"data to shop", "sourceNamespace=data&destinationNamespace=shop", pathsPick(3)},
		{"shop to shop", "sourceNamespace=shop&destinationNamespace=shop", pathsPick(7, 9)},
		{"no workload", "sourceNamespace=ops", nil},
		{"no workload destination", "destinationNamespace=ops", nil},
		{"with verdict", "sourceNamespace=shop&destinationNamespace=data&verdict=placement", pathsPick(8)},
		{"with ports", "sourceNamespace=shop&ports=tcp/5432", pathsPick(5, 8)},
		{"with verdict only", "destinationNamespace=shop&verdict=allow", pathsPick(2, 9)},
		{"with namespace", "sourceNamespace=shop&namespace=data", pathsPick(5, 6, 8)},
		{"with endpoint", "destinationNamespace=shop&endpoint=" + pathsQ(storetest.LabWeb), pathsPick(2, 7, 9)},
		{"with source", "destinationNamespace=data&source=" + pathsQ(storetest.LabWeb), pathsPick(8)},
		{"with destination", "sourceNamespace=shop&destination=" + pathsQ(storetest.LabDB), pathsPick(5, 6, 8)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := pathsGet(t, s, pathsID(s.lab), tt.query)
			pathsWantItems(t, status, body, tt.want, false)
		})
	}
}

func TestListPathsDirectionalPaging(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	q := "sourceNamespace=shop&destinationNamespace=data&limit=2"
	status, body := pathsGet(t, s, pathsID(s.lab), q)
	l := pathsWantItems(t, status, body, pathsPick(5, 6), true)
	status, body = pathsGet(t, s, pathsID(s.lab), q+"&cursor="+l.Next)
	pathsWantItems(t, status, body, pathsPick(8), false)
}

func TestListPathsDirectionalScopeAndErrors(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	for _, q := range []string{"sourceNamespace=shop", "destinationNamespace=shop", "sourceNamespace=shop&verdict=allow&ports=tcp/80"} {
		status, body := pathsGet(t, s, pathsID(s.lab), q)
		if status != 200 {
			t.Errorf("%q: status = %d, want 200; body %s", q, status, body)
		}
	}
	for _, p := range []string{"sourceNamespace", "destinationNamespace"} {
		for _, q := range []string{p + "=", "namespace=data&" + p + "=", p + "=shop&" + p + "="} {
			status, body := pathsGet(t, s, pathsID(s.lab), q)
			pathsWantProblem(t, status, body, 400, "invalid-parameter", "The "+p+" parameter must not be empty.")
		}
	}
	status, body := pathsGet(t, s, pathsID(s.lab), "verdict=allow")
	pathsWantProblem(t, status, body, 400, "scope-required",
		"The path list needs a scope: namespace, sourceNamespace, destinationNamespace, endpoint, source or destination.")
}

func TestListPathsDirectionalFiltersReachTheStore(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	r := &pathsReader{}
	h := pathsWrapped(t, s, r, nil)
	q := "sourceNamespace=shop&sourceNamespace=data&destinationNamespace=ops&destinationNamespace=data&verdict=allow"
	handlerGet(t, h, "listPaths", "/api/v1/analyses/"+pathsID(s.lab)+"/paths?"+q)
	if r.calls != 1 {
		t.Fatalf("Paths called %d times, want 1", r.calls)
	}
	if want := []string{"shop", "data"}; !reflect.DeepEqual(r.filter.SourceNamespaces, want) {
		t.Errorf("SourceNamespaces = %v, want %v", r.filter.SourceNamespaces, want)
	}
	if want := []string{"ops", "data"}; !reflect.DeepEqual(r.filter.DestinationNamespaces, want) {
		t.Errorf("DestinationNamespaces = %v, want %v", r.filter.DestinationNamespaces, want)
	}
	if len(r.filter.Namespaces) != 0 {
		t.Errorf("Namespaces = %v, want none", r.filter.Namespaces)
	}

	*r = pathsReader{}
	h = pathsWrapped(t, s, r, nil)
	handlerGet(t, h, "listPaths", "/api/v1/analyses/"+pathsID(s.lab)+"/paths?namespace=data")
	if len(r.filter.SourceNamespaces) != 0 || len(r.filter.DestinationNamespaces) != 0 {
		t.Errorf("directional filters = %v, %v, want none", r.filter.SourceNamespaces, r.filter.DestinationNamespaces)
	}
}

// TestListPathsMatchesSummaryEdges pages through listPaths for every
// namespace-to-namespace edge of the summary and compares verdict counts.
func TestListPathsMatchesSummaryEdges(t *testing.T) {
	s := newHandlerSetup(t, handlerLister{})
	sum := summarizeWhole(storetest.Lab())
	seen := 0
	for _, e := range sum.Edges {
		if e.Source.Namespace == "" || e.Destination.Namespace == "" {
			continue
		}
		seen++
		for _, limit := range []int{1, 2, 1000} {
			t.Run(fmt.Sprintf("%s to %s limit %d", e.Source.Namespace, e.Destination.Namespace, limit), func(t *testing.T) {
				q := fmt.Sprintf("sourceNamespace=%s&destinationNamespace=%s&limit=%d",
					e.Source.Namespace, e.Destination.Namespace, limit)
				var got api.VerdictCounts
				cursor := ""
				for {
					target := q
					if cursor != "" {
						target += "&cursor=" + cursor
					}
					status, body := pathsGet(t, s, pathsID(s.lab), target)
					l := pathsList(t, status, body)
					for _, p := range l.Items {
						switch p.Verdict {
						case model.Allow:
							got.Allow++
						case model.Deny:
							got.Deny++
						case model.PlacementDependent:
							got.Placement++
						case model.Unknown:
							got.Unknown++
						}
					}
					if l.Next == "" {
						break
					}
					cursor = l.Next
				}
				if got != e.Verdicts {
					t.Errorf("counts = %+v, want edge %+v", got, e.Verdicts)
				}
			})
		}
	}
	if seen != 3 {
		t.Errorf("%d namespace edges in the summary, want 3", seen)
	}
}
