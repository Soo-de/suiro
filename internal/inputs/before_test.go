package inputs_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/testutil"
)

// fakeLoopFirstFails wraps an analyzer; its first Analyze call, or the one
// numbered fail, runs the inner one, so it is recorded, and then fails.
type fakeLoopFirstFails struct {
	core.Analyzer

	mu   sync.Mutex
	n    int
	fail int
}

func (a *fakeLoopFirstFails) Analyze(ctx context.Context, b model.Bundle) (model.Analysis, error) {
	res, err := a.Analyzer.Analyze(ctx, b)
	a.mu.Lock()
	a.n++
	first := a.n == max(a.fail, 1)
	a.mu.Unlock()
	if first {
		return model.Analysis{}, errors.New("analyzer exploded")
	}
	return res, err
}

// testLoopStale stores a baseline of AlgorithmVersion 2 over two applications
// whose reads are in the read store, then starts the loop. When rebuilds is
// true its fingerprint is the one a Bundle of those inputs has under version
// 2, so Rebuild accepts it; otherwise it is the current build's, so it does
// not. It returns the stored baseline and its two reads.
func testLoopStale(t *testing.T, rebuilds bool, mods ...func(*inputs.Config)) (*testLoopRun, *fakeWatch, testutil.Listed, []model.Snapshot) {
	t.Helper()
	return testLoopStaleWith(t, rebuilds, testServiceLimits, mods...)
}

// testLoopStaleWith is testLoopStale with a stored baseline that carries the
// Limits own, and whose fingerprint is computed under them.
func testLoopStaleWith(t *testing.T, rebuilds bool, own model.Limits, mods ...func(*inputs.Config)) (*testLoopRun, *fakeWatch, testutil.Listed, []model.Snapshot) {
	t.Helper()
	h := testServiceSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod")))
	snaps := []model.Snapshot{testRebuildRead(t, "prod/t/a", nil, "a"), testRebuildRead(t, "prod/t/b", nil, "b")}
	r := testRebuildStore(t, h, testRebuildCase{snaps: snaps})
	fp := r.analysis.Fingerprint
	if rebuilds {
		b := r.bundle
		b.AlgorithmVersion = 2
		var err error
		if fp, err = model.ComputeFingerprint(b, own); err != nil {
			t.Fatal(err)
		}
	}
	old := testRebuildEdit(t, h, r, func(a *model.Analysis) {
		a.AlgorithmVersion, a.Fingerprint, a.Limits = 2, fp, own
	}).analysis
	if old.AlgorithmVersion != 2 {
		t.Fatalf("stored AlgorithmVersion = %d, want 2", old.AlgorithmVersion)
	}
	lr := h.startLoop(t, mods...)
	return lr, h.git.nextWatch(t), old, snaps
}

func testLoopDigests(snaps []model.Snapshot) []model.Digest {
	var out []model.Digest
	for _, s := range snaps {
		out = append(out, s.Digest)
	}
	return out
}

func testLoopBundleDigests(b model.Bundle) []model.Digest { return testLoopDigests(b.Snapshots) }

