package storetest

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/testutil"
)

// TestLatestBaselineAttempt checks LatestBaselineAttempt of every
// store.AnalysisStore. open must return a new, empty store; it is called for
// each subtest.
func TestLatestBaselineAttempt(t *testing.T, open func(t *testing.T) store.AnalysisStore) {
	t.Helper()
	t.Run("empty store", func(t *testing.T) {
		_, err := open(t).LatestBaselineAttempt(t.Context(), "lab")
		wantNotFound(t, "LatestBaselineAttempt", err)
	})
	t.Run("done then failed", func(t *testing.T) {
		s := open(t)
		doneID := save(t, s, baseline("lab", "A", model.AnalysisDone))
		failed := baseline("lab", "B", model.AnalysisFailed)
		failedID := save(t, s, failed)
		got := attemptOf(t, s, "lab")
		wantStored(t, s, got, failed, failedID)
		if got.ID != failedID {
			t.Errorf("attempt ID = %d, want %d", got.ID, failedID)
		}
		latest, err := s.LatestBaseline(t.Context(), "lab")
		if err != nil || latest.ID != doneID {
			t.Errorf("LatestBaseline = %d, %v; want %d", latest.ID, err, doneID)
		}
	})
	t.Run("failed then done", func(t *testing.T) {
		s := open(t)
		save(t, s, baseline("lab", "A", model.AnalysisFailed))
		done := baseline("lab", "B", model.AnalysisDone)
		doneID := save(t, s, done)
		got := attemptOf(t, s, "lab")
		wantStored(t, s, got, done, doneID)
		latest, err := s.LatestBaseline(t.Context(), "lab")
		if err != nil {
			t.Fatalf("LatestBaseline: %v", err)
		}
		if g, w := encode(t, testutil.List(t, got)), encode(t, testutil.List(t, latest)); g != w {
			t.Errorf("attempt differs from LatestBaseline:\ngot  %s\nwant %s", g, w)
		}
	})
	for _, status := range []model.AnalysisStatus{model.AnalysisNoPreview, model.AnalysisPartial} {
		t.Run("newest is "+string(status), func(t *testing.T) {
			s := open(t)
			save(t, s, baseline("lab", "A", model.AnalysisDone))
			a := baseline("lab", "B", status)
			id := save(t, s, a)
			wantStored(t, s, attemptOf(t, s, "lab"), a, id)
		})
	}
	t.Run("only failed", func(t *testing.T) {
		s := open(t)
		save(t, s, baseline("lab", "A", model.AnalysisFailed))
		b := baseline("lab", "B", model.AnalysisFailed)
		id := save(t, s, b)
		wantStored(t, s, attemptOf(t, s, "lab"), b, id)
		_, err := s.LatestBaseline(t.Context(), "lab")
		wantNotFound(t, "LatestBaseline", err)
	})
	t.Run("pull requests never count", func(t *testing.T) {
		statuses := []model.AnalysisStatus{
			model.AnalysisDone, model.AnalysisPartial, model.AnalysisFailed, model.AnalysisNoPreview,
		}
		s := open(t)
		_, err := s.LatestBaselineAttempt(t.Context(), "lab")
		wantNotFound(t, "before anything", err)
		for i, st := range statuses {
			save(t, s, pullRequest("lab", exampleRepo, i+1, st))
		}
		_, err = s.LatestBaselineAttempt(t.Context(), "lab")
		wantNotFound(t, "only pull requests", err)

		a := baseline("lab", "A", model.AnalysisFailed)
		id := save(t, s, a)
		for i, st := range statuses {
			save(t, s, pullRequest("lab", exampleRepo, i+10, st))
		}
		got := attemptOf(t, s, "lab")
		wantStored(t, s, got, a, id)
		if got.Kind != model.AnalysisBaseline {
			t.Errorf("Kind = %q, want baseline", got.Kind)
		}
	})
	t.Run("environments are separate", func(t *testing.T) {
		s := open(t)
		save(t, s, baseline("staging", "A", model.AnalysisFailed))
		a := baseline("lab", "B", model.AnalysisDone)
		id := save(t, s, a)
		save(t, s, baseline("staging", "C", model.AnalysisFailed))
		wantStored(t, s, attemptOf(t, s, "lab"), a, id)
		_, err := s.LatestBaselineAttempt(t.Context(), "prod")
		wantNotFound(t, "unknown environment", err)
	})
	t.Run("canceled context", func(t *testing.T) {
		for _, saved := range []bool{false, true} {
			s := open(t)
			if saved {
				save(t, s, baseline("lab", "A", model.AnalysisDone))
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := s.LatestBaselineAttempt(ctx, "lab")
			if !errors.Is(err, context.Canceled) || errors.Is(err, store.ErrNotFound) {
				t.Errorf("saved=%t: error = %v, want context.Canceled and not ErrNotFound", saved, err)
			}
		}
	})
	t.Run("no shared memory", func(t *testing.T) {
		s := open(t)
		a := baseline("lab", "A", model.AnalysisDone)
		id := save(t, s, a)
		got := testutil.List(t, attemptOf(t, s, "lab"))
		got.Environment = "changed"
		got.ToolVersion = "changed"
		got.Paths = allPaths(t, s, id)
		got.Paths[0].Verdict = model.Unknown
		got.Paths = got.Paths[:1]
		got.Endpoints[0].Name = "changed"
		got.Endpoints = got.Endpoints[:1]
		wantStored(t, s, attemptOf(t, s, "lab"), a, id)
	})
	t.Run("concurrency", func(t *testing.T) {
		s := open(t)
		save(t, s, baseline("lab", "A", model.AnalysisDone))
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Add(2)
			go func() {
				defer wg.Done()
				st := model.AnalysisFailed
				if i%2 == 0 {
					st = model.AnalysisDone
				}
				if _, err := s.SaveAnalysis(t.Context(), baseline("lab", "w", st).ToModel(t)); err != nil {
					t.Errorf("SaveAnalysis: %v", err)
				}
			}()
			go func() {
				defer wg.Done()
				if _, err := s.LatestBaselineAttempt(t.Context(), "lab"); err != nil {
					t.Errorf("LatestBaselineAttempt: %v", err)
				}
			}()
		}
		wg.Wait()
	})
}

func attemptOf(t *testing.T, s store.AnalysisStore, environment string) model.Analysis {
	t.Helper()
	a, err := s.LatestBaselineAttempt(t.Context(), environment)
	if err != nil {
		t.Fatalf("LatestBaselineAttempt(%q): %v", environment, err)
	}
	return a
}
