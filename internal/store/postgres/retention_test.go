package postgres

// What DeleteExpired removes and what it never does. The expectations are the
// rule of the retention contract, written out here and checked with SQL.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

const testDay = 24 * time.Hour

var testKeep = Retention{Maps: 60 * testDay, Events: 400 * testDay}

// testFixture is a store on a fresh schema with a clock the test moves.
type testFixture struct {
	t     *testing.T
	s     *Store
	conn  *pgx.Conn
	clock *testClock
	url   string
}

func testRetentionFixture(t *testing.T) *testFixture {
	t.Helper()
	url := pgtest.URL(t)
	clock := testClockAt(testT0)
	return &testFixture{t: t, s: testPGOpenClock(t, url, clock.Now), conn: pgtest.Conn(t, url), clock: clock, url: url}
}

// testBaselineOf is a baseline of environment with status.
func testBaselineOf(environment string, status model.AnalysisStatus) testutil.Listed {
	a := storetest.Lab()
	if status == model.AnalysisFailed || status == model.AnalysisNoPreview {
		a = storetest.Failed()
	}
	a.Environment, a.Status = environment, status
	return a
}

// save stores n baselines at the clock's time and returns their IDs.
func (f *testFixture) save(environment string, status model.AnalysisStatus, n int) []int64 {
	f.t.Helper()
	ids := []int64{}
	for range n {
		ids = append(ids, int64(testPGSave(f.t, f.s, testBaselineOf(environment, status))))
	}
	return ids
}

func (f *testFixture) savePR(environment string, inputs ...model.SnapshotRef) int64 {
	f.t.Helper()
	a := testPGPullRequest(7)
	a.Environment = environment
	a.Inputs = append([]model.SnapshotRef{}, inputs...)
	return int64(testPGSave(f.t, f.s, a))
}

// states saves one state of every given source; a source left out is gone.
func (f *testFixture) states(environment string, states map[model.SourceID]model.SourceState) {
	f.t.Helper()
	var all []store.SourceStatus
	for _, source := range slices.Sorted(maps.Keys(states)) {
		all = append(all, store.SourceStatus{Source: source, State: states[source],
			Cause: model.Cause{Kind: model.CauseCollector, Subject: string(source)}})
	}
	if err := f.s.SaveSourceStates(f.t.Context(), environment, all); err != nil {
		f.t.Fatalf("SaveSourceStates: %v", err)
	}
}

// read saves a read of key whose content is named by content.
func (f *testFixture) read(key model.ReadKey, content string) model.Snapshot {
	f.t.Helper()
	s := testPGReadOf(f.t, key, "rev", `{"content":"`+content+`"}`, 0)
	testPGSaveReads(f.t, f.s, s)
	return s
}

func testRef(s model.Snapshot) model.SnapshotRef {
	return model.SnapshotRef{Key: s.Key, Revision: s.Revision, Digest: s.Digest}
}

// run deletes at the clock's time and checks the counts against the rows.
func (f *testFixture) run(keep Retention) Deleted {
	f.t.Helper()
	before := testCounts(f.t, f.conn)
	ctx, cancel := context.WithTimeout(f.t.Context(), 60*time.Second)
	defer cancel()
	got, err := f.s.DeleteExpired(ctx, keep)
	if err != nil {
		f.t.Fatalf("DeleteExpired: %v", err)
	}
	after := testCounts(f.t, f.conn)
	gone := Deleted{Maps: before.Maps - after.Maps, Records: before.Records - after.Records,
		SourceEvents: before.SourceEvents - after.SourceEvents, Bodies: before.Bodies - after.Bodies}
	if got != gone {
		f.t.Errorf("DeleteExpired = %+v, rows gone %+v", got, gone)
	}
	testWantWhole(f.t, f.conn)
	return got
}

