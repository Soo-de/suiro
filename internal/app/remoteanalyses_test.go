package app

import (
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

const (
	testAnalysesHeader = "ANALYSIS ENVIRONMENT KIND PULL REQUEST STATUS CREATED VERSION " +
		"ALLOW DENY PLACEMENT UNKNOWN NEW FINDINGS"
	// testAnalysesCreated is fakeRemoteCreated as the tables print it.
	testAnalysesCreated = "2026-03-04T05:06:07Z"
	testAnalysesRepo    = "https://github.com/acme/payments"
)

func testAnalysesNote(next string) string {
	return "suiro: more analyses follow; for the next page use --cursor " + next + " with the same other flags\n"
}

// testAnalysesSamples are stored as the analyses 1 to 5: a first baseline, a
// failed one, a compared pull request without new findings, one with two new
// findings, and one without a preview.
func testAnalysesSamples() []testutil.Listed {
	first := storetest.Lab()
	failed := storetest.Failed()
	quiet := testLiveAnalysis("lab", model.AnalysisDone, true)
	quiet.Base = 1
	found := testLiveAnalysis("staging", model.AnalysisPartial, true)
	found.Base = 1
	for _, rule := range []string{"r1", "r2"} {
		found.Findings = append(found.Findings, model.Finding{
			Kind: model.FindingHygiene, Rule: rule, Subject: "object", Status: model.Violated, New: true,
		})
	}
	noPreview := testLiveAnalysis("lab", model.AnalysisNoPreview, true)
	return []testutil.Listed{first, failed, quiet, found, noPreview}
}

func testAnalysesRows() []string {
	pr := testAnalysesRepo + "#7"
	at := testAnalysesCreated + " test "
	return []string{
		"5 lab pr " + pr + " no_preview " + at + "- - - - -",
		"4 staging pr " + pr + " partial " + at + "4 2 2 1 2",
		"3 lab pr " + pr + " done " + at + "4 2 2 1 0",
		"2 lab baseline - failed " + at + "- - - - -",
		"1 lab baseline - done " + at + "4 2 2 1 not compared",
	}
}

func TestRemoteAnalysesTable(t *testing.T) {
	srv, rec := fakeRemoteAPI(t, fakeRemoteLister{}, testAnalysesSamples()...)
	want := append([]string{testAnalysesHeader}, testAnalysesRows()...)
	if got := testRemoteTable(t, srv.URL, "analyses"); !slices.Equal(got, want) {
		t.Errorf("table %q, want %q", got, want)
	}
	if got := testRemoteTable(t, srv.URL, "analyses", "--format", "table"); !slices.Equal(got, want) {
		t.Errorf("--format table %q, want %q", got, want)
	}
	for _, r := range rec.all() {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/analyses" || r.URL.RawQuery != "" {
			t.Errorf("request %s %s", r.Method, r.URL)
		}
	}
	if n := len(rec.all()); n != 2 {
		t.Errorf("%d requests for two runs", n)
	}
}

func TestRemoteAnalysesEmptyListIsTheHeader(t *testing.T) {
	srv, _ := fakeRemoteAPI(t, fakeRemoteLister{})
	if got := testRemoteTable(t, srv.URL, "analyses"); !slices.Equal(got, []string{testAnalysesHeader}) {
		t.Errorf("table %q, want the header alone", got)
	}
}

