package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

const testPGRepo = "https://github.com/example/shop"

func testPGOpenClock(t *testing.T, url string, clock func() time.Time) *Store {
	t.Helper()
	s, err := Open(t.Context(), url, clock)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

func testPGSave(t *testing.T, s *Store, a testutil.Listed) model.AnalysisID {
	t.Helper()
	id, err := s.SaveAnalysis(t.Context(), a.ToModel(t))
	if err != nil {
		t.Fatalf("SaveAnalysis: %v", err)
	}
	return id
}

func testPGRead(t *testing.T, s *Store, id model.AnalysisID) model.Analysis {
	t.Helper()
	a, err := s.Analysis(t.Context(), id)
	if err != nil {
		t.Fatalf("Analysis(%d): %v", id, err)
	}
	return a
}

// testPGAllPaths reads every path of analysis id through Paths.
func testPGAllPaths(t *testing.T, s *Store, id model.AnalysisID) []model.Path {
	t.Helper()
	page, err := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{Limit: 1 << 20})
	if err != nil || page.More {
		t.Fatalf("Paths(%d): More = %t, error = %v", id, page.More, err)
	}
	return page.Paths
}

// testPGWhole is a, a read of s, with the paths it must come without.
func testPGWhole(t *testing.T, s *Store, read model.Analysis) testutil.Listed {
	t.Helper()
	a := testutil.List(t, read)
	if a.Paths != nil {
		t.Errorf("analysis %d was read with %d paths, want nil", a.ID, len(a.Paths))
	}
	a.Paths = testPGAllPaths(t, s, a.ID)
	return a
}

func testPGJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return string(data)
}

// testPGWantSame compares two values by their JSON.
func testPGWantSame(t *testing.T, what string, got, want any) {
	t.Helper()
	if g, w := testPGJSON(t, got), testPGJSON(t, want); g != w {
		t.Errorf("%s:\ngot  %s\nwant %s", what, g, w)
	}
}

// testPGWantPage reads one page and checks its paths and More.
func testPGWantPage(t *testing.T, s *Store, id model.AnalysisID, f store.PathFilter, p store.Page,
	want []model.Path, more bool,
) {
	t.Helper()
	page, err := s.Paths(t.Context(), id, f, p)
	if err != nil {
		t.Fatalf("Paths: %v", err)
	}
	if len(want) == 0 {
		if len(page.Paths) != 0 {
			t.Errorf("%d paths, want none", len(page.Paths))
		}
	} else {
		testPGWantSame(t, "paths", page.Paths, want)
	}
	if page.More != more {
		t.Errorf("More = %t, want %t", page.More, more)
	}
}

func testPGPullRequest(number int) testutil.Listed {
	a := storetest.Lab()
	a.Kind = model.AnalysisPullRequest
	a.PullRequest = &model.PullRequest{
		RepoURL: testPGRepo, Number: number, HeadSHA: "head", MergeSHA: "merge", TargetBranch: "main",
	}
	return a
}

func testPGKey(name string) model.EndpointKey {
	return model.EndpointKey("k8s:apps/Deployment/shop/" + name)
}

func testPGPorts(protocol model.Protocol, from, to uint16) model.PortRange {
	return model.PortRange{Protocol: protocol, From: from, To: to}
}

func testPGPath(source, destination string, ports model.PortRange) model.Path {
	return model.Path{
		Key:     model.PathKey{Source: testPGKey(source), Destination: testPGKey(destination), Ports: ports},
		Verdict: model.Deny,
	}
}

// testPGAnalysis is a valid baseline with a workload per name, in the given
// order, which must be byte order, and the given paths.
func testPGAnalysis(t *testing.T, names []string, paths []model.Path) testutil.Listed {
	t.Helper()
	a := storetest.Lab()
	a.Endpoints = nil
	for _, name := range names {
		a.Endpoints = append(a.Endpoints, model.Endpoint{
			Key: testPGKey(name), Kind: model.EndpointKindWorkload, Namespace: "shop", Name: name,
			Classes: []model.PlacementClass{{Name: model.ClassCluster}},
		})
	}
	a.Paths = paths
	if err := a.Validate(); err != nil {
		t.Fatalf("the fixture is invalid: %v", err)
	}
	return a
}

// testPGFixedClock is an instant east of UTC with digits below a microsecond
// that rounding and truncating treat differently.
func testPGFixedClock() time.Time {
	return time.Date(2026, 3, 4, 1, 30, 5, 123456789, time.FixedZone("east", 3*60*60))
}

func TestCreatedAtFromTheClock(t *testing.T) {
	s := testPGOpenClock(t, pgtest.URL(t), testPGFixedClock)
	want := time.Date(2026, 3, 3, 22, 30, 5, 123456000, time.UTC)
	check := func(t *testing.T, call string, a model.Analysis, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", call, err)
		}
		if !a.CreatedAt.Equal(want) {
			t.Errorf("%s: CreatedAt = %v, want %v", call, a.CreatedAt, want)
		}
		if a.CreatedAt.Location() != time.UTC {
			t.Errorf("%s: location = %v, want time.UTC", call, a.CreatedAt.Location())
		}
	}
	id := testPGSave(t, s, storetest.Lab())
	testPGSave(t, s, testPGPullRequest(7))

	got, err := s.Analysis(t.Context(), id)
	check(t, "Analysis", got, err)
	got, err = s.LatestBaseline(t.Context(), "lab")
	check(t, "LatestBaseline", got, err)
	got, err = s.LatestBaselineAttempt(t.Context(), "lab")
	check(t, "LatestBaselineAttempt", got, err)
	got, err = s.LatestPullRequest(t.Context(), "lab", testPGRepo, 7)
	check(t, "LatestPullRequest", got, err)
}

