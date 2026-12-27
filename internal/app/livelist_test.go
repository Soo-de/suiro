package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/postgres"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
)

type testListCall struct {
	filter store.AnalysisFilter
	before model.AnalysisID
	limit  int
}

// fakeLiveRecords answers Analyses alone; every method that opens a stored
// document or its paths fails.
type fakeLiveRecords struct {
	store.AnalysisStore
	calls *[]testListCall
}

var errTestLiveOpened = errors.New("a stored document was opened")

func (s fakeLiveRecords) Analyses(ctx context.Context, f store.AnalysisFilter, before model.AnalysisID,
	limit int,
) (store.AnalysisPage, error) {
	*s.calls = append(*s.calls, testListCall{f, before, limit})
	return s.AnalysisStore.Analyses(ctx, f, before, limit)
}

func (fakeLiveRecords) Analysis(context.Context, model.AnalysisID) (model.Analysis, error) {
	return model.Analysis{}, errTestLiveOpened
}

func (fakeLiveRecords) LatestBaseline(context.Context, string) (model.Analysis, error) {
	return model.Analysis{}, errTestLiveOpened
}

func (fakeLiveRecords) LatestBaselineAttempt(context.Context, string) (model.Analysis, error) {
	return model.Analysis{}, errTestLiveOpened
}

func (fakeLiveRecords) Paths(context.Context, model.AnalysisID, store.PathFilter, store.Page) (store.PathPage, error) {
	return store.PathPage{}, errTestLiveOpened
}

func (fakeLiveRecords) PathSet(context.Context, model.AnalysisID) (model.PathSet, error) {
	return model.PathSet{}, errTestLiveOpened
}

func TestLiveEnvironmentsComeFromTheRecords(t *testing.T) {
	inner := memory.New(time.Now)
	done := testLiveSave(t, inner, testLiveAnalysis("lab", model.AnalysisPartial, false))
	failed := testLiveSave(t, inner, testLiveAnalysis("lab", model.AnalysisFailed, false))
	testLiveSave(t, inner, testLiveAnalysis("lab", model.AnalysisDone, true))
	var calls []testListCall
	got, err := testLiveSetOf(fakeLiveRecords{inner, &calls}, "lab").Environments(t.Context())
	if err != nil || len(got) != 1 {
		t.Fatalf("Environments = %+v, %v", got, err)
	}
	wantBaseline, wantAttempt := testLiveRef(t, inner, done), testLiveRef(t, inner, failed)
	testLiveWantRef(t, "baseline", got[0].Baseline, &wantBaseline)
	testLiveWantRef(t, "latestAttempt", got[0].LatestAttempt, &wantAttempt)

	base := store.AnalysisFilter{Environment: "lab", Kind: model.AnalysisBaseline}
	inForce := base
	inForce.Completed = true
	want := []testListCall{{inForce, 0, 1}, {base, 0, 1}}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %+v, want %+v", calls, want)
	}
}

// One damaged document hides no environment.
func TestLiveEnvironmentsWithADamagedDocument(t *testing.T) {
	url := pgtest.URL(t)
	s, err := postgres.Open(t.Context(), url, time.Now)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(s.Close)
	lab := testLiveSave(t, s, testLiveAnalysis("lab", model.AnalysisDone, false))
	prodDone := testLiveSave(t, s, testLiveAnalysis("prod", model.AnalysisDone, false))
	prodFailed := testLiveSave(t, s, testLiveAnalysis("prod", model.AnalysisFailed, false))
	wantLab := testLiveRef(t, s, lab)
	wantProd, wantAttempt := testLiveRef(t, s, prodDone), testLiveRef(t, s, prodFailed)

	tag, err := pgtest.Conn(t, url).Exec(t.Context(),
		`UPDATE analyses SET document = '[]' WHERE environment = $1`, []byte("lab"))
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("damage the document: %d rows, %v", tag.RowsAffected(), err)
	}
	if _, err := s.Analysis(t.Context(), lab); !errors.Is(err, store.ErrUnreadable) {
		t.Fatalf("setup: Analysis = %v, want ErrUnreadable", err)
	}

	got, err := testLiveSetOf(s, "lab", "prod").Environments(t.Context())
	if err != nil {
		t.Fatalf("Environments: %v", err)
	}
	labEnv, prodEnv := testLiveEnvByName(t, got, "lab"), testLiveEnvByName(t, got, "prod")
	testLiveWantRef(t, "lab baseline", labEnv.Baseline, &wantLab)
	testLiveWantRef(t, "lab attempt", labEnv.LatestAttempt, (*api.AnalysisRef)(nil))
	testLiveWantRef(t, "prod baseline", prodEnv.Baseline, &wantProd)
	testLiveWantRef(t, "prod attempt", prodEnv.LatestAttempt, &wantAttempt)
}
