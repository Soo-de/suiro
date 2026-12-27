package postgres

import (
	"errors"
	"io/fs"
	"maps"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Soo-de/suiro/db/migrations"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// A database of version 2 with analyses and reads loses every analysis and no
// read, and IDs go on from where they were.
func TestUpgradeFromVersionTwo(t *testing.T) {
	url := pgtest.URL(t)
	set := fstest.MapFS{}
	for _, name := range []string{"0001_initial.sql", "0002_path_sets.sql"} {
		data, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		set[name] = &fstest.MapFile{Data: data}
	}
	testPGOpenSet(t, url, set).Close()

	conn := pgtest.Conn(t, url)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(t.Context(), sql, args...); err != nil {
			t.Fatal(err)
		}
	}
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
		exec(`INSERT INTO analysis_path_sets VALUES ($1, 'a', 'body')`, id)
		return id
	}
	insert("baseline", "done")
	insert("pr", "partial")
	// The highest ID ever given belongs to a row that is already gone.
	last := insert("baseline", "failed")
	exec(`DELETE FROM analyses WHERE id = $1`, last)
	exec(`INSERT INTO read_bodies VALUES ('digest-1', '{"objects":[],"problems":[]}'),
		('digest-2', '{"objects":[],"problems":[]}')`)
	exec(`INSERT INTO reads (source, pull_request, revision, digest, contract_version,
			read_started_at, read_finished_at, last_complete_at)
		VALUES ('shop/a', 0, 'rev-1', 'digest-1', 1, '2030-01-01Z', '2030-01-02Z', '2030-01-03Z'),
			('shop/a', 0, 'rev-2', 'digest-2', 1, '2030-02-01Z', '2030-02-02Z', '2030-02-03Z')`)

	s := testPGOpenClock(t, url, time.Now)
	if got := testPGVersions(t, conn); !slices.Equal(got, []string{"1", "2", "3", "4", "5", "6"}) {
		t.Errorf("versions = %v, want [1 2 3 4 5 6]", got)
	}
	var analyses, packets, reads, bodies int
	err := conn.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM analyses),
		(SELECT count(*) FROM analysis_path_sets), (SELECT count(*) FROM reads),
		(SELECT count(*) FROM read_bodies)`).Scan(&analyses, &packets, &reads, &bodies)
	if err != nil || analyses != 0 || packets != 0 || reads != 2 || bodies != 2 {
		t.Errorf("analyses, packets, reads, bodies = %d, %d, %d, %d, %v; want 0, 0, 2, 2",
			analyses, packets, reads, bodies, err)
	}
	if _, err := s.LatestBaselineAttempt(t.Context(), "lab"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("LatestBaselineAttempt: %v, want ErrNotFound", err)
	}
	for _, d := range []model.Digest{"digest-1", "digest-2"} {
		if _, err := s.Snapshot(t.Context(), model.ReadKey{Source: "shop/a"}, d); err != nil {
			t.Errorf("Snapshot(%s): %v", d, err)
		}
	}
	if id := testPGSave(t, s, storetest.Lab()); int64(id) <= last {
		t.Errorf("new ID %d, want more than %d", id, last)
	}
}

func TestAnalysisKeepsUsedNamespaces(t *testing.T) {
	s, _ := testOpen(t)
	l := storetest.Lab()
	want := map[model.SourceID][]string{"shop/a": {"a", "b"}, "shop/b": {"c"}}
	l.UsedNamespaces = want
	id := testPGSave(t, s, l)
	got, err := s.Analysis(t.Context(), id)
	if err != nil || !maps.EqualFunc(got.UsedNamespaces, want, slices.Equal[[]string]) {
		t.Errorf("Analysis: UsedNamespaces = %v, %v; want %v", got.UsedNamespaces, err, want)
	}
}
