package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
)

func testStatus(source model.SourceID, state model.SourceState, reason string) store.SourceStatus {
	return store.SourceStatus{Source: source, State: state,
		Cause: model.Cause{Kind: model.CauseCollector, Subject: string(source), After: reason}}
}

// testSourceEvent is what one source event says.
type testSourceEvent struct {
	source, before, after string
	causes                []model.Cause
}

// testSourceEventsAfter are the source events of environment with an ID above
// last, which it moves.
func testSourceEventsAfter(t *testing.T, conn *pgx.Conn, environment string, last *int64) []testSourceEvent {
	t.Helper()
	var out []testSourceEvent
	for _, e := range testEventRows(t, conn, `WHERE environment = $1 AND id > $2`, []byte(environment), *last) {
		*last = e.ID
		if e.Kind != "source" || e.AnalysisID != nil || e.PathFormat != nil || e.Dictionary != nil {
			t.Errorf("event %d: kind %s, analysis %v, path format %v", e.ID, e.Kind, e.AnalysisID, e.PathFormat)
		}
		var causes []model.Cause
		if err := json.Unmarshal([]byte(e.Causes), &causes); err != nil {
			t.Fatalf("causes %s: %v", e.Causes, err)
		}
		out = append(out, testSourceEvent{string(e.Source), testEventText(e.Before), testEventText(e.After), causes})
	}
	return out
}

func testCollector(source, after string) []model.Cause {
	return []model.Cause{{Kind: model.CauseCollector, Subject: source, After: after}}
}

func testGone() []model.Cause { return []model.Cause{{Kind: model.CauseRegistration}} }

func TestSourceStatesAreRecordedOnChange(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	var last int64
	step := func(name string, states []store.SourceStatus, want ...testSourceEvent) {
		t.Helper()
		if err := s.SaveSourceStates(t.Context(), "lab", states); err != nil {
			t.Fatalf("%s: SaveSourceStates: %v", name, err)
		}
		if got := testSourceEventsAfter(t, conn, "lab", &last); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: events =\n%+v\nwant\n%+v", name, got, want)
		}
	}
	const connecting, connected = model.SourceConnecting, model.SourceConnected
	const access, read = model.SourceAccessError, model.SourceReadError

	step("new sources, in source order",
		[]store.SourceStatus{testStatus("t/b", access, "denied"), testStatus("t/a", connecting, "")},
		testSourceEvent{"t/a", "NULL", "connecting", testCollector("t/a", "")},
		testSourceEvent{"t/b", "NULL", "access-error", testCollector("t/b", "denied")})
	step("the same states again",
		[]store.SourceStatus{testStatus("t/a", connecting, ""), testStatus("t/b", access, "denied")})
	step("the same state with another cause",
		[]store.SourceStatus{testStatus("t/a", connecting, "x"), testStatus("t/b", access, "other")})
	step("a change",
		[]store.SourceStatus{testStatus("t/a", connected, ""), testStatus("t/b", read, "throttled")},
		testSourceEvent{"t/a", "connecting", "connected", testCollector("t/a", "")},
		testSourceEvent{"t/b", "access-error", "read-error", testCollector("t/b", "throttled")})
	step("an empty state keeps the last one",
		[]store.SourceStatus{testStatus("t/a", "", ""), testStatus("t/b", read, "throttled"), testStatus("t/c", "", "")})
	step("after an empty state the same one records nothing",
		[]store.SourceStatus{testStatus("t/a", connected, ""), testStatus("t/b", read, "throttled")})
	step("one source gone", []store.SourceStatus{testStatus("t/a", connected, "")},
		testSourceEvent{"t/b", "read-error", "NULL", testGone()})
	step("gone only once", []store.SourceStatus{testStatus("t/a", connected, "")})
	step("given again", []store.SourceStatus{testStatus("t/a", connected, ""), testStatus("t/b", read, "r")},
		testSourceEvent{"t/b", "NULL", "read-error", testCollector("t/b", "r")})
	step("no source left", nil,
		testSourceEvent{"t/a", "connected", "NULL", testGone()},
		testSourceEvent{"t/b", "read-error", "NULL", testGone()})
	step("still none", []store.SourceStatus{})
}

func TestSourceStatesPerEnvironment(t *testing.T) {
	s, url := testOpen(t)
	conn := pgtest.Conn(t, url)
	save := func(environment string, states ...store.SourceStatus) {
		t.Helper()
		if err := s.SaveSourceStates(t.Context(), environment, states); err != nil {
			t.Fatalf("SaveSourceStates(%s): %v", environment, err)
		}
	}
	var lab, dev int64
	save("lab", testStatus("t/a", model.SourceConnected, ""))
	save("dev", testStatus("t/a", model.SourceReadError, "r"))
	save("dev")
	save("lab", testStatus("t/a", model.SourceConnected, ""))
	want := []testSourceEvent{{"t/a", "NULL", "connected", testCollector("t/a", "")}}
	if got := testSourceEventsAfter(t, conn, "lab", &lab); !reflect.DeepEqual(got, want) {
		t.Errorf("lab = %+v, want %+v", got, want)
	}
	want = []testSourceEvent{
		{"t/a", "NULL", "read-error", testCollector("t/a", "r")},
		{"t/a", "read-error", "NULL", testGone()},
	}
	if got := testSourceEventsAfter(t, conn, "dev", &dev); !reflect.DeepEqual(got, want) {
		t.Errorf("dev = %+v, want %+v", got, want)
	}
}

// The events are stored, so another store over the database records nothing for
// the same states; at is the store's clock.
func TestSourceStatesAfterReopening(t *testing.T) {
	url := pgtest.URL(t)
	first := testPGOpenClock(t, url, testPGFixedClock)
	states := []store.SourceStatus{testStatus("t/a", model.SourceConnected, "")}
	if err := first.SaveSourceStates(t.Context(), "lab", states); err != nil {
		t.Fatal(err)
	}
	first.Close()
	second := testPGOpenClock(t, url, testPGFixedClock)
	if err := second.SaveSourceStates(t.Context(), "lab", states); err != nil {
		t.Fatal(err)
	}
	events := testEventRows(t, pgtest.Conn(t, url), "")
	if len(events) != 1 {
		t.Fatalf("%d events, want 1", len(events))
	}
	if want := testPGFixedClock().Truncate(1000); !events[0].At.Equal(want) {
		t.Errorf("at = %v, want %v", events[0].At, want)
	}
}

func TestSourceStatesCanceled(t *testing.T) {
	s, url := testOpen(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := s.SaveSourceStates(ctx, "lab", []store.SourceStatus{testStatus("t/a", model.SourceConnected, "")})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if got := testEventRows(t, pgtest.Conn(t, url), ""); len(got) != 0 {
		t.Errorf("%d events after a canceled save", len(got))
	}
}
