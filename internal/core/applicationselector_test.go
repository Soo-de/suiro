package core_test

import (
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testSelectorApp is one application of a bundle: its registration and the
// namespace of its one Deployment.
type testSelectorApp struct{ team, name, namespace string }

// testSelectorBundle is environment's bundle of apps beside a caller whose
// egress is closed and whose expectations file demands application.
func testSelectorBundle(t *testing.T, environment, application string, apps ...testSelectorApp) model.Bundle {
	t.Helper()
	caller := model.ApplicationSourceID(environment, "other", "caller")
	x := testutil.NewBundle(environment).Profile(testutil.LabProfile())
	s := snap(t, caller, deploy("caller", "caller", "", ""), denyEgress("caller"))
	x.Git(testutil.Expectations(t, s, model.ExpectationsFileName, `apiVersion: suiro/v1
kind: Expectations
expectations:
  - name: reach
    sources: {self: true}
    destinations: {application: "`+application+`"}
    ports: [{protocol: tcp, from: 80, to: 80}]
    sourceQuantifier: all
    destinationQuantifier: all
`), "caller")
	owners := map[model.SourceID]model.Owner{caller: {Team: "other", Application: "caller"}}
	for _, a := range apps {
		id := model.ApplicationSourceID(environment, a.team, a.name)
		x.Git(snap(t, id, deploy(a.namespace, a.name, "", "")), a.namespace)
		owners[id] = model.Owner{Team: a.team, Application: a.name}
	}
	b := x.Build(t)
	// Set as inputs registers them, whatever the helper reads out of an ID.
	for i := range b.Sources {
		b.Sources[i].Owner = owners[b.Sources[i].ID]
	}
	return b
}

// Criterion 4: "<team>/<name>" picks that application of the analyzed
// environment and no other, so one file serves every environment.
func TestApplicationSelectorInTheAnalyzedEnvironment(t *testing.T) {
	apps := []testSelectorApp{
		{"shop", "web", "web"},
		{"shop", "web-two", "two"},
		{"shop2", "web", "shoptwo"},
		// Teams named as environments: their IDs end in "<env>/shop".
		{"prod", "shop", "odd"},
		{"demo", "shop", "older"},
	}
	for _, environment := range []string{"demo", "prod"} {
		t.Run(environment, func(t *testing.T) {
			a := analyze(t, testSelectorBundle(t, environment, "shop/web", apps...))
			if len(a.Findings) != 1 {
				t.Fatalf("findings = %+v, want one", a.Findings)
			}
			f := a.Findings[0]
			source, destination := dep("caller", "caller"), dep("web", "web")
			if f.Status != model.Violated || len(f.Paths) != 1 ||
				f.Paths[0].Source != source || f.Paths[0].Destination != destination {
				t.Errorf("finding = %+v, want violated by %s to %s alone", f, source, destination)
			}
			if want := environment + "/other/caller#reach"; f.Rule != want {
				t.Errorf("rule = %q, want %q", f.Rule, want)
			}
		})
	}
}

// Criterion 4: only "<team>/<name>" names an application; a source ID, a team
// or a name alone picks nothing.
func TestApplicationSelectorOtherForms(t *testing.T) {
	for _, application := range []string{"prod/shop/web", "web", "shop", "shop/we", "other/web"} {
		t.Run(application, func(t *testing.T) {
			a := analyze(t, testSelectorBundle(t, "prod", application, testSelectorApp{"shop", "web", "web"}))
			if len(a.Findings) != 1 || a.Findings[0].Kind != model.FindingUnmatched || len(a.Findings[0].Paths) != 0 {
				t.Errorf("findings = %+v, want one unmatched", a.Findings)
			}
		})
	}
}
