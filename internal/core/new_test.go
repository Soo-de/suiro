package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"runtime"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
)

// The expectations follow model.Finding.New and the contract of A1-5c-2b.

// testNewForbid is the one forbidden rule of most cases: the client must not
// reach the server on TCP 80.
func testNewForbid(ports ...model.PortRange) model.RuleSet {
	if len(ports) == 0 {
		ports = []model.PortRange{tcpPorts(80, 80)}
	}
	return testRules([]model.Expectation{testForbid("f", only(client), only(server), testBlock, ports...)})
}

// testNewLab is the client and the server with docs, under rules.
func testNewLab(t testing.TB, rules model.RuleSet, docs ...string) model.Bundle {
	t.Helper()
	return testWithRules(lab(t, clientServer(docs...)...), rules)
}

func testNewPath(source, destination model.EndpointKey, from, to uint16) string {
	return pathKey(source, destination, model.ProtocolTCP, from, to).String()
}

func TestNewForbiddenOpenOrClosed(t *testing.T) {
	rules := testNewForbid()
	open80 := ingressPorts("default", "in", "server", "{port: 80}")
	subject := testNewPath(client, server, 80, 80)

	t.Run("open on both sides, nothing changed", func(t *testing.T) {
		a := testDiffRoomy(t, testNewLab(t, rules, open80), testNewLab(t, rules, open80))
		testWantStatus(t, a, model.FindingForbidden, "f", model.Violated)
		testWantNew(t, a, model.FindingForbidden, "f", map[string]bool{subject: false})
	})
	t.Run("denied on Before, open after", func(t *testing.T) {
		a := testDiffRoomy(t, testNewLab(t, rules, denyIngress("default")), testNewLab(t, rules, open80))
		testWantNew(t, a, model.FindingForbidden, "f", map[string]bool{subject: true})
	})
	t.Run("rule added since Before, open on both", func(t *testing.T) {
		a := testDiffRoomy(t, testNewLab(t, model.RuleSet{}, open80), testNewLab(t, rules, open80))
		testWantNew(t, a, model.FindingForbidden, "f", map[string]bool{subject: false})
	})
	t.Run("rule added since Before, closed then open", func(t *testing.T) {
		a := testDiffRoomy(t, testNewLab(t, model.RuleSet{}, denyIngress("default")), testNewLab(t, rules, open80))
		testWantNew(t, a, model.FindingForbidden, "f", map[string]bool{subject: true})
	})
}

func TestNewForbiddenSelectorsReachNewEndpoints(t *testing.T) {
	tier := selector{Namespaces: []string{"default"}, Labels: labels("tier", "db")}
	rules := testRules([]model.Expectation{testForbid("f", tier, only(server), testBlock, tcpPorts(80, 80))})
	open80 := ingressPorts("default", "in", "server", "{port: 80}")
	db := func(name string) string { return deploy("default", name, "tier: db", "") }
	old := dep("default", "db0")

	t.Run("a workload relabeled into the selector", func(t *testing.T) {
		before := testWithRules(lab(t, deploy("default", "client", "", ""), deploy("default", "server", "", ""),
			db("db0"), open80), rules)
		after := testWithRules(lab(t, deploy("default", "client", "tier: db", ""), deploy("default", "server", "", ""),
			db("db0"), open80), rules)
		a := testDiffRoomy(t, before, after)
		testWantNew(t, a, model.FindingForbidden, "f", map[string]bool{
			testNewPath(old, server, 80, 80):    false,
			testNewPath(client, server, 80, 80): true,
		})
	})
	t.Run("an endpoint added with a selected open path", func(t *testing.T) {
		before := testWithRules(lab(t, clientServer(db("db0"), open80)...), rules)
		after := testWithRules(lab(t, clientServer(db("db0"), db("db1"), open80)...), rules)
		a := testDiffRoomy(t, before, after)
		testWantNew(t, a, model.FindingForbidden, "f", map[string]bool{
			testNewPath(old, server, 80, 80):                   false,
			testNewPath(dep("default", "db1"), server, 80, 80): true,
		})
	})
}

