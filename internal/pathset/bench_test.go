package pathset_test

// Sizes of the packed form beside the rows it replaces. BenchmarkEngine and
// BenchmarkEngineClose run the engine over internal/core/testdata/bench;
// BenchmarkSynthetic and BenchmarkSyntheticClose use generated rows. Run with
//
//	go test ./internal/pathset -run '^$' -bench . -benchtime 3x -timeout 60m

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/testutil"
)

// split groups two PathKey-ordered lists by source.
func split(paths []model.Path, changes []model.Change) []pathset.Source {
	var out []pathset.Source
	for len(paths) > 0 || len(changes) > 0 {
		var s pathset.Source
		switch {
		case len(changes) == 0:
			s.Key = paths[0].Key.Source
		case len(paths) == 0:
			s.Key = changes[0].Key.Source
		default:
			s.Key = min(paths[0].Key.Source, changes[0].Key.Source)
		}
		n := 0
		for n < len(paths) && paths[n].Key.Source == s.Key {
			n++
		}
		s.Paths, paths = paths[:n], paths[n:]
		n = 0
		for n < len(changes) && changes[n].Key.Source == s.Key {
			n++
		}
		s.Changes, changes = changes[:n], changes[n:]
		out = append(out, s)
	}
	return out
}

func write(b *testing.B, sources []pathset.Source) pathset.Set {
	b.Helper()
	w := pathset.NewWriter(model.Analysis{})
	for _, s := range sources {
		if err := w.Add(s.Key, s.Paths, s.Changes); err != nil {
			b.Fatal(err)
		}
	}
	set, err := w.Finish()
	if err != nil {
		b.Fatal(err)
	}
	return set
}

// plainSize is the decompressed size an envelope states.
func plainSize(data []byte, header int) int {
	n, _ := binary.Uvarint(data[header:])
	return int(n) //nolint:gosec // written by this package
}

func heap() float64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return float64(m.HeapAlloc)
}

// weights is what one analysis takes, as rows and packed.
type weights struct {
	json, plain, packed, dictPlain, dictPacked int
	rows, stored, opened                       float64
	// largest is the packet of the most bytes.
	largest int
}

func encodedSizes(b *testing.B, sources []pathset.Source, set pathset.Set) weights {
	b.Helper()
	size := func(v any) int {
		data, err := json.Marshal(v)
		if err != nil {
			b.Fatal(err)
		}
		return len(data)
	}
	w := weights{dictPlain: plainSize(set.Dictionary, 1), dictPacked: len(set.Dictionary)}
	for i, s := range sources {
		for _, p := range s.Paths {
			w.json += size(p)
		}
		for _, c := range s.Changes {
			w.json += size(c)
		}
		w.plain += plainSize(set.Packets[i].Data, 1)
		w.packed += len(set.Packets[i].Data)
		if len(set.Packets[i].Data) > len(set.Packets[w.largest].Data) {
			w.largest = i
		}
	}
	return w
}

// weighRows returns the sizes of a fresh copy and drops it.
func weighRows(b *testing.B, make func(*testing.B) []pathset.Source) weights {
	b.Helper()
	before := heap()
	sources := make(b)
	rows := heap() - before
	w := encodedSizes(b, sources, write(b, sources))
	w.rows = rows
	return w
}

