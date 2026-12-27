package inputs_test

// What the server's loop passes to SaveAnalysis, by the Transition table of
// the contract of state changes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/testutil"
)

const testCompareWarn = "comparing with the baseline failed"

// testTransitionAnalyzer changes the Transition of what the inner analyzer
// returns.
type testTransitionAnalyzer struct {
	core.Analyzer
	edit func(*model.Transition) *model.Transition
}

func (a testTransitionAnalyzer) Analyze(ctx context.Context, b model.Bundle) (model.Analysis, error) {
	res, err := a.Analyzer.Analyze(ctx, b)
	if err == nil {
		res.Transition = a.edit(res.Transition)
	}
	return res, err
}

func testTransitionWith(edit func(*model.Transition) *model.Transition) func(*inputs.Config) {
	return func(c *inputs.Config) { c.Analyzer = testTransitionAnalyzer{Analyzer: c.Analyzer, edit: edit} }
}

// testTransitionSentinel is a set no comparison gives.
func testTransitionSentinel() model.PathSet {
	return model.PathSet{Format: 99, Dictionary: []byte("sentinel")}
}

// testTransitionStored is the stored analysis id with its packed paths.
func testTransitionStored(t *testing.T, h *testServiceHarness, id model.AnalysisID) model.Analysis {
	t.Helper()
	a, err := h.analyses.Analysis(context.Background(), id)
	if err != nil {
		t.Fatalf("Analysis(%d): %v", id, err)
	}
	if a.Paths, err = h.analyses.PathSet(context.Background(), id); err != nil {
		t.Fatalf("PathSet(%d): %v", id, err)
	}
	return a
}

func testCauseAnalyzedSource(t *testing.T, src model.Source) model.AnalyzedSource {
	t.Helper()
	got, err := model.NewAnalyzedSource(src)
	if err != nil {
		t.Fatalf("NewAnalyzedSource(%s): %v", src.ID, err)
	}
	return got
}

// testTransitionHelm is testLoopX rendered by helm with one parameter.
func testTransitionHelm(t *testing.T, value string) string {
	t.Helper()
	return testReplace(t, testLoopX(), "render: plain",
		"render: helm, helm: {parameters: [{name: image.tag, value: "+strconv.Quote(value)+"}]}")
}

// testWantNoMarker checks that neither the saved analysis, its stored form,
// what its events are made of nor the log holds marker.
func testWantNoMarker(t *testing.T, lr *testLoopRun, rec fakeLoopSave, marker string) {
	t.Helper()
	stored, err := lr.h.analyses.Analysis(context.Background(), rec.id)
	if err != nil {
		t.Fatalf("Analysis(%d): %v", rec.id, err)
	}
	for what, v := range map[string]any{
		"saved analysis": rec.analysis, "stored analysis": stored, "transition": rec.analysis.Transition,
	} {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), marker) {
			t.Errorf("analysis %d: the %s holds the parameter value: %s", rec.id, what, data)
		}
	}
	for _, r := range fakeAllRecords(lr.logs) {
		if strings.Contains(r.String(), marker) {
			t.Errorf("logged the parameter value: %v", r)
		}
	}
}

