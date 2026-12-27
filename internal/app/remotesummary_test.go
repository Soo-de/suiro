package app

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

const (
	testRemoteEdgeHeader = "SOURCE GROUP DESTINATION GROUP ALLOW DENY PLACEMENT UNKNOWN"
	testRemoteBlocked    = "suiro: a new finding of a block-mode rule fails"
	testRemotePartial    = "suiro: the analysis is partial, so it is not a clean result; see its problems"
	testRemoteFailed     = "suiro: the analysis status is failed, so it is not a clean result; see its problems"
	testRemoteNewer      = "suiro: a newer attempt of the environment did not succeed, so its baseline is not a clean result"
)

const wantRemoteSummaryHelp = `Usage: suiro summary (--environment <name> | --analysis <id>)
                     [--server <url>] [--format table|json]

Prints an analysis a running server has stored: its status, its paths
counted by verdict and by pair of groups (the workloads of a namespace, or
one endpoint), its findings and its problems.

--environment reads the environment's baseline in force, or its newest
attempt when it has no baseline yet. When a newer attempt did not succeed,
stderr names it, and the baseline is then not a clean result.

Flags:
  --environment <name>    environment to read (see suiro environments)
  --analysis <id>         analysis to read, by its id
  --server <url>          the server: http://<host>[:<port>] or https://...
                          (default SUIRO_SERVER_URL, else http://localhost:8080)
  --format table|json     output format (default table); json prints the
                          server's answer as it is, indented

Exit codes:
  0  the analysis is done and no finding stops a pull request
  1  a new finding of a block-mode rule is violated or unverifiable
  2  usage error, or no result: the server cannot be reached, answers with
     an error, or has no such environment or analysis
  3  the analysis is partial or failed, or a newer attempt of the
     environment did not succeed, so it is not clean
  4  pending: the environment has no analysis yet, so it is not clean
`

