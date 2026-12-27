package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// testPGReaders calls every method that reads analysis id, or the newest one
// of its kind.
func testPGReaders(s *Store, ctx context.Context, env string, pr model.PullRequest, id, prID model.AnalysisID) map[string]func() (model.Analysis, error) {
	return map[string]func() (model.Analysis, error){
		"Analysis":              func() (model.Analysis, error) { return s.Analysis(ctx, id) },
		"LatestBaseline":        func() (model.Analysis, error) { return s.LatestBaseline(ctx, env) },
		"LatestBaselineAttempt": func() (model.Analysis, error) { return s.LatestBaselineAttempt(ctx, env) },
		"LatestPullRequest": func() (model.Analysis, error) {
			return s.LatestPullRequest(ctx, env, pr.RepoURL, pr.Number)
		},
		"Paths": func() (model.Analysis, error) {
			_, err := s.Paths(ctx, id, store.PathFilter{}, store.Page{})
			return model.Analysis{}, err
		},
		"PathSet": func() (model.Analysis, error) {
			_, err := s.PathSet(ctx, id)
			return model.Analysis{}, err
		},
		"Paths of the pull request": func() (model.Analysis, error) {
			_, err := s.Paths(ctx, prID, store.PathFilter{}, store.Page{})
			return model.Analysis{}, err
		},
	}
}

func TestUnreadableDocument(t *testing.T) {
	for name, document := range map[string]string{
		"an array": `[]`, "a string": `"x"`, "a field of another type": `{"endpoints":"x"}`,
		"another field of another type": `{"limits":"x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, url := testOpen(t)
			baseline, pr := storetest.Lab(), testPGPullRequest(7)
			id, prID := testPGSave(t, s, baseline), testPGSave(t, s, pr)
			good, goodPR := testPGRead(t, s, id), testPGRead(t, s, prID)
			packetsExec(t, pgtest.Conn(t, url), `UPDATE analyses SET document = $1::text::json`, document)

			want := map[string]model.Analysis{
				"Analysis": good, "LatestBaseline": good, "LatestBaselineAttempt": good, "LatestPullRequest": goodPR,
			}
			for method, read := range testPGReaders(s, t.Context(), baseline.Environment, *pr.PullRequest, id, prID) {
				if method == "PathSet" {
					continue // the contract does not say
				}
				got, err := read()
				if !errors.Is(err, store.ErrUnreadable) || errors.Is(err, store.ErrNotFound) {
					t.Errorf("%s: %v, want ErrUnreadable", method, err)
				}
				if w, ok := want[method]; ok && (got.ID != w.ID || !got.CreatedAt.Equal(w.CreatedAt)) {
					t.Errorf("%s: ID %d, CreatedAt %v; want %d, %v", method, got.ID, got.CreatedAt, w.ID, w.CreatedAt)
				}
			}
		})
	}
}

func TestUnreadablePaths(t *testing.T) {
	for name, c := range map[string]struct {
		sql  string
		want error
	}{
		"damaged packet": {`UPDATE analysis_path_sets SET body =
			set_byte(body, length(body) / 2, get_byte(body, length(body) / 2) # 1)`, pathset.ErrDamaged},
		"damaged dictionary": {`UPDATE analyses SET path_dictionary =
			set_byte(path_dictionary, length(path_dictionary) / 2,
				get_byte(path_dictionary, length(path_dictionary) / 2) # 1)`, pathset.ErrDamaged},
		"missing packet": {`DELETE FROM analysis_path_sets WHERE (analysis_id, source) IN
			(SELECT DISTINCT ON (analysis_id) analysis_id, source FROM analysis_path_sets ORDER BY analysis_id, source)`,
			pathset.ErrDamaged},
		"unknown format": {`UPDATE analyses SET path_format = path_format + 100`, pathset.ErrUnknownFormat},
	} {
		t.Run(name, func(t *testing.T) {
			s, url := testOpen(t)
			lab := storetest.Lab()
			id := testPGSave(t, s, lab)
			packetsExec(t, pgtest.Conn(t, url), c.sql)

			_, pagesErr := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{})
			_, setErr := s.PathSet(t.Context(), id)
			for method, err := range map[string]error{"Paths": pagesErr, "PathSet": setErr} {
				if !errors.Is(err, store.ErrUnreadable) || !errors.Is(err, c.want) || errors.Is(err, store.ErrNotFound) {
					t.Errorf("%s: %v, want ErrUnreadable and %v", method, err, c.want)
				}
			}
			// Only the paths are damaged.
			if _, err := s.Analysis(t.Context(), id); err != nil {
				t.Errorf("Analysis: %v", err)
			}
			if _, err := s.LatestBaseline(t.Context(), lab.Environment); err != nil {
				t.Errorf("LatestBaseline: %v", err)
			}
		})
	}
}

// Neither an unknown ID, a done context nor a closed store is ErrUnreadable,
// on good rows or unreadable ones.
func TestUnreadableIsNeverAnotherFailure(t *testing.T) {
	for name, spoil := range map[string]string{
		"good rows":       `SELECT 1`,
		"unreadable rows": `UPDATE analyses SET document = '[]', path_format = path_format + 100`,
	} {
		t.Run(name, func(t *testing.T) {
			s, url := testOpen(t)
			lab, pr := storetest.Lab(), testPGPullRequest(7)
			id, prID := testPGSave(t, s, lab), testPGSave(t, s, pr)
			packetsExec(t, pgtest.Conn(t, url), spoil)

			unknown := testPGReaders(s, t.Context(), "no-such-environment",
				model.PullRequest{RepoURL: "none", Number: 1}, prID+1000, prID+1000)
			for method, read := range unknown {
				if _, err := read(); !errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrUnreadable) {
					t.Errorf("unknown: %s: %v, want ErrNotFound", method, err)
				}
			}

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			for method, read := range testPGReaders(s, ctx, lab.Environment, *pr.PullRequest, id, prID) {
				if _, err := read(); !errors.Is(err, context.Canceled) || errors.Is(err, store.ErrUnreadable) {
					t.Errorf("canceled: %s: %v, want context.Canceled", method, err)
				}
			}

			s.Close()
			for method, read := range testPGReaders(s, t.Context(), lab.Environment, *pr.PullRequest, id, prID) {
				if _, err := read(); err == nil || errors.Is(err, store.ErrUnreadable) || errors.Is(err, store.ErrNotFound) {
					t.Errorf("closed: %s: %v, want another error", method, err)
				}
			}
		})
	}
}