// A Helm parameter value reaches the Bundle, for the renderer, and nothing that
// is stored or logged; changing it is still a changed registration.
func TestTransitionKeepsNoHelmParameterValue(t *testing.T) {
	const marker, changed = "marker-4f9c1a", "marker-b7e203"
	h := testServiceSetup(t, testTransitionHelm(t, marker))
	// A stored baseline of an older algorithm, so that the loop analyzes it again.
	r := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testTransitionRead(t, "prod/t/x", "one", "a")}})
	b := r.bundle
	b.AlgorithmVersion = 2
	fp, err := model.ComputeFingerprint(b, testServiceLimits)
	if err != nil {
		t.Fatal(err)
	}
	testRebuildEdit(t, h, r, func(a *model.Analysis) {
		a.AlgorithmVersion, a.Fingerprint, a.ToolVersion = 2, fp, "old-build"
	})

	lr := h.startLoop(t)
	w := h.git.nextWatch(t)
	lr.publish(t, w, testTransitionRead(t, "prod/t/x", "two", "b"), 2)
	lr.propagate()
	first := lr.untilAnalysis(t)
	again := lr.awaitSave(t)
	lr.an.awaitCall(t)
	current := lr.awaitSave(t)
	if again.err != nil || current.err != nil {
		t.Fatalf("save errors: %v, %v", again.err, current.err)
	}
	lr.quiesce(t)
	if len(first.Sources) != 1 || first.Sources[0].Git.Helm == nil ||
		first.Sources[0].Git.Helm.Parameters[0].Value != marker {
		t.Fatalf("setup: the Bundle's sources are %+v", first.Sources)
	}
	testWantSources(t, first, again)
	testWantNoMarker(t, lr, again, marker)
	testWantNoMarker(t, lr, current, marker)

	lr.an.failWith(errors.New("analyzer exploded"))
	lr.publish(t, w, testTransitionRead(t, "prod/t/x", "three", "c"), 3)
	lr.propagate()
	_, failed := testLoopNext(t, lr)
	if failed.analysis.Status != model.AnalysisFailed {
		t.Fatalf("setup: status %q", failed.analysis.Status)
	}
	testWantNoMarker(t, lr, failed, marker)

	lr.an.failWith(nil)
	testLoopReload(t, lr, testTransitionHelm(t, changed))
	// The new definition restarts the watch; the read is that of the baseline in force.
	w = h.git.nextWatch(t)
	lr.publish(t, w, testTransitionRead(t, "prod/t/x", "two", "b"), 4)
	lr.propagate()
	bundle, redefined := testLoopNext(t, lr)
	testWantSources(t, bundle, redefined)
	testWantTransitionSaved(t, redefined, current.id, false,
		model.Cause{Kind: model.CauseRegistration, Subject: "prod/t/x"})
	testWantNoMarker(t, lr, redefined, marker)
	testWantNoMarker(t, lr, redefined, changed)
}

// testWantSources checks that the saved analysis has the Bundle's sources.
func testWantSources(t *testing.T, b model.Bundle, rec fakeLoopSave) {
	t.Helper()
	want := make([]model.AnalyzedSource, len(b.Sources))
	for i, src := range b.Sources {
		want[i] = testCauseAnalyzedSource(t, src)
	}
	if len(want) == 0 || !reflect.DeepEqual(rec.analysis.Sources, want) {
		t.Errorf("Sources = %+v, want those of the Bundle %+v", rec.analysis.Sources, want)
	}
}

// testWantTransitionSaved checks the Transition of rec but for its Added and
// Verdicts, and returns it for those; never nil.
func testWantTransitionSaved(t *testing.T, rec fakeLoopSave, from model.AnalysisID, incomparable bool,
	causes ...model.Cause) *model.Transition {
	t.Helper()
	tr := rec.analysis.Transition
	if tr == nil {
		t.Errorf("no Transition on the saved analysis %d", rec.id)
		return &model.Transition{}
	}
	if tr.From != from {
		t.Errorf("From = %d, want %d", tr.From, from)
	}
	if tr.Incomparable != incomparable {
		t.Errorf("Incomparable = %v, want %v", tr.Incomparable, incomparable)
	}
	if len(tr.Causes)+len(causes) > 0 && !reflect.DeepEqual(tr.Causes, causes) {
		t.Errorf("Causes = %+v, want %+v", tr.Causes, causes)
	}
	return tr
}

func testWantNoVerdicts(t *testing.T, got *model.Transition) {
	t.Helper()
	if got.Added != nil {
		t.Errorf("Added = %v, want nil", got.Added)
	}
	if set := got.Verdicts; !reflect.DeepEqual(set, model.PathSet{}) {
		t.Errorf("Verdicts of format %d with %d packets, want the zero PathSet", set.Format, len(set.Packets))
	}
}

// testTransitionAdded are the endpoints only after has, sorted; nil when none.
func testTransitionAdded(before, after model.Analysis) []model.EndpointKey {
	var out []model.EndpointKey
	for _, e := range after.Endpoints {
		if !slices.ContainsFunc(before.Endpoints, func(old model.Endpoint) bool { return old.Key == e.Key }) {
			out = append(out, e.Key)
		}
	}
	slices.Sort(out)
	return out
}

