package postgres

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

// packetsMany has n workloads, each the source of two paths.
func packetsMany(t *testing.T, names []string) testutil.Listed {
	t.Helper()
	names = slices.Clone(names)
	slices.Sort(names)
	var paths []model.Path
	for i, name := range names {
		for _, port := range []uint16{80, 443} {
			p := testPGPath(name, names[(i+1)%len(names)], testPGPorts(model.ProtocolTCP, port, port))
			if (i+int(port))%3 == 0 {
				p.Verdict = model.Allow
			}
			paths = append(paths, p)
		}
	}
	return testPGAnalysis(t, names, paths)
}

func packetsNames(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("app-%03d", i)
	}
	return out
}

func packetsExec(t *testing.T, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

var packetsNothing = store.PathFilter{Verdicts: []model.Verdict{"none"}}

// The database's order and matching of keys give the pages the memory store gives.
func TestPacketsPagesEqualTheMemoryStore(t *testing.T) {
	// Byte order differs from that of a locale, and NUL is valid in a key.
	names := []string{"A", "B", "Z", "_", "a", "a\x00", "a\x00b", "a-b", "a_b", "aa", "b", "é", "ü", "ü2", `\x61`}
	names = append(names, packetsNames(30)...)
	a := packetsMany(t, names)
	s, _ := testOpen(t)
	plain := memory.New(time.Now)
	id := testPGSave(t, s, a)
	plainID, err := plain.SaveAnalysis(t.Context(), a.ToModel(t))
	if err != nil {
		t.Fatal(err)
	}

	r := rand.New(rand.NewPCG(9, 9)) //nolint:gosec // test data
	key := func() model.EndpointKey { return a.Endpoints[r.IntN(len(a.Endpoints))].Key }
	for i := range 300 {
		var f store.PathFilter
		switch r.IntN(7) {
		case 0:
			f.Source = key()
		case 1:
			f.Destination = key()
		case 2:
			f.Endpoint = key()
		case 3:
			f.Verdicts = []model.Verdict{model.Allow}
		case 4:
			f.SourceNamespaces = []string{"shop"}
		case 5:
			f = packetsNothing
		}
		p := store.Page{Limit: 1 + r.IntN(20)}
		if r.IntN(2) == 0 {
			p.After = a.Paths[r.IntN(len(a.Paths))].Key
		}
		want, err := plain.Paths(t.Context(), plainID, f, p)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.Paths(t.Context(), id, f, p)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if testPGJSON(t, got) != testPGJSON(t, want) {
			t.Fatalf("case %d, %s:\ngot  %s\nwant %s", i, testPGJSON(t, []any{f, p}), testPGJSON(t, got), testPGJSON(t, want))
		}
	}
}

func packetsWantDamaged(t *testing.T, what string, s *Store, id model.AnalysisID) {
	t.Helper()
	for _, f := range []store.PathFilter{{}, packetsNothing} {
		page, err := s.Paths(t.Context(), id, f, store.Page{})
		if !errors.Is(err, pathset.ErrDamaged) || errors.Is(err, store.ErrNotFound) || len(page.Paths) != 0 {
			t.Errorf("%s: Paths: %d paths, %v; want ErrDamaged and no rows", what, len(page.Paths), err)
		}
	}
	set, err := s.PathSet(t.Context(), id)
	if !errors.Is(err, pathset.ErrDamaged) || len(set.Packets) != 0 {
		t.Errorf("%s: PathSet: %d packets, %v; want ErrDamaged and none", what, len(set.Packets), err)
	}
}

// A row of another analysis with the same endpoints and row shapes, in place of
// an analysis's own, is refused, whether or not its dictionary is cached.
func TestPacketsOfAnotherAnalysisInTheTable(t *testing.T) {
	baseline := storetest.Lab()
	otherFingerprint := storetest.Lab()
	otherFingerprint.Fingerprint = model.Digest("sha256:" + strings.Repeat("b", 64))
	for i := range otherFingerprint.Paths {
		if otherFingerprint.Paths[i].Verdict == model.Allow {
			otherFingerprint.Paths[i].Verdict = model.Deny
		}
	}
	// Only the base differs.
	otherBase := storetest.Lab()
	otherBase.Base = 1

	for name, other := range map[string]testutil.Listed{"fingerprint": otherFingerprint, "base": otherBase} {
		for _, cached := range []bool{false, true} {
			what := fmt.Sprintf("another %s, cached %t", name, cached)
			s, url := testOpen(t)
			id, donor := testPGSave(t, s, baseline), testPGSave(t, s, other)
			if cached {
				testPGAllPaths(t, s, id)
			}
			conn := pgtest.Conn(t, url)
			packetsExec(t, conn, `UPDATE analysis_path_sets AS t SET body = d.body FROM analysis_path_sets AS d
				WHERE t.analysis_id = $1 AND d.analysis_id = $2 AND t.source = d.source
				AND t.source = (SELECT source FROM analysis_path_sets ORDER BY source LIMIT 1)`, int64(id), int64(donor))
			packetsWantDamaged(t, what, s, id)
			// The donor is untouched.
			testPGAllPaths(t, s, donor)
		}
	}
}

// A dictionary that is damaged or another analysis's is an error for every path
// read, and is read again once it is right.
func TestPacketsDamagedDictionaryIsNotRemembered(t *testing.T) {
	other := storetest.Lab()
	other.Fingerprint = model.Digest("sha256:" + strings.Repeat("b", 64))
	for name, spoil := range map[string]string{
		"altered": `UPDATE analyses SET path_dictionary = set_byte(path_dictionary, length(path_dictionary) / 2,
			get_byte(path_dictionary, length(path_dictionary) / 2) # 1) WHERE id = $1`,
		"truncated": `UPDATE analyses SET path_dictionary = substring(path_dictionary for 5) WHERE id = $1`,
		"another analysis's": `UPDATE analyses SET path_dictionary =
			(SELECT path_dictionary FROM analyses ORDER BY id DESC LIMIT 1) WHERE id = $1`,
	} {
		s, url := testOpen(t)
		id := testPGSave(t, s, storetest.Lab())
		testPGSave(t, s, other)
		conn := pgtest.Conn(t, url)
		var good []byte
		if err := conn.QueryRow(t.Context(), `SELECT path_dictionary FROM analyses WHERE id = $1`, int64(id)).Scan(&good); err != nil {
			t.Fatal(err)
		}
		packetsExec(t, conn, spoil, int64(id))
		packetsWantDamaged(t, name, s, id)
		packetsExec(t, conn, `UPDATE analyses SET path_dictionary = $2 WHERE id = $1`, int64(id), good)
		testPGWantPage(t, s, id, store.PathFilter{}, store.Page{}, storetest.Lab().Paths, false)
	}
}

// An analysis whose map is gone is expired while its record is left and not
// found once that is gone too, also when its dictionary is cached and the
// request needs no packet.
func TestPacketsGoneAnalysisIsNotFound(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	lab := storetest.Lab()
	id, failed := testPGSave(t, s, lab), testPGSave(t, s, storetest.Failed())
	testPGAllPaths(t, s, id)
	testPGAllPaths(t, s, failed)
	packetsExec(t, conn, `DELETE FROM analyses`)

	want := func(target error) {
		t.Helper()
		for name, c := range map[string]struct {
			id model.AnalysisID
			f  store.PathFilter
			p  store.Page
		}{
			"every path":             {id: id},
			"a source nobody has":    {id: id, f: store.PathFilter{Source: "k8s:apps/Deployment/none/none"}},
			"a namespace nobody has": {id: id, f: store.PathFilter{SourceNamespaces: []string{"none"}}},
			"past the last source":   {id: id, p: store.Page{After: model.PathKey{Source: "zzz"}}},
			"one with no packets":    {id: failed},
		} {
			if _, err := s.Paths(t.Context(), c.id, c.f, c.p); !errors.Is(err, target) || errors.Is(err, pathset.ErrDamaged) {
				t.Errorf("%s: %v, want %v", name, err, target)
			}
		}
		for _, gone := range []model.AnalysisID{id, failed} {
			if _, err := s.PathSet(t.Context(), gone); !errors.Is(err, target) {
				t.Errorf("PathSet(%d): %v, want %v", gone, err, target)
			}
		}
	}
	want(store.ErrMapExpired)
	packetsExec(t, conn, `DELETE FROM analysis_records`)
	want(store.ErrNotFound)
}

// packetsCountLoads puts a view in place of analyses that counts, and delays,
// every statement that reads a dictionary. It returns the count so far.
func packetsCountLoads(t *testing.T, conn *pgx.Conn, delay time.Duration) func() int {
	t.Helper()
	packetsExec(t, conn, `CREATE SEQUENCE loads`)
	packetsExec(t, conn, fmt.Sprintf(`CREATE FUNCTION counted(b bytea) RETURNS bytea LANGUAGE plpgsql STABLE AS
		$$ BEGIN PERFORM nextval('%s.loads'); PERFORM pg_sleep(%f); RETURN b; END $$`,
		packetsSchema(t, conn), delay.Seconds()))
	packetsExec(t, conn, `ALTER TABLE analyses RENAME TO analyses_real`)
	packetsExec(t, conn, `CREATE VIEW analyses AS SELECT id, environment, kind, status, fingerprint, pr_repo_url,
		pr_number, created_at, document, path_format, counted(path_dictionary) AS path_dictionary FROM analyses_real`)
	return func() int {
		var n int
		err := conn.QueryRow(t.Context(), `SELECT CASE WHEN is_called THEN last_value ELSE 0 END FROM loads`).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
}

func packetsSchema(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	var s string
	if err := conn.QueryRow(t.Context(), `SELECT current_schema()`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPacketsFiftyCallersReadTheDictionaryOnce(t *testing.T) {
	s, url := testOpen(t)
	id := testPGSave(t, s, storetest.Lab())
	loads := packetsCountLoads(t, pgtest.Conn(t, url), 300*time.Millisecond)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 50 {
		wg.Go(func() {
			<-start
			page, err := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{})
			if err != nil || len(page.Paths) != 9 {
				t.Errorf("Paths: %d paths, %v", len(page.Paths), err)
			}
		})
	}
	close(start)
	wg.Wait()
	if n := loads(); n != 1 {
		t.Errorf("the dictionary was read %d times, want 1", n)
	}
	testPGAllPaths(t, s, id)
	if n := loads(); n != 1 {
		t.Errorf("a later call read the dictionary again: %d reads", n)
	}
}

// packetsAwait waits until the database has started a load.
func packetsAwait(t *testing.T, loads func() int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); loads() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no dictionary read started")
		}
	}
}