func TestServiceBeforeOutdatedIsAnalyzedAgain(t *testing.T) {
	lr, w, old, snaps := testLoopStale(t, true)
	// The current inputs differ from the old ones.
	current := []model.Snapshot{testRebuildRead(t, "prod/t/a", nil, "other"), snaps[1]}
	lr.publish(t, w, current[0], 2)
	lr.propagate()
	lr.publish(t, w, current[1], 1)
	lr.propagate()

	lr.untilAnalysis(t)
	again := lr.awaitSave(t)
	lr.an.awaitCall(t)
	next := lr.awaitSave(t)
	if again.err != nil || next.err != nil {
		t.Fatalf("save errors: %v, %v", again.err, next.err)
	}

	calls := lr.an.calls()
	if len(calls) != 2 {
		t.Fatalf("Analyze called %d times, want 2", len(calls))
	}
	first, second := calls[0], calls[1]
	if first.AlgorithmVersion != model.AlgorithmVersion || first.SchemaVersion != model.SchemaVersion {
		t.Errorf("re-analysis versions = %d, %d, want the build's %d, %d",
			first.SchemaVersion, first.AlgorithmVersion, model.SchemaVersion, model.AlgorithmVersion)
	}
	if got, want := testLoopBundleDigests(first), testLoopDigests(snaps); !slices.Equal(got, want) {
		t.Errorf("re-analysis inputs = %v, want the old ones %v", got, want)
	}
	if first.Before != nil {
		t.Errorf("re-analysis has Before %d, want none", first.Before.ID)
	}
	if again.analysis.Status == model.AnalysisFailed || again.analysis.AlgorithmVersion != model.AlgorithmVersion {
		t.Errorf("re-analysis saved as %q, algorithm %d", again.analysis.Status, again.analysis.AlgorithmVersion)
	}
	if again.analysis.Base != 0 {
		t.Errorf("re-analysis Base = %d, want 0", again.analysis.Base)
	}

	if second.Before == nil || second.Before.ID != again.id || second.Before.ID == old.ID {
		t.Fatalf("current Bundle's Before = %+v, want the re-analysis %d", second.Before, again.id)
	}
	if slices.ContainsFunc(second.Problems, func(p model.Problem) bool { return p.Reason == model.ReasonBeforeOutdated }) {
		t.Errorf("current Bundle carries before-outdated: %+v", second.Problems)
	}
	if got, want := testLoopBundleDigests(second), testLoopDigests(current); !slices.Equal(got, want) {
		t.Errorf("current inputs = %v, want %v", got, want)
	}
	if next.analysis.Base != again.id {
		t.Errorf("current baseline's Base = %d, want the re-analysis %d", next.analysis.Base, again.id)
	}

	logged := fakeAwaitLog(t, lr.logs, "before analyzed again", 1)[0]
	if logged.level != slog.LevelInfo || logged.attrs["environment"] != "prod" ||
		logged.attrs["before"] != strconv.FormatInt(int64(old.ID), 10) ||
		logged.attrs["analysis"] != strconv.FormatInt(int64(again.id), 10) {
		t.Errorf("record = %v, want an Info naming prod, before %d and analysis %d", logged, old.ID, again.id)
	}
	if got := lr.logs.named("before is outdated"); len(got) != 0 {
		t.Errorf("logged %v although the re-analysis worked", got)
	}
}

func TestServiceBeforeOutdatedWithSameInputsAnalyzesOnce(t *testing.T) {
	lr, w, _, snaps := testLoopStale(t, true)
	lr.publish(t, w, snaps[0], 1)
	lr.propagate()
	lr.publish(t, w, snaps[1], 1)
	lr.propagate()

	lr.untilAnalysis(t)
	lr.awaitSave(t)
	fakeAwaitLog(t, lr.logs, "baseline unchanged", 1)
	lr.quiesce(t)
	lr.stop(t)
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times, want only the re-analysis", n)
	}
	if n := len(lr.st.saves()); n != 1 {
		t.Errorf("%d saves, want 1", n)
	}
}

func TestServiceBeforeOutdatedThatCannotBeRebuilt(t *testing.T) {
	lr, w, old, snaps := testLoopStale(t, false)
	// Same inputs as the stored baseline: it is not compared, so no skip.
	lr.publish(t, w, snaps[0], 1)
	lr.propagate()
	lr.publish(t, w, snaps[1], 1)
	lr.propagate()

	got := lr.untilAnalysis(t)
	saved := lr.awaitSave(t)
	if saved.err != nil {
		t.Fatalf("SaveAnalysis: %v", saved.err)
	}
	id := strconv.FormatInt(int64(old.ID), 10)

	if got.Before == nil || got.Before.ID != old.ID {
		t.Errorf("Before = %+v, want the stored baseline %d", got.Before, old.ID)
	}
	var found []model.Problem
	for _, p := range got.Problems {
		if p.Reason == model.ReasonBeforeOutdated {
			found = append(found, p)
		}
	}
	want := fmt.Sprintf("baseline %d (schema %d, algorithm %d) could not be analyzed again with this build",
		old.ID, old.SchemaVersion, old.AlgorithmVersion)
	if len(found) != 1 || found[0].Subject != id || found[0].Message != want {
		t.Errorf("before-outdated problems = %+v, want one with Subject %q and Message %q", found, id, want)
	}
	if saved.analysis.Base != 0 {
		t.Errorf("saved Base = %d, want 0 for an outdated Before", saved.analysis.Base)
	}
	if saved.analysis.Status == model.AnalysisFailed {
		t.Errorf("saved status = %q", saved.analysis.Status)
	}
	// Another version is expected after an upgrade, not an unreadable result.
	if got := lr.logs.named("before cannot be read"); len(got) != 0 {
		t.Errorf("logged %v", got)
	}

	logged := fakeAwaitLog(t, lr.logs, "before is outdated", 1)[0]
	if logged.level != slog.LevelWarn || logged.attrs["environment"] != "prod" || logged.attrs["before"] != id ||
		strings.TrimSpace(logged.attrs["err"]) == "" {
		t.Errorf("record = %v, want a Warn naming prod, before %s and the error", logged, id)
	}
	lr.quiesce(t)
	lr.stop(t)
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times, want 1 (nothing to re-analyze)", n)
	}
}

