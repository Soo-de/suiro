package postgres

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Soo-de/suiro/db/migrations"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/packed"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

func TestCacheKeepsTheLastFour(t *testing.T) {
	var c cache
	loads := map[model.AnalysisID]int{}
	get := func(id model.AnalysisID) {
		t.Helper()
		_, err := c.get(t.Context(), id, func() (*packed.Analysis, error) {
			loads[id]++
			return &packed.Analysis{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// Reading 1 again makes 2 the one that 5 pushes out.
	for _, id := range []model.AnalysisID{1, 2, 3, 4, 1, 5, 1, 2} {
		get(id)
	}
	if loads[1] != 1 || loads[2] != 2 {
		t.Errorf("loads = %v, want 1 once and 2 twice", loads)
	}
}

func TestCacheFailedAndCanceledLoads(t *testing.T) {
	var c cache
	started, release := make(chan struct{}), make(chan struct{})
	broken := errors.New("broken")
	var wg sync.WaitGroup
	wg.Go(func() {
		_, err := c.get(t.Context(), 1, func() (*packed.Analysis, error) {
			close(started)
			<-release
			return nil, broken
		})
		if !errors.Is(err, broken) {
			t.Errorf("first load: %v", err)
		}
	})
	<-started

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.get(canceled, 1, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled waiter: %v", err)
	}
	wg.Go(func() {
		a, err := c.get(t.Context(), 1, func() (*packed.Analysis, error) { return &packed.Analysis{}, nil })
		if a == nil || err != nil {
			t.Errorf("waiter of a failed load: %v", err)
		}
	})
	close(release)
	wg.Wait()
}

func TestCacheLoadsOnceForFiftyCallers(t *testing.T) {
	var c cache
	var wg sync.WaitGroup
	// Only one load runs at a time per ID, so the counter needs no lock.
	loads := 0
	for range 50 {
		wg.Go(func() {
			_, err := c.get(t.Context(), 1, func() (*packed.Analysis, error) {
				loads++
				time.Sleep(10 * time.Millisecond)
				return &packed.Analysis{}, nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if loads != 1 {
		t.Errorf("%d loads, want 1", loads)
	}
}

// The rows behind a cached dictionary are still checked on every read.
func TestRowsChangedUnderACachedDictionary(t *testing.T) {
	s, url := testOpen(t)
	id := testPGSave(t, s, storetest.Lab())
	testPGAllPaths(t, s, id)
	conn := pgtest.Conn(t, url)
	exec := func(sql string) {
		t.Helper()
		if _, err := conn.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	want := func(target error) {
		t.Helper()
		// The filter keeps nothing, so every packet is needed and none returns a row.
		f := store.PathFilter{Verdicts: []model.Verdict{"none"}}
		if _, err := s.Paths(t.Context(), id, f, store.Page{}); !errors.Is(err, target) {
			t.Errorf("Paths: %v, want %v", err, target)
		}
		if _, err := s.PathSet(t.Context(), id); !errors.Is(err, target) {
			t.Errorf("PathSet: %v, want %v", err, target)
		}
	}
	const last = `source = (SELECT source FROM analysis_path_sets ORDER BY source DESC LIMIT 1)`
	exec(`UPDATE analysis_path_sets SET body = set_byte(body, 3, get_byte(body, 3) # 1) WHERE ` + last)
	want(pathset.ErrDamaged)
	exec(`DELETE FROM analysis_path_sets WHERE ` + last)
	want(pathset.ErrDamaged)
	exec(`DELETE FROM analyses`)
	want(store.ErrMapExpired)
}

func TestFailedDictionaryIsReadAgain(t *testing.T) {
	s, url := testOpen(t)
	id := testPGSave(t, s, storetest.Lab())
	conn := pgtest.Conn(t, url)
	for _, format := range []int{2, pathset.Format} {
		if _, err := conn.Exec(t.Context(), `UPDATE analyses SET path_format = $1`, format); err != nil {
			t.Fatal(err)
		}
		_, err := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{})
		if format == pathset.Format && err != nil || format != pathset.Format && !errors.Is(err, pathset.ErrUnknownFormat) {
			t.Errorf("format %d: %v", format, err)
		}
	}
}

func TestUpgradeRemovesAnalyses(t *testing.T) {
	url := pgtest.URL(t)
	first, err := fs.ReadFile(migrations.FS, "0001_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	old, err := open(t.Context(), url, time.Now, fstest.MapFS{"0001_initial.sql": {Data: first}})
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	conn := pgtest.Conn(t, url)
	var before int64
	err = conn.QueryRow(t.Context(), `INSERT INTO analyses
		(environment, kind, status, fingerprint, created_at, document)
		VALUES ('lab', 'baseline', 'done', 'f', now(), '{}') RETURNING id`).Scan(&before)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(t.Context(), `INSERT INTO read_bodies VALUES ('d', '{}')`); err != nil {
		t.Fatal(err)
	}

	s := testPGOpenClock(t, url, time.Now)
	if _, err := s.Analysis(t.Context(), model.AnalysisID(before)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the old analysis: %v", err)
	}
	if after := testPGSave(t, s, storetest.Lab()); int64(after) <= before {
		t.Errorf("ID %d after %d", after, before)
	}
	var reads int
	if err := conn.QueryRow(t.Context(), `SELECT count(*) FROM read_bodies`).Scan(&reads); err != nil || reads != 1 {
		t.Errorf("%d read bodies, %v", reads, err)
	}
}

// The dictionary of an analysis with no sources, or without one of them, would
// otherwise answer with fewer rows and no error.
func TestForeignDictionaryIsRefusedAndReadAgain(t *testing.T) {
	lab := storetest.Lab()
	missing := lab.Paths[len(lab.Paths)-1].Key.Source
	fewer := storetest.Lab()
	fewer.Paths = slices.DeleteFunc(fewer.Paths, func(p model.Path) bool { return p.Key.Source == missing })
	fewer.Changes = slices.DeleteFunc(fewer.Changes, func(c model.Change) bool { return c.Key.Source == missing })

	// Its sources are the same, so only a packet tells it apart.
	twin := storetest.Lab()
	twin.Base++

	for name, c := range map[string]struct {
		donor testutil.Listed
		f     store.PathFilter
	}{
		"with the same sources": {donor: twin},
		"no sources":            {donor: storetest.Failed()},
		"lacking one source":    {donor: fewer, f: store.PathFilter{Source: missing}},
		"with one source more":  {donor: lab},
	} {
		s, url := testOpen(t)
		analysis := lab
		if name == "with one source more" {
			analysis = fewer
		}
		id, donor := testPGSave(t, s, analysis), testPGSave(t, s, c.donor)
		conn := pgtest.Conn(t, url)
		var good []byte
		err := conn.QueryRow(t.Context(), `SELECT path_dictionary FROM analyses WHERE id = $1`, int64(id)).Scan(&good)
		if err != nil {
			t.Fatal(err)
		}
		_, err = conn.Exec(t.Context(), `UPDATE analyses SET path_dictionary =
			(SELECT path_dictionary FROM analyses WHERE id = $2) WHERE id = $1`, int64(id), int64(donor))
		if err != nil {
			t.Fatal(err)
		}
		page, err := s.Paths(t.Context(), id, c.f, store.Page{})
		if !errors.Is(err, pathset.ErrDamaged) || len(page.Paths) != 0 {
			t.Errorf("%s: %d paths, %v; want ErrDamaged and no rows", name, len(page.Paths), err)
		}

		if _, err := conn.Exec(t.Context(), `UPDATE analyses SET path_dictionary = $2 WHERE id = $1`, int64(id), good); err != nil {
			t.Fatal(err)
		}
		page, err = s.Paths(t.Context(), id, c.f, store.Page{})
		if err != nil || len(page.Paths) == 0 {
			t.Errorf("%s: after the repair: %d paths, %v", name, len(page.Paths), err)
		}
	}
}
