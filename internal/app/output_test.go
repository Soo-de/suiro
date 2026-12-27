package app

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// sections splits table output at its empty lines. An empty line at either
// end, or two in a row, fails t.
func testSections(t *testing.T, out string) [][]string {
	t.Helper()
	body, ok := strings.CutSuffix(out, "\n")
	if !ok {
		t.Fatalf("output does not end in a newline: %q", out)
	}
	var all [][]string
	for _, block := range strings.Split(body, "\n\n") {
		if block == "" || strings.HasPrefix(block, "\n") || strings.HasSuffix(block, "\n") {
			t.Fatalf("sections are not separated by one empty line:\n%s", out)
		}
		all = append(all, strings.Split(block, "\n"))
	}
	return all
}

// squeeze reduces every run of white space to one space, so a comparison does
// not depend on column widths.
func testSqueeze(s string) string { return strings.Join(strings.Fields(s), " ") }

func testSqueezeAll(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = testSqueeze(l)
	}
	return out
}

func testDashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func testJoinCodes[T ~string](codes []T, sep string) string {
	parts := make([]string, len(codes))
	for i, c := range codes {
		parts[i] = string(c)
	}
	return strings.Join(parts, sep)
}

func wantHeaderLines(a testutil.Listed) []string {
	count := make(map[model.Verdict]int)
	for _, p := range a.Paths {
		count[p.Verdict]++
	}
	return []string{
		"status " + string(a.Status),
		"environment " + a.Environment,
		"kind " + string(a.Kind),
		"endpoints " + strconv.Itoa(len(a.Endpoints)),
		fmt.Sprintf("paths %d (allow %d, deny %d, placement %d, unknown %d)", len(a.Paths),
			count[model.Allow], count[model.Deny], count[model.PlacementDependent], count[model.Unknown]),
		"not examined " + testJoinCodes(a.Unexamined, ", "),
		"local mode no cluster profile, rule set or before side (see suiro analyze -h)",
	}
}

// tableSections is what the table of a must read, section by section, with
// white space squeezed.
func wantTableSections(a testutil.Listed) [][]string {
	paths := []string{"VERDICT SOURCE DESTINATION PORTS REASONS"}
	for _, p := range a.Paths {
		_, ports, _ := strings.Cut(p.Key.String(), " : ")
		paths = append(paths, strings.Join([]string{
			string(p.Verdict), string(p.Key.Source), string(p.Key.Destination), ports,
			testDashIfEmpty(testJoinCodes(p.Reasons, ",")),
		}, " "))
	}
	out := [][]string{wantHeaderLines(a), paths}
	if len(a.Findings) > 0 {
		findings := []string{"FINDING STATUS MODE NEW RULE SUBJECT"}
		for _, f := range a.Findings {
			isNew := "no"
			if f.New {
				isNew = "yes"
			}
			findings = append(findings, testSqueeze(strings.Join([]string{
				string(f.Kind), string(f.Status), testDashIfEmpty(string(f.Mode)), isNew, f.Rule, f.Subject,
			}, " ")))
		}
		out = append(out, findings)
	}
	if len(a.Problems) > 0 {
		problems := []string{"PROBLEM LEVEL SUBJECT MESSAGE"}
		for _, p := range a.Problems {
			problems = append(problems, testSqueeze(strings.Join([]string{
				string(p.Reason), string(model.LevelOf(p.Reason)), p.Subject, testDashIfEmpty(p.Message),
			}, " ")))
		}
		out = append(out, problems)
	}
	return out
}

// bothFormats analyzes b as table and JSON, checks the exit codes agree and
// holds the table to the JSON result.
func testBothFormats(t *testing.T, b model.Bundle) (testutil.Listed, [][]string) {
	t.Helper()
	file := testWriteBundle(t, b)
	asJSON := testRunCLI(t, "analyze", "--bundle", file, "--format", "json")
	table := testRunCLI(t, "analyze", "--bundle", file, "--format", "table")
	if asJSON.code != table.code {
		t.Errorf("exit %d as JSON, %d as table", asJSON.code, table.code)
	}
	a := testDecodeAnalysis(t, asJSON.stdout)
	if !strings.HasPrefix(table.stdout, "status") {
		t.Fatalf("table does not start with status: %q; stderr %q", table.stdout, table.stderr)
	}
	got, want := testSections(t, table.stdout), wantTableSections(a)
	if len(got) != len(want) {
		t.Fatalf("%d sections, want %d (%d findings, %d problems):\n%s",
			len(got), len(want), len(a.Findings), len(a.Problems), table.stdout)
	}
	for i := range want {
		if lines := testSqueezeAll(got[i]); !slices.Equal(lines, want[i]) {
			t.Errorf("section %d:\n%s\nwant:\n%s", i, strings.Join(lines, "\n"), strings.Join(want[i], "\n"))
		}
	}
	return a, got
}

