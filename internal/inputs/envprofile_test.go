package inputs_test

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
)

// testEnvProfileGlobal is a global profile whose values are recognisable, its
// lists sorted.
func testEnvProfileGlobal() model.ClusterProfile {
	return model.ClusterProfile{
		CNI:                      "calico",
		NetworkPolicyEnforcement: model.ToggleOn,
		KeptTagKeys:              []string{"a", "b"},
	}
}

// testEnvProfileReload writes yaml and returns once the Service has read it.
func testEnvProfileReload(t *testing.T, h *testServiceHarness, tm *fakeTimer, yaml string) *fakeTimer {
	t.Helper()
	fakeWriteRegistrations(t, h.path, yaml)
	tm.fire()
	return h.clock.next(t, fakeReload)
}

// testEnvProfileBundle fires waits until environment is analyzed and returns
// that Bundle, skipping the analyses of others.
func testEnvProfileBundle(t *testing.T, lr *testLoopRun, environment string) model.Bundle {
	t.Helper()
	for range 8 {
		b, _ := testLoopNext(t, lr)
		if b.Environment == environment {
			return b
		}
	}
	t.Fatalf("no analysis of %s", environment)
	return model.Bundle{}
}

// testEnvProfileKept requires the KeptTagKeys of the sources of a Watch list:
// want on each aws source named in it, none on any other source.
func testEnvProfileKept(t *testing.T, sources []model.Source, want map[model.SourceID][]string) {
	t.Helper()
	seen := 0
	for _, s := range sources {
		keys, ok := want[s.ID]
		if ok {
			seen++
		}
		if !slices.Equal(s.KeptTagKeys, keys) {
			t.Errorf("%s: KeptTagKeys = %q, want %q", s.ID, s.KeptTagKeys, keys)
		}
	}
	if seen != len(want) {
		t.Errorf("Watch list %q lacks some of %v", testSourceIDs(sources), want)
	}
}

func TestEnvProfileGlobalForAnEnvironmentAddedAfterStart(t *testing.T) {
	h := testServiceSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod")))
	lr := h.startLoop(t, func(c *inputs.Config) { c.GlobalProfile = testEnvProfileGlobal() })
	h.git.nextWatch(t)
	reload := h.clock.next(t, fakeReload)

	testEnvProfileReload(t, h, reload, testRegistrations([]string{"prod", "dev"}, fakeApp("a", "prod"), fakeApp("d", "dev")))
	w := h.git.nextWatch(t)
	lr.awaitWorkers(t, 2)
	lr.publishAll(t, w, 1, "x", "dev/t/d")
	lr.propagate()

	got := testEnvProfileBundle(t, lr, "dev")
	if !reflect.DeepEqual(got.Profile, testEnvProfileGlobal()) {
		t.Errorf("dev Profile = %#v, want the global one", got.Profile)
	}
	v, err := lr.svc.View("dev")
	if err != nil {
		t.Fatalf("View(dev): %v", err)
	}
	if !reflect.DeepEqual(v.Profile, testEnvProfileGlobal()) {
		t.Errorf("View(dev).Profile = %#v, want the global one", v.Profile)
	}
}

func TestEnvProfileNoneIsUnknown(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources())
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.propagate()
	got := lr.untilAnalysis(t)
	if !reflect.DeepEqual(got.Profile, model.ClusterProfile{}) {
		t.Errorf("Profile = %#v, want the zero profile", got.Profile)
	}
	v, err := lr.svc.View("prod")
	if err != nil {
		t.Fatalf("View(prod): %v", err)
	}
	if !reflect.DeepEqual(v.Profile, model.ClusterProfile{}) {
		t.Errorf("View(prod).Profile = %#v, want the zero profile", v.Profile)
	}
}

func TestEnvProfileGlobalTagKeysForEveryEnvironment(t *testing.T) {
	two := testRegistrations([]string{"dev", "prod"})
	two = fakeLayers(t, fakeLayers(t, two, "dev", fakeAWSLayer), "prod", fakeAWSLayer)
	three := testRegistrations([]string{"dev", "prod", "stage"})
	for _, env := range []string{"dev", "prod", "stage"} {
		three = fakeLayers(t, three, env, fakeAWSLayer)
	}
	h := testReadsSetup(t, two)
	h.cfg.GlobalProfile = model.ClusterProfile{KeptTagKeys: []string{"b", "a", "b"}}
	h.open(t).run(t)
	keys := []string{"a", "b"}
	testEnvProfileKept(t, h.cloud.nextWatch(t).sources, map[model.SourceID][]string{"aws/dev": keys, "aws/prod": keys})

	r := testReadsReload(t, h)
	r.write(t, three)
	testEnvProfileKept(t, h.cloud.nextWatch(t).sources,
		map[model.SourceID][]string{"aws/dev": keys, "aws/prod": keys, "aws/stage": keys})
}

func TestEnvProfileRebuildOfAGlobalBaseline(t *testing.T) {
	lr, w := testLoopStart(t, testLoopTwoSources(), func(c *inputs.Config) { c.GlobalProfile = testEnvProfileGlobal() })
	lr.publishAll(t, w, 1, "x", "prod/t/a", "prod/t/b")
	lr.propagate()
	_, rec := testLoopNext(t, lr)

	a, err := lr.h.analyses.Analysis(context.Background(), rec.id)
	if err != nil {
		t.Fatalf("Analysis(%d): %v", rec.id, err)
	}
	edits := map[string]model.ClusterProfile{
		"edited":  {CNI: "cilium", NetworkPolicyEnforcement: model.ToggleOff, KeptTagKeys: []string{"z"}},
		"removed": {},
	}
	for name, global := range edits {
		t.Run(name, func(t *testing.T) {
			svc := lr.h.open(t, func(c *inputs.Config) { c.GlobalProfile = global })
			got, err := svc.Rebuild(context.Background(), a)
			if err != nil {
				t.Fatalf("Rebuild: %v", err)
			}
			if got.Fingerprint != a.Fingerprint {
				t.Errorf("Fingerprint = %q, want %q", got.Fingerprint, a.Fingerprint)
			}
			if !reflect.DeepEqual(got.Profile, testEnvProfileGlobal()) {
				t.Errorf("Profile = %#v, want the one the analysis used", got.Profile)
			}
		})
	}
}
