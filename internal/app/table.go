package app

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/Soo-de/suiro/internal/model"
)

// writeAnalysisTable writes a as sections of aligned columns: a summary, the
// paths, and the findings and problems when there are any. Rows keep a's
// order. note is the text of the summary's "local mode" row; empty means no
// row.
func writeAnalysisTable(w io.Writer, a model.Analysis, note string) error {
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

func summaryRows(w io.Writer, a model.Analysis, note string) {
	count := make(map[model.Verdict]int, 4)
	for _, p := range a.Paths {
		count[p.Verdict]++
	}
	row(w, "status", string(a.Status))
	row(w, "environment", a.Environment)
	row(w, "kind", string(a.Kind))
	row(w, "endpoints", fmt.Sprint(len(a.Endpoints)))
	row(w, "paths", fmt.Sprintf("%d (allow %d, deny %d, placement %d, unknown %d)", len(a.Paths),
		count[model.Allow], count[model.Deny], count[model.PlacementDependent], count[model.Unknown]))
	row(w, "not examined", joined(a.Unexamined, ", "))
	if note != "" {
		row(w, "local mode", note)
	}
}

func pathRows(w io.Writer, paths []model.Path) {
	section(w, "VERDICT", "SOURCE", "DESTINATION", "PORTS", "REASONS")
	for _, p := range paths {
		// An endpoint key holds no " : " (see model.PathKey), so the ports follow the first.
		_, ports, _ := strings.Cut(p.Key.String(), " : ")
		row(w, string(p.Verdict), string(p.Key.Source), string(p.Key.Destination), ports, reasonList(p.Reasons))
	}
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
