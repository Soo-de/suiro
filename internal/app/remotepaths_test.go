package app

import (
	"bytes"
	"context"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/storetest"
)

const (
	testRemotePathHeader = "VERDICT SOURCE DESTINATION PORTS REASONS"
	testRemoteNoScope    = "paths needs a scope: --namespace, --endpoint, --source or --destination"
)

const wantRemotePathsHelp = `Usage: suiro paths (--environment <name> | --analysis <id>) <scope> [<filters>]
                   [--limit <n>] [--cursor <next>] [--server <url>]
                   [--format table|json]

Lists one page of the paths of an analysis a running server has stored, in
the order and with the columns of the paths table of suiro analyze. The
scope is one or more of --namespace, --endpoint, --source and
--destination; --ports and --verdict filter it further, and every flag
given must hold. When more paths follow, stderr says how to read the next
page.

--environment reads the environment's baseline in force, or its newest
attempt when it has no baseline yet. When a newer attempt did not succeed,
stderr names it.

Flags:
  --environment <name>    environment to read (see suiro environments)
  --analysis <id>         analysis to read, by its id
  --namespace <name>      a workload end of the path is in this namespace;
                          may be given more than once
  --endpoint <key>        either end of the path is this endpoint
  --source <key>          the source is this endpoint
  --destination <key>     the destination is this endpoint
  --ports <ports>         the path's ports overlap these: tcp/5432, udp/53
                          or tcp/30000-32767
  --verdict <verdict>     allow, deny, placement or unknown; may be given
                          more than once
  --limit <n>             paths per page, 1 to 1000 (default 200)
  --cursor <next>         the next page, as stderr gave it; the other flags
                          must stay the same
  --server <url>          the server: http://<host>[:<port>] or https://...
                          (default SUIRO_SERVER_URL, else http://localhost:8080)
  --format table|json     output format (default table); json prints the
                          server's answer as it is, indented

Exit codes:
  0  the page is printed
  2  usage error, or no result: the server cannot be reached, answers with
     an error, or has no such environment, analysis or endpoint
  3  the analysis failed, so it has no paths and is not clean
  4  pending: the environment has no analysis yet, so it is not clean
`

// testRemoteMoreNote is the stderr line of a page that has a next one.
func testRemoteMoreNote(id model.AnalysisID, cursor string) string {
	return "suiro: more paths follow; for the next page use --analysis " + strconv.FormatInt(int64(id), 10) +
		" --cursor " + cursor + " with the same other flags"
}

// testRemotePathRow is the table row of p with its white space squeezed.
func testRemotePathRow(p model.Path) string {
	_, ports, _ := strings.Cut(p.Key.String(), " : ")
	return strings.Join([]string{
		string(p.Verdict), string(p.Key.Source), string(p.Key.Destination), ports,
		testDashIfEmpty(testJoinCodes(p.Reasons, ",")),
	}, " ")
}

// testRemotePathTable is the squeezed rows of a path table, without its
// header: one section, nothing before the header.
func testRemotePathTable(t *testing.T, stdout string) []string {
	t.Helper()
	got := testSections(t, stdout)
	if len(got) != 1 || testSqueeze(got[0][0]) != testRemotePathHeader {
		t.Fatalf("want one section under %q:\n%q", testRemotePathHeader, stdout)
	}
	return testSqueezeAll(got[0][1:])
}

func testRemotePathList(t *testing.T, body []byte) api.PathList {
	t.Helper()
	var l api.PathList
	testDecodeStrict(t, string(body), &l)
	return l
}

func TestRemotePathsHelp(t *testing.T) {
	for _, arg := range []string{"-h", "--help"} {
		r := testRemoteRun(t, config.CLI{}, "paths", arg)
		if r.code != ExitOK || r.stderr != "" {
			t.Errorf("%s: exit %d, stderr %q", arg, r.code, r.stderr)
		}
		if got, want := strings.TrimSpace(r.stdout), strings.TrimSpace(wantRemotePathsHelp); got != want {
			t.Errorf("%s: help:\n%s\nwant:\n%s", arg, got, want)
		}
	}
}

