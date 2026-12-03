package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/api/apitest"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
	"github.com/Soo-de/suiro/internal/version"
)

// testServerLog is a log buffer that is safe to write from several goroutines.
type testServerLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *testServerLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *testServerLog) logger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(l, nil))
}

// records returns the logged records with message msg.
func (l *testServerLog) records(t *testing.T, msg string) []map[string]any {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(l.buf.String(), "\n") {
		if line == "" {
			continue
		}
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if r["msg"] == msg {
			out = append(out, r)
		}
	}
	return out
}

func testServerFS(t *testing.T, bundles map[string]model.Bundle) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, b := range bundles {
		fsys[name] = &fstest.MapFile{Data: testMarshal(t, b)}
	}
	return fsys
}

// testServerStart loads fsys and serves the handler on a test server.
func testServerStart(t *testing.T, fsys fstest.MapFS) (*httptest.Server, *testServerLog) {
	t.Helper()
	log := &testServerLog{}
	h, err := bundleHandler(context.Background(), fsys, log.logger())
	if err != nil {
		t.Fatalf("bundleHandler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, log
}

// testServerGet requests path, checks the response against the API
// description and decodes a 200 body into v when v is not nil.
func testServerGet(t *testing.T, srv *httptest.Server, op, path string, v any) {
	t.Helper()
	resp, err := srv.Client().Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	apitest.CheckResponse(t, op, resp.StatusCode, resp.Header, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", path, resp.StatusCode, body)
	}
	if v != nil {
		if err := json.Unmarshal(body, v); err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
	}
}

func testServerEnvironments(t *testing.T, srv *httptest.Server) []api.Environment {
	t.Helper()
	var l api.EnvironmentList
	testServerGet(t, srv, "listEnvironments", "/api/v1/environments", &l)
	return l.Items
}

func testServerEnvironmentNames(envs []api.Environment) []string {
	names := []string{}
	for _, e := range envs {
		names = append(names, e.Name)
	}
	return names
}

func testServerPath(id model.AnalysisID) string {
	return "/api/v1/analyses/" + strconv.FormatInt(int64(id), 10)
}

func testServerSummary(t *testing.T, srv *httptest.Server, id model.AnalysisID) api.AnalysisSummary {
	t.Helper()
	var s api.AnalysisSummary
	testServerGet(t, srv, "getAnalysis", testServerPath(id), &s)
	return s
}

// testServerLoadedID returns the analysis id logged for file.
func testServerLoadedID(t *testing.T, log *testServerLog, file string) model.AnalysisID {
	t.Helper()
	for _, r := range log.records(t, "analyzed bundle") {
		if r["file"] == file {
			id, ok := r["analysis"].(float64)
			if !ok || id <= 0 {
				t.Fatalf("log of %s: analysis = %v, want a positive id", file, r["analysis"])
			}
			return model.AnalysisID(id)
		}
	}
	t.Fatalf("no %q log for %s", "analyzed bundle", file)
	return 0
}

// testServerEndpoint returns the key of the workload namespace/name.
func testServerEndpoint(t *testing.T, s api.AnalysisSummary, namespace, name string) model.EndpointKey {
	t.Helper()
	for _, e := range s.Endpoints {
		if e.Namespace == namespace && e.Name == name {
			return e.Key
		}
	}
	t.Fatalf("no endpoint %s/%s in %+v", namespace, name, s.Endpoints)
	return ""
}

// testServerPairPaths lists the paths from payments/api to shop/front.
func testServerPairPaths(t *testing.T, srv *httptest.Server, id model.AnalysisID) []model.Path {
	t.Helper()
	s := testServerSummary(t, srv, id)
	q := url.Values{
		"source":      {string(testServerEndpoint(t, s, "payments", "api"))},
		"destination": {string(testServerEndpoint(t, s, "shop", "front"))},
	}
	var l api.PathList
	testServerGet(t, srv, "listPaths", testServerPath(id)+"/paths?"+q.Encode(), &l)
	if len(l.Items) == 0 {
		t.Fatal("no path from payments/api to shop/front")
	}
	return l.Items
}

func testServerDetailURL(id model.AnalysisID, k model.PathKey) string {
	ports := string(k.Ports.Protocol) + "/" + strconv.Itoa(int(k.Ports.From))
	if k.Ports.To != k.Ports.From {
		ports += "-" + strconv.Itoa(int(k.Ports.To))
	}
	q := url.Values{"source": {string(k.Source)}, "destination": {string(k.Destination)}, "ports": {ports}}
	return testServerPath(id) + "/paths/detail?" + q.Encode()
}

func TestBundleModeEnvironmentsAreFileNames(t *testing.T) {
	// Both bundles say environment "lab".
	srv, log := testServerStart(t, testServerFS(t, map[string]model.Bundle{
		"b.json": testValidBundle(t),
		"a.json": testValidBundle(t),
	}))
	envs := testServerEnvironments(t, srv)
	if got := testServerEnvironmentNames(envs); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("environments %v, want [a b]", got)
	}
	for _, e := range envs {
		if e.Baseline == nil || e.LatestAttempt != nil {
			t.Fatalf("%s: baseline %v, latestAttempt %v, want a baseline only", e.Name, e.Baseline, e.LatestAttempt)
		}
		s := testServerSummary(t, srv, e.Baseline.ID)
		if s.Environment != e.Name {
			t.Errorf("analysis %d says environment %q, want %q", e.Baseline.ID, s.Environment, e.Name)
		}
		if s.Status != e.Baseline.Status {
			t.Errorf("%s: ref status %q, analysis status %q", e.Name, e.Baseline.Status, s.Status)
		}
		if id := testServerLoadedID(t, log, e.Name+".json"); id != e.Baseline.ID {
			t.Errorf("%s: logged analysis %d, baseline %d", e.Name, id, e.Baseline.ID)
		}
	}
	if a, b := envs[0].Baseline.ID, envs[1].Baseline.ID; a >= b {
		t.Errorf("ids a %d, b %d: want name order", a, b)
	}
}

func TestBundleModePullRequestEnvironment(t *testing.T) {
	pr := testValidBuilder(t).PullRequest(testPullRequest).Build(t)
	srv, log := testServerStart(t, testServerFS(t, map[string]model.Bundle{
		"a.json":      testValidBundle(t),
		"review.json": pr,
	}))
	envs := testServerEnvironments(t, srv)
	if got := testServerEnvironmentNames(envs); !slices.Equal(got, []string{"a", "review"}) {
		t.Fatalf("environments %v, want [a review]", got)
	}
	if envs[0].Baseline == nil {
		t.Error("a has no baseline")
	}
	if envs[1].Baseline != nil || envs[1].LatestAttempt != nil {
		t.Errorf("review: baseline %v, latestAttempt %v, want neither", envs[1].Baseline, envs[1].LatestAttempt)
	}
	s := testServerSummary(t, srv, testServerLoadedID(t, log, "review.json"))
	if s.Kind != model.AnalysisPullRequest || s.Environment != "review" {
		t.Errorf("kind %q environment %q, want pr and review", s.Kind, s.Environment)
	}
}

func TestBundleModeIgnoresOtherEntries(t *testing.T) {
	fsys := testServerFS(t, map[string]model.Bundle{"a.json": testValidBundle(t)})
	fsys["README.md"] = &fstest.MapFile{Data: []byte("# not a bundle")}
	fsys["a.json.bak"] = &fstest.MapFile{Data: []byte("not a bundle")}
	fsys["x.json/inner.json"] = &fstest.MapFile{Data: []byte("not a bundle")}
	srv, log := testServerStart(t, fsys)
	if got := testServerEnvironmentNames(testServerEnvironments(t, srv)); !slices.Equal(got, []string{"a"}) {
		t.Errorf("environments %v, want [a]", got)
	}
	if n := len(log.records(t, "analyzed bundle")); n != 1 {
		t.Errorf("%d bundles analyzed, want 1", n)
	}
}

func TestBundleModeNeedsABundleFile(t *testing.T) {
	cases := map[string]fstest.MapFS{
		"empty":       {},
		"other files": {"README.md": {Data: []byte("x")}},
		"only a directory named like a bundle": {
			"x.json/inner.json": {Data: testMarshal(t, testValidBundle(t))},
		},
	}
	for name, fsys := range cases {
		t.Run(name, func(t *testing.T) {
			h, err := bundleHandler(context.Background(), fsys, (&testServerLog{}).logger())
			if err == nil || !strings.Contains(err.Error(), "no *.json bundle files") {
				t.Errorf("error %v, want no *.json bundle files", err)
			}
			if h != nil {
				t.Error("got a handler, want none")
			}
		})
	}
}

func TestBundleModeOneBadFileStopsTheStart(t *testing.T) {
	unknownField := func(t *testing.T) []byte {
		var root map[string]any
		if err := json.Unmarshal(testMarshal(t, testValidBundle(t)), &root); err != nil {
			t.Fatal(err)
		}
		root["surprise"] = "x"
		return testMarshal(t, root)
	}
	cases := []struct {
		name, file, want string
		data             func(t *testing.T) []byte
	}{
		{"invalid JSON", "bad.json", "", func(*testing.T) []byte { return []byte("{") }},
		{"unknown field", "bad.json", "surprise", unknownField},
		{"wrong digest", "bad.json", "digest", func(t *testing.T) []byte {
			b := testValidBundle(t)
			b.Snapshots[0].Digest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
			return testMarshal(t, b)
		}},
		{"schema version", "bad.json", "", func(t *testing.T) []byte {
			b := testValidBundle(t)
			b.SchemaVersion++
			return testMarshal(t, b)
		}},
		{"aws snapshot", "bad.json", "aws", func(t *testing.T) []byte {
			cloud := testutil.Snapshot(t, model.ReadKey{Source: "aws/lab"}, "aws", "")
			return testMarshal(t, testValidBuilder(t).AWS(cloud).Build(t))
		}},
		{"no environment name", ".json", "bundle has no environment", func(t *testing.T) []byte {
			return testMarshal(t, testValidBundle(t))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// A good file comes first in name order for bad.json.
			fsys := testServerFS(t, map[string]model.Bundle{"a.json": testValidBundle(t)})
			fsys[c.file] = &fstest.MapFile{Data: c.data(t)}
			h, err := bundleHandler(context.Background(), fsys, (&testServerLog{}).logger())
			if h != nil {
				t.Error("got a handler, want none")
			}
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), "bundle "+c.file+": ") || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q, want it to start with the file %q and name %q", err, c.file, c.want)
			}
		})
	}
}

