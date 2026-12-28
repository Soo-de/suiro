package recent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// testKeptResult is what one call returned.
type testKeptResult struct {
	value int
	err   error
}

// testKeptCall is Runs.Do or Cache.Get.
type testKeptCall func(context.Context, string, func(context.Context) (int, error)) (int, error)

// testKeptCalls returns both, each over state of its own. Call it inside the
// synctest bubble.
func testKeptCalls() map[string]func() testKeptCall {
	return map[string]func() testKeptCall{
		"runs":  func() testKeptCall { return new(Runs[int]).Do },
		"cache": func() testKeptCall { return (&Cache[int]{Bound: 4}).Get },
	}
}

// testKeptGo calls in a goroutine and returns once everything is blocked, so
// that the caller has either joined a run or left.
func testKeptGo(ctx context.Context, call testKeptCall, key string,
	run func(context.Context) (int, error)) <-chan testKeptResult {
	out := make(chan testKeptResult, 1)
	go func() {
		v, err := call(ctx, key, run)
		out <- testKeptResult{v, err}
	}()
	synctest.Wait()
	return out
}

// testKeptReturning is a run that counts itself and returns v and err once
// release is closed.
func testKeptReturning(started *int, release <-chan struct{}, v int, err error) func(context.Context) (int, error) {
	var mu sync.Mutex
	return func(context.Context) (int, error) {
		mu.Lock()
		*started++
		mu.Unlock()
		<-release
		return v, err
	}
}

func wantKeptResult(t *testing.T, who string, out <-chan testKeptResult, v int, err error) {
	t.Helper()
	synctest.Wait()
	select {
	case r := <-out:
		if !errors.Is(r.err, err) || (err == nil && r.value != v) {
			t.Errorf("%s: got %d, %v; want %d, %v", who, r.value, r.err, v, err)
		}
	default:
		t.Errorf("%s has not returned", who)
	}
}

func wantKeptWaiting(t *testing.T, who string, out <-chan testKeptResult) {
	t.Helper()
	synctest.Wait()
	select {
	case r := <-out:
		t.Errorf("%s returned %d, %v while its run goes on", who, r.value, r.err)
	default:
	}
}

func TestKeptCallersShareOneRun(t *testing.T) {
	broken := errors.New("broken")
	for name, newCall := range testKeptCalls() {
		for outcome, err := range map[string]error{"value": nil, "error": broken} {
			t.Run(name+", "+outcome, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					call := newCall()
					release, other := make(chan struct{}), make(chan struct{})
					ones, twos := 0, 0
					var shared []<-chan testKeptResult
					for range 10 {
						shared = append(shared, testKeptGo(t.Context(), call, "1",
							testKeptReturning(&ones, release, 1, err)))
					}
					two := testKeptGo(t.Context(), call, "2", testKeptReturning(&twos, other, 2, nil))
					if ones != 1 || twos != 1 {
						t.Errorf("%d runs of key 1 and %d of key 2, want one each", ones, twos)
					}
					// Key 2 ends while key 1 is still running.
					close(other)
					wantKeptResult(t, "key 2", two, 2, nil)
					wantKeptWaiting(t, "key 1", shared[0])
					close(release)
					for _, out := range shared {
						wantKeptResult(t, "key 1", out, 1, err)
					}
					if ones != 1 {
						t.Errorf("%d runs of key 1, want 1", ones)
					}
				})
			})
		}
	}
}

func TestKeptLeavingCallerDoesNotStopTheRun(t *testing.T) {
	leaving := map[string]struct {
		context func(context.Context) (context.Context, context.CancelFunc)
		err     error
	}{
		"cancelled": {context.WithCancel, context.Canceled},
		"deadline": {func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, time.Second)
		}, context.DeadlineExceeded},
	}
	type key struct{}
	for name, newCall := range testKeptCalls() {
		for how, tt := range leaving {
			t.Run(name+", "+how, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					call := newCall()
					release := make(chan struct{})
					var runCtx context.Context
					run := func(ctx context.Context) (int, error) {
						runCtx = ctx
						<-release
						return 7, ctx.Err()
					}
					ctx, cancel := tt.context(context.WithValue(t.Context(), key{}, "kept"))
					defer cancel()
					first := testKeptGo(ctx, call, "1", run)
					second := testKeptGo(t.Context(), call, "1", run)
					if errors.Is(tt.err, context.Canceled) {
						cancel()
					} else {
						time.Sleep(2 * time.Second)
					}
					wantKeptResult(t, "the leaving caller", first, 0, tt.err)
					wantKeptWaiting(t, "the other caller", second)
					if err := runCtx.Err(); err != nil {
						t.Errorf("the run's context ended with its caller: %v", err)
					}
					if runCtx.Value(key{}) != "kept" {
						t.Error("the run's context lost the caller's values")
					}
					close(release)
					wantKeptResult(t, "the other caller", second, 7, nil)
				})
			})
		}
	}
}

