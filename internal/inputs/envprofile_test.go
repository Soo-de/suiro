package inputs_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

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

// testEnvProfileAwait fires quiet periods until each of envs has been analyzed
// at or after call number from, and returns every Bundle analyzed since, the
// last one by environment.
func testEnvProfileAwait(t *testing.T, lr *testLoopRun, from int, envs ...string) map[string]model.Bundle {
	t.Helper()
	deadline := time.Now().Add(fakeDeadline)
	for {
		lr.quiesce(t)
		got := map[string]model.Bundle{}
		for _, b := range lr.an.calls()[from:] {
			got[b.Environment] = b
		}
		if !slices.ContainsFunc(envs, func(e string) bool { _, ok := got[e]; return !ok }) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("analyzed %d environments since call %d, want %q", len(got), from, envs)
		}
	}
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

	got := testEnvProfileAwait(t, lr, 0, "dev")["dev"]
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

// testEnvProfileFile is the Environment file of name with lines after it.
func testEnvProfileFile(name, lines string) string {
	return testRegDirEnv(name) + lines
}

// testEnvProfileRun is a running Service over dev and prod, one application
// each, with both first baselines analyzed.
type testEnvProfileRun struct {
	lr     *testLoopRun
	reload *fakeTimer
	first  map[string]model.Bundle
}

// testEnvProfileStart starts it with global as the global profile and files,
// by environment, as the lines of the Environment files.
func testEnvProfileStart(t *testing.T, global model.ClusterProfile, files map[string]string) *testEnvProfileRun {
	t.Helper()
	h := testServiceSetup(t, testRegistrations([]string{"dev", "prod"}, fakeApp("d", "dev"), fakeApp("a", "prod")))
	for env, lines := range files {
		testRegDirWrite(t, h.path, map[string]string{"environments/" + env + ".yaml": testEnvProfileFile(env, lines)})
	}
	lr := h.startLoop(t, func(c *inputs.Config) { c.GlobalProfile = global })
	w := h.git.nextWatch(t)
	r := &testEnvProfileRun{lr: lr, reload: h.clock.next(t, fakeReload)}
	lr.publishAll(t, w, 1, "x", "dev/t/d", "prod/t/a")
	r.first = testEnvProfileAwait(t, lr, 0, "dev", "prod")
	return r
}

// edit rewrites the Environment file of env and returns once the Service has
// read it.
func (r *testEnvProfileRun) edit(t *testing.T, env, lines string) {
	t.Helper()
	testRegDirWrite(t, r.lr.h.path, map[string]string{"environments/" + env + ".yaml": testEnvProfileFile(env, lines)})
	r.reload.fire()
	r.reload = r.lr.h.clock.next(t, fakeReload)
}

// wantOnly requires that the edit made after call number from gave env an
// analysis with want, gave no other environment one, and left the reads alone.
func (r *testEnvProfileRun) wantOnly(t *testing.T, from int, env string, want model.ClusterProfile) {
	t.Helper()
	got := testEnvProfileAwait(t, r.lr, from, env)
	for other := range got {
		if other != env {
			t.Errorf("%s was analyzed again after an edit of %s", other, env)
		}
	}
	if !reflect.DeepEqual(got[env].Profile, want) {
		t.Errorf("%s Profile = %#v, want %#v", env, got[env].Profile, want)
	}
	r.wantReadsKept(t)
}

func (r *testEnvProfileRun) wantReadsKept(t *testing.T) {
	t.Helper()
	r.lr.h.git.noWatch(t)
	for _, env := range []string{"dev", "prod"} {
		v, err := r.lr.svc.View(env)
		if err != nil {
			t.Fatalf("View(%q): %v", env, err)
		}
		for _, s := range v.Sources {
			if s.Digest == "" || s.State != model.SourceConnected {
				t.Errorf("%s: Digest = %q, State = %q, want the read kept", s.Source.ID, s.Digest, s.State)
			}
		}
	}
}

func TestEnvProfileOwnIsNotMergedWithGlobal(t *testing.T) {
	own := model.ClusterProfile{PodSecurityGroups: model.ToggleOn}
	r := testEnvProfileStart(t, testEnvProfileGlobal(), map[string]string{"prod": "profile: {podSecurityGroups: on}\n"})
	for env, want := range map[string]model.ClusterProfile{"prod": own, "dev": testEnvProfileGlobal()} {
		if got := r.first[env].Profile; !reflect.DeepEqual(got, want) {
			t.Errorf("%s Profile = %#v, want %#v", env, got, want)
		}
		v, err := r.lr.svc.View(env)
		if err != nil {
			t.Fatalf("View(%q): %v", env, err)
		}
		if !reflect.DeepEqual(v.Profile, want) {
			t.Errorf("View(%q).Profile = %#v, want %#v", env, v.Profile, want)
		}
	}
}

