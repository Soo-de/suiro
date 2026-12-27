package memory_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

const pathlessRepo = "https://github.com/example/shop"

// pathlessSample is Lab with a change and a finding, so that a read which
// drops more than the paths shows.
func pathlessSample(t *testing.T, kind model.AnalysisKind) testutil.Listed {
	t.Helper()
	a := storetest.Lab()
	a.Kind = kind
	if kind == model.AnalysisPullRequest {
		a.PullRequest = &model.PullRequest{
			RepoURL: pathlessRepo, Number: 7, HeadSHA: "head", MergeSHA: "merge", TargetBranch: "main",
		}
	}
	a.Changes = []model.Change{{Key: a.Paths[1].Key, Before: model.Deny, After: model.Allow}}
	a.Findings = []model.Finding{{
		Kind: model.FindingForbidden, Rule: "r1", Subject: "s", Status: model.Violated, New: true,
		Paths: []model.PathKey{a.Paths[1].Key},
	}}
	a.Problems = []model.Problem{{Reason: model.ReasonAnalysisTimeout, Subject: "lab"}}
	if err := a.Validate(); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return a
}

func pathlessJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return string(data)
}

func TestReadsCarryNoPaths(t *testing.T) {
	reads := []struct {
		name string
		kind model.AnalysisKind
		read func(*testing.T, *memory.Store, model.AnalysisID) (model.Analysis, error)
	}{
		{"Analysis", model.AnalysisBaseline, func(t *testing.T, s *memory.Store, id model.AnalysisID) (model.Analysis, error) {
			return s.Analysis(t.Context(), id)
		}},
		{"LatestBaseline", model.AnalysisBaseline, func(t *testing.T, s *memory.Store, _ model.AnalysisID) (model.Analysis, error) {
			return s.LatestBaseline(t.Context(), "lab")
		}},
		{"LatestBaselineAttempt", model.AnalysisBaseline, func(t *testing.T, s *memory.Store, _ model.AnalysisID) (model.Analysis, error) {
			return s.LatestBaselineAttempt(t.Context(), "lab")
		}},
		{"LatestPullRequest", model.AnalysisPullRequest, func(t *testing.T, s *memory.Store, _ model.AnalysisID) (model.Analysis, error) {
			return s.LatestPullRequest(t.Context(), "lab", pathlessRepo, 7)
		}},
	}
	for _, c := range reads {
		t.Run(c.name, func(t *testing.T) {
			s := memory.New(time.Now)
			saved := pathlessSample(t, c.kind)
			id := testSave(t, s, saved)
			got, err := c.read(t, s, id)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if !reflect.DeepEqual(got.Paths, model.PathSet{}) {
				t.Errorf("Paths = format %d with %d packets, want the zero PathSet", got.Paths.Format, len(got.Paths.Packets))
			}
			want := saved
			want.ID, want.CreatedAt, want.Paths, want.Changes = id, got.CreatedAt, nil, nil
			pathlessWantChanges(t, s, id, saved.Changes)
			if g, w := pathlessJSON(t, testutil.List(t, got)), pathlessJSON(t, want); g != w {
				t.Errorf("read:\ngot  %s\nwant %s", g, w)
			}
			// Reading the header leaves the stored paths alone.
			var paths []model.Path
			p := store.Page{Limit: 2}
			for {
				page, err := s.Paths(t.Context(), id, store.PathFilter{}, p)
				if err != nil {
					t.Fatalf("Paths: %v", err)
				}
				paths = append(paths, page.Paths...)
				if !page.More || len(page.Paths) == 0 {
					break
				}
				p.After = page.Paths[len(page.Paths)-1].Key
			}
			if g, w := pathlessJSON(t, paths), pathlessJSON(t, saved.Paths); g != w {
				t.Errorf("paged paths:\ngot  %s\nwant %s", g, w)
			}
		})
	}
}

// pathlessWantChanges checks the changes of analysis id in its path set.
func pathlessWantChanges(t *testing.T, s *memory.Store, id model.AnalysisID, want []model.Change) {
	t.Helper()
	set, err := s.PathSet(t.Context(), id)
	if err != nil {
		t.Fatalf("PathSet: %v", err)
	}
	_, changes, err := pathset.Unpack(set)
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	if g, w := pathlessJSON(t, changes), pathlessJSON(t, want); g != w {
		t.Errorf("changes:\ngot  %s\nwant %s", g, w)
	}
}

// A header read must not decode the paths, so its cost does not grow with them.
func TestHeaderReadDoesNotDecodePaths(t *testing.T) {
	allocs := func(paths int) float64 {
		s := memory.New(time.Now)
		id := testSave(t, s, testManyPaths(paths))
		return testing.AllocsPerRun(5, func() {
			if _, err := s.Analysis(t.Context(), id); err != nil {
				t.Fatalf("Analysis: %v", err)
			}
		})
	}
	few, many := allocs(1), allocs(5000)
	if many > few+500 {
		t.Errorf("allocations: %v with 1 path, %v with 5000", few, many)
	}
}
