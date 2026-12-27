package postgres

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Soo-de/suiro/db/migrations"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

// testPGSet is a migration set of the given files, name to SQL.
func testPGSet(files map[string]string) fstest.MapFS {
	set := fstest.MapFS{}
	for name, sql := range files {
		set[name] = &fstest.MapFile{Data: []byte(sql)}
	}
	return set
}

// fakePGReversed lists its directory backwards, which fs.ReadDir passes on
// as it is.
type fakePGReversed struct{ fstest.MapFS }

func (f fakePGReversed) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := f.MapFS.ReadDir(name)
	slices.Reverse(entries)
	return entries, err
}

// testPGMarker is a password no error or output may repeat.
func testPGMarker() string { return strings.Join([]string{"zq", "marker", "7731"}, "-") }

// testPGMarkedURL puts testPGMarker as the password of a URL to host. The URL
// is built from parts, so that no source line looks like a credential.
func testPGMarkedURL(host, rest string) string {
	return "postgres" + "://" + "suiro" + ":" + testPGMarker() + "@" + host + rest
}

func testPGClosedPortURL() string {
	return testPGMarkedURL("127.0.0.1:1", "/suiro_test?sslmode=disable")
}

// testPGCapture runs f and returns what it printed or logged.
func testPGCapture(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	printed := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		printed <- string(data)
	}()
	func() {
		stdout, stderr := os.Stdout, os.Stderr
		logger, output, flags := slog.Default(), log.Writer(), log.Flags()
		defer func() {
			os.Stdout, os.Stderr = stdout, stderr
			slog.SetDefault(logger)
			log.SetOutput(output)
			log.SetFlags(flags)
			_ = w.Close()
		}()
		os.Stdout, os.Stderr = w, w
		slog.SetDefault(slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})))
		f()
	}()
	out := <-printed
	_ = r.Close()
	return out
}

