package conformance

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testRuleSet is a forbidden rule over every endpoint pair and port, in mode
// block, and one hygiene rule of each check.
func testRuleSet() model.RuleSet {
	return model.RuleSet{
		Version: 1,
		Forbidden: []model.Expectation{{
			ID: "all-to-all", Kind: model.ExpectForbidden, Name: "all to all",
			Sources:      model.EndpointSelector{All: true},
			Destinations: model.EndpointSelector{All: true},
			Ports:        []model.PortRange{model.AllPorts()},
			Mode:         model.ModeBlock,
			Origin:       model.Origin{Source: "platform/rules", File: "rules.yaml", Line: 1},
		}},
		Hygiene: []model.HygieneRule{
			{ID: "ns", Name: "namespace without policy", Check: model.CheckNamespaceWithoutPolicy},
			{ID: "host", Name: "host network pod", Check: model.CheckHostNetworkPod},
			{ID: "acl", Name: "shadowed acl rule", Check: model.CheckShadowedRule},
		},
	}
}

func testOfKind(findings []model.Finding, kind model.FindingKind) []model.Finding {
	var out []model.Finding
	for _, f := range findings {
		if f.Kind == kind {
			out = append(out, f)
		}
	}
	return out
}

// TestRulesLeaveEveryScenarioAlone holds rules to what they may change: the
// endpoints, paths, problems and explanations stay as they are, every probe
// still holds, and the result validates.
func TestRulesLeaveEveryScenarioAlone(t *testing.T) {
	for _, s := range Load(t, "k8s") {
		t.Run(s.Name, func(t *testing.T) {
			bare := scenarioBundle(t, s)
			bundle := bare
			bundle.Rules = testRuleSet()
			analyzer := scenarioAnalyzer(t)
			plain := analyzeScenario(t, s)
			res, err := analyzer.Analyze(context.Background(), bundle)
			if err != nil {
				t.Fatalf("Analyze with rules: %v", err)
			}
			with := testutil.List(t, res)
			if err := with.Validate(); err != nil {
				t.Fatalf("result with rules does not validate: %v", err)
			}
			if !reflect.DeepEqual(with.Paths, plain.Paths) {
				t.Error("paths differ with rules")
			}
			if !reflect.DeepEqual(with.Endpoints, plain.Endpoints) {
				t.Error("endpoints differ with rules")
			}
			if !reflect.DeepEqual(with.Problems, plain.Problems) {
				t.Errorf("problems differ with rules:\n%+v\n%+v", with.Problems, plain.Problems)
			}
			if !reflect.DeepEqual(with.Unexamined, plain.Unexamined) || with.Status != plain.Status ||
				!reflect.DeepEqual(with.Profile, plain.Profile) {
				t.Error("unexamined, status or profile differ with rules")
			}
			if !reflect.DeepEqual(testOfKind(with.Findings, model.FindingRequired),
				testOfKind(plain.Findings, model.FindingRequired)) {
				t.Error("required findings differ with rules")
			}
			for _, probe := range s.Paths {
				checkProbe(t, with, probe)
			}
			for _, probe := range s.Statuses {
				checkStatus(t, s, with, probe)
			}
			for _, p := range plain.Paths {
				d, err := analyzer.Explain(context.Background(), bundle, p.Key)
				if err != nil {
					t.Fatalf("Explain(%s) with rules: %v", p.Key, err)
				}
				want, err := analyzer.Explain(context.Background(), bare, p.Key)
				if err != nil {
					t.Fatalf("Explain(%s): %v", p.Key, err)
				}
				if !reflect.DeepEqual(d, want) {
					t.Errorf("Explain(%s) differs with rules", p.Key)
				}
			}
		})
	}
}

// TestAllToAllRuleAgreesWithVerdicts holds the findings of a rule over every
// pair to the verdicts: a path that is Allow or PlacementDependent is
// violated, a Deny one is not a finding, an Unknown one is a finding, and the
// subject is the path's key.
func TestAllToAllRuleAgreesWithVerdicts(t *testing.T) {
	for _, s := range Load(t, "k8s") {
		t.Run(s.Name, func(t *testing.T) {
			bundle := scenarioBundle(t, s)
			bundle.Rules = testRuleSet()
			res, err := scenarioAnalyzer(t).Analyze(context.Background(), bundle)
			if err != nil {
				t.Fatalf("Analyze: %v", err)
			}
			a := testutil.List(t, res)
			bySubject := make(map[string]model.Finding)
			for _, f := range testOfKind(a.Findings, model.FindingForbidden) {
				if f.Rule != "all-to-all" || f.Mode != model.ModeBlock || !f.New || len(f.Paths) != 1 ||
					f.Subject != f.Paths[0].String() {
					t.Errorf("finding %+v", f)
				}
				if _, dup := bySubject[f.Subject]; dup {
					t.Errorf("two findings for %s", f.Subject)
				}
				bySubject[f.Subject] = f
			}
			for _, p := range a.Paths {
				f, found := bySubject[p.Key.String()]
				delete(bySubject, p.Key.String())
				switch p.Verdict {
				case model.Allow, model.PlacementDependent:
					if !found || f.Status != model.Violated {
						t.Errorf("%s (%s): finding %+v, want violated", p.Key, p.Verdict, f)
					}
				case model.Deny:
					if found {
						t.Errorf("%s is denied but has a finding %+v", p.Key, f)
					}
				case model.Unknown:
					if !found {
						t.Errorf("%s is unknown but has no finding", p.Key)
					} else if !strings.Contains(p.Outcomes, "P") && f.Status != model.Unverifiable {
						t.Errorf("%s: no passing class pair but status %s", p.Key, f.Status)
					} else if strings.Contains(p.Outcomes, "P") && f.Status != model.Violated {
						t.Errorf("%s: a passing class pair but status %s", p.Key, f.Status)
					}
				}
			}
			for subject := range bySubject {
				t.Errorf("finding for %s, which is no path", subject)
			}
		})
	}
}
