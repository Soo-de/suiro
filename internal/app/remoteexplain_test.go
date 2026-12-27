package app

import (
	"context"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

const wantRemoteExplainHelp = `Usage: suiro explain (--environment <name> | --analysis <id>) --path <path key>
                     [--server <url>] [--format table|json]

Prints one path's chains as a running server computes them from the inputs
of its analysis, as suiro analyze --explain prints them in local mode.

--environment reads the environment's baseline in force, or its newest
attempt when it has no baseline yet. When a newer attempt did not succeed,
stderr names it.

When the analysis is partial, stderr says so and lists its problems that carry a reason of the path.

Flags:
  --environment <name>    environment to read (see suiro environments)
  --analysis <id>         analysis to read, by its id
  --path <path key>       "<source> → <destination> : <protocol>/<ports>"
                          from a row of suiro paths ("->" is accepted for "→")
  --server <url>          the server: http://<host>[:<port>] or https://...
                          (default SUIRO_SERVER_URL, else http://localhost:8080)
  --format table|json     output format (default table); json prints the
                          server's answer as it is, indented

Exit codes:
  0  the path is printed
  2  usage error, or no result: the server cannot be reached, answers with
     an error (no such path, or its detail cannot be computed now), or has
     no such environment or analysis
  3  the analysis failed, so it has no paths and is not clean
  4  pending: the environment has no analysis yet, so it is not clean
`

// fakeRemoteDetail explains a path with an empty detail, or fails with err.
type fakeRemoteDetail struct{ err error }

func (f fakeRemoteDetail) Explain(_ context.Context, _ model.Analysis, k model.PathKey) (model.PathDetail, error) {
	if f.err != nil {
		return model.PathDetail{}, f.err
	}
	return model.PathDetail{Key: k, Verdict: model.Allow}, nil
}

// fakeRemoteExplainAPI is fakeRemoteAPI with the given explainer, over
// storetest.Lab as analysis 1 and storetest.Failed as analysis 2.
func fakeRemoteExplainAPI(t *testing.T, explainer api.Explainer, lister api.EnvironmentLister) (*httptest.Server, *fakeRemoteRecorder) {
	t.Helper()
	s := memory.New(func() time.Time { return fakeRemoteCreated })
	for _, a := range []testutil.Listed{storetest.Lab(), storetest.Failed()} {
		if _, err := s.SaveAnalysis(context.Background(), a.ToModel(t)); err != nil {
			t.Fatal(err)
		}
	}
	h, err := api.NewHandler(api.Options{
		Analyses: s, Environments: lister, Sources: fakeRemoteSources{}, Explainer: explainer,
		ExplainTimeout: time.Second, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return fakeRemoteServe(t, h)
}

// testRemoteLabKey is a path of storetest.Lab.
func testRemoteLabKey() model.PathKey {
	return model.PathKey{
		Source: storetest.LabAPI, Destination: storetest.LabDB,
		Ports: model.PortRange{Protocol: model.ProtocolTCP, From: 5432, To: 5432},
	}
}

func TestRemoteExplainHelp(t *testing.T) {
	for _, arg := range []string{"-h", "--help"} {
		r := testRemoteRun(t, config.CLI{}, "explain", arg)
		if r.code != ExitOK || r.stderr != "" {
			t.Errorf("%s: exit %d, stderr %q", arg, r.code, r.stderr)
		}
		if got, want := strings.TrimSpace(r.stdout), strings.TrimSpace(wantRemoteExplainHelp); got != want {
			t.Errorf("%s: help:\n%s\nwant:\n%s", arg, got, want)
		}
	}
}

func TestRemoteExplainEqualsLocalMode(t *testing.T) {
	for _, name := range []string{"np-deny-all-ingress", "expectations", "np-invalid", "svc-mapping"} {
		t.Run(name, func(t *testing.T) {
			b := testScenario(t, name)
			file := testWriteBundle(t, b)
			a := testAnalysisOf(t, file)
			if len(a.Paths) == 0 {
				t.Fatal("no paths")
			}
			srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{name + ".json": b}))
			for _, p := range a.Paths {
				key := p.Key.String()
				for _, format := range []string{"table", "json"} {
					local := testRunCLI(t, "analyze", "--bundle", file, "--format", format, "--explain", key)
					if local.code != ExitOK {
						t.Fatalf("%s: local exit %d, stderr %q", key, local.code, local.stderr)
					}
					for _, given := range []string{key, strings.Replace(key, " → ", " -> ", 1)} {
						r := testRemoteRun(t, config.CLI{}, "explain", "--environment", name, "--path", given,
							"--server", srv.URL, "--format", format)
						if r.code != ExitOK || r.stderr != local.stderr {
							t.Fatalf("%s %s: exit %d, stderr %q, local mode %q", format, given, r.code, r.stderr, local.stderr)
						}
						if r.stdout != local.stdout {
							t.Errorf("%s %s:\n%q\nlocal mode:\n%q", format, given, r.stdout, local.stdout)
						}
					}
				}
			}
		})
	}
}

func TestRemoteExplainRequest(t *testing.T) {
	cases := []struct {
		path string
		want url.Values
	}{
		{
			"k8s:apps/Deployment/shop/api → k8s:apps/Deployment/data/db : tcp/5432",
			url.Values{"source": {"k8s:apps/Deployment/shop/api"}, "destination": {"k8s:apps/Deployment/data/db"}, "ports": {"tcp/5432"}},
		},
		{
			"a&x=1#f?%2F+; -> internet : tcp/30000-32767",
			url.Values{"source": {"a&x=1#f?%2F+;"}, "destination": {"internet"}, "ports": {"tcp/30000-32767"}},
		},
		{
			"internet → b : udp/0",
			url.Values{"source": {"internet"}, "destination": {"b"}, "ports": {"udp/0"}},
		},
	}
	for _, c := range cases {
		t.Run(c.path, func(t *testing.T) {
			const body = `{"surprise":"<kept>","key":{"source":"s","destination":"d","ports":{"protocol":"tcp","from":1,"to":1}},"verdict":"allow"}`
			srv, rec := fakeRemoteServe(t, fakeRemoteRoutes(map[string]string{
				"/api/v1/analyses/3/paths/detail": body,
				"/api/v1/analyses/3":              `{"status":"done"}`,
			}))
			r := testRemoteRun(t, config.CLI{}, "explain", "--analysis", "3", "--path", c.path,
				"--server", srv.URL, "--format", "json")
			if r.code != ExitOK || r.stderr != "" {
				t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
			}
			testRemoteWantJSON(t, r.stdout, []byte(body))
			reqs := rec.all()
			if len(reqs) != 2 {
				t.Fatalf("%d requests", len(reqs))
			}
			if reqs[1].URL.Path != "/api/v1/analyses/3" {
				t.Errorf("second request %s", reqs[1].URL.Path)
			}
			req := reqs[0]
			if req.Method != http.MethodGet || req.URL.Path != "/api/v1/analyses/3/paths/detail" {
				t.Errorf("request %s %s", req.Method, req.URL.Path)
			}
			if got := req.URL.Query(); !reflect.DeepEqual(got, c.want) {
				t.Errorf("query %q, want %q", got, c.want)
			}
		})
	}
}

func TestRemoteExplainUsageErrors(t *testing.T) {
	const key = "a → b : tcp/80"
	of := func(path string) []string { return []string{"--analysis", "1", "--path", path} }
	cases := map[string]struct {
		message string
		args    []string
	}{
		"no path":            {"--path is required", []string{"--analysis", "1"}},
		"no path by name":    {"--path is required", []string{"--environment", "lab"}},
		"empty path":         {"--path needs a value", of("")},
		"words":              {"--path: ", of("nonsense")},
		"no arrow":           {"--path: ", of("a b : tcp/80")},
		"arrow unspaced":     {"--path: ", of("a->b : tcp/80")},
		"no ports":           {"--path: ", of("a → b")},
		"space in source":    {"--path: ", of("a x → b : tcp/80")},
		"space in dest":      {"--path: ", of("a → b x : tcp/80")},
		"two ascii arrows":   {"--path: ", of("a -> b -> c : tcp/80")},
		"range of one port":  {"--path: ", of("a → b : tcp/80-80")},
		"reversed range":     {"--path: ", of("a → b : tcp/90-80")},
		"other protocol":     {"--path: ", of("a → b : sctp/80")},
		"port too large":     {"--path: ", of("a → b : tcp/65536")},
		"trailing space":     {"--path: ", of(key + " ")},
		"no selector":        {"--environment or --analysis is required", []string{"--path", key}},
		"both selectors":     {"--environment and --analysis exclude each other", append(of(key), "--environment", "lab")},
		"bad id":             {`--analysis "0" is not an analysis id (a positive whole number)`, []string{"--analysis", "0", "--path", key}},
		"positional":         {`unexpected argument "extra"`, append(of(key), "extra")},
		"format yaml":        {`--format "yaml" is neither table nor json`, append(of(key), "--format", "yaml")},
		"flag of paths":      {"namespace", append(of(key), "--namespace", "shop")},
		"empty environment":  {"--environment needs a value", []string{"--environment", "", "--path", key}},
		"unknown local flag": {"-explain", append(of(key), "--explain", key)},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			testRemoteWantUsageError(t, "explain", c.message, c.args...)
		})
	}
}