func TestRemoteHelpListsPathCommands(t *testing.T) {
	r := testRunCLI(t, "help")
	const want = "\n\nCommands that read a running server's results (see suiro <command> -h):\n" +
		"  environments  list the environments and their analyses\n" +
		"  summary       print an analysis: status, path counts, findings, problems\n" +
		"  paths         list one page of an analysis's paths in a scope\n" +
		"  explain       print one path's chains\n"
	if r.code != ExitOK || !strings.Contains(r.stdout, want) {
		t.Errorf("exit %d, help:\n%s\nwant it to hold:\n%s", r.code, r.stdout, want)
	}
}

func TestRemotePathsUsageErrors(t *testing.T) {
	scoped := func(args ...string) []string {
		return append([]string{"--analysis", "1", "--namespace", "shop"}, args...)
	}
	cases := map[string]struct {
		message string
		args    []string
	}{
		"no scope":             {testRemoteNoScope, []string{"--analysis", "1"}},
		"no scope by name":     {testRemoteNoScope, []string{"--environment", "lab"}},
		"only ports":           {testRemoteNoScope, []string{"--analysis", "1", "--ports", "tcp/80"}},
		"only verdict":         {testRemoteNoScope, []string{"--analysis", "1", "--verdict", "deny"}},
		"only limit":           {testRemoteNoScope, []string{"--analysis", "1", "--limit", "5"}},
		"only filters":         {testRemoteNoScope, []string{"--environment", "lab", "--ports", "tcp/80", "--verdict", "deny", "--limit", "5", "--cursor", "x"}},
		"no selector":          {"--environment or --analysis is required", []string{"--namespace", "shop"}},
		"both selectors":       {"--environment and --analysis exclude each other", scoped("--environment", "lab")},
		"bad id":               {`--analysis "01" is not an analysis id (a positive whole number)`, []string{"--analysis", "01", "--namespace", "shop"}},
		"positional":           {`unexpected argument "extra"`, scoped("extra")},
		"format yaml":          {`--format "yaml" is neither table nor json`, scoped("--format", "yaml")},
		"unknown flag":         {"nope", scoped("--nope")},
		"flag of explain":      {"-path", scoped("--path", "a → b : tcp/80")},
		"empty namespace":      {"--namespace needs a value", []string{"--analysis", "1", "--namespace", ""}},
		"empty namespace last": {"--namespace needs a value", scoped("--namespace", "")},
		"empty namespace first": {
			"--namespace needs a value", []string{"--analysis", "1", "--namespace", "", "--namespace", "shop"},
		},
		"empty verdict": {"--verdict needs a value", scoped("--verdict", "allow", "--verdict", "")},
	}
	for _, name := range []string{"endpoint", "source", "destination", "ports", "limit", "cursor", "server"} {
		cases["empty "+name] = struct {
			message string
			args    []string
		}{"--" + name + " needs a value", scoped("--"+name, "")}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			testRemoteWantUsageError(t, "paths", c.message, c.args...)
		})
	}
}

