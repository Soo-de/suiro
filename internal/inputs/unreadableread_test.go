package inputs_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// testLostErrors are what Snapshot says of a lost read.
var testLostErrors = map[string]error{"gone": store.ErrNotFound, "damaged": store.ErrUnreadable}

// testSnapshotDigests are the digests of b's snapshots, in their order.
func testSnapshotDigests(b model.Bundle) []model.Digest {
	var out []model.Digest
	for _, s := range b.Snapshots {
		out = append(out, s.Digest)
	}
	return out
}

func TestReadsStartUnreadableRead(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod")))
	a, b := fakeSnapshot(t, "prod/t/a", "a"), fakeSnapshot(t, "prod/t/b", "b")
	h.store.preload(t, a, b)
	h.store.damage(a.Digest, store.ErrUnreadable)
	h.open(t)

	if got := h.source(t, "prod", "prod/t/a").Digest; got != "" {
		t.Errorf("Digest of the unreadable read = %q, want none", got)
	}
	if got := h.source(t, "prod", "prod/t/b").Digest; got != b.Digest {
		t.Errorf("Digest of the other read = %q, want %q", got, b.Digest)
	}
	h.wantProblems(t, "prod", "prod/t/a", model.ReasonSourceUnread)
	logged := h.logs.named("stored read cannot be used")
	if len(logged) != 1 || logged[0].level != slog.LevelWarn || logged[0].attrs["source"] != "prod/t/a" {
		t.Errorf("records = %v, want one Warn naming prod/t/a", logged)
	}
}

// A held read that a run finds lost costs its source that run, and the next
// status that announces it saves it again.
func TestServiceRunWithALostRead(t *testing.T) {
	for name, lost := range testLostErrors {
		t.Run(name, func(t *testing.T) {
			lr, w := testLoopStart(t, testLoopTwoSources())
			a, b := fakeSnapshot(t, "prod/t/a", "x"), fakeSnapshot(t, "prod/t/b", "x")
			lr.publish(t, w, a, 1)
			lr.publish(t, w, b, 1)
			// With the read held, this would be source-stale.
			w.emit(t, fakeError("prod/t/a", model.SourceReadError, model.ReasonSourcePathMissing, "path missing",
				fakeTarget(a.Digest, 1)))
			lr.propagate()
			lr.h.reads.damage(a.Digest, lost)

			got := lr.untilAnalysis(t)
			saved := lr.awaitSave(t)
			if saved.err != nil {
				t.Fatalf("SaveAnalysis: %v", saved.err)
			}
			if d := testSnapshotDigests(got); !slices.Equal(d, []model.Digest{b.Digest}) {
				t.Errorf("snapshot digests = %v, want only %s", d, b.Digest)
			}
			if r := testLoopReasons(got, "prod/t/a"); !slices.Equal(r, []model.ReasonCode{model.ReasonSourceUnread}) {
				t.Errorf("problems of prod/t/a = %v, want only source-unread", r)
			}
			if n := len(lr.logs.named("baseline postponed")); n != 0 {
				t.Errorf("run postponed %d times, want none", n)
			}
			lr.quiesce(t)

			fetched := len(lr.h.git.getCalls())
			lr.publish(t, w, a, 1)
			if n := len(lr.h.git.getCalls()); n != fetched+1 {
				t.Fatalf("GetSnapshot called %d times after the next status, want %d", n, fetched+1)
			}
			if n := len(lr.h.reads.saveCalls()); n != 3 {
				t.Errorf("SaveRead called %d times, want 3", n)
			}
			got = lr.untilAnalysis(t)
			lr.awaitSave(t)
			if d := testSnapshotDigests(got); !slices.Equal(d, []model.Digest{a.Digest, b.Digest}) {
				t.Errorf("snapshot digests = %v, want both reads again", d)
			}

			lr.publish(t, w, a, 1)
			if n := len(lr.h.git.getCalls()); n != fetched+1 {
				t.Errorf("GetSnapshot called %d times for a held read, want %d", n, fetched+1)
			}
		})
	}
}

