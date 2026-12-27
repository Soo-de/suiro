package postgres

import (
	"context"
	"reflect"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The four header reads return everything but the paths and changes, and do so without
// the packets table: it is renamed away before they run.
func TestHeaderReadsDoNotTouchThePathsTable(t *testing.T) {
	s, url := testOpen(t)
	const repo = "https://github.com/example/shop"

	baseline := storetest.Lab()
	baseline.Changes = []model.Change{{Key: baseline.Paths[1].Key, Before: model.Deny, After: model.Allow}}
	pr := storetest.Lab()
	pr.Kind = model.AnalysisPullRequest
	pr.PullRequest = &model.PullRequest{RepoURL: repo, Number: 7, HeadSHA: "head", MergeSHA: "merge", TargetBranch: "main"}
	baselineID := testPGSave(t, s, baseline)
	prID := testPGSave(t, s, pr)

	set, err := s.PathSet(t.Context(), baselineID)
	if err != nil {
		t.Fatalf("PathSet: %v", err)
	}
	_, changes, err := pathset.Unpack(set)
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	testPGWantSame(t, "changes", changes, baseline.Changes)

	conn := pgtest.Conn(t, url)
	if _, err := conn.Exec(context.Background(), "ALTER TABLE analysis_path_sets RENAME TO analysis_path_sets_away"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := s.Paths(t.Context(), baselineID, store.PathFilter{}, store.Page{}); err == nil {
		t.Fatal("Paths still works without the packets table; the test proves nothing")
	}

	ctx := t.Context()
	for _, c := range []struct {
		name  string
		saved testutil.Listed
		id    model.AnalysisID
		read  func() (model.Analysis, error)
	}{
		{"Analysis", baseline, baselineID, func() (model.Analysis, error) { return s.Analysis(ctx, baselineID) }},
		{"LatestBaseline", baseline, baselineID, func() (model.Analysis, error) { return s.LatestBaseline(ctx, "lab") }},
		{"LatestBaselineAttempt", baseline, baselineID, func() (model.Analysis, error) {
			return s.LatestBaselineAttempt(ctx, "lab")
		}},
		{"LatestPullRequest", pr, prID, func() (model.Analysis, error) { return s.LatestPullRequest(ctx, "lab", repo, 7) }},
	} {
		got, err := c.read()
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !reflect.DeepEqual(got.Paths, model.PathSet{}) {
			t.Errorf("%s: Paths has format %d and %d packets, want the zero PathSet", c.name, got.Paths.Format, len(got.Paths.Packets))
		}
		want := c.saved
		want.ID, want.CreatedAt, want.Paths, want.Changes = c.id, got.CreatedAt, nil, nil
		if g, w := testPGJSON(t, testutil.List(t, got)), testPGJSON(t, want); g != w {
			t.Errorf("%s:\ngot  %s\nwant %s", c.name, g, w)
		}
	}
}
