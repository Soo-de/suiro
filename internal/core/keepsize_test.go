package core

import (
	"math"
	"testing"
	"time"
)

func TestKeptSizeFollowsTheMemoryLimit(t *testing.T) {
	const mib = 1 << 20
	for name, tt := range map[string]struct {
		limit int64
		want  int
	}{
		"the chart's default": {900 * mib, 28000},
		"four times that":     {3600 * mib, 112000},
		"half of it":          {450 * mib, 14000},
		"no limit":            {math.MaxInt64, 28000},
	} {
		t.Run(name, func(t *testing.T) {
			if got := keptSize(tt.limit); got != tt.want {
				t.Errorf("keptSize(%d) = %d, want %d", tt.limit, got, tt.want)
			}
		})
	}
	if keptIdle != time.Hour {
		t.Errorf("keptIdle = %v, want 1h", keptIdle)
	}
}
