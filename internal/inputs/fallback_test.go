package inputs_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

// testLoopX is a file with one application, prod/t/x.
func testLoopX() string { return testRegistrations([]string{"prod"}, fakeApp("x", "prod")) }

// testLoopBroken is a read of id that fails to render, with its objects in
// namespace ns; its namespaces are not to be trusted.
func testLoopBroken(t *testing.T, id model.SourceID, ns string) model.Snapshot {
	t.Helper()
	return testRebuildRead(t, id, []model.Problem{
		{Reason: model.ReasonRenderFailed, Subject: string(id), Message: "chart does not render"},
	}, ns)
}

// testLoopNext fires waits until the next baseline is analyzed and saved. It
// returns the Bundle and the saved record.
func testLoopNext(t *testing.T, lr *testLoopRun) (model.Bundle, fakeLoopSave) {
	t.Helper()
	b := lr.untilAnalysis(t)
	rec := lr.awaitSave(t)
	if rec.err != nil {
		t.Fatalf("SaveAnalysis: %v", rec.err)
	}
	lr.quiesce(t)
	return b, rec
}

func TestServiceFallbackKeepsTheLastUsableNamespaces(t *testing.T) {
	lr, w := testLoopStart(t, testLoopX())
	lr.publish(t, w, testRebuildRead(t, "prod/t/x", nil, "a", "b"), 1)
	lr.propagate()
	testLoopNext(t, lr)

	want := []string{"a", "b"}
	for i, ns := range []string{"c", "d"} {
		lr.publish(t, w, testLoopBroken(t, "prod/t/x", ns), 2+i)
		lr.propagate()
		b, _ := testLoopNext(t, lr)
		if !slices.Equal(b.UsedNamespaces["prod/t/x"], want) {
			t.Errorf("unusable read %d: UsedNamespaces[prod/t/x] = %v, want %v", i+1, b.UsedNamespaces["prod/t/x"], want)
		}
		if len(b.Snapshots) != 1 || !slices.ContainsFunc(b.Snapshots[0].Problems, func(p model.Problem) bool { return p.Reason == model.ReasonRenderFailed }) {
			t.Errorf("unusable read %d: snapshots = %+v, want one with render-failed", i+1, b.Snapshots)
		}
	}
}

func TestServiceFallbackStopsAtAReadWithoutNamespaces(t *testing.T) {
	lr, w := testLoopStart(t, testLoopX())
	lr.publish(t, w, testRebuildClusterOnly(t), 1)
	lr.propagate()
	testLoopNext(t, lr)

	lr.publish(t, w, testLoopBroken(t, "prod/t/x", "c"), 2)
	lr.propagate()
	b, _ := testLoopNext(t, lr)
	if ns, ok := b.UsedNamespaces["prod/t/x"]; ok {
		t.Errorf("UsedNamespaces[prod/t/x] = %v, want no fallback after a usable read with none", ns)
	}
}

func TestServiceFallbackWithoutAnyUsableReadHasNone(t *testing.T) {
	lr, w := testLoopStart(t, testLoopX())
	lr.publish(t, w, testLoopBroken(t, "prod/t/x", "c"), 1)
	lr.propagate()
	b, _ := testLoopNext(t, lr)
	if ns, ok := b.UsedNamespaces["prod/t/x"]; ok {
		t.Errorf("UsedNamespaces[prod/t/x] = %v, want none without a Before", ns)
	}
}

func TestServiceFallbackAfterARestart(t *testing.T) {
	h := testServiceSetup(t, testLoopX())
	// Baseline 1 read namespaces a and b; 2 and 3 carry an unusable read.
	links := testRebuildLinks(t, h, 3)
	if links[2].analysis.Base != links[1].analysis.ID {
		t.Fatalf("Base = %d, want %d", links[2].analysis.Base, links[1].analysis.ID)
	}

	lr := h.startLoop(t)
	w := h.git.nextWatch(t)
	lr.publish(t, w, testLoopBroken(t, "prod/t/x", "e"), 5)
	lr.propagate()
	b, rec := testLoopNext(t, lr)
	if want := []string{"a", "b"}; !slices.Equal(b.UsedNamespaces["prod/t/x"], want) {
		t.Errorf("UsedNamespaces[prod/t/x] = %v, want %v recovered from the baseline in force", b.UsedNamespaces["prod/t/x"], want)
	}
	if b.Before == nil || b.Before.ID != links[2].analysis.ID || rec.analysis.Base != links[2].analysis.ID {
		t.Errorf("Before = %+v, Base = %d, want baseline %d", b.Before, rec.analysis.Base, links[2].analysis.ID)
	}
}

