package recent

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// testKeptStore is a Cache whose values are their own sizes, and the number of
// times each key was built.
type testKeptStore struct {
	c      *Cache[int]
	builds map[string]int
}

func testKeptNewStore(c *Cache[int]) testKeptStore {
	return testKeptStore{c: c, builds: map[string]int{}}
}

func (s testKeptStore) get(t *testing.T, key string, size int) int {
	t.Helper()
	v, err := s.c.Get(t.Context(), key, func(context.Context) (int, error) {
		s.builds[key]++
		return size, nil
	})
	if err != nil {
		t.Fatalf("Get(%s): %v", key, err)
	}
	return v
}

// testKeptHas reports whether key is kept, by asking as a caller that has
// already left: it gets a kept value and starts nothing.
func testKeptHas(t *testing.T, c *Cache[int], key string) bool {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := c.Get(ctx, key, func(context.Context) (int, error) {
		t.Errorf("Get(%s) of an ended context built", key)
		return 0, nil
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("Get(%s): %v", key, err)
	}
	return err == nil
}

func wantKeptKeys(t *testing.T, c *Cache[int], keys []string, kept ...string) {
	t.Helper()
	var got []string
	for _, key := range keys {
		if testKeptHas(t, c, key) {
			got = append(got, key)
		}
	}
	if !slices.Equal(got, kept) {
		t.Errorf("kept %v, want %v", got, kept)
	}
}

func TestKeptValueIsNotBuiltAgain(t *testing.T) {
	s := testKeptNewStore(&Cache[int]{Bound: 4})
	for range 3 {
		if v := s.get(t, "a", 5); v != 5 {
			t.Errorf("value %d, want 5", v)
		}
	}
	if s.builds["a"] != 1 {
		t.Errorf("%d builds, want 1", s.builds["a"])
	}
}

func TestKeptFailedBuildIsNotKept(t *testing.T) {
	broken := errors.New("broken")
	for name, build := range map[string]func(context.Context) (int, error){
		"failed":    func(context.Context) (int, error) { return 1, broken },
		"cancelled": func(context.Context) (int, error) { return 1, context.Canceled },
		"out of time": func(ctx context.Context) (int, error) {
			<-ctx.Done()
			return 1, ctx.Err()
		},
		"panicked": func(context.Context) (int, error) { panic("broken") },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := testKeptNewStore(&Cache[int]{Bound: 4})
				if _, err := s.c.Get(t.Context(), "a", build); err == nil {
					t.Fatal("no error")
				}
				if testKeptHas(t, s.c, "a") {
					t.Error("the failed build was kept")
				}
				if v := s.get(t, "a", 2); v != 2 || s.builds["a"] != 1 {
					t.Errorf("next caller got %d with %d builds, want its own", v, s.builds["a"])
				}
			})
		})
	}
}

func TestKeptBuildOutlivesEveryCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &Cache[int]{Bound: 4}
		release := make(chan struct{})
		build := func(ctx context.Context) (int, error) {
			<-release
			return 8, ctx.Err()
		}
		var cancels []context.CancelFunc
		var callers []<-chan testKeptResult
		for range 3 {
			ctx, cancel := context.WithCancel(t.Context())
			cancels = append(cancels, cancel)
			callers = append(callers, testKeptGo(ctx, c.Get, "a", build))
		}
		for _, cancel := range cancels {
			cancel()
		}
		for _, out := range callers {
			wantKeptResult(t, "a caller that left", out, 0, context.Canceled)
		}
		close(release)
		synctest.Wait()
		v, err := c.Get(t.Context(), "a", func(context.Context) (int, error) {
			t.Error("built again")
			return 0, nil
		})
		if v != 8 || err != nil {
			t.Errorf("got %d, %v; want the abandoned build's 8", v, err)
		}
	})
}

