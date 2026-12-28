package postgres

// The sixth migration, what saves and loads record for retention, and the map
// that is gone, as the contract of retention states them.

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Soo-de/suiro/db/migrations"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// testClock is a store clock the test moves, in whole microseconds.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func testClockAt(at time.Time) *testClock { return &testClock{now: at} }

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
}

var testT0 = time.Date(2031, 1, 1, 12, 0, 0, 0, time.UTC)

// testInputRows is analysis_inputs as "<id> <source> <pull request> <digest>".
func testInputRows(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	return testPGStrings(t, conn, `SELECT analysis_id::text || ' ' || convert_from(source, 'UTF8') || ' ' ||
		pull_request::text || ' ' || convert_from(digest, 'UTF8') FROM analysis_inputs ORDER BY 1`)
}

// testUsed is last_used_at of the body of d.
func testUsed(t *testing.T, conn *pgx.Conn, d model.Digest) time.Time {
	t.Helper()
	var at time.Time
	if err := conn.QueryRow(t.Context(), `SELECT last_used_at FROM read_bodies WHERE digest = $1`,
		[]byte(d)).Scan(&at); err != nil {
		t.Fatalf("last_used_at of %s: %v", d, err)
	}
	return at.UTC()
}

func testWantUsed(t *testing.T, conn *pgx.Conn, d model.Digest, want time.Time, when string) {
	t.Helper()
	if got := testUsed(t, conn, d); !got.Equal(want) {
		t.Errorf("%s: last_used_at = %v, want %v", when, got, want)
	}
}