func TestServiceBeforeReanalysisFailureMarksOutdatedWithoutAFailedRecord(t *testing.T) {
	lr, w, old, snaps := testLoopStale(t, true, func(c *inputs.Config) {
		c.Analyzer = &fakeLoopFirstFails{Analyzer: c.Analyzer}
	})
	lr.publish(t, w, snaps[0], 1)
	lr.propagate()
	lr.publish(t, w, snaps[1], 1)
	lr.propagate()

	lr.untilAnalysis(t)
	lr.an.awaitCall(t)
	saved := lr.awaitSave(t)
	if saved.err != nil {
		t.Fatalf("SaveAnalysis: %v", saved.err)
	}

	calls := lr.an.calls()
	if len(calls) != 2 {
		t.Fatalf("Analyze called %d times, want 2", len(calls))
	}
	current := calls[1]
	id := strconv.FormatInt(int64(old.ID), 10)
	if !slices.ContainsFunc(current.Problems, func(p model.Problem) bool {
		return p.Reason == model.ReasonBeforeOutdated && p.Subject == id
	}) {
		t.Errorf("problems = %+v, want before-outdated about %s", current.Problems, id)
	}
	if current.Before == nil || current.Before.ID != old.ID {
		t.Errorf("Before = %+v, want the stored baseline %d", current.Before, old.ID)
	}
	if saved.analysis.Status == model.AnalysisFailed || saved.analysis.Base != 0 {
		t.Errorf("saved status %q, Base %d, want the current baseline with no Base", saved.analysis.Status, saved.analysis.Base)
	}
	fakeAwaitLog(t, lr.logs, "before is outdated", 1)
	lr.quiesce(t)
	lr.stop(t)
	if got := lr.st.saves(); len(got) != 1 {
		t.Errorf("%d saves, want one (no failed record for the re-analysis): %+v", len(got), got)
	}
	if got := lr.logs.named("baseline failed"); len(got) != 0 {
		t.Errorf("logged %v for a re-analysis", got)
	}
}

func TestServiceBeforeOutdatedIsAnalyzedAgainUnderItsOwnLimits(t *testing.T) {
	own := testServiceLimits
	own.Evaluations++
	lr, w, old, snaps := testLoopStaleWith(t, true, own)
	current := []model.Snapshot{testRebuildRead(t, "prod/t/a", nil, "other"), snaps[1]}
	lr.publish(t, w, current[0], 2)
	lr.propagate()
	lr.publish(t, w, current[1], 1)
	lr.propagate()

	lr.untilAnalysis(t)
	again := lr.awaitSave(t)
	lr.an.awaitCall(t)
	next := lr.awaitSave(t)
	if again.err != nil || next.err != nil {
		t.Fatalf("save errors: %v, %v", again.err, next.err)
	}

	calls := lr.an.calls()
	if len(calls) != 2 {
		t.Fatalf("Analyze called %d times, want 2", len(calls))
	}
	if got, want := testLoopBundleDigests(calls[0]), testLoopDigests(snaps); !slices.Equal(got, want) {
		t.Errorf("re-analysis inputs = %v, want the old ones %v", got, want)
	}
	fp, err := model.ComputeFingerprint(calls[0], testServiceLimits)
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].Fingerprint != fp {
		t.Errorf("re-analysis fingerprint = %q, want it under Config.Limits (%q)", calls[0].Fingerprint, fp)
	}
	if again.analysis.Limits != testServiceLimits {
		t.Errorf("re-analysis saved with Limits %+v, want Config.Limits", again.analysis.Limits)
	}
	second := calls[1]
	if second.Before == nil || second.Before.ID != again.id || second.Before.ID == old.ID {
		t.Fatalf("current Bundle's Before = %+v, want the re-analysis %d", second.Before, again.id)
	}
	if slices.ContainsFunc(second.Problems, func(p model.Problem) bool { return p.Reason == model.ReasonBeforeOutdated }) {
		t.Errorf("current Bundle carries before-outdated: %+v", second.Problems)
	}
	if got := lr.logs.named("before is outdated"); len(got) != 0 {
		t.Errorf("logged %v although the re-analysis worked", got)
	}
}

