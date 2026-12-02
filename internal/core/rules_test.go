package core_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/model"
)

func testRuleBundle(t testing.TB) model.Bundle {
	t.Helper()
	return lab(t, deploy("default", "web", "", ""), deploy("default", "api", "", ""))
}

// testGood is a forbidden rule no check refuses.
func testGood(id string) model.Expectation {
	return testForbid(id, internetOnly, selector{All: true}, "")
}

func TestRuleSetsThatCannotBeEvaluated(t *testing.T) {
	bad := func(change func(*model.Expectation)) model.Expectation {
		e := testGood("f")
		change(&e)
		return e
	}
	tests := map[string]model.RuleSet{
		"forbidden entry of kind required": testRules([]model.Expectation{
			bad(func(e *model.Expectation) { e.Kind = model.ExpectRequired })}),
		"forbidden entry of no kind": testRules([]model.Expectation{
			bad(func(e *model.Expectation) { e.Kind = "" })}),
		"forbidden entry with no ports": testRules([]model.Expectation{
			bad(func(e *model.Expectation) { e.Ports = nil })}),
		"forbidden entry with empty ports": testRules([]model.Expectation{
			bad(func(e *model.Expectation) { e.Ports = []model.PortRange{} })}),
		"port range from above to": testRules([]model.Expectation{
			bad(func(e *model.Expectation) { e.Ports = []model.PortRange{tcpPorts(90, 80)} })}),
		"one bad range among good": testRules([]model.Expectation{
			bad(func(e *model.Expectation) { e.Ports = []model.PortRange{tcpPorts(80, 80), tcpPorts(90, 80)} })}),
		"undeclared protocol": testRules([]model.Expectation{
			bad(func(e *model.Expectation) {
				e.Ports = []model.PortRange{{Protocol: "sctp", From: 1, To: 2}}
			})}),
		"empty protocol": testRules([]model.Expectation{
			bad(func(e *model.Expectation) { e.Ports = []model.PortRange{{From: 1, To: 2}} })}),
		"unknown mode": testRules([]model.Expectation{
			bad(func(e *model.Expectation) { e.Mode = "strict" })}),
		"empty forbidden ID": testRules([]model.Expectation{
			bad(func(e *model.Expectation) { e.ID = "" })}),
		"unknown hygiene check": testRules(nil, testHygiene("h", "no-such-check")),
		"empty hygiene check":   testRules(nil, testHygiene("h", "")),
		"empty hygiene ID":      testRules(nil, testHygiene("", model.CheckHostNetworkPod)),
		"forbidden twice":       testRules([]model.Expectation{testGood("same"), testGood("same")}),
		"hygiene twice": testRules(nil,
			testHygiene("same", model.CheckHostNetworkPod), testHygiene("same", model.CheckNamespaceWithoutPolicy)),
		"forbidden and hygiene": testRules([]model.Expectation{testGood("same")},
			testHygiene("same", model.CheckHostNetworkPod)),
		"bad rule after good ones": testRules([]model.Expectation{testGood("a"), testGood("b"),
			bad(func(e *model.Expectation) { e.ID = "c"; e.Ports = nil })},
			testHygiene("h", model.CheckHostNetworkPod)),
	}
	b := testRuleBundle(t)
	key := pathKey(web, api, model.ProtocolTCP, 0, 65535)
	for name, rules := range tests {
		t.Run(name, func(t *testing.T) {
			bundle := testWithRules(b, rules)
			an := newAnalyzerWith(t, adapters(), roomy())
			a, err := try(context.Background(), t, an, bundle)
			if err == nil || !reflect.DeepEqual(a, model.Analysis{}) {
				t.Errorf("Analyze: error %v, result %+v; want an error and a zero Analysis", err, a)
			}
			d, err := tryExplain(context.Background(), t, an, bundle, key)
			if err == nil || !reflect.DeepEqual(d, model.PathDetail{}) {
				t.Errorf("Explain: error %v, result %+v; want an error and a zero detail", err, d)
			}
		})
	}
}

