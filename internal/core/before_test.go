package core_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// wantRefused checks that Analyze and Explain both fail on b with a plain
// error (never ErrVersion) and return nothing.
func wantRefused(t *testing.T, b model.Bundle) {
	t.Helper()
	a, d, aerr, derr := testAnalyzeBoth(t, b, testExplainKey())
	if aerr == nil || !reflect.DeepEqual(a, model.Analysis{}) {
		t.Errorf("Analyze: error %v, result %+v; want an error and a zero Analysis", aerr, a)
	}
	if errors.Is(aerr, core.ErrVersion) {
		t.Errorf("Analyze: error %v is ErrVersion", aerr)
	}
	if derr == nil || !reflect.DeepEqual(d, model.PathDetail{}) {
		t.Errorf("Explain: error %v, result %+v; want an error and a zero detail", derr, d)
	}
	if errors.Is(derr, core.ErrVersion) {
		t.Errorf("Explain: error %v is ErrVersion", derr)
	}
}

func testRulesBoth() model.RuleSet {
	return testRules([]model.Expectation{testGood("f")}, testHygiene("h", model.CheckHostNetworkPod))
}

func TestComparedBeforeThatCannotBeUsed(t *testing.T) {
	for _, tt := range testBrokenBefores() {
		t.Run(tt.name, func(t *testing.T) {
			b := testBeforeBundle(t)
			wantRefused(t, testWithBefore(t, b, tt.broken(t)))
			t.Run("with rules", func(t *testing.T) {
				wantRefused(t, testWithBefore(t, testWithRules(b, testRulesBoth()), tt.broken(t)))
			})
			t.Run("with an expectations file", func(t *testing.T) {
				wantRefused(t, testWithBefore(t, withFile(t), tt.broken(t)))
			})
		})
	}
}

func TestOutdatedBeforeIsLeftOut(t *testing.T) {
	bundles := map[string]func(t testing.TB) model.Bundle{
		"plain":             func(t testing.TB) model.Bundle { return testBeforeBundle(t) },
		"with rules":        func(t testing.TB) model.Bundle { return testWithRules(testBeforeBundle(t), testRulesBoth()) },
		"expectations file": withFile,
		"a deny": func(t testing.TB) model.Bundle {
			return lab(t, deploy("default", "web", "", ""), deploy("default", "api", "", ""), denyIngress("default"))
		},
	}
	for _, broken := range testBrokenBefores() {
		for name, build := range bundles {
			t.Run(broken.name+", "+name, func(t *testing.T) {
				before := broken.broken(t)
				b := build(t)
				outdated := testOutdated(before.ID)

				marked := b
				marked.Problems = append([]model.Problem{outdated}, b.Problems...)
				withBefore := testWithBefore(t, marked, before)

				res, err := try(context.Background(), t, newAnalyzerWith(t, adapters(), roomy()), withBefore)
				if err != nil {
					t.Fatalf("Analyze: %v", err)
				}
				got := testutil.List(t, res)
				if want := analyze(t, marked); !reflect.DeepEqual(got, want) {
					t.Errorf("result differs from the same Bundle with no Before:\n%+v\n%+v", got, want)
				}
				if got.Base != 0 || len(got.Changes) != 0 {
					t.Errorf("Base %d, Changes %+v; want 0 and none", got.Base, got.Changes)
				}
				if p := problems(got, model.ReasonBeforeOutdated); len(p) != 1 || p[0].Subject != outdated.Subject {
					t.Errorf("problems %+v, want the outdated problem listed once", p)
				}
				for _, f := range got.Findings {
					if !f.New {
						t.Errorf("finding %s %s is not New", f.Rule, f.Subject)
					}
				}
				if plain := analyze(t, b); got.Status != plain.Status {
					t.Errorf("status %s, want %s as without the problem", got.Status, plain.Status)
				}

				k := testExplainKey()
				an := newAnalyzerWith(t, adapters(), roomy())
				d, err := tryExplain(context.Background(), t, an, withBefore, k)
				bare, bareErr := tryExplain(context.Background(), t, an, marked, k)
				if (err == nil) != (bareErr == nil) || (err != nil && err.Error() != bareErr.Error()) {
					t.Fatalf("Explain: error %v, without Before %v", err, bareErr)
				}
				if !reflect.DeepEqual(d, bare) {
					t.Errorf("Explain differs with an outdated Before:\n%+v\n%+v", d, bare)
				}
			})
		}
	}
}

func TestOutdatedMarkWithoutBeforeChangesNothing(t *testing.T) {
	b := testBeforeBundle(t)
	marked := b
	marked.Problems = []model.Problem{testOutdated(testBeforeID)}
	got := analyze(t, marked)
	want := analyze(t, b)
	if p := problems(got, model.ReasonBeforeOutdated); len(p) != 1 {
		t.Errorf("problems %+v, want the outdated problem listed once", p)
	}
	if got.Base != 0 || len(got.Changes) != 0 {
		t.Errorf("Base %d, Changes %+v; want 0 and none", got.Base, got.Changes)
	}
	got.Problems = want.Problems
	if !reflect.DeepEqual(got, want) {
		t.Errorf("a mark without a Before changed the result:\n%+v\n%+v", got, want)
	}
}

