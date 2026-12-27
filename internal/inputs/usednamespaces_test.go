package inputs_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// testWantUsed requires that the Bundle and the record saved from it both hold
// want for prod/t/x; no want means no entry.
func testWantUsed(t *testing.T, what string, b model.Bundle, rec fakeLoopSave, want ...string) {
	t.Helper()
	for side, used := range map[string]map[model.SourceID][]string{
		"Bundle": b.UsedNamespaces, "analysis": rec.analysis.UsedNamespaces,
	} {
		got, ok := used["prod/t/x"]
		if len(want) == 0 && ok {
			t.Errorf("%s: %s UsedNamespaces[prod/t/x] = %v, want no entry", what, side, got)
		} else if !slices.Equal(got, want) {
			t.Errorf("%s: %s UsedNamespaces[prod/t/x] = %v, want %v", what, side, got, want)
		}
	}
}

func TestUsedNamespacesFollowTheNewestUsableRead(t *testing.T) {
	lr, w := testLoopStart(t, testLoopX())
	minute := 0
	step := func(what string, s model.Snapshot, want ...string) {
		t.Helper()
		minute++
		lr.publish(t, w, s, minute)
		lr.propagate()
		b, rec := testLoopNext(t, lr)
		testWantUsed(t, what, b, rec, want...)
		testLoopRebuilds(t, lr.h, nil, rec)
	}
	step("two namespaces", testRebuildRead(t, "prod/t/x", nil, "a", "b"), "a", "b")
	step("fewer", testRebuildRead(t, "prod/t/x", nil, "a"), "a")
	step("unusable after fewer", testLoopBroken(t, "prod/t/x", "c"), "a")
	step("none", testRebuildClusterOnly(t))
	step("unusable after none", testLoopBroken(t, "prod/t/x", "d"))
}

func TestUsedNamespacesWhenTheHeldReadIsMissing(t *testing.T) {
	lr, w, rs := testLoopStartReads(t, testLoopX())
	lr.publish(t, w, testRebuildRead(t, "prod/t/x", nil, "a"), 1)
	lr.propagate()
	testLoopNext(t, lr)

	held := testRebuildRead(t, "prod/t/x", nil, "b")
	rs.setMissing(held.Digest)
	lr.publish(t, w, held, 2)
	lr.propagate()
	b, rec := testLoopNext(t, lr)
	if len(b.Snapshots) != 0 || !slices.Contains(testLoopReasons(b, "prod/t/x"), model.ReasonSourceUnread) {
		t.Errorf("snapshots %d, problems %+v, want none and source-unread", len(b.Snapshots), b.Problems)
	}
	testWantUsed(t, "held read missing", b, rec, "a")
	testLoopRebuilds(t, lr.h, rs, rec)
}

func TestUsedNamespacesOfAnOutdatedBeforeThatCannotBeAnalyzedAgain(t *testing.T) {
	h := testRebuildX(t)
	r := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
	// The fingerprint stays that of the current version, so Rebuild refuses it.
	old := testRebuildEdit(t, h, r, func(a *model.Analysis) { a.AlgorithmVersion = 2 }).analysis

	lr := h.startLoop(t)
	w := h.git.nextWatch(t)
	lr.publish(t, w, testLoopBroken(t, "prod/t/x", "c"), 1)
	lr.propagate()
	b, rec := testLoopNext(t, lr)
	if b.Before == nil || b.Before.ID != old.ID ||
		!slices.ContainsFunc(b.Problems, func(p model.Problem) bool { return p.Reason == model.ReasonBeforeOutdated }) {
		t.Errorf("Before = %+v, problems = %+v, want baseline %d and before-outdated", b.Before, b.Problems, old.ID)
	}
	testWantUsed(t, "outdated Before", b, rec, "a", "b")
	testLoopRebuilds(t, h, nil, rec)
}

// A source that one baseline lacked comes back with an unusable read: nothing
// older than the Before is asked.
func TestUsedNamespacesOfASourceAbsentFromOneBaseline(t *testing.T) {
	both := testRegistrations([]string{"prod"}, fakeApp("x", "prod"), fakeApp("y", "prod"))
	onlyY := testRegistrations([]string{"prod"}, fakeApp("y", "prod"))
	h := testServiceSetup(t, both)
	// run is one baseline of a service started over yaml.
	run := func(yaml string, minute int, snaps ...model.Snapshot) (model.Bundle, fakeLoopSave) {
		t.Helper()
		h.yaml = yaml
		fakeWriteRegistrations(t, h.path, yaml)
		h.clock = &fakeClock{}
		h.cfg.Clock = h.clock
		lr := h.startLoop(t)
		w := h.git.nextWatch(t)
		for _, s := range snaps {
			lr.publish(t, w, s, minute)
		}
		lr.propagate()
		b, rec := testLoopNext(t, lr)
		lr.stop(t)
		return b, rec
	}
	b, rec := run(both, 1, testRebuildRead(t, "prod/t/x", nil, "a", "b"), testRebuildRead(t, "prod/t/y", nil, "y1"))
	testWantUsed(t, "first", b, rec, "a", "b")
	b, without := run(onlyY, 2, testRebuildRead(t, "prod/t/y", nil, "y2"))
	testWantUsed(t, "removed", b, without)
	b, rec = run(both, 3, testLoopBroken(t, "prod/t/x", "c"), testRebuildRead(t, "prod/t/y", nil, "y3"))
	if b.Before == nil || b.Before.ID != without.id {
		t.Fatalf("Before = %+v, want baseline %d", b.Before, without.id)
	}
	testWantUsed(t, "back", b, rec)
}

