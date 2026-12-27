package postgres

// The expectations follow the Database section of the contract of state
// changes, read with SQL from the tables it states.

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Soo-de/suiro/db/migrations"
	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testEventRow is one row of events.
type testEventRow struct {
	ID            int64
	At            time.Time
	Environment   []byte
	Kind          string
	AnalysisID    *int64
	Source        []byte
	Before, After *string
	Causes        string
	PathFormat    *int32
	Dictionary    []byte
	Added         [][]byte // nil for NULL, empty for {}
}

func testEventRows(t *testing.T, conn *pgx.Conn, where string, args ...any) []testEventRow {
	t.Helper()
	rows, err := conn.Query(t.Context(), `SELECT id, at, environment, kind, analysis_id, source, before, after,
		causes::text, path_format, path_dictionary, added FROM events `+where+` ORDER BY id`, args...)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[testEventRow])
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	return out
}

func testEventText(s *string) string {
	if s == nil {
		return "NULL"
	}
	return *s
}

// testEventPrevious is previous_id of a record; 0 for NULL.
func testEventPrevious(t *testing.T, conn *pgx.Conn, id model.AnalysisID) model.AnalysisID {
	t.Helper()
	var previous *int64
	err := conn.QueryRow(t.Context(), `SELECT previous_id FROM analysis_records WHERE id = $1`,
		int64(id)).Scan(&previous)
	if err != nil {
		t.Fatalf("previous_id of %d: %v", id, err)
	}
	if previous == nil {
		return 0
	}
	if *previous == 0 {
		t.Errorf("previous_id of %d is 0, want NULL", id)
	}
	return model.AnalysisID(*previous)
}

// testEventChangesOf unpacks the packets of one paths event.
func testEventChangesOf(t *testing.T, conn *pgx.Conn, e testEventRow) []model.Change {
	t.Helper()
	if e.PathFormat == nil {
		t.Fatalf("event %d has no path format", e.ID)
	}
	rows, err := conn.Query(t.Context(), `SELECT source, body FROM event_path_sets WHERE event_id = $1
		ORDER BY source`, e.ID)
	if err != nil {
		t.Fatalf("event_path_sets: %v", err)
	}
	set := model.PathSet{Format: int(*e.PathFormat), Dictionary: e.Dictionary}
	var source, body []byte
	_, err = pgx.ForEachRow(rows, []any{&source, &body}, func() error {
		set.Packets = append(set.Packets, model.PathPacket{
			Source: model.EndpointKey(source), Data: slices.Clone(body)})
		return nil
	})
	if err != nil {
		t.Fatalf("event_path_sets: %v", err)
	}
	paths, changes, err := pathset.Unpack(set)
	if err != nil || paths != nil {
		t.Fatalf("event %d: Unpack: %d paths, %v", e.ID, len(paths), err)
	}
	return changes
}

// testEventVerdicts are two changes of two sources.
func testEventVerdicts() []model.Change {
	change := func(source, destination string, before, after model.Verdict) model.Change {
		return model.Change{Key: model.PathKey{Source: testPGKey(source), Destination: testPGKey(destination),
			Ports: testPGPorts(model.ProtocolTCP, 80, 90)}, Before: before, After: after}
	}
	return []model.Change{
		change("api", "db", model.Deny, model.Allow),
		change("web", "api", model.Allow, ""),
	}
}

func testEventSet(t *testing.T, changes []model.Change) model.PathSet {
	t.Helper()
	set, err := pathset.Pack(model.Analysis{Fingerprint: "after"}, nil, changes)
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}
	return set
}

// testEventAnalysis is a baseline of environment with status, carrying tr.
func testEventAnalysis(environment string, status model.AnalysisStatus, tr *model.Transition) testutil.Listed {
	a := storetest.Lab()
	if status == model.AnalysisFailed {
		a = storetest.Failed()
	}
	a.Environment, a.Status, a.Transition = environment, status, tr
	return a
}

// testEventStatus is the analysis events of analysis id, as "before > after".
func testEventStatus(t *testing.T, conn *pgx.Conn, id model.AnalysisID) []string {
	t.Helper()
	var out []string
	for _, e := range testEventRows(t, conn, `WHERE kind = 'analysis' AND analysis_id = $1`, int64(id)) {
		out = append(out, testEventText(e.Before)+" > "+testEventText(e.After))
	}
	return out
}