func TestBundleModeKeepsTheProfile(t *testing.T) {
	cases := []struct {
		name    string
		profile model.ClusterProfile
		verdict model.Verdict
	}{
		{"lab profile", testutil.LabProfile(), model.Deny},
		{"no profile", model.ClusterProfile{}, model.Unknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := testValidBuilder(t).Profile(c.profile).Build(t)
			srv, log := testServerStart(t, testServerFS(t, map[string]model.Bundle{"a.json": b}))
			tcp := 0
			for _, p := range testServerPairPaths(t, srv, testServerLoadedID(t, log, "a.json")) {
				if p.Key.Ports.Protocol != model.ProtocolTCP {
					continue
				}
				tcp++
				if p.Verdict != c.verdict {
					t.Errorf("%s: verdict %q, want %q", p.Key, p.Verdict, c.verdict)
				}
				if c.verdict == model.Unknown && !slices.Contains(p.Reasons, model.ReasonPolicyEnforcementUnknown) {
					t.Errorf("%s: reasons %v lack %s", p.Key, p.Reasons, model.ReasonPolicyEnforcementUnknown)
				}
			}
			if tcp == 0 {
				t.Error("no tcp path")
			}
		})
	}
}

func TestBundleModeKeepsRulesAndDropsTheBeforeSide(t *testing.T) {
	rules := model.RuleSet{Version: 4, Forbidden: []model.Expectation{testForbiddenEverything()}}
	// Core refuses to compare a before side like this one (no ID, failed), so
	// the file only loads when it is dropped.
	before := &model.Analysis{Kind: model.AnalysisBaseline, Environment: "lab", Status: model.AnalysisFailed}
	for name, builder := range map[string]func(t *testing.T) *testutil.Bundle{
		"baseline": testValidBuilder,
		"pull request": func(t *testing.T) *testutil.Bundle {
			return testValidBuilder(t).PullRequest(testPullRequest)
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, log := testServerStart(t, testServerFS(t, map[string]model.Bundle{
				"old.json":   builder(t).Profile(testutil.LabProfile()).Rules(rules).Before(before).Build(t),
				"plain.json": testValidBundle(t),
			}))
			id := testServerLoadedID(t, log, "old.json")
			var raw map[string]any
			testServerGet(t, srv, "getAnalysis", testServerPath(id), &raw)
			if base, ok := raw["base"]; ok {
				t.Errorf("base = %v, want none", base)
			}
			s := testServerSummary(t, srv, id)
			if s.RuleSetVersion != 4 {
				t.Errorf("ruleSetVersion %d, want 4", s.RuleSetVersion)
			}
			if len(s.Findings) == 0 {
				t.Error("no findings of the forbidden rule")
			}
			for _, f := range s.Findings {
				if !f.New {
					t.Errorf("finding %s %s is not new", f.Rule, f.Subject)
				}
			}
			warns := log.records(t, "bundle mode ignores the before side")
			if len(warns) != 1 || warns[0]["file"] != "old.json" || warns[0]["level"] != "WARN" {
				t.Errorf("warnings %v, want one WARN for old.json", warns)
			}
		})
	}
}

