package app

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/store/storetest"
	"github.com/Soo-de/suiro/internal/testutil"
)

const wantPartialNote = "suiro: the analysis is partial: some input was unusable, so this path's verdict may not hold\n"

// wantFlat replaces control characters by spaces, as the contract says.
func wantFlat(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// wantPartialStderr is the stderr the contract asks of explain for a path
// with the given reasons in an analysis with the given status and problems.
func wantPartialStderr(status model.AnalysisStatus, problems []model.Problem, reasons []model.ReasonCode) string {
	if status != model.AnalysisPartial {
		return ""
	}
	var b strings.Builder
	b.WriteString(wantPartialNote)
	for _, p := range problems {
		if !slices.Contains(reasons, p.Reason) {
			continue
		}
		line := "suiro:   " + string(p.Reason) + " " + p.Subject
		if p.Message != "" {
			line += ": " + p.Message
		}
		if p.Origin != nil && p.Origin.File != "" {
			line += " (" + p.Origin.File
			if p.Origin.Line > 0 {
				line += ":" + strconv.Itoa(p.Origin.Line)
			}
			line += ")"
		}
		b.WriteString(wantFlat(line) + "\n")
	}
	return b.String()
}

// testPartialExplainer answers every path with a detail that carries reasons.
type testPartialExplainer struct{ reasons []model.ReasonCode }

func (e testPartialExplainer) Explain(_ context.Context, _ model.Analysis, k model.PathKey) (model.PathDetail, error) {
	return model.PathDetail{Key: k, Verdict: model.Unknown, Reasons: e.reasons}, nil
}

func TestExplainPartialNoteLocalEqualsRemote(t *testing.T) {
	tests := []struct {
		name        string
		scenario    string
		wantPartial bool
	}{
		{"partial analysis", "np-invalid", true},
		{"done analysis", "np-deny-all-ingress", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := testScenario(t, tt.scenario)
			file := testWriteBundle(t, b)
			a := testAnalysisOf(t, file)
			if (a.Status == model.AnalysisPartial) != tt.wantPartial {
				t.Fatalf("status = %s, the case expects partial=%v", a.Status, tt.wantPartial)
			}
			srv, _ := testServerStart(t, testServerFS(t, map[string]model.Bundle{tt.scenario + ".json": b}))
			withLines := 0
			for _, p := range a.Paths {
				key := p.Key.String()
				want := wantPartialStderr(a.Status, a.Problems, p.Reasons)
				if want != "" && want != wantPartialNote {
					withLines++
				}
				for _, format := range []string{"table", "json"} {
					local := testRunCLI(t, "analyze", "--bundle", file, "--format", format, "--explain", key)
					if local.code != ExitOK {
						t.Fatalf("%s: local exit %d, stderr %q", key, local.code, local.stderr)
					}
					if local.stderr != want {
						t.Errorf("%s local %s: stderr %q, want %q", key, format, local.stderr, want)
					}
					r := testRemoteRun(t, config.CLI{}, "explain", "--environment", tt.scenario, "--path", key,
						"--server", srv.URL, "--format", format)
					if r.code != ExitOK || r.stdout != local.stdout {
						t.Errorf("%s remote %s: exit %d, stdout differs from local", key, format, r.code)
					}
					if r.stderr != want {
						t.Errorf("%s remote %s: stderr %q, want %q", key, format, r.stderr, want)
					}
				}
			}
			if tt.wantPartial && withLines == 0 {
				t.Errorf("no path of %s carries a reason of a problem; the case proves nothing", tt.scenario)
			}
		})
	}
}

func TestExplainPartialNoteNamesTheInvalidObject(t *testing.T) {
	b := testScenario(t, "np-invalid")
	file := testWriteBundle(t, b)
	a := testAnalysisOf(t, file)
	var invalid model.Problem
	for _, p := range a.Problems {
		if p.Reason == model.ReasonObjectInvalid {
			invalid = p
			break
		}
	}
	if invalid.Subject == "" || invalid.Origin == nil || invalid.Origin.File == "" || invalid.Origin.Line == 0 {
		t.Fatalf("np-invalid has no object-invalid problem with a file and line: %+v", invalid)
	}
	found := false
	for _, p := range a.Paths {
		if !slices.Contains(p.Reasons, model.ReasonObjectInvalid) {
			continue
		}
		found = true
		r := testRunCLI(t, "analyze", "--bundle", file, "--explain", p.Key.String())
		if r.code != ExitOK {
			t.Fatalf("exit %d", r.code)
		}
		if !strings.HasPrefix(r.stderr, wantPartialNote) {
			t.Errorf("stderr %q lacks the partial line first", r.stderr)
		}
		line := "suiro:   object-invalid " + invalid.Subject
		if !strings.Contains(r.stderr, line) || !strings.Contains(r.stderr, "("+invalid.Origin.File+":"+strconv.Itoa(invalid.Origin.Line)+")") {
			t.Errorf("stderr %q does not name %q with %s:%d", r.stderr, invalid.Subject, invalid.Origin.File, invalid.Origin.Line)
		}
	}
	if !found {
		t.Fatal("no path of np-invalid has the reason object-invalid")
	}
}

