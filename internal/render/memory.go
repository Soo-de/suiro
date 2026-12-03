package render

import (
	"os"
	"runtime/debug"
	"runtime/metrics"
	"time"
)

const (
	watchInterval = 10 * time.Millisecond
	// dataHeadroom keeps the kernel's limit above the watchdog's, which
	// reports the cause; it only catches growth between two looks.
	dataHeadroom = 64 << 20
)

// limitMemory bounds the calling process to limit bytes (above zero): the
// process exits with exitMemory once the Go runtime holds more.
func limitMemory(limit int64) error {
	debug.SetMemoryLimit(limit / 4 * 3)
	if !raceEnabled { // the race detector's own memory would hit the limit
		if err := limitData(uint64(limit) + dataHeadroom); err != nil { //nolint:gosec // above zero
			return err
		}
	}
	go watchMemory(uint64(limit)) //nolint:gosec // above zero
	return nil
}

func watchMemory(limit uint64) {
	samples := []metrics.Sample{
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
	}
	for range time.Tick(watchInterval) {
		metrics.Read(samples)
		if samples[0].Value.Uint64()-samples[1].Value.Uint64() > limit {
			os.Exit(exitMemory)
		}
	}
}