// A database of version 5 loses every stored result and keeps reads and
// bodies, which count as used at the upgrade; IDs go on.
func TestUpgradeFromVersionFive(t *testing.T) {
	url := pgtest.URL(t)
	set := fstest.MapFS{}
	for _, name := range []string{"0001_initial.sql", "0002_path_sets.sql", "0003_used_namespaces.sql",
		"0004_analysis_list.sql", "0005_events.sql"} {
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		set[name] = &fstest.MapFile{Data: data}
	}
	testPGOpenSet(t, url, set).Close()
	conn := pgtest.Conn(t, url)
	var last, event int64
	for range 3 {
		if err := conn.QueryRow(t.Context(), `INSERT INTO analyses
			(environment, kind, status, fingerprint, created_at, document, path_format, path_dictionary)
			VALUES ('lab', 'baseline', 'done', 'f', now(), '{}', 1, 'd') RETURNING id`).Scan(&last); err != nil {
			t.Fatal(err)
		}
		packetsExec(t, conn, `INSERT INTO analysis_path_sets VALUES ($1, 'a', 'body')`, last)
		packetsExec(t, conn, `INSERT INTO analysis_records (id, environment, kind, status, created_at, tool_version,
				compared, paths_allow, paths_deny, paths_placement, paths_unknown, new_findings)
			VALUES ($1, 'lab', 'baseline', 'done', now(), 't', false, 0, 0, 0, 0, 0)`, last)
		if err := conn.QueryRow(t.Context(), `INSERT INTO events (at, environment, kind, analysis_id, causes)
			VALUES (now(), 'lab', 'paths', $1, '[]') RETURNING id`, last).Scan(&event); err != nil {
			t.Fatal(err)
		}
		packetsExec(t, conn, `INSERT INTO event_path_sets VALUES ($1, 'a', 'body')`, event)
	}
	packetsExec(t, conn, `INSERT INTO events (at, environment, kind, source, after, causes)
		VALUES (now(), 'lab', 'source', 'shop/a', 'connected', '[]')`)
	packetsExec(t, conn, `INSERT INTO read_bodies VALUES ('digest-1', '{"objects":[],"problems":[]}')`)
	packetsExec(t, conn, `INSERT INTO reads (source, pull_request, revision, digest, contract_version,
			read_started_at, read_finished_at, last_complete_at)
		VALUES ('shop/a', 0, 'rev-1', 'digest-1', 1, '2020-01-01Z', '2020-01-02Z', '2020-01-03Z')`)
	rows := func() []string {
		return testPGStrings(t, conn, `SELECT r::text FROM reads r
			UNION ALL SELECT (b.digest, b.body)::text FROM read_bodies b ORDER BY 1`)
	}
	wantRows := rows()

	// The column's value at the upgrade is the database's now().
	now := func() time.Time {
		t.Helper()
		var at time.Time
		if err := conn.QueryRow(t.Context(), `SELECT clock_timestamp()`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	before := now()
	s := testPGOpenClock(t, url, time.Now)
	after := now()

	if got := testPGVersions(t, conn); !slices.Equal(got, []string{"1", "2", "3", "4", "5", "6"}) {
		t.Errorf("versions = %v, want [1 2 3 4 5 6]", got)
	}
	for _, table := range append(testEventTables(), "analysis_inputs") {
		if n := testPGCount(t, conn, table); n != 0 {
			t.Errorf("%d rows in %s, want none", n, table)
		}
	}
	if got := rows(); !slices.Equal(got, wantRows) {
		t.Errorf("reads and bodies = %v, were %v", got, wantRows)
	}
	if used := testUsed(t, conn, "digest-1"); used.Before(before) || used.After(after) {
		t.Errorf("last_used_at = %v, want the time of the upgrade, %v to %v", used, before, after)
	}
	if id := testPGSave(t, s, storetest.Lab()); int64(id) <= last {
		t.Errorf("new ID %d, want more than %d", id, last)
	}
}

func TestRetentionSchema(t *testing.T) {
	_, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	columns := testPGStrings(t, conn, `SELECT table_name || '.' || column_name || ' ' || data_type || ' ' ||
			is_nullable || ' ' || coalesce(column_default, '-')
		FROM information_schema.columns WHERE table_schema = current_schema()
			AND (table_name = 'analysis_inputs' OR column_name = 'last_used_at')
		ORDER BY table_name, ordinal_position`)
	want := []string{
		"analysis_inputs.analysis_id bigint NO -",
		"analysis_inputs.source bytea NO -",
		"analysis_inputs.pull_request bigint NO -",
		"analysis_inputs.digest bytea NO -",
		"read_bodies.last_used_at timestamp with time zone NO -",
	}
	if !slices.Equal(columns, want) {
		t.Errorf("columns = %q, want %q", columns, want)
	}
	index := testPGStrings(t, conn, `SELECT indexname::text FROM pg_indexes
		WHERE schemaname = current_schema() AND tablename IN ('analysis_inputs', 'read_bodies')
		ORDER BY indexname COLLATE "C"`)
	if want := []string{"analysis_inputs_digest", "analysis_inputs_pkey", "read_bodies_pkey"}; !slices.Equal(index, want) {
		t.Errorf("indexes = %v, want %v", index, want)
	}
	// Inputs go with their analysis, and no foreign key holds a body.
	keys := testPGStrings(t, conn, `SELECT confrelid::regclass::text || ' ' || confdeltype::text FROM pg_constraint
		WHERE conrelid = to_regclass('analysis_inputs') AND contype = 'f'`)
	if len(keys) != 1 || !strings.HasSuffix(keys[0], "analyses c") {
		t.Errorf("foreign keys = %v, want one to analyses that cascades", keys)
	}
}

func TestSaveAnalysisWritesItsInputs(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	a := storetest.Lab()
	a.Inputs = []model.SnapshotRef{
		{Key: model.ReadKey{Source: "aws"}, Digest: "d-aws"},
		{Key: model.ReadKey{Source: "shop/a"}, Revision: "r1", Digest: "d-a"},
		{Key: model.ReadKey{Source: "shop/a", PullRequest: 7}, Revision: "r2", Digest: "d-a"},
	}
	first := testPGSave(t, s, a)
	b := storetest.Lab()
	b.Inputs = []model.SnapshotRef{{Key: model.ReadKey{Source: "shop/b"}, Digest: "d-b"}}
	second := testPGSave(t, s, b)
	testPGSave(t, s, storetest.Lab())
	id := func(v model.AnalysisID) string { return testPGJSON(t, v) }
	want := []string{
		id(first) + " aws 0 d-aws", id(first) + " shop/a 0 d-a", id(first) + " shop/a 7 d-a",
		id(second) + " shop/b 0 d-b",
	}
	slices.Sort(want)
	got := testInputRows(t, conn)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("analysis_inputs = %v, want %v", got, want)
	}
	testPGWantSame(t, "Inputs", testPGRead(t, s, first).Inputs, a.Inputs)
}

func TestRefusedSaveLeavesNoInputs(t *testing.T) {
	for _, table := range []string{"analyses", "analysis_path_sets", "analysis_records", "analysis_inputs"} {
		t.Run(table, func(t *testing.T) {
			s, url := testOpen(t)
			conn := pgtest.Conn(t, url)
			packetsExec(t, conn, `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql
				AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
				CREATE TRIGGER refuse BEFORE INSERT ON `+table+` FOR EACH ROW EXECUTE FUNCTION refuse()`)
			a := storetest.Lab()
			a.Inputs = []model.SnapshotRef{{Key: model.ReadKey{Source: "shop/a"}, Digest: "d"}}
			testPGWantSaveError(t, s, a)
			for _, other := range []string{"analyses", "analysis_records", "analysis_inputs"} {
				if n := testPGCount(t, conn, other); n != 0 {
					t.Errorf("%d rows in %s after the refused save", n, other)
				}
			}
		})
	}
}

func TestBodyLastUsed(t *testing.T) {
	url := pgtest.URL(t)
	clock := testClockAt(testT0)
	s := testPGOpenClock(t, url, clock.Now)
	conn := pgtest.Conn(t, url)
	key, other := model.ReadKey{Source: "shop/a"}, model.ReadKey{Source: "shop/b"}
	snap := testPGReadOf(t, key, "rev", testPGBody, 0)
	d := snap.Digest
	testPGSaveReads(t, s, snap)
	testWantUsed(t, conn, d, testT0, "a save that adds a read")

	// The same content again only extends the read, whatever its revision.
	clock.Set(testT0.Add(48 * time.Hour))
	testPGSaveReads(t, s, testPGReadOf(t, key, "rev-2", testPGBody, 5))
	testWantUsed(t, conn, d, testT0.Add(48*time.Hour), "a save that only extends a read")

	moved := testT0.Add(72 * time.Hour)
	clock.Set(moved)
	// The same content under another key.
	same := snap
	same.Key = other
	testPGSaveReads(t, s, same)
	testWantUsed(t, conn, d, moved, "a save that adds a read of a stored body")
	testPGWantReadRows(t, url, 2, 1)

	for _, c := range []struct {
		after  time.Duration
		touch  bool
		reason string
	}{
		{time.Minute, false, "a load a minute later"},
		{time.Hour, false, "a load exactly an hour later"},
		{time.Hour + time.Microsecond, true, "a load over an hour later"},
	} {
		now := moved.Add(c.after)
		clock.Set(now)
		testPGSnapshot(t, s, key, d)
		want := moved
		if c.touch {
			want = now
		}
		testWantUsed(t, conn, d, want, c.reason)
	}
}

// The load's update is part of the call: its failure fails it.
func TestSnapshotFailsWhenTheTouchFails(t *testing.T) {
	url := pgtest.URL(t)
	clock := testClockAt(testT0)
	s := testPGOpenClock(t, url, clock.Now)
	snap := testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev", testPGBody, 0)
	testPGSaveReads(t, s, snap)
	packetsExec(t, pgtest.Conn(t, url), `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
		CREATE TRIGGER refuse BEFORE UPDATE ON read_bodies FOR EACH ROW EXECUTE FUNCTION refuse()`)
	clock.Set(testT0.Add(2 * time.Hour))
	if _, err := s.Snapshot(t.Context(), snap.Key, snap.Digest); err == nil || errors.Is(err, store.ErrNotFound) {
		t.Errorf("Snapshot: %v, want the update's error", err)
	}
}

// testWantGone calls every read of one analysis that needs its map.
func testWantGone(t *testing.T, s *Store, id model.AnalysisID, want error) {
	t.Helper()
	other := store.ErrMapExpired
	if errors.Is(want, store.ErrMapExpired) {
		other = store.ErrNotFound
	}
	check := func(call string, err error) {
		t.Helper()
		if !errors.Is(err, want) || errors.Is(err, other) {
			t.Errorf("%s(%d): %v, want %v", call, id, err, want)
		}
	}
	_, err := s.Analysis(t.Context(), id)
	check("Analysis", err)
	for name, c := range map[string]struct {
		f store.PathFilter
		p store.Page
	}{
		"Paths":                       {},
		"Paths with an empty filter":  {f: packetsNothing},
		"Paths of a source not there": {f: store.PathFilter{Source: "k8s:apps/Deployment/none/none"}},
		"Paths past the last":         {p: store.Page{After: model.PathKey{Source: "zzz"}}},
	} {
		page, err := s.Paths(t.Context(), id, c.f, c.p)
		check(name, err)
		if len(page.Paths) != 0 {
			t.Errorf("%s(%d): %d paths", name, id, len(page.Paths))
		}
	}
	set, err := s.PathSet(t.Context(), id)
	check("PathSet", err)
	if len(set.Packets) != 0 {
		t.Errorf("PathSet(%d): %d packets", id, len(set.Packets))
	}
}

func TestExpiredMap(t *testing.T) {
	for _, cached := range []bool{false, true} {
		s, url := testOpen(t)
		conn := pgtest.Conn(t, url)
		ids := []model.AnalysisID{testPGSave(t, s, storetest.Lab()), testPGSave(t, s, storetest.Failed())}
		kept := testPGSave(t, s, storetest.Lab())
		if cached {
			for _, id := range ids {
				testPGAllPaths(t, s, id)
			}
		}
		records := testPGList(t, s)
		packetsExec(t, conn, `DELETE FROM analyses WHERE id <> $1`, int64(kept))

		for _, id := range ids {
			testWantGone(t, s, id, store.ErrMapExpired)
		}
		testPGAllPaths(t, s, kept)
		testWantGone(t, s, kept+100, store.ErrNotFound)
		testWantGone(t, s, 0, store.ErrNotFound)
		testPGWantSame(t, "the list", testPGList(t, s), records)

		packetsExec(t, conn, `DELETE FROM analysis_records WHERE id = $1`, int64(ids[0]))
		testWantGone(t, s, ids[0], store.ErrNotFound)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err1 := s.Analysis(ctx, ids[1])
		_, err2 := s.Paths(ctx, ids[1], store.PathFilter{}, store.Page{})
		_, err3 := s.PathSet(ctx, ids[1])
		for _, err := range []error{err1, err2, err3} {
			if !errors.Is(err, context.Canceled) || errors.Is(err, store.ErrMapExpired) {
				t.Errorf("done context: %v, want context.Canceled", err)
			}
		}
	}
}

// The Latest methods read maps only.
func TestLatestSkipsExpiredMaps(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	older := testPGSave(t, s, storetest.Lab())
	testPGSave(t, s, storetest.Lab())
	testPGSave(t, s, testPGPullRequest(7))
	packetsExec(t, conn, `DELETE FROM analyses WHERE id <> $1`, int64(older))
	for name, read := range map[string]func() (model.Analysis, error){
		"LatestBaseline":        func() (model.Analysis, error) { return s.LatestBaseline(t.Context(), "lab") },
		"LatestBaselineAttempt": func() (model.Analysis, error) { return s.LatestBaselineAttempt(t.Context(), "lab") },
	} {
		if got, err := read(); err != nil || got.ID != older {
			t.Errorf("%s: %d, %v; want %d", name, got.ID, err, older)
		}
	}
	if _, err := s.LatestPullRequest(t.Context(), "lab", testPGRepo, 7); !errors.Is(err, store.ErrNotFound) ||
		errors.Is(err, store.ErrMapExpired) {
		t.Errorf("LatestPullRequest: %v, want ErrNotFound", err)
	}
	packetsExec(t, conn, `DELETE FROM analyses`)
	if _, err := s.LatestBaseline(t.Context(), "lab"); !errors.Is(err, store.ErrNotFound) ||
		errors.Is(err, store.ErrMapExpired) {
		t.Errorf("LatestBaseline: %v, want ErrNotFound", err)
	}
}

// Damage is never an expired map.
func TestDamagedMapIsNotExpired(t *testing.T) {
	for name, c := range map[string]struct {
		sql  string
		want error
	}{
		"a missing packet": {`DELETE FROM analysis_path_sets`, pathset.ErrDamaged},
		"unknown format":   {`UPDATE analyses SET path_format = path_format + 100`, pathset.ErrUnknownFormat},
	} {
		s, url := testOpen(t)
		id := testPGSave(t, s, storetest.Lab())
		packetsExec(t, pgtest.Conn(t, url), c.sql)
		_, err := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{})
		_, setErr := s.PathSet(t.Context(), id)
		for _, err := range []error{err, setErr} {
			if !errors.Is(err, c.want) || errors.Is(err, store.ErrMapExpired) || errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s: %v, want %v", name, err, c.want)
			}
		}
	}
}

