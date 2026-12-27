package conformance

import (
	"context"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// TestAnalysis holds the engine to every verdict and status probe of every
// scenario.
func TestAnalysis(t *testing.T) {
	for _, s := range Load(t, "k8s") {
		t.Run(s.Name, func(t *testing.T) {
			a := analyzeScenario(t, s)
			for _, probe := range s.Paths {
				checkProbe(t, a, probe)
			}
			for _, probe := range s.Statuses {
				checkStatus(t, s, a, probe)
			}
		})
	}
}

// TestExplain holds Explain to the summary of every path of every scenario.
func TestExplain(t *testing.T) {
	for _, s := range Load(t, "k8s") {
		t.Run(s.Name, func(t *testing.T) {
			b, analyzer := scenarioBundle(t, s), scenarioAnalyzer(t)
			for _, p := range analyzeScenario(t, s).Paths {
				d, err := analyzer.Explain(context.Background(), b, p.Key)
				if err != nil {
					t.Fatalf("Explain(%s): %v", p.Key, err)
				}
				checkAgreement(t, p, d)
			}
		})
	}
}

// checkAgreement checks the detail's key, verdict, reasons and class
// outcomes against the path's summary.
func checkAgreement(t *testing.T, p model.Path, d model.PathDetail) {
	t.Helper()
	if d.Key != p.Key || d.Verdict != p.Verdict || !slices.Equal(d.Reasons, p.Reasons) {
		t.Errorf("detail %s %s %v, summary %s %s %v", d.Key, d.Verdict, d.Reasons, p.Key, p.Verdict, p.Reasons)
	}
	if len(d.Classes) == 0 || p.Outcomes != "" && len(d.Classes) != len(p.Outcomes) {
		t.Errorf("%s: %d class results for outcomes %q", p.Key, len(d.Classes), p.Outcomes)
		return
	}
	letters := map[model.Outcome]byte{model.Pass: 'P', model.Block: 'B', model.Undetermined: 'U'}
	uniform := map[model.Verdict]byte{model.Allow: 'P', model.Deny: 'B', model.Unknown: 'U'}
	for i, c := range d.Classes {
		want := uniform[p.Verdict]
		if p.Outcomes != "" {
			want = p.Outcomes[i]
		}
		if letters[c.Outcome] != want {
			t.Errorf("%s class %d: outcome %q, summary says %c", p.Key, i, c.Outcome, want)
		}
	}
}

// scenarioBundle is the Bundle of the scenario's sources under its profile.
func scenarioBundle(t *testing.T, s Scenario) model.Bundle {
	t.Helper()
	bundle := testutil.NewBundle("lab").Profile(s.Profile)
	for _, src := range s.Sources {
		if src.Kind == model.SourceCluster {
			bundle.Cluster(src.Snapshot)
		} else {
			bundle.Git(src.Snapshot, src.Namespace)
		}
	}
	return bundle.Build(t)
}

// scenarioAnalyzer reads the scenarios with the Kubernetes adapters and
// limits no scenario comes near.
func scenarioAnalyzer(t *testing.T) core.Analyzer {
	t.Helper()
	analyzer, err := core.NewAnalyzer([]core.Adapter{k8s.New(), k8s.NewCluster()}, sets.NewIntervalSpace,
		core.Options{Limits: model.Limits{
			Endpoints:           1 << 20,
			Rules:               1 << 20,
			PrefixesPerEndpoint: 1 << 20,
			PortRangesPerPair:   1 << 20,
			Evaluations:         1 << 30,
		}})
	if err != nil {
		t.Fatalf("NewAnalyzer: %v", err)
	}
	return analyzer
}

// analyzeScenario analyzes the scenario's sources.
func analyzeScenario(t *testing.T, s Scenario) (a testutil.Listed) {
	t.Helper()
	b, analyzer := scenarioBundle(t, s), scenarioAnalyzer(t)
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("the engine panicked: %v", r)
		}
	}()
	res, err := analyzer.Analyze(context.Background(), b)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	a = testutil.List(t, res)
	if err := a.Validate(); err != nil {
		t.Fatalf("result does not validate: %v", err)
	}
	return a
}

// checkStatus checks the status of a declared expectation: satisfied when it
// has no finding, else the status of its one finding.
func checkStatus(t *testing.T, s Scenario, a testutil.Listed, probe StatusProbe) {
	t.Helper()
	if !slices.ContainsFunc(s.Sources, func(src Source) bool {
		return slices.ContainsFunc(src.Want.Expectations, func(e model.Expectation) bool {
			return e.ID == probe.Expectation
		})
	}) {
		t.Errorf("status probe %s: no source declares it", probe.Expectation)
	}
	var found []model.Finding
	for _, f := range a.Findings {
		if f.Rule == probe.Expectation {
			found = append(found, f)
		}
	}
	switch {
	case len(found) > 1:
		t.Errorf("status probe %s: %d findings, want at most one", probe.Expectation, len(found))
	case len(found) == 0 && probe.Status != model.Satisfied:
		t.Errorf("status probe %s: satisfied (no finding), want %s", probe.Expectation, probe.Status)
	case len(found) == 1 && found[0].Status != probe.Status:
		t.Errorf("status probe %s: finding %+v, want %s", probe.Expectation, found[0], probe.Status)
	}
}

// checkProbe checks that the pair's paths cover the probed range and that
// every path overlapping it has the probe's verdict and, when given, reasons.
// The paths of a validated result are sorted, so one pass finds any gap.
func checkProbe(t *testing.T, a testutil.Listed, probe Probe) {
	t.Helper()
	want := probe.Key.Ports
	next := int(want.From)
	for _, p := range a.Paths {
		got := p.Key.Ports
		if p.Key.Source != probe.Key.Source || p.Key.Destination != probe.Key.Destination ||
			got.Protocol != want.Protocol || got.To < want.From || got.From > want.To {
			continue
		}
		if int(got.From) <= next {
			next = max(next, int(got.To)+1)
		}
		if p.Verdict != probe.Verdict {
			t.Errorf("probe %s: path %s is %s %v, want %s", probe.Key, p.Key, p.Verdict, p.Reasons, probe.Verdict)
		}
		if probe.Reasons != nil && !slices.Equal(p.Reasons, probe.Reasons) {
			t.Errorf("probe %s: path %s has reasons %v, want %v", probe.Key, p.Key, p.Reasons, probe.Reasons)
		}
	}
	if next <= int(want.To) {
		t.Errorf("probe %s: no path covers port %d", probe.Key, next)
	}
}
