package core_test

import (
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/pathset"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testBeforeWithChanges is a Before that has both paths and changes, with the
// Bundle it is compared in.
func testBeforeWithChanges(t testing.TB) (model.Bundle, testutil.Listed) {
	t.Helper()
	open := testBeforeBundle(t)
	denied := lab(t, deploy("default", "web", "", ""), deploy("default", "api", "", ""), denyIngress("default"))
	before := testDiffRoomy(t, denied, open)
	before.ID = testBeforeID
	if len(before.Changes) == 0 {
		t.Fatal("setup: the Before has no changes")
	}
	return open, before
}

// testSpoiledSet packs before and then damages its set.
func testSpoiledSet(spoil func(t testing.TB, before testutil.Listed, s *model.PathSet)) func(testing.TB, testutil.Listed) model.Analysis {
	return func(t testing.TB, before testutil.Listed) model.Analysis {
		t.Helper()
		a := before.ToModel(t)
		if len(a.Paths.Packets) < 2 {
			t.Fatalf("setup: %d packets, the cases need two", len(a.Paths.Packets))
		}
		spoil(t, before, &a.Paths)
		return a
	}
}

// testSpoiledRows damages the rows of before and packs them as they are.
func testSpoiledRows(spoil func(before *testutil.Listed)) func(testing.TB, testutil.Listed) model.Analysis {
	return func(t testing.TB, before testutil.Listed) model.Analysis {
		t.Helper()
		spoil(&before)
		if err := before.Validate(); err == nil {
			t.Fatal("setup: the rows still hold every invariant")
		}
		return before.ToModel(t)
	}
}

func testFlipped(data []byte) []byte {
	data = slices.Clone(data)
	data[len(data)/2] ^= 0xff
	return data
}

// A default deny of ingress and egress closes every connection of the
// namespace's pods (Kubernetes, "Default deny all ingress and all egress
// traffic"), so every path that was allowed is a change, in PathKey order
// across the sources.
func TestEveryPathClosingGivesEveryChange(t *testing.T) {
	var docs []string
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		docs = append(docs, deploy("default", name, "", ""))
	}
	const denyAll = `
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: deny-all, namespace: default}
spec: {podSelector: {}, policyTypes: [Ingress, Egress]}
`
	open := analyze(t, lab(t, docs...))
	var want []model.PathKey
	sources := map[model.EndpointKey]bool{}
	for _, p := range open.Paths {
		if p.Verdict != model.Allow {
			t.Fatalf("setup: %s is %s before the policy", p.Key, p.Verdict)
		}
		want = append(want, p.Key)
		sources[p.Key.Source] = true
	}
	if len(sources) < 6 || len(want) < 60 {
		t.Fatalf("setup: %d paths of %d sources", len(want), len(sources))
	}

	got := testDiffRoomy(t, lab(t, docs...), lab(t, append(docs, denyAll)...))
	var keys []model.PathKey
	for _, c := range got.Changes {
		if c.Before != model.Allow || c.After != model.Deny || len(c.Closed) == 0 || len(c.Opened) != 0 {
			t.Errorf("change %+v, want one that closes", c)
		}
		keys = append(keys, c.Key)
	}
	if !slices.Equal(keys, want) {
		t.Errorf("%d changes, want one for each of %d paths, in their order:\n%v\n%v", len(keys), len(want), keys, want)
	}
}

