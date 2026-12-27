package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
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
			a := analyze(t, testWithBefore(t, tt.b, testBefore(t, tt.b)))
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
	a := analyze(t, testWithBefore(t, marked, before))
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
			got := analyze(t, testWithBefore(t, tt.after, testBefore(t, tt.before)))
			if got.Base != testBeforeID {
				t.Errorf("Base %d, want %d", got.Base, testBeforeID)
			}
			got.Base, got.Changes, got.Transition = bare.Base, bare.Changes, bare.Transition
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
		out, err := json.Marshal(analyze(t, testWithBefore(t, b2, testBefore(t, b1))))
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
		b := testWithBefore(t, b2, before)
		_, wantB := build(t)
		analyze(t, b)
		if !reflect.DeepEqual(testutil.List(t, *b.Before), testBefore(t, b1)) {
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
		if _, err := try(context.Background(), t, an, testWithBefore(t, b2, testBefore(t, b1))); err != nil {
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
	with := testWithBefore(t, b2, testBefore(t, b1))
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

// The cases below pin rules of the contract's decisions that the cases above
// do not tell apart.

func TestNewUnmatchedMatchedByLocator(t *testing.T) {
	gone, gone2 := dep("default", "gone"), dep("default", "gone2")
	open80 := ingressPorts("default", "in", "server", "{port: 80}")
	withGone2 := lab(t, clientServer(deploy("default", "gone2", "", ""), open80)...)
	without := lab(t, clientServer(open80)...)

	t.Run("forbidden rule", func(t *testing.T) {
		rules := testRules([]model.Expectation{testForbid("f", only(gone), only(gone2), testBlock, tcpPorts(80, 80))})
		a := testDiffRoomy(t, testWithRules(withGone2, rules), testWithRules(without, rules))
		testWantNewAt(t, a, model.FindingUnmatched, "f", "f@sources.endpoints[0]", false)
		testWantNewAt(t, a, model.FindingUnmatched, "f", "f@destinations.endpoints[0]", true)
	})
	t.Run("required expectation", func(t *testing.T) {
		key := string(expectationsOf)
		plainGone2 := lab(t, clientServer(deploy("default", "gone2", "", ""))...)
		plainGone := lab(t, clientServer(deploy("default", "gone", "", ""))...)
		req := required(only(gone), only(gone2))
		// Unmatched at sources on both sides.
		a := testDiffExpect(t, plainGone2, roomy(), plainGone2, roomy(), req)
		testWantNewAt(t, a, model.FindingUnmatched, key, key+"@sources.endpoints[0]", false)
		// Unmatched at sources before, at destinations after.
		a = testDiffExpect(t, plainGone2, roomy(), plainGone, roomy(), req)
		testWantNewAt(t, a, model.FindingUnmatched, key, key+"@destinations.endpoints[0]", true)
	})
}

func TestNewHygieneRuleIsPartOfTheKey(t *testing.T) {
	docs := map[string][]string{"team/a": {hostDeploy("default", "agent")}}
	h1, h2 := testHygiene("h1", model.CheckHostNetworkPod), testHygiene("h2", model.CheckHostNetworkPod)
	before := testWithRules(testSources(t, nil, nil, docs), testRules(nil, h1))
	after := testWithRules(testSources(t, nil, nil, docs), testRules(nil, h1, h2))
	a := testDiffRoomy(t, before, after)
	agent := string(dep("default", "agent"))
	testWantNewAt(t, a, model.FindingHygiene, "h1", agent, false)
	testWantNewAt(t, a, model.FindingHygiene, "h2", agent, true)
}

// The re-check resolves a form that reads a git source's namespace from the
// Bundle's Sources, which a stored analysis does not keep.
func TestNewRecheckReadsTheBundlesSources(t *testing.T) {
	e := testForbid("f", only(client), selector{Service: "group"}, testBlock, tcpPorts(80, 80))
	e.Origin.Source = "team/a"
	b := testWithRules(testSources(t, nil, nil, map[string][]string{"team/a": {
		deploy("default", "client", "", ""),
		deploy("default", "server", "", ""),
		service("default", "group", "server", "{port: 80}"),
	}}), testRules([]model.Expectation{e}))
	a := analyze(t, testWithBefore(t, b, testBefore(t, b)))
	testWantStatus(t, a, model.FindingForbidden, "f", model.Violated)
	testWantAllNew(t, a, model.FindingForbidden, "f", false)
	if flags := testNewFlags(a, model.FindingUnmatched, "f"); len(flags) != 0 {
		t.Errorf("unmatched findings %v, want none", flags)
	}
}

// Only the after side raises problems and its findings do not depend on the
// Before.
func TestNewRecheckRaisesNoProblem(t *testing.T) {
	rules := testRules([]model.Expectation{
		testForbid("f", only(client), selector{Service: "default/group"}, testBlock, tcpPorts(80, 80))})
	svc := service("default", "group", "server", "{port: 80, targetPort: http}")
	before := testWithRules(lab(t, deploy("default", "client", "", ""), deploy("default", "server", "", ""), svc), rules)
	after := testWithRules(lab(t, deploy("default", "client", "", ""),
		deploy("default", "server", "", "{containerPort: 8080, name: http}"), svc), rules)

	if p := problems(analyze(t, before), model.ReasonServicePortUnresolved); len(p) != 1 {
		t.Fatalf("setup: Before problems %+v, want one unresolved port", p)
	}
	bare := analyze(t, after)
	if p := problems(bare, model.ReasonServicePortUnresolved); len(p) != 0 {
		t.Fatalf("setup: after problems %+v, want none", p)
	}
	got := testDiffRoomy(t, before, after)
	if !reflect.DeepEqual(got.Problems, bare.Problems) {
		t.Errorf("Problems with a Before %+v, without %+v", got.Problems, bare.Problems)
	}
	if len(got.Findings) != len(bare.Findings) {
		t.Fatalf("%d findings with a Before, %d without", len(got.Findings), len(bare.Findings))
	}
	for i, f := range got.Findings {
		f.New = bare.Findings[i].New
		if !reflect.DeepEqual(f, bare.Findings[i]) {
			t.Errorf("finding %d with a Before %+v, without %+v", i, f, bare.Findings[i])
		}
	}
}

// Each piece of the rule's ports looks up its own Change: tcp/80 opened on
// 8.8.8.0/24 and tcp/81 on 1.1.1.0/24 only after merge into one path.
func TestNewForbiddenOpenedIsLookedUpPerPiece(t *testing.T) {
	rules := testRules([]model.Expectation{testForbid("f", only(web), internetOnly, testBlock, tcpPorts(80, 81))})
	egress := func(cidrs, ports []string) model.Bundle {
		return testWithRules(testLab(t, testEgressPolicy("out", "web", cidrs, ports)), rules)
	}
	both := "{port: 80}, {port: 81}"
	before := egress([]string{"1.1.1.0/24", "9.9.9.0/24"}, []string{"{port: 80}", "{port: 81}"})
	after := egress([]string{"1.1.1.0/24", "9.9.9.0/24", "8.8.8.0/24"}, []string{both, both, both})

	a := testDiffRoomy(t, before, after)
	var onRule []string
	for _, r := range ranges(a, web, model.EndpointInternet) {
		if strings.HasPrefix(r, "tcp/80-81=") {
			onRule = append(onRule, r)
		}
	}
	if len(onRule) != 1 {
		t.Fatalf("setup: web→internet paths %v on the after side, want one on tcp/80-81", ranges(a, web, model.EndpointInternet))
	}
	testWantStatus(t, a, model.FindingForbidden, "f", model.Violated)
	testWantAllNew(t, a, model.FindingForbidden, "f", true)
}
