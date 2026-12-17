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

// testLoopFireUntilCall fires tms, then every further QuietPeriod wait the
// workers ask for, until an Analyze call starts, and returns its Bundle.
func testLoopFireUntilCall(t *testing.T, lr *testLoopRun, tms ...*fakeTimer) model.Bundle {
	t.Helper()
	for _, tm := range tms {
		tm.fire()
	}
	for {
		select {
		case <-lr.an.entered:
			calls := lr.an.calls()
			return calls[len(calls)-1]
		case tm := <-lr.h.clock.pending(inputs.QuietPeriod):
			tm.fire()
		case <-time.After(fakeDeadline):
			t.Fatal("no Analyze call and no further QuietPeriod wait")
		}
	}
}

// testLoopCount counts the waits of d the clock was asked for.
func testLoopCount(lr *testLoopRun, d time.Duration) int {
	n := 0
	for _, got := range lr.h.clock.durations() {
		if got == d {
			n++
		}
	}
	return n
}

// testLoopReload replaces the registrations folder and lets one reload round
// run.
func testLoopReload(t *testing.T, lr *testLoopRun, yaml string) {
	t.Helper()
	testLoopReloadFrom(t, lr, lr.h.clock.next(t, fakeReload), yaml)
}

// testLoopReloadFrom fires the reload wait tm after replacing the file, and
// returns the next reload wait, which shows the round is over.
func testLoopReloadFrom(t *testing.T, lr *testLoopRun, tm *fakeTimer, yaml string) *fakeTimer {
	t.Helper()
	fakeWriteRegistrations(t, lr.h.path, yaml)
	tm.fire()
	return lr.h.clock.next(t, fakeReload)
}

func TestServiceFirstBaselineWaitPerEnvironment(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoEnvironments())
	lr.h.clock.next(t, inputs.FirstBaselineWait)
	lr.h.clock.next(t, inputs.FirstBaselineWait)

	// With no status from any source, a change must not start a baseline.
	lr.nudge(t, w, "prod/t/a", 0).fire()
	// The second wait shows the first one was handled.
	lr.nudge(t, w, "prod/t/a", 1)
	if n := lr.an.callCount(); n != 0 {
		t.Errorf("Analyze called %d times before any source connected", n)
	}
	if n := testLoopCount(lr, inputs.FirstBaselineWait); n != 2 {
		t.Errorf("FirstBaselineWait requested %d times, want once per environment (2)", n)
	}
	lr.stop(t)
	if n := lr.an.callCount(); n != 0 {
		t.Errorf("Analyze called %d times", n)
	}
}

func TestServiceTriggerQuietWaitThenOneAnalyze(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")

	saved := lr.firstBaseline(t)
	lr.quiesce(t)
	lr.stop(t)

	if testLoopCount(lr, inputs.QuietPeriod) == 0 {
		t.Errorf("no QuietPeriod wait was requested")
	}
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times, want 1", n)
	}
	if n := len(lr.st.saves()); n != 1 {
		t.Errorf("SaveAnalysis called %d times, want 1", n)
	}
	latest, err := lr.h.analyses.LatestBaseline(context.Background(), "prod")
	if err != nil {
		t.Fatalf("LatestBaseline: %v", err)
	}
	if latest.ID != saved.ID || latest.Environment != "prod" || latest.Kind != model.AnalysisBaseline {
		t.Errorf("LatestBaseline = %d (%s, %s), want the saved analysis %d", latest.ID, latest.Environment, latest.Kind, saved.ID)
	}
}

func TestServiceTriggerChangeWhileQuietWaitPending(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.firstBaseline(t)
	lr.quiesce(t)

	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "ns-y"), 2)
	first := lr.h.clock.next(t, inputs.QuietPeriod)
	lr.publish(t, w, fakeSnapshot(t, "prod/t/b", "ns-y"), 2)
	lr.propagate()

	first.fire()
	second := lr.h.clock.next(t, inputs.QuietPeriod)
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times after the first wait fired, want still 1", n)
	}
	second.fire()
	lr.an.awaitCall(t)
	lr.awaitSave(t)
	lr.quiesce(t)
	lr.stop(t)
	if n := lr.an.callCount(); n != 2 {
		t.Errorf("Analyze called %d times, want 2", n)
	}
}