func TestRemoteExplainByEnvironment(t *testing.T) {
	srv, rec := fakeRemoteExplainAPI(t, fakeRemoteDetail{}, fakeRemoteLister{environments: []api.Environment{{
		Name:          "both",
		Baseline:      &api.AnalysisRef{ID: 1, Status: model.AnalysisDone},
		LatestAttempt: &api.AnalysisRef{ID: 2, Status: model.AnalysisFailed},
	}}})
	r := testRemoteRun(t, config.CLI{}, "explain", "--environment", "both", "--path", testRemoteLabKey().String(),
		"--server", srv.URL)
	note := []string{`suiro: environment "both": its newest attempt, analysis 2, is failed; analysis 1 is its baseline in force`}
	if r.code != ExitOK || !slices.Equal(testRemoteLines(r.stderr), note) {
		t.Errorf("exit %d, stderr %q, want %q", r.code, r.stderr, note)
	}
	if !strings.Contains(r.stdout, testRemoteLabKey().String()) {
		t.Errorf("stdout %q lacks the key", r.stdout)
	}
	want := []string{"/api/v1/environments", "/api/v1/analyses/1/paths/detail", "/api/v1/analyses/1"}
	if got := rec.paths(); !slices.Equal(got, want) {
		t.Errorf("requests %q, want %q", got, want)
	}
}

