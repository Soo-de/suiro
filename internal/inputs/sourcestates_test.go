package inputs_test

// The states the loop records, by the contract of state changes.

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

const testStatesWarn = "recording source states failed"

// testStatesCall is one SaveSourceStates call.
type testStatesCall struct {
	environment string
	states      []store.SourceStatus
}

// testStatesStore records every SaveSourceStates call, and can fail it or hold
// it until its ctx is done.
type testStatesStore struct {
	store.AnalysisStore
	calls chan testStatesCall
	err   error
	hold  bool
}

func (s *testStatesStore) SaveSourceStates(ctx context.Context, env string, states []store.SourceStatus) error {
	s.calls <- testStatesCall{env, append([]store.SourceStatus(nil), states...)}
	if s.hold {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.err
}

func testStatesNew() *testStatesStore {
	return &testStatesStore{calls: make(chan testStatesCall, 1000)}
}

func (s *testStatesStore) wrap(c *inputs.Config) {
	s.AnalysisStore = c.AnalysisStore
	c.AnalysisStore = s
}

// testStatesOf are the call's states by source; a source given twice fails.
func testStatesOf(t *testing.T, c testStatesCall) map[model.SourceID]store.SourceStatus {
	t.Helper()
	out := map[model.SourceID]store.SourceStatus{}
	for _, s := range c.states {
		if _, ok := out[s.Source]; ok {
			t.Errorf("%s given twice", s.Source)
		}
		out[s.Source] = s
	}
	return out
}

// testStatesUntil lets the loop run until it makes a call that match accepts.
func testStatesUntil(t *testing.T, lr *testLoopRun, s *testStatesStore, match func(testStatesCall) bool) testStatesCall {
	t.Helper()
	deadline := time.After(fakeDeadline)
	var last testStatesCall
	for {
		select {
		case c := <-s.calls:
			if match(c) {
				return c
			}
			last = c
		case tm := <-lr.h.clock.pending(inputs.QuietPeriod):
			tm.fire()
		case tm := <-lr.h.clock.pending(inputs.FirstBaselineWait):
			tm.fire()
		case <-deadline:
			t.Fatalf("no matching SaveSourceStates call; the last one: %+v", last)
		}
	}
}

// testStatesAre matches a call whose states are those of want.
func testStatesAre(want map[model.SourceID]model.SourceState) func(testStatesCall) bool {
	return func(c testStatesCall) bool {
		got := map[model.SourceID]model.SourceState{}
		for _, s := range c.states {
			got[s.Source] = s.State
		}
		return len(c.states) == len(want) && reflect.DeepEqual(got, want)
	}
}

func testStatesWantCauses(t *testing.T, c testStatesCall, after map[model.SourceID]string) {
	t.Helper()
	states := testStatesOf(t, c)
	for id, text := range after {
		want := model.Cause{Kind: model.CauseCollector, Subject: string(id), After: text}
		if got := states[id].Cause; got != want {
			t.Errorf("%s: cause %+v, want %+v", id, got, want)
		}
	}
}

func TestSourceStatesOfTheView(t *testing.T) {
	states := testStatesNew()
	lr, w := testLoopStart(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod"),
		fakeApp("c", "prod"), fakeApp("d", "prod"), fakeApp("e", "prod")), states.wrap)
	const a, b, c, d, e = "prod/t/a", "prod/t/b", "prod/t/c", "prod/t/d", "prod/t/e"

	lr.publish(t, w, fakeSnapshot(t, a, "a"), 1)
	w.emit(t, fakeError(b, model.SourceAccessError, model.ReasonSourceStale, "not allowed"))
	w.emit(t, fakeError(c, model.SourceReadError, "", "throttled"))
	w.emit(t, fakeError(d, "a-later-state", "", "something new"))

	// e has no status yet.
	got := testStatesUntil(t, lr, states, testStatesAre(map[model.SourceID]model.SourceState{
		a: model.SourceConnected, b: model.SourceAccessError, c: model.SourceReadError,
		d: model.SourceReadError, e: "",
	}))
	if got.environment != "prod" {
		t.Errorf("environment %q", got.environment)
	}
	testStatesWantCauses(t, got, map[model.SourceID]string{
		a: "", b: string(model.ReasonSourceStale), c: "throttled", d: "something new",
	})

	// A source that connects without a held read is connecting; one with a held
	// read is a collector that restarted.
	w.emit(t, fakeStatus(a, model.SourceConnecting))
	w.emit(t, fakeError(e, model.SourceConnecting, "", "starting"))
	got = testStatesUntil(t, lr, states, testStatesAre(map[model.SourceID]model.SourceState{
		a: "", b: model.SourceAccessError, c: model.SourceReadError, d: model.SourceReadError,
		e: model.SourceConnecting,
	}))
	testStatesWantCauses(t, got, map[model.SourceID]string{e: "starting"})
}

