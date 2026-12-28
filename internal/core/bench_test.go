package core_test

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

func benchRead(b *testing.B, file string) string {
	b.Helper()
	data, err := os.ReadFile("testdata/bench/" + file) //nolint:gosec // the names are the constants below
	if err != nil {
		b.Fatal(err)
	}
	return string(data)
}

// benchBundle instantiates the named namespace template for the given number of
// team namespaces, beside kube-system and one cluster read.
func benchBundle(b *testing.B, template string, namespaces int) model.Bundle {
	b.Helper()
	manifests := benchRead(b, template)
	expectations := benchRead(b, "expectations.yaml")
	declaration := benchRead(b, "cluster.yaml")
	name := func(i int) string { return fmt.Sprintf("team-%02d", i%namespaces+1) }
	bundle := testutil.NewBundle("lab").Profile(testutil.LabProfile())
	declared := []string{strings.NewReplacer("${ns}", "kube-system", "${stage}", "system").Replace(declaration)}
	for i := range namespaces {
		stage := "dev"
		if (i+1)%2 == 1 {
			stage = "prod"
		}
		fill := strings.NewReplacer("${ns}", name(i), "${next}", name(i+1), "${stage}", stage)
		source := model.SourceID("bench/" + name(i))
		s := testutil.Snapshot(b, model.ReadKey{Source: source}, "manifests.yaml", fill.Replace(manifests))
		s = testutil.Expectations(b, s, model.ExpectationsFileName, fill.Replace(expectations))
		bundle.Git(s, name(i))
		declared = append(declared, fill.Replace(declaration))
	}
	system := testutil.Snapshot(b, model.ReadKey{Source: "bench/kube-system"}, "manifests.yaml",
		benchRead(b, "kube-system.yaml"))
	bundle.Git(system, "kube-system")
	cluster := testutil.Snapshot(b, model.ReadKey{Source: "cluster/bench"}, "namespaces.yaml",
		strings.Join(declared, "\n---\n"))
	bundle.Cluster(cluster)
	return bundle.Build(b)
}

func benchAnalyzer(b *testing.B) core.Analyzer {
	b.Helper()
	an, err := core.NewAnalyzer([]core.Adapter{k8s.New(), k8s.NewCluster()}, sets.NewIntervalSpace,
		core.Options{Limits: model.Limits{
			Endpoints:           1 << 20,
			Rules:               1 << 20,
			PrefixesPerEndpoint: 1 << 20,
			PortRangesPerPair:   1 << 20,
			Evaluations:         1 << 30,
		}})
	if err != nil {
		b.Fatal(err)
	}
	return an
}

// benchSizes are the team namespace counts every Analyze benchmark runs, so
// the plain and the dense template are measured at the same points.
var benchSizes = []struct {
	name       string
	namespaces int
}{{"small", 4}, {"large", 20}, {"xlarge", 50}, {"xxlarge", 100}}

func benchAnalyze(b *testing.B, template string) {
	for _, size := range benchSizes {
		b.Run(size.name, func(b *testing.B) {
			bundle, an := benchBundle(b, template, size.namespaces), benchAnalyzer(b)
			var out model.Analysis
			b.ReportAllocs()
			for b.Loop() {
				var err error
				if out, err = an.Analyze(context.Background(), bundle); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(out.Endpoints)), "endpoints")
			b.ReportMetric(float64(len(testutil.List(b, out).Paths)), "paths")
		})
	}
}

func BenchmarkAnalyze(b *testing.B) {
	benchAnalyze(b, "namespace.yaml")
}

// BenchmarkAnalyzeDense uses 15 workloads per namespace instead of 6.
func BenchmarkAnalyzeDense(b *testing.B) {
	benchAnalyze(b, "namespace-15.yaml")
}

// benchLive is the heap still in use after a collection.
func benchLive() uint64 {
	var stats runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}

// BenchmarkExplain measures a path detail whose environment has to be prepared
// (cold) and one whose environment is kept, with the memory that keeping costs.
func BenchmarkExplain(b *testing.B) {
	for _, size := range []struct {
		name       string
		namespaces int
	}{{"large", 20}, {"limit", benchNamespaces}} {
		b.Run(size.name, func(b *testing.B) {
			bundle, an := benchBundle(b, "namespace.yaml", size.namespaces), benchAnalyzer(b)
			out, err := an.Analyze(context.Background(), bundle)
			if err != nil {
				b.Fatal(err)
			}
			paths := testutil.List(b, out).Paths
			key := paths[len(paths)/2].Key
			explain := func(b *testing.B, bundle model.Bundle) {
				if _, err := an.Explain(context.Background(), bundle, key); err != nil {
					b.Fatal(err)
				}
			}
			b.Run("cold", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; b.Loop(); i++ {
					// Another name is another fingerprint, so nothing kept serves it.
					other := bundle
					other.Environment = fmt.Sprint("cold-", i)
					explain(b, other)
				}
			})
			b.Run("kept", func(b *testing.B) {
				an = benchAnalyzer(b)
				before := benchLive()
				explain(b, bundle)
				kept := float64(benchLive()) - float64(before)
				b.ReportAllocs()
				for b.Loop() {
					explain(b, bundle)
				}
				b.ReportMetric(kept/(1<<20), "live-MiB/env")
				b.ReportMetric(float64(len(out.Endpoints)), "endpoints")
			})
		})
	}
}