func TestRemoteExplainNoDetail(t *testing.T) {
	lister := fakeRemoteLister{environments: []api.Environment{{Name: "pending"}}}
	good, _ := fakeRemoteExplainAPI(t, fakeRemoteDetail{}, lister)
	gone, _ := fakeRemoteExplainAPI(t, fakeRemoteDetail{err: api.ErrExplainUnavailable}, lister)
	slow, _ := fakeRemoteExplainAPI(t, fakeRemoteDetail{err: context.DeadlineExceeded}, lister)
	dead := "http://" + fakeRemoteDeadAddress(t)

	key := testRemoteLabKey()
	overlapping := model.PathKey{
		Source: storetest.LabWeb, Destination: storetest.LabAPI,
		Ports: model.PortRange{Protocol: model.ProtocolTCP, From: 30000, To: 30001},
	}
	one := []string{"--analysis", "1"}
	cases := []struct {
		name, server string
		selector     []string
		key          model.PathKey
		code         int
		stderr       string
	}{
		{"overlapping range", good.URL, one, overlapping, ExitNoResult, "the server answered 404 path-not-found"},
		{"explain unavailable", gone.URL, one, key, ExitNoResult, "the server answered 410 explain-unavailable"},
		{"explain timeout", slow.URL, one, key, ExitNoResult, "the server answered 503 explain-timeout"},
		{"failed analysis", good.URL, []string{"--analysis", "2"}, key, ExitPartial, "the server answered 409 analysis-failed"},
		{
			"pending", good.URL, []string{"--environment", "pending"}, key, ExitPending,
			`suiro: environment "pending" has no analysis yet (pending), so there is no result and it is not clean`,
		},
		{
			"unknown environment", good.URL, []string{"--environment", "nope"}, key, ExitNoResult,
			`the server has no environment "nope"; suiro environments lists them`,
		},
		{"unknown analysis", good.URL, []string{"--analysis", "99"}, key, ExitNoResult, "404 analysis-not-found: There is no analysis 99."},
		{"unreachable", dead, one, key, ExitNoResult, "cannot reach the server at " + dead},
		{"unreachable by name", dead, []string{"--environment", "lab"}, key, ExitNoResult, "cannot reach the server at " + dead},
	}
	for _, c := range cases {
		for _, format := range []string{"table", "json"} {
			t.Run(c.name+"/"+format, func(t *testing.T) {
				args := append([]string{"explain", "--path", c.key.String(), "--server", c.server, "--format", format}, c.selector...)
				r := testRemoteRun(t, config.CLI{}, args...)
				if r.code != c.code || r.stdout != "" || !strings.Contains(r.stderr, c.stderr) {
					t.Errorf("exit %d, stdout %q, stderr %q; want %d, nothing and %q", r.code, r.stdout, r.stderr, c.code, c.stderr)
				}
				for _, secret := range []string{"/api/v1", "source=", string(c.key.Source), string(c.key.Destination)} {
					if strings.Contains(r.stderr, secret) {
						t.Errorf("stderr %q shows %q of the request", r.stderr, secret)
					}
				}
			})
		}
	}
}

func TestRemoteExplainWritesStdoutOnce(t *testing.T) {
	b := testScenario(t, "np-deny-all-ingress")
	srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{"lab.json": b}))
	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			args := []string{"explain", "--environment", "lab", "--path", testDeniedKey, "--server", srv.URL, "--format", format}
			w := &testFailingWriter{failAt: math.MaxInt}
			if err := RunCLI(context.Background(), config.CLI{}, args, w, io.Discard); err != nil || w.calls != 1 {
				t.Errorf("error %v, %d writes", err, w.calls)
			}
			wantWriteFailure(t, ExitOK, args...)
		})
	}
}

func TestRemoteParsePathKeyAndPorts(t *testing.T) {
	for _, p := range storetest.Lab().Paths {
		for _, given := range []string{p.Key.String(), strings.Replace(p.Key.String(), " → ", " -> ", 1)} {
			k, err := parsePathKey(given)
			if err != nil || k != p.Key {
				t.Errorf("parsePathKey(%q) = %v, %v, want %v", given, k, err, p.Key)
			}
		}
		_, want, _ := strings.Cut(p.Key.String(), " : ")
		if got := portsOf(p.Key); got != want {
			t.Errorf("portsOf(%v) = %q, want %q", p.Key, got, want)
		}
	}
}
