package api_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
)

func environmentRef(id model.AnalysisID, status model.AnalysisStatus) api.AnalysisRef {
	return api.AnalysisRef{
		ID: id, Status: status,
		CreatedAt: time.Date(2026, 5, 1, 12, 0, int(id), 0, time.UTC),
	}
}

func TestNewEnvironmentPicksBaselineAndLatestAttempt(t *testing.T) {
	const (
		done    = model.AnalysisDone
		partial = model.AnalysisPartial
		failed  = model.AnalysisFailed
		noPrev  = model.AnalysisNoPreview
	)
	tests := []struct {
		name     string
		refs     []api.AnalysisRef
		baseline model.AnalysisID
		attempt  model.AnalysisID
	}{
		{"empty", nil, 0, 0},
		{"one done", []api.AnalysisRef{environmentRef(1, done)}, 1, 0},
		{"done then failed", []api.AnalysisRef{environmentRef(1, done), environmentRef(2, failed)}, 1, 2},
		{"only failed", []api.AnalysisRef{environmentRef(1, failed)}, 0, 1},
		{
			"failed between, done last",
			[]api.AnalysisRef{environmentRef(1, partial), environmentRef(2, failed), environmentRef(3, done)}, 3, 0,
		},
		{"done then partial", []api.AnalysisRef{environmentRef(1, done), environmentRef(2, partial)}, 2, 0},
		{"two failed", []api.AnalysisRef{environmentRef(1, failed), environmentRef(2, failed)}, 0, 2},
		{"done then no_preview", []api.AnalysisRef{environmentRef(1, done), environmentRef(2, noPrev)}, 1, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := api.NewEnvironment("lab", tt.refs)
			if got.Name != "lab" {
				t.Errorf("name = %q, want lab", got.Name)
			}
			check := func(which string, ref *api.AnalysisRef, id model.AnalysisID) {
				t.Helper()
				if id == 0 {
					if ref != nil {
						t.Errorf("%s = %+v, want nil", which, *ref)
					}
					return
				}
				if ref == nil {
					t.Errorf("%s is nil, want %d", which, id)
					return
				}
				if ref.ID != id {
					t.Errorf("%s id = %d, want %d", which, ref.ID, id)
				}
				var want api.AnalysisRef
				for _, r := range tt.refs {
					if r.ID == id {
						want = r
					}
				}
				if !reflect.DeepEqual(*ref, want) {
					t.Errorf("%s = %+v, want %+v", which, *ref, want)
				}
			}
			check("baseline", got.Baseline, tt.baseline)
			check("latestAttempt", got.LatestAttempt, tt.attempt)
		})
	}
}

func TestNewEnvironmentDoesNotAliasInput(t *testing.T) {
	refs := []api.AnalysisRef{environmentRef(1, model.AnalysisDone), environmentRef(2, model.AnalysisFailed)}
	want := []api.AnalysisRef{refs[0], refs[1]}
	got := api.NewEnvironment("lab", refs)
	if got.Baseline == nil || got.LatestAttempt == nil {
		t.Fatalf("baseline, latestAttempt = %v, %v; want both set", got.Baseline, got.LatestAttempt)
	}
	refs[0] = environmentRef(9, model.AnalysisFailed)
	refs[1] = environmentRef(8, model.AnalysisDone)
	if *got.Baseline != want[0] {
		t.Errorf("baseline = %+v after the input changed, want %+v", *got.Baseline, want[0])
	}
	if *got.LatestAttempt != want[1] {
		t.Errorf("latestAttempt = %+v after the input changed, want %+v", *got.LatestAttempt, want[1])
	}
}