// testCounts is the rows of each counted kind.
func testCounts(t *testing.T, conn *pgx.Conn) Deleted {
	t.Helper()
	var d Deleted
	err := conn.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM analyses), (SELECT count(*) FROM analysis_records),
		(SELECT count(*) FROM events WHERE kind = 'source'), (SELECT count(*) FROM read_bodies)`).
		Scan(&d.Maps, &d.Records, &d.SourceEvents, &d.Bodies)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	return d
}

// testWantWhole checks that no read lacks its body.
func testWantWhole(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	var n int
	if err := conn.QueryRow(t.Context(), `SELECT count(*) FROM reads r
		WHERE NOT EXISTS (SELECT 1 FROM read_bodies b WHERE b.digest = r.digest)`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d reads without their body, %v", n, err)
	}
}

func (f *testFixture) ids(sql string, args ...any) []int64 {
	f.t.Helper()
	rows, err := f.conn.Query(f.t.Context(), sql, args...)
	if err != nil {
		f.t.Fatalf("query: %v", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		f.t.Fatalf("query: %v", err)
	}
	return append([]int64{}, ids...)
}

func (f *testFixture) wantMaps(want ...[]int64) {
	f.t.Helper()
	f.wantIDs("maps", `SELECT id FROM analyses ORDER BY id`, want...)
}

func (f *testFixture) wantRecords(want ...[]int64) {
	f.t.Helper()
	f.wantIDs("records", `SELECT id FROM analysis_records ORDER BY id`, want...)
}

func (f *testFixture) wantIDs(what, sql string, want ...[]int64) {
	f.t.Helper()
	all := append([]int64{}, slices.Concat(want...)...)
	slices.Sort(all)
	if got := f.ids(sql); !slices.Equal(got, all) {
		f.t.Errorf("%s = %v, want %v", what, got, all)
	}
}

// bodies is the digests of the stored bodies, sorted.
func (f *testFixture) bodies() []string {
	f.t.Helper()
	return testPGStrings(f.t, f.conn, `SELECT convert_from(digest, 'UTF8') FROM read_bodies ORDER BY 1`)
}

func (f *testFixture) wantBodies(want ...model.Snapshot) {
	f.t.Helper()
	all := []string{}
	for _, s := range want {
		all = append(all, string(s.Digest))
	}
	slices.Sort(all)
	all = slices.Compact(all)
	if got := f.bodies(); !slices.Equal(got, all) {
		f.t.Errorf("bodies = %v, want %v", got, all)
	}
}

// sourceEvents is the source events as "environment source after".
func (f *testFixture) sourceEvents() []string {
	f.t.Helper()
	return testPGStrings(f.t, f.conn, `SELECT convert_from(environment, 'UTF8') || ' ' || convert_from(source, 'UTF8') ||
		' ' || coalesce(after, 'NULL') FROM events WHERE kind = 'source' ORDER BY id`)
}

// The map in force stays, however old, also behind many failed attempts.
func TestRetentionKeepsTheBaselineInForce(t *testing.T) {
	f := testRetentionFixture(t)
	f.save("lab", model.AnalysisDone, 3)
	done := f.save("lab", model.AnalysisDone, 9)
	force := f.save("lab", model.AnalysisPartial, 1)
	failed := f.save("lab", model.AnalysisFailed, 25)
	f.clock.Set(testT0.Add(5000 * testDay))
	f.run(testKeep)
	f.wantMaps(done, force, failed)
	got, err := f.s.LatestBaseline(t.Context(), "lab")
	if err != nil || int64(got.ID) != force[0] {
		t.Fatalf("LatestBaseline = %d, %v; want %d", got.ID, err, force[0])
	}
	testPGAllPaths(t, f.s, got.ID)
	if _, err := f.s.PathSet(t.Context(), got.ID); err != nil {
		t.Errorf("PathSet: %v", err)
	}
}

func TestRetentionKeepsTheNewestAttempt(t *testing.T) {
	for _, status := range []model.AnalysisStatus{model.AnalysisFailed, model.AnalysisNoPreview} {
		t.Run(string(status), func(t *testing.T) {
			f := testRetentionFixture(t)
			f.save("lab", model.AnalysisDone, 12)
			newest := f.save("lab", status, 70)
			f.clock.Set(testT0.Add(5000 * testDay))
			f.run(testKeep)
			got, err := f.s.LatestBaselineAttempt(t.Context(), "lab")
			if err != nil || int64(got.ID) != newest[len(newest)-1] {
				t.Errorf("LatestBaselineAttempt = %d, %v; want %d", got.ID, err, newest[len(newest)-1])
			}
		})
	}
}

// Nine, ten and eleven completed baselines, all old: the last ten stay.
func TestRetentionKeepsTheLastTenCompleted(t *testing.T) {
	for _, n := range []int{1, 9, 10, 11, 14} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			f := testRetentionFixture(t)
			failed := f.save("lab", model.AnalysisFailed, 2)
			var done []int64
			for i := range n {
				status := model.AnalysisDone
				if i%3 == 1 {
					status = model.AnalysisPartial
				}
				done = append(done, f.save("lab", status, 1)...)
			}
			f.clock.Set(testT0.Add(5000 * testDay))
			f.run(Retention{Maps: testDay})
			if n <= 10 {
				// The bound is the tenth-largest ID: with ten, only what is older
				// than the first completed one goes.
				if n == 10 {
					f.wantMaps(done)
				} else {
					f.wantMaps(failed, done)
				}
				return
			}
			f.wantMaps(done[n-10:])
		})
	}
}

// Failed and no-preview baselines below the bound go, those above it stay, and
// they do not count among the ten.
func TestRetentionBoundAmongOtherStatuses(t *testing.T) {
	f := testRetentionFixture(t)
	f.save("lab", model.AnalysisFailed, 1)
	f.save("lab", model.AnalysisNoPreview, 1)
	f.save("lab", model.AnalysisDone, 1)
	f.save("lab", model.AnalysisFailed, 1)
	f.save("lab", model.AnalysisNoPreview, 1)
	var above []int64
	for range 10 {
		above = append(above, f.save("lab", model.AnalysisDone, 1)...)
		above = append(above, f.save("lab", model.AnalysisFailed, 1)...)
		above = append(above, f.save("lab", model.AnalysisNoPreview, 1)...)
	}
	f.clock.Set(testT0.Add(5000 * testDay))
	got := f.run(Retention{Maps: testDay})
	f.wantMaps(above)
	if got.Maps != 5 {
		t.Errorf("Maps = %d, want 5", got.Maps)
	}
}

// A map goes only once the baseline that replaced it is older than Maps.
func TestRetentionMapCutoff(t *testing.T) {
	f := testRetentionFixture(t)
	first := f.save("lab", model.AnalysisDone, 1)
	replacedAt := testT0.Add(10 * testDay)
	f.clock.Set(replacedAt)
	second := f.save("lab", model.AnalysisDone, 1)
	f.clock.Set(replacedAt.Add(testDay))
	rest := f.save("lab", model.AnalysisDone, 9)

	// Just before and at the cutoff nothing has been replaced long enough,
	// although the first map is older than Maps.
	for _, after := range []time.Duration{-time.Microsecond, 0} {
		f.clock.Set(replacedAt.Add(testKeep.Maps + after))
		f.run(testKeep)
		f.wantMaps(first, second, rest)
	}
	f.clock.Set(replacedAt.Add(testKeep.Maps + time.Microsecond))
	f.run(testKeep)
	f.wantMaps(second, rest)
}

func TestRetentionYoungReplacedMapStays(t *testing.T) {
	f := testRetentionFixture(t)
	old := f.save("lab", model.AnalysisDone, 3)
	f.clock.Set(testT0.Add(100 * testDay))
	young := f.save("lab", model.AnalysisDone, 12)
	f.clock.Set(testT0.Add(120 * testDay))
	f.run(testKeep)
	// The third was replaced by a young one.
	f.wantMaps(old[2:], young)
}

// R is by ID among the old ones, also when the clock went back.
func TestRetentionClockSetBack(t *testing.T) {
	f := testRetentionFixture(t)
	f.clock.Set(testT0.Add(1000 * testDay))
	f.save("lab", model.AnalysisDone, 2)
	rest := f.save("lab", model.AnalysisDone, 2)
	f.clock.Set(testT0)
	old := f.save("lab", model.AnalysisDone, 1)
	f.clock.Set(testT0.Add(1000 * testDay))
	young := f.save("lab", model.AnalysisDone, 7)
	f.run(testKeep)
	// T is the third ID, R the fifth.
	f.wantMaps(rest, old, young)
}

// Each environment has its own bound, and pull request maps never go.
func TestRetentionPerEnvironmentAndPullRequests(t *testing.T) {
	f := testRetentionFixture(t)
	prs := []int64{f.savePR("lab"), f.savePR("only-prs")}
	a := f.save("lab", model.AnalysisDone, 12)
	nine := f.save("nine", model.AnalysisDone, 9)
	failing := f.save("failing", model.AnalysisFailed, 15)
	b := f.save("prod", model.AnalysisPartial, 11)
	prs = append(prs, f.savePR("lab"))
	f.clock.Set(testT0.Add(5000 * testDay))
	f.run(Retention{Maps: testDay})
	f.wantMaps(prs, a[2:], nine, failing, b[1:])
}

// The newest event of each source stays, a deregistered one included, per
// environment; older ones go once past the cutoff.
func TestRetentionKeepsTheNewestSourceEvent(t *testing.T) {
	f := testRetentionFixture(t)
	const ok, bad = model.SourceConnected, model.SourceAccessError
	f.states("lab", map[model.SourceID]model.SourceState{"a": ok, "b": ok, "c": ok})
	f.states("other", map[model.SourceID]model.SourceState{"a": ok})
	f.states("lab", map[model.SourceID]model.SourceState{"a": bad, "b": ok, "c": ok})
	f.states("lab", map[model.SourceID]model.SourceState{"a": ok, "c": ok}) // b deregistered
	f.clock.Set(testT0.Add(5000 * testDay))
	got := f.run(testKeep)
	want := []string{"lab c connected", "other a connected", "lab a connected", "lab b NULL"}
	events := f.sourceEvents()
	slices.Sort(events)
	slices.Sort(want)
	if !slices.Equal(events, want) || got.SourceEvents != 3 {
		t.Errorf("source events = %q (%d deleted), want %q and 3", events, got.SourceEvents, want)
	}
}

func TestRetentionSourceEventCutoff(t *testing.T) {
	f := testRetentionFixture(t)
	f.states("lab", map[model.SourceID]model.SourceState{"a": model.SourceConnected})
	f.clock.Set(testT0.Add(testDay))
	f.states("lab", map[model.SourceID]model.SourceState{"a": model.SourceReadError})
	for _, after := range []time.Duration{-time.Microsecond, 0} {
		f.clock.Set(testT0.Add(testKeep.Events + after))
		if got := f.run(testKeep); got.SourceEvents != 0 {
			t.Errorf("%v after the cutoff: %+v", after, got)
		}
	}
	f.clock.Set(testT0.Add(testKeep.Events + time.Microsecond))
	if got := f.run(testKeep); got.SourceEvents != 1 {
		t.Errorf("past the cutoff: %+v, want one source event", got)
	}
	if got := f.sourceEvents(); !slices.Equal(got, []string{"lab a read-error"}) {
		t.Errorf("events = %q", got)
	}
}

// A record stays while its map does; without one it goes past the cutoff, with
// its events.
func TestRetentionRecords(t *testing.T) {
	f := testRetentionFixture(t)
	var ids []int64
	var previous model.AnalysisID
	for range 2 {
		id := testPGSave(t, f.s, testEventAnalysis("lab", model.AnalysisDone,
			&model.Transition{From: previous, Verdicts: testEventSet(t, testEventVerdicts())}))
		ids, previous = append(ids, int64(id)), id
		f.clock.Set(testT0.Add(testDay))
	}
	events := func() []int64 { return f.ids(`SELECT DISTINCT analysis_id FROM events ORDER BY 1`) }

	f.clock.Set(testT0.Add(5000 * testDay))
	f.run(testKeep)
	f.wantRecords(ids) // both maps are kept

	packetsExec(t, f.conn, `DELETE FROM analyses`)
	for _, after := range []time.Duration{-time.Microsecond, 0} {
		f.clock.Set(testT0.Add(testKeep.Events + after))
		f.run(testKeep)
		f.wantRecords(ids)
	}
	f.clock.Set(testT0.Add(testKeep.Events + time.Microsecond))
	if got := f.run(testKeep); got.Records != 1 {
		t.Errorf("%+v, want one record", got)
	}
	f.wantRecords(ids[1:])
	if got := events(); !slices.Equal(got, ids[1:]) {
		t.Errorf("events of %v, want of %v", got, ids[1:])
	}
}

// Maps, records and the bodies the maps alone rested on go in one call.
func TestRetentionOneCallRemovesEverything(t *testing.T) {
	f := testRetentionFixture(t)
	key := model.ReadKey{Source: "shop/a"}
	v1 := f.read(key, "v1")
	v2 := f.read(key, "v2")
	a := testBaselineOf("lab", model.AnalysisDone)
	a.Inputs = []model.SnapshotRef{testRef(v1)}
	testPGSave(t, f.s, a)
	rest := f.save("lab", model.AnalysisDone, 10)
	f.clock.Set(testT0.Add(5000 * testDay))
	if got, want := f.run(testKeep), (Deleted{Maps: 1, Records: 1, Bodies: 1}); got != want {
		t.Errorf("DeleteExpired = %+v, want %+v", got, want)
	}
	f.wantMaps(rest)
	f.wantRecords(rest)
	f.wantBodies(v2)
	if got := f.run(testKeep); got != (Deleted{}) {
		t.Errorf("a second run deleted %+v", got)
	}
}

// A body stays while a stored analysis names it or it is a key's latest read.
func TestRetentionKeepsBodiesInUse(t *testing.T) {
	f := testRetentionFixture(t)
	a, pr, b := model.ReadKey{Source: "shop/a"}, model.ReadKey{Source: "shop/a", PullRequest: 3},
		model.ReadKey{Source: "shop/b"}
	named := f.read(a, "named-by-a-baseline")
	namedPR := f.read(a, "named-by-a-pull-request")
	namedFailed := f.read(a, "named-by-a-failed-one")
	unused := f.read(a, "unused")
	shared := f.read(a, "latest-of-b")
	latest := f.read(a, "latest-of-a")
	prOld := f.read(pr, "old-of-the-pr")
	prLatest := f.read(pr, "latest-of-the-pr")
	// The latest read of b has the content an earlier read of a had.
	ofB := shared
	ofB.Key = b
	testPGSaveReads(t, f.s, ofB)

	base := testBaselineOf("lab", model.AnalysisDone)
	base.Inputs = []model.SnapshotRef{testRef(named)}
	testPGSave(t, f.s, base)
	f.savePR("lab", testRef(namedPR))
	failed := testBaselineOf("lab", model.AnalysisFailed)
	failed.Inputs = []model.SnapshotRef{testRef(namedFailed)}
	testPGSave(t, f.s, failed)

	f.clock.Set(testT0.Add(5000 * testDay))
	if got := f.run(testKeep); got.Bodies != 2 {
		t.Errorf("Bodies = %d, want 2", got.Bodies)
	}
	f.wantBodies(named, namedPR, namedFailed, latest, shared, prLatest)
	for _, s := range []model.Snapshot{named, namedPR, namedFailed, latest, shared, ofB, prLatest} {
		testPGSnapshot(t, f.s, s.Key, s.Digest)
	}
	for _, s := range []model.Snapshot{unused, prOld} {
		if _, err := f.s.Snapshot(t.Context(), s.Key, s.Digest); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Snapshot of a deleted body: %v", err)
		}
	}
	var reads int
	if err := f.conn.QueryRow(t.Context(), `SELECT count(*) FROM reads`).Scan(&reads); err != nil || reads != 7 {
		t.Errorf("%d reads, %v; want 7", reads, err)
	}
}

// The latest read is the last one saved, whatever its read times.
func TestRetentionLatestReadIsTheLastSaved(t *testing.T) {
	f := testRetentionFixture(t)
	key := model.ReadKey{Source: "shop/a"}
	newer := testPGReadOf(t, key, "rev", `{"n":1}`, 30)
	older := testPGReadOf(t, key, "rev", `{"n":2}`, 10)
	testPGSaveReads(t, f.s, newer, older)
	f.clock.Set(testT0.Add(5000 * testDay))
	f.run(testKeep)
	f.wantBodies(older)
}

// A body saved or loaded less than a day ago stays.
func TestRetentionBodyGrace(t *testing.T) {
	for _, loaded := range []bool{false, true} {
		t.Run(fmt.Sprintf("loaded %t", loaded), func(t *testing.T) {
			f := testRetentionFixture(t)
			key := model.ReadKey{Source: "shop/a"}
			v1 := f.read(key, "v1")
			v2 := f.read(key, "v2")
			used := testT0
			if loaded {
				used = testT0.Add(100 * testDay)
				f.clock.Set(used)
				testPGSnapshot(t, f.s, key, v1.Digest)
			}
			for _, after := range []time.Duration{23 * time.Hour, 24 * time.Hour} {
				f.clock.Set(used.Add(after))
				f.run(testKeep)
				// v2 was saved and never loaded, and is the latest.
				f.wantBodies(v1, v2)
			}
			f.clock.Set(used.Add(24*time.Hour + time.Microsecond))
			if got := f.run(testKeep); got.Bodies != 1 {
				t.Errorf("Bodies = %d, want 1", got.Bodies)
			}
			f.wantBodies(v2)
		})
	}
}

// testRich has something to expire of every kind.
func testRich(f *testFixture) {
	f.t.Helper()
	key := model.ReadKey{Source: "shop/a"}
	f.read(key, "v1")
	f.read(key, "v2")
	f.states("lab", map[model.SourceID]model.SourceState{"a": model.SourceConnected})
	f.states("lab", map[model.SourceID]model.SourceState{"a": model.SourceReadError})
	var previous model.AnalysisID
	for range 13 {
		previous = testPGSave(f.t, f.s, testEventAnalysis("lab", model.AnalysisDone,
			&model.Transition{From: previous, Verdicts: testEventSet(f.t, testEventVerdicts())}))
	}
	// One record already without its map.
	packetsExec(f.t, f.conn, `DELETE FROM analyses WHERE id = (SELECT min(id) FROM analyses)`)
	f.clock.Set(testT0.Add(5000 * testDay))
}

func TestRetentionZeroKeeps(t *testing.T) {
	for name, c := range map[string]struct {
		keep Retention
		want Deleted
	}{
		"both zero": {Retention{}, Deleted{}},
		// Twelve maps: two go; the record without a map stays.
		"events zero": {Retention{Maps: testKeep.Maps}, Deleted{Maps: 2, Bodies: 1}},
		"maps zero":   {Retention{Events: testKeep.Events}, Deleted{Records: 1, SourceEvents: 1}},
		"neither":     {testKeep, Deleted{Maps: 2, Records: 3, SourceEvents: 1, Bodies: 1}},
	} {
		t.Run(name, func(t *testing.T) {
			f := testRetentionFixture(t)
			testRich(f)
			var events int
			count := func() int {
				if err := f.conn.QueryRow(t.Context(), `SELECT count(*) FROM events`).Scan(&events); err != nil {
					t.Fatal(err)
				}
				return events
			}
			before := count()
			if got := f.run(c.keep); got != c.want {
				t.Errorf("DeleteExpired = %+v, want %+v", got, c.want)
			}
			if c.keep.Events == 0 && count() != before {
				t.Errorf("%d events, were %d", events, before)
			}
		})
	}
}

// Every kind over more than one batch.
func TestRetentionSeveralBatches(t *testing.T) {
	const n = 130
	f := testRetentionFixture(t)
	key := model.ReadKey{Source: "shop/a"}
	var last model.Snapshot
	for i := range n + 1 {
		last = f.read(key, strconv.Itoa(i))
		state := model.SourceConnected
		if i%2 == 1 {
			state = model.SourceReadError
		}
		f.states("lab", map[model.SourceID]model.SourceState{"a": state})
	}
	ids := f.save("lab", model.AnalysisDone, n+10)
	f.clock.Set(testT0.Add(5000 * testDay))
	if got, want := f.run(testKeep), (Deleted{Maps: n, Records: n, SourceEvents: n, Bodies: n}); got != want {
		t.Errorf("DeleteExpired = %+v, want %+v", got, want)
	}
	f.wantMaps(ids[n:])
	f.wantRecords(ids[n:])
	f.wantBodies(last)
}

// testRefuseDelete makes the database refuse to delete the rows of table for
// which when holds.
func testRefuseDelete(f *testFixture, table, when string) {
	f.t.Helper()
	packetsExec(f.t, f.conn, `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$`)
	packetsExec(f.t, f.conn, `CREATE TRIGGER refuse BEFORE DELETE ON `+table+` FOR EACH ROW WHEN (`+when+`)
		EXECUTE FUNCTION refuse()`)
}

func TestRetentionFailureInALaterBatch(t *testing.T) {
	for name, c := range map[string]struct {
		table         string
		maps, records int64
	}{
		"maps":    {"analyses", 50, 0},
		"records": {"analysis_records", 130, 50},
	} {
		t.Run(name, func(t *testing.T) {
			f := testRetentionFixture(t)
			ids := f.save("lab", model.AnalysisDone, 140)
			testRefuseDelete(f, c.table, fmt.Sprintf("OLD.id = %d", ids[70]))
			f.clock.Set(testT0.Add(5000 * testDay))
			got, err := f.s.DeleteExpired(t.Context(), testKeep)
			if err == nil {
				t.Fatal("DeleteExpired: no error")
			}
			if got.Maps != c.maps || got.Records != c.records {
				t.Errorf("DeleteExpired = %+v, want %d maps and %d records", got, c.maps, c.records)
			}
			f.wantMaps(ids[c.maps:])
			f.wantRecords(ids[c.records:])
		})
	}
}

func TestRetentionDoneContext(t *testing.T) {
	f := testRetentionFixture(t)
	testRich(f)
	before := testDump(t, f.conn)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, cancel2 := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel2()
	for _, c := range []struct {
		ctx  context.Context
		want error
	}{{canceled, context.Canceled}, {expired, context.DeadlineExceeded}} {
		got, err := f.s.DeleteExpired(c.ctx, testKeep)
		if !errors.Is(err, c.want) || got != (Deleted{}) {
			t.Errorf("DeleteExpired = %+v, %v; want nothing and %v", got, err, c.want)
		}
	}
	testWantSubset(t, before, testDump(t, f.conn), true)
}

// testDump is every row of every table retention touches, as text; the column
// it may rewrite is left out.
func testDump(t *testing.T, conn *pgx.Conn) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, table := range []string{"analyses", "analysis_path_sets", "analysis_inputs", "analysis_records",
		"events", "event_path_sets", "reads"} {
		out[table] = testPGStrings(t, conn, `SELECT r::text FROM `+table+` r ORDER BY 1`)
	}
	out["read_bodies"] = testPGStrings(t, conn, `SELECT (b.digest, b.body)::text FROM read_bodies b ORDER BY 1`)
	return out
}

// testWantSubset checks that no row appeared or changed; with equal, that none
// went either.
func testWantSubset(t *testing.T, before, after map[string][]string, equal bool) {
	t.Helper()
	for table, rows := range after {
		had := map[string]bool{}
		for _, row := range before[table] {
			had[row] = true
		}
		for _, row := range rows {
			if !had[row] {
				t.Errorf("%s: a row was added or rewritten: %.200s", table, row)
				return
			}
		}
		if equal && len(rows) != len(before[table]) {
			t.Errorf("%s: %d rows, were %d", table, len(rows), len(before[table]))
		}
	}
}

// The property: on random histories what remains is what the rule says.

type testModelRef struct {
	key    model.ReadKey
	digest model.Digest
}

type testModelAnalysis struct {
	environment string
	kind        model.AnalysisKind
	status      model.AnalysisStatus
	at          time.Time
	inputs      []testModelRef
}

// testModel is what the test knows it saved.
type testModel struct {
	analyses map[int64]testModelAnalysis // maps
	records  map[int64]time.Time
	reads    []testModelRef // in the order saved
	used     map[model.Digest]time.Time
}

// testModelEvent is one row of events, as far as the rule asks.
type testModelEvent struct {
	ID          int64
	At          time.Time
	Environment string
	Kind        string
	Source      string
	AnalysisID  int64
}

func testModelEvents(t *testing.T, conn *pgx.Conn) []testModelEvent {
	t.Helper()
	rows, err := conn.Query(t.Context(), `SELECT id, at, convert_from(environment, 'UTF8'), kind,
		coalesce(convert_from(source, 'UTF8'), ''), coalesce(analysis_id, 0) FROM events ORDER BY id`)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[testModelEvent])
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	return events
}

// expire applies the rule at now to m and to events, and returns the events
// that stay and what was deleted.
func (m *testModel) expire(now time.Time, keep Retention, events []testModelEvent) ([]int64, Deleted) {
	var deleted Deleted
	if keep.Maps > 0 {
		completed := map[string][]int64{}
		for id, a := range m.analyses {
			if a.kind == model.AnalysisBaseline &&
				(a.status == model.AnalysisDone || a.status == model.AnalysisPartial) {
				completed[a.environment] = append(completed[a.environment], id)
			}
		}
		for environment, c := range completed {
			slices.Sort(c)
			var r int64 // the largest old one
			for _, id := range c {
				if m.analyses[id].at.Before(now.Add(-keep.Maps)) {
					r = id
				}
			}
			if len(c) < 10 || r == 0 {
				continue
			}
			bound := min(r, c[len(c)-10])
			for id, a := range m.analyses {
				if a.environment == environment && a.kind == model.AnalysisBaseline && id < bound {
					delete(m.analyses, id)
					deleted.Maps++
				}
			}
		}
	}
	if keep.Events > 0 {
		for id, at := range m.records {
			if _, mapped := m.analyses[id]; !mapped && at.Before(now.Add(-keep.Events)) {
				delete(m.records, id)
				deleted.Records++
			}
		}
	}
	newest := map[[2]string]int64{}
	for _, e := range events {
		if e.Kind == "source" {
			k := [2]string{e.Environment, e.Source}
			newest[k] = max(newest[k], e.ID)
		}
	}
	stay := []int64{}
	for _, e := range events {
		if e.Kind == "source" {
			if keep.Events > 0 && e.At.Before(now.Add(-keep.Events)) && newest[[2]string{e.Environment, e.Source}] > e.ID {
				deleted.SourceEvents++
				continue
			}
		} else if _, ok := m.records[e.AnalysisID]; !ok {
			continue
		}
		stay = append(stay, e.ID)
	}
	if keep.Maps > 0 {
		named := map[model.Digest]bool{}
		for _, a := range m.analyses {
			for _, ref := range a.inputs {
				named[ref.digest] = true
			}
		}
		latest := map[model.ReadKey]model.Digest{}
		for _, r := range m.reads {
			latest[r.key] = r.digest
		}
		for _, d := range latest {
			named[d] = true
		}
		for d, used := range m.used {
			if !named[d] && used.Before(now.Add(-24*time.Hour)) {
				delete(m.used, d)
				deleted.Bodies++
			}
		}
		m.reads = slices.DeleteFunc(m.reads, func(r testModelRef) bool { _, ok := m.used[r.digest]; return !ok })
	}
	return stay, deleted
}

// testWantModel compares every table with m.
func testWantModel(f *testFixture, m *testModel, events []int64) {
	t := f.t
	t.Helper()
	ids := slices.Sorted(maps.Keys(m.analyses))
	f.wantMaps(ids)
	f.wantRecords(slices.Collect(maps.Keys(m.records)))
	f.wantIDs("events", `SELECT id FROM events ORDER BY id`, events)

	var inputs []string
	withPackets := []int64{}
	for id, a := range m.analyses {
		for _, ref := range a.inputs {
			inputs = append(inputs, fmt.Sprintf("%d %s %d %s", id, ref.key.Source, ref.key.PullRequest, ref.digest))
		}
		if a.status == model.AnalysisDone || a.status == model.AnalysisPartial {
			withPackets = append(withPackets, id)
		}
	}
	slices.Sort(inputs)
	got := testInputRows(t, f.conn)
	slices.Sort(got)
	if !slices.Equal(got, inputs) {
		t.Errorf("analysis_inputs = %v, want %v", got, inputs)
	}
	f.wantIDs("maps with packets", `SELECT DISTINCT analysis_id FROM analysis_path_sets ORDER BY 1`, withPackets)

	var reads []string
	for _, r := range m.reads {
		reads = append(reads, fmt.Sprintf("%s %d %s", r.key.Source, r.key.PullRequest, r.digest))
	}
	gotReads := testPGStrings(t, f.conn, `SELECT convert_from(source, 'UTF8') || ' ' || pull_request::text || ' ' ||
		convert_from(digest, 'UTF8') FROM reads ORDER BY id`)
	if !slices.Equal(gotReads, reads) {
		t.Errorf("reads = %v, want %v", gotReads, reads)
	}
	bodies := []string{}
	for d := range m.used {
		bodies = append(bodies, string(d))
	}
	slices.Sort(bodies)
	if got := f.bodies(); !slices.Equal(got, bodies) {
		t.Errorf("bodies = %v, want %v", got, bodies)
		return
	}
	for d, used := range m.used {
		testWantUsed(t, f.conn, d, used, "last use")
	}
}

// load loads a read and notes its use in m.
func (m *testModel) load(f *testFixture, ref testModelRef) {
	f.t.Helper()
	testPGSnapshot(f.t, f.s, ref.key, ref.digest)
	if now := f.clock.Now(); m.used[ref.digest].Before(now.Add(-time.Hour)) {
		m.used[ref.digest] = now
	}
}

// testRandomStep saves or loads one thing after moving the clock on.
func testRandomStep(f *testFixture, m *testModel, r *rand.Rand, contents []model.Snapshot) {
	t := f.t
	t.Helper()
	steps := []time.Duration{0, time.Minute, 2 * time.Hour, testDay, 5 * testDay, 20 * testDay}
	f.clock.Set(f.clock.Now().Add(steps[r.IntN(len(steps))]))
	now := f.clock.Now()
	environment := []string{"lab", "lab", "lab", "prod", "test"}[r.IntN(5)]
	switch n := r.IntN(10); {
	case n < 5:
		status := []model.AnalysisStatus{model.AnalysisDone, model.AnalysisDone, model.AnalysisDone,
			model.AnalysisPartial, model.AnalysisFailed, model.AnalysisNoPreview}[r.IntN(6)]
		a := testBaselineOf(environment, status)
		if n == 4 {
			a = testPGPullRequest(7)
			a.Environment = environment
			status = a.Status
		}
		a.Inputs = []model.SnapshotRef{}
		var refs []testModelRef
		if len(m.reads) > 0 {
			taken := map[model.ReadKey]bool{}
			for range r.IntN(3) {
				ref := m.reads[r.IntN(len(m.reads))]
				if !taken[ref.key] {
					taken[ref.key] = true
					refs = append(refs, ref)
				}
			}
		}
		slices.SortFunc(refs, func(a, b testModelRef) int {
			if c := strings.Compare(string(a.key.Source), string(b.key.Source)); c != 0 {
				return c
			}
			return a.key.PullRequest - b.key.PullRequest
		})
		for _, ref := range refs {
			a.Inputs = append(a.Inputs, model.SnapshotRef{Key: ref.key, Digest: ref.digest})
		}
		if status == model.AnalysisDone && n != 4 && r.IntN(2) == 0 {
			a.Transition = &model.Transition{Verdicts: testEventSet(t, testEventVerdicts())}
		}
		id := int64(testPGSave(t, f.s, a))
		m.analyses[id] = testModelAnalysis{environment: environment, kind: a.Kind, status: a.Status, at: now,
			inputs: refs}
		m.records[id] = now
	case n < 7:
		keys := []model.ReadKey{{Source: "shop/a"}, {Source: "shop/a", PullRequest: 1}, {Source: "shop/b"}}
		s := contents[r.IntN(len(contents))]
		s.Key = keys[r.IntN(len(keys))]
		if s.Key.PullRequest != 0 {
			s.PullRequest = &model.PullRequest{RepoURL: testPGRepo, Number: 1, MergeSHA: "m", TargetBranch: "main"}
		}
		testPGSaveReads(t, f.s, s)
		last := model.Digest("")
		for _, read := range m.reads {
			if read.key == s.Key {
				last = read.digest
			}
		}
		if last != s.Digest {
			m.reads = append(m.reads, testModelRef{s.Key, s.Digest})
			m.used[s.Digest] = now
		}
	case n < 8:
		if len(m.reads) > 0 {
			m.load(f, m.reads[r.IntN(len(m.reads))])
		}
	default:
		states := map[model.SourceID]model.SourceState{}
		for _, source := range []model.SourceID{"x", "y"} {
			if r.IntN(4) != 0 {
				states[source] = []model.SourceState{model.SourceConnected, model.SourceReadError}[r.IntN(2)]
			}
		}
		f.states(environment, states)
	}
}

func TestRetentionProperty(t *testing.T) {
	var total Deleted
	for seed := range uint64(10) {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 17)) //nolint:gosec // test data
			f := testRetentionFixture(t)
			m := &testModel{analyses: map[int64]testModelAnalysis{}, records: map[int64]time.Time{},
				used: map[model.Digest]time.Time{}}
			var contents []model.Snapshot
			for i := range 7 {
				contents = append(contents, testPGReadOf(t, model.ReadKey{Source: "shop/a"}, "rev",
					`{"n":`+strconv.Itoa(i)+`}`, 0))
			}
			for round := range 6 {
				for range 30 {
					testRandomStep(f, m, r, contents)
				}
				keep := Retention{
					Maps:   []time.Duration{0, testDay, 30 * testDay, 60 * testDay}[r.IntN(4)],
					Events: []time.Duration{0, 40 * testDay, 200 * testDay, 400 * testDay}[r.IntN(4)],
				}
				now := f.clock.Now().Add([]time.Duration{0, testDay, 30 * testDay, 100 * testDay}[r.IntN(4)])
				// Now and then exactly at, or just past, a map's cutoff.
				ids := slices.Sorted(maps.Keys(m.analyses))
				if len(ids) > 0 && keep.Maps > 0 && r.IntN(3) == 0 {
					at := m.analyses[ids[r.IntN(len(ids))]].at.Add(keep.Maps + time.Duration(r.IntN(2))*time.Microsecond)
					if at.After(now) {
						now = at
					}
				}
				f.clock.Set(now)

				before := testDump(t, f.conn)
				events, want := m.expire(now, keep, testModelEvents(t, f.conn))
				got := f.run(keep)
				if got != want {
					t.Errorf("DeleteExpired = %+v, want %+v", got, want)
				}
				testWantSubset(t, before, testDump(t, f.conn), false)
				testWantModel(f, m, events)
				// Every kept map can still load what it rests on.
				for _, id := range slices.Sorted(maps.Keys(m.analyses)) {
					for _, ref := range m.analyses[id].inputs {
						m.load(f, ref)
					}
				}
				total.Maps += got.Maps
				total.Records += got.Records
				total.SourceEvents += got.SourceEvents
				total.Bodies += got.Bodies
				if t.Failed() {
					t.Fatalf("seed %d, round %d, keep %+v, now %v", seed, round, keep, now)
				}
			}
		})
	}
	if !t.Failed() && (total.Maps == 0 || total.Records == 0 || total.SourceEvents == 0 || total.Bodies == 0) {
		t.Errorf("setup: the histories delete %+v, want some of every kind", total)
	}
}

// Walking back after deletes.

// testLongHistory saves n successful maps of one environment a day apart, with
// failed records between them, as testEventHistory does.
func testLongHistory(f *testFixture, r *rand.Rand, environment string, n int) []testEventSaved {
	t := f.t
	t.Helper()
	var saved []testEventSaved
	var m testEventMap
	for len(saved) < n {
		var from model.AnalysisID
		if len(saved) > 0 {
			from = saved[len(saved)-1].id
		}
		if r.IntN(6) == 0 {
			testPGSave(t, f.s, testEventAnalysis(environment, model.AnalysisFailed, &model.Transition{From: from}))
			continue
		}
		f.clock.Set(testT0.Add(time.Duration(len(saved)) * testDay))
		if len(saved) == 0 || r.IntN(8) != 0 {
			m = testEventNextMap(r, m)
		}
		a := m.analysis(t, environment)
		a.Transition = &model.Transition{From: from}
		if from != 0 {
			got, err := core.VerdictChanges(context.Background(), saved[len(saved)-1].raw, a)
			if err != nil {
				t.Fatalf("VerdictChanges: %v", err)
			}
			a.Transition.Added, a.Transition.Verdicts = got.Added, got.Verdicts
		}
		id, err := f.s.SaveAnalysis(t.Context(), a)
		if err != nil {
			t.Fatalf("SaveAnalysis: %v", err)
		}
		a.ID, a.Transition = id, nil
		saved = append(saved, testEventSaved{id: id, m: m, raw: a})
	}
	return saved
}

// testWalkToTheGap walks back from the last map while records are there and
// returns the index of the earliest map whose verdicts it checked.
func testWalkToTheGap(t *testing.T, conn *pgx.Conn, saved []testEventSaved) int {
	t.Helper()
	ports := []int{0, 65535}
	for _, step := range saved {
		for _, p := range step.m.paths {
			ports = append(ports, int(p.Key.Ports.From), int(p.Key.Ports.To))
		}
	}
	slices.Sort(ports)
	ports = slices.Compact(ports)
	var pairs []testEventPair
	verdicts := map[testEventPair]map[int]model.Verdict{}
	for _, source := range testEventNames {
		for _, destination := range testEventNames {
			for _, protocol := range []model.Protocol{model.ProtocolTCP, model.ProtocolUDP} {
				k := testEventPair{testPGKey(source), testPGKey(destination), protocol}
				pairs = append(pairs, k)
				verdicts[k] = map[int]model.Verdict{}
				for _, port := range ports {
					verdicts[k][port] = saved[len(saved)-1].m.verdict(k, port)
				}
			}
		}
	}
	i := len(saved) - 1
	for ; i > 0; i-- {
		id := saved[i].id
		var records int
		if err := conn.QueryRow(t.Context(), `SELECT count(*) FROM analysis_records WHERE id = $1`,
			int64(id)).Scan(&records); err != nil {
			t.Fatal(err)
		}
		if records == 0 {
			break
		}
		for _, e := range testEventRows(t, conn, `WHERE kind = 'paths' AND analysis_id = $1`, int64(id)) {
			if e.Added == nil {
				t.Fatalf("analysis %d was compared and has a NULL added", id)
			}
			added := map[model.EndpointKey]bool{}
			for _, k := range e.Added {
				added[model.EndpointKey(k)] = true
			}
			for _, k := range pairs {
				if added[k.source] || added[k.destination] {
					for _, port := range ports {
						verdicts[k][port] = ""
					}
				}
			}
			if e.PathFormat == nil {
				continue
			}
			for _, c := range testEventChangesOf(t, conn, e) {
				k := testEventPair{c.Key.Source, c.Key.Destination, c.Key.Ports.Protocol}
				for _, port := range ports {
					if int(c.Key.Ports.From) <= port && port <= int(c.Key.Ports.To) {
						verdicts[k][port] = c.Before
					}
				}
			}
		}
		testEventStep(t, conn, id, saved[i-1], pairs, ports, verdicts)
	}
	return i
}

func TestRetentionWalkBack(t *testing.T) {
	for seed := range uint64(8) {
		r := rand.New(rand.NewPCG(seed, 23)) //nolint:gosec // test data
		f := testRetentionFixture(t)
		n := 14 + r.IntN(12)
		saved := testLongHistory(f, r, "lab", n)
		// Maps are a day apart. firstMap is the earliest index to keep its map
		// and firstRecord, not above it, the earliest to keep its record.
		firstMap := 1 + r.IntN(n-10)
		firstRecord := 1 + r.IntN(firstMap)
		now := testT0.Add(1000 * testDay)
		keep := Retention{
			Maps:   now.Sub(testT0.Add(time.Duration(firstMap)*testDay + time.Hour)),
			Events: now.Sub(testT0.Add(time.Duration(firstRecord)*testDay - time.Hour)),
		}
		f.clock.Set(now)
		f.run(keep)
		// R is the map at firstMap, so those before it are expired.
		for i, step := range saved {
			_, err := f.s.Analysis(t.Context(), step.id)
			var want error
			switch {
			case i < firstRecord:
				want = store.ErrNotFound
			case i < firstMap:
				want = store.ErrMapExpired
			}
			if !errors.Is(err, want) {
				t.Errorf("Analysis of map %d: %v, want %v", i, err, want)
			}
		}
		if got := testWalkToTheGap(t, f.conn, saved); got != firstRecord-1 {
			t.Errorf("walked back to map %d, want %d", got, firstRecord-1)
		}
		if t.Failed() {
			t.Fatalf("seed %d: %d maps, first map %d, first record %d", seed, n, firstMap, firstRecord)
		}
	}
}

// Beside other transactions.

// testLock holds sql's row locks, or uncommitted changes, until the returned
// function commits them.
func testLock(f *testFixture, statements ...string) (commit func()) {
	t := f.t
	t.Helper()
	conn := pgtest.Conn(t, f.url)
	tx, err := conn.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(ctx)
	})
	for _, sql := range statements {
		if _, err := tx.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	return func() {
		t.Helper()
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

// A locked row is left for the next run, not waited for.
func TestRetentionSkipsLockedRows(t *testing.T) {
	f := testRetentionFixture(t)
	key := model.ReadKey{Source: "shop/a"}
	v1 := f.read(key, "v1")
	f.read(key, "v2")
	v3 := f.read(key, "v3")
	const ok, bad = model.SourceConnected, model.SourceReadError
	for _, state := range []model.SourceState{ok, bad, ok} {
		f.states("lab", map[model.SourceID]model.SourceState{"a": state})
	}
	ids := f.save("lab", model.AnalysisDone, 13)
	packetsExec(t, f.conn, `DELETE FROM analyses WHERE id = $1`, ids[0])
	packetsExec(t, f.conn, `DELETE FROM analyses WHERE id = $1`, ids[1])
	f.clock.Set(testT0.Add(5000 * testDay))

	// Lock one of each kind: the map of ids[2], the record of ids[0], the
	// oldest source event and the body of v1.
	more := f.save("lab", model.AnalysisDone, 1)
	commit := testLock(f,
		fmt.Sprintf(`SELECT 1 FROM analyses WHERE id = %d FOR UPDATE`, ids[2]),
		fmt.Sprintf(`SELECT 1 FROM analysis_records WHERE id = %d FOR UPDATE`, ids[0]),
		`SELECT 1 FROM events WHERE id = (SELECT min(id) FROM events WHERE kind = 'source') FOR UPDATE`,
		fmt.Sprintf(`SELECT 1 FROM read_bodies WHERE digest = '%s' FOR UPDATE`, v1.Digest))

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	got, err := f.s.DeleteExpired(ctx, testKeep)
	if err != nil {
		t.Fatalf("DeleteExpired: %v", err)
	}
	// Twelve completed maps: the bound is ids[4]; ids[2] is locked and ids[3]
	// goes. ids[1] and ids[3] lose their records; ids[0] is locked.
	if want := (Deleted{Maps: 1, Records: 2, SourceEvents: 1, Bodies: 1}); got != want {
		t.Errorf("DeleteExpired = %+v, want %+v", got, want)
	}
	f.wantMaps(ids[2:3], ids[4:], more)
	f.wantRecords(ids[:1], ids[2:3], ids[4:], more)
	f.wantBodies(v1, v3)

	commit()
	if got, want := f.run(testKeep), (Deleted{Maps: 1, Records: 2, SourceEvents: 1, Bodies: 1}); got != want {
		t.Errorf("after the locks: %+v, want %+v", got, want)
	}
	f.wantBodies(v3)
}

// testWantBlocked checks that no call returns for a while: each waits for the
// lock the test holds.
func testWantBlocked(t *testing.T, done ...<-chan error) {
	t.Helper()
	time.Sleep(700 * time.Millisecond)
	for i, c := range done {
		select {
		case err := <-c:
			t.Fatalf("call %d did not wait: %v", i, err)
		default:
		}
	}
}

func testGo(call func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- call() }()
	return done
}

// With a body delete under way, a save and a load of that content wait; after
// it the saved body is there.
func TestRetentionBodyDeleteUnderWay(t *testing.T) {
	for _, saving := range []bool{false, true} {
		for _, loading := range []bool{false, true} {
			if !saving && !loading {
				continue
			}
			t.Run(fmt.Sprintf("save %t, load %t", saving, loading), func(t *testing.T) {
				f := testRetentionFixture(t)
				key, other := model.ReadKey{Source: "shop/a"}, model.ReadKey{Source: "shop/b"}
				v1 := f.read(key, "v1")
				f.read(key, "v2")
				f.clock.Set(testT0.Add(100 * testDay))
				commit := testLock(f,
					fmt.Sprintf(`DELETE FROM read_bodies WHERE digest = '%s'`, v1.Digest),
					fmt.Sprintf(`DELETE FROM reads WHERE digest = '%s'`, v1.Digest))
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				again := v1
				again.Key = other
				var saved, loaded <-chan error
				var waiting []<-chan error
				if saving {
					saved = testGo(func() error { return f.s.SaveRead(ctx, again) })
					waiting = append(waiting, saved)
				}
				if loading {
					loaded = testGo(func() error { _, err := f.s.Snapshot(ctx, key, v1.Digest); return err })
					waiting = append(waiting, loaded)
				}
				testWantBlocked(t, waiting...)
				commit()
				if loading {
					if err := <-loaded; !errors.Is(err, store.ErrNotFound) {
						t.Errorf("Snapshot: %v, want ErrNotFound", err)
					}
				}
				if saving {
					if err := <-saved; err != nil {
						t.Fatalf("SaveRead: %v", err)
					}
					testPGSnapshot(t, f.s, other, v1.Digest)
					testWantWhole(t, f.conn)
				}
			})
		}
	}
}

// The same with DeleteExpired itself, held by a trigger before it commits.
func TestRetentionSaveAndLoadWaitForTheDelete(t *testing.T) {
	f := testRetentionFixture(t)
	key := model.ReadKey{Source: "shop/a"}
	v1 := f.read(key, "v1")
	f.read(key, "v2")
	f.clock.Set(testT0.Add(100 * testDay))
	// An advisory lock of this schema's own.
	var lock int64
	if err := f.conn.QueryRow(t.Context(), `SELECT hashtextextended(current_schema(), 0)`).Scan(&lock); err != nil {
		t.Fatal(err)
	}
	packetsExec(t, f.conn, fmt.Sprintf(`CREATE FUNCTION held() RETURNS trigger LANGUAGE plpgsql
		AS $$ BEGIN PERFORM pg_advisory_xact_lock(%d); RETURN NULL; END $$`, lock))
	packetsExec(t, f.conn, `CREATE TRIGGER held AFTER DELETE ON read_bodies FOR EACH ROW EXECUTE FUNCTION held()`)
	release := testLock(f, fmt.Sprintf(`SELECT pg_advisory_xact_lock(%d)`, lock))

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var got Deleted
	deleting := testGo(func() (err error) { got, err = f.s.DeleteExpired(ctx, testKeep); return err })
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var n int
		if err := f.conn.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory'
			AND NOT granted AND ((classid::bigint << 32) | objid::bigint) = $1`, lock).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			break
		}
		select {
		case err := <-deleting:
			t.Fatalf("DeleteExpired returned before deleting the body: %+v, %v", got, err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("DeleteExpired never deleted the body")
		}
	}
	saved := testGo(func() error { return f.s.SaveRead(ctx, v1) })
	loaded := testGo(func() error { _, err := f.s.Snapshot(ctx, key, v1.Digest); return err })
	testWantBlocked(t, saved, loaded)
	release()
	if err := <-deleting; err != nil || got.Bodies != 1 {
		t.Fatalf("DeleteExpired: %+v, %v", got, err)
	}
	if err := <-saved; err != nil {
		t.Fatalf("SaveRead: %v", err)
	}
	// The load may run before or after the save.
	if err := <-loaded; err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Snapshot: %v", err)
	}
	testPGSnapshot(t, f.s, key, v1.Digest)
	testWantWhole(t, f.conn)
}

