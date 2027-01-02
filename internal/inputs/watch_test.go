package inputs_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

// testReadsMixed declares git sources in two environments and cloud sources
// in both, listed out of order.
func testReadsMixed(t *testing.T) string {
	t.Helper()
	yaml := testRegistrations([]string{"prod", "dev"},
		fakeApp("c", "prod"), fakeApp("a", "dev"), fakeApp("b", "prod"))
	yaml = fakeLayers(t, yaml, "prod", fakeAWSLayer+fakeClusterLayer)
	return fakeLayers(t, yaml, "dev", fakeAWSLayer)
}

// testReadsHeld opens and runs a harness whose source prod/t/a holds the returned
// snapshot, and returns the git Watch.
func testReadsHeld(t *testing.T) (*testReadsHarness, *fakeWatch, model.Snapshot) {
	t.Helper()
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	held := fakeSnapshot(t, "prod/t/a", "a")
	h.store.preload(t, held)
	return h, h.start(t), held
}

func TestReadsWatchLists(t *testing.T) {
	h := testReadsSetup(t, testReadsMixed(t))
	git := h.start(t)
	cloud := h.cloud.nextWatch(t)

	if want := []model.SourceID{"dev/t/a", "prod/t/b", "prod/t/c"}; !slices.Equal(git.ids(), want) {
		t.Errorf("git list = %q, want %q", git.ids(), want)
	}
	if want := []model.SourceID{"aws/dev", "aws/prod", "cluster/prod"}; !slices.Equal(cloud.ids(), want) {
		t.Errorf("cloud list = %q, want %q", cloud.ids(), want)
	}
	for _, s := range git.sources {
		if s.Kind != model.SourceGit || s.Git == nil {
			t.Errorf("git list holds %+v", s)
		}
	}
	for _, s := range cloud.sources {
		if s.Kind == model.SourceGit {
			t.Errorf("cloud list holds %+v", s)
		}
	}
	h.git.noWatch(t)
	h.cloud.noWatch(t)
	h.stop(t)
	if g, c := h.git.watchCount(), h.cloud.watchCount(); g != 1 || c != 1 {
		t.Errorf("Watch calls: git %d, cloud %d, want 1 each", g, c)
	}
}

func TestReadsWatchNilCollector(t *testing.T) {
	t.Run("no cloud", func(t *testing.T) {
		h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
		h.cfg.Cloud = nil
		h.start(t)
		h.cloud.noWatch(t)
		h.stop(t)
	})
	t.Run("no git", func(t *testing.T) {
		h := testReadsSetup(t, fakeLayers(t, testRegistrations([]string{"prod"}), "prod", fakeAWSLayer))
		h.cfg.Git = nil
		h.open(t).run(t)
		if got, want := h.cloud.nextWatch(t).ids(), []model.SourceID{"aws/prod"}; !slices.Equal(got, want) {
			t.Errorf("cloud list = %q, want %q", got, want)
		}
		h.git.noWatch(t)
		h.stop(t)
	})
}

func TestReadsStatusIgnored(t *testing.T) {
	h := testReadsSetup(t, testReadsMixed(t))
	git := h.start(t)
	cloud := h.cloud.nextWatch(t)
	before := h.view(t, "prod")
	d := fakeSnapshot(t, "prod/t/b", "b").Digest

	git.emit(t, fakeStatus("prod/t/unregistered", model.SourceConnected, fakeTarget(d, 1)))
	// A source belongs to one collector; the other's word about it counts
	// for nothing.
	git.emit(t, fakeStatus("aws/prod", model.SourceConnected, fakeTarget(d, 1)))
	cloud.emit(t, fakeStatus("prod/t/b", model.SourceConnected, fakeTarget(d, 1)))

	after := h.view(t, "prod")
	if !slices.Equal(testProblemIDs(after.Problems), testProblemIDs(before.Problems)) {
		t.Errorf("Problems changed: %+v", after.Problems)
	}
	for _, s := range after.Sources {
		if s.State != "" || s.Digest != "" {
			t.Errorf("%s changed: %+v", s.Source.ID, s)
		}
	}
	if got := h.changed.all(); len(got) != 0 {
		t.Errorf("Changed(%q), want no call", got)
	}
	if n := len(h.git.getCalls()) + len(h.cloud.getCalls()); n != 0 {
		t.Errorf("GetSnapshot called %d times", n)
	}
}