// A clock set back gives a later save an earlier CreatedAt: the store takes the
// clock's time and never adjusts it to follow ID order.
func TestCreatedAtFollowsAClockSetBack(t *testing.T) {
	late := testPGFixedClock()
	early := late.Add(-time.Hour)
	wantClockTimes := func(t *testing.T, s *Store, first, second model.AnalysisID) {
		t.Helper()
		if second <= first {
			t.Fatalf("ID %d after %d", second, first)
		}
		for _, c := range []struct {
			id    model.AnalysisID
			clock time.Time
		}{{first, late}, {second, early}} {
			got := testPGRead(t, s, c.id).CreatedAt
			if want := c.clock.UTC().Truncate(time.Microsecond); !got.Equal(want) {
				t.Errorf("CreatedAt of %d = %v, want %v", c.id, got, want)
			}
			if got.Location() != time.UTC {
				t.Errorf("CreatedAt of %d: location = %v, want time.UTC", c.id, got.Location())
			}
		}
	}

	t.Run("one server", func(t *testing.T) {
		now := late
		s := testPGOpenClock(t, pgtest.URL(t), func() time.Time { return now })
		first := testPGSave(t, s, storetest.Lab())
		now = early
		wantClockTimes(t, s, first, testPGSave(t, s, storetest.Lab()))
	})
	t.Run("a second server behind the first", func(t *testing.T) {
		url := pgtest.URL(t)
		ahead := testPGOpenClock(t, url, func() time.Time { return late })
		behind := testPGOpenClock(t, url, func() time.Time { return early })
		first := testPGSave(t, ahead, storetest.Lab())
		wantClockTimes(t, behind, first, testPGSave(t, behind, testPGPullRequest(7)))
	})
}

func TestPathsDefaultAndLargeLimits(t *testing.T) {
	s, _ := testOpen(t)
	many := func(n int) []model.Path {
		paths := make([]model.Path, n)
		for i := range paths {
			port := uint16(i + 1)
			paths[i] = testPGPath("a", "b", testPGPorts(model.ProtocolTCP, port, port))
		}
		return paths
	}
	for _, c := range []struct {
		saved, limit, want int
		more               bool
	}{
		{199, 0, 199, false},
		{200, 0, 200, false},
		{201, 0, 200, true},
		{201, 500, 201, false},
		{201, math.MaxInt, 201, false},
		{201, math.MaxInt - 1, 201, false},
	} {
		t.Run(fmt.Sprintf("%d paths, limit %d", c.saved, c.limit), func(t *testing.T) {
			paths := many(c.saved)
			id := testPGSave(t, s, testPGAnalysis(t, []string{"a", "b"}, paths))
			testPGWantPage(t, s, id, store.PathFilter{}, store.Page{Limit: c.limit}, paths[:c.want], c.more)
			if c.limit == 0 && c.more {
				after := store.Page{After: paths[c.want-1].Key}
				testPGWantPage(t, s, id, store.PathFilter{}, after, paths[c.want:], false)
			}
		})
	}
}

func TestPathsByteOrder(t *testing.T) {
	s, _ := testOpen(t)
	// Byte order, which dictionary collations do not give.
	names := []string{"B", "a", "a-x", "aB", "a_x", "aa"}
	var paths []model.Path
	for _, source := range names {
		for _, destination := range names {
			if source != destination {
				paths = append(paths,
					testPGPath(source, destination, testPGPorts(model.ProtocolTCP, 80, 80)),
					testPGPath(source, destination, testPGPorts(model.ProtocolUDP, 53, 53)))
			}
		}
	}
	a := testPGAnalysis(t, names, paths)
	id := testPGSave(t, s, a)

	got := testPGRead(t, s, id)
	testPGWantSame(t, "endpoints", got.Endpoints, a.Endpoints)
	testPGWantSame(t, "paths of Analysis", testPGWhole(t, s, got).Paths, paths)
	testPGWantPage(t, s, id, store.PathFilter{}, store.Page{Limit: len(paths)}, paths, false)

	for limit := 1; limit <= len(paths); limit++ {
		var chain []model.Path
		page := store.Page{Limit: limit}
		for {
			got, err := s.Paths(t.Context(), id, store.PathFilter{}, page)
			if err != nil {
				t.Fatalf("limit %d: Paths: %v", limit, err)
			}
			chain = append(chain, got.Paths...)
			if !got.More {
				break
			}
			if len(got.Paths) == 0 || len(chain) >= len(paths) {
				t.Fatalf("limit %d: More after %d of %d paths", limit, len(chain), len(paths))
			}
			page.After = got.Paths[len(got.Paths)-1].Key
		}
		if g, w := testPGJSON(t, chain), testPGJSON(t, paths); g != w {
			t.Fatalf("limit %d: the chain gives\n%s\nwant\n%s", limit, g, w)
		}
	}
}

