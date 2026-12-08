package app

import (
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
)

const testRemoteEnvironmentHeader = "ENVIRONMENT ANALYSIS ROLE STATUS CREATED"

const wantRemoteEnvironmentsHelp = `Usage: suiro environments [--server <url>] [--format table|json]

Lists the environments of a running server, each with its baseline
analysis in force and, when a newer baseline attempt did not succeed, that
attempt. An environment the server has not analyzed yet has neither.

Flags:
  --server <url>          the server: http://<host>[:<port>] or https://...
                          (default SUIRO_SERVER_URL, else http://localhost:8080)
  --format table|json     output format (default table); json prints the
                          server's answer as it is, indented

Exit codes:
  0  the list is printed
  2  usage error, or no result: the server cannot be reached or answers
     with an error
`

// testRemoteTable runs a server command that must print a table and returns
// its lines with white space squeezed.
func testRemoteTable(t *testing.T, server string, args ...string) []string {
	t.Helper()
	r := testRemoteRun(t, config.CLI{}, append(args, "--server", server)...)
	if r.code != ExitOK || r.stderr != "" {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	return testSqueezeAll(strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n"))
}

func TestRemoteEnvironmentsOfBundleServer(t *testing.T) {
	srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{
		"b.json": testValidBundle(t),
		"a.json": testValidBundle(t),
	}))
	want := []string{testRemoteEnvironmentHeader}
	for _, e := range testServerEnvironments(t, srv) {
		want = append(want, strings.Join([]string{
			e.Name, strconv.FormatInt(int64(e.Baseline.ID), 10), "baseline", string(e.Baseline.Status),
			e.Baseline.CreatedAt.UTC().Format(time.RFC3339),
		}, " "))
	}
	if len(want) != 3 {
		t.Fatalf("want two environments, got %q", want)
	}
	if got := testRemoteTable(t, srv.URL, "environments"); !slices.Equal(got, want) {
		t.Errorf("table %q, want %q", got, want)
	}
	if got := testRemoteTable(t, srv.URL, "environments", "--format", "table"); !slices.Equal(got, want) {
		t.Errorf("--format table %q, want %q", got, want)
	}

	r := testRemoteRun(t, config.CLI{}, "environments", "--server", srv.URL+"/", "--format", "json")
	if r.code != ExitOK || r.stderr != "" {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	testRemoteWantJSON(t, r.stdout, testRemoteBody(t, srv, "/api/v1/environments"))
}

func TestRemoteEnvironmentRows(t *testing.T) {
	at := time.Date(2026, 5, 6, 7, 8, 9, 500, time.FixedZone("plus3", 3*60*60))
	ref := func(id model.AnalysisID, s model.AnalysisStatus) *api.AnalysisRef {
		return &api.AnalysisRef{ID: id, Status: s, CreatedAt: at}
	}
	srv, rec := fakeRemoteAPI(t, fakeRemoteLister{environments: []api.Environment{
		{Name: "attempt", LatestAttempt: ref(4, model.AnalysisFailed)},
		{Name: "both", Baseline: ref(2, model.AnalysisPartial), LatestAttempt: ref(3, model.AnalysisFailed)},
		{Name: "empty"},
	}})
	const created = "2026-05-06T04:08:09Z"
	want := []string{
		testRemoteEnvironmentHeader,
		"attempt 4 latest attempt failed " + created,
		"both 2 baseline partial " + created,
		"both 3 latest attempt failed " + created,
		"empty - - - -",
	}
	// A failed attempt does not change the exit code of the list.
	if got := testRemoteTable(t, srv.URL, "environments"); !slices.Equal(got, want) {
		t.Errorf("table %q, want %q", got, want)
	}
	if got := rec.paths(); !slices.Equal(got, []string{"/api/v1/environments"}) {
		t.Errorf("requests %q", got)
	}
}

func TestRemoteEnvironmentsKeepUnknownFields(t *testing.T) {
	const body = `{"items":[{"name":"x\ny\u001bz","surprise":"kept"}],"next":"more","later":1}`
	srv, rec := fakeRemoteServe(t, fakeRemoteAnswer(http.StatusOK, "application/json", body))
	r := testRemoteRun(t, config.CLI{}, "environments", "--server", srv.URL, "--format", "json")
	if r.code != ExitOK {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	testRemoteWantJSON(t, r.stdout, []byte(body))
	want := []string{testRemoteEnvironmentHeader, "x y z - - - -"}
	got := testRemoteTable(t, srv.URL, "environments")
	if !slices.Equal(got, want) {
		t.Errorf("table %q, want %q", got, want)
	}
	if strings.IndexFunc(strings.Join(got, ""), unicode.IsControl) >= 0 {
		t.Errorf("control characters in %q", got)
	}
	// next is not followed.
	if n := len(rec.all()); n != 2 {
		t.Errorf("%d requests for two runs", n)
	}
}

func TestRemoteEnvironmentsFailures(t *testing.T) {
	failing, _ := fakeRemoteAPI(t, fakeRemoteLister{err: errors.New("database down")})
	dead := "http://" + fakeRemoteDeadAddress(t)
	cases := []struct{ name, server, want string }{
		{"unreachable", dead, "suiro: cannot reach the server at " + dead + ": "},
		{"500", failing.URL, "suiro: the server answered 500 internal-error: The request failed unexpectedly."},
	}
	for _, c := range cases {
		for _, format := range []string{"table", "json"} {
			t.Run(c.name+"/"+format, func(t *testing.T) {
				r := testRemoteRun(t, config.CLI{}, "environments", "--server", c.server, "--format", format)
				wantNoResult(t, r)
				if !testHasLine(r.stderr, c.want) || strings.Contains(r.stderr, "/api/v1") {
					t.Errorf("stderr %q, want %q and no URL path", r.stderr, c.want)
				}
			})
		}
	}
}

// testRemoteWantUsageError runs args against a server that counts requests:
// the command stops with the message and its help before asking anything.
func testRemoteWantUsageError(t *testing.T, command, message string, args ...string) {
	t.Helper()
	srv, rec := fakeRemoteAPI(t, fakeRemoteLister{})
	r := testRemoteRun(t, config.CLI{ServerURL: srv.URL}, append([]string{command}, args...)...)
	wantNoResult(t, r)
	for _, want := range []string{message, "Usage: suiro " + command} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr %q lacks %q", r.stderr, want)
		}
	}
	if n := len(rec.all()); n != 0 {
		t.Errorf("%d requests sent", n)
	}
}

