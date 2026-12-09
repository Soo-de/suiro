package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
)

const testLiveStoreKey = "SUIRO_DATABASE_URL"

// testLiveStoreMarker is a password no error or log line may repeat.
func testLiveStoreMarker() string { return strings.Join([]string{"zq", "marker", "5512"}, "-") }

// testLiveStoreMarkedURL is built from parts, so that no source line looks like
// a credential.
func testLiveStoreMarkedURL(host string) string {
	return "postgres" + "://" + "suiro" + ":" + testLiveStoreMarker() + "@" + host + "/suiro_test?sslmode=disable"
}

// testLiveStoreText is everything logged so far.
func testLiveStoreText(l *testServerLog) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// testLiveStoreLines returns the records whose line contains part.
func testLiveStoreLines(t *testing.T, l *testServerLog, part string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(testLiveStoreText(l), "\n") {
		if !strings.Contains(line, part) {
			continue
		}
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, r)
	}
	return out
}

// testLiveStoreStart is testLiveStart with a log that keeps debug records, which
// is where a skipped analysis shows.
func testLiveStoreStart(t *testing.T, cfg config.Server) *testLiveRun {
	t.Helper()
	r := &testLiveRun{
		cfg: cfg, base: "http://" + cfg.HTTPAddr, log: &testServerLog{},
		git: fakeLiveNewCollector(), clock: fakeLiveNewClock(), client: testServeClient(),
		done: make(chan error, 1),
	}
	log := slog.New(slog.NewJSONHandler(r.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go func() { r.done <- serveLive(ctx, cfg, r.git, r.clock, log) }()
	t.Cleanup(func() {
		cancel()
		if !r.ended {
			select {
			case err := <-r.done:
				if err != nil {
					t.Errorf("serveLive returned %v after its context was cancelled, want nil", err)
				}
			case <-time.After(testLiveWait):
				t.Error("serveLive did not return after its context was cancelled")
			}
		}
	})
	deadline := time.After(testLiveWait)
	for len(r.log.records(t, "serving")) == 0 {
		select {
		case err := <-r.done:
			r.ended = true
			t.Fatalf("serveLive returned before serving: %v", err)
		case <-deadline:
			t.Fatal("serveLive never started serving")
		case <-time.After(5 * time.Millisecond):
		}
	}
	return r
}

func TestLiveStoreMemoryWarnsOnce(t *testing.T) {
	r := testLiveStart(t, testLiveConfig(t, testLiveRegistrations("deploy")))
	env := r.analyze(t, testLiveHasBaseline)
	testLiveSummary(t, r, env.Baseline.ID)
	if err := r.stop(t); err != nil {
		t.Errorf("serveLive returned %v, want nil", err)
	}
	named := testLiveStoreLines(t, r.log, testLiveStoreKey)
	if len(named) != 1 || named[0]["level"] != "WARN" {
		t.Errorf("records naming %s = %v, want one warning", testLiveStoreKey, named)
	}
}

// testLiveStoreFails runs serveLive with the address held, and checks that it
// fails before binding, names the setting and repeats no password.
func testLiveStoreFails(t *testing.T, databaseURL string) {
	t.Helper()
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.DatabaseURL = databaseURL
	taken := testServeListen(t, "127.0.0.1:0")
	cfg.HTTPAddr = taken.Addr().String()
	log := &testServerLog{}
	// Longer than the 15 s connect timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	err := serveLive(ctx, cfg, fakeLiveNewCollector(), fakeLiveNewClock(), log.logger())
	if ctx.Err() != nil {
		t.Fatalf("serveLive ran until the test's deadline: %v", ctx.Err())
	}
	if err == nil {
		t.Fatal("serveLive returned nil, want an error")
	}
	if strings.Contains(err.Error(), testLiveStoreMarker()) {
		t.Fatal("the error holds the password")
	}
	if !strings.Contains(err.Error(), testLiveStoreKey) {
		t.Errorf("error %q does not name %s", err, testLiveStoreKey)
	}
	if strings.Contains(err.Error(), "address already in use") {
		t.Errorf("serveLive tried to bind: %v", err)
	}
	if strings.Contains(testLiveStoreText(log), testLiveStoreMarker()) {
		t.Error("the log holds the password")
	}
	if got := log.records(t, "serving"); len(got) != 0 {
		t.Errorf("the server served: %v", got)
	}
	if err := taken.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLiveStoreFailureStopsTheStart(t *testing.T) {
	for name, databaseURL := range map[string]string{
		"unparseable": testLiveStoreMarkedURL("127.0.0.1:notaport"),
		"unreachable": testLiveStoreMarkedURL("127.0.0.1:1"),
	} {
		t.Run(name, func(t *testing.T) { testLiveStoreFails(t, databaseURL) })
	}
}

func TestLiveStoreNewerSchemaStopsTheStart(t *testing.T) {
	databaseURL := pgtest.URL(t)
	_, err := pgtest.Conn(t, databaseURL).Exec(t.Context(),
		`CREATE TABLE schema_migrations (version integer PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());
		INSERT INTO schema_migrations (version) VALUES (1), (99)`)
	if err != nil {
		t.Fatalf("make a newer schema: %v", err)
	}
	// The test database trusts loopback, so the added password changes nothing.
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal("the test URL does not parse")
	}
	u.User = url.UserPassword(u.User.Username(), testLiveStoreMarker())
	testLiveStoreFails(t, u.String())
}

func TestLiveStoreRunServerReturnsTheFailure(t *testing.T) {
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.GitCollectorAddr = testServeFreeAddr(t)
	cfg.Live.DatabaseURL = testLiveStoreMarkedURL("127.0.0.1:1")
	done := make(chan error, 1)
	log := &testServerLog{}
	go func() { done <- RunServer(t.Context(), cfg, log.logger()) }()
	err := testServeReturn(t, done)
	if err == nil {
		t.Fatal("RunServer returned nil, want an error")
	}
	if strings.Contains(err.Error(), testLiveStoreMarker()) || strings.Contains(testLiveStoreText(log), testLiveStoreMarker()) {
		t.Fatal("the password shows in the error or the log")
	}
	if !strings.Contains(err.Error(), testLiveStoreKey) {
		t.Errorf("error %q does not name %s", err, testLiveStoreKey)
	}
}

// A database that accepts and never answers holds the start: nothing listens
// meanwhile, and cancelling ends it with nil.
func TestLiveStoreInterruptedStart(t *testing.T) {
	database := testServeListen(t, "127.0.0.1:0")
	accepted := make(chan net.Conn, 10)
	go func() {
		for {
			conn, err := database.Accept()
			if err != nil {
				close(accepted)
				return
			}
			accepted <- conn
		}
	}()
	t.Cleanup(func() {
		_ = database.Close()
		for conn := range accepted {
			_ = conn.Close()
		}
	})

	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.GitCollectorAddr = testServeFreeAddr(t)
	cfg.Live.DatabaseURL = testLiveStoreMarkedURL(database.Addr().String())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	log := &testServerLog{}
	go func() { done <- RunServer(ctx, cfg, log.logger()) }()

	select {
	case conn := <-accepted:
		t.Cleanup(func() { _ = conn.Close() })
	case err := <-done:
		t.Fatalf("RunServer returned before connecting to the database: %v", err)
	case <-time.After(testLiveWait):
		t.Fatal("RunServer never connected to the database")
	}
	if err := testServeListen(t, cfg.HTTPAddr).Close(); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := testServeReturn(t, done); err != nil {
		t.Errorf("RunServer returned %v, want nil", err)
	}
	if strings.Contains(testLiveStoreText(log), testLiveStoreMarker()) {
		t.Error("the log holds the password")
	}
}

// testLiveStoreWantQuiet checks that the log says results are in PostgreSQL and
// tells nothing about where.
func testLiveStoreWantQuiet(t *testing.T, r *testLiveRun, databaseURL string) {
	t.Helper()
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal("the test URL does not parse")
	}
	said := testLiveStoreLines(t, r.log, "PostgreSQL")
	if len(said) == 0 {
		t.Error("no log record says results are stored in PostgreSQL")
	}
	for _, rec := range said {
		for key := range rec {
			switch strings.ToLower(key) {
			case "url", "host", "user":
				t.Errorf("record %q has a %s field", rec["msg"], key)
			}
		}
	}
	text := testLiveStoreText(r.log)
	for what, part := range map[string]string{
		"the URL":    "postgres://",
		"the host":   u.Host,
		"the schema": u.Query().Get("search_path"),
	} {
		if strings.Contains(text, part) {
			t.Errorf("the log holds %s", what)
		}
	}
	if got := testLiveStoreLines(t, r.log, testLiveStoreKey); len(got) != 0 {
		t.Errorf("records naming %s with a database configured: %v", testLiveStoreKey, got)
	}
}

func TestLiveStoreBaselineSurvivesARestart(t *testing.T) {
	databaseURL := pgtest.URL(t)
	config := func() config.Server {
		cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
		cfg.Live.DatabaseURL = databaseURL
		return cfg
	}
	summary := func(r *testLiveRun, env api.Environment) string {
		path := fmt.Sprintf("/api/v1/analyses/%d", env.Baseline.ID)
		return string(r.get(t, "getAnalysis", path, http.StatusOK))
	}

	first := testLiveStoreStart(t, config())
	env := first.analyze(t, testLiveHasBaseline)
	id, wantSummary := env.Baseline.ID, summary(first, env)
	wantPath := testLiveFirstPath(t, first, id)
	if err := first.stop(t); err != nil {
		t.Fatalf("first run: serveLive returned %v, want nil", err)
	}
	testLiveStoreWantQuiet(t, first, databaseURL)

	second := testLiveStoreStart(t, config())
	// Nothing has been published to this run yet.
	env = second.lab(t)
	if env.Baseline == nil || env.Baseline.ID != id || env.LatestAttempt != nil {
		t.Fatalf("lab after the restart = %+v, want baseline %d and no latestAttempt", env, id)
	}
	if got := summary(second, env); got != wantSummary {
		t.Errorf("summary after the restart:\ngot  %s\nwant %s", got, wantSummary)
	}
	if got := testLiveFirstPath(t, second, id); got != wantPath {
		t.Errorf("first path after the restart = %s, want %s", got, wantPath)
	}

	// The worker runs on the same content, and says it has nothing to do.
	env = second.analyze(t, func(api.Environment) bool {
		return len(second.log.records(t, "baseline unchanged"))+len(second.log.records(t, "baseline saved")) > 0
	})
	if got := second.log.records(t, "baseline saved"); len(got) != 0 {
		t.Errorf("the second run saved a baseline: %v", got)
	}
	env = second.lab(t)
	if env.Baseline == nil || env.Baseline.ID != id || env.LatestAttempt != nil {
		t.Errorf("lab after the worker ran = %+v, want baseline %d still", env, id)
	}
	if err := second.stop(t); err != nil {
		t.Errorf("second run: serveLive returned %v, want nil", err)
	}
	testLiveStoreWantQuiet(t, second, databaseURL)

	var analyses int
	if err := pgtest.Conn(t, databaseURL).QueryRow(t.Context(), `SELECT count(*) FROM analyses`).Scan(&analyses); err != nil {
		t.Fatalf("count: %v", err)
	}
	if analyses != 1 {
		t.Errorf("%d analyses stored, want 1", analyses)
	}
}

// testLiveStoreNamed returns databaseURL with its schema's name as
// application_name, and a count of the connections open under that name.
func testLiveStoreNamed(t *testing.T, databaseURL string) (string, func() int) {
	t.Helper()
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal("the test URL does not parse")
	}
	q := u.Query()
	name := q.Get("search_path")
	q.Set("application_name", name)
	u.RawQuery = q.Encode()

	conn := pgtest.Conn(t, databaseURL)
	return u.String(), func() int {
		t.Helper()
		var n int
		err := conn.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE application_name = $1`, name).Scan(&n)
		if err != nil {
			t.Fatalf("count connections: %v", err)
		}
		return n
	}
}

// testLiveStoreWantClosed waits for the count to reach zero: a backend leaves
// pg_stat_activity shortly after its client closes.
func testLiveStoreWantClosed(t *testing.T, connections func() int) {
	t.Helper()
	deadline := time.After(testLiveWait)
	for n := connections(); n != 0; n = connections() {
		select {
		case <-deadline:
			t.Fatalf("%d database connections remain after serveLive returned", n)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestLiveStoreClosedAtShutdown(t *testing.T) {
	databaseURL, connections := testLiveStoreNamed(t, pgtest.URL(t))
	cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
	cfg.Live.DatabaseURL = databaseURL
	r := testLiveStart(t, cfg)
	r.analyze(t, testLiveHasBaseline)
	if connections() == 0 {
		t.Fatal("the running server holds no database connection")
	}
	if err := r.stop(t); err != nil {
		t.Fatalf("serveLive returned %v, want nil", err)
	}
	testLiveStoreWantClosed(t, connections)
}

// A start that fails after the store opened closes it. The schema's migration
// table shows that it had opened, without which a count of zero says nothing.
func TestLiveStoreClosedAfterAFailedStart(t *testing.T) {
	for name, spoil := range map[string]func(*testing.T, *config.Server){
		"registrations folder missing": func(_ *testing.T, c *config.Server) { c.Live.RegistrationsDir += ".missing" },
		// Listening is the one step the contract puts after the store.
		"address in use": func(t *testing.T, c *config.Server) {
			taken := testServeListen(t, "127.0.0.1:0")
			c.HTTPAddr = taken.Addr().String()
			// The cleanup keeps the listener reachable while serveLive runs: a
			// dropped one is closed by its finalizer, which frees the address.
			t.Cleanup(func() {
				if err := taken.Close(); err != nil {
					t.Error(err)
				}
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			schemaURL := pgtest.URL(t)
			databaseURL, connections := testLiveStoreNamed(t, schemaURL)
			cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
			cfg.Live.DatabaseURL = databaseURL
			spoil(t, &cfg)

			ctx, cancel := context.WithTimeout(context.Background(), testLiveWait)
			defer cancel()
			err := serveLive(ctx, cfg, fakeLiveNewCollector(), fakeLiveNewClock(), (&testServerLog{}).logger())
			if err == nil || ctx.Err() != nil {
				t.Fatalf("serveLive returned %v (context: %v), want a start failure", err, ctx.Err())
			}
			var opened bool
			err = pgtest.Conn(t, schemaURL).QueryRow(t.Context(),
				`SELECT to_regclass('schema_migrations') IS NOT NULL`).Scan(&opened)
			if err != nil {
				t.Fatalf("look for the migration table: %v", err)
			}
			if !opened {
				t.Fatal("the start failed before the store opened")
			}
			testLiveStoreWantClosed(t, connections)
		})
	}
}