func TestServiceFirstBaselineWaitsForConnectingSources(t *testing.T) {
	for _, tt := range []struct {
		name string
		b    *model.SourceStatus
	}{
		{"no status", nil},
		{"state connecting", &model.SourceStatus{Source: "prod/t/b", State: model.SourceConnecting}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lr, w := testLoopStart(t, testLoopTwoSources())
			fbw := lr.h.clock.next(t, inputs.FirstBaselineWait)
			if tt.b != nil {
				w.emit(t, *tt.b)
			}
			lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "x"), 1)
			quiet := lr.h.clock.next(t, inputs.QuietPeriod)
			lr.propagate()

			quiet.fire()
			// The nudge asks for a wait only once the fired one was handled.
			second := lr.nudge(t, w, "prod/t/b", 0)
			if n := lr.an.callCount(); n != 0 {
				t.Fatalf("Analyze called %d times while prod/t/b is still connecting", n)
			}
			if got := lr.logs.named("first baseline runs with sources still connecting"); len(got) != 0 {
				t.Errorf("logged %v before FirstBaselineWait fired", got)
			}

			fbw.fire()
			b := testLoopFireUntilCall(t, lr, second)
			if got := testLoopReasons(b, "prod/t/b"); !slices.Contains(got, model.ReasonSourceUnread) {
				t.Errorf("Bundle problems of prod/t/b = %v, want source-unread", got)
			}
			got := fakeAwaitLog(t, lr.logs, "first baseline runs with sources still connecting", 1)
			if got[0].level != slog.LevelInfo || got[0].attrs["environment"] != "prod" {
				t.Errorf("record = %v, want an Info naming prod", got[0])
			}
		})
	}
}

func TestServiceFirstBaselineErrorStatesDoNotHold(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status model.SourceStatus
	}{
		{"access-error", fakeError("prod/t/b", model.SourceAccessError, model.ReasonAccessDenied, "denied")},
		{"read-error", fakeError("prod/t/b", model.SourceReadError, model.ReasonSourcePathMissing, "path missing")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lr, w := testLoopStart(t, testLoopTwoSources())
			lr.h.clock.next(t, inputs.FirstBaselineWait)
			w.emit(t, tt.status)
			lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "x"), 1)

			b := lr.untilAnalysis(t)
			if b.Environment != "prod" {
				t.Errorf("Bundle environment = %q", b.Environment)
			}
			if got := lr.logs.named("first baseline runs with sources still connecting"); len(got) != 0 {
				t.Errorf("logged %v, but no source was connecting", got)
			}
		})
	}
}

func TestServiceTriggerAddedSourceDoesNotHoldLaterBaselines(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.firstBaseline(t)
	lr.quiesce(t)

	testLoopReload(t, lr, testRegistrations([]string{"prod"},
		fakeApp("a", "prod"), fakeApp("b", "prod"), fakeApp("c", "prod")))
	lr.h.git.nextWatch(t)

	// FirstBaselineWait is never fired: the worker has run before.
	b := lr.untilAnalysis(t)
	if got := testLoopReasons(b, "prod/t/c"); !slices.Contains(got, model.ReasonSourceUnread) {
		t.Errorf("Bundle problems of prod/t/c = %v, want source-unread", got)
	}
	lr.awaitSave(t)
	lr.stop(t)
	if n := lr.an.callCount(); n != 2 {
		t.Errorf("Analyze called %d times, want 2", n)
	}
}

func TestServiceOneAtATimeChangeDuringRun(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	release := lr.an.blockUntilReleased()
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")

	testLoopFireUntilCall(t, lr, lr.h.clock.next(t, inputs.QuietPeriod))
	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "ns-y"), 2)
	lr.propagate()
	release()

	lr.awaitSave(t)
	lr.untilAnalysis(t)
	lr.awaitSave(t)
	lr.quiesce(t)
	lr.stop(t)

	if n := lr.an.callCount(); n != 2 {
		t.Errorf("Analyze called %d times, want 2", n)
	}
	if n := lr.an.mostInFlight(); n != 1 {
		t.Errorf("%d Analyze calls in flight at once, want 1", n)
	}
}