func TestNewForbiddenCutOffByALimit(t *testing.T) {
	rules := testNewForbid()
	cut := limited(func(l *model.Limits) { l.Evaluations = 1 })
	subject := testNewPath(client, server, 0, 65535)

	t.Run("deny, then cut off", func(t *testing.T) {
		b := testNewLab(t, rules, denyIngress("default"))
		a := testDiff(t, b, roomy(), b, cut)
		testWantStatus(t, a, model.FindingForbidden, "f", model.Unverifiable)
		testWantNew(t, a, model.FindingForbidden, "f", map[string]bool{subject: true})
	})
	t.Run("cut off on both sides", func(t *testing.T) {
		b := testNewLab(t, rules, denyIngress("default"))
		a := testDiff(t, b, cut, b, cut)
		testWantStatus(t, a, model.FindingForbidden, "f", model.Unverifiable)
		testWantNew(t, a, model.FindingForbidden, "f", map[string]bool{subject: false})
	})
	t.Run("allow, then cut off", func(t *testing.T) {
		b := testNewLab(t, rules)
		a := testDiff(t, b, roomy(), b, cut)
		testWantStatus(t, a, model.FindingForbidden, "f", model.Unverifiable)
		testWantNew(t, a, model.FindingForbidden, "f", map[string]bool{subject: false})
	})
}

func TestNewForbiddenPlacementOpensWhileStatusIsUnchanged(t *testing.T) {
	rules := testRules([]model.Expectation{testForbid("f", only(web), internetOnly, testBlock)})
	egress := func(blocks ...string) model.Bundle {
		return testWithRules(testLab(t, egressTo("out", blocks...)), rules)
	}
	narrow, wide := egress("{cidr: 8.8.8.0/24}"), egress("{cidr: 8.8.8.0/24}", "{cidr: 1.1.1.0/24}")

	t.Run("a new egress block opened", func(t *testing.T) {
		a := testDiffRoomy(t, narrow, wide)
		testWantStatus(t, a, model.FindingForbidden, "f", model.Violated)
		testWantAllNew(t, a, model.FindingForbidden, "f", true)
	})
	t.Run("the same block on both sides", func(t *testing.T) {
		a := testDiffRoomy(t, wide, wide)
		testWantAllNew(t, a, model.FindingForbidden, "f", false)
	})
}

func TestNewForbiddenPiecesOfAMergedPath(t *testing.T) {
	policyOf := func(ports string) string { return ingressPorts("default", "in", "server", ports) }
	before := func(rules model.RuleSet) model.Bundle { return testNewLab(t, rules, policyOf("{port: 80}")) }
	after := func(rules model.RuleSet) model.Bundle {
		return testNewLab(t, rules, policyOf("{port: 80}, {port: 81}"))
	}
	merged := testNewPath(client, server, 80, 81)

	t.Run("rule on the port both sides open", func(t *testing.T) {
		rules := testNewForbid(tcpPorts(80, 80))
		a := testDiffRoomy(t, before(rules), after(rules))
		testWantNew(t, a, model.FindingForbidden, "f", map[string]bool{merged: false})
	})
	t.Run("rule on the port only after opens", func(t *testing.T) {
		rules := testNewForbid(tcpPorts(81, 81))
		a := testDiffRoomy(t, before(rules), after(rules))
		testWantNew(t, a, model.FindingForbidden, "f", map[string]bool{merged: true})
	})
}

func TestNewForbiddenUnmatched(t *testing.T) {
	gone := dep("default", "gone")
	extra := deploy("default", "extra", "", "")
	extraKey := dep("default", "extra")
	open80 := ingressPorts("default", "in", "server", "{port: 80}")
	rulesOf := func(sources selector) model.RuleSet {
		return testRules([]model.Expectation{testForbid("f", sources, only(server), testBlock, tcpPorts(80, 80))})
	}
	missing := rulesOf(selector{Endpoints: []model.EndpointKey{gone, client}})
	withExtra := rulesOf(selector{Endpoints: []model.EndpointKey{extraKey, client}})

	t.Run("a form that picks nothing on both sides", func(t *testing.T) {
		a := testDiffRoomy(t, testNewLab(t, missing, open80), testNewLab(t, missing, open80))
		testWantAllNew(t, a, model.FindingUnmatched, "f", false)
	})
	t.Run("picks something on Before and nothing after", func(t *testing.T) {
		before := testWithRules(lab(t, clientServer(extra, open80)...), withExtra)
		a := testDiffRoomy(t, before, testNewLab(t, withExtra, open80))
		testWantAllNew(t, a, model.FindingUnmatched, "f", true)
	})
	t.Run("rule added since Before that picks nothing on both", func(t *testing.T) {
		a := testDiffRoomy(t, testNewLab(t, model.RuleSet{}, open80), testNewLab(t, missing, open80))
		testWantAllNew(t, a, model.FindingUnmatched, "f", false)
	})
}

