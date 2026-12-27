package core_test

import (
	"context"
	"runtime"
	"runtime/metrics"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The namespaces of the larger bundle of every Before benchmark: 994 endpoints.
const benchNamespaces = 165

// BenchmarkAnalyzeBefore compares with the result of the same cluster one team
// namespace smaller.
func BenchmarkAnalyzeBefore(b *testing.B) { benchBefore(b, benchNamespaces-1, benchNamespaces) }

// BenchmarkAnalyzeBeforeSame compares with a result nothing differs from.
func BenchmarkAnalyzeBeforeSame(b *testing.B) { benchBefore(b, benchNamespaces, benchNamespaces) }

// BenchmarkAnalyzeBeforeNew compares with the result of one team namespace, so
// that nearly every path is new.
func BenchmarkAnalyzeBeforeNew(b *testing.B) { benchBefore(b, 1, benchNamespaces) }

// BenchmarkAnalyzeBeforeGone analyzes one team namespace against the result of
// all of them, so that nearly every path is gone.
func BenchmarkAnalyzeBeforeGone(b *testing.B) { benchBefore(b, benchNamespaces, 1) }

// BenchmarkVerdictChanges compares the two results of BenchmarkAnalyzeBefore
// after the fact.
func BenchmarkVerdictChanges(b *testing.B) {
	an := benchAnalyzer(b)
	before, err := an.Analyze(context.Background(), benchBundle(b, "namespace.yaml", benchNamespaces-1))
	if err != nil {
		b.Fatal(err)
	}
	before.ID = 1
	after, err := an.Analyze(context.Background(), benchBundle(b, "namespace.yaml", benchNamespaces))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := core.VerdictChanges(context.Background(), before, after); err != nil {
			b.Fatal(err)
		}
	}
}

// benchBefore analyzes the cluster of current team namespaces against the
// result of the one of previous, which the heap it reports includes: peak-heap-MB counts garbage
// not yet collected, peak-live-MB only what a collection found in use.
func benchBefore(b *testing.B, previousNamespaces, currentNamespaces int) {
	an := benchAnalyzer(b)
	previous, err := an.Analyze(context.Background(), benchBundle(b, "namespace.yaml", previousNamespaces))
	if err != nil {
		b.Fatal(err)
	}
	previous.ID = 1
	bundle := benchBundle(b, "namespace.yaml", currentNamespaces)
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