func TestRemotePathsQuery(t *testing.T) {
	// Text that would change meaning if it were not encoded, and values only
	// the server may refuse.
	const odd = "k8s:apps/Deployment/shop/a b → c&x=1#f?%2F+;"
	cases := []struct {
		name string
		args []string
		want url.Values
	}{
		{"namespace only", []string{"--namespace", "shop"}, url.Values{"namespace": {"shop"}}},
		{"endpoint only", []string{"--endpoint", odd}, url.Values{"endpoint": {odd}}},
		{"source only", []string{"--source", odd}, url.Values{"source": {odd}}},
		{"destination only", []string{"--destination", odd}, url.Values{"destination": {odd}}},
		{
			"repeated in order",
			[]string{
				"--namespace", "c", "--verdict", "unknown", "--namespace", "a", "--verdict", "allow",
				"--namespace", "b", "--namespace", "c",
			},
			url.Values{"namespace": {"c", "a", "b", "c"}, "verdict": {"unknown", "allow"}},
		},
		{
			"unchecked values",
			[]string{"--namespace", "a,b", "--ports", "tcp/abc", "--verdict", "maybe", "--limit", "007", "--cursor", "-_=="},
			url.Values{"namespace": {"a,b"}, "ports": {"tcp/abc"}, "verdict": {"maybe"}, "limit": {"007"}, "cursor": {"-_=="}},
		},
		{
			"every flag",
			[]string{
				"--namespace", "shop", "--endpoint", "e", "--source", "s", "--destination", "d",
				"--ports", "tcp/30000-32767", "--verdict", "placement", "--limit", "0", "--cursor", "c d",
			},
			url.Values{
				"namespace": {"shop"}, "endpoint": {"e"}, "source": {"s"}, "destination": {"d"},
				"ports": {"tcp/30000-32767"}, "verdict": {"placement"}, "limit": {"0"}, "cursor": {"c d"},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, rec := fakeRemoteServe(t, fakeRemoteRoutes(map[string]string{"/api/v1/analyses/7/paths": `{"items":[]}`}))
			args := append([]string{"paths", "--analysis", "7", "--server", srv.URL}, c.args...)
			r := testRemoteRun(t, config.CLI{}, args...)
			if r.code != ExitOK || r.stderr != "" {
				t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
			}
			if rows := testRemotePathTable(t, r.stdout); len(rows) != 0 {
				t.Errorf("rows %q of an empty page", rows)
			}
			reqs := rec.all()
			if len(reqs) != 1 {
				t.Fatalf("%d requests", len(reqs))
			}
			req := reqs[0]
			if req.Method != http.MethodGet || req.URL.Path != "/api/v1/analyses/7/paths" {
				t.Errorf("request %s %s", req.Method, req.URL.Path)
			}
			if got := req.URL.Query(); !reflect.DeepEqual(got, c.want) {
				t.Errorf("query %q, want %q", got, c.want)
			}
			if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
				t.Errorf("headers %v", req.Header)
			}
		})
	}
}

func TestRemotePathsPrintsTheBody(t *testing.T) {
	// Items in an order the server would not use, a next cursor and a field
	// the client does not know.
	const body = `{"surprise":[1,"<&>"],"next":"abc","items":[` +
		`{"key":{"source":"zz","destination":"aa","ports":{"protocol":"udp","from":53,"to":53}},"verdict":"unknown","reasons":["r-two","r-one"]},` +
		`{"key":{"source":"aa","destination":"zz","ports":{"protocol":"tcp","from":30000,"to":32767}},"verdict":"allow"}]}`
	srv, _ := fakeRemoteServe(t, fakeRemoteRoutes(map[string]string{"/api/v1/analyses/4/paths": body}))
	args := []string{"paths", "--analysis", "4", "--namespace", "shop", "--server", srv.URL}
	note := []string{testRemoteMoreNote(4, "abc")}

	r := testRemoteRun(t, config.CLI{}, append(args, "--format", "json")...)
	if r.code != ExitOK || !slices.Equal(testRemoteLines(r.stderr), note) {
		t.Errorf("json: exit %d, stderr %q, want %q", r.code, r.stderr, note)
	}
	testRemoteWantJSON(t, r.stdout, []byte(body))

	r = testRemoteRun(t, config.CLI{}, args...)
	if r.code != ExitOK || !slices.Equal(testRemoteLines(r.stderr), note) {
		t.Errorf("table: exit %d, stderr %q, want %q", r.code, r.stderr, note)
	}
	// The body is decoded without the unknown field for the expected rows.
	l := testRemotePathList(t, []byte(strings.Replace(body, `"surprise":[1,"<&>"],`, "", 1)))
	want := []string{testRemotePathRow(l.Items[0]), testRemotePathRow(l.Items[1])}
	if rows := testRemotePathTable(t, r.stdout); !slices.Equal(rows, want) {
		t.Errorf("rows %q, want %q", rows, want)
	}
}

