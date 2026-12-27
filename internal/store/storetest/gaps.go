package storetest

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// testGaps holds the cases that pin what the other groups leave open.
func testGaps(t *testing.T, open opener) {
	t.Run("canceled lookup of nothing", func(t *testing.T) { testCanceledMisses(t, open) })
	t.Run("canceled save of an invalid analysis", func(t *testing.T) { testCanceledInvalidSave(t, open) })
	t.Run("after a lower port of the same ends", func(t *testing.T) { testAfterLowerPort(t, open) })
	t.Run("several node groups", func(t *testing.T) { testSeveralNodeGroups(t, open) })
	t.Run("pages of a changed saved value", func(t *testing.T) { testPagesAfterChange(t, open) })
	t.Run("latest pull request of any status", func(t *testing.T) { testLatestStatus(t, open) })
	t.Run("concurrent createdAt", func(t *testing.T) { testConcurrentCreatedAt(t, open) })
	t.Run("namespace of a non-workload", func(t *testing.T) { testNonWorkloadNamespace(t, open) })
	t.Run("directional namespace of a non-workload", func(t *testing.T) { testNonWorkloadDirectionalNamespace(t, open) })
}

func testCanceledMisses(t *testing.T, open opener) {
	s := open(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	const unknown = model.AnalysisID(1000)

	calls := map[string]func() error{
		"LatestBaseline": func() error {
			_, err := s.LatestBaseline(ctx, "prod")
			return err
		},
		"LatestPullRequest": func() error {
			_, err := s.LatestPullRequest(ctx, "lab", exampleRepo, 9)
			return err
		},
		"Analysis": func() error {
			_, err := s.Analysis(ctx, unknown)
			return err
		},
		"Paths": func() error {
			_, err := s.Paths(ctx, unknown, store.PathFilter{}, store.Page{})
			return err
		},
	}
	for name, call := range calls {
		err := call()
		if !errors.Is(err, context.Canceled) || errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: error = %v, want context.Canceled and not store.ErrNotFound", name, err)
		}
	}
}

func testCanceledInvalidSave(t *testing.T, open opener) {
	s := open(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a := Lab()
	a.Paths[1], a.Paths[2] = a.Paths[2], a.Paths[1]
	if _, err := s.SaveAnalysis(ctx, a.ToModel(t)); !errors.Is(err, context.Canceled) {
		t.Errorf("SaveAnalysis: error = %v, want context.Canceled", err)
	}
	_, err := s.LatestBaseline(t.Context(), "lab")
	wantNotFound(t, "LatestBaseline", err)
}

func testAfterLowerPort(t *testing.T, open opener) {
	s := open(t)
	id := save(t, s, Lab())
	p := store.Page{After: key(LabAPI, LabDB, tcp(1000)), Limit: 100}
	wantPage(t, s, id, store.PathFilter{}, p, false, 5, 6, 7, 8, 9)
}

func testSeveralNodeGroups(t *testing.T, open opener) {
	s := open(t)
	id := save(t, s, Lab())
	p := store.Page{Limit: 100}
	wantPage(t, s, id, store.PathFilter{NodeGroups: []string{"c", "b"}}, p, false, 2, 7, 8, 9)
	wantPage(t, s, id, store.PathFilter{NodeGroups: []string{"b", "a"}}, p, false, 1, 2, 3, 4, 5, 6, 7, 8, 9)
}

func testPagesAfterChange(t *testing.T, open opener) {
	s := open(t)
	a := Lab()
	id := save(t, s, a)
	a.Paths[0].Verdict = model.Allow
	a.Paths[5].Reasons[0] = model.ReasonAnalysisTimeout
	wantPage(t, s, id, store.PathFilter{}, store.Page{Limit: 100}, false, 1, 2, 3, 4, 5, 6, 7, 8, 9)
}

func testLatestStatus(t *testing.T, open opener) {
	for _, status := range []model.AnalysisStatus{model.AnalysisNoPreview, model.AnalysisPartial} {
		t.Run(string(status), func(t *testing.T) {
			s := open(t)
			save(t, s, pullRequest("lab", exampleRepo, 7, model.AnalysisDone))
			newest := pullRequest("lab", exampleRepo, 7, status)
			id := save(t, s, newest)
			got, err := s.LatestPullRequest(t.Context(), "lab", exampleRepo, 7)
			if err != nil {
				t.Fatalf("LatestPullRequest: %v", err)
			}
			wantStored(t, s, got, newest, id)
		})
	}
}

func testConcurrentCreatedAt(t *testing.T, open opener) {
	const writers, each = 16, 8
	s := open(t)
	ctx := t.Context()
	ids := make([]model.AnalysisID, writers*each)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for w := range writers {
		wg.Go(func() {
			<-start
			for i := range each {
				id, err := s.SaveAnalysis(ctx, Lab().ToModel(t))
				if err != nil {
					t.Errorf("SaveAnalysis: %v", err)
					return
				}
				ids[w*each+i] = id
			}
		})
	}
	close(start)
	wg.Wait()
	if t.Failed() {
		return
	}

	slices.Sort(ids)
	last := read(t, s, ids[0]).CreatedAt
	for _, id := range ids[1:] {
		created := read(t, s, id).CreatedAt
		if created.Before(last) {
			t.Errorf("createdAt of %d = %v, before the lower ID's %v", id, created, last)
		}
		last = created
	}
}

// A namespace counts only on a workload end, though Validate lets any
// endpoint carry one.
func testNonWorkloadNamespace(t *testing.T, open opener) {
	s := open(t)
	a := Lab()
	a.Endpoints[0].Namespace = "ops"
	if err := a.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	id := save(t, s, a)
	wantPage(t, s, id, store.PathFilter{Namespaces: []string{"ops"}}, store.Page{Limit: 100}, false)
}

// The internet endpoint carries namespace "shop", yet only workloads match
// the directional filters: its paths (1, 2 as source; 4 as destination) stay out.
func testNonWorkloadDirectionalNamespace(t *testing.T, open opener) {
	s := open(t)
	a := Lab()
	a.Endpoints[0].Namespace = "shop"
	if err := a.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	id := save(t, s, a)
	page := store.Page{Limit: 100}
	wantPage(t, s, id, store.PathFilter{SourceNamespaces: []string{"shop"}}, page, false, 4, 5, 6, 7, 8, 9)
	wantPage(t, s, id, store.PathFilter{DestinationNamespaces: []string{"shop"}}, page, false, 2, 3, 7, 9)
}
