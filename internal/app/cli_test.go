package app

import (
	"bytes"
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/version"
)

const wantAnalyzeHelp = `Usage: suiro analyze --bundle <file> [--profile <file>] [--format table|json]
                     [--explain <path key>]
       suiro analyze --dir <folder> --registrations <folder>
                     [--environment <name>] [--profile <file>] [--format table|json]
                     [--explain <path key>]

Analyzes a bundle file (the JSON of one model.Bundle), or the applications
of a registrations folder, read from a working tree, in process with the
Kubernetes adapters and prints the analysis. Local mode is a test and output
tool; asking the server is the real path. From a source checkout, "make
bundles" writes one bundle per conformance scenario into bin/bundles/.

With --dir the folder is read as one repository's working tree, files git
would ignore included, and every application the registrations folder lists
for the environment is rendered from it at its path, as git-collector
renders it from git. Every file of the registrations folder must load and
be in force, and the applications must be on one repository. Sources of
kind aws are not read, nor, with --dir, the cluster source.

Local mode knows no rule set or before side and ignores those a bundle
carries: no forbidden or hygiene rule is checked and every finding is new.
It knows a cluster profile only from --profile, which replaces any profile
a bundle carries, and with --dir from the environment's registration, which
is used instead of --profile; without one a NetworkPolicy step that would
block is undetermined (policy-enforcement-unknown), so no path is denied.

Flags:
  --bundle <file>         bundle to analyze
  --dir <folder>          folder to read instead of a bundle
  --registrations <folder>
                          registrations folder: one YAML file per environment
                          and per application (with --dir)
  --environment <name>    environment to analyze (with --dir; required when
                          the folder declares more than one)
  --profile <file>        cluster profile: YAML with the fields of the
                          server's cluster profile, as the Helm values hold it
  --format table|json     output format (default table)
  --explain <path key>    print one path's chains instead of the analysis:
                          "<source> → <destination> : <protocol>/<ports>" from a
                          row of the paths table ("->" is accepted for "→")

Exit codes:
  0  the analysis is done and no finding stops a pull request
  1  a new finding of a block-mode rule is violated or unverifiable
  2  usage error, or no result: the input cannot be read, is invalid or
     cannot be analyzed
  3  the analysis is partial: some input was unusable, so it is not clean
`

func TestExitCodeValues(t *testing.T) {
	got := []int{ExitOK, ExitBlocked, ExitNoResult, ExitPartial, ExitPending}
	for want, code := range got {
		if code != want {
			t.Errorf("exit constant %d is %d", want, code)
		}
	}
}

func TestExitCode(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"nil", nil, ExitOK},
		{"blocked", &StatusError{Code: ExitBlocked}, ExitBlocked},
		{"no result", &StatusError{Code: ExitNoResult}, ExitNoResult},
		{"partial", &StatusError{Code: ExitPartial}, ExitPartial},
		{"pending", &StatusError{Code: ExitPending}, ExitPending},
		{"other error", errors.New("boom"), ExitNoResult},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ExitCode(c.err); got != c.want {
				t.Errorf("ExitCode(%v) = %d, want %d", c.err, got, c.want)
			}
		})
	}
}

func TestStatusErrorText(t *testing.T) {
	if got := (&StatusError{Code: 3}).Error(); got != "exit status 3" {
		t.Errorf("Error() = %q", got)
	}
}

func TestHelpListsCommands(t *testing.T) {
	for _, arg := range []string{"help", "-h", "--help"} {
		t.Run(arg, func(t *testing.T) {
			r := testRunCLI(t, arg)
			if r.code != ExitOK {
				t.Errorf("exit %d, want 0; stderr %q", r.code, r.stderr)
			}
			for _, want := range []string{
				"Usage", "version", "help",
				"analyze   analyze a bundle file or a folder in process (local mode); see suiro analyze -h",
			} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("usage on stdout lacks %q: %q", want, r.stdout)
				}
			}
		})
	}
}