func TestReadsStatusStale(t *testing.T) {
	h, w, held := testReadsHeld(t)
	read := fakeTarget(held.Digest, 1)
	h.wantProblems(t, "prod", "prod/t/a")

	tests := []struct {
		status  model.SourceStatus
		message string // "" = no problem
	}{
		{fakeError("prod/t/a", model.SourceReadError, "throttled-x", "slow down", read),
			"collector reports read-error (throttled-x): slow down"},
		{fakeStatus("prod/t/a", model.SourceConnected, read), ""},
		{fakeError("prod/t/a", model.SourceAccessError, model.ReasonAccessDenied, "403 from upstream", read),
			"collector reports access-error (access-denied): 403 from upstream"},
		{fakeStatus("prod/t/a", model.SourceConnecting, read), ""},
		{fakeStatus("prod/t/a", "weird-state", read), "collector reports weird-state"},
		{fakeStatus("prod/t/a", model.SourceConnected, read), ""},
		{fakeError("prod/t/a", model.SourceReadError, "", "only a message", read),
			"collector reports read-error: only a message"},
		{fakeError("prod/t/a", model.SourceReadError, "only-reason", "", read),
			"collector reports read-error (only-reason)"},
	}
	for _, tt := range tests {
		w.emit(t, tt.status)
		got := h.source(t, "prod", "prod/t/a")
		if got.State != tt.status.State || got.Digest != held.Digest {
			t.Errorf("%s: source = %+v, want that State and the held Digest", tt.status.State, got)
		}
		if tt.message == "" {
			h.wantProblems(t, "prod", "prod/t/a")
			continue
		}
		p := h.wantProblems(t, "prod", "prod/t/a", model.ReasonSourceStale)
		if p[0].Message != tt.message {
			t.Errorf("Message = %q, want %q", p[0].Message, tt.message)
		}
	}
	if n := len(h.git.getCalls()); n != 0 {
		t.Errorf("GetSnapshot called %d times for the held digest", n)
	}
}

func TestReadsStatusUnread(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	w := h.start(t)

	w.emit(t, fakeError("prod/t/a", model.SourceAccessError, model.ReasonAccessDenied, "no installation"))
	p := h.wantProblems(t, "prod", "prod/t/a", model.ReasonSourceUnread)
	fakeContains(t, p[0].Message, "access-error", "access-denied", "no installation")
	if got := h.source(t, "prod", "prod/t/a").State; got != model.SourceAccessError {
		t.Errorf("State = %q", got)
	}

	w.emit(t, fakeStatus("prod/t/a", model.SourceConnecting))
	p = h.wantProblems(t, "prod", "prod/t/a", model.ReasonSourceUnread)
	if p[0].Message != "collector reports connecting" {
		t.Errorf("Message = %q", p[0].Message)
	}
	if got := h.source(t, "prod", "prod/t/a").State; got != model.SourceConnecting {
		t.Errorf("State = %q", got)
	}
}