func TestServiceBeforeReanalysisWithOtherLimitsIsNotSaved(t *testing.T) {
	lr, w, old, snaps := testLoopStale(t, true)
	other := testServiceLimits
	other.Evaluations++
	lr.an.returnLimits(other)
	lr.publish(t, w, snaps[0], 1)
	lr.propagate()
	lr.publish(t, w, snaps[1], 1)
	lr.propagate()

	lr.untilAnalysis(t)
	lr.an.awaitCall(t)
	logged := fakeAwaitLog(t, lr.logs, "before is outdated", 1)[0]
	id := strconv.FormatInt(int64(old.ID), 10)
	if logged.level != slog.LevelWarn || logged.attrs["environment"] != "prod" || logged.attrs["before"] != id {
		t.Errorf("record = %v, want a Warn naming prod and before %s", logged, id)
	}
	calls := lr.an.calls()
	if len(calls) != 2 {
		t.Fatalf("Analyze called %d times, want 2", len(calls))
	}
	current := calls[1]
	if current.Before == nil || current.Before.ID != old.ID {
		t.Errorf("Before = %+v, want the stored baseline %d", current.Before, old.ID)
	}
	if !slices.ContainsFunc(current.Problems, func(p model.Problem) bool {
		return p.Reason == model.ReasonBeforeOutdated && p.Subject == id
	}) {
		t.Errorf("problems = %+v, want before-outdated about %s", current.Problems, id)
	}
	// The current analysis comes back with other Limits too, so nothing at
	// all is saved.
	fakeAwaitLog(t, lr.logs, "analyzer limits differ from Config.Limits", 1)
	lr.quiesce(t)
	lr.stop(t)
	if got := lr.st.saves(); len(got) != 0 {
		t.Errorf("saved %+v, want nothing", got)
	}
}

// fakeLoopHoldsAnalyze wraps an analyzer: it computes the result independently
// of the caller's ctx, waits for the gate, then returns that successful result
// even when the ctx is done by then.
type fakeLoopHoldsAnalyze struct {
	core.Analyzer
	gate chan struct{}
}

func (a *fakeLoopHoldsAnalyze) Analyze(ctx context.Context, b model.Bundle) (model.Analysis, error) {
	res, err := a.Analyzer.Analyze(context.WithoutCancel(ctx), b)
	<-a.gate
	return res, err
}

// fakeLoopSavesAnyway wraps an AnalysisStore that stores what it is given even
// when the caller's ctx is done, and counts the calls.
type fakeLoopSavesAnyway struct {
	store.AnalysisStore

	mu sync.Mutex
	n  int
}

func (s *fakeLoopSavesAnyway) SaveAnalysis(ctx context.Context, a model.Analysis) (model.AnalysisID, error) {
	s.mu.Lock()
	s.n++
	s.mu.Unlock()
	return s.AnalysisStore.SaveAnalysis(context.WithoutCancel(ctx), a)
}

func (s *fakeLoopSavesAnyway) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

// testLoopHolding returns a config change that makes the analyzer hold every
// result until release is called and the store count every save, ctx done or
// not.
func testLoopHolding() (mod func(*inputs.Config), saves *fakeLoopSavesAnyway, release func()) {
	gate := make(chan struct{})
	saves = &fakeLoopSavesAnyway{}
	mod = func(c *inputs.Config) {
		c.Analyzer = &fakeLoopHoldsAnalyze{Analyzer: c.Analyzer, gate: gate}
		saves.AnalysisStore = c.AnalysisStore
		c.AnalysisStore = saves
	}
	var once sync.Once
	return mod, saves, func() { once.Do(func() { close(gate) }) }
}

