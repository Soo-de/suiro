package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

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

func TestUnreadableRead(t *testing.T) {
	for name, damage := range map[string]string{
		"body an array":         `UPDATE read_bodies SET body = '[]'`,
		"body a string":         `UPDATE read_bodies SET body = '"x"'`,
		"body truncated":        `UPDATE read_bodies SET body = '{"objects":['`,
		"pull request a string": `UPDATE reads SET pull_request_info = '"x"'`,
	} {
		t.Run(name, func(t *testing.T) {
			s, url := testOpen(t)
			snap := testPGReadOf(t, model.ReadKey{Source: "shop/a", PullRequest: 7}, "rev", testPGBody, 1)
			testPGSaveReads(t, s, snap)
			packetsExec(t, pgtest.Conn(t, url), damage)

			_, err := s.Snapshot(t.Context(), snap.Key, snap.Digest)
			if !errors.Is(err, store.ErrUnreadable) || errors.Is(err, store.ErrNotFound) {
				t.Errorf("Snapshot: %v, want ErrUnreadable", err)
			}

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err = s.Snapshot(ctx, snap.Key, snap.Digest)
			if !errors.Is(err, context.Canceled) || errors.Is(err, store.ErrUnreadable) {
				t.Errorf("Snapshot with a done context: %v, want context.Canceled only", err)
			}
		})
	}
}

// Damage that PostgreSQL reports, on the touch or on the query, is
// ErrUnreadable; any other error of the database is not.
func TestSnapshotErrorsOfPostgreSQL(t *testing.T) {
	// Each makes fail_read() raise when Snapshot reaches it.
	places := map[string]string{
		"touch": `CREATE FUNCTION on_touch() RETURNS trigger LANGUAGE plpgsql
			AS $$ BEGIN PERFORM fail_read(OLD.body); RETURN NEW; END $$;
			CREATE TRIGGER on_touch BEFORE UPDATE ON read_bodies FOR EACH ROW EXECUTE FUNCTION on_touch()`,
		"query": `ALTER TABLE read_bodies RENAME TO stored_bodies;
			CREATE VIEW read_bodies AS SELECT digest, fail_read(body) AS body, last_used_at FROM stored_bodies`,
	}
	for place, arrange := range places {
		for code, unreadable := range map[string]bool{"XX001": true, "XX000": false} {
			t.Run(place+" "+code, func(t *testing.T) {
				url := pgtest.URL(t)
				clock := testClockAt(testT0)
				s := testPGOpenClock(t, url, clock.Now)
				snap := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev", testPGBody, 1)
				testPGSaveReads(t, s, snap)
				packetsExec(t, pgtest.Conn(t, url), `CREATE FUNCTION fail_read(body bytea) RETURNS bytea
					LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused' USING ERRCODE = '`+code+`'; END $$;`+arrange)
				// Late enough that the load records a use of the body.
				clock.Set(testT0.Add(2 * time.Hour))

				_, err := s.Snapshot(t.Context(), snap.Key, snap.Digest)
				if err == nil || errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrUnreadable) != unreadable {
					t.Errorf("Snapshot: %v; ErrUnreadable wanted: %t", err, unreadable)
				}
			})
		}
	}
}
