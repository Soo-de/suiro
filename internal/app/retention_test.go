package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Soo-de/suiro/internal/store/postgres"
	"github.com/Soo-de/suiro/internal/store/postgres/pgtest"
)

const (
	testRetentionDone   = "expired results deleted"
	testRetentionFailed = "deleting expired results failed"
)

// testExpirer records its calls; answer gives the result of the n-th.
type testExpirer struct {
	mu     sync.Mutex
	at     []time.Time
	keeps  []postgres.Retention
	answer func(ctx context.Context, n int) (postgres.Deleted, error)
}

func (e *testExpirer) DeleteExpired(ctx context.Context, keep postgres.Retention) (postgres.Deleted, error) {
	e.mu.Lock()
	e.at, e.keeps = append(e.at, time.Now()), append(e.keeps, keep)
	n := len(e.at)
	e.mu.Unlock()
	if e.answer == nil {
		return postgres.Deleted{}, nil
	}
	return e.answer(ctx, n)
}

func (e *testExpirer) calls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.at)
}

// testRetentionRun starts runRetention and returns its end.
func testRetentionRun(ctx context.Context, e expirer, keep postgres.Retention, log *testServerLog) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		runRetention(ctx, e, keep, log.logger())
		close(done)
	}()
	return done
}

func testRetentionEnded(t *testing.T, done <-chan struct{}) {
	t.Helper()
	synctest.Wait()
	select {
	case <-done:
	default:
		t.Error("runRetention did not return once its context was done")
	}
}

func testRetentionWantCounts(t *testing.T, r map[string]any, want postgres.Deleted) {
	t.Helper()
	for key, n := range map[string]int64{
		"maps": want.Maps, "records": want.Records, "source_events": want.SourceEvents, "bodies": want.Bodies,
	} {
		if got, ok := r[key].(float64); !ok || got != float64(n) {
			t.Errorf("%s = %v, want %d in %v", key, r[key], n, r)
		}
	}
}

func TestRunRetentionAtOnceThenEveryDay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		keep := postgres.Retention{Maps: time.Hour, Events: 2 * time.Hour}
		e := &testExpirer{answer: func(_ context.Context, n int) (postgres.Deleted, error) {
			return postgres.Deleted{Maps: int64(n), Records: 2, SourceEvents: 3, Bodies: 4}, nil
		}}
		log := &testServerLog{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		done := testRetentionRun(ctx, e, keep, log)
		synctest.Wait()
		if n := e.calls(); n != 1 {
			t.Fatalf("%d runs at the start, want 1", n)
		}
		time.Sleep(24*time.Hour - time.Second)
		synctest.Wait()
		if n := e.calls(); n != 1 {
			t.Errorf("%d runs before a day passed, want 1", n)
		}
		time.Sleep(48*time.Hour + 2*time.Second)
		synctest.Wait()
		if n := e.calls(); n != 4 {
			t.Fatalf("%d runs after three days, want 4", n)
		}
		for i, at := range e.at {
			if got := at.Sub(start); got != time.Duration(i)*24*time.Hour {
				t.Errorf("run %d after %v", i, got)
			}
			if e.keeps[i] != keep {
				t.Errorf("run %d keeps %+v, want %+v", i, e.keeps[i], keep)
			}
		}
		lines := log.records(t, testRetentionDone)
		if len(lines) != 4 {
			t.Fatalf("%d lines, want 4: %v", len(lines), lines)
		}
		for i, r := range lines {
			if r["level"] != "INFO" {
				t.Errorf("level %v", r["level"])
			}
			testRetentionWantCounts(t, r, postgres.Deleted{Maps: int64(i + 1), Records: 2, SourceEvents: 3, Bodies: 4})
		}
		cancel()
		testRetentionEnded(t, done)
	})
}