func TestServiceOneAtATimeTwoEnvironments(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoEnvironments())
	release := lr.an.blockUntilReleased()
	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "x"), 1)
	lr.publish(t, w, fakeSnapshot(t, "dev/t/b", "x"), 1)

	// Quiet waits queue by duration, so they are fired in creation order, as
	// many as the workers ask for, until the first Analyze has started.
	lr.untilAnalysis(t)
	fakeNever(t, lr.an.entered, "second Analyze call while the first one runs")
	release()

	// The second environment's waits may be fired already or still pending.
	for lr.an.callCount() < 2 {
		select {
		case <-lr.an.entered:
		case tm := <-lr.h.clock.pending(inputs.QuietPeriod):
			tm.fire()
		case <-time.After(fakeDeadline):
			t.Fatal("timed out waiting for the second Analyze call")
		}
	}
	lr.awaitSave(t)
	lr.awaitSave(t)
	lr.stop(t)
	if n := lr.an.mostInFlight(); n != 1 {
		t.Errorf("%d Analyze calls in flight at once, want 1", n)
	}
	envs := map[string]bool{}
	for _, b := range lr.an.calls() {
		envs[b.Environment] = true
	}
	if !envs["prod"] || !envs["dev"] {
		t.Errorf("analyzed environments = %v, want prod and dev", envs)
	}
}

func TestServiceTriggerAnalyzeHasADeadline(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.firstBaseline(t)
	lr.stop(t)
	got := lr.an.hadDeadline()
	if len(got) != 1 || !got[0] {
		t.Errorf("Analyze ctx had a deadline = %v, want [true]", got)
	}
}

func TestServiceRunCancelDuringAnalyze(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.an.blockUntilReleased()
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.untilAnalysis(t)

	lr.stop(t)
	if got := lr.st.saves(); len(got) != 0 {
		t.Errorf("SaveAnalysis called after cancel: %+v", got)
	}
	if n := lr.h.analyses.saved(); n != 0 {
		t.Errorf("%d analyses saved, want none", n)
	}
}

func TestServiceRunCancelDuringWaits(t *testing.T) {
	lr, _ := testLoopStart(t, testLoopTwoEnvironments())
	lr.h.clock.next(t, inputs.FirstBaselineWait)
	lr.h.clock.next(t, inputs.FirstBaselineWait)
	lr.stop(t)
	if n := lr.an.callCount(); n != 0 {
		t.Errorf("Analyze called %d times", n)
	}
}

func TestServiceRunTwice(t *testing.T) {
	lr, _ := testLoopStart(t, testLoopTwoSources())
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	errc := make(chan error, 1)
	go func() { errc <- lr.svc.Run(ctx) }()
	err := fakeAwait(t, errc, "the second Run to return")
	if err == nil || err.Error() != "inputs: Service.Run called twice" {
		t.Errorf("second Run = %v, want %q", err, "inputs: Service.Run called twice")
	}

	lr.stop(t)
	go func() { errc <- lr.svc.Run(ctx) }()
	err = fakeAwait(t, errc, "the Run after the first returned")
	if err == nil || err.Error() != "inputs: Service.Run called twice" {
		t.Errorf("Run after the first returned = %v, want %q", err, "inputs: Service.Run called twice")
	}
}

func TestServiceEnvironmentChangeRemoved(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoEnvironments())
	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "x"), 1)
	lr.publish(t, w, fakeSnapshot(t, "dev/t/b", "x"), 1)
	first := lr.h.clock.next(t, inputs.QuietPeriod)
	second := lr.h.clock.next(t, inputs.QuietPeriod)

	testLoopReload(t, lr, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	lr.propagate()

	testLoopFireUntilCall(t, lr, first, second)
	lr.awaitSave(t)
	lr.quiesce(t)
	lr.stop(t)
	for _, b := range lr.an.calls() {
		if b.Environment != "prod" {
			t.Errorf("Analyze called for %q after it was removed", b.Environment)
		}
	}
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times, want 1", n)
	}
}

