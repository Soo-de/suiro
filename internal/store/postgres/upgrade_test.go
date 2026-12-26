package postgres

import (
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Soo-de/suiro/db/migrations"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// A database of version 1 with analyses, their rows and reads loses every
// analysis and no read, and IDs go on from where they were.
func TestUpgradeFromVersionOne(t *testing.T) {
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
			(environment, kind, status, fingerprint, pr_repo_url, pr_number, created_at, document)
			VALUES ('lab', $1, $2, 'f', CASE WHEN $1 = 'pr' THEN 'repo'::bytea END,
				CASE WHEN $1 = 'pr' THEN 7 END, now(), '{}') RETURNING id`, kind, status).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO analysis_endpoints VALUES ($1, 'a', 'shop', '{}')`, id)
		exec(`INSERT INTO analysis_paths VALUES ($1, 'a', 'b', 'tcp', 80, 80, 'allow', '{}')`, id)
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
	var analyses, reads, bodies int
	err = conn.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM analyses),
		(SELECT count(*) FROM reads), (SELECT count(*) FROM read_bodies)`).Scan(&analyses, &reads, &bodies)
	if err != nil || analyses != 0 || reads != 2 || bodies != 2 {
		t.Errorf("analyses, reads, bodies = %d, %d, %d, %v; want 0, 2, 2", analyses, reads, bodies, err)
	}
	if _, err := s.LatestBaselineAttempt(t.Context(), "lab"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("LatestBaselineAttempt: %v, want ErrNotFound", err)
	}
	key := model.ReadKey{Source: "shop/a"}
	for _, d := range []model.Digest{"digest-1", "digest-2"} {
		if _, err := s.Snapshot(t.Context(), key, d); err != nil {
			t.Errorf("Snapshot(%s): %v", d, err)
		}
	}
	records := testPGRecords(t, s)
	if len(records) != 1 || records[0].Revision != "rev-2" || records[0].Digest != "digest-2" {
		t.Errorf("latest reads = %+v, want rev-2 of shop/a", records)
	}

	id := testPGSave(t, s, storetest.Lab())
	if int64(id) <= last {
		t.Errorf("new ID %d, want more than %d", id, last)
	}
	testPGWantSame(t, "paths", testPGAllPaths(t, s, id), storetest.Lab().Paths)
}