// testWantVerdicts checks got against the comparison of the two results, whose
// verdicts differ: the stored one of before with paths and after.
func testWantVerdicts(t *testing.T, got *model.Transition, before, after model.Analysis) {
	t.Helper()
	if added := testTransitionAdded(before, after); !reflect.DeepEqual(got.Added, added) {
		t.Errorf("Added = %v, want %v", got.Added, added)
	}
	want, err := core.VerdictChanges(context.Background(), before, after)
	if err != nil {
		t.Errorf("VerdictChanges: %v", err)
		return
	}
	if reflect.DeepEqual(want.Verdicts, model.PathSet{}) {
		t.Error("setup: the two results have the same verdicts")
	}
	if !reflect.DeepEqual(got.Verdicts, want.Verdicts) {
		t.Errorf("Verdicts = %s\nwant %s", testTransitionChanges(t, got.Verdicts), testTransitionChanges(t, want.Verdicts))
	}
}

func testTransitionChanges(t *testing.T, s model.PathSet) string {
	t.Helper()
	if reflect.DeepEqual(s, model.PathSet{}) {
		return "none"
	}
	_, changes, err := pathset.Unpack(s)
	if err != nil {
		return "unreadable: " + err.Error()
	}
	var out string
	for _, c := range changes {
		out += fmt.Sprintf("\n  %s %q > %q", c.Key, c.Before, c.After)
	}
	return out
}

func testWantNoCompareWarn(t *testing.T, lr *testLoopRun) {
	t.Helper()
	if got := lr.logs.named(testCompareWarn); len(got) != 0 {
		t.Errorf("logged %v", got)
	}
}

func testWantCompareWarn(t *testing.T, lr *testLoopRun, before model.AnalysisID) {
	t.Helper()
	got := fakeAwaitLog(t, lr.logs, testCompareWarn, 1)[0]
	if got.level != slog.LevelWarn || got.attrs["environment"] != "prod" ||
		got.attrs["before"] != strconv.FormatInt(int64(before), 10) || got.attrs["err"] == "" {
		t.Errorf("record = %v, want a Warn with environment prod, before %d and err", got, before)
	}
}

func testTransitionCommit(source model.SourceID, before, after string) model.Cause {
	return model.Cause{Kind: model.CauseCommit, Subject: string(source), Before: before, After: after}
}

// testTransitionRead is testRebuildRead at the revision.
func testTransitionRead(t *testing.T, id model.SourceID, revision string, namespaces ...string) model.Snapshot {
	t.Helper()
	s := testRebuildRead(t, id, nil, namespaces...)
	s.Revision = revision
	return fakeRehash(t, s)
}

// testTransitionTwo starts the loop and runs two baselines of prod/t/x: the
// second reads other namespaces at another revision.
func testTransitionTwo(t *testing.T, mods ...func(*inputs.Config)) (*testLoopRun, *fakeWatch, [2]model.Bundle, [2]fakeLoopSave) {
	t.Helper()
	lr, w := testLoopStart(t, testLoopX(), mods...)
	var bundles [2]model.Bundle
	var saves [2]fakeLoopSave
	for i, s := range []model.Snapshot{
		testTransitionRead(t, "prod/t/x", "one", "a"), testTransitionRead(t, "prod/t/x", "two", "b"),
	} {
		lr.publish(t, w, s, i+1)
		lr.propagate()
		bundles[i], saves[i] = testLoopNext(t, lr)
	}
	return lr, w, bundles, saves
}

// The first baseline has nothing before it; the next one says what changed,
// with the verdicts the analyzer gave.
func TestTransitionFirstAndNormalRun(t *testing.T) {
	lr, _, bundles, saves := testTransitionTwo(t)
	testWantSources(t, bundles[0], saves[0])
	testWantNoVerdicts(t, testWantTransitionSaved(t, saves[0], 0, false))

	testWantSources(t, bundles[1], saves[1])
	got := testWantTransitionSaved(t, saves[1], saves[0].id, false, testTransitionCommit("prod/t/x", "one", "two"))
	before := testTransitionStored(t, lr.h, saves[0].id)
	if len(testTransitionAdded(before, saves[1].analysis)) == 0 {
		t.Fatal("setup: the second result adds no endpoint")
	}
	testWantVerdicts(t, got, before, saves[1].analysis)
	testWantNoCompareWarn(t, lr)
}