func TestNewRequired(t *testing.T) {
	need := required(only(client), only(server))
	key := string(expectationsOf)
	open := func() model.Bundle {
		return lab(t, clientServer(ingressPorts("default", "in", "server", "{port: 80}"))...)
	}
	denied := func() model.Bundle { return lab(t, clientServer(denyIngress("default"))...) }
	cut := limited(func(l *model.Limits) { l.Evaluations = 1 })
	flag := func(v bool) map[string]bool { return map[string]bool{key: v} }

	t.Run("violated on both sides", func(t *testing.T) {
		a := testDiffExpect(t, denied(), roomy(), denied(), roomy(), need)
		testWantStatus(t, a, model.FindingRequired, key, model.Violated)
		testWantNew(t, a, model.FindingRequired, key, flag(false))
	})
	t.Run("satisfied on Before, violated after", func(t *testing.T) {
		a := testDiffExpect(t, open(), roomy(), denied(), roomy(), need)
		testWantStatus(t, a, model.FindingRequired, key, model.Violated)
		testWantNew(t, a, model.FindingRequired, key, flag(true))
	})
	t.Run("violated on Before, unverifiable after", func(t *testing.T) {
		a := testDiffExpect(t, denied(), roomy(), denied(), cut, need)
		testWantStatus(t, a, model.FindingRequired, key, model.Unverifiable)
		testWantNew(t, a, model.FindingRequired, key, flag(false))
	})
	t.Run("unverifiable on Before, violated after", func(t *testing.T) {
		a := testDiffExpect(t, denied(), cut, denied(), roomy(), need)
		testWantStatus(t, a, model.FindingRequired, key, model.Violated)
		testWantNew(t, a, model.FindingRequired, key, flag(true))
	})
	t.Run("unmatched on both sides", func(t *testing.T) {
		unmatchedNeed := required(only(dep("default", "gone")), only(server))
		a := testDiffExpect(t, open(), roomy(), open(), roomy(), unmatchedNeed)
		testWantAllNew(t, a, model.FindingUnmatched, key, false)
	})
	t.Run("unmatched only after", func(t *testing.T) {
		gone := dep("default", "gone")
		before := lab(t, clientServer(deploy("default", "gone", "", ""))...)
		a := testDiffExpect(t, before, roomy(), open(), roomy(), required(only(gone), only(server)))
		testWantAllNew(t, a, model.FindingUnmatched, key, true)
	})
}

func TestNewHygiene(t *testing.T) {
	host := testRules(nil, testHygiene("host", model.CheckHostNetworkPod))
	ns := testRules(nil, testHygiene("ns", model.CheckNamespaceWithoutPolicy))
	agent, daemon := hostDeploy("default", "agent"), hostDeploy("default", "daemon")
	plain := deploy("default", "web", "", "")
	invalid := policy("default", "bad", "podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{ipBlock: {cidr: nope}}]}]")
	one := func(docs ...string) model.Bundle {
		return testSources(t, nil, nil, map[string][]string{"team/a": docs})
	}
	subject := func(name string) string { return string(dep("default", name)) }

	t.Run("host-network pod on both sides", func(t *testing.T) {
		a := testDiffRoomy(t, testWithRules(one(agent, plain), host), testWithRules(one(agent, plain), host))
		testWantNew(t, a, model.FindingHygiene, "host", map[string]bool{subject("agent"): false})
	})
	t.Run("host-network pod added", func(t *testing.T) {
		a := testDiffRoomy(t, testWithRules(one(agent, plain), host), testWithRules(one(agent, daemon, plain), host))
		testWantNew(t, a, model.FindingHygiene, "host", map[string]bool{subject("agent"): false, subject("daemon"): true})
	})
	t.Run("namespace without a policy on both sides", func(t *testing.T) {
		a := testDiffRoomy(t, testWithRules(one(plain), ns), testWithRules(one(plain), ns))
		testWantStatus(t, a, model.FindingHygiene, "ns", model.Violated)
		testWantAllNew(t, a, model.FindingHygiene, "ns", false)
	})
	t.Run("namespace unverifiable on Before, violated after", func(t *testing.T) {
		a := testDiffRoomy(t, testWithRules(one(plain, invalid), ns), testWithRules(one(plain), ns))
		testWantStatus(t, a, model.FindingHygiene, "ns", model.Violated)
		testWantAllNew(t, a, model.FindingHygiene, "ns", true)
	})
	t.Run("namespace violated on Before, unverifiable after", func(t *testing.T) {
		a := testDiffRoomy(t, testWithRules(one(plain), ns), testWithRules(one(plain, invalid), ns))
		testWantStatus(t, a, model.FindingHygiene, "ns", model.Unverifiable)
		testWantAllNew(t, a, model.FindingHygiene, "ns", false)
	})
	t.Run("a hygiene rule added since Before", func(t *testing.T) {
		a := testDiffRoomy(t, one(agent, plain), testWithRules(one(agent, plain), host))
		testWantNew(t, a, model.FindingHygiene, "host", map[string]bool{subject("agent"): true})
	})
}