func TestEnvProfileEmptyMeansUnknown(t *testing.T) {
	r := testEnvProfileStart(t, testEnvProfileGlobal(), map[string]string{"prod": "profile: {}\n"})
	if got := r.first["prod"].Profile; !reflect.DeepEqual(got, model.ClusterProfile{}) {
		t.Errorf("prod Profile = %#v, want every value unknown", got)
	}
}

func TestEnvProfileEditReanalyzesOneEnvironment(t *testing.T) {
	r := testEnvProfileStart(t, testEnvProfileGlobal(), map[string]string{"prod": "profile: {cni: cilium}\n"})

	n := r.lr.an.callCount()
	r.edit(t, "prod", "profile: {cni: flannel}\n")
	r.wantOnly(t, n, "prod", model.ClusterProfile{CNI: "flannel"})

	// Removing the field brings the global profile back.
	n = r.lr.an.callCount()
	r.edit(t, "prod", "")
	r.wantOnly(t, n, "prod", testEnvProfileGlobal())

	// Adding one replaces it.
	n = r.lr.an.callCount()
	r.edit(t, "dev", "profile: {}\n")
	r.wantOnly(t, n, "dev", model.ClusterProfile{})
}

func TestEnvProfileRewriteWithTheSameMeaning(t *testing.T) {
	r := testEnvProfileStart(t, testEnvProfileGlobal(), map[string]string{
		"prod": "profile: {networkPolicyEnforcement: on, keptTagKeys: [a, b]}\n",
	})
	calls, saves := r.lr.an.callCount(), r.lr.h.analyses.saved()
	r.edit(t, "prod", "# a comment\nprofile:\n  keptTagKeys: [b, a, b]\n  networkPolicyEnforcement: \"on\"\n")
	r.lr.quiesce(t)
	if r.lr.an.callCount() != calls || r.lr.h.analyses.saved() != saves {
		t.Errorf("analyzed %d times and saved %d, want %d and %d",
			r.lr.an.callCount(), r.lr.h.analyses.saved(), calls, saves)
	}
	r.wantReadsKept(t)
}

func TestEnvProfileInvalidEditKeepsTheLastValid(t *testing.T) {
	h := testReadsSetup(t, testReadsProd(fakeApp("a", "prod")))
	const rel = "environments/prod.yaml"
	testRegDirPut(t, h, rel, testEnvProfileFile("prod", "profile: {cni: cilium}\n"))
	h.cfg.GlobalProfile = testEnvProfileGlobal()
	h.start(t)
	r := testReadsReload(t, h)
	h.changed.take()

	testRegDirPut(t, h, rel, testEnvProfileFile("prod", "profile: {cni: flannel, networkPolicyMode: loose}\n"))
	r.tick(t)

	f := testRegDirReadsFile(t, h, rel)
	if !strings.Contains(f.Refused, "profile: ") || !f.InForce() {
		t.Errorf("%s = %+v, want refused for its profile with the last version in force", rel, f)
	}
	logs := h.logs.named("registration file refused")
	if len(logs) != 1 || !strings.Contains(logs[0].attrs["err"], "profile: ") {
		t.Errorf(`"registration file refused" records = %v, want one naming the profile`, logs)
	}
	v := h.view(t, "prod")
	if !reflect.DeepEqual(v.Profile, model.ClusterProfile{CNI: "cilium"}) {
		t.Errorf("Profile = %#v, want the earlier one", v.Profile)
	}
	if got := testReadsViewIDs(v); !slices.Equal(got, []model.SourceID{"prod/t/a"}) {
		t.Errorf("sources = %q, want the application kept", got)
	}
	if got := h.changed.take(); len(got) != 0 {
		t.Errorf("Changed(%q), want no call", got)
	}
}

func TestEnvProfileNeverValidLeavesTheEnvironmentOut(t *testing.T) {
	h := testReadsSetup(t, testRegistrations([]string{"dev", "prod"}, fakeApp("a", "prod"), fakeApp("d", "dev")))
	const rel = "environments/prod.yaml"
	testRegDirPut(t, h, rel, testEnvProfileFile("prod", "profile: {cniName: x}\n"))
	h.open(t)

	if got := h.r.Environments(); !slices.Equal(got, []string{"dev"}) {
		t.Errorf("Environments() = %q, want dev", got)
	}
	f := testRegDirReadsFile(t, h, rel)
	if !strings.Contains(f.Refused, "profile: ") || f.InForce() || f.Name != "" {
		t.Errorf("%s = %+v, want refused and nothing from it", rel, f)
	}
	testRegDirLeftOut(t, h.r.RegistrationFiles(), "applications/prod/t/a.yaml", `environment "prod" is not in force`)
}
