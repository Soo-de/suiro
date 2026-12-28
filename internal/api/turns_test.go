package api

import (
	"context"
	"errors"
	"math"
	"testing"
	"testing/synctest"
	"time"
)

func TestKeptSummaryTurns(t *testing.T) {
	const mib = 1 << 20
	for name, tt := range map[string]struct {
		limit      int64
		cpus, want int
	}{
		"the chart's default":       {900 * mib, 16, 2},
		"one per 450 MiB":           {3600 * mib, 16, 8},
		"no more than the CPUs":     {3600 * mib, 4, 4},
		"no limit":                  {math.MaxInt64, 16, 2},
		"at least two":              {100 * mib, 16, 2},
		"at least two on one CPU":   {3600 * mib, 1, 2},
		"a little under three":      {1349 * mib, 16, 2},
		"three":                     {1350 * mib, 16, 3},
		"no limit and many CPUs":    {math.MaxInt64, 128, 2},
		"small limit and many CPUs": {340 * mib, 128, 2},
	} {
		t.Run(name, func(t *testing.T) {
			if got := summaryTurns(tt.limit, tt.cpus); got != tt.want {
				t.Errorf("summaryTurns(%d, %d) = %d, want %d", tt.limit, tt.cpus, got, tt.want)
			}
		})
	}
	if keptEdges != 100_000 {
		t.Errorf("keptEdges = %d, want 100000", keptEdges)
	}
}

func TestKeptTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		turn := make(turns, 2)
		for range 2 {
			if err := turn.take(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := turn.take(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("take with none free: %v, want the context's error", err)
		}
		taken := make(chan error, 1)
		go func() { taken <- turn.take(t.Context()) }()
		synctest.Wait()
		select {
		case err := <-taken:
			t.Fatalf("a third turn: %v", err)
		default:
		}
		turn.give()
		if err := <-taken; err != nil {
			t.Errorf("take after give: %v", err)
		}
	})
}