func TestBundleModeAnalysisIdentityAndLog(t *testing.T) {
	old := version.Version
	version.Version = "v9.8.7-test"
	t.Cleanup(func() { version.Version = old })

	withContent := testValidBuilder(t).Profile(testutil.LabProfile()).
		Rules(model.RuleSet{Version: 3, Forbidden: []model.Expectation{testForbiddenEverything()}}).
		Build(t)
	withContent.ToolVersion = "from-the-file"
	withContent.Fingerprint = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	// A pull request's fingerprint covers its before side, so a kept one shows.
	pr := testValidBuilder(t).PullRequest(testPullRequest).
		Before(&model.Analysis{ID: 7, Fingerprint: "sha256:1111111111111111111111111111111111111111111111111111111111111111"}).
		Build(t)
	bundles := map[string]model.Bundle{"content.json": withContent, "preview.json": pr}

	srv, log := testServerStart(t, testServerFS(t, bundles))
	for file, b := range bundles {
		environment := strings.TrimSuffix(file, ".json")
		id := testServerLoadedID(t, log, file)
		s := testServerSummary(t, srv, id)

		want := b
		want.Environment, want.ToolVersion, want.Before = environment, version.Version, nil
		fingerprint, err := model.ComputeFingerprint(want, localLimits)
		if err != nil {
			t.Fatal(err)
		}
		if s.Environment != environment || s.ToolVersion != version.Version {
			t.Errorf("%s: environment %q toolVersion %q", file, s.Environment, s.ToolVersion)
		}
		if !reflect.DeepEqual(s.Limits, localLimits) {
			t.Errorf("%s: limits %+v, want %+v", file, s.Limits, localLimits)
		}
		if s.Fingerprint != fingerprint {
			t.Errorf("%s: fingerprint %s, want %s", file, s.Fingerprint, fingerprint)
		}

		paths := 0
		for _, e := range s.Edges {
			paths += e.Verdicts.Allow + e.Verdicts.Deny + e.Verdicts.Placement + e.Verdicts.Unknown
		}
		for _, r := range log.records(t, "analyzed bundle") {
			if r["file"] != file {
				continue
			}
			for key, v := range map[string]any{
				"level": "INFO", "environment": environment, "kind": string(s.Kind),
				"status": string(s.Status), "paths": float64(paths),
			} {
				if r[key] != v {
					t.Errorf("%s: log %s = %v, want %v", file, key, r[key], v)
				}
			}
		}
	}
	if n := len(log.records(t, "analyzed bundle")); n != len(bundles) {
		t.Errorf("%d %q logs, want %d", n, "analyzed bundle", len(bundles))
	}
}