func TestKeptBound(t *testing.T) {
	size := func(v int) int { return v }
	type ask struct {
		key  string
		size int
	}
	keys := []string{"a", "b", "c", "d"}
	for name, tt := range map[string]struct {
		bound int
		size  func(int) int
		asks  []ask
		kept  []string
	}{
		"all fit": {bound: 10, size: size,
			asks: []ask{{"a", 4}, {"b", 6}}, kept: []string{"a", "b"}},
		"one over": {bound: 10, size: size,
			asks: []ask{{"a", 4}, {"b", 6}, {"c", 1}}, kept: []string{"b", "c"}},
		"a get is a use": {bound: 10, size: size,
			asks: []ask{{"a", 4}, {"b", 6}, {"a", 4}, {"c", 1}}, kept: []string{"a", "c"}},
		"several go until the rest fits": {bound: 10, size: size,
			asks: []ask{{"a", 3}, {"b", 3}, {"c", 3}, {"d", 7}}, kept: []string{"c", "d"}},
		"one larger than the bound is kept alone": {bound: 10, size: size,
			asks: []ask{{"a", 3}, {"b", 3}, {"c", 25}}, kept: []string{"c"}},
		"and goes for the next one": {bound: 10, size: size,
			asks: []ask{{"a", 25}, {"b", 3}}, kept: []string{"b"}},
		"without Size each counts one": {bound: 2,
			asks: []ask{{"a", 100}, {"b", 100}, {"c", 100}}, kept: []string{"b", "c"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := testKeptNewStore(&Cache[int]{Bound: tt.bound, Size: tt.size})
			for _, a := range tt.asks {
				s.get(t, a.key, a.size)
			}
			wantKeptKeys(t, s.c, keys, tt.kept...)
		})
	}
}

func TestKeptIdleTime(t *testing.T) {
	// Each step waits and then asks, and builds tells whether that built.
	type step struct {
		after time.Duration
		built bool
	}
	for name, tt := range map[string]struct {
		idle  time.Duration
		steps []step
	}{
		"every use starts the time again": {idle: time.Hour, steps: []step{
			{0, true}, {50 * time.Minute, false}, {50 * time.Minute, false}, {61 * time.Minute, true}}},
		"kept just before": {idle: time.Hour, steps: []step{{0, true}, {time.Hour - time.Second, false}}},
		"dropped just after": {idle: time.Hour, steps: []step{
			{0, true}, {time.Hour + time.Second, true}, {time.Hour - time.Second, false}}},
		"no limit": {steps: []step{{0, true}, {1000 * time.Hour, false}}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := testKeptNewStore(&Cache[int]{Bound: 4, Idle: tt.idle})
				for i, step := range tt.steps {
					time.Sleep(step.after)
					synctest.Wait()
					before := s.builds["a"]
					s.get(t, "a", 1)
					if built := s.builds["a"] > before; built != step.built {
						t.Errorf("step %d: built %t, want %t", i, built, step.built)
					}
				}
			})
		})
	}
}

// The idle time of a value that was pushed out or dropped does not end the one
// built after it under the same key.
func TestKeptIdleTimeOfAReplacedValue(t *testing.T) {
	for name, remove := range map[string]func(*testing.T, testKeptStore){
		"pushed out": func(t *testing.T, s testKeptStore) { s.get(t, "b", 1) },
		"dropped":    func(_ *testing.T, s testKeptStore) { s.c.Drop("a") },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := testKeptNewStore(&Cache[int]{Bound: 1, Idle: time.Hour})
				s.get(t, "a", 1)
				remove(t, s)
				time.Sleep(50 * time.Minute)
				s.get(t, "a", 1)
				time.Sleep(50 * time.Minute)
				synctest.Wait()
				s.get(t, "a", 1)
				if s.builds["a"] != 2 {
					t.Errorf("%d builds, want 2", s.builds["a"])
				}
			})
		})
	}
}

func TestKeptDrop(t *testing.T) {
	c := &Cache[*int]{Bound: 2}
	builds := 0
	get := func(key string) *int {
		t.Helper()
		v, err := c.Get(t.Context(), key, func(context.Context) (*int, error) {
			builds++
			n := builds
			return &n, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	c.Drop("never asked")
	first, other := get("a"), get("b")
	c.Drop("a")
	// The dropped value no longer takes room: b stays when a comes back.
	second := get("a")
	if second == first || *second != 3 {
		t.Errorf("after Drop got %d, want a new build", *second)
	}
	if *first != 1 {
		t.Errorf("the returned value changed to %d", *first)
	}
	if get("b") != other || builds != 3 {
		t.Errorf("%d builds, want b still kept after 3", builds)
	}
}