// A valid compared Before is used where the Bundle has rules or required
// expectations as it is anywhere else: Base is set, the result validates and
// Explain does not depend on the Before.
func TestValidComparedBeforeWithRulesIsUsed(t *testing.T) {
	tests := map[string]func(t testing.TB) model.Bundle{
		"forbidden and hygiene": func(t testing.TB) model.Bundle { return testWithRules(testBeforeBundle(t), testRulesBoth()) },
		"forbidden only": func(t testing.TB) model.Bundle {
			return testWithRules(testBeforeBundle(t), testRules([]model.Expectation{testGood("f")}))
		},
		"hygiene only": func(t testing.TB) model.Bundle {
			return testWithRules(testBeforeBundle(t), testRules(nil, testHygiene("h", model.CheckHostNetworkPod)))
		},
		"expectations file": withFile,
	}
	for name, build := range tests {
		t.Run(name, func(t *testing.T) {
			b := build(t)
			key := analyze(t, b).Paths[0].Key
			a, d, aerr, derr := testAnalyzeBoth(t, testWithBefore(t, b, testBefore(t, b)), key)
			if aerr != nil {
				t.Fatalf("Analyze: %v", aerr)
			}
			if a.Base != testBeforeID {
				t.Errorf("Base %d, want %d", a.Base, testBeforeID)
			}
			if err := testutil.List(t, a).Validate(); err != nil {
				t.Errorf("result does not validate: %v", err)
			}
			if derr != nil {
				t.Fatalf("Explain: %v", derr)
			}
			_, bare, _, bareErr := testAnalyzeBoth(t, b, key)
			if bareErr != nil {
				t.Fatalf("Explain without Before: %v", bareErr)
			}
			if !reflect.DeepEqual(d, bare) {
				t.Errorf("Explain differs with a compared Before:\n%+v\n%+v", d, bare)
			}
		})
	}
}

// testSplitPath replaces the web → api path of the protocol in a copy of a's
// paths with replacement, keeping the paths in key order.
func testSplitPath(t testing.TB, a testutil.Listed, protocol model.Protocol, replacement ...model.Path) testutil.Listed {
	t.Helper()
	for i, p := range a.Paths {
		if p.Key.Source == web && p.Key.Destination == api && p.Key.Ports.Protocol == protocol {
			a.Paths = slices.Replace(slices.Clone(a.Paths), i, i+1, replacement...)
			return a
		}
	}
	t.Fatalf("no web → api %s path", protocol)
	return a
}

// testPiece is a web → api path over from-to with the given flag and outcomes.
func testPiece(protocol model.Protocol, from, to uint16, verdict model.Verdict, sameNode bool, outcomes string) model.Path {
	return model.Path{
		Key:      pathKey(web, api, protocol, from, to),
		Verdict:  verdict,
		SameNode: sameNode,
		Outcomes: outcomes,
	}
}

// The paths of a pair must partition tcp and udp 0-65535 each and agree on
// SameNode; a Before that does not is refused, never a panic.
func TestComparedBeforeWithBrokenPortPartition(t *testing.T) {
	tcp, udp := model.ProtocolTCP, model.ProtocolUDP
	tests := []struct {
		name         string
		build        func(t testing.TB, a testutil.Listed) testutil.Listed
		wantValidate bool // the Before passes Validate, so only the core check can refuse it
	}{
		{"gap", func(t testing.TB, a testutil.Listed) testutil.Listed {
			return testSplitPath(t, a, tcp,
				testPiece(tcp, 0, 100, model.Allow, false, ""), testPiece(tcp, 102, 65535, model.Allow, false, ""))
		}, false},
		{"overlap", func(t testing.TB, a testutil.Listed) testutil.Listed {
			return testSplitPath(t, a, tcp,
				testPiece(tcp, 0, 100, model.Allow, false, ""), testPiece(tcp, 90, 65535, model.Allow, false, ""))
		}, false},
		{"tcp paths only", func(t testing.TB, a testutil.Listed) testutil.Listed {
			return testSplitPath(t, a, udp)
		}, false},
		{"SameNode differs across protocols", func(t testing.TB, a testutil.Listed) testutil.Listed {
			// Two class pairs: cluster × cluster, and again as a SameNode pair.
			return testSplitPath(t, a, udp, testPiece(udp, 0, 65535, model.PlacementDependent, true, "PB"))
		}, true},
		{"SameNode differs within a protocol", func(t testing.TB, a testutil.Listed) testutil.Listed {
			return testSplitPath(t, a, tcp,
				testPiece(tcp, 0, 100, model.Allow, false, ""),
				testPiece(tcp, 101, 65535, model.PlacementDependent, true, "PB"))
		}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := testBeforeBundle(t)
			before := tt.build(t, testBefore(t, b))
			if tt.wantValidate {
				if err := before.Validate(); err != nil {
					t.Fatalf("setup: the Before should pass Validate: %v", err)
				}
			}
			wantRefused(t, testWithBefore(t, b, before))
		})
	}
}

// With no compared Before the result is today's: Base 0, Changes empty.
func TestNoBeforeLeavesBaseAndChangesEmpty(t *testing.T) {
	if a := analyze(t, testBeforeBundle(t)); a.Base != 0 || len(a.Changes) != 0 {
		t.Errorf("Base %d, Changes %+v; want 0 and none", a.Base, a.Changes)
	}
}