// The saved Added and verdicts are the analyzer's own.
func TestTransitionKeepsTheAnalyzersVerdicts(t *testing.T) {
	lr, _, _, saves := testTransitionTwo(t, testTransitionWith(func(tr *model.Transition) *model.Transition {
		if tr != nil {
			tr.Added, tr.Verdicts = []model.EndpointKey{"sentinel"}, testTransitionSentinel()
		}
		return tr
	}))
	got := testWantTransitionSaved(t, saves[1], saves[0].id, false, testTransitionCommit("prod/t/x", "one", "two"))
	if !slices.Equal(got.Added, []model.EndpointKey{"sentinel"}) {
		t.Errorf("Added = %v, want the analyzer's", got.Added)
	}
	if !reflect.DeepEqual(got.Verdicts, testTransitionSentinel()) {
		t.Errorf("Verdicts = %s, want the analyzer's", testTransitionChanges(t, got.Verdicts))
	}
	testWantNoCompareWarn(t, lr)
}

// An analyzer that sets no Transition gives the same saved one.
func TestTransitionWithoutTheAnalyzersOwn(t *testing.T) {
	lr, _, bundles, saves := testTransitionTwo(t,
		testTransitionWith(func(*model.Transition) *model.Transition { return nil }))
	testWantSources(t, bundles[0], saves[0])
	testWantNoVerdicts(t, testWantTransitionSaved(t, saves[0], 0, false))
	got := testWantTransitionSaved(t, saves[1], saves[0].id, false, testTransitionCommit("prod/t/x", "one", "two"))
	testWantVerdicts(t, got, testTransitionStored(t, lr.h, saves[0].id), saves[1].analysis)
	testWantNoCompareWarn(t, lr)
}

// A failed record has its causes and no verdicts, and the baseline after it is
// compared with the one in force.
func TestTransitionFailedRecord(t *testing.T) {
	lr, w := testLoopStart(t, testLoopX())
	lr.publish(t, w, testTransitionRead(t, "prod/t/x", "one", "a"), 1)
	lr.propagate()
	_, first := testLoopNext(t, lr)

	lr.an.failWith(errors.New("analyzer exploded"))
	lr.publish(t, w, testTransitionRead(t, "prod/t/x", "two", "b"), 2)
	lr.propagate()
	b, failed := testLoopNext(t, lr)
	if failed.analysis.Status != model.AnalysisFailed {
		t.Fatalf("setup: status %q", failed.analysis.Status)
	}
	testWantSources(t, b, failed)
	testWantNoVerdicts(t, testWantTransitionSaved(t, failed, first.id, false,
		testTransitionCommit("prod/t/x", "one", "two")))

	lr.an.failWith(nil)
	lr.publish(t, w, testTransitionRead(t, "prod/t/x", "three", "c"), 3)
	lr.propagate()
	_, next := testLoopNext(t, lr)
	got := testWantTransitionSaved(t, next, first.id, false, testTransitionCommit("prod/t/x", "one", "three"))
	testWantVerdicts(t, got, testTransitionStored(t, lr.h, first.id), next.analysis)
	testWantNoCompareWarn(t, lr)
}

func TestTransitionFailedFirstBaseline(t *testing.T) {
	lr, w := testLoopStart(t, testLoopX())
	lr.an.failWith(errors.New("analyzer exploded"))
	lr.publish(t, w, testTransitionRead(t, "prod/t/x", "one", "a"), 1)
	lr.propagate()
	b, failed := testLoopNext(t, lr)
	testWantSources(t, b, failed)
	testWantNoVerdicts(t, testWantTransitionSaved(t, failed, 0, false))
	testWantNoCompareWarn(t, lr)
}

// testTransitionStale is testLoopStale with one source, prod/t/x, at revision
// "one", whose stored paths spoil may change.
func testTransitionStale(t *testing.T, rebuilds bool, spoil func(*testutil.Listed),
	mods ...func(*inputs.Config)) (*testLoopRun, *fakeWatch, model.Analysis, model.Snapshot) {
	t.Helper()
	h := testRebuildX(t)
	snap := testTransitionRead(t, "prod/t/x", "one", "a")
	r := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{snap}})
	fp := r.analysis.Fingerprint
	if rebuilds {
		b := r.bundle
		b.AlgorithmVersion = 2
		var err error
		if fp, err = model.ComputeFingerprint(b, testServiceLimits); err != nil {
			t.Fatal(err)
		}
	}
	if spoil != nil {
		spoil(&r.analysis)
	}
	old := testRebuildEdit(t, h, r, func(a *model.Analysis) {
		a.AlgorithmVersion, a.Fingerprint, a.ToolVersion = 2, fp, "old-build"
	}).analysis
	stored := testTransitionStored(t, h, old.ID)
	lr := h.startLoop(t, mods...)
	return lr, h.git.nextWatch(t), stored, snap
}