func TestPathsHighPorts(t *testing.T) {
	s, _ := testOpen(t)
	low := testPGPath("a", "b", testPGPorts(model.ProtocolTCP, 0, 39999))
	high := testPGPath("a", "b", testPGPorts(model.ProtocolTCP, 40000, 65535))
	last := testPGPath("a", "b", testPGPorts(model.ProtocolUDP, 65535, 65535))
	paths := []model.Path{low, high, last}
	id := testPGSave(t, s, testPGAnalysis(t, []string{"a", "b"}, paths))

	testPGWantSame(t, "paths of Analysis", testPGWhole(t, s, testPGRead(t, s, id)).Paths, paths)
	testPGWantPage(t, s, id, store.PathFilter{}, store.Page{}, paths, false)

	const tcp, udp, all = model.ProtocolTCP, model.ProtocolUDP, model.ProtocolAll
	for _, c := range []struct {
		ports model.PortRange
		want  []model.Path
	}{
		{testPGPorts(all, 65535, 65535), []model.Path{high, last}},
		{testPGPorts(tcp, 65535, 65535), []model.Path{high}},
		{testPGPorts(udp, 65535, 65535), []model.Path{last}},
		{testPGPorts(tcp, 32768, 40000), []model.Path{low, high}},
		{testPGPorts(tcp, 40000, 40000), []model.Path{high}},
		{testPGPorts(udp, 32768, 40000), nil},
		{testPGPorts(all, 0, 65535), paths},
	} {
		t.Run(fmt.Sprintf("%s %d-%d", c.ports.Protocol, c.ports.From, c.ports.To), func(t *testing.T) {
			testPGWantPage(t, s, id, store.PathFilter{Ports: &c.ports}, store.Page{}, c.want, false)
		})
	}
	testPGWantPage(t, s, id, store.PathFilter{}, store.Page{After: high.Key}, []model.Path{last}, false)
	testPGWantPage(t, s, id, store.PathFilter{}, store.Page{After: last.Key}, nil, false)
}

func TestPathsAfterUnknownEndpoint(t *testing.T) {
	s, _ := testOpen(t)
	port := testPGPorts(model.ProtocolTCP, 80, 80)
	paths := []model.Path{
		testPGPath("a", "c", port),
		testPGPath("a", "e", port),
		testPGPath("c", "a", port),
		testPGPath("e", "a", port),
	}
	id := testPGSave(t, s, testPGAnalysis(t, []string{"a", "c", "e"}, paths))
	after := func(source, destination string) store.Page {
		return store.Page{After: testPGPath(source, destination, port).Key}
	}
	for _, c := range []struct {
		name string
		page store.Page
		want []model.Path
	}{
		{"source between two", after("b", "a"), paths[2:]},
		{"source between two, high destination", after("b", "z"), paths[2:]},
		{"destination between two", after("a", "d"), paths[1:]},
		{"source before every one", after("A", "z"), paths},
		{"source after every one", after("f", "a"), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			testPGWantPage(t, s, id, store.PathFilter{}, c.page, c.want, false)
		})
	}
}

func TestAnalysisKeepsNULCharacters(t *testing.T) {
	s, _ := testOpen(t)
	a := storetest.Lab()
	a.Endpoints[1].Labels = map[string]string{"app": "d\x00b"}
	a.Problems = []model.Problem{{Reason: model.ReasonAnalysisTimeout, Subject: "lab", Message: "cut\x00here"}}
	id := testPGSave(t, s, a)

	check := func(call string, got model.Analysis) {
		t.Helper()
		if len(got.Problems) != 1 || got.Problems[0].Message != "cut\x00here" {
			t.Errorf("%s: problems = %+v", call, got.Problems)
		}
		if len(got.Endpoints) != len(a.Endpoints) || got.Endpoints[1].Labels["app"] != "d\x00b" {
			t.Errorf("%s: the label value is lost", call)
		}
		a.ID, a.CreatedAt = id, got.CreatedAt
		testPGWantSame(t, call, testPGWhole(t, s, got), a)
	}
	check("Analysis", testPGRead(t, s, id))
	latest, err := s.LatestBaseline(t.Context(), "lab")
	if err != nil {
		t.Fatalf("LatestBaseline: %v", err)
	}
	check("LatestBaseline", latest)
}

// Paths that were not read are refused; an analysis without paths is saved, and its
// reads still say "not read".
func TestAnalysisNilAndEmptyPaths(t *testing.T) {
	s, _ := testOpen(t)
	t.Run("nil", func(t *testing.T) {
		a := storetest.Failed()
		a.Environment, a.Paths = "nil", nil
		if _, err := s.SaveAnalysis(t.Context(), a.ToModel(t)); err == nil {
			t.Error("SaveAnalysis: no error")
		}
		if _, err := s.LatestBaselineAttempt(t.Context(), "nil"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("LatestBaselineAttempt after the refused save: %v, want ErrNotFound", err)
		}
	})
	t.Run("empty", func(t *testing.T) {
		a := storetest.Failed()
		a.Environment, a.Paths = "empty", []model.Path{}
		id := testPGSave(t, s, a)
		if got := testPGJSON(t, testutil.List(t, testPGRead(t, s, id)).Paths); got != "null" {
			t.Errorf("Analysis: paths = %s, want null", got)
		}
		latest, err := s.LatestBaselineAttempt(t.Context(), "empty")
		if err != nil {
			t.Fatalf("LatestBaselineAttempt: %v", err)
		}
		if got := testPGJSON(t, testutil.List(t, latest).Paths); got != "null" {
			t.Errorf("LatestBaselineAttempt: paths = %s, want null", got)
		}
		testPGWantPage(t, s, id, store.PathFilter{}, store.Page{}, nil, false)
	})
}

// testPGWantRows checks how many rows each analysis table holds.
func testPGWantRows(t *testing.T, url string, analyses, packets int) {
	t.Helper()
	var a, p int
	err := pgtest.Conn(t, url).QueryRow(t.Context(), `SELECT (SELECT count(*) FROM analyses),
		(SELECT count(*) FROM analysis_path_sets)`).Scan(&a, &p)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if a != analyses || p != packets {
		t.Errorf("rows of analyses, path sets = %d, %d; want %d, %d", a, p, analyses, packets)
	}
}

// testPGSources counts the sources of a's paths, each of which has a packet.
func testPGSources(a testutil.Listed) int {
	sources := map[model.EndpointKey]bool{}
	for _, p := range a.Paths {
		sources[p.Key.Source] = true
	}
	return len(sources)
}

