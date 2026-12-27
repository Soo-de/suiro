package core_test

import (
	"context"
	"runtime"
	"runtime/metrics"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/testutil"
)

// BenchmarkAnalyzeBefore compares with the result of the same cluster one team
// namespace smaller, which the heap it reports includes: peak-heap-MB counts
// garbage not yet collected, peak-live-MB only what a collection found in use.
func BenchmarkAnalyzeBefore(b *testing.B) {
	const namespaces = 165 // 994 endpoints
	an := benchAnalyzer(b)
	previous, err := an.Analyze(context.Background(), benchBundle(b, "namespace.yaml", namespaces-1))
	if err != nil {
		b.Fatal(err)
	}
	previous.ID = 1
	bundle := benchBundle(b, "namespace.yaml", namespaces)
	bundle.Before = &previous
	runtime.GC()
	peaks := benchPeaks()
	b.ReportAllocs()
	for b.Loop() {
		// A result that outlived its iteration would add to the next one's peak.
		if _, err := an.Analyze(context.Background(), bundle); err != nil {
			b.Fatal(err)
		}
	}
	heap, live := peaks()
	// Counted from one more run, so that reading the rows is in neither peak.
	out, err := an.Analyze(context.Background(), bundle)
	if err != nil {
		b.Fatal(err)
	}
	listed := testutil.List(b, out)
	b.ReportMetric(float64(heap)/(1<<20), "peak-heap-MB")
	b.ReportMetric(float64(live)/(1<<20), "peak-live-MB")
	b.ReportMetric(float64(len(listed.Endpoints)), "endpoints")
	b.ReportMetric(float64(len(listed.Paths)), "paths")
	b.ReportMetric(float64(len(listed.Changes)), "changes")
}

// benchPeaks samples the heap every millisecond until the function it returns
// is called, which gives the largest sizes seen.
func benchPeaks() func() (heap, live uint64) {
	samples := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/gc/heap/live:bytes"}}
	stop, done := make(chan struct{}), make(chan struct{})
	var heap, live uint64
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			metrics.Read(samples)
			heap, live = max(heap, samples[0].Value.Uint64()), max(live, samples[1].Value.Uint64())
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	}()
	return func() (uint64, uint64) {
		close(stop)
		<-done
		return heap, live
	}
}