// A Before whose packets cannot all be read, or whose rows are broken, is
// refused by Analyze and Explain with no partial result.
func TestComparedBeforeWithUnusableRows(t *testing.T) {
	tests := []struct {
		name   string
		broken func(t testing.TB, before testutil.Listed) model.Analysis
	}{
		{"rows not read", testSpoiledSet(func(_ testing.TB, _ testutil.Listed, s *model.PathSet) { *s = model.PathSet{} })},
		{"unknown format", testSpoiledSet(func(_ testing.TB, _ testutil.Listed, s *model.PathSet) { s.Format++ })},
		{"damaged dictionary", testSpoiledSet(func(_ testing.TB, _ testutil.Listed, s *model.PathSet) {
			s.Dictionary = testFlipped(s.Dictionary)
		})},
		{"damaged last packet", testSpoiledSet(func(_ testing.TB, _ testutil.Listed, s *model.PathSet) {
			last := &s.Packets[len(s.Packets)-1]
			last.Data = testFlipped(last.Data)
		})},
		{"first packet missing", testSpoiledSet(func(_ testing.TB, _ testutil.Listed, s *model.PathSet) { s.Packets = s.Packets[1:] })},
		{"last packet missing", testSpoiledSet(func(_ testing.TB, _ testutil.Listed, s *model.PathSet) {
			s.Packets = s.Packets[:len(s.Packets)-1]
		})},
		{"a packet twice", testSpoiledSet(func(_ testing.TB, _ testutil.Listed, s *model.PathSet) {
			s.Packets = append(s.Packets, s.Packets[len(s.Packets)-1])
		})},
		{"foreign packet", testSpoiledSet(func(t testing.TB, before testutil.Listed, s *model.PathSet) {
			before.Fingerprint = "another analysis"
			other := before.ToModel(t).Paths
			s.Packets[len(s.Packets)-1] = other.Packets[len(other.Packets)-1]
		})},
		{"packets out of order", testSpoiledSet(func(_ testing.TB, _ testutil.Listed, s *model.PathSet) {
			s.Packets[0], s.Packets[1] = s.Packets[1], s.Packets[0]
		})},
		{"sources written out of order", testSpoiledSet(func(t testing.TB, before testutil.Listed, s *model.PathSet) {
			// The writer takes sources as they come: the first one goes last.
			w := pathset.NewWriter(before.Analysis)
			paths, changes, err := pathset.Unpack(*s)
			if err != nil {
				t.Fatalf("setup: %v", err)
			}
			sources := make([]model.EndpointKey, len(s.Packets))
			for i, p := range s.Packets {
				sources[i] = p.Source
			}
			for _, source := range append(sources[1:], sources[0]) {
				var ps []model.Path
				var cs []model.Change
				for _, p := range paths {
					if p.Key.Source == source {
						ps = append(ps, p)
					}
				}
				for _, c := range changes {
					if c.Key.Source == source {
						cs = append(cs, c)
					}
				}
				if err := w.Add(source, ps, cs); err != nil {
					t.Fatalf("setup: %v", err)
				}
			}
			if *s, err = w.Finish(); err != nil {
				t.Fatalf("setup: %v", err)
			}
		})},
		{"destination not among endpoints", testSpoiledRows(func(a *testutil.Listed) {
			a.Paths = slices.Clone(a.Paths)
			a.Paths[len(a.Paths)-1].Key.Destination = "zzz/missing"
		})},
		{"bad verdict in the last path", testSpoiledRows(func(a *testutil.Listed) {
			a.Paths = slices.Clone(a.Paths)
			a.Paths[len(a.Paths)-1].Verdict = model.PlacementDependent
		})},
		{"a change with a class pair twice", testSpoiledRows(func(a *testutil.Listed) {
			a.Changes = slices.Clone(a.Changes)
			c := &a.Changes[len(a.Changes)-1]
			c.Undetermined = []model.ClassPair{{}, {}}
		})},
	}
	b, valid := testBeforeWithChanges(t)
	if _, _, aerr, derr := testAnalyzeBoth(t, testWithBefore(t, b, valid), testExplainKey()); aerr != nil || derr != nil {
		t.Fatalf("setup: the unbroken Before is refused: %v, %v", aerr, derr)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, before := testBeforeWithChanges(t)
			broken := tt.broken(t, before)
			b.Before = &broken
			wantRefused(t, b)
		})
	}
}