// measure runs the benchmarks of one analysis. make returns a fresh copy on
// every call, so that its memory can be weighed by dropping it.
func measure(b *testing.B, make func(*testing.B) []pathset.Source) {
	b.Helper()
	w := weighRows(b, make)

	// The packed form is weighed with the rows gone.
	before := heap()
	set := write(b, make(b))
	w.stored = heap() - before
	d, err := pathset.Open(set.Format, set.Dictionary)
	if err != nil {
		b.Fatal(err)
	}
	w.opened = heap() - before - w.stored

	b.Run("size", func(b *testing.B) {
		for b.Loop() {
		}
		b.ReportMetric(0, "ns/op")
		b.ReportMetric(float64(d.Totals().Packets), "sources")
		b.ReportMetric(float64(d.Totals().Paths), "paths")
		b.ReportMetric(float64(d.Totals().Changes), "changes")
		b.ReportMetric(float64(w.json), "json-B")
		b.ReportMetric(float64(w.plain), "packets-plain-B")
		b.ReportMetric(float64(w.packed), "packets-B")
		b.ReportMetric(float64(w.dictPlain), "dict-plain-B")
		b.ReportMetric(float64(w.dictPacked), "dict-B")
		b.ReportMetric(w.rows, "rows-live-B")
		b.ReportMetric(w.stored, "packed-live-B")
		b.ReportMetric(w.opened, "opened-dict-live-B")
	})
	b.Run("write", func(b *testing.B) {
		in := make(b)
		b.ReportAllocs()
		for b.Loop() {
			write(b, in)
		}
	})
	b.Run("open", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := pathset.Open(set.Format, set.Dictionary); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("read-one", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, _, err := d.Read(set.Packets[w.largest]); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("walk", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			err := d.Walk(set.Packets, func(model.EndpointKey, []model.Path, []model.Change) error { return nil })
			if err != nil {
				b.Fatal(err)
			}
		}
	})
}

func benchRead(b *testing.B, file string) string {
	b.Helper()
	data, err := os.ReadFile("../core/testdata/bench/" + file) //nolint:gosec // the names are constants
	if err != nil {
		b.Fatal(err)
	}
	return string(data)
}

// withoutPolicies drops a template's NetworkPolicies.
func withoutPolicies(manifests string) string {
	docs := slices.DeleteFunc(strings.Split(manifests, "\n---\n"), func(d string) bool {
		return strings.Contains(d, "kind: NetworkPolicy")
	})
	return strings.Join(docs, "\n---\n")
}

const denyAll = `
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: close, namespace: "${ns}"}
spec:
  podSelector: {}
  policyTypes: [Ingress, Egress]
`

// bundle is the core benchmarks' input: the namespace template for the given
// number of team namespaces, beside kube-system and one cluster read. open
// drops the policies; closed then adds one deny-all to the namespaces it picks.
func bundle(b *testing.B, template string, namespaces int, open bool, closed func(int) bool, before *model.Analysis) model.Bundle {
	b.Helper()
	manifests := benchRead(b, template)
	system := benchRead(b, "kube-system.yaml")
	expectations := benchRead(b, "expectations.yaml")
	declaration := benchRead(b, "cluster.yaml")
	if open {
		manifests = withoutPolicies(manifests)
	}
	name := func(i int) string { return fmt.Sprintf("team-%02d", i%namespaces+1) }
	x := testutil.NewBundle("lab").Profile(testutil.LabProfile())
	declared := []string{strings.NewReplacer("${ns}", "kube-system", "${stage}", "system").Replace(declaration)}
	for i := range namespaces {
		stage := "dev"
		if (i+1)%2 == 1 {
			stage = "prod"
		}
		fill := strings.NewReplacer("${ns}", name(i), "${next}", name(i+1), "${stage}", stage)
		doc := manifests
		if closed != nil && closed(i) {
			doc += denyAll
		}
		source := model.SourceID("bench/" + name(i))
		s := testutil.Snapshot(b, model.ReadKey{Source: source}, "manifests.yaml", fill.Replace(doc))
		s = testutil.Expectations(b, s, model.ExpectationsFileName, fill.Replace(expectations))
		x.Git(s, name(i))
		declared = append(declared, fill.Replace(declaration))
	}
	x.Git(testutil.Snapshot(b, model.ReadKey{Source: "bench/kube-system"}, "manifests.yaml", system), "kube-system")
	x.Cluster(testutil.Snapshot(b, model.ReadKey{Source: "cluster/bench"}, "namespaces.yaml", strings.Join(declared, "\n---\n")))
	if before != nil {
		x.Before(before)
	}
	return x.Build(b)
}