func TestBundleModeAllOperations(t *testing.T) {
	lab := testValidBuilder(t).Profile(testutil.LabProfile()).Build(t)
	srv, log := testServerStart(t, testServerFS(t, map[string]model.Bundle{
		"a.json": lab,
		"b.json": testValidBundle(t),
	}))
	testServerEnvironments(t, srv)
	testServerGet(t, srv, "listReasons", "/api/v1/reasons", nil)
	for _, file := range []string{"a.json", "b.json"} {
		id := testServerLoadedID(t, log, file)
		testServerSummary(t, srv, id)

		scope := testServerPath(id) + "/paths?namespace=shop"
		var all api.PathList
		testServerGet(t, srv, "listPaths", scope+"&limit=1000", &all)
		if len(all.Items) < 2 || all.Next != "" {
			t.Fatalf("%s: %d paths, next %q, want several on one page", file, len(all.Items), all.Next)
		}
		var paged []model.Path
		cursor := ""
		for range len(all.Items) + 1 {
			var page api.PathList
			testServerGet(t, srv, "listPaths", scope+"&limit=1"+cursor, &page)
			paged = append(paged, page.Items...)
			if page.Next == "" {
				break
			}
			cursor = "&cursor=" + url.QueryEscape(page.Next)
		}
		if !reflect.DeepEqual(paged, all.Items) {
			t.Errorf("%s: paged %v, want %v", file, paged, all.Items)
		}

		for _, p := range testServerPairPaths(t, srv, id) {
			var d model.PathDetail
			testServerGet(t, srv, "getPathDetail", testServerDetailURL(id, p.Key), &d)
			if d.Key != p.Key || d.Verdict != p.Verdict || !slices.Equal(d.Reasons, p.Reasons) {
				t.Errorf("%s: detail %s %s %v, listed %s %s %v",
					file, d.Key, d.Verdict, d.Reasons, p.Key, p.Verdict, p.Reasons)
			}
		}
	}
}