func TestVersionCommand(t *testing.T) {
	old := version.Version
	version.Version = "v9.8.7-test"
	t.Cleanup(func() { version.Version = old })

	r := testRunCLI(t, "version")
	if r.code != ExitOK || !strings.Contains(r.stdout, "v9.8.7-test") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestUsageErrorsWithoutAnalyze(t *testing.T) {
	for name, args := range map[string][]string{
		"no arguments":    nil,
		"empty arguments": {},
		"unknown command": {"nope"},
	} {
		t.Run(name, func(t *testing.T) {
			r := testRunCLI(t, args...)
			if r.code != ExitNoResult {
				t.Errorf("exit %d, want %d", r.code, ExitNoResult)
			}
			if !strings.Contains(r.stderr, "Usage") {
				t.Errorf("stderr lacks the usage: %q", r.stderr)
			}
		})
	}
}

func TestAnalyzeHelp(t *testing.T) {
	r := testRunCLI(t, "analyze", "-h")
	if r.code != ExitOK {
		t.Errorf("exit %d, want 0; stderr %q", r.code, r.stderr)
	}
	for _, want := range []string{
		"--bundle", "--format", "--explain", "cluster profile", "rule set", "before side",
		"policy-enforcement-unknown", "\n  0  ", "\n  1  ", "\n  2  ", "\n  3  ",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("help lacks %q", want)
		}
	}
	if got, want := strings.TrimSpace(r.stdout), strings.TrimSpace(wantAnalyzeHelp); got != want {
		t.Errorf("help text differs:\n%s\nwant:\n%s", got, want)
	}
}

func TestAnalyzeUsageErrors(t *testing.T) {
	valid := testWriteBundle(t, testValidBundle(t))
	missing := filepath.Join(t.TempDir(), "absent.json")
	cases := map[string][]string{
		"missing --bundle":         {"analyze"},
		"only --format":            {"analyze", "--format", "json"},
		"empty --bundle":           {"analyze", "--bundle", ""},
		"--bundle without a value": {"analyze", "--bundle"},
		"unknown flag":             {"analyze", "--bundle", valid, "--rules", "lab"},
		"unknown flag alone":       {"analyze", "--nope"},
		"positional after flags":   {"analyze", "--bundle", valid, "extra"},
		"positional before flags":  {"analyze", "extra", "--bundle", valid},
		"positional only":          {"analyze", valid},
		"format yaml":              {"analyze", "--bundle", valid, "--format", "yaml"},
		"format empty":             {"analyze", "--bundle", valid, "--format", ""},
		"format upper case":        {"analyze", "--bundle", valid, "--format", "JSON"},
		"file does not exist":      {"analyze", "--bundle", missing},
		"file is a directory":      {"analyze", "--bundle", t.TempDir()},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			wantNoResult(t, testRunCLI(t, args...))
		})
	}
}

// testFailingWriter fails its Write call number failAt (from 0) and, unless
// once is set, every later one.
type testFailingWriter struct {
	failAt, calls int
	once          bool
}

func (w *testFailingWriter) Write(p []byte) (int, error) {
	n := w.calls
	w.calls++
	if n == w.failAt || (!w.once && n > w.failAt) {
		return 0, errors.New("write refused")
	}
	return len(p), nil
}

// wantWriteFailure runs args once to count the writes to stdout, then makes
// each of them fail in turn: no such run may end in anything but ExitNoResult.
func wantWriteFailure(t *testing.T, success int, args ...string) {
	t.Helper()
	counter := &testFailingWriter{failAt: math.MaxInt}
	var errOut bytes.Buffer
	if code := ExitCode(RunCLI(context.Background(), config.CLI{}, args, counter, &errOut)); code != success || counter.calls == 0 {
		t.Fatalf("RunCLI(%q) with a working stdout: exit %d, want %d, %d writes; stderr %q",
			args, code, success, counter.calls, errOut.String())
	}
	for _, once := range []bool{false, true} {
		for failAt := range counter.calls {
			var stderr bytes.Buffer
			err := RunCLI(context.Background(), config.CLI{}, args, &testFailingWriter{failAt: failAt, once: once}, &stderr)
			var status *StatusError
			if !errors.As(err, &status) || status.Code != ExitNoResult || !testHasLine(stderr.String(), "suiro:") {
				t.Fatalf("RunCLI(%q), write %d of %d fails (only that one: %t): error %v, stderr %q; want exit %d and a suiro: line",
					args, failAt, counter.calls, once, err, stderr.String(), ExitNoResult)
			}
		}
	}
}