// The status decides whether counts are printed, whatever the body holds.
func TestRemoteAnalysesCountsFollowTheStatus(t *testing.T) {
	item := func(id, status, rest string) string {
		return `{"id":` + id + `,"environment":"lab","kind":"baseline","status":"` + status +
			`","createdAt":"2026-05-06T07:08:09.5+03:00","toolVersion":"v1"` + rest + `}`
	}
	const counts = `,"verdicts":{"allow":0,"deny":0,"placement":0,"unknown":0}`
	body := `{"items":[` + strings.Join([]string{
		item("5", "failed", counts+`,"newFindings":0`),
		item("4", "no_preview", counts+`,"newFindings":3`),
		item("3", "done", counts),
		item("2", "partial", counts),
		item("1", "done", counts+`,"newFindings":0`),
	}, ",") + `]}`
	srv, _ := fakeRemoteServe(t, fakeRemoteRoutes(map[string]string{"/api/v1/analyses": body}))
	row := func(id, status, counts string) string {
		return id + " lab baseline - " + status + " 2026-05-06T04:08:09Z v1 " + counts
	}
	want := []string{
		testAnalysesHeader,
		row("5", "failed", "- - - - -"),
		row("4", "no_preview", "- - - - -"),
		row("3", "done", "0 0 0 0 not compared"),
		row("2", "partial", "0 0 0 0 not compared"),
		row("1", "done", "0 0 0 0 0"),
	}
	if got := testRemoteTable(t, srv.URL, "analyses"); !slices.Equal(got, want) {
		t.Errorf("table %q, want %q", got, want)
	}
}

func TestRemoteAnalysesJSONIsTheAnswer(t *testing.T) {
	const body = `{"items":[{"id":1,"surprise":"kept"}],"later":1}`
	srv, _ := fakeRemoteServe(t, fakeRemoteAnswer(http.StatusOK, "application/json", body))
	r := testRemoteRun(t, config.CLI{}, "analyses", "--server", srv.URL, "--format", "json")
	if r.code != ExitOK || r.stderr != "" {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	testRemoteWantJSON(t, r.stdout, []byte(body))
}

func TestRemoteAnalysesPages(t *testing.T) {
	srv, _ := fakeRemoteAPI(t, fakeRemoteLister{}, testAnalysesSamples()...)
	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			var rows []string
			cursor := []string{}
			for page := 0; ; page++ {
				if page > 5 {
					t.Fatal("the pages do not end")
				}
				args := slices.Concat([]string{"analyses", "--environment", "lab", "--limit", "1",
					"--server", srv.URL, "--format", format}, cursor)
				r := testRemoteRun(t, config.CLI{}, args...)
				if r.code != ExitOK {
					t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
				}
				if format == "table" {
					lines := testSqueezeAll(strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n"))
					rows = append(rows, lines[1:]...)
				} else {
					rows = append(rows, "page")
				}
				if r.stderr == "" {
					break
				}
				rest, ok := strings.CutPrefix(r.stderr, "suiro: more analyses follow; for the next page use --cursor ")
				next, _, ok2 := strings.Cut(rest, " ")
				if !ok || !ok2 || r.stderr != testAnalysesNote(next) {
					t.Fatalf("stderr %q", r.stderr)
				}
				cursor = []string{"--cursor", next}
			}
			want := testAnalysesRows()
			want = []string{want[0], want[2], want[3], want[4]}
			if format == "json" {
				want = []string{"page", "page", "page", "page"}
			}
			if !slices.Equal(rows, want) {
				t.Errorf("rows %q, want %q", rows, want)
			}
		})
	}
}