func analyze(b *testing.B, in model.Bundle) model.Analysis {
	b.Helper()
	an, err := core.NewAnalyzer([]core.Adapter{k8s.New(), k8s.NewCluster()}, sets.NewIntervalSpace,
		core.Options{Limits: model.Limits{
			Endpoints: 1 << 20, Rules: 1 << 20, PrefixesPerEndpoint: 1 << 20,
			PortRangesPerPair: 1 << 20, Evaluations: 1 << 30,
		}})
	if err != nil {
		b.Fatal(err)
	}
	out, err := an.Analyze(context.Background(), in)
	if err != nil {
		b.Fatal(err)
	}
	return out
}

// BenchmarkEngine packs real engine output. The sizes are the core
// benchmarks', and one of about 1,000 endpoints.
func BenchmarkEngine(b *testing.B) {
	for _, c := range []struct {
		name, template string
		namespaces     int
	}{
		{"small", "namespace.yaml", 4},
		{"large", "namespace.yaml", 20},
		{"xlarge", "namespace.yaml", 50},
		{"xxlarge", "namespace.yaml", 100},
		{"1000-endpoints", "namespace.yaml", 166},
		{"dense-xxlarge", "namespace-15.yaml", 100},
	} {
		b.Run(c.name, func(b *testing.B) {
			measure(b, func(b *testing.B) []pathset.Source {
				return split(testutil.List(b, analyze(b, bundle(b, c.template, c.namespaces, false, nil, nil))).Paths, nil)
			})
		})
	}
}

// BenchmarkEngineClose packs the engine's changes when one deny-all policy
// closes a namespace of an otherwise open cluster, and when the same policy is
// in every namespace.
func BenchmarkEngineClose(b *testing.B) {
	for _, c := range []struct {
		name       string
		namespaces int
		closed     func(int) bool
	}{
		{"namespace/xxlarge", 100, func(i int) bool { return i == 0 }},
		{"everything/large", 20, func(int) bool { return true }},
		{"everything/xxlarge", 100, func(int) bool { return true }},
		{"namespace/1000-endpoints", 166, func(i int) bool { return i == 0 }},
		{"everything/1000-endpoints", 166, func(int) bool { return true }},
	} {
		b.Run(c.name, func(b *testing.B) {
			measure(b, func(b *testing.B) []pathset.Source {
				before := analyze(b, bundle(b, "namespace.yaml", c.namespaces, true, nil, nil))
				before.ID = 1
				out := testutil.List(b, analyze(b, bundle(b, "namespace.yaml", c.namespaces, true, c.closed, &before)))
				if len(out.Changes) == 0 {
					b.Fatal("no changes")
				}
				return split(nil, out.Changes)
			})
		})
	}
}

// BenchmarkSynthetic packs generated AWS-like results.
func BenchmarkSynthetic(b *testing.B) {
	for _, patterns := range []int{100, 20000} {
		b.Run(fmt.Sprintf("aws-1000-endpoints/patterns-%d", patterns), func(b *testing.B) {
			measure(b, func(*testing.B) []pathset.Source {
				return pathset.Generate(pathset.Shape{Endpoints: 1000, AWS: true, Patterns: patterns}, 1)
			})
		})
	}
}

// BenchmarkSyntheticClose packs generated AWS-like changes, whose class pairs
// make effects differ from one pair of endpoints to the next.
func BenchmarkSyntheticClose(b *testing.B) {
	for _, c := range []struct {
		name   string
		closes func(model.EndpointKey) bool
	}{
		{"namespace", func(k model.EndpointKey) bool { return strings.Contains(string(k), "/team-00/") }},
		{"everything", func(model.EndpointKey) bool { return true }},
	} {
		b.Run(c.name+"/aws-200-endpoints", func(b *testing.B) {
			measure(b, func(*testing.B) []pathset.Source {
				return pathset.CloseChanges(pathset.Shape{Endpoints: 200, AWS: true, Patterns: 500}, 1, c.closes)
			})
		})
	}
}