func TestReadsStatusChanged(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"dev", "prod"}, fakeApp("a", "prod"), fakeApp("d", "dev")))
	held := fakeSnapshot(t, "prod/t/a", "a")
	h.store.preload(t, held)
	// Changed may call View.
	h.changed.hook = func(env string) {
		if _, err := h.r.View(env); err != nil {
			t.Errorf("View(%q) inside Changed: %v", env, err)
		}
	}
	w := h.start(t)
	read := fakeTarget(held.Digest, 1)
	step := func(name string, s model.SourceStatus, want ...string) {
		t.Helper()
		w.emit(t, s)
		if got := h.changed.take(); !slices.Equal(got, want) {
			t.Errorf("%s: Changed(%q), want %q", name, got, want)
		}
	}

	step("first status", fakeStatus("prod/t/a", model.SourceConnected, read), "prod")
	step("identical heartbeat", fakeStatus("prod/t/a", model.SourceConnected, read))
	later := fakeStatus("prod/t/a", model.SourceConnected, fakeTarget(held.Digest, 2))
	later.LastCompleteRead = fakeEpoch
	step("only times moved", later)
	step("state change", fakeStatus("prod/t/a", model.SourceReadError, read), "prod")
	step("reason change", fakeError("prod/t/a", model.SourceReadError, "r1", "", read), "prod")
	step("message change", fakeError("prod/t/a", model.SourceReadError, "r1", "m1", read), "prod")
	step("identical error", fakeError("prod/t/a", model.SourceReadError, "r1", "m1", read))
	step("other environment", fakeStatus("dev/t/d", model.SourceConnecting), "dev")

	if n := len(h.git.getCalls()); n != 0 {
		t.Errorf("GetSnapshot called %d times", n)
	}
	if n := len(h.store.saveCalls()); n != 0 {
		t.Errorf("SaveRead called %d times", n)
	}
}

func TestReadsStatusRepeatedGivesEqualProblems(t *testing.T) {
	h, w, held := testReadsHeld(t)
	status := fakeError("prod/t/a", model.SourceReadError, "r", "m", fakeTarget(held.Digest, 1))
	w.emit(t, status)
	first := h.view(t, "prod").Problems
	status.Reads = []model.ReadVersion{fakeTarget(held.Digest, 9)}
	status.LastCompleteRead = fakeEpoch
	w.emit(t, status)
	if got := h.view(t, "prod").Problems; !slices.Equal(got, first) {
		t.Errorf("Problems = %+v, then %+v", first, got)
	}
}

func TestReadsWatchEnd(t *testing.T) {
	for name, end := range map[string]error{
		"error": errors.New("stream broke"),
		"nil":   nil,
	} {
		t.Run(name, func(t *testing.T) {
			h, w, held := testReadsHeld(t)
			w.emit(t, fakeError("prod/t/a", model.SourceReadError, "r", "m", fakeTarget(held.Digest, 1)))
			before := h.view(t, "prod")

			// Twice, so that the wait is not a one-off and does not grow.
			for range 2 {
				w.end <- end
				tm := h.clock.next(t, fakeHeartbeat)
				h.git.noWatch(t)
				if got := h.view(t, "prod"); got.Sources[0].Digest != held.Digest ||
					got.Sources[0].State != model.SourceReadError ||
					!slices.Equal(got.Problems, before.Problems) {
					t.Errorf("View after the Watch ended = %+v", got)
				}
				tm.fire()
				next := h.git.nextWatch(t)
				if !slices.Equal(next.ids(), w.ids()) {
					t.Errorf("list = %q, want %q", next.ids(), w.ids())
				}
				w = next
			}

			warns := h.logs.named("collector watch ended")
			if len(warns) == 0 || warns[0].level != slog.LevelWarn || warns[0].attrs["collector"] != "git" {
				t.Errorf(`"collector watch ended" records = %v, want a Warn with collector git`, warns)
			}
			// Each Watch also waits up to 3 heartbeats for news.
			for _, d := range h.clock.durations() {
				if d != fakeHeartbeat && d != fakeReload && (d <= 0 || d > 3*fakeHeartbeat) {
					t.Errorf("a wait of %s was requested", d)
				}
			}
		})
	}
}

