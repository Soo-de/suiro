package core_test

import (
	"cmp"
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The expected findings of rules follow the frozen docs of model.Expectation,
// model.Finding and model.ExpectationStatus, and the contract of A1-5c-1.

var wantRuleOrigin = model.Origin{Source: "platform/rules", File: "rules.yaml", Line: 7}

// testForbid is a forbidden rule with the origin wantRuleOrigin; with no ports
// it covers every port of both protocols.
func testForbid(id string, sources, destinations selector, mode model.RuleMode,
	ports ...model.PortRange) model.Expectation {
	if len(ports) == 0 {
		ports = []model.PortRange{model.AllPorts()}
	}
	return model.Expectation{
		ID: id, Kind: model.ExpectForbidden, Name: id,
		Sources: sources, Destinations: destinations, Ports: ports,
		Mode: mode, Origin: wantRuleOrigin,
	}
}

func testHygiene(id string, check model.HygieneCheck) model.HygieneRule {
	return model.HygieneRule{ID: id, Name: id, Check: check}
}

func testRules(forbidden []model.Expectation, hygiene ...model.HygieneRule) model.RuleSet {
	return model.RuleSet{Version: 1, Forbidden: forbidden, Hygiene: hygiene}
}

func testWithRules(b model.Bundle, rules model.RuleSet) model.Bundle {
	b.Rules = rules
	return b
}

// testAnalyzeRules analyzes b with the rules; the result must validate.
func testAnalyzeRules(t testing.TB, b model.Bundle, rules model.RuleSet) testutil.Listed {
	t.Helper()
	return analyze(t, testWithRules(b, rules))
}

// testForbiddenFinding is the path finding of a forbidden rule written by
// testForbid with the empty origin locator.
func testForbiddenFinding(rule string, mode model.RuleMode, status model.ExpectationStatus,
	reasons []model.ReasonCode, key model.PathKey) model.Finding {
	return model.Finding{
		Kind: model.FindingForbidden, Rule: rule, Subject: key.String(), Status: status,
		New: true, Mode: mode, Paths: []model.PathKey{key}, Reasons: reasons, Origin: wantRuleOrigin,
	}
}

// testUnmatchedFinding is the Unmatched finding of a forbidden rule; locator
// is "" when no pair is left.
func testUnmatchedFinding(rule string, mode model.RuleMode, locator string) model.Finding {
	origin := wantRuleOrigin
	origin.Locator = locator
	return model.Finding{
		Kind: model.FindingUnmatched, Rule: rule, Subject: rule, Status: model.Unverifiable,
		New: true, Mode: mode, Origin: origin,
	}
}

// testHygieneFinding is a hygiene finding.
func testHygieneFinding(rule string, subject model.ObjectKey, status model.ExpectationStatus,
	reasons []model.ReasonCode, origin model.Origin) model.Finding {
	return model.Finding{
		Kind: model.FindingHygiene, Rule: rule, Subject: string(subject), Status: status,
		New: true, Reasons: reasons, Origin: origin,
	}
}

// testWantFindings is wantFindings with the expected list put in the contract's
// canonical order first: Rule, Subject as a plain string, Kind, Locator.
func testWantFindings(t testing.TB, a testutil.Listed, expected ...model.Finding) {
	t.Helper()
	sorted := slices.Clone(expected)
	slices.SortStableFunc(sorted, func(x, y model.Finding) int {
		return cmp.Or(
			cmp.Compare(x.Rule, y.Rule),
			cmp.Compare(x.Subject, y.Subject),
			cmp.Compare(string(x.Kind), string(y.Kind)),
			cmp.Compare(x.Origin.Locator, y.Origin.Locator),
		)
	})
	wantFindings(t, a, sorted...)
}

// testExplainAgrees checks that Explain gives the same detail with and
// without the rules of b.
func testExplainAgrees(t testing.TB, b, bare model.Bundle, key model.PathKey) {
	t.Helper()
	an := newAnalyzerWith(t, adapters(), roomy())
	with, err := an.Explain(context.Background(), b, key)
	if err != nil {
		t.Fatalf("Explain with rules: %v", err)
	}
	without, err := an.Explain(context.Background(), bare, key)
	if err != nil {
		t.Fatalf("Explain without rules: %v", err)
	}
	if !reflect.DeepEqual(with, without) {
		t.Errorf("Explain(%s) differs with rules:\n%+v\n%+v", key, with, without)
	}
}