func TestPacketsCanceledCallers(t *testing.T) {
	const delay = time.Second
	paths := func(ctx context.Context, s *Store, id model.AnalysisID) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := s.Paths(ctx, id, store.PathFilter{}, store.Page{})
			done <- err
		}()
		return done
	}

	t.Run("a canceled waiter returns at once", func(t *testing.T) {
		s, url := testOpen(t)
		id := testPGSave(t, s, storetest.Lab())
		loads := packetsCountLoads(t, pgtest.Conn(t, url), delay)
		first := paths(t.Context(), s, id)
		packetsAwait(t, loads)

		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		started := time.Now()
		err := <-paths(ctx, s, id)
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, store.ErrNotFound) {
			t.Errorf("waiter: %v, want the context's error", err)
		}
		if took := time.Since(started); took > delay/2 {
			t.Errorf("waiter returned after %v", took)
		}
		if err := <-first; err != nil {
			t.Errorf("loader: %v", err)
		}
	})

	t.Run("a canceled loader fails no one else", func(t *testing.T) {
		s, url := testOpen(t)
		id := testPGSave(t, s, storetest.Lab())
		loads := packetsCountLoads(t, pgtest.Conn(t, url), delay)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := paths(ctx, s, id)
		packetsAwait(t, loads)
		second := paths(t.Context(), s, id)
		time.Sleep(100 * time.Millisecond) // for the second call to start waiting
		cancel()
		if err := <-first; !errors.Is(err, context.Canceled) {
			t.Errorf("canceled loader: %v", err)
		}
		if err := <-second; err != nil {
			t.Errorf("the other caller: %v", err)
		}
	})
}

