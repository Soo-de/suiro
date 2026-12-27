package inputs_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
)

// testUnreadableStore fails LatestBaseline or PathSet of the analysis bad.
type testUnreadableStore struct {
	store.AnalysisStore
	bad               model.AnalysisID
	latestErr, setErr error
}

// LatestBaseline fails as store.ErrUnreadable states: with ID and CreatedAt.
func (s *testUnreadableStore) LatestBaseline(ctx context.Context, env string) (model.Analysis, error) {
	a, err := s.AnalysisStore.LatestBaseline(ctx, env)
	if err == nil && a.ID == s.bad && s.latestErr != nil {
		return model.Analysis{ID: a.ID, CreatedAt: a.CreatedAt}, s.latestErr
	}
	return a, err
}

func (s *testUnreadableStore) PathSet(ctx context.Context, id model.AnalysisID) (model.PathSet, error) {
	if id == s.bad && s.setErr != nil {
		return model.PathSet{}, s.setErr
	}
	return s.AnalysisStore.PathSet(ctx, id)
}

// testUnreadableBaseline stores a baseline of prod/t/x with namespaces a and b.
func testUnreadableBaseline(t *testing.T, h *testServiceHarness) testRebuilt {
	t.Helper()
	return testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
}

// testUnreadablePublish starts the loop and publishes current as prod/t/x.
func testUnreadablePublish(t *testing.T, h *testServiceHarness, current model.Snapshot, mods ...func(*inputs.Config)) (*testLoopRun, *fakeWatch) {
	t.Helper()
	lr := h.startLoop(t, mods...)
	w := h.git.nextWatch(t)
	lr.publish(t, w, current, 1)
	lr.propagate()
	return lr, w
}

// testUnreadableUntilAnalysis is untilAnalysis with one deadline over all the
// waits: a run that is postponed every time asks for a new wait for ever.
func testUnreadableUntilAnalysis(t *testing.T, lr *testLoopRun) model.Bundle {
	t.Helper()
	seen := lr.an.callCount()
	deadline := time.After(fakeDeadline)
	for {
		select {
		case <-lr.an.entered:
			if calls := lr.an.calls(); len(calls) > seen {
				return calls[seen]
			}
		case tm := <-lr.h.clock.pending(inputs.QuietPeriod):
			tm.fire()
		case <-deadline:
			logs := fakeAllRecords(lr.logs)
			t.Fatalf("no Analyze call within %s; last logs: %v", fakeDeadline, logs[max(0, len(logs)-2):])
		}
	}
}

// testUnreadableAgain requires that the stored inputs of old are analyzed again
// with no Before, saved, and compared with in the same run.
func testUnreadableAgain(t *testing.T, lr *testLoopRun, old testRebuilt) {
	t.Helper()
	first := testUnreadableUntilAnalysis(t, lr)
	again := lr.awaitSave(t)
	second := lr.an.awaitCall(t)
	next := lr.awaitSave(t)
	if again.err != nil || next.err != nil {
		t.Fatalf("save errors: %v, %v", again.err, next.err)
	}
	if first.Before != nil || !slices.Equal(testLoopBundleDigests(first), testLoopDigests(old.bundle.Snapshots)) {
		t.Errorf("first call: Before %v, inputs %v; want none and the stored ones", first.Before, testLoopBundleDigests(first))
	}
	if again.analysis.Status == model.AnalysisFailed || again.analysis.Base != 0 {
		t.Errorf("re-analysis status %q, Base %d", again.analysis.Status, again.analysis.Base)
	}
	testWantUsed(t, "re-analysis", first, again, "a", "b")
	if second.Before == nil || second.Before.ID != again.id || next.analysis.Base != again.id {
		t.Errorf("current: Before %+v, Base %d; want the re-analysis %d", second.Before, next.analysis.Base, again.id)
	}
	testWantUsed(t, "current", second, next, "a", "b")
}

// testUnreadableOutdated requires that one analysis of the current inputs is
// saved, saying that old could not be analyzed again.
func testUnreadableOutdated(t *testing.T, lr *testLoopRun, old testRebuilt, used ...string) fakeLoopSave {
	t.Helper()
	b := testUnreadableUntilAnalysis(t, lr)
	rec := lr.awaitSave(t)
	if rec.err != nil {
		t.Fatalf("SaveAnalysis: %v", rec.err)
	}
	lr.quiesce(t)
	id := strconv.FormatInt(int64(old.analysis.ID), 10)
	if !slices.ContainsFunc(b.Problems, func(p model.Problem) bool {
		return p.Reason == model.ReasonBeforeOutdated && p.Subject == id
	}) {
		t.Errorf("problems = %+v, want before-outdated about %s", b.Problems, id)
	}
	if rec.analysis.Status == model.AnalysisFailed || rec.analysis.Base != 0 {
		t.Errorf("saved status %q, Base %d; want a baseline with no Base", rec.analysis.Status, rec.analysis.Base)
	}
	testWantUsed(t, "outdated", b, rec, used...)
	if n := len(lr.st.saves()); n != 1 {
		t.Errorf("%d saves, want 1", n)
	}
	return rec
}

func testUnreadableErr() error {
	return fmt.Errorf("test store: %w: %w", store.ErrUnreadable, pathset.ErrDamaged)
}

