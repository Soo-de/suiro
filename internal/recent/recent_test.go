package recent

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type value struct{}

func TestCacheKeepsTheLastFour(t *testing.T) {
	c := Cache[*value]{Bound: 4}
	loads := map[string]int{}
	get := func(key string) {
		t.Helper()
		_, err := c.Get(t.Context(), key, func(context.Context) (*value, error) {
			loads[key]++
			return &value{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// Reading 1 again makes 2 the one that 5 pushes out.
	for _, key := range []string{"1", "2", "3", "4", "1", "5", "1", "2"} {
		get(key)
	}
	if loads["1"] != 1 || loads["2"] != 2 {
		t.Errorf("loads = %v, want 1 once and 2 twice", loads)
	}
}

func TestCacheFailedAndCanceledLoads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := Cache[*value]{Bound: 4}
		release := make(chan struct{})
		broken := errors.New("broken")
		var wg sync.WaitGroup
		wg.Go(func() {
			_, err := c.Get(t.Context(), "1", func(context.Context) (*value, error) {
				<-release
				return nil, broken
			})
			if !errors.Is(err, broken) {
				t.Errorf("first load: %v", err)
			}
		})
		synctest.Wait()

		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := c.Get(canceled, "1", nil); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled waiter: %v", err)
		}
		again := func(context.Context) (*value, error) { return &value{}, nil }
		wg.Go(func() {
			if _, err := c.Get(t.Context(), "1", again); !errors.Is(err, broken) {
				t.Errorf("waiter of a failed load: %v", err)
			}
		})
		// The waiter has joined the load once it blocks.
		synctest.Wait()
		close(release)
		wg.Wait()
		if a, err := c.Get(t.Context(), "1", again); a == nil || err != nil {
			t.Errorf("load after a failed one: %v", err)
		}
	})
}

func TestCacheLoadsOnceForFiftyCallers(t *testing.T) {
	c := Cache[*value]{Bound: 4}
	var wg sync.WaitGroup
	// Only one load runs at a time per key, so the counter needs no lock.
	loads := 0
	for range 50 {
		wg.Go(func() {
			_, err := c.Get(t.Context(), "1", func(context.Context) (*value, error) {
				loads++
				time.Sleep(10 * time.Millisecond)
				return &value{}, nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if loads != 1 {
		t.Errorf("%d loads, want 1", loads)
	}
}