// A save that commits while its ID is read is never seen as an expired map:
// the row and its record appear together.
func TestSaveUnderReadIsNeverExpired(t *testing.T) {
	s, _ := testOpen(t)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	next := testPGSave(t, s, storetest.Lab()) + 1
	a := storetest.Lab().ToModel(t)
	for range 40 {
		var wg sync.WaitGroup
		stop := make(chan struct{})
		for _, read := range []func(model.AnalysisID) error{
			func(id model.AnalysisID) error { _, err := s.Analysis(ctx, id); return err },
			func(id model.AnalysisID) error { _, err := s.Paths(ctx, id, packetsNothing, store.Page{}); return err },
			func(id model.AnalysisID) error { _, err := s.PathSet(ctx, id); return err },
		} {
			id := next
			wg.Go(func() {
				for {
					err := read(id)
					if err != nil && (!errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrMapExpired)) {
						t.Errorf("reading analysis %d while it is saved: %v", id, err)
						return
					}
					select {
					case <-stop:
						return
					default:
					}
				}
			})
		}
		id, err := s.SaveAnalysis(ctx, a)
		close(stop)
		wg.Wait()
		if err != nil || id != next {
			t.Fatalf("SaveAnalysis: %d, %v; want %d", id, err, next)
		}
		if t.Failed() {
			return
		}
		next++
	}
}