// testTransitionCloseAll turns every Allow of the stored paths into Deny, so
// that the same inputs analyzed again give other verdicts.
func testTransitionCloseAll(t *testing.T) func(*testutil.Listed) {
	return func(l *testutil.Listed) {
		t.Helper()
		l.Paths = slices.Clone(l.Paths)
		n := 0
		for i := range l.Paths {
			if l.Paths[i].Verdict == model.Allow {
				l.Paths[i].Verdict = model.Deny
				n++
			}
		}
		if n == 0 {
			t.Fatal("setup: no path is allowed")
		}
	}
}

func testTransitionVersion(before, after model.Analysis) model.Cause {
	return model.Cause{Kind: model.CauseVersion, Before: before.ToolVersion, After: after.ToolVersion}
}

// The re-analysis is compared with the old stored result, and the run after it
// with the re-analysis, on the inputs alone.
func TestTransitionReanalysis(t *testing.T) {
	lr, w, old, _ := testTransitionStale(t, true, testTransitionCloseAll(t))
	lr.publish(t, w, testTransitionRead(t, "prod/t/x", "two", "b"), 2)
	lr.propagate()

	first := lr.untilAnalysis(t)
	again := lr.awaitSave(t)
	second := lr.an.awaitCall(t)
	next := lr.awaitSave(t)
	if again.err != nil || next.err != nil {
		t.Fatalf("save errors: %v, %v", again.err, next.err)
	}

	testWantSources(t, first, again)
	got := testWantTransitionSaved(t, again, old.ID, false, testTransitionVersion(old, again.analysis))
	testWantVerdicts(t, got, old, again.analysis)

	if second.Before == nil || second.Before.ID != again.id {
		t.Fatalf("setup: the current Bundle's Before is %+v", second.Before)
	}
	if second.Before.Transition != nil {
		t.Errorf("the Before after a re-analysis has a Transition: %+v", second.Before.Transition)
	}
	testWantSources(t, second, next)
	got = testWantTransitionSaved(t, next, again.id, false, testTransitionCommit("prod/t/x", "one", "two"))
	testWantVerdicts(t, got, testTransitionStored(t, lr.h, again.id), next.analysis)
	testWantNoCompareWarn(t, lr)
}

// A re-analysis of the same inputs that gives the same verdicts says so.
func TestTransitionReanalysisWithoutVerdictChanges(t *testing.T) {
	lr, w, old, snap := testTransitionStale(t, true, nil)
	lr.publish(t, w, snap, 1)
	lr.propagate()
	lr.untilAnalysis(t)
	again := lr.awaitSave(t)
	fakeAwaitLog(t, lr.logs, "baseline unchanged", 1)
	testWantNoVerdicts(t, testWantTransitionSaved(t, again, old.ID, false, testTransitionVersion(old, again.analysis)))
	testWantNoCompareWarn(t, lr)
}

// When the old result cannot be analyzed again, the current one is compared
// with it: version and inputs both.
func TestTransitionFailedReanalysis(t *testing.T) {
	for name, tc := range map[string]struct {
		rebuilds bool
		mods     []func(*inputs.Config)
	}{
		"cannot be rebuilt": {},
		"analysis fails": {rebuilds: true, mods: []func(*inputs.Config){func(c *inputs.Config) {
			c.Analyzer = &fakeLoopFirstFails{Analyzer: c.Analyzer}
		}}},
	} {
		t.Run(name, func(t *testing.T) {
			lr, w, old, _ := testTransitionStale(t, tc.rebuilds, nil, tc.mods...)
			lr.publish(t, w, testTransitionRead(t, "prod/t/x", "two", "b"), 2)
			lr.propagate()
			b := lr.untilAnalysis(t)
			if tc.rebuilds {
				b = lr.an.awaitCall(t)
			}
			rec := lr.awaitSave(t)
			if rec.err != nil {
				t.Fatalf("SaveAnalysis: %v", rec.err)
			}
			testWantSources(t, b, rec)
			got := testWantTransitionSaved(t, rec, old.ID, false,
				testTransitionCommit("prod/t/x", "one", "two"), testTransitionVersion(old, rec.analysis))
			testWantVerdicts(t, got, old, rec.analysis)
			testWantNoCompareWarn(t, lr)
		})
	}
}

