package inputs_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testBeforeStore counts the PathSet reads and can spoil one. It hands out at
// most size paths a page, which only the reads a test makes itself notice.
type testBeforeStore struct {
	store.AnalysisStore
	size int

	mu      sync.Mutex
	calls   int
	spoilAt int // the PathSet call to spoil, counted from the arming
	spoil   func(model.PathSet) (model.PathSet, error)
}

func (s *testBeforeStore) Paths(ctx context.Context, id model.AnalysisID, f store.PathFilter, p store.Page) (store.PathPage, error) {
	if p.Limit == 0 || p.Limit > s.size {
		p.Limit = s.size
	}
	return s.AnalysisStore.Paths(ctx, id, f, p)
}

func (s *testBeforeStore) PathSet(ctx context.Context, id model.AnalysisID) (model.PathSet, error) {
	s.mu.Lock()
	s.calls++
	spoiled, spoil := s.calls == s.spoilAt, s.spoil
	s.mu.Unlock()
	set, err := s.AnalysisStore.PathSet(ctx, id)
	if spoiled && err == nil {
		return spoil(set)
	}
	return set, err
}

func (s *testBeforeStore) arm(at int, spoil func(model.PathSet) (model.PathSet, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls, s.spoilAt, s.spoil = 0, at, spoil
}

func (s *testBeforeStore) reads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// testBeforeAll reads every path of id from s, unspoiled.
func testBeforeAll(t *testing.T, s store.AnalysisStore, id model.AnalysisID) []model.Path {
	t.Helper()
	page, err := s.Paths(context.Background(), id, store.PathFilter{}, store.Page{Limit: 1 << 20})
	if err != nil || page.More {
		t.Fatalf("Paths(%d): More = %t, error = %v", id, page.More, err)
	}
	return page.Paths
}

func testBeforeJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return string(data)
}

type testBeforeRun struct {
	lr    *testLoopRun
	w     *fakeWatch
	pages *testBeforeStore
	inner store.AnalysisStore
	first model.Analysis
	paths []model.Path // of first
}

// testBeforeFirst runs the loop over two applications until the first
// baseline is saved.
func testBeforeFirst(t *testing.T, mods ...func(*inputs.Config)) testBeforeRun {
	t.Helper()
	h := testServiceSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod")))
	inner := h.analyses.AnalysisStore
	pages := &testBeforeStore{AnalysisStore: inner, size: 1}
	h.analyses.AnalysisStore = pages
	lr := h.startLoop(t, mods...)
	w := h.git.nextWatch(t)
	lr.publish(t, w, testRebuildRead(t, "prod/t/a", nil, "a"), 1)
	lr.propagate()
	lr.publish(t, w, testRebuildRead(t, "prod/t/b", nil, "b"), 1)
	lr.propagate()
	first := lr.firstBaseline(t)
	lr.quiesce(t)
	paths := testBeforeAll(t, inner, first.ID)
	if len(paths) < 3 {
		t.Fatalf("the first baseline has %d paths; the test needs several sources", len(paths))
	}
	return testBeforeRun{lr: lr, w: w, pages: pages, inner: inner, first: first, paths: paths}
}

func (r testBeforeRun) change(t *testing.T) {
	t.Helper()
	r.lr.publish(t, r.w, testRebuildRead(t, "prod/t/a", nil, "other"), 2)
	r.lr.propagate()
}

// wantWhole checks that b is compared with all of the first baseline.
func (r testBeforeRun) wantWhole(t *testing.T, b model.Bundle) {
	t.Helper()
	if b.Before == nil || b.Before.ID != r.first.ID {
		t.Fatalf("Before = %+v, want baseline %d", b.Before, r.first.ID)
	}
	if got, want := testBeforeJSON(t, testutil.List(t, *b.Before).Paths), testBeforeJSON(t, r.paths); got != want {
		t.Errorf("Before has %d paths, want all %d in stored order:\ngot  %s\nwant %s",
			len(testutil.List(t, *b.Before).Paths), len(r.paths), got, want)
	}
	for _, p := range b.Problems {
		if p.Reason == model.ReasonBeforeOutdated {
			t.Errorf("Bundle carries %+v", p)
		}
	}
}