func TestKeptRunEndsAfterOneMinute(t *testing.T) {
	gaveUp := errors.New("gave up")
	for name, newCall := range testKeptCalls() {
		for outcome, err := range map[string]error{"value": nil, "error": gaveUp} {
			t.Run(name+", "+outcome, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					call := newCall()
					start := time.Now()
					var ended time.Duration
					run := func(ctx context.Context) (int, error) {
						if at, ok := ctx.Deadline(); !ok || at.Sub(start) != time.Minute {
							t.Errorf("deadline %v after the start, set %t; want 1m", at.Sub(start), ok)
						}
						<-ctx.Done()
						ended = time.Since(start)
						return 3, err
					}
					// A caller's own deadline, shorter or longer, is not the run's.
					ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
					defer cancel()
					first := testKeptGo(ctx, call, "1", run)
					time.Sleep(40 * time.Second)
					second := testKeptGo(t.Context(), call, "1", run)
					time.Sleep(19 * time.Second)
					wantKeptWaiting(t, "first", first)
					time.Sleep(time.Second)
					wantKeptResult(t, "first", first, 3, err)
					wantKeptResult(t, "second", second, 3, err)
					if ended != time.Minute {
						t.Errorf("the run's context ended after %v, want 1m", ended)
					}
				})
			})
		}
	}
}

func TestKeptRunsAgainAfterARunEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r Runs[int]
		broken := errors.New("broken")
		for i, err := range []error{nil, nil, broken, nil} {
			v, got := r.Do(t.Context(), "1", func(context.Context) (int, error) { return i, err })
			if v != i && err == nil || !errors.Is(got, err) {
				t.Errorf("call %d: %d, %v; want its own run's %d, %v", i, v, got, i, err)
			}
		}
	})
}

func TestKeptPanicIsTheCallersError(t *testing.T) {
	for name, newCall := range testKeptCalls() {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				call := newCall()
				release := make(chan struct{})
				run := func(context.Context) (int, error) {
					<-release
					panic("testKeptBoom")
				}
				callers := []<-chan testKeptResult{
					testKeptGo(t.Context(), call, "1", run),
					testKeptGo(t.Context(), call, "1", run),
				}
				close(release)
				synctest.Wait()
				for i, out := range callers {
					r := <-out
					if r.err == nil {
						t.Fatalf("caller %d: no error from a run that panicked", i)
					}
					// The panic value, and a stack that leads to where it was raised.
					for _, part := range []string{"testKeptBoom", "runs_test.go"} {
						if !strings.Contains(r.err.Error(), part) {
							t.Errorf("caller %d: error %q does not name %q", i, r.err, part)
						}
					}
				}
				v, err := call(t.Context(), "1", func(context.Context) (int, error) { return 9, nil })
				if v != 9 || err != nil {
					t.Errorf("after a panic: %d, %v; want a new run", v, err)
				}
			})
		})
	}
}

func TestKeptEndedCallerStartsNoRun(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	for name, newCall := range testKeptCalls() {
		for how, ctx := range map[string]context.Context{"cancelled": canceled, "expired": expired} {
			t.Run(name+", "+how, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					call := newCall()
					started := false
					_, err := call(ctx, "1", func(context.Context) (int, error) {
						started = true
						return 1, nil
					})
					synctest.Wait()
					if !errors.Is(err, ctx.Err()) {
						t.Errorf("error %v, want %v", err, ctx.Err())
					}
					if started {
						t.Error("a run started for a caller that had left")
					}
				})
			})
		}
	}
}