func TestServiceRebuildOfWhatTheLoopSaved(t *testing.T) {
	yaml := testRegistrations([]string{"prod"}, testLoopSameApp("a"), testLoopSameApp("b"), fakeApp("c", "prod"))
	profile := testLoopUnsorted()
	h := testServiceSetup(t, yaml)
	lr := h.startLoop(t, func(c *inputs.Config) {
		c.Profiles = map[string]model.ClusterProfile{"prod": profile}
	})
	w := h.git.nextWatch(t)

	a, b := testRebuildRead(t, "prod/t/a", nil, "shared"), testRebuildRead(t, "prod/t/b", nil, "shared")
	c := testRebuildRead(t, "prod/t/c", nil, "cns")
	lr.publish(t, w, a, 1)
	lr.publish(t, w, b, 1)
	lr.publish(t, w, c, 1)
	lr.propagate()

	var saved []fakeLoopSave
	step := func() {
		t.Helper()
		_, rec := testLoopNext(t, lr)
		saved = append(saved, rec)
	}
	step() // overlap warnings, unsorted node-group subnets

	w.emit(t, fakeError("prod/t/c", model.SourceReadError, "throttled-x", "slow down", fakeTarget(c.Digest, 1)))
	lr.propagate()
	step() // a source-stale problem

	lr.publish(t, w, testLoopBroken(t, "prod/t/c", "zz"), 3)
	lr.propagate()
	step() // prod/t/c unusable: its namespaces come from the baselines before

	last := lr.an.calls()[2]
	if want := []string{"cns"}; !slices.Equal(last.UsedNamespaces["prod/t/c"], want) {
		t.Errorf("UsedNamespaces[prod/t/c] = %v, want %v", last.UsedNamespaces["prod/t/c"], want)
	}
	for _, p := range []model.ReasonCode{model.ReasonRegistrationOverlap, model.ReasonSourceStale} {
		found := false
		for _, rec := range saved {
			found = found || slices.ContainsFunc(rec.analysis.Problems, func(q model.Problem) bool { return q.Reason == p })
		}
		if !found {
			t.Errorf("no saved baseline carries %s", p)
		}
	}

	svc := h.open(t)
	for i, rec := range saved {
		a, err := h.analyses.Analysis(context.Background(), rec.id)
		if err != nil {
			t.Fatalf("Analysis(%d): %v", rec.id, err)
		}
		got, err := svc.Rebuild(context.Background(), a)
		if err != nil {
			if errors.Is(err, inputs.ErrNotRebuildable) {
				t.Errorf("baseline %d (analysis %d) is not rebuildable: %v", i+1, rec.id, err)
				continue
			}
			t.Fatalf("Rebuild(analysis %d): %v", rec.id, err)
		}
		if got.Fingerprint != a.Fingerprint {
			t.Errorf("baseline %d: Rebuild fingerprint = %q, want the saved %q", i+1, got.Fingerprint, a.Fingerprint)
		}
	}
}

// testLoopNextRecord fires waits until the next analysis is attempted and its
// record, a failed one or a refused save, is made.
func testLoopNextRecord(t *testing.T, lr *testLoopRun) fakeLoopSave {
	t.Helper()
	lr.untilAnalysis(t)
	rec := lr.awaitSave(t)
	lr.quiesce(t)
	return rec
}

// testLoopRebuilds requires that Rebuild, through a Service over rs (the
// harness's read store when nil), restores the fingerprint of every baseline
// the loop saved in recs.
func testLoopRebuilds(t *testing.T, h *testServiceHarness, rs *fakeLoopReads, recs ...fakeLoopSave) {
	t.Helper()
	svc := h.open(t, func(c *inputs.Config) {
		if rs != nil {
			c.ReadStore = rs
		}
	})
	for i, rec := range recs {
		a, err := h.analyses.Analysis(context.Background(), rec.id)
		if err != nil {
			t.Fatalf("Analysis(%d): %v", rec.id, err)
		}
		got, err := svc.Rebuild(context.Background(), a)
		if err != nil {
			t.Errorf("baseline %d (analysis %d): Rebuild: %v", i+1, rec.id, err)
			continue
		}
		if got.Fingerprint != a.Fingerprint {
			t.Errorf("baseline %d: Rebuild fingerprint = %q, want the saved %q", i+1, got.Fingerprint, a.Fingerprint)
		}
	}
}