// testPGStrings returns the one text column of query's rows.
func testPGStrings(t *testing.T, conn *pgx.Conn, query string) []string {
	t.Helper()
	rows, err := conn.Query(t.Context(), query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return out
}

// testPGTables lists the tables of the connection's own schema.
func testPGTables(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	return testPGStrings(t, conn,
		`SELECT tablename::text FROM pg_tables WHERE schemaname = current_schema() ORDER BY tablename COLLATE "C"`)
}

// testPGApplied lists schema_migrations as "<version> <applied_at>".
func testPGApplied(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	return testPGStrings(t, conn,
		`SELECT version::text || ' ' || applied_at::text FROM schema_migrations ORDER BY version`)
}

func testPGVersions(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	return testPGStrings(t, conn, `SELECT version::text FROM schema_migrations ORDER BY schema_migrations.version`)
}

func testPGOpenSet(t *testing.T, url string, set fs.FS) *Store {
	t.Helper()
	s, err := open(t.Context(), url, time.Now, set)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// testPGWantError checks an error's prefix and that it carries no password.
func testPGWantError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	if !strings.HasPrefix(err.Error(), "postgres:") {
		t.Errorf("error %q does not start with postgres:", err)
	}
	if strings.Contains(err.Error(), testPGMarker()) {
		t.Error("the error holds the password")
	}
}

func TestLoadMigrationsOrder(t *testing.T) {
	set := testPGSet(map[string]string{
		"0001_one.sql":     "SELECT 1;",
		"0002_two_2.sql":   "SELECT 2;",
		"0003_3_three.sql": "SELECT 3;",
	})
	want := []migration{
		{version: 1, name: "0001_one.sql", sql: "SELECT 1;"},
		{version: 2, name: "0002_two_2.sql", sql: "SELECT 2;"},
		{version: 3, name: "0003_3_three.sql", sql: "SELECT 3;"},
	}
	for name, fsys := range map[string]fs.FS{"sorted listing": set, "reversed listing": fakePGReversed{set}} {
		t.Run(name, func(t *testing.T) {
			got, err := loadMigrations(fsys)
			if err != nil {
				t.Fatalf("loadMigrations: %v", err)
			}
			if !slices.Equal(got, want) {
				t.Errorf("migrations = %+v, want %+v", got, want)
			}
		})
	}
}

func TestLoadMigrationsEmbedded(t *testing.T) {
	got, err := loadMigrations(migrations.FS)
	if err != nil {
		t.Fatalf("loadMigrations: %v", err)
	}
	if len(got) != 6 || got[0].version != 1 || got[0].name != "0001_initial.sql" || got[0].sql == "" ||
		got[1].version != 2 || got[1].name != "0002_path_sets.sql" || got[1].sql == "" ||
		got[2].version != 3 || got[2].name != "0003_used_namespaces.sql" || got[2].sql == "" ||
		got[3].version != 4 || got[3].name != "0004_analysis_list.sql" || got[3].sql == "" ||
		got[4].version != 5 || got[4].name != "0005_events.sql" || got[4].sql == "" ||
		got[5].version != 6 || got[5].name != "0006_retention.sql" || got[5].sql == "" {
		t.Errorf("migrations = %d, want 0001_initial.sql, 0002_path_sets.sql, 0003_used_namespaces.sql, "+
			"0004_analysis_list.sql, 0005_events.sql and 0006_retention.sql", len(got))
	}
}

func testPGBadSets() map[string]fstest.MapFS {
	set := func(names ...string) fstest.MapFS {
		files := map[string]string{}
		for _, name := range names {
			files[name] = "CREATE TABLE never_made (n integer);"
		}
		return testPGSet(files)
	}
	return map[string]fstest.MapFS{
		"no files":               set(),
		"starts at 2":            set("0002_two.sql"),
		"version 0":              set("0000_zero.sql", "0001_one.sql"),
		"gap":                    set("0001_one.sql", "0003_three.sql"),
		"duplicate version":      set("0001_one.sql", "0001_other.sql"),
		"duplicate after a gap":  set("0001_one.sql", "0003_a.sql", "0003_b.sql"),
		"short number":           set("0001_one.sql", "2_two.sql"),
		"long number":            set("0001_one.sql", "00002_two.sql"),
		"no description":         set("0001_one.sql", "0002.sql"),
		"empty description":      set("0001_one.sql", "0002_.sql"),
		"upper case":             set("0001_one.sql", "0002_Two.sql"),
		"hyphen":                 set("0001_one.sql", "0002_two-b.sql"),
		"no number":              set("0001_one.sql", "schema.sql"),
		"the only file is badly": set("initial.sql"),
	}
}

func TestLoadMigrationsRejects(t *testing.T) {
	for name, set := range testPGBadSets() {
		t.Run(name, func(t *testing.T) {
			if _, err := loadMigrations(set); err == nil {
				t.Error("loadMigrations: no error")
			}
			// A closed port: reaching for the database would say connect.
			s, err := open(t.Context(), testPGClosedPortURL(), time.Now, set)
			if s != nil {
				s.Close()
			}
			testPGWantError(t, err)
			if strings.Contains(err.Error(), "connect") {
				t.Errorf("error %q: the database was reached before the set was checked", err)
			}
		})
	}
}

func TestOpenBadSetChangesNothing(t *testing.T) {
	url := pgtest.URL(t)
	s, err := open(t.Context(), url, time.Now, testPGBadSets()["gap"])
	if err == nil {
		s.Close()
		t.Fatal("open of a set with a gap: no error")
	}
	if tables := testPGTables(t, pgtest.Conn(t, url)); len(tables) != 0 {
		t.Errorf("tables = %v, want none", tables)
	}
}

func TestMigrateEmptySchema(t *testing.T) {
	_, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	want := []string{"analyses", "analysis_inputs", "analysis_path_sets", "analysis_records", "event_path_sets",
		"events", "read_bodies", "reads", "schema_migrations"}
	if got := testPGTables(t, conn); !slices.Equal(got, want) {
		t.Errorf("tables = %v, want %v", got, want)
	}
	if got := testPGVersions(t, conn); !slices.Equal(got, []string{"1", "2", "3", "4", "5", "6"}) {
		t.Errorf("versions = %v, want [1 2 3 4 5 6]", got)
	}
}

func TestMigrateSecondOpenAppliesNothing(t *testing.T) {
	first, url := testOpen(t)
	id, err := first.SaveAnalysis(t.Context(), storetest.Lab().ToModel(t))
	if err != nil {
		t.Fatalf("SaveAnalysis: %v", err)
	}
	conn := pgtest.Conn(t, url)
	before := testPGApplied(t, conn)

	second, err := Open(t.Context(), url, time.Now)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	t.Cleanup(second.Close)
	if after := testPGApplied(t, conn); !slices.Equal(after, before) {
		t.Errorf("schema_migrations = %v, was %v", after, before)
	}
	got, err := second.Analysis(t.Context(), id)
	if err != nil {
		t.Fatalf("Analysis(%d) on the second store: %v", id, err)
	}
	if got.ID != id || len(testPGAllPaths(t, second, id)) != len(storetest.Lab().Paths) {
		t.Errorf("analysis %d with %d paths, want %d with %d", got.ID, len(testPGAllPaths(t, second, id)), id, len(storetest.Lab().Paths))
	}
}

func TestMigrateAppliesOnlyPending(t *testing.T) {
	url := pgtest.URL(t)
	one := map[string]string{"0001_one.sql": "CREATE TABLE one (n integer);"}
	testPGOpenSet(t, url, testPGSet(one)).Close()
	// Version 1 would fail if it ran again; 2 and 3 only work in order.
	one["0002_two.sql"] = "CREATE TABLE two (n integer);"
	one["0003_three.sql"] = "ALTER TABLE two ADD COLUMN m integer; INSERT INTO two VALUES (1, 2);"
	testPGOpenSet(t, url, fakePGReversed{testPGSet(one)})

	conn := pgtest.Conn(t, url)
	if got := testPGVersions(t, conn); !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Errorf("versions = %v, want [1 2 3]", got)
	}
	if got := testPGStrings(t, conn, `SELECT n::text || m::text FROM two`); !slices.Equal(got, []string{"12"}) {
		t.Errorf("rows of two = %v, want [12]", got)
	}
}