func testPGWantSaveError(t *testing.T, s *Store, a testutil.Listed) {
	t.Helper()
	_, err := s.SaveAnalysis(t.Context(), a.ToModel(t))
	if err == nil || errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SaveAnalysis: error = %v, want one that is not ErrNotFound", err)
	}
	if !strings.HasPrefix(err.Error(), "postgres:") {
		t.Errorf("error %q does not start with postgres:", err)
	}
}

func TestSaveAnalysisUnknownStatusAndKind(t *testing.T) {
	for name, change := range map[string]func(*model.Analysis){
		"status running": func(a *model.Analysis) { a.Status = "running" },
		"kind other":     func(a *model.Analysis) { a.Kind = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			s, url := testOpen(t)
			a := storetest.Lab()
			change(&a.Analysis)
			testPGWantSaveError(t, s, a)
			testPGWantRows(t, url, 0, 0)
		})
	}
}

func TestSaveAnalysisIsAtomic(t *testing.T) {
	// The database refuses the analysis row or one of the later rows.
	for _, table := range []string{"analyses", "analysis_path_sets"} {
		t.Run(table, func(t *testing.T) {
			s, url := testOpen(t)
			conn := pgtest.Conn(t, url)
			_, err := conn.Exec(t.Context(), `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql
				AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
				CREATE TRIGGER refuse BEFORE INSERT ON `+table+` FOR EACH ROW EXECUTE FUNCTION refuse()`)
			if err != nil {
				t.Fatalf("create the trigger: %v", err)
			}
			testPGWantSaveError(t, s, storetest.Lab())
			testPGWantRows(t, url, 0, 0)

			if _, err := conn.Exec(t.Context(), `DROP TRIGGER refuse ON `+table); err != nil {
				t.Fatalf("drop the trigger: %v", err)
			}
			testPGSave(t, s, storetest.Lab())
			testPGWantRows(t, url, 1, testPGSources(storetest.Lab()))
		})
	}
}

func TestSaveAnalysisPullRequestWithoutIdentity(t *testing.T) {
	s, url := testOpen(t)
	nameless := storetest.Lab()
	nameless.Kind = model.AnalysisPullRequest
	wantNone := func(repo string, number int) {
		t.Helper()
		if _, err := s.LatestPullRequest(t.Context(), "lab", repo, number); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("LatestPullRequest(%q, %d): error = %v, want ErrNotFound", repo, number, err)
		}
	}

	first := testPGSave(t, s, nameless)
	second := testPGSave(t, s, nameless)
	if second <= first {
		t.Errorf("ID %d after %d", second, first)
	}
	if got := testPGRead(t, s, second); got.PullRequest != nil || got.Kind != model.AnalysisPullRequest {
		t.Errorf("read back kind %q, pull request %v", got.Kind, got.PullRequest)
	}
	wantNone("", 0)
	wantNone(testPGRepo, 7)

	named := testPGSave(t, s, testPGPullRequest(7))
	testPGSave(t, s, nameless)
	got, err := s.LatestPullRequest(t.Context(), "lab", testPGRepo, 7)
	if err != nil {
		t.Fatalf("LatestPullRequest: %v", err)
	}
	if got.ID != named {
		t.Errorf("LatestPullRequest = %d, want %d", got.ID, named)
	}
	wantNone("", 0)

	var nulls int
	err = pgtest.Conn(t, url).QueryRow(t.Context(),
		`SELECT count(*) FROM analyses WHERE pr_repo_url IS NULL AND pr_number IS NULL`).Scan(&nulls)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if nulls != 3 {
		t.Errorf("%d rows without a pull request, want 3", nulls)
	}
}

func TestReopenKeepsAnalyses(t *testing.T) {
	url := pgtest.URL(t)
	first := testPGOpenClock(t, url, time.Now)
	var saved []testutil.Listed
	for _, a := range []testutil.Listed{storetest.Lab(), storetest.Failed(), testPGPullRequest(7), storetest.Lab()} {
		saved = append(saved, testPGWhole(t, first, testPGRead(t, first, testPGSave(t, first, a))))
	}
	first.Close()

	second := testPGOpenClock(t, url, time.Now)
	for _, want := range saved {
		got := testPGWhole(t, second, testPGRead(t, second, want.ID))
		testPGWantSame(t, "reopened", got, want)
		if !got.CreatedAt.Equal(want.CreatedAt) {
			t.Errorf("CreatedAt = %v, was %v", got.CreatedAt, want.CreatedAt)
		}
	}
	baseline, err := second.LatestBaseline(t.Context(), "lab")
	if err != nil {
		t.Fatalf("LatestBaseline: %v", err)
	}
	testPGWantSame(t, "latest baseline", testPGWhole(t, second, baseline), saved[3])
	next := testPGSave(t, second, storetest.Lab())
	for _, old := range saved {
		if next <= old.ID {
			t.Errorf("next ID %d, not above %d", next, old.ID)
		}
	}
}

func TestSaveAnalysisFromTwoStores(t *testing.T) {
	url := pgtest.URL(t)
	stores := []*Store{testPGOpenClock(t, url, time.Now), testPGOpenClock(t, url, time.Now)}
	const each = 8
	ctx := t.Context()
	ids := make([]model.AnalysisID, len(stores)*each)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range ids {
		wg.Go(func() {
			<-start
			id, err := stores[i%len(stores)].SaveAnalysis(ctx, storetest.Lab().ToModel(t))
			if err != nil {
				t.Errorf("SaveAnalysis: %v", err)
				return
			}
			ids[i] = id
		})
	}
	close(start)
	wg.Wait()
	if t.Failed() {
		return
	}

	slices.Sort(ids)
	if distinct := len(slices.Compact(slices.Clone(ids))); distinct != len(ids) {
		t.Fatalf("IDs = %v, want %d distinct", ids, len(ids))
	}
	var last time.Time
	for _, id := range ids {
		created := testPGRead(t, stores[0], id).CreatedAt
		if created.Before(last) {
			t.Errorf("CreatedAt of %d = %v, before the lower ID's %v", id, created, last)
		}
		last = created
	}
}

