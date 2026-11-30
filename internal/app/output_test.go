package app

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Soo-de/suiro/internal/model"
)

// sections splits table output at its empty lines. An empty line at either
// end, or two in a row, fails t.
func sections(t *testing.T, out string) [][]string {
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
func squeeze(s string) string { return strings.Join(strings.Fields(s), " ") }

func squeezeAll(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = squeeze(l)
	}
	return out
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func joinCodes[T ~string](codes []T, sep string) string {
	parts := make([]string, len(codes))
	for i, c := range codes {
		parts[i] = string(c)
	}
	return strings.Join(parts, sep)
}

func headerLines(a model.Analysis) []string {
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
		"not examined " + joinCodes(a.Unexamined, ", "),
		"local mode no cluster profile, rule set or before side (see suiro analyze -h)",
	}
}

// tableSections is what the table of a must read, section by section, with
// white space squeezed.
func tableSections(a model.Analysis) [][]string {
	paths := []string{"VERDICT SOURCE DESTINATION PORTS REASONS"}
	for _, p := range a.Paths {
		_, ports, _ := strings.Cut(p.Key.String(), " : ")
		paths = append(paths, strings.Join([]string{
			string(p.Verdict), string(p.Key.Source), string(p.Key.Destination), ports,
			dashIfEmpty(joinCodes(p.Reasons, ",")),
		}, " "))
	}
	out := [][]string{headerLines(a), paths}
	if len(a.Findings) > 0 {
		findings := []string{"FINDING STATUS MODE NEW RULE SUBJECT"}
		for _, f := range a.Findings {
			isNew := "no"
			if f.New {
				isNew = "yes"
			}
			findings = append(findings, squeeze(strings.Join([]string{
				string(f.Kind), string(f.Status), dashIfEmpty(string(f.Mode)), isNew, f.Rule, f.Subject,
			}, " ")))
		}
		out = append(out, findings)
	}
	if len(a.Problems) > 0 {
		problems := []string{"PROBLEM LEVEL SUBJECT MESSAGE"}
		for _, p := range a.Problems {
			problems = append(problems, squeeze(strings.Join([]string{
				string(p.Reason), string(model.LevelOf(p.Reason)), p.Subject, dashIfEmpty(p.Message),
			}, " ")))
		}
		out = append(out, problems)
	}
	return out
}

// bothFormats analyzes b as table and JSON, checks the exit codes agree and
// holds the table to the JSON result.
func bothFormats(t *testing.T, b model.Bundle) (model.Analysis, [][]string) {
	t.Helper()
	file := writeBundle(t, b)
	asJSON := runCLI(t, "analyze", "--bundle", file, "--format", "json")
	table := runCLI(t, "analyze", "--bundle", file, "--format", "table")
	if asJSON.code != table.code {
		t.Errorf("exit %d as JSON, %d as table", asJSON.code, table.code)
	}
	a := decodeAnalysis(t, asJSON.stdout)
	if !strings.HasPrefix(table.stdout, "status") {
		t.Fatalf("table does not start with status: %q; stderr %q", table.stdout, table.stderr)
	}
	got, want := sections(t, table.stdout), tableSections(a)
	if len(got) != len(want) {
		t.Fatalf("%d sections, want %d (%d findings, %d problems):\n%s",
			len(got), len(want), len(a.Findings), len(a.Problems), table.stdout)
	}
	for i := range want {
		if lines := squeezeAll(got[i]); !slices.Equal(lines, want[i]) {
			t.Errorf("section %d:\n%s\nwant:\n%s", i, strings.Join(lines, "\n"), strings.Join(want[i], "\n"))
		}
	}
	return a, got
}

// fieldColumns is the rune column each of the first n fields starts in.
func fieldColumns(line string, n int) []int {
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
	names, bundles := scenarioBundles(t)
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			_, got := bothFormats(t, bundles[name])
			if len(got) < 2 {
				return
			}
			paths := got[1]
			want := fieldColumns(paths[0], 5)
			for _, row := range paths {
				if strings.Contains(row, "\t") || !utf8.ValidString(row) {
					t.Errorf("row is not aligned with spaces: %q", row)
				}
				if cols := fieldColumns(row, 5); !slices.Equal(cols, want) {
					t.Errorf("columns start at %v, header at %v: %q", cols, want, row)
				}
			}
		})
	}
}

func TestTableWithoutPaths(t *testing.T) {
	b := validBundle(t)
	b.Snapshots, b.UsedNamespaces = b.Snapshots[:0], nil
	b.Problems = []model.Problem{
		problem(model.ReasonSourceUnread, "payments/api"),
		problem(model.ReasonSourceUnread, "shop/front"),
	}
	a, got := bothFormats(t, b)
	if len(a.Paths) != 0 {
		t.Fatalf("%d paths without any snapshot", len(a.Paths))
	}
	if len(got) < 2 || len(got[1]) != 1 {
		t.Errorf("want a paths section with only its header, got %q", got)
	}
}

func TestPartialTableShowsItsProblems(t *testing.T) {
	b := validBundle(t)
	b.Snapshots = b.Snapshots[:1]
	b.Problems = []model.Problem{
		{Reason: model.ReasonSourceStale, Subject: "payments/api", Message: "the latest read failed"},
		problem(model.ReasonSourceUnread, "shop/front"),
	}
	a, got := bothFormats(t, b)
	if a.Status != model.AnalysisPartial {
		t.Fatalf("status %s", a.Status)
	}
	if squeeze(got[0][0]) != "status partial" {
		t.Errorf("first line %q", got[0][0])
	}
	rows := squeezeAll(got[len(got)-1])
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
	a, got := bothFormats(t, validBundle(t))
	if len(a.Findings) != 0 || len(a.Problems) != 0 || len(got) != 2 {
		t.Errorf("%d findings, %d problems, %d sections, want none, none and 2", len(a.Findings), len(a.Problems), len(got))
	}
	a, _ = bothFormats(t, scenario(t, "expectations"))
	if len(a.Findings) < 2 {
		t.Errorf("expectations: %d findings, want several", len(a.Findings))
	}
	a, _ = bothFormats(t, scenario(t, "np-invalid"))
	if a.Status != model.AnalysisPartial || len(a.Problems) < 2 {
		t.Errorf("np-invalid: status %s, %d problems", a.Status, len(a.Problems))
	}
}
