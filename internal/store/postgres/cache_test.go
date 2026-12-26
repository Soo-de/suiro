package postgres

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store/packed"
)

func TestCacheKeepsTheLastFour(t *testing.T) {
	var c cache
	loads := map[model.AnalysisID]int{}
	get := func(id model.AnalysisID) {
		t.Helper()
		_, err := c.get(t.Context(), id, func() (*packed.Analysis, error) {
			loads[id]++
			return &packed.Analysis{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// Reading 1 again makes 2 the one that 5 pushes out.
	for _, id := range []model.AnalysisID{1, 2, 3, 4, 1, 5, 1, 2} {
		get(id)
	}
	if loads[1] != 1 || loads[2] != 2 {
		t.Errorf("loads = %v, want 1 once and 2 twice", loads)
	}
}

func TestCacheFailedAndCanceledLoads(t *testing.T) {
	var c cache
	started, release := make(chan struct{}), make(chan struct{})
	broken := errors.New("broken")
	var wg sync.WaitGroup
	wg.Go(func() {
		_, err := c.get(t.Context(), 1, func() (*packed.Analysis, error) {
			close(started)
			<-release
			return nil, broken
		})
		if !errors.Is(err, broken) {
			t.Errorf("first load: %v", err)
		}
	})
	<-started

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.get(canceled, 1, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled waiter: %v", err)
	}
	wg.Go(func() {
		a, err := c.get(t.Context(), 1, func() (*packed.Analysis, error) { return &packed.Analysis{}, nil })
		if a == nil || err != nil {
			t.Errorf("waiter of a failed load: %v", err)
		}
	})
	close(release)
	wg.Wait()
}