func TestMigrateConcurrentOpens(t *testing.T) {
	// The sleep holds the first run open while the second one starts.
	slow := testPGSet(map[string]string{
		"0001_one.sql": "SELECT pg_sleep(0.3); CREATE TABLE one (n integer);",
		"0002_two.sql": "CREATE TABLE two (n integer);",
	})
	for name, c := range map[string]struct {
		set  fs.FS
		want []string
	}{
		"the build's set": {migrations.FS, []string{"1", "2", "3", "4", "5", "6"}},
		"a slow set":      {slow, []string{"1", "2"}},
	} {
		t.Run(name, func(t *testing.T) {
			url := pgtest.URL(t)
			ctx := t.Context()
			stores := make([]*Store, 2)
			errs := make([]error, 2)
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i := range stores {
				wg.Go(func() {
					<-start
					stores[i], errs[i] = open(ctx, url, time.Now, c.set)
				})
			}
			close(start)
			wg.Wait()
			for i, err := range errs {
				if err != nil {
					t.Errorf("open %d: %v", i, err)
					continue
				}
				t.Cleanup(stores[i].Close)
			}
			if got := testPGVersions(t, pgtest.Conn(t, url)); !slices.Equal(got, c.want) {
				t.Errorf("versions = %v, want %v", got, c.want)
			}
		})
	}
}

func TestMigrateNewerSchema(t *testing.T) {
	url := pgtest.URL(t)
	files := map[string]string{
		"0001_one.sql":   "CREATE TABLE one (n integer);",
		"0002_two.sql":   "CREATE TABLE two (n integer);",
		"0003_three.sql": "CREATE TABLE three (n integer);",
	}
	testPGOpenSet(t, url, testPGSet(files)).Close()
	conn := pgtest.Conn(t, url)
	if _, err := conn.Exec(t.Context(), `INSERT INTO schema_migrations (version) VALUES (47)`); err != nil {
		t.Fatalf("insert a later version: %v", err)
	}
	tables, applied := testPGTables(t, conn), testPGApplied(t, conn)

	// A build one migration ahead of version 3 still is behind 47.
	files["0004_four.sql"] = "CREATE TABLE four (n integer);"
	s, err := open(t.Context(), url, time.Now, testPGSet(files))
	if err == nil {
		s.Close()
		t.Fatal("open of a newer schema: no error")
	}
	testPGWantError(t, err)
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Errorf("error = %v, want ErrSchemaTooNew", err)
	}
	text := strings.ReplaceAll(err.Error(), ErrSchemaTooNew.Error(), "")
	if !strings.Contains(text, "47") || !strings.Contains(text, "4") {
		t.Errorf("error %q does not name versions 47 and 4", err)
	}
	if got := testPGTables(t, conn); !slices.Equal(got, tables) {
		t.Errorf("tables = %v, were %v", got, tables)
	}
	if got := testPGApplied(t, conn); !slices.Equal(got, applied) {
		t.Errorf("schema_migrations = %v, was %v", got, applied)
	}
}