func TestAnalysisAndPathsDoneContext(t *testing.T) {
	s, url := testOpen(t)
	id := testPGSave(t, s, storetest.Lab())
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()

	for name, c := range map[string]struct {
		ctx  context.Context
		want error
	}{
		"canceled": {canceled, context.Canceled},
		"expired":  {expired, context.DeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			errs := map[string]error{}
			for what, target := range map[string]model.AnalysisID{"known": id, "unknown": id + 1000} {
				_, errs["Paths "+what] = s.Paths(c.ctx, target, store.PathFilter{}, store.Page{})
				_, errs["Analysis "+what] = s.Analysis(c.ctx, target)
			}
			_, errs["LatestBaseline"] = s.LatestBaseline(c.ctx, "prod")
			_, errs["LatestBaselineAttempt"] = s.LatestBaselineAttempt(c.ctx, "prod")
			_, errs["LatestPullRequest"] = s.LatestPullRequest(c.ctx, "lab", testPGRepo, 9)
			_, errs["SaveAnalysis"] = s.SaveAnalysis(c.ctx, storetest.Lab().ToModel(t))
			for call, err := range errs {
				if !errors.Is(err, c.want) || errors.Is(err, store.ErrNotFound) {
					t.Errorf("%s: error = %v, want %v and not ErrNotFound", call, err, c.want)
				}
			}
		})
	}
	testPGWantRows(t, url, 1, testPGSources(storetest.Lab()))
}

// testPGPlaced is a baseline whose workload x is in namespace and node group,
// with paths to and from p, and one path that does not touch x.
func testPGPlaced(t *testing.T, namespace, group string) testutil.Listed {
	t.Helper()
	port := testPGPorts(model.ProtocolTCP, 80, 80)
	a := testPGAnalysis(t, []string{"p", "q", "x"}, []model.Path{
		testPGPath("p", "q", port),
		testPGPath("p", "x", port),
		testPGPath("x", "p", port),
	})
	for i := range a.Endpoints {
		a.Endpoints[i].Namespace = "neutral"
	}
	a.Endpoints[2].Namespace = namespace
	a.Endpoints[2].Classes = []model.PlacementClass{{Name: group, NodeGroup: group}}
	if err := a.Validate(); err != nil {
		t.Fatalf("the fixture is invalid: %v", err)
	}
	return a
}

// Two analyses share their endpoint keys and differ in the endpoint's facts.
func TestPathsFilterOwnEndpoints(t *testing.T) {
	s, _ := testOpen(t)
	m := memory.New(time.Now)
	type saved struct {
		namespace, group string
		analysis         testutil.Listed
		id, memoryID     model.AnalysisID
	}
	analyses := []saved{{namespace: "shop", group: "a"}, {namespace: "data", group: "b"}}
	for i := range analyses {
		c := &analyses[i]
		c.analysis = testPGPlaced(t, c.namespace, c.group)
		c.id, c.memoryID = testPGSaveBoth(t, s, m, c.analysis)
	}

	for i, c := range analyses {
		other := analyses[1-i]
		ofX := c.analysis.Paths[1:]
		for _, q := range []struct {
			name   string
			filter store.PathFilter
			want   []model.Path
		}{
			{"own namespace", store.PathFilter{Namespaces: []string{c.namespace}}, ofX},
			{"own node group", store.PathFilter{NodeGroups: []string{c.group}}, ofX},
			{"the other's namespace", store.PathFilter{Namespaces: []string{other.namespace}}, nil},
			{"the other's node group", store.PathFilter{NodeGroups: []string{other.group}}, nil},
		} {
			t.Run(fmt.Sprintf("analysis %d, %s", i+1, q.name), func(t *testing.T) {
				testPGWantPage(t, s, c.id, q.filter, store.Page{}, q.want, false)
				testPGWantAsMemory(t, s, c.id, m, c.memoryID, q.filter, store.Page{})
			})
		}
	}
}

func TestPathsEmptyNodeGroup(t *testing.T) {
	s, _ := testOpen(t)
	m := memory.New(time.Now)
	port := testPGPorts(model.ProtocolTCP, 80, 80)
	a := testPGAnalysis(t, []string{"grouped", "mixed", "none"}, []model.Path{
		testPGPath("grouped", "none", port),
		testPGPath("mixed", "none", port),
		testPGPath("none", "grouped", port),
	})
	grouped := model.PlacementClass{Name: "a/s1", NodeGroup: "a", Subnet: "s1"}
	a.Endpoints[0].Classes = []model.PlacementClass{grouped}
	a.Endpoints[1].Classes = []model.PlacementClass{{Name: model.ClassCluster}, grouped}
	if err := a.Validate(); err != nil {
		t.Fatalf("the fixture is invalid: %v", err)
	}
	id, memoryID := testPGSaveBoth(t, s, m, a)

	for _, groups := range [][]string{{""}, {"", "c"}, {"", "a"}} {
		t.Run(fmt.Sprintf("node groups %q", groups), func(t *testing.T) {
			f := store.PathFilter{NodeGroups: groups}
			want := testPGWantAsMemory(t, s, id, m, memoryID, f, store.Page{})
			if !slices.Contains(groups, "a") && len(want.Paths) != 0 {
				t.Errorf("the memory store matches an empty node group: %d paths", len(want.Paths))
			}
		})
	}
}