func TestBundleModeConcurrentDetail(t *testing.T) {
	b := testValidBuilder(t).Profile(testutil.LabProfile()).Build(t)
	srv, log := testServerStart(t, testServerFS(t, map[string]model.Bundle{"a.json": b}))
	id := testServerLoadedID(t, log, "a.json")
	target := srv.URL + testServerDetailURL(id, testServerPairPaths(t, srv, id)[0].Key)

	var wg sync.WaitGroup
	var status [8]int
	var bodies [8][]byte
	var errs [8]error
	for i := range bodies {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := srv.Client().Get(target)
			if err != nil {
				errs[i] = err
				return
			}
			defer func() { _ = resp.Body.Close() }()
			status[i] = resp.StatusCode
			bodies[i], errs[i] = io.ReadAll(resp.Body)
		}()
	}
	wg.Wait()
	for i := range bodies {
		if errs[i] != nil || status[i] != http.StatusOK {
			t.Fatalf("request %d: status %d, error %v, body %s", i, status[i], errs[i], bodies[i])
		}
		if !bytes.Equal(bodies[i], bodies[0]) {
			t.Errorf("request %d: body differs:\n%s\n%s", i, bodies[i], bodies[0])
		}
	}
}

func TestBundleModeExplainUsesTheServerForm(t *testing.T) {
	// Core refuses to compare this before side (no ID, failed), so explaining
	// the bundle as it was read would fail.
	before := &model.Analysis{
		Kind: model.AnalysisBaseline, Environment: "lab", Status: model.AnalysisFailed,
		SchemaVersion: model.SchemaVersion, AlgorithmVersion: model.AlgorithmVersion,
	}
	for name, builder := range map[string]*testutil.Bundle{
		"baseline":     testValidBuilder(t),
		"pull request": testValidBuilder(t).PullRequest(testPullRequest),
	} {
		t.Run(name, func(t *testing.T) {
			b := builder.Profile(testutil.LabProfile()).Before(before).Build(t)
			srv, log := testServerStart(t, testServerFS(t, map[string]model.Bundle{"old.json": b}))
			id := testServerLoadedID(t, log, "old.json")
			p := testServerPairPaths(t, srv, id)[0]
			var d model.PathDetail
			testServerGet(t, srv, "getPathDetail", testServerDetailURL(id, p.Key), &d)
			if d.Key != p.Key || d.Verdict != p.Verdict {
				t.Errorf("detail %s %s, listed %s %s", d.Key, d.Verdict, p.Key, p.Verdict)
			}
		})
	}
}