func TestAnalyzeFailsWhenStdoutFails(t *testing.T) {
	partial := testValidBundle(t)
	partial.Snapshots = partial.Snapshots[:1]
	partial.Problems = []model.Problem{testProblem(model.ReasonSourceUnread, "shop/front")}
	cases := []struct {
		name    string
		bundle  model.Bundle
		success int
		explain string
	}{
		{"done", testScenario(t, "np-deny-all-ingress"), ExitOK, testDeniedKey},
		{"findings", testScenario(t, "expectations"), ExitOK, ""},
		{"partial", partial, ExitPartial, ""},
		{"partial with an explained path", testScenario(t, "np-invalid"), ExitPartial, "first"},
	}
	for _, c := range cases {
		file := testWriteBundle(t, c.bundle)
		for _, format := range []string{"table", "json"} {
			t.Run(c.name+"/"+format, func(t *testing.T) {
				wantWriteFailure(t, c.success, "analyze", "--bundle", file, "--format", format)
			})
			if c.explain == "" {
				continue
			}
			key := c.explain
			if key == "first" {
				a := testAnalysisOf(t, file)
				if len(a.Paths) == 0 {
					t.Fatal("no paths")
				}
				key = a.Paths[0].Key.String()
			}
			t.Run(c.name+"/explain "+format, func(t *testing.T) {
				// Explaining succeeds whatever the analysis' status is.
				wantWriteFailure(t, ExitOK, "analyze", "--bundle", file, "--format", format, "--explain", key)
			})
		}
	}
}

func TestHelpAndVersionFailWhenStdoutFails(t *testing.T) {
	for _, args := range [][]string{
		{"help"}, {"-h"}, {"--help"}, {"version"}, {"analyze", "-h"}, {"analyze", "--help"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			wantWriteFailure(t, ExitOK, args...)
		})
	}
}

func TestAnalysisExit(t *testing.T) {
	finding := func(mode model.RuleMode, status model.ExpectationStatus, isNew bool) model.Finding {
		return model.Finding{Kind: model.FindingForbidden, Rule: "r", Subject: "s", Mode: mode, Status: status, New: isNew}
	}
	warn := finding(model.ModeWarn, model.Violated, true)
	blocking := finding(model.ModeBlock, model.Violated, true)
	cases := []struct {
		name     string
		status   model.AnalysisStatus
		findings []model.Finding
		want     int
	}{
		{"done, no findings", model.AnalysisDone, nil, ExitOK},
		{"done, warn violated", model.AnalysisDone, []model.Finding{warn}, ExitOK},
		{"done, warn unverifiable", model.AnalysisDone, []model.Finding{finding(model.ModeWarn, model.Unverifiable, true)}, ExitOK},
		{"done, empty mode violated", model.AnalysisDone, []model.Finding{finding("", model.Violated, true)}, ExitOK},
		{"done, empty mode unverifiable", model.AnalysisDone, []model.Finding{finding("", model.Unverifiable, true)}, ExitOK},
		{"done, new block violated", model.AnalysisDone, []model.Finding{blocking}, ExitBlocked},
		{"done, new block unverifiable", model.AnalysisDone, []model.Finding{finding(model.ModeBlock, model.Unverifiable, true)}, ExitBlocked},
		{"done, new block satisfied", model.AnalysisDone, []model.Finding{finding(model.ModeBlock, model.Satisfied, true)}, ExitOK},
		{"done, old block violated", model.AnalysisDone, []model.Finding{finding(model.ModeBlock, model.Violated, false)}, ExitOK},
		{"done, old block unverifiable", model.AnalysisDone, []model.Finding{finding(model.ModeBlock, model.Unverifiable, false)}, ExitOK},
		{"done, blocking after others", model.AnalysisDone, []model.Finding{warn, finding(model.ModeBlock, model.Violated, false), blocking}, ExitBlocked},
		{"partial, no findings", model.AnalysisPartial, nil, ExitPartial},
		{"partial, warn violated", model.AnalysisPartial, []model.Finding{warn}, ExitPartial},
		{"partial, new block violated", model.AnalysisPartial, []model.Finding{blocking}, ExitBlocked},
		{"no preview", model.AnalysisNoPreview, nil, ExitPartial},
		{"failed", model.AnalysisFailed, nil, ExitPartial},
		{"empty status is not done", "", nil, ExitPartial},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := analysisExit(model.Analysis{Status: c.status, Findings: c.findings}); got != c.want {
				t.Errorf("analysisExit = %d, want %d", got, c.want)
			}
		})
	}
}