// The environment whose last source left still records that.
func TestSourceStatesWhenTheLastSourceLeaves(t *testing.T) {
	states := testStatesNew()
	lr, w := testLoopStart(t, testLoopX(), states.wrap)
	lr.publish(t, w, fakeSnapshot(t, "prod/t/x", "a"), 1)
	testStatesUntil(t, lr, states, testStatesAre(map[model.SourceID]model.SourceState{
		"prod/t/x": model.SourceConnected,
	}))
	fakeWriteRegistrations(t, lr.h.path, testRegistrations([]string{"prod"}))
	lr.h.clock.next(t, fakeReload).fire()
	got := testStatesUntil(t, lr, states, func(c testStatesCall) bool { return len(c.states) == 0 })
	if got.environment != "prod" {
		t.Errorf("environment %q", got.environment)
	}
}

// A run records the states before it waits for an analysis slot.
func TestSourceStatesBeforeTheSlot(t *testing.T) {
	states := testStatesNew()
	lr, w := testLoopStart(t, testLoopTwoEnvironments(), states.wrap)
	release := lr.an.blockUntilReleased()
	defer release()
	lr.publish(t, w, fakeSnapshot(t, "prod/t/a", "a"), 1)
	lr.propagate()
	lr.untilAnalysis(t)

	lr.publish(t, w, fakeSnapshot(t, "dev/t/b", "b"), 1)
	testStatesUntil(t, lr, states, func(c testStatesCall) bool {
		return c.environment == "dev" && testStatesAre(map[model.SourceID]model.SourceState{
			"dev/t/b": model.SourceConnected,
		})(c)
	})
	if n := lr.an.callCount(); n != 1 {
		t.Errorf("%d analyses while the slot is held", n)
	}
}

func TestSourceStatesFailureIsLoggedAndTheBaselineSaved(t *testing.T) {
	states := testStatesNew()
	states.err = errors.New("events are gone")
	lr, w := testLoopStart(t, testLoopX(), states.wrap)
	lr.publish(t, w, fakeSnapshot(t, "prod/t/x", "a"), 1)
	lr.propagate()
	saved := lr.firstBaseline(t)
	if saved.Status != model.AnalysisDone && saved.Status != model.AnalysisPartial {
		t.Errorf("status %q", saved.Status)
	}
	got := fakeAwaitLog(t, lr.logs, testStatesWarn, 1)[0]
	if got.level != slog.LevelWarn || got.attrs["environment"] != "prod" || got.attrs["err"] != "events are gone" {
		t.Errorf("record = %v", got)
	}
}

// Nothing is logged once the Service stops.
func TestSourceStatesCanceledRunLogsNothing(t *testing.T) {
	states := testStatesNew()
	states.hold = true
	lr, w := testLoopStart(t, testLoopX(), states.wrap)
	lr.publish(t, w, fakeSnapshot(t, "prod/t/x", "a"), 1)
	testStatesUntil(t, lr, states, func(testStatesCall) bool { return true })
	lr.stop(t)
	if got := lr.logs.named(testStatesWarn); len(got) != 0 {
		t.Errorf("logged %v", got)
	}
	if n := len(lr.st.saves()); n != 0 {
		t.Errorf("%d analyses saved", n)
	}
}