// Saves and loads beside runs get no error and keep what they use.
func TestRetentionBesideSavesAndLoads(t *testing.T) {
	const workers, each = 4, 40
	f := testRetentionFixture(t)
	old := make([][]model.Snapshot, workers)
	for w := range workers {
		key := model.ReadKey{Source: "shop/a", PullRequest: w + 1}
		for i := range each + 1 {
			old[w] = append(old[w], f.read(key, fmt.Sprintf("%d-%d", w, i)))
		}
	}
	f.clock.Set(testT0.Add(1000 * testDay))
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	kept := make([][]model.Snapshot, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			// Newest first, against the order of a run.
			for i := each - 1; i >= 0; i-- {
				s := old[w][i]
				if i%2 == 0 {
					if err := f.s.SaveRead(ctx, s); err != nil {
						t.Errorf("SaveRead: %v", err)
						return
					}
				}
				_, err := f.s.Snapshot(ctx, s.Key, s.Digest)
				if errors.Is(err, store.ErrNotFound) && i%2 != 0 {
					continue // the run came first
				}
				if err != nil {
					t.Errorf("Snapshot: %v", err)
					return
				}
				a := testBaselineOf("lab", model.AnalysisDone)
				a.Inputs = []model.SnapshotRef{testRef(s)}
				if _, err := f.s.SaveAnalysis(ctx, a.ToModel(t)); err != nil {
					t.Errorf("SaveAnalysis: %v", err)
					return
				}
				kept[w] = append(kept[w], s)
			}
		})
	}
	stop := make(chan struct{})
	deleting := testGo(func() error {
		for {
			if _, err := f.s.DeleteExpired(ctx, testKeep); err != nil {
				return err
			}
			select {
			case <-stop:
				return nil
			case <-time.After(5 * time.Millisecond):
			}
		}
	})
	wg.Wait()
	close(stop)
	if err := <-deleting; err != nil {
		t.Fatalf("DeleteExpired: %v", err)
	}
	testWantWhole(t, f.conn)
	for _, snapshots := range kept {
		for _, s := range snapshots {
			testPGSnapshot(t, f.s, s.Key, s.Digest)
		}
	}
}