func TestRemoteAnalysesQuery(t *testing.T) {
	const odd = "a b&x=1#f?%2F+;"
	for name, c := range map[string]struct {
		args []string
		want url.Values
	}{
		"no flags": {nil, url.Values{}},
		"every flag": {
			[]string{"--environment", odd, "--kind", "pr", "--repo", odd, "--pull-request", "7",
				"--limit", "5", "--cursor", "c d"},
			url.Values{"environment": {odd}, "kind": {"pr"}, "repoURL": {odd}, "pullRequest": {"7"},
				"limit": {"5"}, "cursor": {"c d"}},
		},
		"unchecked values": {
			[]string{"--kind", "other", "--pull-request", "+x", "--limit", "007"},
			url.Values{"kind": {"other"}, "pullRequest": {"+x"}, "limit": {"007"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, rec := fakeRemoteServe(t, fakeRemoteRoutes(map[string]string{"/api/v1/analyses": `{"items":[]}`}))
			r := testRemoteRun(t, config.CLI{ServerURL: srv.URL}, append([]string{"analyses"}, c.args...)...)
			if r.code != ExitOK || r.stderr != "" {
				t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
			}
			reqs := rec.all()
			if len(reqs) != 1 {
				t.Fatalf("%d requests", len(reqs))
			}
			if got := reqs[0].URL.Query(); reqs[0].URL.Path != "/api/v1/analyses" || !reflect.DeepEqual(got, c.want) {
				t.Errorf("request %s, query %q, want %q", reqs[0].URL.Path, got, c.want)
			}
		})
	}
}

func TestRemoteAnalysesFailures(t *testing.T) {
	srv, _ := fakeRemoteAPI(t, fakeRemoteLister{}, storetest.Lab())
	broken, _ := fakeRemoteServe(t, fakeRemoteAnswer(http.StatusInternalServerError, "application/problem+json",
		`{"type":"about:blank","title":"Internal Server Error","status":500,"code":"internal-error",`+
			`"detail":"The request failed unexpectedly."}`))
	dead := "http://" + fakeRemoteDeadAddress(t)
	for name, c := range map[string]struct {
		server, want string
		args         []string
	}{
		"unreachable": {dead, "suiro: cannot reach the server at " + dead + ": ", nil},
		"500":         {broken.URL, "suiro: the server answered 500 internal-error: The request failed unexpectedly.", nil},
		"400": {srv.URL, "suiro: the server answered 400 invalid-parameter: kind must be baseline or pr.",
			[]string{"--kind", "other"}},
		"400 limit": {srv.URL, "suiro: the server answered 400 invalid-parameter: limit must be between 1 and 1000.",
			[]string{"--limit", "0"}},
	} {
		for _, format := range []string{"table", "json"} {
			t.Run(name+"/"+format, func(t *testing.T) {
				args := append([]string{"analyses", "--server", c.server, "--format", format}, c.args...)
				r := testRemoteRun(t, config.CLI{}, args...)
				wantNoResult(t, r)
				if !testHasLine(r.stderr, c.want) {
					t.Errorf("stderr %q, want %q", r.stderr, c.want)
				}
			})
		}
	}
}

func TestRemoteAnalysesUsageErrors(t *testing.T) {
	type usage struct {
		message string
		args    []string
	}
	cases := map[string]usage{
		"positional":    {`unexpected argument "extra"`, []string{"extra"}},
		"format yaml":   {`--format "yaml" is neither table nor json`, []string{"--format", "yaml"}},
		"unknown flag":  {"nope", []string{"--nope"}},
		"analysis flag": {"-analysis", []string{"--analysis", "1"}},
	}
	for _, name := range []string{"environment", "kind", "repo", "pull-request", "limit", "cursor", "server"} {
		cases["empty "+name] = usage{"--" + name + " needs a value", []string{"--" + name, ""}}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			testRemoteWantUsageError(t, "analyses", c.message, c.args...)
		})
	}
}

func TestRemoteAnalysesHelp(t *testing.T) {
	for _, arg := range []string{"-h", "--help"} {
		r := testRemoteRun(t, config.CLI{}, "analyses", arg)
		if r.code != ExitOK || r.stderr != "" || !strings.HasPrefix(r.stdout, "Usage: suiro analyses") {
			t.Errorf("%s: exit %d, stderr %q, stdout %q", arg, r.code, r.stderr, r.stdout)
		}
		for _, flag := range []string{
			"--environment", "--kind", "--repo", "--pull-request", "--limit", "--cursor", "--server", "--format",
		} {
			if !strings.Contains(r.stdout, flag) {
				t.Errorf("%s: help does not name %s", arg, flag)
			}
		}
	}
}

func TestRemoteAnalysesInTheCommandList(t *testing.T) {
	r := testRunCLI(t, "help")
	lines := strings.Split(r.stdout, "\n")
	i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "  explain") })
	if i < 0 || i+1 >= len(lines) || !strings.HasPrefix(lines[i+1], "  analyses") {
		t.Errorf("help has no analyses line directly after explain:\n%s", r.stdout)
	}
}