// testNewMixed is a bundle with forbidden, hygiene and expectations-file
// findings together.
func testNewMixed(t testing.TB) model.Bundle {
	t.Helper()
	rules := testRules([]model.Expectation{testForbid("f", only(web), internetOnly, testBlock)},
		testHygiene("host", model.CheckHostNetworkPod), testHygiene("ns", model.CheckNamespaceWithoutPolicy))
	return testWithRules(withFile(t), rules)
}

func TestNewSelfCompareMarksNothing(t *testing.T) {
	hygiene := testWithRules(testSources(t, nil, nil, map[string][]string{
		"team/a": {hostDeploy("default", "agent"), deploy("default", "web", "", "")},
	}), testRules(nil, testHygiene("host", model.CheckHostNetworkPod), testHygiene("ns", model.CheckNamespaceWithoutPolicy)))
	for name, tt := range map[string]struct {
		b     model.Bundle
		kinds []model.FindingKind
	}{
		"forbidden and required": {testNewMixed(t), []model.FindingKind{model.FindingForbidden, model.FindingRequired}},
		"hygiene":                {hygiene, []model.FindingKind{model.FindingHygiene}},
	} {
		t.Run(name, func(t *testing.T) {
			a := analyze(t, testWithBefore(tt.b, testBefore(t, tt.b)))
			seen := map[model.FindingKind]bool{}
			for _, f := range a.Findings {
				seen[f.Kind] = true
				if f.New {
					t.Errorf("finding %s %s %s is New against itself", f.Kind, f.Rule, f.Subject)
				}
			}
			for _, k := range tt.kinds {
				if !seen[k] {
					t.Errorf("setup: no %s finding", k)
				}
			}
		})
	}
}

func TestNewOutdatedBeforeMarksEverything(t *testing.T) {
	b := testNewLab(t, testNewForbid(), ingressPorts("default", "in", "server", "{port: 80}"))
	before := testBefore(t, b)
	marked := b
	marked.Problems = []model.Problem{testOutdated(before.ID)}
	a := analyze(t, testWithBefore(marked, before))
	testWantAllNew(t, a, model.FindingForbidden, "f", true)
	for _, f := range a.Findings {
		if !f.New {
			t.Errorf("finding %s %s is not New", f.Rule, f.Subject)
		}
	}
	if a.Base != 0 || len(a.Changes) != 0 {
		t.Errorf("Base %d, Changes %+v; want 0 and none", a.Base, a.Changes)
	}
}

// A compared Before changes Base, Changes and Findings[].New and nothing else.
func TestNewChangesOnlyBaseChangesAndNew(t *testing.T) {
	cases := map[string]struct{ before, after model.Bundle }{
		"rules": {
			testNewLab(t, testNewForbid(), ingressPorts("default", "in", "server", "{port: 80}")),
			testWithRules(lab(t, clientServer(denyEgress("default"), hostDeploy("default", "agent"))...),
				testRules(testNewForbid().Forbidden, testHygiene("host", model.CheckHostNetworkPod))),
		},
		"expectations file": {
			lab(t, deploy("default", "web", "", "")),
			testNewMixed(t),
		},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			bare := analyze(t, tt.after)
			got := analyze(t, testWithBefore(tt.after, testBefore(t, tt.before)))
			if got.Base != testBeforeID {
				t.Errorf("Base %d, want %d", got.Base, testBeforeID)
			}
			got.Base, got.Changes = bare.Base, bare.Changes
			got.Findings = append([]model.Finding(nil), got.Findings...)
			for i := range got.Findings {
				got.Findings[i].New = true
			}
			if !reflect.DeepEqual(got, bare) {
				t.Errorf("a compared Before changed more than Base, Changes and New:\n%+v\n%+v", got, bare)
			}
		})
	}
}