func TestServiceEnvironmentChangeAdded(t *testing.T) {
	lr, w := testLoopStart(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	lr.h.clock.next(t, inputs.FirstBaselineWait)
	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "x"), 1)
	lr.firstBaseline(t)
	lr.quiesce(t)

	testLoopReload(t, lr, testRegistrations([]string{"prod", "dev"}, fakeApp("a", "prod"), fakeApp("b", "dev")))
	w2 := lr.h.git.nextWatch(t)
	lr.h.clock.next(t, inputs.FirstBaselineWait) // the new worker's own
	lr.quiesce(t)

	lr.nudge(t, w2, "dev/t/b", 0).fire()
	lr.nudge(t, w2, "dev/t/b", 1)
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("Analyze called %d times, want only prod's baseline", n)
	}
	if got := lr.logs.named("first baseline runs with sources still connecting"); len(got) != 0 {
		t.Errorf("logged %v before dev's FirstBaselineWait fired", got)
	}
	lr.stop(t)
	if n := testLoopCount(lr, inputs.FirstBaselineWait); n != 2 {
		t.Errorf("FirstBaselineWait requested %d times, want 2", n)
	}
}

func TestServiceRunEnvironmentWithoutSources(t *testing.T) {
	lr, _ := testLoopStart(t, testRegistrations([]string{"prod", "empty"}, fakeApp("a", "prod")))
	got := fakeAwaitLog(t, lr.logs, "environment has no sources; no baseline", 1)
	if got[0].level != slog.LevelInfo || got[0].attrs["environment"] != "empty" {
		t.Errorf("record = %v, want an Info naming empty", got[0])
	}
	lr.stop(t)
	if n := lr.an.callCount(); n != 0 {
		t.Errorf("Analyze called %d times, want 0", n)
	}
}

func TestServiceLoopFakesBehave(t *testing.T) {
	h := testServiceSetup(t, testLoopTwoSources())
	lr := h.newLoop(t)
	ctx := context.Background()
	var b model.Bundle

	boom := errors.New("boom")
	lr.an.failWith(boom)
	if _, err := lr.an.Analyze(ctx, b); !errors.Is(err, boom) {
		t.Errorf("Analyze = %v, want the injected error", err)
	}

	lr.an.failWith(nil)
	lr.an.blockUntilCtxDone()
	done, cancel := context.WithTimeout(ctx, 5*time.Millisecond)
	defer cancel()
	if _, err := lr.an.Analyze(done, b); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Analyze = %v, want DeadlineExceeded", err)
	}

	lr.st.setLatestErr(boom)
	if _, err := lr.st.LatestBaseline(ctx, "prod"); !errors.Is(err, boom) {
		t.Errorf("LatestBaseline = %v, want the injected error", err)
	}
	lr.st.setLatestErr(nil)
	if _, err := lr.st.LatestBaseline(ctx, "prod"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("LatestBaseline = %v, want ErrNotFound", err)
	}
	if n := lr.st.latestBaselineCalls(); n != 2 {
		t.Errorf("latestBaselineCalls = %d, want 2", n)
	}

	lr.st.setSaveErr(boom)
	if _, err := lr.st.SaveAnalysis(ctx, model.Analysis{}); !errors.Is(err, boom) {
		t.Errorf("SaveAnalysis = %v, want the injected error", err)
	}
	if got := lr.st.saves(); len(got) != 1 || got[0].err == nil {
		t.Errorf("saves = %+v, want one failed attempt", got)
	}
}

// testLoopReturned tells whether a Watch call has returned.
func testLoopReturned(w *fakeWatch) bool {
	select {
	case <-w.returned:
		return true
	default:
		return false
	}
}