func TestOpenNewerSchema(t *testing.T) {
	first, url := testOpen(t)
	first.Close()
	conn := pgtest.Conn(t, url)
	if _, err := conn.Exec(t.Context(), `INSERT INTO schema_migrations (version) VALUES (58)`); err != nil {
		t.Fatalf("insert a later version: %v", err)
	}
	s, err := Open(t.Context(), url, time.Now)
	if err == nil {
		s.Close()
		t.Fatal("Open of a newer schema: no error")
	}
	if !errors.Is(err, ErrSchemaTooNew) {
		t.Errorf("error = %v, want ErrSchemaTooNew", err)
	}
	if !strings.Contains(err.Error(), "58") || !strings.Contains(err.Error(), "6") {
		t.Errorf("error %q does not name versions 58 and 6", err)
	}
	if got := testPGVersions(t, conn); !slices.Equal(got, []string{"1", "2", "3", "4", "5", "6", "58"}) {
		t.Errorf("versions = %v, want [1 2 3 4 5 6 58]", got)
	}
}

func TestMigrateFailedFileLeavesNothing(t *testing.T) {
	url := pgtest.URL(t)
	set := testPGSet(map[string]string{
		"0001_one.sql": "CREATE TABLE one (n integer);",
		"0002_two.sql": "CREATE TABLE two (n no_such_type);",
	})
	s, err := open(t.Context(), url, time.Now, set)
	if err == nil {
		s.Close()
		t.Fatal("open with a failing migration: no error")
	}
	testPGWantError(t, err)
	conn := pgtest.Conn(t, url)
	tables := testPGTables(t, conn)
	if slices.Contains(tables, "one") || slices.Contains(tables, "two") {
		t.Errorf("tables = %v, want neither one nor two", tables)
	}
	if slices.Contains(tables, "schema_migrations") {
		if got := testPGVersions(t, conn); len(got) != 0 {
			t.Errorf("versions = %v, want none", got)
		}
	}
	// The failed run holds no lock: a good set applies afterwards.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	good, err := Open(ctx, url, time.Now)
	if err != nil {
		t.Fatalf("Open after a failed run: %v", err)
	}
	good.Close()
}

func TestMigrateFailedUpgradeKeepsTheSchema(t *testing.T) {
	url := pgtest.URL(t)
	files := map[string]string{"0001_one.sql": "CREATE TABLE one (n integer);"}
	testPGOpenSet(t, url, testPGSet(files)).Close()
	conn := pgtest.Conn(t, url)
	tables, applied := testPGTables(t, conn), testPGApplied(t, conn)

	files["0002_two.sql"] = "CREATE TABLE two (n integer);"
	files["0003_three.sql"] = "INSERT INTO no_such_table VALUES (1);"
	s, err := open(t.Context(), url, time.Now, testPGSet(files))
	if err == nil {
		s.Close()
		t.Fatal("open with a failing migration: no error")
	}
	if got := testPGTables(t, conn); !slices.Equal(got, tables) {
		t.Errorf("tables = %v, were %v", got, tables)
	}
	if got := testPGApplied(t, conn); !slices.Equal(got, applied) {
		t.Errorf("schema_migrations = %v, was %v", got, applied)
	}
}

func TestOpenUnparseableURL(t *testing.T) {
	for name, bad := range map[string]string{
		"port":          testPGMarkedURL("127.0.0.1:notaport", "/suiro_test"),
		"open bracket":  testPGMarkedURL("[::1", "/suiro_test"),
		"sslmode":       testPGMarkedURL("127.0.0.1:1", "/suiro_test?sslmode=sometimes"),
		"keyword value": "host=127.0.0.1 port=abc password" + "=" + testPGMarker(),
	} {
		t.Run(name, func(t *testing.T) {
			var s *Store
			var err error
			printed := testPGCapture(t, func() { s, err = Open(t.Context(), bad, time.Now) })
			if err == nil {
				s.Close()
				t.Fatal("no error")
			}
			if got, want := err.Error(), "postgres: the connection string does not parse"; got != want {
				// The text may hold the password, so it is not printed.
				t.Errorf("error text differs from %q (password in it: %t)", want, strings.Contains(got, testPGMarker()))
			}
			if errors.Unwrap(err) != nil {
				t.Error("the parse error is wrapped")
			}
			if strings.Contains(printed, testPGMarker()) {
				t.Error("the output holds the password")
			}
		})
	}
}

func TestOpenConnectionFailure(t *testing.T) {
	wantFailure := func(t *testing.T, bad string) {
		t.Helper()
		var s *Store
		var err error
		start := time.Now()
		printed := testPGCapture(t, func() { s, err = Open(t.Context(), bad, time.Now) })
		if err == nil {
			s.Close()
			t.Fatal("no error")
		}
		// The connect timeout is 15 s; the rest is slack.
		if took := time.Since(start); took > 20*time.Second {
			t.Errorf("Open took %v", took)
		}
		testPGWantError(t, err)
		if !strings.Contains(err.Error(), "connect") {
			t.Errorf("error %q does not say connect", err)
		}
		if strings.Contains(err.Error(), bad) {
			t.Error("the error holds the connection string")
		}
		if strings.Contains(printed, testPGMarker()) {
			t.Error("the output holds the password")
		}
	}

	t.Run("closed port", func(t *testing.T) { wantFailure(t, testPGClosedPortURL()) })
	t.Run("no such database", func(t *testing.T) {
		u, err := url.Parse(pgtest.URL(t))
		if err != nil {
			t.Fatal("the test URL does not parse")
		}
		u.User = url.UserPassword(u.User.Username(), testPGMarker())
		u.Path = "/suiro_no_such_database"
		wantFailure(t, u.String())
	})
}

func TestOpenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	wantCanceled := func(t *testing.T, target string) {
		t.Helper()
		s, err := Open(ctx, target, time.Now)
		if err == nil {
			s.Close()
			t.Fatal("no error")
		}
		testPGWantError(t, err)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want context.Canceled", err)
		}
	}
	t.Run("closed port", func(t *testing.T) { wantCanceled(t, testPGClosedPortURL()) })
	t.Run("reachable database", func(t *testing.T) {
		url := pgtest.URL(t)
		wantCanceled(t, url)
		if tables := testPGTables(t, pgtest.Conn(t, url)); len(tables) != 0 {
			t.Errorf("tables = %v, want none", tables)
		}
	})
}

// testPGNamed gives target an application_name of its own and returns both.
func testPGNamed(t *testing.T, target string) (named, name string) {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal("the test URL does not parse")
	}
	name = "suiro_t_" + rand.Text()
	q := u.Query()
	q.Set("application_name", name)
	u.RawQuery = q.Encode()
	return u.String(), name
}

func testPGConnections(t *testing.T, conn *pgx.Conn, name string) int {
	t.Helper()
	var n int
	err := conn.QueryRow(t.Context(),
		`SELECT count(*) FROM pg_stat_activity WHERE application_name = $1`, name).Scan(&n)
	if err != nil {
		t.Fatalf("count connections: %v", err)
	}
	return n
}

// testPGWantNoConnections waits for the server to see every connection of name
// gone, which takes a moment after the client closes it.
func testPGWantNoConnections(t *testing.T, conn *pgx.Conn, name string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		n := testPGConnections(t, conn, name)
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("%d connections left open", n)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Without this, a count of 0 after a failed Open could mean that the name never
// reaches the server.
func TestOpenConnectionsCarryTheApplicationName(t *testing.T) {
	url := pgtest.URL(t)
	named, name := testPGNamed(t, url)
	conn := pgtest.Conn(t, url)
	s, err := Open(t.Context(), named, time.Now)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(s.Close)
	if _, err := s.SaveAnalysis(t.Context(), storetest.Lab().ToModel(t)); err != nil {
		t.Fatalf("SaveAnalysis: %v", err)
	}
	if n := testPGConnections(t, conn, name); n == 0 {
		t.Error("no connection under the URL's application_name")
	}
	s.Close()
	testPGWantNoConnections(t, conn, name)
}

func TestOpenFailureLeavesNoConnection(t *testing.T) {
	t.Run("newer schema", func(t *testing.T) {
		first, url := testOpen(t)
		first.Close()
		conn := pgtest.Conn(t, url)
		if _, err := conn.Exec(t.Context(), `INSERT INTO schema_migrations (version) VALUES (58)`); err != nil {
			t.Fatalf("insert a later version: %v", err)
		}
		named, name := testPGNamed(t, url)
		s, err := Open(t.Context(), named, time.Now)
		if err == nil {
			s.Close()
			t.Fatal("Open of a newer schema: no error")
		}
		if !errors.Is(err, ErrSchemaTooNew) {
			t.Fatalf("error = %v, want ErrSchemaTooNew", err)
		}
		testPGWantNoConnections(t, conn, name)
	})
	t.Run("failing migration", func(t *testing.T) {
		url := pgtest.URL(t)
		conn := pgtest.Conn(t, url)
		named, name := testPGNamed(t, url)
		s, err := open(t.Context(), named, time.Now, testPGSet(map[string]string{
			"0001_one.sql": "CREATE TABLE one (n integer);",
			"0002_two.sql": "CREATE TABLE two (n no_such_type);",
		}))
		if err == nil {
			s.Close()
			t.Fatal("open with a failing migration: no error")
		}
		testPGWantNoConnections(t, conn, name)
	})
}

func TestOpenCloseTwice(t *testing.T) {
	s, _ := testOpen(t)
	s.Close()
	s.Close() // testOpen's cleanup closes a third time
}