// With no Before, or an outdated one, Analyze gives what it gave before.
func TestNewNoBeforeIsAsBefore(t *testing.T) {
	b := testNewMixed(t)
	a := analyze(t, b)
	if a.Base != 0 || len(a.Changes) != 0 {
		t.Errorf("Base %d, Changes %+v; want 0 and none", a.Base, a.Changes)
	}
	for _, f := range a.Findings {
		if !f.New {
			t.Errorf("finding %s %s %s is not New with no Before", f.Kind, f.Rule, f.Subject)
		}
	}
	if again := analyze(t, b); !reflect.DeepEqual(a, again) {
		t.Error("two runs differ")
	}
}

func TestNewDeterminismAndPurity(t *testing.T) {
	build := func(t testing.TB) (model.Bundle, model.Bundle) {
		before := testNewLab(t, testNewForbid(), ingressPorts("default", "in", "server", "{port: 80}"))
		after := testWithRules(lab(t, clientServer(hostDeploy("default", "agent"))...),
			testRules(testNewForbid().Forbidden, testHygiene("host", model.CheckHostNetworkPod)))
		return before, after
	}
	run := func(t testing.TB) []byte {
		b1, b2 := build(t)
		out, err := json.Marshal(analyze(t, testWithBefore(b2, testBefore(t, b1))))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	t.Run("byte-equal JSON across GOMAXPROCS", func(t *testing.T) {
		defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
		one := run(t)
		runtime.GOMAXPROCS(8)
		if many := run(t); !bytes.Equal(one, many) {
			t.Error("results differ between GOMAXPROCS 1 and 8")
		}
	})
	t.Run("Bundle and Before are not modified", func(t *testing.T) {
		b1, b2 := build(t)
		before := testBefore(t, b1)
		b := testWithBefore(b2, before)
		_, wantB := build(t)
		analyze(t, b)
		if !reflect.DeepEqual(before, testBefore(t, b1)) {
			t.Error("Analyze modified the Before")
		}
		b.Before = nil
		if !reflect.DeepEqual(b, wantB) {
			t.Error("Analyze modified the Bundle")
		}
	})
	t.Run("one newSpace call", func(t *testing.T) {
		b1, b2 := build(t)
		calls := 0
		counting := func() sets.Space {
			calls++
			return sets.NewIntervalSpace()
		}
		an, err := core.NewAnalyzer(adapters(), counting, core.Options{Limits: roomy()})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := try(context.Background(), t, an, testWithBefore(b2, testBefore(t, b1))); err != nil {
			t.Fatal(err)
		}
		if calls != 1 {
			t.Errorf("newSpace called %d times, want 1", calls)
		}
	})
}

func TestNewExplainIgnoresRulesAndBefore(t *testing.T) {
	b1 := testWithRules(testBeforeBundle(t), testRulesBoth())
	b2 := testWithRules(lab(t, deploy("default", "web", "", ""), deploy("default", "api", "", ""),
		denyIngress("default")), testRulesBoth())
	bare := lab(t, deploy("default", "web", "", ""), deploy("default", "api", "", ""), denyIngress("default"))
	with := testWithBefore(b2, testBefore(t, b1))
	testExplainAgrees(t, with, bare, testExplainKey())
	// Explain also equals Explain of the same Bundle with no Before.
	noBefore := b2
	noBefore.Before = nil
	an := newAnalyzerWith(t, adapters(), roomy())
	x, err1 := an.Explain(context.Background(), with, testExplainKey())
	y, err2 := an.Explain(context.Background(), noBefore, testExplainKey())
	if err1 != nil || err2 != nil || !reflect.DeepEqual(x, y) {
		t.Errorf("Explain with a Before: %+v %v; without: %+v %v", x, err1, y, err2)
	}
}