func TestEventAnalysisStatus(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	inForce := map[string]model.AnalysisID{}
	for i, step := range []struct {
		environment string
		status      model.AnalysisStatus
		want        []string
	}{
		{"lab", model.AnalysisDone, []string{"NULL > done"}},
		{"lab", model.AnalysisDone, nil},
		{"lab", model.AnalysisFailed, []string{"done > failed"}},
		{"lab", model.AnalysisFailed, nil},
		{"lab", model.AnalysisDone, []string{"failed > done"}},
		{"other", model.AnalysisDone, []string{"NULL > done"}},
		{"lab", model.AnalysisPartial, []string{"done > partial"}},
		{"other", model.AnalysisDone, nil},
		{"lab", model.AnalysisPartial, nil},
		{"new", model.AnalysisFailed, []string{"NULL > failed"}},
		{"new", model.AnalysisDone, []string{"failed > done"}},
	} {
		// A pull request analysis is no earlier baseline record.
		pr := testPGPullRequest(7)
		pr.Environment, pr.Status = step.environment, model.AnalysisFailed
		pr.Endpoints, pr.Paths = []model.Endpoint{}, []model.Path{}
		testPGSave(t, s, pr)

		from := inForce[step.environment]
		id := testPGSave(t, s, testEventAnalysis(step.environment, step.status, &model.Transition{From: from}))
		if got := testEventStatus(t, conn, id); !slices.Equal(got, step.want) {
			t.Errorf("step %d (%s %s): events %v, want %v", i, step.environment, step.status, got, step.want)
		}
		if got := testEventPrevious(t, conn, id); got != from {
			t.Errorf("step %d: previous_id %d, want %d", i, got, from)
		}
		if step.status != model.AnalysisFailed {
			inForce[step.environment] = id
		}
	}
}

func TestEventRowsOfAnAnalysis(t *testing.T) {
	url := pgtest.URL(t)
	s := testPGOpenClock(t, url, testPGFixedClock)
	conn := pgtest.Conn(t, url)
	causes := []model.Cause{
		{Kind: model.CauseCommit, Subject: "shop/a", Before: "r1", After: "r2"},
		{Kind: model.CauseSettings, Subject: "limits"},
	}
	changes := testEventVerdicts()
	environment := "lab\x00é"
	id := testPGSave(t, s, testEventAnalysis(environment, model.AnalysisDone,
		&model.Transition{Causes: causes, Verdicts: testEventSet(t, changes)}))

	events := testEventRows(t, conn, "")
	if len(events) != 2 {
		t.Fatalf("%d events, want analysis and paths", len(events))
	}
	var created time.Time
	if err := conn.QueryRow(t.Context(), `SELECT created_at FROM analysis_records WHERE id = $1`,
		int64(id)).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if events[0].Kind != "analysis" || events[1].Kind != "paths" {
		t.Errorf("kinds %s, %s", events[0].Kind, events[1].Kind)
	}
	for _, e := range events {
		if !e.At.Equal(created) {
			t.Errorf("%s: at %v, created_at %v", e.Kind, e.At, created)
		}
		if string(e.Environment) != environment || e.AnalysisID == nil || *e.AnalysisID != int64(id) || e.Source != nil {
			t.Errorf("%s: environment %q, analysis_id %v, source %q", e.Kind, e.Environment, e.AnalysisID, e.Source)
		}
		var got []model.Cause
		if err := json.Unmarshal([]byte(e.Causes), &got); err != nil || !reflect.DeepEqual(got, causes) {
			t.Errorf("%s: causes %s", e.Kind, e.Causes)
		}
	}
	if e := events[0]; e.PathFormat != nil || e.Dictionary != nil {
		t.Errorf("an analysis event with a path set: %v", e.PathFormat)
	}
	if e := events[0]; e.Added != nil {
		t.Errorf("an analysis event with added: %q", e.Added)
	}
	if e := events[1]; e.Added == nil || len(e.Added) != 0 {
		t.Errorf("a compared paths event without added endpoints: added %q (NULL %v), want {}", e.Added, e.Added == nil)
	}
	if e := events[1]; e.Before != nil || e.After != nil {
		t.Errorf("paths event: before %s, after %s", testEventText(e.Before), testEventText(e.After))
	}
	set := testEventSet(t, changes)
	if e := events[1]; e.PathFormat == nil || int(*e.PathFormat) != set.Format || !slices.Equal(e.Dictionary, set.Dictionary) {
		t.Errorf("paths event: format %v, another dictionary than Verdicts'", e.PathFormat)
	}
	if got := testEventChangesOf(t, conn, events[1]); !reflect.DeepEqual(got, changes) {
		t.Errorf("changes = %+v, want %+v", got, changes)
	}
	if got := testPGRead(t, s, id); got.Transition != nil {
		t.Errorf("Analysis gives a Transition: %+v", got.Transition)
	}
}

