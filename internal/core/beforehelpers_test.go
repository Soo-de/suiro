package core_test

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testBeforeID is the ID every test Before carries.
const testBeforeID = 42

// testBefore returns the Analysis of b with its ID set, as a stored Before.
func testBefore(t testing.TB, b model.Bundle) testutil.Listed {
	t.Helper()
	a := analyze(t, b)
	a.ID = testBeforeID
	return a
}

// testWithBefore returns b with before attached; b itself is not changed.
func testWithBefore(t testing.TB, b model.Bundle, before testutil.Listed) model.Bundle {
	m := before.ToModel(t)
	b.Before = &m
	return b
}

// testOutdated is the problem inputs raises for a Before it cannot use.
func testOutdated(id model.AnalysisID) model.Problem {
	return model.Problem{Reason: model.ReasonBeforeOutdated, Subject: strconv.FormatInt(int64(id), 10)}
}

// testBrokenBefore is a Before of testBeforeBundle that core cannot use. Each
// call of broken returns a fresh Analysis that shares nothing with another.
type testBrokenBefore struct {
	name   string
	broken func(t testing.TB) testutil.Listed
}

func testBrokenBefores() []testBrokenBefore {
	mutate := func(change func(a *testutil.Listed)) func(t testing.TB) testutil.Listed {
		return func(t testing.TB) testutil.Listed {
			t.Helper()
			a := testBefore(t, testBeforeBundle(t))
			change(&a)
			return a
		}
	}
	return []testBrokenBefore{
		{"algorithm version", mutate(func(a *testutil.Listed) { a.AlgorithmVersion++ })},
		{"schema version", mutate(func(a *testutil.Listed) { a.SchemaVersion++ })},
		{"status failed", mutate(func(a *testutil.Listed) { a.Status = model.AnalysisFailed })},
		{"status no_preview", mutate(func(a *testutil.Listed) { a.Status = model.AnalysisNoPreview })},
		{"status empty", mutate(func(a *testutil.Listed) { a.Status = "" })},
		{"no ID", mutate(func(a *testutil.Listed) { a.ID = 0 })},
		{"endpoints out of order", mutate(func(a *testutil.Listed) {
			a.Endpoints[0], a.Endpoints[1] = a.Endpoints[1], a.Endpoints[0]
		})},
		{"path end not among endpoints", mutate(func(a *testutil.Listed) {
			a.Paths[0].Key.Source = "missing/endpoint"
		})},
		{"a path of a pair removed", mutate(func(a *testutil.Listed) {
			a.Paths = a.Paths[1:]
		})},
	}
}

// testBeforeBundle is the bundle every broken Before is made from.
func testBeforeBundle(t testing.TB) model.Bundle {
	t.Helper()
	return lab(t, deploy("default", "web", "", ""), deploy("default", "api", "", ""))
}

// testExplainKey is a path of testBeforeBundle.
func testExplainKey() model.PathKey {
	return pathKey(web, api, model.ProtocolTCP, 0, 65535)
}

// testAnalyzeBoth runs Analyze and Explain on b over roomy limits and returns
// both results with their errors.
func testAnalyzeBoth(t testing.TB, b model.Bundle, k model.PathKey) (model.Analysis, model.PathDetail, error, error) {
	t.Helper()
	an := newAnalyzerWith(t, adapters(), roomy())
	a, aerr := try(context.Background(), t, an, b)
	d, derr := tryExplain(context.Background(), t, an, b, k)
	return a, d, aerr, derr
}

// testNewKey names a finding within its kind and rule: the subject, and the
// locator after an "@" when it has one.
func testNewKey(f model.Finding) string {
	if f.Origin.Locator == "" {
		return f.Subject
	}
	return f.Subject + "@" + f.Origin.Locator
}

// testNewFlags returns the New flag of every finding of the kind and rule.
func testNewFlags(a testutil.Listed, kind model.FindingKind, rule string) map[string]bool {
	out := map[string]bool{}
	for _, f := range a.Findings {
		if f.Kind == kind && f.Rule == rule {
			out[testNewKey(f)] = f.New
		}
	}
	return out
}

// testWantNew checks the New flag of the findings of the kind and rule, by
// subject (and "@locator"); no other finding of them may exist.
func testWantNew(t testing.TB, a testutil.Listed, kind model.FindingKind, rule string, expected map[string]bool) {
	t.Helper()
	if got := testNewFlags(a, kind, rule); !reflect.DeepEqual(got, expected) {
		t.Errorf("New of %s findings of %s:\n got %v\nwant %v", kind, rule, got, expected)
	}
}

// testWantAllNew checks that there is at least one finding of the kind and
// rule and that every one has the New flag want.
func testWantAllNew(t testing.TB, a testutil.Listed, kind model.FindingKind, rule string, want bool) {
	t.Helper()
	got := testNewFlags(a, kind, rule)
	if len(got) == 0 {
		t.Errorf("no %s finding of %s", kind, rule)
	}
	for key, isNew := range got {
		if isNew != want {
			t.Errorf("%s finding %s of %s: New %v, want %v", kind, key, rule, isNew, want)
		}
	}
}

// testWantStatus checks that the findings of the kind and rule have exactly
// the status; it guards a case's setup, not the behaviour under test.
func testWantStatus(t testing.TB, a testutil.Listed, kind model.FindingKind, rule string, status model.ExpectationStatus) {
	t.Helper()
	n := 0
	for _, f := range a.Findings {
		if f.Kind == kind && f.Rule == rule {
			n++
			if f.Status != status {
				t.Fatalf("setup: %s finding %s of %s is %s, want %s", kind, f.Subject, rule, f.Status, status)
			}
		}
	}
	if n == 0 {
		t.Fatalf("setup: no %s finding of %s", kind, rule)
	}
}

// testDiffExpect is testDiff for bundles whose required expectations are put
// into the fragment (see withExpectations); the same ones apply on both sides.
func testDiffExpect(t testing.TB, b1 model.Bundle, l1 model.Limits, b2 model.Bundle, l2 model.Limits,
	expectations ...model.Expectation) testutil.Listed {
	t.Helper()
	before := withExpectations(t, b1, l1, expectations...)
	before.ID = testBeforeID
	m := before.ToModel(t)
	b2.Before = &m
	return withExpectations(t, b2, l2, expectations...)
}

// testWantNewAt checks that the one finding of the kind and rule at key (see
// testNewKey) exists and has the New flag want.
func testWantNewAt(t testing.TB, a testutil.Listed, kind model.FindingKind, rule, key string, want bool) {
	t.Helper()
	got, ok := testNewFlags(a, kind, rule)[key]
	if !ok {
		t.Errorf("no %s finding of %s at %q; have %v", kind, rule, key, testNewFlags(a, kind, rule))
		return
	}
	if got != want {
		t.Errorf("%s finding of %s at %q: New %v, want %v", kind, rule, key, got, want)
	}
}

// testEgressPolicy admits the pods labeled app=selected to each CIDR on its
// own ports, a flow sequence body; cidrs and ports pair up by index.
func testEgressPolicy(name, selected string, cidrs, ports []string) string {
	var rules []string
	for i, cidr := range cidrs {
		rules = append(rules, "{to: [{ipBlock: {cidr: "+cidr+"}}], ports: ["+ports[i]+"]}")
	}
	return policy("default", name, "podSelector: {matchLabels: {app: "+selected+"}}, policyTypes: [Egress], egress: ["+
		strings.Join(rules, ", ")+"]")
}