func TestServiceBeforeAnalyzerIgnoringCancelSavesNothingInAPlainRun(t *testing.T) {
	mod, saves, release := testLoopHolding()
	t.Cleanup(release)
	lr, w := testLoopStart(t, testLoopX(), mod)
	lr.publish(t, w, testRebuildRead(t, "prod/t/x", nil, "a"), 1)
	lr.propagate()
	lr.untilAnalysis(t)

	lr.cancel()
	release()
	lr.stop(t)
	if n := saves.calls(); n != 0 {
		t.Errorf("SaveAnalysis called %d times after the context was done, want none", n)
	}
	if got := lr.logs.named("baseline saved"); len(got) != 0 {
		t.Errorf("logged %v", got)
	}
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times, want 1", n)
	}
	if got := lr.logs.named("baseline failed"); len(got) != 0 {
		t.Errorf("logged %v", got)
	}
}

func TestServiceBeforeAnalyzerIgnoringCancelSavesNothingInAReanalysis(t *testing.T) {
	mod, saves, release := testLoopHolding()
	t.Cleanup(release)
	lr, w, _, snaps := testLoopStale(t, true, mod)
	lr.publish(t, w, testRebuildRead(t, "prod/t/a", nil, "other"), 2)
	lr.propagate()
	lr.publish(t, w, snaps[1], 1)
	lr.propagate()
	re := lr.untilAnalysis(t)
	if re.Before != nil || !slices.Equal(testLoopBundleDigests(re), testLoopDigests(snaps)) {
		t.Fatalf("held Analyze is not the re-analysis of the old inputs: before %v, digests %v", re.Before, testLoopBundleDigests(re))
	}

	lr.cancel()
	release()
	lr.stop(t)
	if n := saves.calls(); n != 0 {
		t.Errorf("SaveAnalysis called %d times after the context was done, want none", n)
	}
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times, want only the re-analysis", n)
	}
	if got := lr.logs.named("before analyzed again"); len(got) != 0 {
		t.Errorf("logged %v", got)
	}
	if got := lr.logs.named("before is outdated"); len(got) != 0 {
		t.Errorf("logged %v", got)
	}
}

func TestServiceBeforeOutdatedKeepsNamespacesFromBeforeIt(t *testing.T) {
	h := testRebuildX(t)
	a := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
	broken := testLoopBroken(t, "prod/t/x", "c")
	r := testRebuildStore(t, h, testRebuildCase{
		snaps: []model.Snapshot{broken}, before: &a.analysis,
		used: map[model.SourceID][]string{"prod/t/x": {"a", "b"}},
	})
	b := r.bundle
	b.AlgorithmVersion = 2
	fp, err := model.ComputeFingerprint(b, testServiceLimits)
	if err != nil {
		t.Fatal(err)
	}
	old := testRebuildEdit(t, h, r, func(x *model.Analysis) { x.AlgorithmVersion, x.Fingerprint = 2, fp }).analysis
	if old.Base != a.analysis.ID {
		t.Fatalf("stored Base = %d, want %d", old.Base, a.analysis.ID)
	}

	lr := h.startLoop(t)
	w := h.git.nextWatch(t)
	lr.publish(t, w, broken, 1)
	lr.propagate()
	got, rec := testLoopNext(t, lr)

	id := strconv.FormatInt(int64(old.ID), 10)
	// A later run is allowed; none of them may analyze the old inputs again.
	for i, c := range lr.an.calls() {
		if c.Before == nil {
			t.Errorf("Analyze call %d has no Before: the old inputs were analyzed again", i+1)
		}
	}
	if got := lr.logs.named("before analyzed again"); len(got) != 0 {
		t.Errorf("logged %v", got)
	}
	if got.Before == nil || got.Before.ID != old.ID {
		t.Errorf("Before = %+v, want the stored baseline %d", got.Before, old.ID)
	}
	if !slices.ContainsFunc(got.Problems, func(p model.Problem) bool {
		return p.Reason == model.ReasonBeforeOutdated && p.Subject == id
	}) {
		t.Errorf("problems = %+v, want before-outdated about %s", got.Problems, id)
	}
	if want := []string{"a", "b"}; !slices.Equal(got.UsedNamespaces["prod/t/x"], want) {
		t.Errorf("UsedNamespaces[prod/t/x] = %v, want %v", got.UsedNamespaces["prod/t/x"], want)
	}
	if rec.analysis.Base != 0 {
		t.Errorf("saved Base = %d, want 0", rec.analysis.Base)
	}
	logged := fakeAwaitLog(t, lr.logs, "before is outdated", 1)[0]
	if logged.level != slog.LevelWarn || logged.attrs["before"] != id {
		t.Errorf("record = %v, want a Warn naming before %s", logged, id)
	}
	testLoopRebuilds(t, h, nil, rec)
}