// A later baseline that names the same pull request is not that pull request's
// analysis.
func TestAnalysisLatestPullRequestSkipsBaselines(t *testing.T) {
	s, _ := testOpen(t)
	m := memory.New(time.Now)
	baseline := storetest.Lab()
	baseline.PullRequest = testPGPullRequest(7).PullRequest
	if err := baseline.Validate(); err != nil {
		t.Fatalf("a baseline with a pull request is invalid: %v", err)
	}
	id, memoryID := testPGSaveBoth(t, s, m, testPGPullRequest(7))
	testPGSaveBoth(t, s, m, baseline)

	got, err := m.LatestPullRequest(t.Context(), "lab", testPGRepo, 7)
	testPGWantRecord(t, "memory LatestPullRequest", got, err, memoryID)
	got, err = s.LatestPullRequest(t.Context(), "lab", testPGRepo, 7)
	testPGWantRecord(t, "LatestPullRequest", got, err, id)
}

// testPGBytes is a baseline whose environment, endpoint keys, workload
// namespaces and node groups hold bad. Several of the strings are equal up to
// bad, so a store that cuts or rewrites one mixes them up.
func testPGBytes(t *testing.T, bad string) testutil.Listed {
	t.Helper()
	ends := []struct {
		name, namespace string
		groups          []string // in byte order
	}{
		{"a", "sh", []string{"g"}},
		{"a" + bad, "sh" + bad + "op", []string{"g" + bad + "a"}},
		{"a" + bad + "b", "sh" + bad, []string{"g" + bad}},
		{"ab", "shop", []string{"g" + bad + "a", "g" + bad + "b"}},
	}
	a := storetest.Lab()
	a.Environment = "la" + bad + "b"
	a.Endpoints, a.Paths = nil, nil
	for _, e := range ends {
		endpoint := model.Endpoint{
			Key: testPGKey(e.name), Kind: model.EndpointKindWorkload, Namespace: e.namespace, Name: e.name,
		}
		for _, group := range e.groups {
			endpoint.Classes = append(endpoint.Classes, model.PlacementClass{Name: group, NodeGroup: group})
		}
		a.Endpoints = append(a.Endpoints, endpoint)
	}
	slices.SortFunc(a.Endpoints, func(x, y model.Endpoint) int { return strings.Compare(string(x.Key), string(y.Key)) })
	for _, source := range a.Endpoints {
		for _, destination := range a.Endpoints {
			if source.Key == destination.Key {
				continue
			}
			for _, ports := range []model.PortRange{
				testPGPorts(model.ProtocolTCP, 80, 80), testPGPorts(model.ProtocolUDP, 53, 53),
			} {
				a.Paths = append(a.Paths, model.Path{
					Key:     model.PathKey{Source: source.Key, Destination: destination.Key, Ports: ports},
					Verdict: model.Deny,
				})
			}
		}
	}
	if err := a.Validate(); err != nil {
		t.Fatalf("the fixture is invalid: %v", err)
	}
	return a
}

// testPGBytesPullRequest is testPGBytes as pull request 7 of a repository whose
// URL holds bad too.
func testPGBytesPullRequest(t *testing.T, bad string) testutil.Listed {
	t.Helper()
	a := testPGBytes(t, bad)
	a.Kind = model.AnalysisPullRequest
	a.PullRequest = testPGPullRequest(7).PullRequest
	a.PullRequest.RepoURL = testPGRepo + bad + "x"
	return a
}

// testPGBytesFilters names a filter for every value the fixture holds, and for
// some it does not hold.
func testPGBytesFilters(a testutil.Listed, bad string) map[string]store.PathFilter {
	filters := map[string]store.PathFilter{}
	for _, namespace := range []string{"sh", "sh" + bad, "sh" + bad + "op", "shop", "sh" + bad + "x"} {
		filters[fmt.Sprintf("namespace %q", namespace)] = store.PathFilter{Namespaces: []string{namespace}}
	}
	for _, group := range []string{"g", "g" + bad, "g" + bad + "a", "g" + bad + "b", "g" + bad + "x"} {
		filters[fmt.Sprintf("node group %q", group)] = store.PathFilter{NodeGroups: []string{group}}
	}
	keys := []model.EndpointKey{testPGKey("a" + bad + "x")}
	for _, e := range a.Endpoints {
		keys = append(keys, e.Key)
	}
	for _, key := range keys {
		filters[fmt.Sprintf("endpoint %q", key)] = store.PathFilter{Endpoint: key}
		filters[fmt.Sprintf("source %q", key)] = store.PathFilter{Source: key}
		filters[fmt.Sprintf("destination %q", key)] = store.PathFilter{Destination: key}
	}
	return filters
}

// testPGWantAsMemory checks one page against what the memory store gives for
// the same analysis, and returns that page.
func testPGWantAsMemory(t *testing.T, s *Store, id model.AnalysisID, m *memory.Store, memoryID model.AnalysisID,
	f store.PathFilter, p store.Page,
) store.PathPage {
	t.Helper()
	want, err := m.Paths(t.Context(), memoryID, f, p)
	if err != nil {
		t.Fatalf("memory Paths: %v", err)
	}
	testPGWantPage(t, s, id, f, p, want.Paths, want.More)
	return want
}

// testPGSaveBoth saves a into both stores.
func testPGSaveBoth(t *testing.T, s *Store, m *memory.Store, a testutil.Listed) (id, memoryID model.AnalysisID) {
	t.Helper()
	memoryID, err := m.SaveAnalysis(t.Context(), a.ToModel(t))
	if err != nil {
		t.Fatalf("memory SaveAnalysis: %v", err)
	}
	return testPGSave(t, s, a), memoryID
}