// A mounted ConfigMap holds each file as a symlink through the ..data
// symlink into a timestamped directory.
func TestBundleModeLoadsSymlinkedFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "..2026_data"), 0o700); err != nil {
		t.Fatal(err)
	}
	data := testMarshal(t, testValidBundle(t))
	if err := os.WriteFile(filepath.Join(dir, "..2026_data", "a.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"..data": "..2026_data",
		"a.json": filepath.Join("..data", "a.json"),
	} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	log := &testServerLog{}
	h, err := bundleHandler(context.Background(), os.DirFS(dir), log.logger())
	if err != nil {
		t.Fatalf("bundleHandler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	if got := testServerEnvironmentNames(testServerEnvironments(t, srv)); !slices.Equal(got, []string{"a"}) {
		t.Errorf("environments %v, want [a]", got)
	}
	testServerSummary(t, srv, testServerLoadedID(t, log, "a.json"))
}

func TestBundleModeKeepsDotsInEnvironmentNames(t *testing.T) {
	srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{
		"lab.v1.json": testValidBundle(t),
		"lab.v2.json": testValidBundle(t),
	}))
	got := testServerEnvironmentNames(testServerEnvironments(t, srv))
	if !slices.Equal(got, []string{"lab.v1", "lab.v2"}) {
		t.Errorf("environments %v, want [lab.v1 lab.v2]", got)
	}
}

func TestBundleModeIgnoresUpperCaseSuffix(t *testing.T) {
	fsys := testServerFS(t, map[string]model.Bundle{"b.json": testValidBundle(t)})
	fsys["A.JSON"] = &fstest.MapFile{Data: []byte("not a bundle")}
	srv, log := testServerStart(t, fsys)
	if got := testServerEnvironmentNames(testServerEnvironments(t, srv)); !slices.Equal(got, []string{"b"}) {
		t.Errorf("environments %v, want [b]", got)
	}
	if n := len(log.records(t, "analyzed bundle")); n != 1 {
		t.Errorf("%d bundles analyzed, want 1", n)
	}
}

func TestBundleModeBaselineRefMatchesTheAnalysis(t *testing.T) {
	// One source left unread, with the input-level problem that says so.
	partial := testValidBundle(t)
	partial.Snapshots = partial.Snapshots[:1]
	partial.Problems = []model.Problem{testProblem(model.ReasonSourceUnread, "shop/front")}
	srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{
		"done.json":    testValidBundle(t),
		"partial.json": partial,
	}))
	want := map[string]model.AnalysisStatus{"done": model.AnalysisDone, "partial": model.AnalysisPartial}
	envs := testServerEnvironments(t, srv)
	if len(envs) != len(want) {
		t.Fatalf("environments %v, want done and partial", testServerEnvironmentNames(envs))
	}
	for _, e := range envs {
		if e.Baseline == nil || e.LatestAttempt != nil {
			t.Fatalf("%s: baseline %v, latestAttempt %v, want a baseline only", e.Name, e.Baseline, e.LatestAttempt)
		}
		s := testServerSummary(t, srv, e.Baseline.ID)
		if e.Baseline.Status != want[e.Name] || s.Status != want[e.Name] {
			t.Errorf("%s: ref status %q, analysis status %q, want %q", e.Name, e.Baseline.Status, s.Status, want[e.Name])
		}
		if s.CreatedAt.IsZero() || !e.Baseline.CreatedAt.Equal(s.CreatedAt) {
			t.Errorf("%s: ref createdAt %v, analysis createdAt %v", e.Name, e.Baseline.CreatedAt, s.CreatedAt)
		}
	}
}