// A failed run is logged with what it deleted, and the next one runs a day on.
func TestRunRetentionFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		part := postgres.Deleted{Maps: 50, Records: 1, SourceEvents: 0, Bodies: 7}
		e := &testExpirer{answer: func(_ context.Context, n int) (postgres.Deleted, error) {
			if n == 1 {
				return part, errors.New("the database is away")
			}
			return postgres.Deleted{}, nil
		}}
		log := &testServerLog{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := testRetentionRun(ctx, e, postgres.Retention{Maps: time.Hour}, log)
		synctest.Wait()
		failed := log.records(t, testRetentionFailed)
		if len(failed) != 1 || failed[0]["level"] != "ERROR" || failed[0]["err"] != "the database is away" {
			t.Fatalf("lines = %v, want one error with err", failed)
		}
		testRetentionWantCounts(t, failed[0], part)
		if got := log.records(t, testRetentionDone); len(got) != 0 {
			t.Errorf("a failed run also logs %v", got)
		}
		time.Sleep(24*time.Hour + time.Second)
		synctest.Wait()
		if n := e.calls(); n != 2 {
			t.Errorf("%d runs, want 2", n)
		}
		if got := log.records(t, testRetentionDone); len(got) != 1 {
			t.Errorf("lines = %v, want one for the second run", got)
		}
		cancel()
		testRetentionEnded(t, done)
	})
}

// A run cut short by the end of the server says nothing.
func TestRunRetentionSilentOnceDone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := &testExpirer{answer: func(ctx context.Context, _ int) (postgres.Deleted, error) {
			<-ctx.Done()
			return postgres.Deleted{Maps: 1}, ctx.Err()
		}}
		log := &testServerLog{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := testRetentionRun(ctx, e, postgres.Retention{Maps: time.Hour}, log)
		synctest.Wait()
		if n := e.calls(); n != 1 {
			t.Fatalf("%d runs, want 1", n)
		}
		cancel()
		testRetentionEnded(t, done)
		for _, msg := range []string{testRetentionDone, testRetentionFailed} {
			if got := log.records(t, msg); len(got) != 0 {
				t.Errorf("logged %v", got)
			}
		}
	})
}

// The live server over PostgreSQL deletes at its start unless both periods are
// 0; over the memory store it never does.
func TestServeLiveRetention(t *testing.T) {
	const day = 24 * time.Hour
	for name, c := range map[string]struct {
		postgres     bool
		maps, events time.Duration
		runs         bool
	}{
		"the defaults":  {true, 60 * day, 400 * day, true},
		"maps only":     {true, 60 * day, 0, true},
		"events only":   {true, 0, 400 * day, true},
		"both zero":     {true, 0, 0, false},
		"in the memory": {false, 60 * day, 400 * day, false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testLiveConfig(t, testLiveRegistrations("deploy"))
			cfg.Live.MapRetention, cfg.Live.EventRetention = c.maps, c.events
			if c.postgres {
				cfg.Live.DatabaseURL = pgtest.URL(t)
			}
			r := testLiveStoreStart(t, cfg)
			wait := time.Second
			if c.runs {
				wait = testLiveWait
			}
			var lines []map[string]any
			for deadline := time.Now().Add(wait); len(lines) == 0 && time.Now().Before(deadline); {
				time.Sleep(10 * time.Millisecond)
				lines = r.log.records(t, testRetentionDone)
			}
			if err := r.stop(t); err != nil {
				t.Errorf("serveLive returned %v, want nil", err)
			}
			if got := r.log.records(t, testRetentionFailed); len(got) != 0 {
				t.Errorf("a run failed: %v", got)
			}
			want := []int{0}
			if c.runs {
				want = []int{1}
				for _, line := range lines {
					testRetentionWantCounts(t, line, postgres.Deleted{})
				}
			}
			if n := len(r.log.records(t, testRetentionDone)); !slices.Contains(want, n) {
				t.Errorf("%d runs logged, want %v", n, want)
			}
		})
	}
}