// testPGWantRecord checks that a lookup found the analysis id.
func testPGWantRecord(t *testing.T, call string, got model.Analysis, err error, id model.AnalysisID) {
	t.Helper()
	if err != nil {
		t.Errorf("%s: %v", call, err)
		return
	}
	if got.ID != id {
		t.Errorf("%s = analysis %d, want %d", call, got.ID, id)
	}
}

func TestBytesNULReadBack(t *testing.T) {
	const bad = "\x00"
	s, _ := testOpen(t)
	baseline := testPGBytes(t, bad)
	pull := testPGBytesPullRequest(t, bad)
	id := testPGSave(t, s, baseline)
	pullID := testPGSave(t, s, pull)

	// Newer records whose environment or repository URL is cut at the U+0000.
	decoy := testPGBytes(t, bad)
	decoy.Environment = "la"
	testPGSave(t, s, decoy)
	otherRepo := testPGBytesPullRequest(t, bad)
	otherRepo.PullRequest.RepoURL = testPGRepo
	testPGSave(t, s, otherRepo)

	check := func(call string, got model.Analysis, err error, want testutil.Listed, wantID model.AnalysisID) {
		t.Helper()
		testPGWantRecord(t, call, got, err, wantID)
		want.ID, want.CreatedAt = got.ID, got.CreatedAt
		testPGWantSame(t, call, testPGWhole(t, s, got), want)
	}
	environment, repo := baseline.Environment, pull.PullRequest.RepoURL
	got, err := s.Analysis(t.Context(), id)
	check("Analysis", got, err, baseline, id)
	got, err = s.Analysis(t.Context(), pullID)
	check("Analysis of the pull request", got, err, pull, pullID)
	got, err = s.LatestBaseline(t.Context(), environment)
	check("LatestBaseline", got, err, baseline, id)
	got, err = s.LatestBaselineAttempt(t.Context(), environment)
	check("LatestBaselineAttempt", got, err, baseline, id)
	got, err = s.LatestPullRequest(t.Context(), environment, repo, 7)
	check("LatestPullRequest", got, err, pull, pullID)
}

func TestBytesNULFilters(t *testing.T) {
	const bad = "\x00"
	s, _ := testOpen(t)
	m := memory.New(time.Now)
	a := testPGBytes(t, bad)
	id, memoryID := testPGSaveBoth(t, s, m, a)

	narrowed := 0
	for name, f := range testPGBytesFilters(a, bad) {
		t.Run(name, func(t *testing.T) {
			want := testPGWantAsMemory(t, s, id, m, memoryID, f, store.Page{Limit: len(a.Paths)})
			if n := len(want.Paths); n > 0 && n < len(a.Paths) {
				narrowed++
			}
		})
	}
	if narrowed == 0 {
		t.Error("no filter selected a part of the paths, so the comparison shows nothing")
	}
}

func TestBytesNULKeysetChain(t *testing.T) {
	const bad = "\x00"
	s, _ := testOpen(t)
	a := testPGBytes(t, bad)
	id := testPGSave(t, s, a)
	testPGWantSame(t, "paths of Analysis", testPGWhole(t, s, testPGRead(t, s, id)).Paths, a.Paths)

	for limit := 1; limit <= len(a.Paths); limit++ {
		var chain []model.Path
		page := store.Page{Limit: limit}
		for {
			got, err := s.Paths(t.Context(), id, store.PathFilter{}, page)
			if err != nil {
				t.Fatalf("limit %d: Paths: %v", limit, err)
			}
			chain = append(chain, got.Paths...)
			if !got.More {
				break
			}
			if len(got.Paths) == 0 || len(chain) >= len(a.Paths) {
				t.Fatalf("limit %d: More after %d of %d paths", limit, len(chain), len(a.Paths))
			}
			page.After = got.Paths[len(got.Paths)-1].Key
		}
		if g, w := testPGJSON(t, chain), testPGJSON(t, a.Paths); g != w {
			t.Fatalf("limit %d: the chain gives\n%s\nwant\n%s", limit, g, w)
		}
	}
}

// An endpoint key that is not UTF-8 is refused. Elsewhere such strings come
// back changed, so only the lookups and the absence of errors are pinned.
func TestBytesInvalidUTF8(t *testing.T) {
	const bad = "\xff"
	s, url := testOpen(t)
	testPGWantSaveError(t, s, testPGBytes(t, bad))
	testPGWantRows(t, url, 0, 0)

	// The same strings everywhere but in the endpoint keys.
	baseline := testPGBytes(t, "x")
	baseline.Environment = "la" + bad + "b"
	for i := range baseline.Endpoints {
		baseline.Endpoints[i].Namespace = strings.ReplaceAll(baseline.Endpoints[i].Namespace, "x", bad)
	}
	pull := baseline
	pull.Kind = model.AnalysisPullRequest
	pull.PullRequest = testPGPullRequest(7).PullRequest
	pull.PullRequest.RepoURL = testPGRepo + bad + "x"
	id := testPGSave(t, s, baseline)
	pullID := testPGSave(t, s, pull)
	environment, repo := baseline.Environment, pull.PullRequest.RepoURL

	got, err := s.Analysis(t.Context(), id)
	testPGWantRecord(t, "Analysis", got, err, id)
	got, err = s.LatestBaseline(t.Context(), environment)
	testPGWantRecord(t, "LatestBaseline", got, err, id)
	got, err = s.LatestBaselineAttempt(t.Context(), environment)
	testPGWantRecord(t, "LatestBaselineAttempt", got, err, id)
	got, err = s.LatestPullRequest(t.Context(), environment, repo, 7)
	testPGWantRecord(t, "LatestPullRequest", got, err, pullID)

	for name, f := range testPGBytesFilters(baseline, bad) {
		if _, err := s.Paths(t.Context(), id, f, store.Page{}); err != nil {
			t.Errorf("Paths with %s: %v", name, err)
		}
	}
	for _, p := range baseline.Paths {
		after := p.Key
		after.Source += bad
		for _, cursor := range []model.PathKey{p.Key, after} {
			if _, err := s.Paths(t.Context(), id, store.PathFilter{}, store.Page{After: cursor, Limit: 1}); err != nil {
				t.Errorf("Paths after %q: %v", cursor, err)
			}
		}
	}
}