func TestRemotePathsControlCharacters(t *testing.T) {
	const body = `{"next":"a\u001bb\nc","items":[` +
		`{"key":{"source":"s\n\nx","destination":"d\u001b[2K","ports":{"protocol":"tcp","from":1,"to":1}},"verdict":"deny"}]}`
	srv, _ := fakeRemoteServe(t, fakeRemoteRoutes(map[string]string{"/api/v1/analyses/1/paths": body}))
	r := testRemoteRun(t, config.CLI{}, "paths", "--analysis", "1", "--namespace", "n", "--server", srv.URL)
	if r.code != ExitOK || !slices.Equal(testRemoteLines(r.stderr), []string{testRemoteMoreNote(1, "a b c")}) {
		t.Errorf("exit %d, stderr %q", r.code, r.stderr)
	}
	if rows := testRemotePathTable(t, r.stdout); !slices.Equal(rows, []string{"deny s x d [2K tcp/1 -"}) {
		t.Errorf("rows %q", rows)
	}
}

func TestRemotePathsRowsAreLocalModes(t *testing.T) {
	for _, name := range []string{"np-deny-all-ingress", "expectations", "np-invalid", "svc-mapping"} {
		t.Run(name, func(t *testing.T) {
			b := testScenario(t, name)
			file := testWriteBundle(t, b)
			a := testAnalysisOf(t, file)
			local := testSections(t, testRunCLI(t, "analyze", "--bundle", file).stdout)
			localRows := testRemoteRows(local, "VERDICT")
			if len(localRows) != len(a.Paths)+1 {
				t.Fatalf("%d local rows for %d paths", len(localRows), len(a.Paths))
			}

			namespaces := map[model.EndpointKey]string{}
			args := []string{}
			for _, e := range a.Endpoints {
				if e.Kind != model.EndpointKindWorkload {
					continue
				}
				namespaces[e.Key] = e.Namespace
				args = append(args, "--namespace", e.Namespace)
			}
			want := []string{}
			for i, p := range a.Paths {
				if namespaces[p.Key.Source] != "" || namespaces[p.Key.Destination] != "" {
					want = append(want, localRows[i+1])
				}
			}
			if len(want) == 0 || len(want) > 1000 {
				t.Fatalf("%d paths in scope", len(want))
			}

			srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{"lab.json": b}))
			args = append([]string{"paths", "--environment", "lab", "--limit", "1000", "--server", srv.URL}, args...)
			r := testRemoteRun(t, config.CLI{}, args...)
			if r.code != ExitOK || r.stderr != "" {
				t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
			}
			if rows := testRemotePathTable(t, r.stdout); !slices.Equal(rows, want) {
				t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(rows, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestRemotePathsPaging(t *testing.T) {
	srv, rec := fakeRemoteAPI(t, fakeRemoteLister{environments: []api.Environment{
		{Name: "lab", Baseline: &api.AnalysisRef{ID: 1, Status: model.AnalysisDone}},
	}}, storetest.Lab())
	scope := []string{"--namespace", "shop", "--namespace", "data"}

	all := testRemoteRun(t, config.CLI{}, append([]string{"paths", "--analysis", "1", "--server", srv.URL, "--format", "json"}, scope...)...)
	if all.code != ExitOK || all.stderr != "" {
		t.Fatalf("exit %d, stderr %q", all.code, all.stderr)
	}
	if got := rec.all()[0].URL.Query(); got.Has("limit") {
		t.Errorf("query %q sends a limit that was not given", got)
	}
	want := testRemotePathList(t, []byte(all.stdout)).Items
	if len(want) != 9 {
		t.Fatalf("%d paths unpaged, want 9", len(want))
	}

	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			// The first page is asked by name; the note leads on by id.
			selector := []string{"--environment", "lab"}
			var rows []string
			var items []model.Path
			cursor := []string{}
			for page := 0; ; page++ {
				if page > len(want) {
					t.Fatal("the pages do not end")
				}
				args := slices.Concat([]string{"paths", "--limit", "1", "--server", srv.URL, "--format", format}, selector, scope, cursor)
				r := testRemoteRun(t, config.CLI{}, args...)
				if r.code != ExitOK {
					t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
				}
				if format == "json" {
					l := testRemotePathList(t, []byte(r.stdout))
					items = append(items, l.Items...)
					if (l.Next == "") != (r.stderr == "") || (l.Next != "" && r.stderr != testRemoteMoreNote(1, l.Next)+"\n") {
						t.Fatalf("next %q, stderr %q", l.Next, r.stderr)
					}
				} else {
					rows = append(rows, testRemotePathTable(t, r.stdout)...)
				}
				if r.stderr == "" {
					break
				}
				rest, ok := strings.CutPrefix(r.stderr, "suiro: more paths follow; for the next page use --analysis 1 --cursor ")
				next, ok2 := strings.CutSuffix(rest, " with the same other flags\n")
				if !ok || !ok2 || next == "" || strings.Contains(next, " ") {
					t.Fatalf("stderr %q", r.stderr)
				}
				selector, cursor = []string{"--analysis", "1"}, []string{"--cursor", next}
			}
			if format == "json" {
				if !reflect.DeepEqual(items, want) {
					t.Errorf("pages %+v, unpaged %+v", items, want)
				}
				return
			}
			wantRows := []string{}
			for _, p := range want {
				wantRows = append(wantRows, testRemotePathRow(p))
			}
			if !slices.Equal(rows, wantRows) {
				t.Errorf("pages %q, unpaged %q", rows, wantRows)
			}
		})
	}
}

func TestRemotePathsPageOfABundleServer(t *testing.T) {
	srv, log := testServerStart(t, testServerFS(t, map[string]model.Bundle{"lab.json": testValidBundle(t)}))
	id := testServerLoadedID(t, log, "lab.json")
	r := testRemoteRun(t, config.CLI{}, "paths", "--environment", "lab", "--namespace", "shop", "--limit", "1",
		"--server", srv.URL, "--format", "json")
	l := testRemotePathList(t, []byte(r.stdout))
	if r.code != ExitOK || len(l.Items) != 1 || l.Next == "" {
		t.Fatalf("exit %d, %d items, next %q; stderr %q", r.code, len(l.Items), l.Next, r.stderr)
	}
	if want := testRemoteMoreNote(id, l.Next) + "\n"; r.stderr != want {
		t.Errorf("stderr %q, want %q", r.stderr, want)
	}
}

func TestRemotePathsByEnvironment(t *testing.T) {
	srv, rec := fakeRemoteAPI(t, fakeRemoteLister{environments: []api.Environment{
		{
			Name:          "both",
			Baseline:      &api.AnalysisRef{ID: 1, Status: model.AnalysisDone},
			LatestAttempt: &api.AnalysisRef{ID: 2, Status: model.AnalysisFailed},
		},
		{Name: "attempt", LatestAttempt: &api.AnalysisRef{ID: 1, Status: model.AnalysisPartial}},
	}}, storetest.Lab(), storetest.Failed())
	for env, note := range map[string]string{
		"both":    `suiro: environment "both": its newest attempt, analysis 2, is failed; analysis 1 is its baseline in force`,
		"attempt": `suiro: environment "attempt" has no baseline yet; analysis 1 is its newest attempt, which is partial`,
	} {
		t.Run(env, func(t *testing.T) {
			before := len(rec.all())
			r := testRemoteRun(t, config.CLI{}, "paths", "--environment", env, "--namespace", "data", "--server", srv.URL)
			if r.code != ExitOK || !slices.Equal(testRemoteLines(r.stderr), []string{note}) {
				t.Errorf("exit %d, stderr %q, want %q", r.code, r.stderr, note)
			}
			if len(testRemotePathTable(t, r.stdout)) == 0 {
				t.Error("no rows")
			}
			want := []string{"/api/v1/environments", "/api/v1/analyses/1/paths"}
			if got := rec.paths()[before:]; !slices.Equal(got, want) {
				t.Errorf("requests %q, want %q", got, want)
			}
		})
	}
}

func TestRemotePathsNoPage(t *testing.T) {
	srv, _ := fakeRemoteAPI(t, fakeRemoteLister{environments: []api.Environment{
		{Name: "pending"},
		{Name: "broken", LatestAttempt: &api.AnalysisRef{ID: 2, Status: model.AnalysisFailed}},
	}}, storetest.Lab(), storetest.Failed())
	dead := "http://" + fakeRemoteDeadAddress(t)
	shop := []string{"--namespace", "shop"}
	lab := func(args ...string) []string {
		return append([]string{"--analysis", "1", "--namespace", "shop"}, args...)
	}
	cases := []struct {
		name, server string
		args         []string
		code         int
		stderr       []string // each is held by stderr
	}{
		{
			"failed analysis", srv.URL, append([]string{"--analysis", "2"}, shop...), ExitPartial,
			[]string{"suiro: the server answered 409 analysis-failed: Analysis 2 failed; it has no paths."},
		},
		{
			"failed attempt", srv.URL, append([]string{"--environment", "broken"}, shop...), ExitPartial,
			[]string{`suiro: environment "broken" has no baseline yet`, "409 analysis-failed"},
		},
		{
			"pending", srv.URL, append([]string{"--environment", "pending"}, shop...), ExitPending,
			[]string{`suiro: environment "pending" has no analysis yet (pending), so there is no result and it is not clean`},
		},
		{
			"unknown environment", srv.URL, append([]string{"--environment", "nope"}, shop...), ExitNoResult,
			[]string{`the server has no environment "nope"; suiro environments lists them`},
		},
		{
			"unknown analysis", srv.URL, append([]string{"--analysis", "99"}, shop...), ExitNoResult,
			[]string{"404 analysis-not-found: There is no analysis 99."},
		},
		{
			"unknown source", srv.URL, []string{"--analysis", "1", "--source", "nobody"}, ExitNoResult,
			[]string{"suiro: the server answered 404 endpoint-not-found: Analysis 1 has no endpoint nobody."},
		},
		{
			"bad ports", srv.URL, lab("--ports", "tcp/abc"), ExitNoResult,
			[]string{"400 invalid-parameter: The ports parameter must be"},
		},
		{
			"bad verdict", srv.URL, lab("--verdict", "maybe"), ExitNoResult,
			[]string{"400 invalid-parameter: verdict must be allow, deny, placement or unknown."},
		},
		{
			"bad limit", srv.URL, lab("--limit", "0"), ExitNoResult,
			[]string{"400 invalid-parameter: limit must be between 1 and 1000."},
		},
		{
			"bad cursor", srv.URL, lab("--cursor", "!!"), ExitNoResult,
			[]string{"400 invalid-parameter: cursor is not the next of an earlier page."},
		},
		{"unreachable", dead, lab(), ExitNoResult, []string{"cannot reach the server at " + dead}},
	}
	for _, c := range cases {
		for _, format := range []string{"table", "json"} {
			t.Run(c.name+"/"+format, func(t *testing.T) {
				args := append([]string{"paths", "--server", c.server, "--format", format}, c.args...)
				r := testRemoteRun(t, config.CLI{}, args...)
				if r.code != c.code || r.stdout != "" {
					t.Errorf("exit %d, stdout %q; want %d and nothing; stderr %q", r.code, r.stdout, c.code, r.stderr)
				}
				for _, want := range c.stderr {
					if !strings.Contains(r.stderr, want) {
						t.Errorf("stderr %q lacks %q", r.stderr, want)
					}
				}
				if strings.Contains(r.stderr, "/api/v1") || strings.Contains(r.stderr, "namespace=") {
					t.Errorf("stderr %q shows the request", r.stderr)
				}
			})
		}
	}
}

func TestRemotePathsWritesStdoutOnce(t *testing.T) {
	srv, _ := fakeRemoteAPI(t, fakeRemoteLister{}, storetest.Lab())
	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			args := []string{"paths", "--analysis", "1", "--namespace", "shop", "--server", srv.URL, "--format", format}
			w := &testFailingWriter{failAt: math.MaxInt}
			var stderr bytes.Buffer
			if err := RunCLI(context.Background(), config.CLI{}, args, w, &stderr); err != nil || w.calls != 1 {
				t.Errorf("error %v, %d writes, stderr %q", err, w.calls, stderr.String())
			}
			wantWriteFailure(t, ExitOK, args...)
		})
	}
}

func TestRemoteWritePathTable(t *testing.T) {
	paths := storetest.Lab().Paths
	var out bytes.Buffer
	if err := writePathTable(&out, paths); err != nil {
		t.Fatal(err)
	}
	want := []string{}
	for _, p := range paths {
		want = append(want, testRemotePathRow(p))
	}
	if rows := testRemotePathTable(t, out.String()); !slices.Equal(rows, want) {
		t.Errorf("rows %q, want %q", rows, want)
	}
}