// testLoopSilentAfterRun checks that, after Run returned, nothing is still
// running, and that no call, log or save happens during a short window.
func testLoopSilentAfterRun(t *testing.T, lr *testLoopRun, w *fakeWatch) {
	t.Helper()
	if !testLoopReturned(w) {
		t.Errorf("the collector's Watch was still open when Run returned")
	}
	if n := lr.an.inFlight(); n != 0 {
		t.Errorf("%d Analyze calls still in flight when Run returned", n)
	}
	logs, saves, calls := len(fakeAllRecords(lr.logs)), len(lr.st.saves()), lr.an.callCount()
	time.Sleep(3 * fakeQuiet)
	if got := len(fakeAllRecords(lr.logs)); got != logs {
		t.Errorf("%d log records after Run returned: %v", got-logs, fakeAllRecords(lr.logs)[logs:])
	}
	if got := len(lr.st.saves()); got != saves {
		t.Errorf("%d saves after Run returned", got-saves)
	}
	if got := lr.an.callCount(); got != calls {
		t.Errorf("%d Analyze calls after Run returned", got-calls)
	}
}

func TestServiceRunReturnsOnlyAfterGoroutinesStopDuringWaits(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.h.clock.next(t, inputs.FirstBaselineWait)
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.h.clock.next(t, inputs.QuietPeriod)
	lr.stop(t)
	testLoopSilentAfterRun(t, lr, w)
}

func TestServiceRunReturnsOnlyAfterGoroutinesStopDuringAnalyze(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.an.blockUntilReleased()
	lr.an.lingerAfterDone(150 * time.Millisecond)
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.untilAnalysis(t)
	lr.stop(t)
	testLoopSilentAfterRun(t, lr, w)
	if got := lr.st.saves(); len(got) != 0 {
		t.Errorf("saves after cancel: %+v", got)
	}
}

func TestServiceTriggerOnePendingQuietWait(t *testing.T) {
	lr, w := testLoopStart(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "x"), 1)
	first := lr.h.clock.next(t, inputs.QuietPeriod)

	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "ns-y"), 2)
	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "ns-z"), 3)
	lr.propagate()
	if n := testLoopCount(lr, inputs.QuietPeriod); n != 1 {
		t.Fatalf("%d QuietPeriod waits requested while the first is pending, want 1", n)
	}

	first.fire()
	second := lr.h.clock.next(t, inputs.QuietPeriod)
	lr.propagate()
	if n := testLoopCount(lr, inputs.QuietPeriod); n != 2 {
		t.Fatalf("%d QuietPeriod waits requested, want exactly one more (2)", n)
	}
	if n := lr.an.callCount(); n != 0 {
		t.Fatalf("Analyze called %d times before the second wait fired", n)
	}
	second.fire()
	lr.an.awaitCall(t)
}

func TestServiceEnvironmentChangeRemovedAndAddedBack(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoEnvironments())
	prodFBW := lr.h.clock.next(t, inputs.FirstBaselineWait)
	devFBW := lr.h.clock.next(t, inputs.FirstBaselineWait)
	lr.publish(t, w, fakeSnapshot(t, "dev/t/b", "x"), 1)
	devQuiet := lr.h.clock.next(t, inputs.QuietPeriod)

	lr.propagate()
	tm := testLoopReloadFrom(t, lr, lr.h.clock.next(t, fakeReload),
		testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	lr.propagate()
	// A reload may itself mark environments changed; count from here.
	afterRemoval := testLoopCount(lr, inputs.QuietPeriod)
	testLoopReloadFrom(t, lr, tm, testLoopTwoEnvironments())
	lr.propagate()

	// The new worker asks for its own FirstBaselineWait and, with no change
	// of its own, no quiet wait.
	lr.h.clock.next(t, inputs.FirstBaselineWait)
	if n := testLoopCount(lr, inputs.FirstBaselineWait); n != 3 {
		t.Errorf("FirstBaselineWait requested %d times, want 3", n)
	}
	if n := testLoopCount(lr, inputs.QuietPeriod); n != afterRemoval {
		t.Errorf("QuietPeriod requested %d times after dev was added back, want still %d", n, afterRemoval)
	}

	// Nothing the old worker waited for may make it run.
	devFBW.fire()
	prodFBW.fire()
	devQuiet.fire()
	fakeNever(t, lr.an.entered, "Analyze call by the removed worker")
	lr.stop(t)
}