// testPGAbsent are strings no stored value of storetest.Lab holds.
func testPGAbsent() map[string]string {
	return map[string]string{"NUL": "\x00", "invalid UTF-8": "\xff"}
}

func TestBytesAbsentLookups(t *testing.T) {
	s, _ := testOpen(t)
	testPGSave(t, s, storetest.Lab())
	testPGSave(t, s, testPGPullRequest(7))
	for name, bad := range testPGAbsent() {
		t.Run(name, func(t *testing.T) {
			errs := map[string]error{}
			for _, environment := range []string{bad, "lab" + bad, "la" + bad + "b"} {
				_, errs[fmt.Sprintf("LatestBaseline(%q)", environment)] = s.LatestBaseline(t.Context(), environment)
				_, errs[fmt.Sprintf("LatestBaselineAttempt(%q)", environment)] =
					s.LatestBaselineAttempt(t.Context(), environment)
				_, errs[fmt.Sprintf("LatestPullRequest(%q)", environment)] =
					s.LatestPullRequest(t.Context(), environment, testPGRepo, 7)
			}
			for _, repo := range []string{bad, testPGRepo + bad} {
				_, errs[fmt.Sprintf("LatestPullRequest(lab, %q)", repo)] =
					s.LatestPullRequest(t.Context(), "lab", repo, 7)
			}
			for call, err := range errs {
				if !errors.Is(err, store.ErrNotFound) {
					t.Errorf("%s: error = %v, want ErrNotFound", call, err)
				}
			}
		})
	}
}

func TestBytesAbsentFilters(t *testing.T) {
	s, _ := testOpen(t)
	m := memory.New(time.Now)
	id, memoryID := testPGSaveBoth(t, s, m, storetest.Lab())
	for name, bad := range testPGAbsent() {
		key := storetest.LabAPI + model.EndpointKey(bad)
		protocol := model.ProtocolTCP + model.Protocol(bad)
		for field, f := range map[string]store.PathFilter{
			"namespace":   {Namespaces: []string{"shop" + bad}},
			"node group":  {NodeGroups: []string{"a" + bad}},
			"endpoint":    {Endpoint: key},
			"source":      {Source: key},
			"destination": {Destination: key},
			"ports":       {Ports: &model.PortRange{Protocol: protocol, From: 0, To: 65535}},
			"verdict":     {Verdicts: []model.Verdict{model.Allow + model.Verdict(bad)}},
		} {
			t.Run(name+" "+field, func(t *testing.T) {
				testPGWantPage(t, s, id, f, store.Page{}, nil, false)
				_, err := s.Paths(t.Context(), id+1000, f, store.Page{})
				if !errors.Is(err, store.ErrNotFound) {
					t.Errorf("Paths of an unknown analysis: error = %v, want ErrNotFound", err)
				}
			})
		}
		// A value the store lacks beside one it has keeps the latter's paths.
		t.Run(name+" beside a stored value", func(t *testing.T) {
			for _, f := range []store.PathFilter{
				{Namespaces: []string{"shop" + bad, "data"}},
				{NodeGroups: []string{"a" + bad, "b"}},
				{Verdicts: []model.Verdict{model.Verdict(bad), model.Allow}},
			} {
				testPGWantAsMemory(t, s, id, m, memoryID, f, store.Page{})
			}
		})
	}
}

func TestBytesAbsentAfterKey(t *testing.T) {
	s, _ := testOpen(t)
	m := memory.New(time.Now)
	lab := storetest.Lab()
	id, memoryID := testPGSaveBoth(t, s, m, lab)
	port := testPGPorts(model.ProtocolTCP, 5432, 5432)
	for name, bad := range testPGAbsent() {
		t.Run(name, func(t *testing.T) {
			b := model.EndpointKey(bad)
			// A position past every path.
			past := model.PathKey{Source: "z" + b, Destination: storetest.LabDB, Ports: port}
			testPGWantPage(t, s, id, store.PathFilter{}, store.Page{After: past}, nil, false)

			// A position among the paths starts at the first path after it.
			for _, after := range []model.PathKey{
				{Source: b, Destination: b, Ports: port},
				{Source: storetest.LabAPI + b, Destination: storetest.LabDB, Ports: port},
				{Source: storetest.LabAPI, Destination: storetest.LabDB + b, Ports: port},
				{
					Source: storetest.LabAPI, Destination: storetest.LabDB,
					Ports: testPGPorts(model.ProtocolTCP+model.Protocol(bad), 5432, 5432),
				},
			} {
				testPGWantAsMemory(t, s, id, m, memoryID, store.PathFilter{}, store.Page{After: after})
				_, err := s.Paths(t.Context(), id+1000, store.PathFilter{}, store.Page{After: after})
				if !errors.Is(err, store.ErrNotFound) {
					t.Errorf("Paths of an unknown analysis: error = %v, want ErrNotFound", err)
				}
			}
		})
	}
}