func TestEventPathsOnlyWhenStated(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	// The first save sets the status, so that later ones write no analysis event.
	first := testPGSave(t, s, testEventAnalysis("lab", model.AnalysisDone, &model.Transition{}))
	verdicts := testEventSet(t, testEventVerdicts())
	added := []model.EndpointKey{testPGKey("job"), "z\x00é"}
	for _, tc := range []struct {
		name  string
		tr    model.Transition
		event bool
		rows  int
	}{
		{"nothing differs", model.Transition{From: first}, false, 0},
		{"causes alone", model.Transition{From: first, Causes: []model.Cause{{Kind: model.CauseUnknown}}}, false, 0},
		{"a set without packets", model.Transition{From: first, Verdicts: testEventSet(t, nil)}, false, 0},
		{"verdicts", model.Transition{From: first, Verdicts: verdicts}, true, 2},
		{"incomparable", model.Transition{From: first, Incomparable: true}, true, 0},
		{"incomparable with verdicts", model.Transition{From: first, Incomparable: true, Verdicts: verdicts}, true, 0},
		{"added alone", model.Transition{From: first, Added: added}, true, 0},
		{"added with a set without packets", model.Transition{From: first, Added: added, Verdicts: testEventSet(t, nil)}, true, 0},
		{"added and verdicts", model.Transition{From: first, Added: added, Verdicts: verdicts}, true, 2},
		{"incomparable with added", model.Transition{From: first, Incomparable: true, Added: added, Verdicts: verdicts}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := testPGSave(t, s, testEventAnalysis("lab", model.AnalysisDone, &tc.tr))
			events := testEventRows(t, conn, `WHERE analysis_id = $1`, int64(id))
			if !tc.event {
				if len(events) != 0 {
					t.Fatalf("%d events, want none", len(events))
				}
				return
			}
			if len(events) != 1 || events[0].Kind != "paths" {
				t.Fatalf("events = %+v, want one paths event", events)
			}
			e := events[0]
			// Without packets both are NULL; added tells whether it was compared.
			if (e.PathFormat == nil) != (tc.rows == 0) || (e.Dictionary == nil) != (tc.rows == 0) {
				t.Errorf("format %v, dictionary of %d bytes with %d packets", e.PathFormat, len(e.Dictionary), tc.rows)
			}
			if (e.Added == nil) != tc.tr.Incomparable {
				t.Errorf("added %q (NULL %v), incomparable %v", e.Added, e.Added == nil, tc.tr.Incomparable)
			}
			if !tc.tr.Incomparable {
				var got []model.EndpointKey
				for _, k := range e.Added {
					got = append(got, model.EndpointKey(k))
				}
				if !slices.Equal(got, tc.tr.Added) {
					t.Errorf("added %q, want %q", got, tc.tr.Added)
				}
			}
			var rows int
			if err := conn.QueryRow(t.Context(), `SELECT count(*) FROM event_path_sets WHERE event_id = $1`,
				e.ID).Scan(&rows); err != nil || rows != tc.rows {
				t.Errorf("%d packets, %v; want %d", rows, err, tc.rows)
			}
			if tc.tr.Causes == nil && e.Causes != "[]" {
				t.Errorf("causes %s, want []", e.Causes)
			}
		})
	}
}

func TestEventSourceHasNoAdded(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	states := []store.SourceStatus{{Source: "shop/a", State: model.SourceState("connected"),
		Cause: model.Cause{Kind: model.CauseCollector, Subject: "shop/a"}}}
	if err := s.SaveSourceStates(t.Context(), "lab", states); err != nil {
		t.Fatalf("SaveSourceStates: %v", err)
	}
	events := testEventRows(t, conn, "")
	if len(events) != 1 || events[0].Added != nil {
		t.Errorf("events = %+v, want one source event with a NULL added", events)
	}
}