func TestRemoteExplainPartialNote(t *testing.T) {
	partial := func(problems ...model.Problem) testutil.Listed {
		a := storetest.Lab()
		a.Status = model.AnalysisPartial
		a.Problems = problems
		return a
	}
	invalidAt := func(subject, message, file string, line int) model.Problem {
		p := model.Problem{Reason: model.ReasonObjectInvalid, Subject: subject, Message: message}
		if file != "" {
			p.Origin = &model.Origin{File: file, Line: line}
		}
		return p
	}
	done := storetest.Lab()
	done.Problems = []model.Problem{invalidAt("shop/api", "bad", "a.yaml", 3)}

	tests := []struct {
		name     string
		analysis testutil.Listed
		reasons  []model.ReasonCode
	}{
		{"done analysis, no note", done, []model.ReasonCode{model.ReasonObjectInvalid}},
		{"partial, path without input reasons", partial(invalidAt("shop/api", "bad", "a.yaml", 3)), []model.ReasonCode{model.ReasonKindUnrecognized}},
		{"partial, path without reasons", partial(invalidAt("shop/api", "bad", "a.yaml", 3)), nil},
		{"file and line", partial(invalidAt("shop/api", "bad", "k8s/a.yaml", 7)), []model.ReasonCode{model.ReasonObjectInvalid}},
		{"file without line", partial(invalidAt("shop/api", "bad", "k8s/a.yaml", 0)), []model.ReasonCode{model.ReasonObjectInvalid}},
		{"no origin", partial(invalidAt("shop/api", "bad", "", 0)), []model.ReasonCode{model.ReasonObjectInvalid}},
		{"no message", partial(invalidAt("shop/api", "", "a.yaml", 2)), []model.ReasonCode{model.ReasonObjectInvalid}},
		{"control characters", partial(invalidAt("shop/\x01api", "bad\nline\ttwo\x1b[31m", "a\x07.yaml", 2)), []model.ReasonCode{model.ReasonObjectInvalid}},
		{"problems in order, other reasons skipped", partial(
			model.Problem{Reason: model.ReasonKindUnrecognized, Subject: "two", Message: "second"},
			invalidAt("one", "first", "a.yaml", 1),
			invalidAt("three", "third", "c.yaml", 3),
			model.Problem{Reason: model.ReasonRenderFailed, Subject: "skipped", Message: "no"},
		), []model.ReasonCode{model.ReasonKindUnrecognized, model.ReasonObjectInvalid}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, rec := testPartialServe(t, tt.analysis, tt.reasons)
			r := testRemoteRun(t, config.CLI{}, "explain", "--analysis", "1", "--path", testRemoteLabKey().String(),
				"--server", srv.URL)
			if r.code != ExitOK {
				t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
			}
			if !strings.Contains(r.stdout, testRemoteLabKey().String()) {
				t.Errorf("stdout %q lacks the key", r.stdout)
			}
			if want := wantPartialStderr(tt.analysis.Status, tt.analysis.Problems, tt.reasons); r.stderr != want {
				t.Errorf("stderr %q, want %q", r.stderr, want)
			}
			want := []string{"/api/v1/analyses/1/paths/detail", "/api/v1/analyses/1"}
			if got := rec.paths(); !slices.Equal(got, want) {
				t.Errorf("requests %q, want %q", got, want)
			}
		})
	}
}

func TestExplainHelpMentionsThePartialNote(t *testing.T) {
	const sentence = "When the analysis is partial, stderr says so and lists its problems that carry a reason of the path."
	r := testRemoteRun(t, config.CLI{}, "explain", "--help")
	if r.code != ExitOK || strings.Count(r.stdout, sentence) != 1 {
		t.Errorf("explain --help: exit %d, want the sentence once in %q", r.code, r.stdout)
	}
	a := testRunCLI(t, "analyze", "--help")
	if strings.Contains(a.stdout+a.stderr, sentence) {
		t.Errorf("analyze --help carries the explain sentence")
	}
}

// testPartialServe serves the real API over a store holding a as analysis 1,
// with an explainer that gives every path the reasons.
func testPartialServe(t *testing.T, a testutil.Listed, reasons []model.ReasonCode) (*httptest.Server, *fakeRemoteRecorder) {
	t.Helper()
	s := memory.New(func() time.Time { return fakeRemoteCreated })
	if _, err := s.SaveAnalysis(context.Background(), a.ToModel(t)); err != nil {
		t.Fatal(err)
	}
	h, err := api.NewHandler(api.Options{
		Analyses: s, Environments: fakeRemoteLister{}, Sources: fakeRemoteSources{}, Explainer: testPartialExplainer{reasons},
		ExplainTimeout: time.Second, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return fakeRemoteServe(t, h)
}
