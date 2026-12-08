package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/app"
	"github.com/Soo-de/suiro/internal/config"
	"github.com/Soo-de/suiro/internal/model"
)

// localRun analyzes the scenario through the CLI, from a bundle file that
// carries the scenario's profile, and returns the JSON result and exit code.
func localRun(t *testing.T, s Scenario) (model.Analysis, int) {
	t.Helper()
	data, err := json.Marshal(scenarioBundle(t, s))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "bundle.json")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	runErr := app.RunCLI(context.Background(), config.CLI{}, []string{"analyze", "--bundle", file, "--format", "json"}, &stdout, &stderr)
	code := app.ExitCode(runErr)
	if code == app.ExitNoResult {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var a model.Analysis
	d := json.NewDecoder(&stdout)
	d.DisallowUnknownFields()
	if err := d.Decode(&a); err != nil {
		t.Fatalf("decode: %v; stderr %s", err, stderr.String())
	}
	if err := a.Validate(); err != nil {
		t.Fatalf("result does not validate: %v", err)
	}
	return a, code
}

func localScenario(t *testing.T, name string) Scenario {
	t.Helper()
	all := Load(t, "k8s")
	i := slices.IndexFunc(all, func(s Scenario) bool { return s.Name == name })
	if i < 0 {
		t.Fatalf("no scenario %s", name)
	}
	return all[i]
}

// localUnusable reports whether the scenario's fixtures carry a reason that
// makes an analysis partial.
func localUnusable(s Scenario) bool {
	partial := func(code model.ReasonCode) bool {
		level := model.LevelOf(code)
		return level == model.LevelInput || level == model.LevelPartial
	}
	for _, src := range s.Sources {
		for _, p := range src.Want.Problems {
			if partial(p.Reason) {
				return true
			}
		}
	}
	for _, p := range s.Paths {
		if slices.ContainsFunc(p.Reasons, partial) {
			return true
		}
	}
	return false
}

// TestLocalNeverDenies: without a cluster profile no path of any scenario is
// denied or blocked for any class pair, and only unusable input makes the
// result partial.
func TestLocalNeverDenies(t *testing.T) {
	all := Load(t, "k8s")
	var partial []string
	for _, s := range all {
		if localUnusable(s) {
			partial = append(partial, s.Name)
		}
		t.Run(s.Name, func(t *testing.T) {
			a, code := localRun(t, s)
			wantStatus, wantCode := model.AnalysisDone, app.ExitOK
			if localUnusable(s) {
				wantStatus, wantCode = model.AnalysisPartial, app.ExitPartial
			}
			if a.Status != wantStatus || code != wantCode {
				t.Errorf("status %s and exit %d, want %s and %d", a.Status, code, wantStatus, wantCode)
			}
			if len(a.Paths) == 0 {
				t.Error("no paths")
			}
			for _, p := range a.Paths {
				if p.Verdict == model.Deny || strings.Contains(p.Outcomes, "B") {
					t.Errorf("path %s is %s with outcomes %q", p.Key, p.Verdict, p.Outcomes)
				}
			}
		})
	}
	if !slices.Contains(partial, "np-invalid") || len(partial) == len(all) {
		t.Errorf("partial scenarios %v: want np-invalid among them and not all", partial)
	}
}

// TestLocalDenyBecomesUnknown: the paths a policy denies under the lab
// profile are unknown without it, and the open ones stay allowed.
func TestLocalDenyBecomesUnknown(t *testing.T) {
	a, code := localRun(t, localScenario(t, "np-deny-all-ingress"))
	if code != app.ExitOK {
		t.Errorf("exit %d, want %d", code, app.ExitOK)
	}
	cases := []struct {
		key     string
		verdict model.Verdict
	}{
		{"k8s:apps/Deployment/default/client → k8s:apps/Deployment/default/web : tcp/0-65535", model.Unknown},
		{"internet → k8s:apps/Deployment/default/web : tcp/80", model.Unknown},
		{"k8s:apps/Deployment/default/web → k8s:apps/Deployment/other/outsider : tcp/0-65535", model.Allow},
		{"k8s:apps/Deployment/default/web → internet : tcp/443", model.Allow},
	}
	for _, c := range cases {
		key, err := model.ParsePathKey(c.key)
		if err != nil {
			t.Fatal(err)
		}
		checkProbe(t, a, Probe{Key: key, Verdict: c.verdict})
		if c.verdict != model.Unknown {
			continue
		}
		for _, p := range a.Paths {
			if p.Key.Source == key.Source && p.Key.Destination == key.Destination &&
				p.Key.Ports.Protocol == key.Ports.Protocol &&
				p.Key.Ports.From <= key.Ports.To && p.Key.Ports.To >= key.Ports.From &&
				!slices.Contains(p.Reasons, model.ReasonPolicyEnforcementUnknown) {
				t.Errorf("path %s has reasons %v, want %s among them", p.Key, p.Reasons, model.ReasonPolicyEnforcementUnknown)
			}
		}
	}
}

func TestLocalExpectations(t *testing.T) {
	a, code := localRun(t, localScenario(t, "expectations"))
	if code != app.ExitOK {
		t.Errorf("exit %d, want %d", code, app.ExitOK)
	}
	const metrics = "payments/api#web-reaches-metrics"
	found := 0
	for _, f := range a.Findings {
		if f.Mode != model.ModeWarn || !f.New {
			t.Errorf("finding %+v, want mode warn and new", f)
		}
		if f.Rule != metrics {
			continue
		}
		found++
		if f.Status != model.Unverifiable {
			t.Errorf("%s is %s, want %s", metrics, f.Status, model.Unverifiable)
		}
	}
	if found != 1 {
		t.Errorf("%d findings of %s, want 1", found, metrics)
	}
}