// testLoopFireUntilHeld fires QuietPeriod waits until a run is held in a
// Snapshot, as holdSnapshot's entered tells.
func testLoopFireUntilHeld(t *testing.T, lr *testLoopRun, entered <-chan struct{}) {
	t.Helper()
	deadline := time.After(fakeDeadline)
	for {
		select {
		case <-entered:
			return
		case tm := <-lr.h.clock.pending(inputs.QuietPeriod):
			tm.fire()
		case <-deadline:
			t.Fatal("no run asked for the held read")
		}
	}
}

func TestServiceRegistrationDuringARunWithAnUnreadableRead(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	a := fakeSnapshot(t, "prod/t/a", "x")
	// Its egress is allowed, so there are verdicts to lose.
	b := testRebuildRead(t, "prod/t/b", nil, "b", "c")
	lr.publish(t, w, a, 1)
	lr.publish(t, w, b, 1)
	lr.propagate()
	lr.h.reads.damage(a.Digest, store.ErrUnreadable)
	entered, release := lr.h.reads.holdSnapshot(t, a.Digest)
	testLoopFireUntilHeld(t, lr, entered)
	testLoopReloadFrom(t, lr, lr.h.clock.next(t, fakeReload),
		testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod"), fakeApp("c", "prod")))
	release()

	saved := lr.awaitSave(t)
	if saved.err != nil {
		t.Fatalf("SaveAnalysis: %v", saved.err)
	}
	got := lr.an.calls()[0]
	if r := testLoopReasons(got, "prod/t/c"); len(r) != 0 {
		t.Errorf("problems of prod/t/c, which the run does not list = %v", r)
	}
	page, err := lr.st.Analyses(context.Background(), store.AnalysisFilter{Environment: "prod"}, 0, 1)
	if err != nil {
		t.Fatalf("Analyses: %v", err)
	}
	if rec := page.Records[0]; rec.Allow == 0 {
		t.Errorf("analysis = %+v, want the allowed paths of prod/t/b", rec)
	}
}

func TestServiceNewReadDuringARunWithAnUnreadableRead(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	a, b := fakeSnapshot(t, "prod/t/a", "x"), fakeSnapshot(t, "prod/t/b", "x")
	next := fakeSnapshot(t, "prod/t/a", "z")
	lr.publish(t, w, a, 1)
	lr.publish(t, w, b, 1)
	lr.propagate()
	lr.h.reads.damage(a.Digest, store.ErrUnreadable)
	entered, release := lr.h.reads.holdSnapshot(t, a.Digest)
	testLoopFireUntilHeld(t, lr, entered)
	lr.publish(t, w, next, 2)
	w.emit(t, fakeError("prod/t/a", model.SourceReadError, model.ReasonSourcePathMissing, "path missing",
		fakeTarget(next.Digest, 2)))
	release()

	lr.awaitSave(t)
	got := lr.an.calls()[0]
	if r := testLoopReasons(got, "prod/t/a"); !slices.Equal(r, []model.ReasonCode{model.ReasonSourceUnread}) {
		t.Errorf("problems of prod/t/a = %v, want only source-unread", r)
	}
	// The lost read was not the held one any more.
	got = lr.untilAnalysis(t)
	lr.awaitSave(t)
	if d := testSnapshotDigests(got); !slices.Equal(d, []model.Digest{next.Digest, b.Digest}) {
		t.Errorf("snapshot digests = %v, want the new read and b's", d)
	}
}

func TestServiceRunWithAReadThatStaysUnreadable(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	a, b := fakeSnapshot(t, "prod/t/a", "x"), fakeSnapshot(t, "prod/t/b", "x")
	lr.h.reads.setAfterSave(func() { lr.h.reads.damage(a.Digest, store.ErrUnreadable) })
	lr.publish(t, w, a, 1)
	lr.publish(t, w, b, 1)
	lr.firstBaseline(t)
	lr.quiesce(t)

	// Each status saves it again, and it stays unreadable.
	for i := range 3 {
		lr.publish(t, w, a, 1)
		if tm := testLoopFireUntilLog(t, lr, "baseline unchanged", i+1); tm != nil {
			tm.fire()
		}
	}
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times, want 1", n)
	}
	lr.publish(t, w, fakeSnapshot(t, "prod/t/b", "z"), 2)
	lr.propagate()
	got := lr.untilAnalysis(t)
	if rec := lr.awaitSave(t); rec.err != nil {
		t.Fatalf("SaveAnalysis: %v", rec.err)
	}
	if len(got.Snapshots) != 1 || got.Snapshots[0].Key.Source != "prod/t/b" {
		t.Errorf("Snapshots = %v, want only prod/t/b's", got.Snapshots)
	}
	if n := len(lr.logs.named("baseline postponed")); n != 0 {
		t.Errorf("run postponed %d times, want none", n)
	}
}

