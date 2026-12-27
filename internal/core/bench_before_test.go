package core_test

import (
	"context"
	"runtime"
	"runtime/metrics"
	"testing"
	"time"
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
	var endpoints, paths, changes int
	runtime.GC()
	peaks := benchPeaks()
	b.ReportAllocs()
	for b.Loop() {
		// A result that outlived its iteration would add to the next one's peak.
		out, err := an.Analyze(context.Background(), bundle)
		if err != nil {
			b.Fatal(err)
		}
		endpoints, paths, changes = len(out.Endpoints), len(out.Paths), len(out.Changes)
	}
	heap, live := peaks()
	b.ReportMetric(float64(heap)/(1<<20), "peak-heap-MB")
	b.ReportMetric(float64(live)/(1<<20), "peak-live-MB")
	b.ReportMetric(float64(endpoints), "endpoints")
	b.ReportMetric(float64(paths), "paths")
	b.ReportMetric(float64(changes), "changes")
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