func TestRuleSetsThatCanBeEvaluated(t *testing.T) {
	tests := map[string]model.RuleSet{
		"no rules":   {},
		"mode empty": testRules([]model.Expectation{testForbid("f", internetOnly, selector{All: true}, "")}),
		"mode warn":  testRules([]model.Expectation{testForbid("f", internetOnly, selector{All: true}, model.ModeWarn)}),
		"mode block": testRules([]model.Expectation{testForbid("f", internetOnly, selector{All: true}, model.ModeBlock)}),
		"every protocol": testRules([]model.Expectation{testForbid("f", internetOnly, selector{All: true}, "",
			model.AllPorts(), model.PortRange{Protocol: model.ProtocolUDP, From: 53, To: 53})}),
		"single port": testRules([]model.Expectation{testForbid("f", internetOnly, selector{All: true}, "",
			tcpPorts(5432, 5432))}),
		"distinct IDs across kinds": testRules([]model.Expectation{testGood("a")},
			testHygiene("b", model.CheckHostNetworkPod), testHygiene("c", model.CheckNamespaceWithoutPolicy),
			testHygiene("d", model.CheckShadowedRule)),
		"same check twice under two IDs": testRules(nil,
			testHygiene("a", model.CheckHostNetworkPod), testHygiene("b", model.CheckHostNetworkPod)),
	}
	b := testRuleBundle(t)
	for name, rules := range tests {
		t.Run(name, func(t *testing.T) {
			testAnalyzeRules(t, b, rules)
			testExplainAgrees(t, testWithRules(b, rules), b, pathKey(web, api, model.ProtocolTCP, 0, 65535))
		})
	}
}

func TestFragmentThatHoldsAnExpectationOfAnotherKind(t *testing.T) {
	for name, kind := range map[string]model.ExpectationKind{
		"forbidden": model.ExpectForbidden, "no kind": "", "unknown kind": "advisory",
	} {
		t.Run(name, func(t *testing.T) {
			e := required(internetOnly, selector{All: true})
			e.Kind = kind
			adapter := fakeAdapter{change: func(f *model.Fragment) {
				if f.Source == appSource {
					f.Expectations = append(f.Expectations, e)
				}
			}}
			an := newAnalyzerWith(t, []core.Adapter{adapter}, roomy())
			b := testRuleBundle(t)
			a, err := try(context.Background(), t, an, b)
			if err == nil || !reflect.DeepEqual(a, model.Analysis{}) {
				t.Errorf("Analyze: error %v, result %+v; want an error and a zero Analysis", err, a)
			}
			d, err := tryExplain(context.Background(), t, an, b, pathKey(web, api, model.ProtocolTCP, 0, 65535))
			if err == nil || !reflect.DeepEqual(d, model.PathDetail{}) {
				t.Errorf("Explain: error %v, result %+v; want an error and a zero detail", err, d)
			}
		})
	}
}

func TestFragmentThatFailsValidateIsRefusedWithRules(t *testing.T) {
	adapter := fakeAdapter{change: func(f *model.Fragment) {
		f.Gates = append(f.Gates, model.Gate{ID: "broken", Layer: model.LayerKubernetes, Type: model.GateTransform})
	}}
	b := testWithRules(testRuleBundle(t), testRules([]model.Expectation{testGood("f")},
		testHygiene("h", model.CheckHostNetworkPod)))
	a, err := try(context.Background(), t, newAnalyzerWith(t, []core.Adapter{adapter}, roomy()), b)
	if err == nil || !reflect.DeepEqual(a, model.Analysis{}) {
		t.Errorf("error %v, result %+v; want an error and a zero Analysis", err, a)
	}
}

func TestBundleWithBeforeIsRefusedWithValidRules(t *testing.T) {
	b := testWithRules(testRuleBundle(t), testRules([]model.Expectation{testGood("f")},
		testHygiene("h", model.CheckHostNetworkPod)))
	b.Before = &model.Analysis{ID: 3, SchemaVersion: model.SchemaVersion, AlgorithmVersion: model.AlgorithmVersion + 1}
	an := newAnalyzerWith(t, adapters(), roomy())
	a, err := try(context.Background(), t, an, b)
	if err == nil || !reflect.DeepEqual(a, model.Analysis{}) {
		t.Errorf("Analyze: error %v, result %+v; want an error and a zero Analysis", err, a)
	}
	d, err := tryExplain(context.Background(), t, an, b, pathKey(web, api, model.ProtocolTCP, 0, 65535))
	if err == nil || !reflect.DeepEqual(d, model.PathDetail{}) {
		t.Errorf("Explain: error %v, result %+v; want an error and a zero detail", err, d)
	}
}