func TestServiceBeforeCarriesEveryPath(t *testing.T) {
	r := testBeforeFirst(t)
	r.pages.arm(0, nil)
	r.change(t)
	b := r.lr.untilAnalysis(t)
	saved := r.lr.awaitSave(t)
	if saved.err != nil {
		t.Fatalf("SaveAnalysis: %v", saved.err)
	}
	r.wantWhole(t, b)
	if n := r.pages.reads(); n != 1 {
		t.Errorf("%d path set reads, want 1", n)
	}

	// The same comparison made directly, with the whole previous result.
	before := testutil.List(t, r.first)
	before.Paths = r.paths
	whole := before.ToModel(t)
	b.Before = &whole
	res, err := r.lr.h.analyzer.Analyze(context.Background(), b)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	want := testutil.List(t, res)
	if len(want.Changes) == 0 {
		t.Fatal("the change makes no difference; the test proves nothing")
	}
	got := testutil.List(t, saved.analysis)
	for name, pair := range map[string][2]any{
		"changes": {got.Changes, want.Changes}, "findings": {got.Findings, want.Findings},
		"problems": {got.Problems, want.Problems},
	} {
		if g, w := testBeforeJSON(t, pair[0]), testBeforeJSON(t, pair[1]); g != w {
			t.Errorf("%s:\ngot  %s\nwant %s", name, g, w)
		}
	}
	if got.Base != r.first.ID {
		t.Errorf("Base = %d, want %d", got.Base, r.first.ID)
	}
}

func TestServiceBeforePathReadErrorPostponesTheRun(t *testing.T) {
	boom := errors.New("disk on fire")
	fail := func(err error) func(model.PathSet) (model.PathSet, error) {
		return func(model.PathSet) (model.PathSet, error) { return model.PathSet{}, err }
	}
	tests := []struct {
		name  string
		spoil func(model.PathSet) (model.PathSet, error)
		err   error
	}{
		{"store failure", fail(boom), boom},
		{"not found", fail(store.ErrNotFound), store.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := testBeforeFirst(t)
			r.pages.arm(1, tt.spoil)
			r.change(t)

			tm := testLoopRetryWait(t, r.lr, testLoopFireUntilLog(t, r.lr, "baseline postponed", 1))
			if n := r.lr.an.callCount(); n != 1 {
				t.Fatalf("Analyze called %d times, want only the first baseline's", n)
			}
			if n := len(r.lr.st.saves()); n != 1 {
				t.Fatalf("%d saves, want only the first baseline's", n)
			}
			logged := r.lr.logs.named("baseline postponed")[0]
			if logged.level != slog.LevelWarn || logged.attrs["environment"] != "prod" {
				t.Errorf("record = %v, want a Warn naming prod", logged)
			}
			if errors.Is(tt.err, boom) && !strings.Contains(logged.attrs["err"], "disk on fire") {
				t.Errorf("record = %v, want the error", logged)
			}

			// The spoiled call is past, so the retry reads everything.
			testLoopFireUntilCall(t, r.lr, tm)
			saved := r.lr.awaitSave(t)
			if saved.err != nil || saved.analysis.Base != r.first.ID {
				t.Errorf("saved Base = %d, error %v; want %d", saved.analysis.Base, saved.err, r.first.ID)
			}
			r.wantWhole(t, r.lr.an.calls()[1])
		})
	}
}

// A previous result whose rows cannot all be read is not compared with: its inputs
// are analyzed again, and that result, whole, is the before side.
func TestServiceUnreadableBeforeIsAnalyzedAgain(t *testing.T) {
	r := testBeforeFirst(t)
	r.pages.arm(1, func(s model.PathSet) (model.PathSet, error) {
		s.Packets = s.Packets[1:]
		return s, nil
	})
	r.change(t)
	r.lr.untilAnalysis(t)
	again := r.lr.awaitSave(t)
	r.lr.an.awaitCall(t)
	next := r.lr.awaitSave(t)
	if again.err != nil || next.err != nil {
		t.Fatalf("save errors: %v, %v", again.err, next.err)
	}
	if again.analysis.Base != 0 || next.analysis.Base != again.id {
		t.Errorf("Bases = %d, %d; want 0 and the re-analysis %d", again.analysis.Base, next.analysis.Base, again.id)
	}
	logged := r.lr.logs.named("before cannot be read")
	if len(logged) != 1 || logged[0].level != slog.LevelWarn || logged[0].attrs["environment"] != "prod" ||
		logged[0].attrs["before"] != strconv.FormatInt(int64(r.first.ID), 10) ||
		!strings.Contains(logged[0].attrs["err"], "pathset") {
		t.Errorf("records = %v, want one Warn naming prod, before %d and the cause", logged, r.first.ID)
	}
	// The inputs are those of the first baseline, so the paths are too.
	r.first.ID = again.id
	r.wantWhole(t, r.lr.an.calls()[2])
}

