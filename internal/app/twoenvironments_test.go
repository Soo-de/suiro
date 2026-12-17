package app

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

const testTwoEnvRegistrations = `apiVersion: suiro/v1
kind: Registrations
environments:
  - name: "demo"
  - name: "prod"
applications:
  - name: "api"
    team: "payments"
    environment: "demo"
    source: {repoURL: "https://github.com/acme/payments", path: "deploy/demo", targetRevision: main, render: plain}
    destination: {namespace: "payments"}
  - name: "api"
    team: "payments"
    environment: "prod"
    source: {repoURL: "https://github.com/acme/payments", path: "deploy/prod", targetRevision: main, render: plain}
    destination: {namespace: "payments"}
`

// Criterion 1: the live server lists each environment's own source and
// analyzes a baseline of each from it.
func TestTwoEnvironmentsOfOneApplication(t *testing.T) {
	r := testLiveStart(t, testLiveConfig(t, testTwoEnvRegistrations))
	w := r.git.nextWatch(t)
	var watched []model.SourceID
	for _, s := range w.sources {
		watched = append(watched, s.ID)
	}
	slices.Sort(watched)
	want := []model.SourceID{"demo/payments/api", "prod/payments/api"}
	if !slices.Equal(watched, want) {
		t.Fatalf("watched %q, want %q", watched, want)
	}
	deadline := time.After(testLiveWait)
	for r.clock.requests(inputs.FirstBaselineWait) < 2 {
		select {
		case <-deadline:
			t.Fatal("the baseline loops never started")
		case <-time.After(5 * time.Millisecond):
		}
	}
	for _, id := range want {
		r.git.publish(w, testutil.Snapshot(t, model.ReadKey{Source: id}, "api.yaml", testAPIManifests))
	}
	var envs []api.Environment
	r.clock.fireUntil(t, inputs.QuietPeriod, "both baselines", func() bool {
		envs = r.environments(t)
		return len(envs) == 2 && envs[0].Baseline != nil && envs[1].Baseline != nil
	})

	for i, env := range []string{"demo", "prod"} {
		if envs[i].Name != env {
			t.Fatalf("environment %d = %q, want %q", i, envs[i].Name, env)
		}
		var l api.SourceList
		body := r.get(t, "listSources", "/api/v1/environments/"+env+"/sources", http.StatusOK)
		if err := json.Unmarshal(body, &l); err != nil {
			t.Fatal(err)
		}
		if len(l.Items) != 1 || l.Items[0].ID != want[i] || l.Items[0].Path != "deploy/"+env ||
			l.Items[0].Team != "payments" || l.Items[0].Application != "api" {
			t.Errorf("sources of %s = %s, want %s alone", env, body, want[i])
		}
		s := testLiveSummary(t, r, envs[i].Baseline.ID)
		var read []model.SourceID
		for _, in := range s.Inputs {
			read = append(read, in.Key.Source)
		}
		if s.Environment != env || s.Status != model.AnalysisDone || !slices.Equal(read, want[i:i+1]) {
			t.Errorf("baseline of %s: environment %q status %q inputs %q, want a done one of %s",
				env, s.Environment, s.Status, read, want[i])
		}
	}
}
