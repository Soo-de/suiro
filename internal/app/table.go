package app

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
)

// writeAnalysisTable writes a as sections of aligned columns: a summary, the
// paths, and the findings and problems when there are any. Rows keep a's
// order. note is the text of the summary's "local mode" row; empty means no
// row.
func writeAnalysisTable(w io.Writer, a analysisDocument, note string) error {
	return writeTable(w, func(t io.Writer) {
		summaryRows(t, a, note)
		pathRows(t, a.Paths)
		findingRows(t, a.Findings)
		problemRows(t, a.Problems)
	})
}

// writeDetailTable writes d as sections of aligned columns: the path, one row
// per step of each class pair, and the gate origins when there are any.
func writeDetailTable(w io.Writer, d model.PathDetail) error {
	return writeTable(w, func(t io.Writer) {
		row(t, "path", d.Key.String())
		row(t, "verdict", string(d.Verdict))
		row(t, "reasons", reasonList(d.Reasons))
		stepRows(t, d.Classes)
		originRows(t, d.GateOrigins)
	})
}

// writeTable aligns the tab-separated lines rows writes and passes them to w in
// one write.
func writeTable(w io.Writer, rows func(io.Writer)) error {
	var buf bytes.Buffer
	t := tabwriter.NewWriter(&buf, 0, 8, 2, ' ', 0)
	rows(t)
	if err := t.Flush(); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

// row writes one line of cells. Input text can hold control characters: a
// tab or line break would shift columns or forge rows, and a terminal escape
// sequence could move the cursor over rows already printed. Each one is
// printed as a space.
func row(w io.Writer, cells ...string) {
	for i, c := range cells {
		cells[i] = strings.Map(flatten, c)
	}
	// Rows go to a buffer, which does not fail.
	_, _ = fmt.Fprintln(w, strings.Join(cells, "\t"))
}

func flatten(r rune) rune {
	if unicode.IsControl(r) {
		return ' '
	}
	return r
}

// section separates the next section from the one before; the empty line also
// ends tabwriter's column block.
func section(w io.Writer, header ...string) {
	row(w, "")
	row(w, header...)
}

// writeSummaryTable writes a stored analysis as writeAnalysisTable writes one,
// with the paths counted per group pair instead of listed.
func writeSummaryTable(w io.Writer, s api.AnalysisSummary) error {
	return writeTable(w, func(t io.Writer) {
		id, created := "-", "-"
		if s.ID != 0 {
			id = fmt.Sprint(s.ID)
		}
		if !s.CreatedAt.IsZero() {
			created = timeText(s.CreatedAt)
		}
		// Every path is counted in exactly one edge, so the sum is the number of paths.
		c := sumEdges(s.Edges)
		row(t, "analysis", id)
		row(t, "status", string(s.Status))
		row(t, "environment", s.Environment)
		row(t, "kind", string(s.Kind))
		row(t, "created", created)
		row(t, "endpoints", fmt.Sprint(len(s.Endpoints)))
		pathsRow(t, c.Allow+c.Deny+c.Placement+c.Unknown, c)
		row(t, "not examined", joined(s.Unexamined, ", "))
		edgeRows(t, s.Edges)
		findingRows(t, s.Findings)
		problemRows(t, s.Problems)
	})
}

// writeEnvironmentTable writes one row per analysis an environment shows, and
// one row of dashes for an environment with none.
func writeEnvironmentTable(w io.Writer, envs []api.Environment) error {
	return writeTable(w, func(t io.Writer) {
		row(t, "ENVIRONMENT", "ANALYSIS", "ROLE", "STATUS", "CREATED")
		ref := func(name, role string, r *api.AnalysisRef) {
			if r != nil {
				row(t, name, fmt.Sprint(r.ID), role, string(r.Status), timeText(r.CreatedAt))
			}
		}
		for _, e := range envs {
			ref(e.Name, "baseline", e.Baseline)
			ref(e.Name, "latest attempt", e.LatestAttempt)
			if e.Baseline == nil && e.LatestAttempt == nil {
				row(t, e.Name, "-", "-", "-", "-")
			}
		}
	})
}

// writeAnalysesTable writes one row per stored analysis.
func writeAnalysesTable(w io.Writer, list []api.ListedAnalysis) error {
	return writeTable(w, func(t io.Writer) {
		row(t, "ANALYSIS", "ENVIRONMENT", "KIND", "PULL REQUEST", "STATUS", "CREATED", "VERSION",
			"ALLOW", "DENY", "PLACEMENT", "UNKNOWN", "NEW FINDINGS")
		for _, a := range list {
			pr := "-"
			if a.PullRequest != 0 {
				pr = a.RepoURL + "#" + strconv.Itoa(a.PullRequest)
			}
			cells := []string{fmt.Sprint(a.ID), a.Environment, string(a.Kind), pr, string(a.Status),
				timeText(a.CreatedAt), a.ToolVersion}
			row(t, append(cells, countCells(a)...)...)
		}
	})
}

// countCells are the verdict and new findings cells of a. Without a done or
// partial status they are dashes, so that no zero reads as clean.
func countCells(a api.ListedAnalysis) []string {
	cells := []string{"-", "-", "-", "-", "-"}
	if a.Status != model.AnalysisDone && a.Status != model.AnalysisPartial {
		return cells
	}
	if v := a.Verdicts; v != nil {
		for i, n := range []int{v.Allow, v.Deny, v.Placement, v.Unknown} {
			cells[i] = strconv.Itoa(n)
		}
	}
	cells[4] = "not compared"
	if a.NewFindings != nil {
		cells[4] = strconv.Itoa(*a.NewFindings)
	}
	return cells
}

func timeText(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func summaryRows(w io.Writer, a analysisDocument, note string) {
	var c api.VerdictCounts
	for _, p := range a.Paths {
		switch p.Verdict {
		case model.Allow:
			c.Allow++
		case model.Deny:
			c.Deny++
		case model.PlacementDependent:
			c.Placement++
		case model.Unknown:
			c.Unknown++
		}
	}
	row(w, "status", string(a.Status))
	row(w, "environment", a.Environment)
	row(w, "kind", string(a.Kind))
	row(w, "endpoints", fmt.Sprint(len(a.Endpoints)))
	pathsRow(w, len(a.Paths), c)
	row(w, "not examined", joined(a.Unexamined, ", "))
	if note != "" {
		row(w, "local mode", note)
	}
}

func pathsRow(w io.Writer, total int, c api.VerdictCounts) {
	row(w, "paths", fmt.Sprintf("%d (allow %d, deny %d, placement %d, unknown %d)",
		total, c.Allow, c.Deny, c.Placement, c.Unknown))
}

func sumEdges(edges []api.Edge) api.VerdictCounts {
	var sum api.VerdictCounts
	for _, e := range edges {
		sum.Allow += e.Verdicts.Allow
		sum.Deny += e.Verdicts.Deny
		sum.Placement += e.Verdicts.Placement
		sum.Unknown += e.Verdicts.Unknown
	}
	return sum
}

// groupText names one end of an edge. No endpoint key holds a space, so a key
// cannot read as a namespace group.
func groupText(g api.EdgeGroup) string {
	if g.Namespace != "" {
		return "namespace " + g.Namespace
	}
	return string(g.Endpoint)
}

func edgeRows(w io.Writer, edges []api.Edge) {
	section(w, "SOURCE GROUP", "DESTINATION GROUP", "ALLOW", "DENY", "PLACEMENT", "UNKNOWN")
	for _, e := range edges {
		v := e.Verdicts
		row(w, groupText(e.Source), groupText(e.Destination),
			strconv.Itoa(v.Allow), strconv.Itoa(v.Deny), strconv.Itoa(v.Placement), strconv.Itoa(v.Unknown))
	}
}

// writePathTable writes paths as the paths section of writeAnalysisTable.
func writePathTable(w io.Writer, paths []model.Path) error {
	return writeTable(w, func(t io.Writer) { pathList(t, paths) })
}

func pathRows(w io.Writer, paths []model.Path) {
	row(w, "")
	pathList(w, paths)
}

// pathList writes the header and rows without the section's leading blank line.
func pathList(w io.Writer, paths []model.Path) {
	row(w, "VERDICT", "SOURCE", "DESTINATION", "PORTS", "REASONS")
	for _, p := range paths {
		row(w, string(p.Verdict), string(p.Key.Source), string(p.Key.Destination), portsOf(p.Key), reasonList(p.Reasons))
	}
}

// portsOf is the ports part of k's written form.
func portsOf(k model.PathKey) string {
	// An endpoint key holds no " : " (see model.PathKey), so the ports follow the first.
	_, ports, _ := strings.Cut(k.String(), " : ")
	return ports
}

func findingRows(w io.Writer, findings []model.Finding) {
	if len(findings) == 0 {
		return
	}
	section(w, "FINDING", "STATUS", "MODE", "NEW", "RULE", "SUBJECT")
	for _, f := range findings {
		isNew := "no"
		if f.New {
			isNew = "yes"
		}
		row(w, string(f.Kind), string(f.Status), orDash(string(f.Mode)), isNew, f.Rule, f.Subject)
	}
}

func problemRows(w io.Writer, problems []model.Problem) {
	if len(problems) == 0 {
		return
	}
	section(w, "PROBLEM", "LEVEL", "SUBJECT", "MESSAGE")
	for _, p := range problems {
		row(w, string(p.Reason), string(model.LevelOf(p.Reason)), p.Subject, orDash(p.Message))
	}
}

func stepRows(w io.Writer, classes []model.ClassResult) {
	section(w, "PAIR", "CHAIN", "STEP", "GATE", "OUTCOME", "REASON")
	for _, c := range classes {
		pair := c.Pair.Source.Name + " → " + c.Pair.Destination.Name
		if c.Pair.SameNode {
			pair += " (same node)"
		}
		chain := string(c.Outcome)
		if len(c.Gates) == 0 {
			row(w, pair, chain, "-", "-", "-", "-")
		}
		for _, g := range c.Gates {
			step := string(g.Gate.Layer) + "/" + string(g.Gate.Type)
			if g.Gate.Direction != "" {
				step += " " + string(g.Gate.Direction)
			}
			row(w, pair, chain, step, orDash(joined(g.Gate.Members, ",")), string(g.Outcome), orDash(string(g.Reason)))
		}
	}
}

func originRows(w io.Writer, origins []model.GateOrigin) {
	if len(origins) == 0 {
		return
	}
	section(w, "GATE", "OBJECT", "ORIGIN")
	for _, o := range origins {
		at := o.Origin.File
		if at != "" && o.Origin.Line > 0 {
			at += ":" + strconv.Itoa(o.Origin.Line)
		}
		row(w, string(o.ID), string(o.Object), orDash(at))
	}
}

func reasonList(reasons []model.ReasonCode) string {
	return orDash(joined(reasons, ","))
}

func joined[S ~string](list []S, sep string) string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = string(s)
	}
	return strings.Join(out, sep)
}

func orDash(s string) string {
	return cmp.Or(s, "-")
}