// Only what is said of the read as held goes with it.
func TestServiceRunWithALostReadKeepsTheRejectedOne(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	a := fakeSnapshot(t, "prod/t/a", "x", model.Problem{Reason: "zz-future-code", Subject: "x"})
	rejected := fakeSnapshot(t, "prod/t/a", "z")
	rejected.Digest = fakeSnapshot(t, "prod/t/a", "w").Digest
	lr.publish(t, w, a, 1)
	lr.publish(t, w, fakeSnapshot(t, "prod/t/b", "x"), 1)
	lr.publish(t, w, rejected, 2)
	w.emit(t, fakeError("prod/t/a", model.SourceReadError, model.ReasonSourcePathMissing, "path missing",
		fakeTarget(rejected.Digest, 2)))
	lr.propagate()
	lr.h.reads.damage(a.Digest, store.ErrUnreadable)

	got := lr.untilAnalysis(t)
	lr.awaitSave(t)
	want := []model.ReasonCode{model.ReasonDigestMismatch, model.ReasonSourceUnread}
	if r := testLoopReasons(got, "prod/t/a"); !slices.Equal(r, want) {
		t.Errorf("problems of prod/t/a = %v, want %v", r, want)
	}
}

func TestRebuildDropsAnUnreadableHeldRead(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	a, b := fakeSnapshot(t, "prod/t/a", "x"), fakeSnapshot(t, "prod/t/b", "x")
	lr.publish(t, w, a, 1)
	lr.publish(t, w, b, 1)
	stored := lr.firstBaseline(t)
	lr.quiesce(t)
	lr.h.reads.damage(a.Digest, store.ErrUnreadable)

	_, err := lr.svc.Rebuild(context.Background(), stored)
	if !errors.Is(err, inputs.ErrNotRebuildable) || !errors.Is(err, store.ErrUnreadable) {
		t.Fatalf("Rebuild = %v, want ErrNotRebuildable and ErrUnreadable", err)
	}
	fetched := len(lr.h.git.getCalls())
	lr.publish(t, w, a, 1)
	if n := len(lr.h.git.getCalls()); n != fetched+1 {
		t.Fatalf("GetSnapshot called %d times after the next status, want %d", n, fetched+1)
	}
	if _, err := lr.svc.Rebuild(context.Background(), stored); err != nil {
		t.Errorf("Rebuild after the read was saved again: %v", err)
	}
}

func TestRebuildOfAnOldUnreadableReadKeepsTheHeldOne(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	old, b := fakeSnapshot(t, "prod/t/a", "x"), fakeSnapshot(t, "prod/t/b", "x")
	lr.publish(t, w, old, 1)
	lr.publish(t, w, b, 1)
	stored := lr.firstBaseline(t)
	lr.quiesce(t)
	held := fakeSnapshot(t, "prod/t/a", "z")
	lr.publish(t, w, held, 2)
	lr.h.reads.damage(old.Digest, store.ErrUnreadable)

	if _, err := lr.svc.Rebuild(context.Background(), stored); !errors.Is(err, inputs.ErrNotRebuildable) {
		t.Fatalf("Rebuild = %v, want ErrNotRebuildable", err)
	}
	view, err := lr.svc.View("prod")
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if got := view.Sources[0].Digest; got != held.Digest {
		t.Errorf("held digest = %q, want %q", got, held.Digest)
	}
}