func TestEventWithoutATransition(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	for _, status := range []model.AnalysisStatus{model.AnalysisDone, model.AnalysisFailed} {
		id := testPGSave(t, s, testEventAnalysis("lab", status, nil))
		if got := testEventPrevious(t, conn, id); got != 0 {
			t.Errorf("previous_id %d, want NULL", got)
		}
	}
	if n := testPGCount(t, conn, "events"); n != 0 {
		t.Errorf("%d events, want none", n)
	}
}

func testEventTables() []string {
	return []string{"analyses", "analysis_path_sets", "analysis_records", "events", "event_path_sets"}
}

// A save the database refuses at any row, events included, leaves nothing.
func TestEventFailedSaveLeavesNothing(t *testing.T) {
	for _, table := range testEventTables() {
		t.Run(table, func(t *testing.T) {
			s, url := testOpen(t)
			conn := pgtest.Conn(t, url)
			packetsExec(t, conn, `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql
				AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
				CREATE TRIGGER refuse BEFORE INSERT ON `+table+` FOR EACH ROW EXECUTE FUNCTION refuse()`)
			a := testEventAnalysis("lab", model.AnalysisDone,
				&model.Transition{Verdicts: testEventSet(t, testEventVerdicts())})
			testPGWantSaveError(t, s, a)
			for _, other := range testEventTables() {
				if n := testPGCount(t, conn, other); n != 0 {
					t.Errorf("%d rows in %s after the refused save", n, other)
				}
			}
			packetsExec(t, conn, `DROP TRIGGER refuse ON `+table)
			testPGSave(t, s, a)
			if n := testPGCount(t, conn, "events"); n != 2 {
				t.Errorf("%d events after the save, want 2", n)
			}
		})
	}
}

func TestEventSchema(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	index := testPGStrings(t, conn, `SELECT indexname::text FROM pg_indexes
		WHERE schemaname = current_schema() AND tablename IN ('events', 'event_path_sets')
		ORDER BY indexname COLLATE "C"`)
	want := []string{"event_path_sets_pkey", "events_analysis", "events_pkey", "events_source"}
	if !slices.Equal(index, want) {
		t.Errorf("indexes = %v, want %v", index, want)
	}
	storage := testPGStrings(t, conn, `SELECT attstorage::text FROM pg_attribute
		WHERE attrelid = 'event_path_sets'::regclass AND attname = 'body'`)
	if !slices.Equal(storage, []string{"e"}) {
		t.Errorf("body storage = %v, want external", storage)
	}

	// Events go with their record; previous_id outlives the record it names.
	first := testPGSave(t, s, testEventAnalysis("lab", model.AnalysisDone, &model.Transition{}))
	second := testPGSave(t, s, testEventAnalysis("lab", model.AnalysisPartial,
		&model.Transition{From: first, Verdicts: testEventSet(t, testEventVerdicts())}))
	packetsExec(t, conn, `DELETE FROM analysis_records WHERE id = $1`, int64(first))
	if got := testEventPrevious(t, conn, second); got != first {
		t.Errorf("previous_id %d after its record went, want %d", got, first)
	}
	packetsExec(t, conn, `DELETE FROM analysis_records WHERE id = $1`, int64(second))
	for _, table := range []string{"events", "event_path_sets"} {
		if n := testPGCount(t, conn, table); n != 0 {
			t.Errorf("%d rows in %s after the records went", n, table)
		}
	}
}