func TestServiceFallbackFollowsTheWalkHopLimit(t *testing.T) {
	const total = 18
	lr, w := testLoopStart(t, testLoopX())
	lr.publish(t, w, testRebuildRead(t, "prod/t/x", nil, "a", "b"), 1)
	lr.propagate()
	b, rec := testLoopNext(t, lr)
	if ns := b.UsedNamespaces["prod/t/x"]; !slices.Equal(ns, []string{"a", "b"}) {
		t.Fatalf("baseline 1: UsedNamespaces[prod/t/x] = %v, want its own [a b]", ns)
	}
	saved := []fakeLoopSave{rec}

	for n := 2; n <= total; n++ {
		lr.publish(t, w, testLoopBroken(t, "prod/t/x", "ns"+strconv.Itoa(n)), n)
		lr.propagate()
		b, rec := testLoopNext(t, lr)
		saved = append(saved, rec)
		ns, ok := b.UsedNamespaces["prod/t/x"]
		if n < total {
			if want := []string{"a", "b"}; !slices.Equal(ns, want) {
				t.Errorf("baseline %d: UsedNamespaces[prod/t/x] = %v, want %v", n, ns, want)
			}
		} else if ok {
			t.Errorf("baseline %d: UsedNamespaces[prod/t/x] = %v, want none past the hop limit", n, ns)
		}
	}
	testLoopRebuilds(t, lr.h, nil, saved...)
}

// fakeLoopSaveWant is what a record of an attempt must be.
type fakeLoopSaveWant struct{ failed, err bool }

// TestServiceFallbackReadsTheStoreNow: what a Bundle takes as fallback is what
// the walk from its Before finds now. Once baseline 1's body is gone from the
// store, no earlier run's view changes that.
func TestServiceFallbackReadsTheStoreNow(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name string
		fail func(lr *testLoopRun)
		heal func(lr *testLoopRun)
		want fakeLoopSaveWant
	}{
		{name: "nothing between"},
		{"the analysis fails",
			func(lr *testLoopRun) { lr.an.failWith(boom) },
			func(lr *testLoopRun) { lr.an.failWith(nil) },
			fakeLoopSaveWant{failed: true}},
		{"the save fails",
			func(lr *testLoopRun) { lr.st.setSaveErr(boom) },
			func(lr *testLoopRun) { lr.st.setSaveErr(nil) },
			fakeLoopSaveWant{err: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lr, w, rs := testLoopStartReads(t, testLoopX())
			first := testRebuildRead(t, "prod/t/x", nil, "a")
			lr.publish(t, w, first, 1)
			lr.propagate()
			testLoopNext(t, lr)
			rs.setMissing(first.Digest)

			if tt.fail != nil {
				tt.fail(lr)
				lr.publish(t, w, testRebuildRead(t, "prod/t/x", nil, "b"), 2)
				lr.propagate()
				rec := testLoopNextRecord(t, lr)
				if (rec.err != nil) != tt.want.err || (rec.analysis.Status == model.AnalysisFailed) != tt.want.failed {
					t.Fatalf("record = status %q, err %v; want %+v", rec.analysis.Status, rec.err, tt.want)
				}
				tt.heal(lr)
			}

			lr.publish(t, w, testLoopBroken(t, "prod/t/x", "c"), 3)
			lr.propagate()
			b, rec := testLoopNext(t, lr)
			if ns, ok := b.UsedNamespaces["prod/t/x"]; ok {
				t.Errorf("UsedNamespaces[prod/t/x] = %v, want none: the body of the read that had them is gone", ns)
			}
			testLoopRebuilds(t, lr.h, rs, rec)
		})
	}
}

func TestServiceFallbackAfterASkipReadsTheStoreNow(t *testing.T) {
	h := testServiceSetup(t, testLoopX())
	read := testRebuildRead(t, "prod/t/x", nil, "a")
	testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{read}})
	rs := &fakeLoopReads{ReadStore: h.reads, missing: map[model.Digest]bool{}}
	lr := h.startLoop(t, func(c *inputs.Config) { c.ReadStore = rs })
	w := h.git.nextWatch(t)

	lr.publish(t, w, read, 1)
	lr.propagate()
	testLoopFireUntilLog(t, lr, "baseline unchanged", 1)
	if n := lr.an.callCount(); n != 0 {
		t.Fatalf("Analyze called %d times, want the first Bundle skipped", n)
	}
	rs.setMissing(read.Digest)

	lr.publish(t, w, testLoopBroken(t, "prod/t/x", "c"), 2)
	lr.propagate()
	b, rec := testLoopNext(t, lr)
	if ns, ok := b.UsedNamespaces["prod/t/x"]; ok {
		t.Errorf("UsedNamespaces[prod/t/x] = %v, want none: the body of the read that had them is gone", ns)
	}
	testLoopRebuilds(t, h, rs, rec)
}
