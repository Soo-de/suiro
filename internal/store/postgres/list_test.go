package postgres

import (
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Soo-de/suiro/db/migrations"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

func testPGList(t *testing.T, s *Store) []store.AnalysisRecord {
	t.Helper()
	page, err := s.Analyses(t.Context(), store.AnalysisFilter{}, 0, 0)
	if err != nil {
		t.Fatalf("Analyses: %v", err)
	}
	return page.Records
}

func testPGCount(t *testing.T, conn *pgx.Conn, table string) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(t.Context(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// The list reads only the short records, so damage elsewhere does not show.
func TestListOfDamagedAnalyses(t *testing.T) {
	for name, sql := range map[string]string{
		"damaged packets": `UPDATE analysis_path_sets SET body =
			set_byte(body, length(body) / 2, get_byte(body, length(body) / 2) # 1)`,
		"damaged dictionary":  `UPDATE analyses SET path_dictionary = '\x00'::bytea`,
		"unknown path format": `UPDATE analyses SET path_format = path_format + 100`,
		"no packets":          `DELETE FROM analysis_path_sets`,
		"damaged document":    `UPDATE analyses SET document = '[]'`,
		"no analyses row":     `DELETE FROM analyses`,
	} {
		t.Run(name, func(t *testing.T) {
			s, url := testOpen(t)
			testPGSave(t, s, storetest.Lab())
			testPGSave(t, s, testPGPullRequest(7))
			want := testPGList(t, s)
			if len(want) != 2 {
				t.Fatalf("%d records, want 2", len(want))
			}
			packetsExec(t, pgtest.Conn(t, url), sql)
			testPGWantSame(t, "records", testPGList(t, s), want)
		})
	}
}

// The records are stored, not kept by the process.
func TestListAfterReopening(t *testing.T) {
	first, url := testOpen(t)
	testPGSave(t, first, storetest.Lab())
	testPGSave(t, first, testPGPullRequest(7))
	want := testPGList(t, first)
	first.Close()
	second := testPGOpenClock(t, url, time.Now)
	testPGWantSame(t, "records", testPGList(t, second), want)
}

func TestListCreatedAtFromTheClock(t *testing.T) {
	s := testPGOpenClock(t, pgtest.URL(t), testPGFixedClock)
	testPGSave(t, s, storetest.Lab())
	want := time.Date(2026, 3, 3, 22, 30, 5, 123456000, time.UTC)
	got := testPGList(t, s)
	if len(got) != 1 || !got[0].CreatedAt.Equal(want) || got[0].CreatedAt.Location() != time.UTC {
		t.Errorf("records = %+v, want one created at %v", got, want)
	}
}

func TestListTableColumns(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	nameless := storetest.Lab()
	nameless.Kind = model.AnalysisPullRequest
	for _, id := range []model.AnalysisID{testPGSave(t, s, storetest.Lab()), testPGSave(t, s, nameless)} {
		var repoNull, numberNull bool
		err := conn.QueryRow(t.Context(), `SELECT pr_repo_url IS NULL, pr_number IS NULL
			FROM analysis_records WHERE id = $1`, int64(id)).Scan(&repoNull, &numberNull)
		if err != nil || !repoNull || !numberNull {
			t.Errorf("analysis %d: pr_repo_url, pr_number NULL = %t, %t, %v", id, repoNull, numberNull, err)
		}
	}
	index := testPGStrings(t, conn, `SELECT indexname::text FROM pg_indexes
		WHERE schemaname = current_schema() AND tablename = 'analysis_records' ORDER BY indexname COLLATE "C"`)
	if want := []string{"analysis_records_environment", "analysis_records_pkey"}; !slices.Equal(index, want) {
		t.Errorf("indexes = %v, want %v", index, want)
	}
}

// A save that the database refuses at any of its rows leaves none of them.
func TestListFailedSaveLeavesNothing(t *testing.T) {
	tables := []string{"analyses", "analysis_path_sets", "analysis_records"}
	for _, table := range tables {
		t.Run(table, func(t *testing.T) {
			s, url := testOpen(t)
			conn := pgtest.Conn(t, url)
			packetsExec(t, conn, `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql
				AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
				CREATE TRIGGER refuse BEFORE INSERT ON `+table+` FOR EACH ROW EXECUTE FUNCTION refuse()`)
			testPGWantSaveError(t, s, storetest.Lab())
			for _, other := range tables {
				if n := testPGCount(t, conn, other); n != 0 {
					t.Errorf("%d rows in %s after the refused save", n, other)
				}
			}
			if got := testPGList(t, s); len(got) != 0 {
				t.Errorf("records = %+v, want none", got)
			}

			packetsExec(t, conn, `DROP TRIGGER refuse ON `+table)
			id := testPGSave(t, s, storetest.Lab())
			if got := testPGList(t, s); len(got) != 1 || got[0].ID != id {
				t.Errorf("records = %+v, want analysis %d", got, id)
			}
		})
	}
}

func TestListRefusedSaveLeavesNoRecord(t *testing.T) {
	for name, build := range testUnsavable() {
		t.Run(name, func(t *testing.T) {
			s, url := testOpen(t)
			if _, err := s.SaveAnalysis(t.Context(), build(t)); err == nil {
				t.Error("SaveAnalysis: no error")
			}
			if n := testPGCount(t, pgtest.Conn(t, url), "analysis_records"); n != 0 {
				t.Errorf("%d records after the refused save", n)
			}
		})
	}
}

// A database of version 3 with analyses and reads loses every analysis and no
// read, keeps the older tables as they are, and IDs go on from where they were.
func TestUpgradeFromVersionThree(t *testing.T) {
	url := pgtest.URL(t)
	set := fstest.MapFS{}
	for _, name := range []string{"0001_initial.sql", "0002_path_sets.sql", "0003_used_namespaces.sql"} {
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		set[name] = &fstest.MapFile{Data: data}
	}
	testPGOpenSet(t, url, set).Close()

	conn := pgtest.Conn(t, url)
	insert := func(kind, status string) int64 {
		t.Helper()
		var id int64
		err := conn.QueryRow(t.Context(), `INSERT INTO analyses
			(environment, kind, status, fingerprint, pr_repo_url, pr_number, created_at, document,
				path_format, path_dictionary)
			VALUES ('lab', $1, $2, 'f', CASE WHEN $1 = 'pr' THEN 'repo'::bytea END,
				CASE WHEN $1 = 'pr' THEN 7 END, now(), '{}', 1, 'd') RETURNING id`, kind, status).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		packetsExec(t, conn, `INSERT INTO analysis_path_sets VALUES ($1, 'a', 'body')`, id)
		return id
	}
	insert("baseline", "done")
	insert("pr", "partial")
	// The highest ID ever given belongs to a row that is already gone.
	last := insert("baseline", "failed")
	packetsExec(t, conn, `DELETE FROM analyses WHERE id = $1`, last)
	packetsExec(t, conn, `INSERT INTO read_bodies VALUES ('digest-1', '{"objects":[],"problems":[]}'),
		('digest-2', '{"objects":[],"problems":[]}')`)
	packetsExec(t, conn, `INSERT INTO reads (source, pull_request, revision, digest, contract_version,
			read_started_at, read_finished_at, last_complete_at)
		VALUES ('shop/a', 0, 'rev-1', 'digest-1', 1, '2030-01-01Z', '2030-01-02Z', '2030-01-03Z'),
			('shop/a', 0, 'rev-2', 'digest-2', 1, '2030-02-01Z', '2030-02-02Z', '2030-02-03Z')`)
	columns := func() []string {
		return testPGStrings(t, conn, `SELECT table_name || '.' || column_name || ' ' || data_type || ' ' || is_nullable
			FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name IN ('analyses', 'reads', 'read_bodies') AND column_name <> 'last_used_at'
			ORDER BY table_name, ordinal_position`)
	}
	rows := func() []string {
		return testPGStrings(t, conn, `SELECT r::text FROM reads r
			UNION ALL SELECT (b.digest, b.body)::text FROM read_bodies b ORDER BY 1`)
	}
	wantColumns, wantRows := columns(), rows()

	s := testPGOpenClock(t, url, time.Now)
	if got := testPGVersions(t, conn); !slices.Equal(got, []string{"1", "2", "3", "4", "5", "6"}) {
		t.Errorf("versions = %v, want [1 2 3 4 5 6]", got)
	}
	for _, table := range []string{"analyses", "analysis_path_sets", "analysis_records"} {
		if n := testPGCount(t, conn, table); n != 0 {
			t.Errorf("%d rows in %s, want none", n, table)
		}
	}
	if got := columns(); !slices.Equal(got, wantColumns) {
		t.Errorf("columns = %v, were %v", got, wantColumns)
	}
	if got := rows(); !slices.Equal(got, wantRows) {
		t.Errorf("reads = %v, were %v", got, wantRows)
	}
	if got := testPGList(t, s); len(got) != 0 {
		t.Errorf("records = %+v, want none", got)
	}
	if id := testPGSave(t, s, storetest.Lab()); int64(id) <= last {
		t.Errorf("new ID %d, want more than %d", id, last)
	}
}