func TestReadsWatchEndIsPerCollector(t *testing.T) {
	h := testReadsSetup(t, testReadsMixed(t))
	h.start(t)
	cloud := h.cloud.nextWatch(t)

	cloud.end <- errors.New("unavailable")
	tm := h.clock.next(t, fakeHeartbeat)
	h.cloud.noWatch(t)
	tm.fire()
	h.cloud.nextWatch(t)
	h.git.noWatch(t)
	warns := h.logs.named("collector watch ended")
	if len(warns) != 1 || warns[0].attrs["collector"] != "cloud" {
		t.Errorf(`"collector watch ended" records = %v, want one for cloud`, warns)
	}
}

// testReadsStopped requires that nothing happens after Run has returned.
func testReadsStopped(t *testing.T, h *testReadsHarness, changed int) {
	t.Helper()
	h.git.noWatch(t)
	h.cloud.noWatch(t)
	if got := len(h.changed.all()); got != changed {
		t.Errorf("Changed was called %d times after cancel", got-changed)
	}
}

func TestReadsStopDuringWatch(t *testing.T) {
	h, w, _ := testReadsHeld(t)
	cloud := h.cloud.nextWatch(t)
	h.stop(t)
	for _, watch := range []*fakeWatch{w, cloud} {
		select {
		case <-watch.returned:
		default:
			t.Errorf("Run returned before a Watch did")
		}
	}
	testReadsStopped(t, h, 0)
}

func TestReadsStopWaitsForWatch(t *testing.T) {
	h, w, _ := testReadsHeld(t)
	w.lingering.Store(true)
	h.cancel()
	fakeAwait(t, w.ctx.Done(), "the Watch context to be cancelled")
	fakeNever(t, h.done, "return of Run while a Watch is running")
	w.end <- context.Canceled
	h.stop(t)
}

func TestReadsStopDuringHeartbeatWait(t *testing.T) {
	h, w, _ := testReadsHeld(t)
	h.cloud.nextWatch(t)
	w.end <- errors.New("stream broke")
	h.clock.next(t, fakeHeartbeat)
	h.stop(t)
	testReadsStopped(t, h, 0)
}

func TestReadsStopDuringGetSnapshot(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	entered := make(chan struct{}, 10)
	h.git.setGet(func(ctx context.Context, _ model.ReadKey) (model.Snapshot, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return model.Snapshot{}, ctx.Err()
	})
	w := h.start(t)
	h.cloud.nextWatch(t)
	snap := fakeSnapshot(t, "prod/t/a", "a")
	handled := w.emitAsync(t, fakeStatus("prod/t/a", model.SourceConnected, fakeTarget(snap.Digest, 1)))
	fakeAwait(t, entered, "GetSnapshot")

	// No lock is held across the call.
	viewed := make(chan error, 1)
	go func() {
		_, err := h.r.View("prod")
		h.r.Environments()
		viewed <- err
	}()
	if err := fakeAwait(t, viewed, "View during a GetSnapshot"); err != nil {
		t.Errorf("View: %v", err)
	}

	changed := len(h.changed.all())
	h.stop(t)
	fakeAwait(t, handled, "emit to return")
	testReadsStopped(t, h, changed)
	if n := len(h.store.saveCalls()); n != 0 {
		t.Errorf("SaveRead called %d times", n)
	}
	if got := append(h.logs.at(slog.LevelWarn), h.logs.at(slog.LevelError)...); len(got) != 0 {
		t.Errorf("a cancelled fetch logged %v", got)
	}
}

func TestReadsStopSecondRun(t *testing.T) {
	check := func(t *testing.T, r *inputs.Reads) {
		t.Helper()
		second := make(chan error, 1)
		go func() { second <- r.Run(context.Background()) }()
		err := fakeAwait(t, second, "the second Run to return")
		if err == nil || !strings.Contains(err.Error(), "inputs: Reads.Run called twice") {
			t.Errorf("second Run = %v", err)
		}
	}
	h, _, _ := testReadsHeld(t)
	check(t, h.r)
	h.stop(t)
	check(t, h.r)
}
