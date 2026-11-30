package app

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/version"
)

const wantAnalyzeHelp = `Usage: suiro analyze --bundle <file> [--format table|json] [--explain <path key>]

Analyzes a bundle file (the JSON of one model.Bundle) in process with the
Kubernetes adapters and prints the analysis. Local mode is a test and output
tool; asking the server is the real path. From a source checkout,
"make bundles" writes one bundle per conformance scenario into bin/bundles/.

Local mode knows no cluster profile, rule set or before side and ignores
those the bundle carries: a NetworkPolicy step that would block is
undetermined (policy-enforcement-unknown), so no path is denied, no
forbidden or hygiene rule is checked and every finding is new. Sources of
kind aws are not read.

Flags:
  --bundle <file>       bundle to analyze (required)
  --format table|json   output format (default table)
  --explain <path key>  print one path's chains instead of the analysis:
                        "<source> → <destination> : <protocol>/<ports>" from a
                        row of the paths table ("->" is accepted for "→")

Exit codes:
  0  the analysis is done and no finding stops a pull request
  1  a new finding of a block-mode rule is violated or unverifiable
  2  usage error, or no result: the bundle cannot be read, is invalid or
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
			r := runCLI(t, arg)
			if r.code != ExitOK {
				t.Errorf("exit %d, want 0; stderr %q", r.code, r.stderr)
			}
			for _, want := range []string{
				"Usage", "version", "help",
				"analyze   analyze a bundle file in process (local mode); see suiro analyze -h",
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

	r := runCLI(t, "version")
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
			r := runCLI(t, args...)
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
	r := runCLI(t, "analyze", "-h")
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
	valid := writeBundle(t, validBundle(t))
	missing := filepath.Join(t.TempDir(), "absent.json")
	cases := map[string][]string{
		"missing --bundle":         {"analyze"},
		"only --format":            {"analyze", "--format", "json"},
		"empty --bundle":           {"analyze", "--bundle", ""},
		"--bundle without a value": {"analyze", "--bundle"},
		"unknown flag":             {"analyze", "--bundle", valid, "--profile", "lab"},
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
			wantNoResult(t, runCLI(t, args...))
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