// An unreadable previous result that cannot be analyzed again either is marked
// outdated as unreadable, not as one of another build.
func TestServiceUnreadableBeforeThatCannotBeAnalyzedAgain(t *testing.T) {
	failing := &fakeLoopFirstFails{fail: 2} // the first baseline's analysis passes
	r := testBeforeFirst(t, func(c *inputs.Config) {
		failing.Analyzer = c.Analyzer
		c.Analyzer = failing
	})
	r.pages.arm(1, func(s model.PathSet) (model.PathSet, error) {
		s.Packets = s.Packets[1:]
		return s, nil
	})
	r.change(t)
	r.lr.untilAnalysis(t)
	r.lr.an.awaitCall(t)
	saved := r.lr.awaitSave(t)
	if saved.err != nil {
		t.Fatalf("SaveAnalysis: %v", saved.err)
	}

	id := strconv.FormatInt(int64(r.first.ID), 10)
	want := fmt.Sprintf("baseline %d could not be read, nor analyzed again with this build", r.first.ID)
	var found []model.Problem
	for _, p := range r.lr.an.calls()[2].Problems {
		if p.Reason == model.ReasonBeforeOutdated {
			found = append(found, p)
		}
	}
	if len(found) != 1 || found[0].Subject != id || found[0].Message != want {
		t.Errorf("before-outdated problems = %+v, want one with Subject %q and Message %q", found, id, want)
	}
	got := testutil.List(t, saved.analysis)
	if got.Base != 0 || len(got.Changes) != 0 {
		t.Errorf("saved Base = %d with %d changes, want none", got.Base, len(got.Changes))
	}
	if n := len(r.lr.logs.named("before cannot be read")); n != 1 {
		t.Errorf("%d unreadable warnings, want 1", n)
	}
	fakeAwaitLog(t, r.lr.logs, "before is outdated", 1)
}

// A baseline analyzed again for this build is compared with all its paths too.
func TestServiceBeforeAnalyzedAgainCarriesEveryPath(t *testing.T) {
	var inner store.AnalysisStore
	lr, w, _, snaps := testLoopStale(t, true, func(c *inputs.Config) {
		inner = c.AnalysisStore
		c.AnalysisStore = &testBeforeStore{AnalysisStore: inner, size: 1}
	})
	lr.publish(t, w, testRebuildRead(t, "prod/t/a", nil, "other"), 2)
	lr.propagate()
	lr.publish(t, w, snaps[1], 1)
	lr.propagate()

	lr.untilAnalysis(t)
	again := lr.awaitSave(t)
	lr.an.awaitCall(t)
	next := lr.awaitSave(t)
	if again.err != nil || next.err != nil {
		t.Fatalf("save errors: %v, %v", again.err, next.err)
	}
	want := testBeforeAll(t, inner, again.id)
	if len(want) < 3 {
		t.Fatalf("the re-analysis has %d paths", len(want))
	}
	second := lr.an.calls()[1]
	if second.Before == nil || second.Before.ID != again.id {
		t.Fatalf("Before = %+v, want the re-analysis %d", second.Before, again.id)
	}
	if g, w := testBeforeJSON(t, testutil.List(t, *second.Before).Paths), testBeforeJSON(t, want); g != w {
		t.Errorf("Before.Paths:\ngot  %s\nwant %s", g, w)
	}
}

// Path detail is computed from an analysis as the store returns it.
func TestRebuildTakesAnAnalysisWithoutPaths(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	header, err := h.analyses.Analysis(context.Background(), r.analysis.ID)
	if err != nil {
		t.Fatal(err)
	}
	listed := testutil.List(t, header)
	if listed.Paths != nil {
		t.Fatalf("Analysis returned %d paths, want nil", len(listed.Paths))
	}
	b := testRebuildOK(t, h, h.open(t), listed)
	testRebuildSame(t, b, r)
}