// testRemoteLines is stderr as its lines.
func testRemoteLines(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// testRemoteRows returns the section of sections whose first line starts with
// prefix, or nil.
func testRemoteRows(sections [][]string, prefix string) []string {
	for _, s := range sections {
		if strings.HasPrefix(testSqueeze(s[0]), prefix) {
			return testSqueezeAll(s)
		}
	}
	return nil
}

func testRemoteCounts(c api.VerdictCounts) string {
	total := c.Allow + c.Deny + c.Placement + c.Unknown
	return "paths " + strconv.Itoa(total) + " (allow " + strconv.Itoa(c.Allow) + ", deny " + strconv.Itoa(c.Deny) +
		", placement " + strconv.Itoa(c.Placement) + ", unknown " + strconv.Itoa(c.Unknown) + ")"
}

func testRemoteGroup(g api.EdgeGroup) string {
	if g.Namespace != "" {
		return "namespace " + g.Namespace
	}
	return string(g.Endpoint)
}

// wantRemoteSummaryHead and wantRemoteEdges are the first two sections of the
// summary table of s, with white space squeezed.
func wantRemoteSummaryHead(s api.AnalysisSummary) []string {
	var sum api.VerdictCounts
	for _, e := range s.Edges {
		sum.Allow += e.Verdicts.Allow
		sum.Deny += e.Verdicts.Deny
		sum.Placement += e.Verdicts.Placement
		sum.Unknown += e.Verdicts.Unknown
	}
	id, created := "-", "-"
	if s.ID != 0 {
		id = strconv.FormatInt(int64(s.ID), 10)
	}
	if !s.CreatedAt.IsZero() {
		created = s.CreatedAt.UTC().Format(time.RFC3339)
	}
	return []string{
		"analysis " + id,
		"status " + string(s.Status),
		"environment " + s.Environment,
		"kind " + string(s.Kind),
		"created " + created,
		"endpoints " + strconv.Itoa(len(s.Endpoints)),
		testRemoteCounts(sum),
		testSqueeze("not examined " + testJoinCodes(s.Unexamined, ", ")),
	}
}

func wantRemoteEdges(s api.AnalysisSummary) []string {
	out := []string{testRemoteEdgeHeader}
	for _, e := range s.Edges {
		v := e.Verdicts
		out = append(out, strings.Join([]string{
			testRemoteGroup(e.Source), testRemoteGroup(e.Destination),
			strconv.Itoa(v.Allow), strconv.Itoa(v.Deny), strconv.Itoa(v.Placement), strconv.Itoa(v.Unknown),
		}, " "))
	}
	return out
}

// testRemoteWantSummary checks the first two sections of the table against s.
func testRemoteWantSummary(t *testing.T, stdout string, s api.AnalysisSummary) [][]string {
	t.Helper()
	got := testSections(t, stdout)
	if len(got) < 2 {
		t.Fatalf("%d sections:\n%s", len(got), stdout)
	}
	for i, want := range [][]string{wantRemoteSummaryHead(s), wantRemoteEdges(s)} {
		if lines := testSqueezeAll(got[i]); !slices.Equal(lines, want) {
			t.Errorf("section %d:\n%s\nwant:\n%s", i, strings.Join(lines, "\n"), strings.Join(want, "\n"))
		}
	}
	return got
}

func TestRemoteSummaryAgreesWithLocalMode(t *testing.T) {
	for _, name := range []string{"np-deny-all-ingress", "expectations", "np-invalid"} {
		t.Run(name, func(t *testing.T) {
			b := testScenario(t, name)
			local := testRunCLI(t, "analyze", "--bundle", testWriteBundle(t, b))
			srv, log := testServerStart(t, testServerFS(t, map[string]model.Bundle{b.Environment + ".json": b}))
			id := testServerLoadedID(t, log, b.Environment+".json")
			selector := []string{"summary", "--analysis", strconv.FormatInt(int64(id), 10), "--server", srv.URL}

			r := testRemoteRun(t, config.CLI{}, selector...)
			if r.code != local.code {
				t.Errorf("exit %d, local mode %d; stderr %q", r.code, local.code, r.stderr)
			}
			if r.stderr != local.stderr {
				t.Errorf("stderr %q, local mode %q", r.stderr, local.stderr)
			}
			s := testServerSummary(t, srv, id)
			got := testRemoteWantSummary(t, r.stdout, s)
			localSections := testSections(t, local.stdout)

			// Local mode's header rows reappear among the server's.
			head := testSqueezeAll(got[0])
			for _, row := range testSqueezeAll(localSections[0]) {
				if !strings.HasPrefix(row, "local mode") && !slices.Contains(head, row) {
					t.Errorf("header %q lacks local mode's row %q", head, row)
				}
			}
			for _, prefix := range []string{"FINDING", "PROBLEM"} {
				if g, w := testRemoteRows(got, prefix), testRemoteRows(localSections, prefix); !slices.Equal(g, w) {
					t.Errorf("%s section %q, local mode %q", prefix, g, w)
				}
			}
			// Header, edges and local mode's sections after its paths.
			if len(got) != len(localSections) {
				t.Errorf("%d sections, local mode %d:\n%s", len(got), len(localSections), r.stdout)
			}

			asJSON := testRemoteRun(t, config.CLI{}, append(selector, "--format", "json")...)
			if asJSON.code != r.code {
				t.Errorf("exit %d as JSON, %d as table", asJSON.code, r.code)
			}
			testRemoteWantJSON(t, asJSON.stdout, testRemoteBody(t, srv, testServerPath(id)))

			byName := testRemoteRun(t, config.CLI{}, "summary", "--environment", b.Environment, "--server", srv.URL)
			if byName != r {
				t.Errorf("--environment: %+v, --analysis: %+v", byName, r)
			}
		})
	}
}

func testRemoteFinding(mode model.RuleMode, status model.ExpectationStatus, isNew bool) []model.Finding {
	return []model.Finding{{
		Kind: model.FindingForbidden, Rule: "r", Subject: "s", Mode: mode, Status: status, New: isNew,
	}}
}

// testRemoteLab is storetest.Lab with a status and findings.
func testRemoteLab(status model.AnalysisStatus, findings []model.Finding) testutil.Listed {
	a := storetest.Lab()
	a.Status, a.Findings = status, findings
	return a
}

func TestRemoteSummaryExitCodes(t *testing.T) {
	blocking := testRemoteFinding(model.ModeBlock, model.Violated, true)
	cases := []struct {
		name     string
		analysis testutil.Listed
		code     int
		stderr   []string
	}{
		{"done", storetest.Lab(), ExitOK, []string{}},
		{"warn violated", testRemoteLab(model.AnalysisDone, testRemoteFinding(model.ModeWarn, model.Violated, true)), ExitOK, []string{}},
		{"old block", testRemoteLab(model.AnalysisDone, testRemoteFinding(model.ModeBlock, model.Violated, false)), ExitOK, []string{}},
		{"block satisfied", testRemoteLab(model.AnalysisDone, testRemoteFinding(model.ModeBlock, model.Satisfied, true)), ExitOK, []string{}},
		{"block violated", testRemoteLab(model.AnalysisDone, blocking), ExitBlocked, []string{testRemoteBlocked}},
		{
			"block unverifiable", testRemoteLab(model.AnalysisDone, testRemoteFinding(model.ModeBlock, model.Unverifiable, true)),
			ExitBlocked, []string{testRemoteBlocked},
		},
		{"partial", testRemoteLab(model.AnalysisPartial, nil), ExitPartial, []string{testRemotePartial}},
		{"partial and blocked", testRemoteLab(model.AnalysisPartial, blocking), ExitBlocked, []string{testRemoteBlocked}},
		{"failed", storetest.Failed(), ExitPartial, []string{testRemoteFailed}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, rec := fakeRemoteAPI(t, fakeRemoteLister{}, c.analysis)
			s := testServerSummary(t, srv, 1)
			for _, format := range []string{"table", "json"} {
				r := testRemoteRun(t, config.CLI{}, "summary", "--analysis", "1", "--server", srv.URL, "--format", format)
				if r.code != c.code || !slices.Equal(testRemoteLines(r.stderr), c.stderr) {
					t.Errorf("%s: exit %d, stderr %q; want %d and %q", format, r.code, r.stderr, c.code, c.stderr)
				}
				if format == "json" {
					testRemoteWantJSON(t, r.stdout, testRemoteBody(t, srv, "/api/v1/analyses/1"))
				} else {
					testRemoteWantSummary(t, r.stdout, s)
				}
			}
			for _, req := range rec.all() {
				if req.URL.Path != "/api/v1/analyses/1" || req.Method != http.MethodGet || req.URL.RawQuery != "" {
					t.Errorf("request %s %s", req.Method, req.URL)
				}
			}
		})
	}
}

