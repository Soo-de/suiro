package inputs_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
)

func testFlippedBytes(data []byte) []byte {
	data = slices.Clone(data)
	data[len(data)/2] ^= 0xff
	return data
}

// testRepacked returns a readable set that holds the first baseline's paths
// after spoil. rowRule says the damage breaks a rule pathset.Validate checks;
// the rules across the paths of a pair are not among them.
func testRepacked(t *testing.T, r testBeforeRun, rowRule bool, spoil func(last *model.Path)) model.PathSet {
	t.Helper()
	paths := slices.Clone(r.paths)
	spoil(&paths[len(paths)-1])
	set, err := pathset.Pack(r.first, paths, nil)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	broken := r.first
	broken.Paths = set
	if err := pathset.Validate(broken); (err != nil) != rowRule {
		t.Fatalf("setup: pathset.Validate = %v, want an error: %t", err, rowRule)
	}
	return set
}

// testFailsNth wraps an analyzer; its nth Analyze call runs the inner one and
// then fails.
type testFailsNth struct {
	core.Analyzer
	nth int

	mu sync.Mutex
	n  int
}

func (a *testFailsNth) Analyze(ctx context.Context, b model.Bundle) (model.Analysis, error) {
	res, err := a.Analyzer.Analyze(ctx, b)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.n++; a.n == a.nth {
		return model.Analysis{}, errors.New("analyzer exploded")
	}
	return res, err
}

// A previous result the store returns but that cannot be used is not compared
// with: its inputs are analyzed again, and that result is the before side.
func TestServiceBrokenBeforeIsAnalyzedAgain(t *testing.T) {
	tests := []struct {
		name  string
		spoil func(t *testing.T, r testBeforeRun, s model.PathSet) model.PathSet
	}{
		{"rows not read", func(*testing.T, testBeforeRun, model.PathSet) model.PathSet { return model.PathSet{} }},
		{"unknown format", func(_ *testing.T, _ testBeforeRun, s model.PathSet) model.PathSet {
			s.Format++
			return s
		}},
		{"damaged dictionary", func(_ *testing.T, _ testBeforeRun, s model.PathSet) model.PathSet {
			s.Dictionary = testFlippedBytes(s.Dictionary)
			return s
		}},
		{"damaged last packet", func(_ *testing.T, _ testBeforeRun, s model.PathSet) model.PathSet {
			last := &s.Packets[len(s.Packets)-1]
			last.Data = testFlippedBytes(last.Data)
			return s
		}},
		{"packets out of order", func(_ *testing.T, _ testBeforeRun, s model.PathSet) model.PathSet {
			s.Packets[0], s.Packets[1] = s.Packets[1], s.Packets[0]
			return s
		}},
		{"foreign packet", func(t *testing.T, r testBeforeRun, s model.PathSet) model.PathSet {
			other := r.first
			other.Fingerprint = "another analysis"
			set, err := pathset.Pack(other, r.paths, nil)
			if err != nil {
				t.Fatalf("setup: %v", err)
			}
			s.Packets[0] = set.Packets[0]
			return s
		}},
		{"an end not among the endpoints", func(t *testing.T, r testBeforeRun, _ model.PathSet) model.PathSet {
			return testRepacked(t, r, true, func(p *model.Path) { p.Key.Destination = "zzz/missing" })
		}},
		{"a verdict without its outcomes", func(t *testing.T, r testBeforeRun, _ model.PathSet) model.PathSet {
			return testRepacked(t, r, true, func(p *model.Path) { p.Verdict = model.PlacementDependent })
		}},
		{"a port gap", func(t *testing.T, r testBeforeRun, _ model.PathSet) model.PathSet {
			return testRepacked(t, r, false, func(p *model.Path) {
				if p.Key.Ports.From != 0 {
					t.Fatalf("setup: %s does not start at port 0", p.Key)
				}
				p.Key.Ports.From = 1
			})
		}},
		{"paths that disagree on SameNode", func(t *testing.T, r testBeforeRun, _ model.PathSet) model.PathSet {
			// The last path is one protocol of its pair; SameNode adds a class pair.
			return testRepacked(t, r, false, func(p *model.Path) {
				p.SameNode, p.Verdict, p.Outcomes = true, model.PlacementDependent, "PB"
			})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := testBeforeFirst(t)
			r.pages.arm(1, func(s model.PathSet) (model.PathSet, error) { return tt.spoil(t, r, s), nil })
			r.change(t)
			r.lr.untilAnalysis(t)
			again := r.lr.awaitSave(t)
			if again.err == nil && again.analysis.Status == model.AnalysisFailed {
				t.Fatalf("the current inputs were compared with it and failed: %+v", again.analysis.Problems)
			}
			r.lr.an.awaitCall(t)
			next := r.lr.awaitSave(t)
			if again.err != nil || next.err != nil {
				t.Fatalf("save errors: %v, %v", again.err, next.err)
			}
			if again.analysis.Status == model.AnalysisFailed || next.analysis.Status == model.AnalysisFailed {
				t.Errorf("statuses %q, %q", again.analysis.Status, next.analysis.Status)
			}
			if again.analysis.Base != 0 || next.analysis.Base != again.id {
				t.Errorf("Bases = %d, %d; want 0 and the re-analysis %d", again.analysis.Base, next.analysis.Base, again.id)
			}
			// The inputs are those of the first baseline, so the paths are too.
			r.first.ID = again.id
			r.wantWhole(t, r.lr.an.calls()[2])
		})
	}
}