// A database of version 4 loses every analysis and no read, and IDs go on.
func TestEventUpgradeFromVersionFour(t *testing.T) {
	url := pgtest.URL(t)
	set := fstest.MapFS{}
	for _, name := range []string{"0001_initial.sql", "0002_path_sets.sql", "0003_used_namespaces.sql",
		"0004_analysis_list.sql"} {
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		set[name] = &fstest.MapFile{Data: data}
	}
	// A store of this build writes what version 4 has no place for, so the rows
	// are inserted with SQL.
	testPGOpenSet(t, url, set).Close()
	conn := pgtest.Conn(t, url)
	var last int64
	for range 3 {
		err := conn.QueryRow(t.Context(), `INSERT INTO analyses
			(environment, kind, status, fingerprint, created_at, document, path_format, path_dictionary)
			VALUES ('lab', 'baseline', 'done', 'f', now(), '{}', 1, 'd') RETURNING id`).Scan(&last)
		if err != nil {
			t.Fatal(err)
		}
		packetsExec(t, conn, `INSERT INTO analysis_path_sets VALUES ($1, 'a', 'body')`, last)
	}
	packetsExec(t, conn, `INSERT INTO analysis_records (id, environment, kind, status, created_at, tool_version,
			compared, paths_allow, paths_deny, paths_placement, paths_unknown, new_findings)
		VALUES ($1, 'lab', 'baseline', 'done', now(), 't', false, 0, 0, 0, 0, 0)`, last)
	packetsExec(t, conn, `INSERT INTO read_bodies VALUES ('digest-1', '{"objects":[],"problems":[]}')`)
	packetsExec(t, conn, `INSERT INTO reads (source, pull_request, revision, digest, contract_version,
			read_started_at, read_finished_at, last_complete_at)
		VALUES ('shop/a', 0, 'rev-1', 'digest-1', 1, '2030-01-01Z', '2030-01-02Z', '2030-01-03Z')`)
	rows := func() []string {
		return testPGStrings(t, conn, `SELECT r::text FROM reads r
			UNION ALL SELECT (b.digest, b.body)::text FROM read_bodies b ORDER BY 1`)
	}
	wantRows := rows()
	if n := testPGCount(t, conn, "analysis_records"); n != 1 {
		t.Fatalf("setup: %d records", n)
	}

	s := testPGOpenClock(t, url, time.Now)
	if got := testPGVersions(t, conn); !slices.Equal(got, []string{"1", "2", "3", "4", "5", "6"}) {
		t.Errorf("versions = %v, want [1 2 3 4 5 6]", got)
	}
	for _, table := range testEventTables() {
		if n := testPGCount(t, conn, table); n != 0 {
			t.Errorf("%d rows in %s, want none", n, table)
		}
	}
	if got := rows(); !slices.Equal(got, wantRows) {
		t.Errorf("reads = %v, were %v", got, wantRows)
	}
	if id := testPGSave(t, s, storetest.Lab()); int64(id) <= last {
		t.Errorf("new ID %d, want more than %d", id, last)
	}
}

// testEventMap is one map of a generated history: workload endpoints, each with
// two placement classes, and the paths of every ordered pair of them.
type testEventMap struct {
	endpoints []model.EndpointKey
	paths     []model.Path
}

var testEventNames = []string{"a", "b", "c", "d", "e"}

// testEventBounds are few, so that neighbouring maps often share a cut.
var testEventBounds = []uint16{0, 1, 22, 79, 80, 81, 443, 8080, 65534}

func testEventSegments(r *rand.Rand, source, destination model.EndpointKey, protocol model.Protocol) []model.Path {
	verdicts := []model.Verdict{model.Allow, model.Deny, model.Unknown, model.PlacementDependent}
	var out []model.Path
	// from wraps only after the range that ends at 65535, the last one.
	from := uint16(0)
	add := func(to uint16) {
		p := model.Path{Key: model.PathKey{Source: source, Destination: destination,
			Ports: testPGPorts(protocol, from, to)}, Verdict: verdicts[r.IntN(len(verdicts))]}
		if p.Verdict == model.PlacementDependent {
			p.Outcomes = "PBBB"
		}
		out = append(out, p)
		from = to + 1
	}
	for _, to := range testEventBounds {
		if r.IntN(6) == 0 {
			add(to)
		}
	}
	add(65535)
	return out
}

// testEventNextMap keeps most of prev and draws the rest anew: endpoints come
// and go, and pairs change, appear and go.
func testEventNextMap(r *rand.Rand, prev testEventMap) testEventMap {
	had := map[model.EndpointKey]bool{}
	for _, k := range prev.endpoints {
		had[k] = true
	}
	var next testEventMap
	for _, name := range testEventNames {
		k := testPGKey(name)
		if present := had[k]; present != (r.IntN(6) == 0) {
			next.endpoints = append(next.endpoints, k)
		}
	}
	old := map[testEventPair][]model.Path{}
	for _, p := range prev.paths {
		pair := testEventPair{p.Key.Source, p.Key.Destination, p.Key.Ports.Protocol}
		old[pair] = append(old[pair], p)
	}
	for _, source := range next.endpoints {
		for _, destination := range next.endpoints {
			if source == destination {
				continue
			}
			if r.IntN(10) == 0 {
				continue // both ends exist, the pair has no path
			}
			for _, protocol := range []model.Protocol{model.ProtocolTCP, model.ProtocolUDP} {
				segments, ok := old[testEventPair{source, destination, protocol}]
				if !ok || r.IntN(4) == 0 {
					segments = testEventSegments(r, source, destination, protocol)
				}
				next.paths = append(next.paths, segments...)
			}
		}
	}
	return next
}