func TestRebuildRefusesAlteredUsedNamespaces(t *testing.T) {
	h := testServiceSetup(t, testRegistrations([]string{"prod"}, fakeApp("x", "prod"), fakeApp("y", "prod")))
	y := testRebuildRead(t, "prod/t/y", nil, "ya")
	first := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b"), y}})
	r := testRebuildStore(t, h, testRebuildCase{
		snaps: []model.Snapshot{testRebuildBroken(t), y}, before: &first.analysis,
		used: map[model.SourceID][]string{"prod/t/x": {"a", "b"}},
	})
	want := map[model.SourceID][]string{"prod/t/x": {"a", "b"}, "prod/t/y": {"ya"}}
	if !maps.EqualFunc(r.analysis.UsedNamespaces, want, slices.Equal[[]string]) {
		t.Fatalf("stored UsedNamespaces = %v, want %v", r.analysis.UsedNamespaces, want)
	}
	svc := h.open(t)
	testRebuildSame(t, testRebuildOK(t, h, svc, r.analysis), r)

	type used = map[model.SourceID][]string
	tests := []struct {
		name    string
		edit    func(used)
		refused bool
	}{
		{"added to a source without a usable read", func(u used) { u["prod/t/x"] = []string{"a", "b", "zz"} }, true},
		{"added to a source with a usable read", func(u used) { u["prod/t/y"] = []string{"ya", "zz"} }, true},
		{"removed without a usable read", func(u used) { u["prod/t/x"] = []string{"a"} }, true},
		{"replaced without a usable read", func(u used) { u["prod/t/x"] = []string{"a", "zz"} }, true},
		{"entry removed without a usable read", func(u used) { delete(u, "prod/t/x") }, true},
		{"removed with a usable read", func(u used) { delete(u, "prod/t/y") }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := r.analysis
			a.UsedNamespaces = maps.Clone(a.UsedNamespaces)
			tt.edit(a.UsedNamespaces)
			if !tt.refused {
				testRebuildOK(t, h, svc, a)
				return
			}
			if err := testRebuildRefused(t, svc, a); !errors.Is(err, inputs.ErrNotRebuildable) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

// testNoAnalyses fails every read of an analysis.
type testNoAnalyses struct{ store.AnalysisStore }

var errTestNoAnalyses = errors.New("no analysis can be read")

func (testNoAnalyses) Analysis(context.Context, model.AnalysisID) (model.Analysis, error) {
	return model.Analysis{}, errTestNoAnalyses
}

func (testNoAnalyses) LatestBaseline(context.Context, string) (model.Analysis, error) {
	return model.Analysis{}, errTestNoAnalyses
}

func (testNoAnalyses) LatestBaselineAttempt(context.Context, string) (model.Analysis, error) {
	return model.Analysis{}, errTestNoAnalyses
}

func (testNoAnalyses) Paths(context.Context, model.AnalysisID, store.PathFilter, store.Page) (store.PathPage, error) {
	return store.PathPage{}, errTestNoAnalyses
}

func (testNoAnalyses) PathSet(context.Context, model.AnalysisID) (model.PathSet, error) {
	return model.PathSet{}, errTestNoAnalyses
}

func TestRebuildNeedsNoOtherAnalysis(t *testing.T) {
	h := testRebuildX(t)
	links := testRebuildLinks(t, h, 3)
	svc := h.open(t, func(c *inputs.Config) { c.AnalysisStore = testNoAnalyses{h.analyses} })
	last := links[2]
	testRebuildSame(t, testRebuildOK(t, h, svc, last.analysis), last)
}

// A stored read of an older contract version is read again under this one,
// without a new commit: the digest is the same, and it is recorded.
func TestReadsSameDigestOfANewContractVersion(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	current := fakeSnapshot(t, "prod/t/a", "a")
	old := current
	old.ContractVersion = model.ContractVersion - 1
	old = fakeRehash(t, old)
	if old.Digest != current.Digest {
		t.Fatalf("setup: the digests differ: %s, %s", old.Digest, current.Digest)
	}
	h.store.preload(t, old)

	w := h.start(t)
	if got := h.source(t, "prod", "prod/t/a").Digest; got != "" {
		t.Fatalf("Digest = %q before the source was read again, want none", got)
	}
	h.git.serve(current)
	w.emit(t, testReadsAnnounce(current.Digest, 1))
	testReadsFetches(t, h, 1)
	testReadsKept(t, h, current.Digest)
	h.stop(t)

	// The record now is of this version, so a restart holds it.
	h.open(t)
	if got := h.source(t, "prod", "prod/t/a").Digest; got != current.Digest {
		t.Errorf("after a restart: Digest = %q, want %q", got, current.Digest)
	}
	h.wantProblems(t, "prod", "prod/t/a")
}