// When the old inputs cannot be analyzed again either, the unreadable result is
// marked outdated and the current inputs are analyzed without it.
func TestServiceUnreadableBeforeThatCannotBeAnalyzedAgain(t *testing.T) {
	h := testServiceSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod")))
	pages := &testBeforeStore{AnalysisStore: h.analyses.AnalysisStore, size: 1}
	h.analyses.AnalysisStore = pages
	failing := &testFailsNth{nth: 2}
	lr := h.startLoop(t, func(c *inputs.Config) {
		failing.Analyzer = c.Analyzer
		c.Analyzer = failing
	})
	w := h.git.nextWatch(t)
	lr.publish(t, w, testRebuildRead(t, "prod/t/a", nil, "a"), 1)
	lr.propagate()
	lr.publish(t, w, testRebuildRead(t, "prod/t/b", nil, "b"), 1)
	lr.propagate()
	first := lr.firstBaseline(t)
	lr.quiesce(t)

	pages.arm(1, func(s model.PathSet) (model.PathSet, error) {
		s.Packets = s.Packets[1:]
		return s, nil
	})
	lr.publish(t, w, testRebuildRead(t, "prod/t/a", nil, "other"), 2)
	lr.propagate()
	lr.untilAnalysis(t)
	lr.an.awaitCall(t)
	saved := lr.awaitSave(t)
	if saved.err != nil {
		t.Fatalf("SaveAnalysis: %v", saved.err)
	}
	if saved.analysis.Status == model.AnalysisFailed || saved.analysis.Base != 0 {
		t.Errorf("saved status %q, Base %d; want a baseline with no Base", saved.analysis.Status, saved.analysis.Base)
	}
	id := strconv.FormatInt(int64(first.ID), 10)
	current := lr.an.calls()[2]
	if !slices.ContainsFunc(current.Problems, func(p model.Problem) bool {
		return p.Reason == model.ReasonBeforeOutdated && p.Subject == id
	}) {
		t.Errorf("problems = %+v, want before-outdated about %s", current.Problems, id)
	}
	lr.quiesce(t)
	lr.stop(t)
	if n := len(lr.st.saves()); n != 2 {
		t.Errorf("%d saves, want the first baseline and the current one", n)
	}
}
