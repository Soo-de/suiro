package inputs_test

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// walkViaOutdated stores a baseline of prod/t/x with Base 0 whose only link back
// is a before-outdated problem naming subject.
func walkViaOutdated(t *testing.T, h *testServiceHarness, subject string) testRebuilt {
	t.Helper()
	out := testRebuildStore(t, h, testRebuildCase{
		snaps: []model.Snapshot{testRebuildBroken(t)},
		problems: []model.Problem{{
			Reason: model.ReasonBeforeOutdated, Subject: subject, Message: "before could not be analyzed again",
		}},
	})
	if out.analysis.Base != 0 {
		t.Fatalf("Base = %d, want 0", out.analysis.Base)
	}
	return out
}

func walkID(a testutil.Listed) string { return strconv.FormatInt(int64(a.ID), 10) }

// walkViaBase stores a baseline of prod/t/x compared with prev.
func walkViaBase(t *testing.T, h *testServiceHarness, prev testRebuilt) testRebuilt {
	t.Helper()
	out := testRebuildStore(t, h, testRebuildCase{
		snaps: []model.Snapshot{testRebuildBroken(t)}, before: &prev.analysis,
		used: map[model.SourceID][]string{"prod/t/x": {"a", "b"}},
	})
	if out.analysis.Base != prev.analysis.ID {
		t.Fatalf("Base = %d, want %d", out.analysis.Base, prev.analysis.ID)
	}
	return out
}

// walkChain seeds n analyses of prod/t/x: the first reads namespaces a and b, the
// rest are unusable and link back alternately by Base and by a
// before-outdated problem; outdatedFirst makes the oldest link the outdated
// one. The last one stored is the newest baseline.
func walkChain(t *testing.T, h *testServiceHarness, n int, outdatedFirst bool) {
	t.Helper()
	prev := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
	for i := 1; i < n; i++ {
		if (i%2 == 1) == outdatedFirst {
			prev = walkViaOutdated(t, h, walkID(prev.analysis))
		} else {
			prev = walkViaBase(t, h, prev)
		}
	}
}

// walkRunLoop runs one baseline with prod/t/x unusable on top of the seeded store
// and requires that Rebuild of the saved baseline agrees with it. what names
// the seeded case in a failure.
func walkRunLoop(t *testing.T, h *testServiceHarness, what string) model.Bundle {
	t.Helper()
	lr := h.startLoop(t)
	w := h.git.nextWatch(t)
	lr.publish(t, w, testLoopBroken(t, "prod/t/x", "e"), 5)
	lr.propagate()
	b := walkUntilAnalysis(t, lr, what)
	rec := lr.awaitSave(t)
	if rec.err != nil {
		t.Fatalf("%s: SaveAnalysis: %v", what, rec.err)
	}
	lr.quiesce(t)
	testLoopRebuilds(t, h, nil, rec)
	return b
}

// walkUntilAnalysis is untilAnalysis with one deadline over all the waits: a
// run that is postponed every time asks for a new wait for ever.
func walkUntilAnalysis(t *testing.T, lr *testLoopRun, what string) model.Bundle {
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
			t.Fatalf("%s: no Analyze call, so no new baseline, within %s; last logs: %v",
				what, fakeDeadline, logs[max(0, len(logs)-3):])
		}
	}
}

func walkWantNamespaces(t *testing.T, b model.Bundle, want []string) {
	t.Helper()
	got, ok := b.UsedNamespaces["prod/t/x"]
	if want == nil {
		if ok {
			t.Errorf("UsedNamespaces[prod/t/x] = %v, want none", got)
		}
		return
	}
	if !slices.Equal(got, want) {
		t.Errorf("UsedNamespaces[prod/t/x] = %v, want %v", got, want)
	}
}

func TestWalkFollowsBeforeOutdatedFromTheBeforeInTheLoop(t *testing.T) {
	h := testServiceSetup(t, testLoopX())
	a1 := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
	walkViaOutdated(t, h, walkID(a1.analysis))
	walkWantNamespaces(t, walkRunLoop(t, h, "before-outdated chain"), []string{"a", "b"})
}

func TestWalkRebuildOfABaselineSavedAfterBeforeOutdated(t *testing.T) {
	h := testServiceSetup(t, testLoopX())
	a1 := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
	o := walkViaOutdated(t, h, walkID(a1.analysis))
	saved := testRebuildStore(t, h, testRebuildCase{
		snaps: []model.Snapshot{testRebuildBroken(t)}, before: &o.analysis,
		used: map[model.SourceID][]string{"prod/t/x": {"a", "b"}},
	})
	svc := h.open(t)
	got := testRebuildOK(t, h, svc, saved.analysis)
	walkWantNamespaces(t, got, []string{"a", "b"})
}

func TestWalkFollowsBeforeOutdatedAtALaterHop(t *testing.T) {
	h := testServiceSetup(t, testLoopX())
	a1 := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
	o := walkViaOutdated(t, h, walkID(a1.analysis))
	walkViaBase(t, h, o)
	walkWantNamespaces(t, walkRunLoop(t, h, "before-outdated chain"), []string{"a", "b"})
}

func TestWalkHopLimitCountsBothLinks(t *testing.T) {
	tests := []struct {
		name          string
		n             int
		outdatedFirst bool
		want          []string
	}{
		{"16th analysis, outdated link first", 16, true, []string{"a", "b"}},
		{"16th analysis, base link first", 16, false, []string{"a", "b"}},
		{"17th analysis, outdated link first", 17, true, nil},
		{"17th analysis, base link first", 17, false, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := testServiceSetup(t, testLoopX())
			walkChain(t, h, tt.n, tt.outdatedFirst)
			walkWantNamespaces(t, walkRunLoop(t, h, tt.name), tt.want)
		})
	}
}

func TestWalkEndsQuietlyAtABadBeforeOutdatedSubject(t *testing.T) {
	for _, subject := range []string{"9999", "not-a-number", "", "-3", "1.5"} {
		t.Run("subject "+strconv.Quote(subject), func(t *testing.T) {
			h := testServiceSetup(t, testLoopX())
			testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
			walkViaOutdated(t, h, subject)
			walkWantNamespaces(t, walkRunLoop(t, h, "before-outdated subject "+strconv.Quote(subject)), nil)
		})
	}
}
