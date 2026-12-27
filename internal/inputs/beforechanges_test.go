package inputs_test

import (
	"context"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/testutil"
)

// A previous result whose changes include sources it has no paths of is
// compared with whole: its changes come back too, and the next result is the
// one a direct comparison gives.
func TestServiceBeforeCarriesChangesOfGoneSources(t *testing.T) {
	r := testBeforeFirst(t)

	// The second application now declares other workloads, so those of the
	// first baseline are gone.
	r.lr.publish(t, r.w, testRebuildRead(t, "prod/t/b", nil, "c"), 2)
	r.lr.propagate()
	r.lr.untilAnalysis(t)
	second := r.lr.awaitSave(t)
	if second.err != nil {
		t.Fatalf("SaveAnalysis: %v", second.err)
	}
	r.lr.quiesce(t)

	res, err := r.inner.Analysis(context.Background(), second.id)
	if err != nil {
		t.Fatal(err)
	}
	previous := testutil.List(t, res)
	set, err := r.inner.PathSet(context.Background(), second.id)
	if err != nil {
		t.Fatal(err)
	}
	previous.Paths, previous.Changes, err = pathset.Unpack(set)
	if err != nil {
		t.Fatal(err)
	}
	if g, w := testBeforeJSON(t, previous.Changes), testBeforeJSON(t, testutil.List(t, second.analysis).Changes); g != w {
		t.Fatalf("stored changes:\ngot  %s\nwant %s", g, w)
	}
	gone := slices.ContainsFunc(previous.Changes, func(c model.Change) bool {
		return !slices.ContainsFunc(previous.Paths, func(p model.Path) bool { return p.Key.Source == c.Key.Source })
	})
	if !gone {
		t.Fatal("no change of a source that is gone; the test proves nothing")
	}

	r.change(t)
	b := r.lr.untilAnalysis(t)
	third := r.lr.awaitSave(t)
	if third.err != nil {
		t.Fatalf("SaveAnalysis: %v", third.err)
	}
	if b.Before == nil || b.Before.ID != second.id {
		t.Fatalf("Before = %+v, want baseline %d", b.Before, second.id)
	}
	passed := testutil.List(t, *b.Before)
	for name, pair := range map[string][2]any{
		"paths": {passed.Paths, previous.Paths}, "changes": {passed.Changes, previous.Changes},
	} {
		if g, w := testBeforeJSON(t, pair[0]), testBeforeJSON(t, pair[1]); g != w {
			t.Errorf("Before %s:\ngot  %s\nwant %s", name, g, w)
		}
	}

	whole := previous.ToModel(t)
	b.Before = &whole
	res, err = r.lr.h.analyzer.Analyze(context.Background(), b)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	want, got := testutil.List(t, res), testutil.List(t, third.analysis)
	for name, pair := range map[string][2]any{
		"paths": {got.Paths, want.Paths}, "changes": {got.Changes, want.Changes},
		"findings": {got.Findings, want.Findings}, "problems": {got.Problems, want.Problems},
	} {
		if g, w := testBeforeJSON(t, pair[0]), testBeforeJSON(t, pair[1]); g != w {
			t.Errorf("%s:\ngot  %s\nwant %s", name, g, w)
		}
	}
}