func TestServiceBeforeWithUnreadablePathsIsAnalyzedAgain(t *testing.T) {
	h := testRebuildX(t)
	wrap := &testUnreadableStore{AnalysisStore: h.analyses.AnalysisStore, setErr: testUnreadableErr()}
	h.analyses.AnalysisStore = wrap
	old := testUnreadableBaseline(t, h)
	wrap.bad = old.analysis.ID
	lr, _ := testUnreadablePublish(t, h, testLoopBroken(t, "prod/t/x", "c"))
	testUnreadableAgain(t, lr, old)
}

func TestServiceBeforeWithUnreadablePathsThatCannotBeAnalyzedAgain(t *testing.T) {
	h := testRebuildX(t)
	wrap := &testUnreadableStore{AnalysisStore: h.analyses.AnalysisStore, setErr: testUnreadableErr()}
	h.analyses.AnalysisStore = wrap
	old := testUnreadableBaseline(t, h)
	wrap.bad = old.analysis.ID
	lr, _ := testUnreadablePublish(t, h, testLoopBroken(t, "prod/t/x", "c"), func(c *inputs.Config) {
		c.Analyzer = &fakeLoopFirstFails{Analyzer: c.Analyzer}
	})
	testUnreadableUntilAnalysis(t, lr)
	current := lr.an.awaitCall(t)
	rec := lr.awaitSave(t)
	if rec.err != nil {
		t.Fatalf("SaveAnalysis: %v", rec.err)
	}
	id := strconv.FormatInt(int64(old.analysis.ID), 10)
	if !slices.ContainsFunc(current.Problems, func(p model.Problem) bool {
		return p.Reason == model.ReasonBeforeOutdated && p.Subject == id
	}) {
		t.Errorf("problems = %+v, want before-outdated about %s", current.Problems, id)
	}
	if rec.analysis.Base != 0 || rec.analysis.Status == model.AnalysisFailed {
		t.Errorf("saved status %q, Base %d", rec.analysis.Status, rec.analysis.Base)
	}
	// The document was read, so its namespaces are kept.
	testWantUsed(t, "outdated", current, rec, "a", "b")
}

// An unreadable document leaves no inputs and no namespaces. The current
// inputs are analyzed even when they equal the stored ones, and the runs after
// compare with that analysis.
func TestServiceBeforeWithUnreadableDocument(t *testing.T) {
	for name, same := range map[string]bool{"other inputs": false, "the same inputs": true} {
		t.Run(name, func(t *testing.T) {
			h := testRebuildX(t)
			wrap := &testUnreadableStore{AnalysisStore: h.analyses.AnalysisStore,
				latestErr: fmt.Errorf("test store: %w", store.ErrUnreadable)}
			h.analyses.AnalysisStore = wrap
			old := testUnreadableBaseline(t, h)
			wrap.bad = old.analysis.ID
			current, used := testLoopBroken(t, "prod/t/x", "c"), []string(nil)
			if same {
				current, used = old.bundle.Snapshots[0], []string{"a", "b"}
			}
			lr, w := testUnreadablePublish(t, h, current)
			rec := testUnreadableOutdated(t, lr, old, used...)

			lr.publish(t, w, testRebuildRead(t, "prod/t/x", nil, "d"), 2)
			lr.propagate()
			b, next := testLoopNext(t, lr)
			if b.Before == nil || b.Before.ID != rec.id || next.analysis.Base != rec.id {
				t.Errorf("next: Before %+v, Base %d; want %d", b.Before, next.analysis.Base, rec.id)
			}
		})
	}
}

func TestServiceBeforeLostConnectionStillPostpones(t *testing.T) {
	h := testRebuildX(t)
	wrap := &testUnreadableStore{AnalysisStore: h.analyses.AnalysisStore, latestErr: errors.New("connection reset")}
	h.analyses.AnalysisStore = wrap
	wrap.bad = testUnreadableBaseline(t, h).analysis.ID
	lr, _ := testUnreadablePublish(t, h, testLoopBroken(t, "prod/t/x", "c"))
	testLoopFireUntilLog(t, lr, "baseline postponed", 1)
	if a, s := lr.an.callCount(), len(lr.st.saves()); a != 0 || s != 0 {
		t.Errorf("%d analyses, %d saves; want none", a, s)
	}
}

// The same, over rows altered in a PostgreSQL database.
func TestServiceBeforeAlteredInPostgres(t *testing.T) {
	tests := []struct {
		name, sql string
		document  bool
	}{
		{name: "damaged packet", sql: `UPDATE analysis_path_sets SET body =
			set_byte(body, length(body) / 2, get_byte(body, length(body) / 2) # 1) WHERE analysis_id = $1`},
		{name: "unknown path format", sql: `UPDATE analyses SET path_format = path_format + 100 WHERE id = $1`},
		{name: "undecodable document", sql: `UPDATE analyses SET document = '[]' WHERE id = $1`, document: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url := pgtest.URL(t)
			pg, err := postgres.Open(t.Context(), url, time.Now)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			t.Cleanup(pg.Close)
			h := testRebuildX(t)
			h.analyses.AnalysisStore = pg
			old := testUnreadableBaseline(t, h)
			tag, err := pgtest.Conn(t, url).Exec(t.Context(), tt.sql, int64(old.analysis.ID))
			if err != nil || tag.RowsAffected() == 0 {
				t.Fatalf("alter: %v, %d rows", err, tag.RowsAffected())
			}
			lr, _ := testUnreadablePublish(t, h, testLoopBroken(t, "prod/t/x", "c"))
			if tt.document {
				testUnreadableOutdated(t, lr, old)
			} else {
				testUnreadableAgain(t, lr, old)
			}
		})
	}
}