type testEventPair struct {
	source, destination model.EndpointKey
	protocol            model.Protocol
}

func (m testEventMap) verdict(k testEventPair, port int) model.Verdict {
	for _, p := range m.paths {
		r := p.Key.Ports
		if p.Key.Source == k.source && p.Key.Destination == k.destination && r.Protocol == k.protocol &&
			int(r.From) <= port && port <= int(r.To) {
			return p.Verdict
		}
	}
	return ""
}

func (m testEventMap) analysis(t *testing.T, environment string) model.Analysis {
	t.Helper()
	a := storetest.Lab()
	a.Environment, a.Endpoints, a.Paths = environment, []model.Endpoint{}, []model.Path{}
	for _, k := range m.endpoints {
		a.Endpoints = append(a.Endpoints, model.Endpoint{
			Key: k, Kind: model.EndpointKindWorkload, Name: string(k), Namespace: "shop",
			Classes: []model.PlacementClass{
				{Name: "a/s", NodeGroup: "a", Subnet: "s"}, {Name: "b/s", NodeGroup: "b", Subnet: "s"},
			},
		})
	}
	a.Paths = append(a.Paths, m.paths...)
	out := a.ToModel(t)
	if _, err := pathset.ValidateBefore(out); err != nil {
		t.Fatalf("setup: %v", err)
	}
	return out
}

// testEventSaved is a successful map of a history and its ID.
type testEventSaved struct {
	id  model.AnalysisID
	m   testEventMap
	raw model.Analysis
	// incomparable says that it was saved without a comparison.
	incomparable bool
}

// testEventHistory saves the maps of one environment, failed records between
// them, each with the Transition VerdictChanges gives from the baseline in
// force. With gaps, now and then one is saved as incomparable instead.
func testEventHistory(t *testing.T, s *Store, r *rand.Rand, environment string, gaps bool) []testEventSaved {
	t.Helper()
	var saved []testEventSaved
	var m testEventMap
	for range 3 + r.IntN(8) {
		var from model.AnalysisID
		if n := len(saved); n > 0 {
			from = saved[n-1].id
		}
		if r.IntN(5) == 0 {
			testPGSave(t, s, testEventAnalysis(environment, model.AnalysisFailed, &model.Transition{From: from}))
			continue
		}
		// Now and then nothing changes.
		if len(saved) == 0 || r.IntN(8) != 0 {
			m = testEventNextMap(r, m)
		}
		a := m.analysis(t, environment)
		a.Transition = &model.Transition{From: from}
		incomparable := gaps && from != 0 && r.IntN(5) == 0
		if incomparable {
			a.Transition.Incomparable = true
		} else if from != 0 {
			got, err := core.VerdictChanges(context.Background(), saved[len(saved)-1].raw, a)
			if err != nil {
				t.Fatalf("VerdictChanges: %v", err)
			}
			a.Transition.Added, a.Transition.Verdicts = got.Added, got.Verdicts
		}
		id, err := s.SaveAnalysis(t.Context(), a)
		if err != nil {
			t.Fatalf("SaveAnalysis: %v", err)
		}
		a.ID, a.Transition = id, nil
		saved = append(saved, testEventSaved{id: id, m: m, raw: a, incomparable: incomparable})
	}
	return saved
}