func TestRemoteEnvironmentsUsageErrors(t *testing.T) {
	cases := map[string]struct {
		message string
		args    []string
	}{
		"positional":   {`unexpected argument "extra"`, []string{"extra"}},
		"format yaml":  {`--format "yaml" is neither table nor json`, []string{"--format", "yaml"}},
		"format empty": {`--format "" is neither table nor json`, []string{"--format", ""}},
		"unknown flag": {"nope", []string{"--nope"}},
		"environment":  {"environment", []string{"--environment", "lab"}},
		"analysis":     {"analysis", []string{"--analysis", "1"}},
		"empty server": {"--server needs a value", []string{"--server="}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			testRemoteWantUsageError(t, "environments", c.message, c.args...)
		})
	}
}

func TestRemoteEnvironmentsHelp(t *testing.T) {
	for _, arg := range []string{"-h", "--help"} {
		r := testRemoteRun(t, config.CLI{}, "environments", arg)
		if r.code != ExitOK || r.stderr != "" {
			t.Errorf("%s: exit %d, stderr %q", arg, r.code, r.stderr)
		}
		if got, want := strings.TrimSpace(r.stdout), strings.TrimSpace(wantRemoteEnvironmentsHelp); got != want {
			t.Errorf("%s: help:\n%s\nwant:\n%s", arg, got, want)
		}
	}
}

func TestRemoteHelpListsServerCommands(t *testing.T) {
	r := testRunCLI(t, "help")
	for _, want := range []string{
		"Usage: suiro <command>\n",
		"  analyze   analyze a bundle file or a folder in process (local mode); see suiro analyze -h\n" +
			"  version   print the build version\n" +
			"  help      show this help\n",
		"\n\nCommands that read a running server's results (see suiro <command> -h):\n" +
			"  environments  list the environments and their analyses\n" +
			"  summary       print an analysis: status, path counts, findings, problems\n",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("usage lacks %q:\n%s", want, r.stdout)
		}
	}
}

func TestRemoteEnvironmentsFailWhenStdoutFails(t *testing.T) {
	srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{"a.json": testValidBundle(t)}))
	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			wantWriteFailure(t, ExitOK, "environments", "--server", srv.URL, "--format", format)
		})
	}
	for _, command := range []string{"environments", "summary"} {
		t.Run(command+" help", func(t *testing.T) {
			wantWriteFailure(t, ExitOK, command, "-h")
		})
	}
}