func TestServiceEnvironmentChangeRemovedWhileAnalyzingAndAddedBack(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoEnvironments())
	release := lr.an.blockIgnoringCtx()
	t.Cleanup(release)
	lr.h.clock.next(t, inputs.FirstBaselineWait)
	lr.h.clock.next(t, inputs.FirstBaselineWait)
	lr.publish(t, w, fakeSnapshot(t, "dev/t/b", "x"), 1)
	lr.untilAnalysis(t) // dev's worker is now inside Analyze, deaf to its ctx

	tm := testLoopReloadFrom(t, lr, lr.h.clock.next(t, fakeReload),
		testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	lr.propagate()
	testLoopReloadFrom(t, lr, tm, testLoopTwoEnvironments())

	// The old worker still runs, so the new one must not have started.
	fakeNever(t, lr.h.clock.pending(inputs.FirstBaselineWait), "FirstBaselineWait of the new worker before the held Analyze returned")
	if n := testLoopCount(lr, inputs.FirstBaselineWait); n != 2 {
		t.Errorf("FirstBaselineWait requested %d times while the old Analyze is held, want 2", n)
	}

	release()
	lr.h.clock.next(t, inputs.FirstBaselineWait)
	if n := testLoopCount(lr, inputs.FirstBaselineWait); n != 3 {
		t.Errorf("FirstBaselineWait requested %d times after release, want 3", n)
	}
	if n := len(lr.st.saves()); n != 0 {
		t.Errorf("%d SaveAnalysis calls, want none from the removed worker", n)
	}
	lr.stop(t)
}

func TestServiceEnvironmentChangeOtherEnvironmentAsksForNoWait(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoEnvironments())
	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "x"), 1)
	lr.firstBaseline(t)
	lr.quiesce(t)
	before := testLoopCount(lr, inputs.QuietPeriod)

	lr.publish(t, w, fakeSnapshot(t, "dev/t/b", "x"), 1)
	lr.h.clock.next(t, inputs.QuietPeriod)
	lr.propagate()
	if n := testLoopCount(lr, inputs.QuietPeriod); n != before+1 {
		t.Errorf("QuietPeriod requested %d times after dev changed, want %d: only dev asks", n, before+1)
	}
	lr.stop(t)
}

func TestServiceOneAtATimeDeadlineStartsAfterTheSlot(t *testing.T) {
	const timeout = 400 * time.Millisecond
	lr, w := testLoopStart(t, testLoopTwoEnvironments(), func(c *inputs.Config) { c.AnalysisTimeout = timeout })
	lr.an.firstBlocksUntilCtxDone()
	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "x"), 1)
	lr.publish(t, w, fakeSnapshot(t, "dev/t/b", "x"), 1)

	// The first Analyze holds the slot until its deadline; the second
	// environment's wait is fired meanwhile and has to queue for the slot.
	lr.untilAnalysis(t)
	for lr.an.callCount() < 2 {
		select {
		case <-lr.an.entered:
		case tm := <-lr.h.clock.pending(inputs.QuietPeriod):
			tm.fire()
		case <-time.After(fakeDeadline):
			t.Fatal("timed out waiting for the second Analyze call")
		}
	}
	left := lr.an.deadlineLeft()
	if len(left) < 2 || left[1] < timeout*3/4 {
		t.Errorf("deadline left at the second call = %v, want about %v", left, timeout)
	}
	lr.stop(t)
}

func TestServiceLoopFakeAnalyzerReturnsOtherLimits(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	other := testServiceLimits
	other.Rules++
	lr.an.returnLimits(other)
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.untilAnalysis(t)
	fakeAwaitLog(t, lr.logs, "analyzer limits differ from Config.Limits", 1)
	lr.stop(t)
	if got := lr.st.saves(); len(got) != 0 {
		t.Errorf("saved %+v, want nothing", got)
	}
}