// Two servers on one schema, with saves beside them.
func TestRetentionTwoServers(t *testing.T) {
	const environments, n = 3, 90
	f := testRetentionFixture(t)
	second := testPGOpenClock(t, f.url, f.clock.Now)
	var want []int64
	key := model.ReadKey{Source: "shop/a"}
	var last model.Snapshot
	for i := range 201 {
		last = f.read(key, strconv.Itoa(i))
		state := model.SourceConnected
		if i%2 == 1 {
			state = model.SourceReadError
		}
		f.states("lab", map[model.SourceID]model.SourceState{"a": state})
	}
	for e := range environments {
		ids := f.save(fmt.Sprintf("env-%d", e), model.AnalysisDone, n)
		want = append(want, ids[n-10:]...)
	}
	f.clock.Set(testT0.Add(5000 * testDay))

	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	stores := []*Store{f.s, second}
	got := make([]Deleted, len(stores))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, s := range stores {
		wg.Go(func() {
			<-start
			var err error
			if got[i], err = s.DeleteExpired(ctx, testKeep); err != nil {
				t.Errorf("DeleteExpired of server %d: %v", i, err)
			}
		})
	}
	var saved []int64
	var reads []model.Snapshot
	wg.Go(func() {
		<-start
		for i := range 30 {
			id, err := second.SaveAnalysis(ctx, testBaselineOf("new", model.AnalysisDone).ToModel(t))
			if err != nil {
				t.Errorf("SaveAnalysis: %v", err)
				return
			}
			saved = append(saved, int64(id))
			s := testPGReadOf(t, model.ReadKey{Source: "shop/new"}, "rev", `{"new":`+strconv.Itoa(i)+`}`, 0)
			if err := f.s.SaveRead(ctx, s); err != nil {
				t.Errorf("SaveRead: %v", err)
				return
			}
			reads = append(reads, s)
		}
	})
	close(start)
	wg.Wait()
	if t.Failed() {
		return
	}
	sum := Deleted{Maps: got[0].Maps + got[1].Maps, Records: got[0].Records + got[1].Records,
		SourceEvents: got[0].SourceEvents + got[1].SourceEvents, Bodies: got[0].Bodies + got[1].Bodies}
	gone := int64(environments * (n - 10))
	if want := (Deleted{Maps: gone, Records: gone, SourceEvents: 200, Bodies: 200}); sum != want {
		t.Errorf("the two servers deleted %+v = %+v, want %+v", got, sum, want)
	}
	f.wantMaps(want, saved)
	f.wantRecords(want, saved)
	// The new bodies are younger than a day, so all of them stay.
	f.wantBodies(append(reads, last)...)
	testWantWhole(t, f.conn)
}