func TestTableCellsHoldNoControlCharacters(t *testing.T) {
	// Line breaks that would forge headers, a cursor movement, DEL and C1.
	const hostile = "a\nFINDING STATUS MODE NEW RULE SUBJECT\n\nPROBLEM LEVEL SUBJECT MESSAGE" +
		"\tb\rc\u001b[1A\u001b[2Kd\v\f\x00\x7f\u0085\u009be"
	blanked := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, hostile)
	for _, name := range []string{"np-deny-all-ingress", "expectations"} {
		t.Run(name, func(t *testing.T) {
			run := func(message string) (testutil.Listed, string) {
				b := testScenario(t, name)
				b.Problems = append(b.Problems, model.Problem{
					Reason: model.ReasonSourceStale, Subject: string(b.Sources[0].ID), Message: message,
				})
				slices.SortStableFunc(b.Problems, func(x, y model.Problem) int {
					return cmp.Or(cmp.Compare(x.Reason, y.Reason), cmp.Compare(x.Subject, y.Subject))
				})
				file := testWriteBundle(t, b)
				r := testRunCLI(t, "analyze", "--bundle", file)
				if r.code != ExitOK {
					t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
				}
				return testAnalysisOf(t, file), r.stdout
			}
			a, got := run(hostile)
			_, clean := run(blanked)
			if !slices.ContainsFunc(a.Problems, func(p model.Problem) bool { return p.Message == hostile }) {
				t.Fatalf("the message does not reach the analysis: %+v", a.Problems)
			}
			if i := strings.IndexFunc(got, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }); i >= 0 {
				t.Errorf("control character at byte %d of %q", i, got)
			}
			if g, w := strings.Count(got, "\n"), strings.Count(clean, "\n"); g != w {
				t.Errorf("%d lines, want %d:\n%q", g, w, got)
			}
			headers := func(prefix string) int {
				n := 0
				for _, line := range strings.Split(got, "\n") {
					if strings.HasPrefix(line, prefix) {
						n++
					}
				}
				return n
			}
			wantFinding := 0
			if len(a.Findings) > 0 {
				wantFinding = 1
			}
			if f, p := headers("FINDING"), headers("PROBLEM"); f != wantFinding || p != 1 {
				t.Errorf("%d FINDING and %d PROBLEM headers, want %d and 1:\n%s", f, p, wantFinding, got)
			}
			// Each control character became one space, so the tables are equal.
			if got != clean {
				t.Errorf("table:\n%q\nwant:\n%q", got, clean)
			}
		})
	}
}

// fieldColumns is the rune column each of the first n fields starts in.
func testFieldColumns(line string, n int) []int {
	var out []int
	inField := false
	for i, r := range []rune(line) {
		space := r == ' ' || r == '\t'
		if !space && !inField && len(out) < n {
			out = append(out, i)
		}
		inField = !space
	}
	return out
}

func TestTableAgreesWithJSON(t *testing.T) {
	names, bundles := testScenarioBundles(t)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			_, got := testBothFormats(t, bundles[name])
			if len(got) < 2 {
				return
			}
			paths := got[1]
			want := testFieldColumns(paths[0], 5)
			for _, row := range paths {
				if strings.Contains(row, "\t") || !utf8.ValidString(row) {
					t.Errorf("row is not aligned with spaces: %q", row)
				}
				if cols := testFieldColumns(row, 5); !slices.Equal(cols, want) {
					t.Errorf("columns start at %v, header at %v: %q", cols, want, row)
				}
			}
		})
	}
}

func TestTableWithoutPaths(t *testing.T) {
	b := testValidBundle(t)
	b.Snapshots, b.UsedNamespaces = b.Snapshots[:0], nil
	b.Problems = []model.Problem{
		testProblem(model.ReasonSourceUnread, "payments/api"),
		testProblem(model.ReasonSourceUnread, "shop/front"),
	}
	a, got := testBothFormats(t, b)
	if len(a.Paths) != 0 {
		t.Fatalf("%d paths without any snapshot", len(a.Paths))
	}
	if len(got) < 2 || len(got[1]) != 1 {
		t.Errorf("want a paths section with only its header, got %q", got)
	}
}

func TestPartialTableShowsItsProblems(t *testing.T) {
	b := testValidBundle(t)
	b.Snapshots = b.Snapshots[:1]
	b.Problems = []model.Problem{
		{Reason: model.ReasonSourceStale, Subject: "payments/api", Message: "the latest read failed"},
		testProblem(model.ReasonSourceUnread, "shop/front"),
	}
	a, got := testBothFormats(t, b)
	if a.Status != model.AnalysisPartial {
		t.Fatalf("status %s", a.Status)
	}
	if testSqueeze(got[0][0]) != "status partial" {
		t.Errorf("first line %q", got[0][0])
	}
	rows := testSqueezeAll(got[len(got)-1])
	for _, want := range []string{
		"source-unread input shop/front -",
		"source-stale warning payments/api the latest read failed",
	} {
		if !slices.Contains(rows, want) {
			t.Errorf("problem rows %q lack %q", rows, want)
		}
	}
}

func TestTableSectionsAreOptional(t *testing.T) {
	// One bundle with neither findings nor problems, one with findings, one
	// with an input-level problem.
	a, got := testBothFormats(t, testValidBundle(t))
	if len(a.Findings) != 0 || len(a.Problems) != 0 || len(got) != 2 {
		t.Errorf("%d findings, %d problems, %d sections, want none, none and 2", len(a.Findings), len(a.Problems), len(got))
	}
	a, _ = testBothFormats(t, testScenario(t, "expectations"))
	if len(a.Findings) < 2 {
		t.Errorf("expectations: %d findings, want several", len(a.Findings))
	}
	a, _ = testBothFormats(t, testScenario(t, "np-invalid"))
	if a.Status != model.AnalysisPartial || len(a.Problems) < 2 {
		t.Errorf("np-invalid: status %s, %d problems", a.Status, len(a.Problems))
	}
}