func TestPacketsRowsAreTheCallers(t *testing.T) {
	s, _ := testOpen(t)
	id := testPGSave(t, s, storetest.Lab())
	for range 2 {
		page := testPGAllPaths(t, s, id)
		testPGWantSame(t, "paths", page, storetest.Lab().Paths)
		for i := range page {
			page[i].Verdict = "changed"
			for j := range page[i].Reasons {
				page[i].Reasons[j] = model.ReasonAnalysisTimeout
			}
		}
		set, err := s.PathSet(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		clear(set.Dictionary)
		for _, p := range set.Packets {
			clear(p.Data)
		}
	}
}

func TestPacketsRefuseInvalidUTF8Keys(t *testing.T) {
	s, url := testOpen(t)
	a := storetest.Lab()
	bad := storetest.LabWeb + "\xff"
	a.Endpoints[3].Key = bad
	for i := range a.Paths {
		if a.Paths[i].Key.Source == storetest.LabWeb {
			a.Paths[i].Key.Source = bad
		}
		if a.Paths[i].Key.Destination == storetest.LabWeb {
			a.Paths[i].Key.Destination = bad
		}
	}
	if err := a.Validate(); err != nil {
		t.Fatalf("only the encoding should be wrong: %v", err)
	}
	if _, err := s.SaveAnalysis(t.Context(), a.ToModel(t)); err == nil {
		t.Error("SaveAnalysis: no error")
	}
	var rows int
	err := pgtest.Conn(t, url).QueryRow(t.Context(),
		`SELECT (SELECT count(*) FROM analyses) + (SELECT count(*) FROM analysis_path_sets)`).Scan(&rows)
	if err != nil || rows != 0 {
		t.Errorf("%d rows after the refused save, %v", rows, err)
	}
}