// Nothing of an unreadable document can be compared, which is not a failed
// comparison.
func TestTransitionUnreadableDocument(t *testing.T) {
	h := testRebuildX(t)
	wrap := &testUnreadableStore{AnalysisStore: h.analyses.AnalysisStore,
		latestErr: fmt.Errorf("test store: %w", testUnreadableErr())}
	h.analyses.AnalysisStore = wrap
	old := testUnreadableBaseline(t, h)
	wrap.bad = old.analysis.ID
	lr, _ := testUnreadablePublish(t, h, testTransitionRead(t, "prod/t/x", "two", "c"))
	b := testUnreadableUntilAnalysis(t, lr)
	rec := lr.awaitSave(t)
	if rec.err != nil {
		t.Fatalf("SaveAnalysis: %v", rec.err)
	}
	lr.quiesce(t)
	testWantSources(t, b, rec)
	testWantNoVerdicts(t, testWantTransitionSaved(t, rec, old.analysis.ID, true, model.Cause{Kind: model.CauseUnknown}))
	testWantNoCompareWarn(t, lr)
}

// With unreadable paths the document still gives the causes, the verdicts are
// unknown, and the comparison's failure is logged.
func TestTransitionUnreadablePaths(t *testing.T) {
	h := testRebuildX(t)
	wrap := &testUnreadableStore{AnalysisStore: h.analyses.AnalysisStore, setErr: testUnreadableErr()}
	h.analyses.AnalysisStore = wrap
	old := testUnreadableBaseline(t, h)
	wrap.bad = old.analysis.ID
	lr, _ := testUnreadablePublish(t, h, testTransitionRead(t, "prod/t/x", "two", "c"))

	testUnreadableUntilAnalysis(t, lr)
	again := lr.awaitSave(t)
	lr.an.awaitCall(t)
	next := lr.awaitSave(t)
	if again.err != nil || next.err != nil {
		t.Fatalf("save errors: %v, %v", again.err, next.err)
	}
	testWantNoVerdicts(t, testWantTransitionSaved(t, again, old.analysis.ID, true))
	testWantCompareWarn(t, lr, old.analysis.ID)
	got := testWantTransitionSaved(t, next, again.id, false,
		testTransitionCommit("prod/t/x", "rev-prod/t/x", "two"))
	testWantVerdicts(t, got, testTransitionStored(t, h, again.id), next.analysis)
	if n := len(lr.logs.named(testCompareWarn)); n != 1 {
		t.Errorf("%d warnings, want one", n)
	}
}

func TestTransitionUnreadablePathsThatCannotBeAnalyzedAgain(t *testing.T) {
	h := testRebuildX(t)
	wrap := &testUnreadableStore{AnalysisStore: h.analyses.AnalysisStore, setErr: testUnreadableErr()}
	h.analyses.AnalysisStore = wrap
	old := testUnreadableBaseline(t, h)
	wrap.bad = old.analysis.ID
	lr, _ := testUnreadablePublish(t, h, testTransitionRead(t, "prod/t/x", "two", "c"), func(c *inputs.Config) {
		c.Analyzer = &fakeLoopFirstFails{Analyzer: c.Analyzer}
	})
	testUnreadableUntilAnalysis(t, lr)
	lr.an.awaitCall(t)
	rec := lr.awaitSave(t)
	if rec.err != nil {
		t.Fatalf("SaveAnalysis: %v", rec.err)
	}
	testWantNoVerdicts(t, testWantTransitionSaved(t, rec, old.analysis.ID, true,
		testTransitionCommit("prod/t/x", "rev-prod/t/x", "two")))
	testWantCompareWarn(t, lr, old.analysis.ID)
}