func TestRemoteSummaryEdgeRows(t *testing.T) {
	srv, _ := fakeRemoteAPI(t, fakeRemoteLister{}, storetest.Lab())
	r := testRemoteRun(t, config.CLI{}, "summary", "--analysis", "1", "--server", srv.URL)
	got := testSections(t, r.stdout)
	if len(got) != 2 {
		t.Fatalf("%d sections, want header and edges:\n%s", len(got), r.stdout)
	}
	head := testSqueezeAll(got[0])
	for _, want := range []string{
		"analysis 1", "created 2026-03-04T05:06:07Z", "paths 9 (allow 4, deny 2, placement 2, unknown 1)", "endpoints 4",
	} {
		if !slices.Contains(head, want) {
			t.Errorf("header %q lacks %q", head, want)
		}
	}
	edges := testSqueezeAll(got[1])
	for _, want := range []string{
		"namespace shop namespace data 1 0 1 1",
		"namespace data namespace shop 0 1 0 0",
		string(model.EndpointInternet) + " namespace data 0 1 0 0",
	} {
		if !slices.Contains(edges, want) {
			t.Errorf("edges %q lack %q", edges, want)
		}
	}
}

func TestRemoteSummaryPrintsTheBodyAsItIs(t *testing.T) {
	// No id or createdAt, edges in an order the server would not use, and a
	// field the client does not know.
	const body = `{"surprise":{"kept":true},"kind":"baseline","environment":"lab","status":"done",` +
		`"unexamined":[],"endpoints":[],"findings":[],"problems":[],"edges":[` +
		`{"source":{"endpoint":"zz"},"destination":{"namespace":"b"},"verdicts":{"allow":1,"deny":2,"placement":3,"unknown":4}},` +
		`{"source":{"namespace":"a"},"destination":{"endpoint":"aa"},"verdicts":{"allow":10,"deny":20,"placement":30,"unknown":40}}]}`
	srv, _ := fakeRemoteServe(t, fakeRemoteRoutes(map[string]string{"/api/v1/analyses/5": body}))
	r := testRemoteRun(t, config.CLI{}, "summary", "--analysis", "5", "--server", srv.URL, "--format", "json")
	if r.code != ExitOK || r.stderr != "" {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	testRemoteWantJSON(t, r.stdout, []byte(body))

	r = testRemoteRun(t, config.CLI{}, "summary", "--analysis", "5", "--server", srv.URL)
	if r.code != ExitOK || r.stderr != "" {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	got := testSections(t, r.stdout)
	want := [][]string{
		{
			"analysis -", "status done", "environment lab", "kind baseline", "created -", "endpoints 0",
			"paths 110 (allow 11, deny 22, placement 33, unknown 44)", "not examined",
		},
		{testRemoteEdgeHeader, "zz namespace b 1 2 3 4", "namespace a aa 10 20 30 40"},
	}
	if len(got) != len(want) {
		t.Fatalf("%d sections, want %d:\n%s", len(got), len(want), r.stdout)
	}
	for i := range want {
		if lines := testSqueezeAll(got[i]); !slices.Equal(lines, want[i]) {
			t.Errorf("section %d %q, want %q", i, lines, want[i])
		}
	}
}

func TestRemoteSummaryWithoutEdges(t *testing.T) {
	srv, _ := fakeRemoteAPI(t, fakeRemoteLister{}, storetest.Failed())
	r := testRemoteRun(t, config.CLI{}, "summary", "--analysis", "1", "--server", srv.URL)
	if got := testRemoteRows(testSections(t, r.stdout), "SOURCE GROUP"); !slices.Equal(got, []string{testRemoteEdgeHeader}) {
		t.Errorf("edges section %q, want only its header:\n%s", got, r.stdout)
	}
}

func TestRemoteSummaryByEnvironment(t *testing.T) {
	ref := func(id model.AnalysisID, s model.AnalysisStatus) *api.AnalysisRef {
		return &api.AnalysisRef{ID: id, Status: s, CreatedAt: fakeRemoteCreated}
	}
	// Ids 1 to 4 in the order of the analyses below.
	analyses := []testutil.Listed{
		storetest.Lab(),
		storetest.Failed(),
		testRemoteLab(model.AnalysisDone, testRemoteFinding(model.ModeBlock, model.Violated, true)),
		testRemoteLab(model.AnalysisPartial, nil),
	}
	lister := fakeRemoteLister{environments: []api.Environment{
		{Name: "attempt", LatestAttempt: ref(2, model.AnalysisFailed)},
		{Name: "blocked", Baseline: ref(3, model.AnalysisDone), LatestAttempt: ref(2, model.AnalysisFailed)},
		{Name: "both", Baseline: ref(1, model.AnalysisDone), LatestAttempt: ref(2, model.AnalysisFailed)},
		{Name: "clean", Baseline: ref(1, model.AnalysisDone)},
		{Name: "partial", Baseline: ref(4, model.AnalysisPartial), LatestAttempt: ref(2, model.AnalysisFailed)},
	}}
	newerNote := func(env string, baseline int) string {
		return `suiro: environment "` + env + `": its newest attempt, analysis 2, is failed; analysis ` +
			strconv.Itoa(baseline) + " is its baseline in force"
	}
	cases := []struct {
		env    string
		id     model.AnalysisID
		code   int
		stderr []string
	}{
		{"clean", 1, ExitOK, []string{}},
		{"both", 1, ExitPartial, []string{newerNote("both", 1), testRemoteNewer}},
		{"blocked", 3, ExitBlocked, []string{newerNote("blocked", 3), testRemoteBlocked}},
		{"partial", 4, ExitPartial, []string{newerNote("partial", 4), testRemotePartial}},
		{"attempt", 2, ExitPartial, []string{
			`suiro: environment "attempt" has no baseline yet; analysis 2 is its newest attempt, which is failed`,
			testRemoteFailed,
		}},
	}
	srv, rec := fakeRemoteAPI(t, lister, analyses...)
	for _, c := range cases {
		for _, format := range []string{"table", "json"} {
			t.Run(c.env+"/"+format, func(t *testing.T) {
				before := len(rec.all())
				r := testRemoteRun(t, config.CLI{}, "summary", "--environment", c.env, "--server", srv.URL, "--format", format)
				if r.code != c.code || !slices.Equal(testRemoteLines(r.stderr), c.stderr) {
					t.Errorf("exit %d, stderr %q; want %d and %q", r.code, r.stderr, c.code, c.stderr)
				}
				want := []string{"/api/v1/environments", testServerPath(c.id)}
				if got := rec.paths()[before:]; !slices.Equal(got, want) {
					t.Errorf("requests %q, want %q", got, want)
				}
				if format == "json" {
					testRemoteWantJSON(t, r.stdout, testRemoteBody(t, srv, testServerPath(c.id)))
				} else {
					testRemoteWantSummary(t, r.stdout, testServerSummary(t, srv, c.id))
				}
			})
		}
	}
}

func TestRemoteSummaryPendingEnvironment(t *testing.T) {
	srv, rec := fakeRemoteAPI(t, fakeRemoteLister{environments: []api.Environment{{Name: "lab"}}}, storetest.Lab())
	const want = `suiro: environment "lab" has no analysis yet (pending), so there is no result and it is not clean`
	for _, format := range []string{"table", "json"} {
		r := testRemoteRun(t, config.CLI{}, "summary", "--environment", "lab", "--server", srv.URL, "--format", format)
		if r.code != ExitPending || r.stdout != "" || !slices.Equal(testRemoteLines(r.stderr), []string{want}) {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", format, r.code, r.stdout, r.stderr)
		}
	}
	if got := rec.paths(); !slices.Equal(got, []string{"/api/v1/environments", "/api/v1/environments"}) {
		t.Errorf("requests %q", got)
	}
}

func TestRemoteSummaryNoSuchResult(t *testing.T) {
	srv, _ := fakeRemoteAPI(t, fakeRemoteLister{environments: []api.Environment{
		{Name: "lab", Baseline: &api.AnalysisRef{ID: 1, Status: model.AnalysisDone}},
		// Listed, but the analysis it names is gone.
		{Name: "stale", Baseline: &api.AnalysisRef{ID: 9, Status: model.AnalysisDone}},
	}}, storetest.Lab())
	dead := "http://" + fakeRemoteDeadAddress(t)
	cases := []struct {
		name, server, want string
		args               []string
	}{
		{"unknown environment", srv.URL, `the server has no environment "nope"; suiro environments lists them`, []string{"--environment", "nope"}},
		{"name differs in case", srv.URL, `the server has no environment "Lab"; suiro environments lists them`, []string{"--environment", "Lab"}},
		{"unknown id", srv.URL, "the server answered 404 analysis-not-found: There is no analysis 999.", []string{"--analysis", "999"}},
		{"largest id", srv.URL, "the server answered 404 analysis-not-found", []string{"--analysis", "9223372036854775807"}},
		{"baseline gone", srv.URL, "the server answered 404 analysis-not-found: There is no analysis 9.", []string{"--environment", "stale"}},
		{"unreachable by id", dead, "cannot reach the server at " + dead, []string{"--analysis", "1"}},
		{"unreachable by name", dead, "cannot reach the server at " + dead, []string{"--environment", "lab"}},
	}
	for _, c := range cases {
		for _, format := range []string{"table", "json"} {
			t.Run(c.name+"/"+format, func(t *testing.T) {
				args := append([]string{"summary", "--server", c.server, "--format", format}, c.args...)
				r := testRemoteRun(t, config.CLI{}, args...)
				wantNoResult(t, r)
				if !strings.Contains(r.stderr, c.want) || strings.Contains(r.stderr, "/api/v1") {
					t.Errorf("stderr %q, want %q and no URL path", r.stderr, c.want)
				}
			})
		}
	}
}

func TestRemoteSummaryAnalysisFailedAnswer(t *testing.T) {
	srv, _ := fakeRemoteServe(t, fakeRemoteAnswer(http.StatusConflict, "application/problem+json",
		`{"code":"analysis-failed","detail":"The analysis failed."}`))
	r := testRemoteRun(t, config.CLI{}, "summary", "--analysis", "1", "--server", srv.URL)
	want := []string{"suiro: the server answered 409 analysis-failed: The analysis failed."}
	if r.code != ExitPartial || r.stdout != "" || !slices.Equal(testRemoteLines(r.stderr), want) {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestRemoteSummaryControlCharacters(t *testing.T) {
	const hostile = "a\nFINDING STATUS\n\nb\tc\u001b[2Kd\x7f\u009be"
	blanked := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, hostile)
	run := func(message string) string {
		a := testRemoteLab(model.AnalysisPartial, nil)
		a.Problems = []model.Problem{{Reason: model.ReasonSourceStale, Subject: "payments/api", Message: message}}
		srv, _ := fakeRemoteAPI(t, fakeRemoteLister{}, a)
		return testRemoteRun(t, config.CLI{}, "summary", "--analysis", "1", "--server", srv.URL).stdout
	}
	got, want := run(hostile), run(blanked)
	if got != want || !strings.Contains(got, "PROBLEM") {
		t.Errorf("table:\n%q\nwant:\n%q", got, want)
	}

	// A status on stderr comes from the server too.
	srv, _ := fakeRemoteServe(t, fakeRemoteRoutes(map[string]string{
		"/api/v1/environments": `{"items":[{"name":"lab","latestAttempt":{"id":3,"status":"a\u001bb\nc","createdAt":"2026-01-01T00:00:00Z"}}]}`,
		"/api/v1/analyses/3":   `{"id":3,"status":"a\u001bb\nc","environment":"lab","kind":"baseline"}`,
	}))
	r := testRemoteRun(t, config.CLI{}, "summary", "--environment", "lab", "--server", srv.URL)
	wantErr := []string{
		`suiro: environment "lab" has no baseline yet; analysis 3 is its newest attempt, which is a b c`,
		"suiro: the analysis status is a b c, so it is not a clean result; see its problems",
	}
	if r.code != ExitPartial || !slices.Equal(testRemoteLines(r.stderr), wantErr) {
		t.Errorf("exit %d, stderr %q, want %q", r.code, r.stderr, wantErr)
	}

	// The note about an attempt newer than the baseline.
	srv, _ = fakeRemoteServe(t, fakeRemoteRoutes(map[string]string{
		"/api/v1/environments": `{"items":[{"name":"lab",` +
			`"baseline":{"id":2,"status":"done","createdAt":"2026-01-01T00:00:00Z"},` +
			`"latestAttempt":{"id":3,"status":"a\u001bb\nc","createdAt":"2026-01-02T00:00:00Z"}}]}`,
		"/api/v1/analyses/2": `{"id":2,"status":"done","environment":"lab","kind":"baseline"}`,
	}))
	r = testRemoteRun(t, config.CLI{}, "summary", "--environment", "lab", "--server", srv.URL)
	wantErr = []string{
		`suiro: environment "lab": its newest attempt, analysis 3, is a b c; analysis 2 is its baseline in force`,
		testRemoteNewer,
	}
	if r.code != ExitPartial || !slices.Equal(testRemoteLines(r.stderr), wantErr) {
		t.Errorf("exit %d, stderr %q, want %q", r.code, r.stderr, wantErr)
	}
}

func TestRemoteSummaryUsageErrors(t *testing.T) {
	notID := func(s string) string {
		return `--analysis "` + s + `" is not an analysis id (a positive whole number)`
	}
	cases := map[string]struct {
		message string
		args    []string
	}{
		"no selector":       {"--environment or --analysis is required", nil},
		"only format":       {"--environment or --analysis is required", []string{"--format", "json"}},
		"both selectors":    {"--environment and --analysis exclude each other", []string{"--environment", "lab", "--analysis", "1"}},
		"empty environment": {"--environment needs a value", []string{"--environment", ""}},
		"empty analysis":    {"--analysis needs a value", []string{"--analysis", ""}},
		"empty beside":      {"--environment needs a value", []string{"--analysis", "1", "--environment", ""}},
		"positional":        {`unexpected argument "extra"`, []string{"--analysis", "1", "extra"}},
		"positional only":   {`unexpected argument "1"`, []string{"1"}},
		"format yaml":       {`--format "yaml" is neither table nor json`, []string{"--analysis", "1", "--format", "yaml"}},
		"unknown flag":      {"nope", []string{"--analysis", "1", "--nope"}},
		"flag of paths":     {"namespace", []string{"--analysis", "1", "--namespace", "shop"}},
	}
	for _, id := range []string{"0", "-1", "+5", "01", "abc", "9223372036854775808", "1.0", " 1"} {
		cases["id "+id] = struct {
			message string
			args    []string
		}{notID(id), []string{"--analysis", id}}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			testRemoteWantUsageError(t, "summary", c.message, c.args...)
		})
	}
}

func TestRemoteSummaryHelp(t *testing.T) {
	for _, arg := range []string{"-h", "--help"} {
		r := testRemoteRun(t, config.CLI{}, "summary", arg)
		if r.code != ExitOK || r.stderr != "" {
			t.Errorf("%s: exit %d, stderr %q", arg, r.code, r.stderr)
		}
		if got, want := strings.TrimSpace(r.stdout), strings.TrimSpace(wantRemoteSummaryHelp); got != want {
			t.Errorf("%s: help:\n%s\nwant:\n%s", arg, got, want)
		}
	}
}

func TestRemoteSummaryFailsWhenStdoutFails(t *testing.T) {
	srv, _ := fakeRemoteAPI(t, fakeRemoteLister{}, storetest.Lab(),
		testRemoteLab(model.AnalysisDone, testRemoteFinding(model.ModeBlock, model.Violated, true)), storetest.Failed())
	for id, success := range map[string]int{"1": ExitOK, "2": ExitBlocked, "3": ExitPartial} {
		for _, format := range []string{"table", "json"} {
			t.Run(id+"/"+format, func(t *testing.T) {
				wantWriteFailure(t, success, "summary", "--analysis", id, "--server", srv.URL, "--format", format)
			})
		}
	}
}

func TestRemoteSummaryExitDecision(t *testing.T) {
	blocking := testRemoteFinding(model.ModeBlock, model.Violated, true)
	trim := func(line string) string { return strings.TrimPrefix(line, "suiro: ") }
	cases := []struct {
		name     string
		status   model.AnalysisStatus
		findings []model.Finding
		newer    bool
		code     int
		why      string
	}{
		{"done", model.AnalysisDone, nil, false, ExitOK, ""},
		{"done, newer", model.AnalysisDone, nil, true, ExitPartial, trim(testRemoteNewer)},
		{"blocked, newer", model.AnalysisDone, blocking, true, ExitBlocked, trim(testRemoteBlocked)},
		{"partial, newer", model.AnalysisPartial, nil, true, ExitPartial, trim(testRemotePartial)},
		{"failed", model.AnalysisFailed, nil, false, ExitPartial, "the analysis failed and its cause is only in the server log"},
		{
			"no preview", model.AnalysisNoPreview, nil, false, ExitPartial,
			"the analysis status is no_preview, so it is not a clean result; see its problems",
		},
	}
	for _, c := range cases {
		code, why := summaryExit(api.AnalysisSummary{Status: c.status, Findings: c.findings}, c.newer)
		if code != c.code || why != c.why {
			t.Errorf("%s: %d %q, want %d %q", c.name, code, why, c.code, c.why)
		}
	}
}

func TestRemoteExitWithAndServerFail(t *testing.T) {
	var out bytes.Buffer
	if err := exitWith(ExitOK, "", &out); err != nil || out.Len() != 0 {
		t.Errorf("exitWith(ExitOK): %v, %q", err, out.String())
	}
	err := exitWith(ExitPending, "why", &out)
	var status *StatusError
	if !errors.As(err, &status) || status.Code != ExitPending || out.String() != "suiro: why\n" {
		t.Errorf("exitWith(ExitPending): %v, %q", err, out.String())
	}
	cases := []struct {
		err  error
		code int
	}{
		{&pendingError{environment: "lab"}, ExitPending},
		{&serverError{status: 409, code: "analysis-failed"}, ExitPartial},
		{&serverError{status: 404, code: "analysis-not-found"}, ExitNoResult},
		{&serverError{status: 502}, ExitNoResult},
		{errors.New("boom"), ExitNoResult},
	}
	for _, c := range cases {
		var stderr bytes.Buffer
		got := serverFail(&stderr, c.err)
		if ExitCode(got) != c.code || !testHasLine(stderr.String(), "suiro: "+c.err.Error()) {
			t.Errorf("serverFail(%v): exit %d, stderr %q; want %d", c.err, ExitCode(got), stderr.String(), c.code)
		}
	}
}

func TestRemoteSummaryMatchesTheEnvironmentNameExactly(t *testing.T) {
	// Raw answers keep the order of the list as written here.
	item := func(name string, id int) string {
		return `{"name":"` + name + `","baseline":{"id":` + strconv.Itoa(id) +
			`,"status":"done","createdAt":"2026-01-01T00:00:00Z"}}`
	}
	decoys := []string{item("lab-prod", 11), item("prelab", 12), item("lab2", 13)}
	serve := func(items []string) (string, *fakeRemoteRecorder) {
		bodies := map[string]string{"/api/v1/environments": `{"items":[` + strings.Join(items, ",") + `]}`}
		for _, id := range []string{"1", "11", "12", "13"} {
			bodies["/api/v1/analyses/"+id] = `{"id":` + id + `,"status":"done","environment":"x","kind":"baseline"}`
		}
		srv, rec := fakeRemoteServe(t, fakeRemoteRoutes(bodies))
		return srv.URL, rec
	}

	server, rec := serve(decoys)
	r := testRemoteRun(t, config.CLI{}, "summary", "--environment", "lab", "--server", server)
	wantNoResult(t, r)
	want := []string{`suiro: the server has no environment "lab"; suiro environments lists them`}
	if r.stdout != "" || !slices.Equal(testRemoteLines(r.stderr), want) {
		t.Errorf("stdout %q, stderr %q, want %q", r.stdout, r.stderr, want)
	}
	if got := rec.paths(); !slices.Equal(got, []string{"/api/v1/environments"}) {
		t.Errorf("requests %q, want no analysis requested", got)
	}

	for at := range len(decoys) + 1 {
		server, rec := serve(slices.Insert(slices.Clone(decoys), at, item("lab", 1)))
		r := testRemoteRun(t, config.CLI{}, "summary", "--environment", "lab", "--server", server)
		if r.code != ExitOK || r.stderr != "" {
			t.Errorf("lab at %d: exit %d, stderr %q", at, r.code, r.stderr)
		}
		if got := rec.paths(); !slices.Equal(got, []string{"/api/v1/environments", "/api/v1/analyses/1"}) {
			t.Errorf("lab at %d: requests %q", at, got)
		}
	}
}

func TestRemoteSummaryExitFollowsTheProblemCode(t *testing.T) {
	const problem = "application/problem+json"
	cases := []struct {
		name              string
		status            int
		contentType, body string
		code              int
		want              string
	}{
		{
			"409 with another code", http.StatusConflict, problem, `{"code":"something-else","detail":"No."}`,
			ExitNoResult, "suiro: the server answered 409 something-else: No.",
		},
		{
			"409 as HTML", http.StatusConflict, "text/html", `{"code":"analysis-failed","detail":"No."}`,
			ExitNoResult, "suiro: the server answered 409 Conflict",
		},
		{
			"409 with an empty code", http.StatusConflict, problem, `{"code":"","detail":"No."}`,
			ExitNoResult, "suiro: the server answered 409 Conflict",
		},
		{
			"500 analysis-failed", http.StatusInternalServerError, problem, `{"code":"analysis-failed","detail":"No."}`,
			ExitPartial, "suiro: the server answered 500 analysis-failed: No.",
		},
		{
			"404 analysis-failed", http.StatusNotFound, problem, `{"code":"analysis-failed","detail":"No."}`,
			ExitPartial, "suiro: the server answered 404 analysis-failed: No.",
		},
	}
	for _, c := range cases {
		for _, format := range []string{"table", "json"} {
			t.Run(c.name+"/"+format, func(t *testing.T) {
				srv, _ := fakeRemoteServe(t, fakeRemoteAnswer(c.status, c.contentType, c.body))
				r := testRemoteRun(t, config.CLI{}, "summary", "--analysis", "1", "--server", srv.URL, "--format", format)
				if r.code != c.code || r.stdout != "" || !slices.Equal(testRemoteLines(r.stderr), []string{c.want}) {
					t.Errorf("exit %d, stdout %q, stderr %q; want %d and %q", r.code, r.stdout, r.stderr, c.code, c.want)
				}
			})
		}
	}
}

func TestRemoteFlagChecksComeInOrder(t *testing.T) {
	srv, rec := fakeRemoteAPI(t, fakeRemoteLister{})
	cases := []struct {
		name, message string
		args          []string
	}{
		{"positional before empty value", `unexpected argument "extra"`, []string{"--environment", "", "extra"}},
		{"selector before format", "--environment or --analysis is required", []string{"--format", "yaml"}},
		{
			"both selectors before format", "--environment and --analysis exclude each other",
			[]string{"--environment", "lab", "--analysis", "1", "--format", "yaml"},
		},
		{
			"id before format", `--analysis "abc" is not an analysis id (a positive whole number)`,
			[]string{"--analysis", "abc", "--format", "yaml"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			testRemoteWantFlagError(t, config.CLI{ServerURL: srv.URL}, "summary", wantRemoteSummaryHelp, c.message, c.args...)
		})
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("%d requests sent", n)
	}
}

// testRemoteWantFlagError checks that stderr is the error's line followed by
// the command's help.
func testRemoteWantFlagError(t *testing.T, cfg config.CLI, command, help, message string, args ...string) {
	t.Helper()
	r := testRemoteRun(t, cfg, append([]string{command}, args...)...)
	wantNoResult(t, r)
	first, rest, _ := strings.Cut(r.stderr, "\n")
	if first != "suiro: "+message {
		t.Errorf("first line %q, want %q", first, "suiro: "+message)
	}
	if strings.TrimSpace(rest) != strings.TrimSpace(help) {
		t.Errorf("after the first line:\n%s\nwant the help of %s", rest, command)
	}
}

func TestRemoteFlagsComeBeforeTheAddress(t *testing.T) {
	bad := config.CLI{ServerURL: "nonsense"}
	helps := map[string]string{"environments": wantRemoteEnvironmentsHelp, "summary": wantRemoteSummaryHelp}
	for command, help := range helps {
		for _, args := range [][]string{{"-h"}, {"--server", "nonsense", "-h"}} {
			r := testRemoteRun(t, bad, append([]string{command}, args...)...)
			if r.code != ExitOK || r.stderr != "" || strings.TrimSpace(r.stdout) != strings.TrimSpace(help) {
				t.Errorf("%s %q: exit %d, stdout %q, stderr %q", command, args, r.code, r.stdout, r.stderr)
			}
		}
		for _, server := range [][]string{nil, {"--server", "nonsense"}} {
			args := append([]string{"--format", "yaml"}, server...)
			if command == "summary" {
				args = append(args, "--analysis", "1")
			}
			testRemoteWantFlagError(t, bad, command, help, `--format "yaml" is neither table nor json`, args...)
		}
	}
	testRemoteWantFlagError(t, bad, "summary", wantRemoteSummaryHelp, "--environment or --analysis is required",
		"--server", "nonsense")
}