// testEventWalk goes from the last map back through previous_id and the paths
// events, and checks the verdicts at every earlier map of the history, up to an
// event with a NULL added.
func testEventWalk(t *testing.T, conn *pgx.Conn, saved []testEventSaved) {
	t.Helper()
	// known holds the verdicts that differ from those of the last map.
	current := saved[len(saved)-1]
	verdicts := map[testEventPair]map[int]model.Verdict{}
	var pairs []testEventPair
	ports := []int{0, 65535}
	for _, step := range saved {
		for _, p := range step.m.paths {
			from, to := int(p.Key.Ports.From), int(p.Key.Ports.To)
			ports = append(ports, from, to)
		}
	}
	slices.Sort(ports)
	ports = slices.Compact(ports)
	for _, source := range testEventNames {
		for _, destination := range testEventNames {
			for _, protocol := range []model.Protocol{model.ProtocolTCP, model.ProtocolUDP} {
				k := testEventPair{testPGKey(source), testPGKey(destination), protocol}
				pairs = append(pairs, k)
				verdicts[k] = map[int]model.Verdict{}
				for _, port := range ports {
					verdicts[k][port] = current.m.verdict(k, port)
				}
			}
		}
	}
	id := current.id
	for i := len(saved) - 1; i > 0; i-- {
		events := testEventRows(t, conn, `WHERE kind = 'paths' AND analysis_id = $1`, int64(id))
		if len(events) > 1 {
			t.Fatalf("%d paths events of analysis %d", len(events), id)
		}
		if saved[i].incomparable {
			if len(events) != 1 || events[0].Added != nil {
				t.Fatalf("analysis %d is incomparable, events %+v", id, events)
			}
			if got := testEventPrevious(t, conn, id); got != saved[i-1].id {
				t.Errorf("previous_id of %d is %d, want %d", id, got, saved[i-1].id)
			}
			return // the record says nothing about earlier maps
		}
		if len(events) == 1 {
			if events[0].Added == nil {
				t.Fatalf("analysis %d was compared and has a NULL added", id)
			}
			added := map[model.EndpointKey]bool{}
			for _, k := range events[0].Added {
				added[model.EndpointKey(k)] = true
			}
			for _, k := range pairs {
				if added[k.source] || added[k.destination] {
					for _, port := range ports {
						verdicts[k][port] = "" // there was no path before
					}
				}
			}
			var changes []model.Change
			if events[0].PathFormat != nil {
				changes = testEventChangesOf(t, conn, events[0])
			}
			for _, c := range changes {
				k := testEventPair{c.Key.Source, c.Key.Destination, c.Key.Ports.Protocol}
				for _, port := range ports {
					if int(c.Key.Ports.From) <= port && port <= int(c.Key.Ports.To) {
						verdicts[k][port] = c.Before
					}
				}
			}
		}
		id = testEventStep(t, conn, id, saved[i-1], pairs, ports, verdicts)
	}
	if got := testEventPrevious(t, conn, id); got != 0 {
		t.Errorf("the first map has previous_id %d", got)
	}
}

// testEventStep follows previous_id of id and compares the verdicts walked back
// with those of the map it must lead to.
func testEventStep(t *testing.T, conn *pgx.Conn, id model.AnalysisID, want testEventSaved,
	pairs []testEventPair, ports []int, verdicts map[testEventPair]map[int]model.Verdict) model.AnalysisID {
	t.Helper()
	previous := testEventPrevious(t, conn, id)
	if previous != want.id {
		t.Fatalf("previous_id of %d leads to %d, want %d", id, previous, want.id)
	}
	for _, k := range pairs {
		for _, port := range ports {
			if got, was := verdicts[k][port], want.m.verdict(k, port); got != was {
				t.Fatalf("map %d, %v port %d: %q, want %q", previous, k, port, got, was)
			}
		}
	}
	return previous
}

// testEventReturns says that an endpoint is there, gone and there again.
func testEventReturns(saved []testEventSaved) bool {
	for _, name := range testEventNames {
		state := 0
		for _, step := range saved {
			// state counts the changes: appeared, gone, back.
			if slices.Contains(step.m.endpoints, testPGKey(name)) == (state != 1) {
				state++
			}
			if state == 3 {
				return true
			}
		}
	}
	return false
}

func TestEventWalkBack(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	returns := 0
	for seed := range uint64(60) {
		environment := fmt.Sprintf("env-%d", seed)
		r := rand.New(rand.NewPCG(seed, 3)) //nolint:gosec // test data
		saved := testEventHistory(t, s, r, environment, seed%4 == 0)
		if len(saved) == 0 {
			continue
		}
		if testEventReturns(saved) {
			returns++
		}
		testEventWalk(t, conn, saved)
		if t.Failed() {
			t.Fatalf("seed %d failed", seed)
		}
	}
	if returns == 0 {
		t.Error("setup: no history adds, removes and adds an endpoint again")
	}
}
