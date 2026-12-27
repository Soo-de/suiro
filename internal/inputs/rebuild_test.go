package inputs_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testRebuildDocs is a Deployment and an ingress-isolating NetworkPolicy of
// namespace, so paths into it get verdicts other than Allow.
func testRebuildDocs(namespace string) string {
	return fmt.Sprintf(`apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: %[1]s}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: [{name: app, ports: [{containerPort: 80}]}]}}}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: deny-ingress, namespace: %[1]s}
spec: {podSelector: {}, policyTypes: [Ingress]}
`, namespace)
}

// testRebuildRead is a complete read of id with workloads in the namespaces,
// at revision "rev-<id>"; problems are the snapshot's own.
func testRebuildRead(t *testing.T, id model.SourceID, problems []model.Problem, namespaces ...string) model.Snapshot {
	t.Helper()
	var docs []string
	for _, ns := range namespaces {
		docs = append(docs, testRebuildDocs(ns))
	}
	s := testutil.Snapshot(t, model.ReadKey{Source: id}, "app.yaml", strings.Join(docs, "---\n"))
	s.Problems = problems
	s.Revision = "rev-" + string(id)
	return fakeRehash(t, s)
}

// testRebuildCase is one baseline built by hand.
type testRebuildCase struct {
	env      string
	snaps    []model.Snapshot // saved in the read store and given to Assemble
	problems []model.Problem  // on top of the file's overlap problems
	profile  model.ClusterProfile
	rules    model.RuleSet
	used     map[model.SourceID][]string
	before   *testutil.Listed
}

// testRebuilt is a baseline as the loop would have left it.
type testRebuilt struct {
	bundle   model.Bundle
	analysis testutil.Listed // stored, with its ID
}

// testRebuildStore assembles, analyzes and stores the baseline c of the
// harness's current file.
func testRebuildStore(t *testing.T, h *testServiceHarness, c testRebuildCase) testRebuilt {
	t.Helper()
	if c.env == "" {
		c.env = "prod"
	}
	regs := testLoad(t, h.yaml)
	problems := append(regs.Problems(c.env), c.problems...)
	h.reads.preload(t, c.snaps...)
	var before *model.Analysis
	if c.before != nil {
		m := c.before.ToModel(t)
		before = &m
	}
	b, err := inputs.Assemble(inputs.BundleInput{
		Kind: model.AnalysisBaseline, Environment: c.env,
		Sources:        testSources(t, regs, c.env, model.ClusterProfile{}),
		Snapshots:      c.snaps,
		UsedNamespaces: c.used,
		Problems:       problems,
		Profile:        c.profile,
		Rules:          c.rules,
		Before:         before,
	}, testServiceLimits)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	a, err := h.analyzer.Analyze(context.Background(), b)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	id, err := h.analyses.SaveAnalysis(context.Background(), a)
	if err != nil {
		t.Fatalf("SaveAnalysis: %v", err)
	}
	return testRebuilt{bundle: b, analysis: testRebuildStored(t, h, id)}
}

// testRebuildStored is analysis id with the paths, which Analysis leaves out.
func testRebuildStored(t *testing.T, h *testServiceHarness, id model.AnalysisID) testutil.Listed {
	t.Helper()
	res, err := h.analyses.Analysis(context.Background(), id)
	if err != nil {
		t.Fatalf("Analysis(%d): %v", id, err)
	}
	page, err := h.analyses.Paths(context.Background(), id, store.PathFilter{}, store.Page{Limit: 1 << 20})
	if err != nil || page.More {
		t.Fatalf("Paths(%d): More = %t, error = %v", id, page.More, err)
	}
	stored := testutil.List(t, res)
	stored.Paths = page.Paths
	return stored
}

// testRebuildTwo is a file with two applications and a baseline over both.
func testRebuildTwo(t *testing.T, mod func(*testRebuildCase)) (*testServiceHarness, testRebuilt) {
	t.Helper()
	h := testServiceSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod")))
	c := testRebuildCase{snaps: []model.Snapshot{
		testRebuildRead(t, "prod/t/a", nil, "a"),
		testRebuildRead(t, "prod/t/b", nil, "b"),
	}}
	if mod != nil {
		mod(&c)
	}
	return h, testRebuildStore(t, h, c)
}

func testRebuildLogged(l *fakeLogs) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.records)
}

type testStoreState struct {
	readSaves, analysisSaves int
	latest                   []store.ReadRecord
}

func testRebuildState(t *testing.T, h *testServiceHarness) testStoreState {
	t.Helper()
	latest, err := h.reads.LatestReads(context.Background())
	if err != nil {
		t.Fatalf("LatestReads: %v", err)
	}
	return testStoreState{len(h.reads.saveCalls()), h.analyses.saved(), latest}
}

// testRebuildOK rebuilds a with svc and requires that it succeeds and that
// neither store, nor the log, changed. It returns the Bundle.
func testRebuildOK(t *testing.T, h *testServiceHarness, svc *inputs.Service, a testutil.Listed) model.Bundle {
	t.Helper()
	before := testRebuildState(t, h)
	got, err := svc.Rebuild(context.Background(), a.ToModel(t))
	if err != nil {
		t.Fatalf("Rebuild(analysis %d): %v", a.ID, err)
	}
	if after := testRebuildState(t, h); !reflect.DeepEqual(before, after) {
		t.Errorf("Rebuild changed the stores: before %+v, after %+v", before, after)
	}
	if got.Fingerprint != a.Fingerprint {
		t.Errorf("Fingerprint = %q, want the stored %q", got.Fingerprint, a.Fingerprint)
	}
	return got
}

// testRebuildSame requires that got is the Bundle orig was analyzed from, as
// far as Explain can tell.
func testRebuildSame(t *testing.T, got model.Bundle, r testRebuilt) {
	t.Helper()
	orig := r.bundle
	if got.Fingerprint != orig.Fingerprint {
		t.Errorf("Fingerprint = %q, want the original's %q", got.Fingerprint, orig.Fingerprint)
	}
	if got.Kind != orig.Kind || got.Environment != orig.Environment {
		t.Errorf("Kind, Environment = %q, %q, want %q, %q", got.Kind, got.Environment, orig.Kind, orig.Environment)
	}
	if !reflect.DeepEqual(got.Sources, orig.Sources) {
		t.Errorf("Sources = %+v, want %+v", got.Sources, orig.Sources)
	}
	type snap struct {
		Key      model.ReadKey
		Digest   model.Digest
		Revision string
	}
	short := func(list []model.Snapshot) []snap {
		out := []snap{}
		for _, s := range list {
			out = append(out, snap{s.Key, s.Digest, s.Revision})
		}
		return out
	}
	if g, w := short(got.Snapshots), short(orig.Snapshots); !slices.Equal(g, w) {
		t.Errorf("Snapshots = %+v, want %+v", g, w)
	}
	if got.Before != nil {
		t.Errorf("Before = %+v, want nil", got.Before)
	}
	if got.ToolVersion != r.analysis.ToolVersion || got.SchemaVersion != r.analysis.SchemaVersion ||
		got.AlgorithmVersion != r.analysis.AlgorithmVersion {
		t.Errorf("versions = %q, %d, %d, want the analysis's %q, %d, %d",
			got.ToolVersion, got.SchemaVersion, got.AlgorithmVersion,
			r.analysis.ToolVersion, r.analysis.SchemaVersion, r.analysis.AlgorithmVersion)
	}
}

// testRebuildRefused requires that Rebuild of a wraps ErrNotRebuildable and
// returns no usable Bundle.
func testRebuildRefused(t *testing.T, svc *inputs.Service, a testutil.Listed) error {
	t.Helper()
	b, err := svc.Rebuild(context.Background(), a.ToModel(t))
	if !errors.Is(err, inputs.ErrNotRebuildable) {
		t.Fatalf("Rebuild(analysis %d) = %v, want an error wrapping ErrNotRebuildable", a.ID, err)
	}
	if b.Fingerprint != "" && b.Fingerprint == a.Fingerprint {
		t.Errorf("Rebuild refused yet returned a Bundle with the fingerprint")
	}
	return err
}

func TestRebuildTwoGitSources(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	if len(r.analysis.Inputs) != 2 {
		t.Fatalf("stored Inputs = %+v, want 2", r.analysis.Inputs)
	}
	svc := h.open(t)
	testRebuildSame(t, testRebuildOK(t, h, svc, r.analysis), r)
}

func TestRebuildLeavesTheLogAlone(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	logs := &fakeLogs{}
	svc := h.open(t, func(c *inputsConfig) { c.Log = logs.logger() })
	n := testRebuildLogged(logs)
	testRebuildOK(t, h, svc, r.analysis)
	if got := testRebuildLogged(logs); got != n {
		t.Errorf("Rebuild logged %d records: %v", got-n, logs.records[n:])
	}
}

func TestRebuildOverlappingRegistrations(t *testing.T) {
	same := func(name string) testApp { return testApp{"t", name, "prod", fakeRepo, "deploy", "shared"} }
	h := testServiceSetup(t, testRegistrations([]string{"prod"}, same("a"), same("b")))
	regs := testLoad(t, h.yaml)
	overlap := 0
	for _, p := range regs.Problems("prod") {
		if p.Reason == model.ReasonRegistrationOverlap {
			overlap++
		}
	}
	if overlap != 2 {
		t.Fatalf("the file raises %d overlap warnings, want 2 (one per application)", overlap)
	}
	r := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{
		testRebuildRead(t, "prod/t/a", nil, "shared"),
		testRebuildRead(t, "prod/t/b", nil, "shared"),
	}})
	if !slices.ContainsFunc(r.analysis.Problems, func(p model.Problem) bool { return p.Reason == model.ReasonRegistrationOverlap }) {
		t.Fatalf("the stored analysis has no overlap problem: %+v", r.analysis.Problems)
	}
	testRebuildSame(t, testRebuildOK(t, h, h.open(t), r.analysis), r)
}

func TestRebuildStaleMismatchedAndUnreadSources(t *testing.T) {
	h := testServiceSetup(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod"), fakeApp("c", "prod")))
	r := testRebuildStore(t, h, testRebuildCase{
		snaps: []model.Snapshot{
			testRebuildRead(t, "prod/t/a", nil, "a"),
			testRebuildRead(t, "prod/t/b", nil, "b"),
		},
		problems: []model.Problem{
			{Reason: model.ReasonSourceStale, Subject: "prod/t/a", Message: "the latest read attempt failed"},
			{Reason: model.ReasonDigestMismatch, Subject: "prod/t/b", Message: "the fetched snapshot was ignored"},
		},
	})
	have := map[model.ReasonCode]bool{}
	for _, p := range r.analysis.Problems {
		have[p.Reason] = true
	}
	for _, want := range []model.ReasonCode{model.ReasonSourceStale, model.ReasonDigestMismatch, model.ReasonSourceUnread} {
		if !have[want] {
			t.Fatalf("the stored analysis lacks %s: %+v", want, r.analysis.Problems)
		}
	}
	got := testRebuildOK(t, h, h.open(t), r.analysis)
	testRebuildSame(t, got, r)
	if !reflect.DeepEqual(got.Problems, r.bundle.Problems) {
		t.Errorf("Problems = %+v, want %+v", got.Problems, r.bundle.Problems)
	}
}

func TestRebuildAdminProfile(t *testing.T) {
	profile := model.ClusterProfile{
		NetworkPolicyEnforcement: model.ToggleOn,
		NodeGroups: []model.NodeGroup{{
			Name: "workers", Subnets: []string{"subnet-a", "subnet-b"}, SecurityGroups: []string{"sg-1", "sg-2"},
		}},
	}
	h, r := testRebuildTwo(t, func(c *testRebuildCase) { c.profile = profile })
	if r.analysis.Profile.NetworkPolicyEnforcement != model.ToggleOn ||
		r.analysis.Profile.Sources["networkPolicyEnforcement"] != model.ProfileFromAdmin {
		t.Fatalf("the stored profile does not carry the admin value: %+v", r.analysis.Profile)
	}
	got := testRebuildOK(t, h, h.open(t), r.analysis)
	testRebuildSame(t, got, r)
	if got.Profile.NetworkPolicyEnforcement != model.ToggleOn {
		t.Errorf("Profile = %+v, want networkPolicyEnforcement on", got.Profile)
	}
	if got.Profile.Sources != nil {
		t.Errorf("Profile.Sources = %v, want nil", got.Profile.Sources)
	}
}

func TestRebuildAdminProfileDoesNotShareMemory(t *testing.T) {
	profile := model.ClusterProfile{NodeGroups: []model.NodeGroup{{Name: "w", Subnets: []string{"s1"}, SecurityGroups: []string{"g1"}}}}
	h, r := testRebuildTwo(t, func(c *testRebuildCase) { c.profile = profile })
	svc := h.open(t)
	a := r.analysis
	got := testRebuildOK(t, h, svc, a)
	if len(got.Profile.NodeGroups) != 1 {
		t.Fatalf("Profile = %+v", got.Profile)
	}
	got.Profile.NodeGroups[0].Subnets[0] = "scribbled"
	if a.Profile.NodeGroups[0].Subnets[0] != "s1" {
		t.Errorf("changing the rebuilt profile changed the stored analysis's: %+v", a.Profile.NodeGroups)
	}
}

func TestRebuildZeroProfile(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	got := testRebuildOK(t, h, h.open(t), r.analysis)
	if !reflect.DeepEqual(got.Profile, model.ClusterProfile{}) {
		t.Errorf("Profile = %+v, want the zero profile", got.Profile)
	}
}

func TestRebuildLeavesAWSValuesOutOfTheProfile(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	a := r.analysis
	a.Profile.CNI = "vpc-cni"
	a.Profile.Sources = map[string]model.ProfileSource{"cni": model.ProfileFromAWS}
	got := testRebuildOK(t, h, h.open(t), a)
	testRebuildSame(t, got, r)
	if got.Profile.CNI != "" {
		t.Errorf("Profile.CNI = %q, want it left out", got.Profile.CNI)
	}
}

func TestRebuildRuleSet(t *testing.T) {
	rs := model.RuleSet{Version: 3}
	h, r := testRebuildTwo(t, func(c *testRebuildCase) { c.rules = rs })
	if r.analysis.RuleSetVersion != 3 {
		t.Fatalf("stored RuleSetVersion = %d, want 3", r.analysis.RuleSetVersion)
	}
	rules := fakeRulesOf(rs)
	svc := h.open(t, func(c *inputsConfig) { c.RuleStore = rules })
	got := testRebuildOK(t, h, svc, r.analysis)
	testRebuildSame(t, got, r)
	if !reflect.DeepEqual(got.Rules, rs) {
		t.Errorf("Rules = %+v, want %+v", got.Rules, rs)
	}
	if asked := rules.calls(); !slices.Equal(asked, []int64{3}) {
		t.Errorf("RuleSet asked for versions %v, want exactly [3]", asked)
	}
}

func TestRebuildRuleSetVersionZeroSkipsTheRuleStore(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	rules := &fakeRuleStore{get: func(v int64) (model.RuleSet, error) {
		t.Errorf("RuleSet(%d) called for an analysis without rules", v)
		return model.RuleSet{}, store.ErrNotFound
	}}
	svc := h.open(t, func(c *inputsConfig) { c.RuleStore = rules })
	got := testRebuildOK(t, h, svc, r.analysis)
	testRebuildSame(t, got, r)
	if !reflect.DeepEqual(got.Rules, model.RuleSet{}) {
		t.Errorf("Rules = %+v, want the empty rule set", got.Rules)
	}
	if asked := rules.calls(); len(asked) != 0 {
		t.Errorf("RuleSet called with %v", asked)
	}
}

// testRebuildChain stores three baselines of one application X: 1 reads
// namespaces a and b; 2 and 3 carry an unusable read of X and the namespaces
// of 1 as extras, 2 compared with 1 and 3 with 2. It returns the harness and
// the three.
func testRebuildChain(t *testing.T) (*testServiceHarness, [3]testRebuilt) {
	t.Helper()
	h := testServiceSetup(t, testRegistrations([]string{"prod"}, fakeApp("x", "prod")))
	broken := func() model.Snapshot {
		return testRebuildRead(t, "prod/t/x", []model.Problem{
			{Reason: model.ReasonRenderFailed, Subject: "prod/t/x", Message: "chart does not render"},
		}, "c")
	}
	var out [3]testRebuilt
	out[0] = testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
	extra := map[model.SourceID][]string{"prod/t/x": {"a", "b"}}
	out[1] = testRebuildStore(t, h, testRebuildCase{
		snaps: []model.Snapshot{broken()}, used: extra, before: &out[0].analysis,
	})
	out[2] = testRebuildStore(t, h, testRebuildCase{
		snaps: []model.Snapshot{broken()}, used: extra, before: &out[1].analysis,
	})
	if out[1].analysis.Base != out[0].analysis.ID || out[2].analysis.Base != out[1].analysis.ID {
		t.Fatalf("Base = %d, %d, want %d, %d", out[1].analysis.Base, out[2].analysis.Base, out[0].analysis.ID, out[1].analysis.ID)
	}
	return h, out
}

func TestRebuildFallbackNamespacesFromTheBaseChain(t *testing.T) {
	h, chain := testRebuildChain(t)
	svc := h.open(t)
	for i, r := range chain {
		t.Run(fmt.Sprintf("baseline %d", i+1), func(t *testing.T) {
			testRebuildSame(t, testRebuildOK(t, h, svc, r.analysis), r)
		})
	}
	got, err := svc.Rebuild(context.Background(), chain[1].analysis.ToModel(t))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b"}; !slices.Equal(got.UsedNamespaces["prod/t/x"], want) {
		t.Errorf("UsedNamespaces[prod/t/x] = %v, want %v", got.UsedNamespaces["prod/t/x"], want)
	}
}

func TestRebuildWithoutTheFallbackIsRefused(t *testing.T) {
	h, chain := testRebuildChain(t)
	// Baseline 2 again, analyzed without the extra namespaces.
	bare := testRebuildStore(t, h, testRebuildCase{
		snaps:  []model.Snapshot{testRebuildRead(t, "prod/t/x", []model.Problem{{Reason: model.ReasonRenderFailed, Subject: "prod/t/x", Message: "chart does not render"}}, "c")},
		before: &chain[0].analysis,
	})
	err := testRebuildRefused(t, h.open(t), bare.analysis)
	if !strings.Contains(err.Error(), "fingerprint") {
		t.Errorf("error = %q, want it to name the fingerprint", err)
	}
}

func TestRebuildExplainAgreesWithTheStoredPaths(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	if len(r.analysis.Paths) == 0 {
		t.Fatal("the stored analysis has no paths")
	}
	b := testRebuildOK(t, h, h.open(t), r.analysis)
	for _, p := range r.analysis.Paths {
		d, err := h.analyzer.Explain(context.Background(), b, p.Key)
		if err != nil {
			t.Fatalf("Explain(%s): %v", p.Key, err)
		}
		if d.Key != p.Key || d.Verdict != p.Verdict || !slices.Equal(d.Reasons, p.Reasons) {
			t.Errorf("Explain(%s) = %s %v, want the stored %s %v", p.Key, d.Verdict, d.Reasons, p.Verdict, p.Reasons)
		}
	}
}

func TestRebuildKeepsTheVersionsOfTheStoredAnalysis(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	b := r.bundle
	b.AlgorithmVersion = 2
	fp, err := model.ComputeFingerprint(b, testServiceLimits)
	if err != nil {
		t.Fatal(err)
	}
	a := r.analysis
	a.AlgorithmVersion, a.Fingerprint = 2, fp

	got := testRebuildOK(t, h, h.open(t), a)
	if got.AlgorithmVersion != 2 || got.Fingerprint != fp {
		t.Fatalf("AlgorithmVersion, Fingerprint = %d, %q, want 2, %q", got.AlgorithmVersion, got.Fingerprint, fp)
	}
	_, err = h.analyzer.Explain(context.Background(), got, a.Paths[0].Key)
	if !errors.Is(err, core.ErrVersion) {
		t.Errorf("Explain = %v, want core.ErrVersion", err)
	}
}

func TestRebuildIsSafeForConcurrentUse(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	svc := h.open(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := svc.Rebuild(context.Background(), r.analysis.ToModel(t))
			if err != nil || b.Fingerprint != r.analysis.Fingerprint {
				t.Errorf("Rebuild = %q, %v", b.Fingerprint, err)
			}
		}()
	}
	wg.Wait()
}

func TestRebuildRefusesChangedRegistrations(t *testing.T) {
	two := []testApp{fakeApp("a", "prod"), fakeApp("b", "prod")}
	tests := []struct {
		name string
		yaml string
	}{
		{"one more application", testRegistrations([]string{"prod"}, append(slices.Clone(two), fakeApp("c", "prod"))...)},
		{"an application removed", testRegistrations([]string{"prod"}, two[0])},
		{"the environment no longer declared", testRegistrations([]string{"dev"}, fakeApp("a", "dev"), fakeApp("b", "dev"))},
		{"an application moved", testRegistrations([]string{"prod"}, two[0], testApp{"t", "b", "prod", fakeRepo, "elsewhere", "b"})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, r := testRebuildTwo(t, nil)
			svc := h.reopen(t, tt.yaml)
			_ = testRebuildRefused(t, svc, r.analysis)
		})
	}
}

func TestRebuildRefusesAMissingBody(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	svc := h.reopen(t, h.yaml, func(c *inputsConfig) { c.ReadStore = fakeNewStore() })
	err := testRebuildRefused(t, svc, r.analysis)
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("error = %v, want it to wrap store.ErrNotFound too", err)
	}
}

func TestRebuildRefusesOtherLimits(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	svc := h.open(t, func(c *inputsConfig) { c.Limits.Evaluations++ })
	_ = testRebuildRefused(t, svc, r.analysis)
}

func TestRebuildRefusesWhatIsNotAFinishedBaseline(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	svc := h.open(t)
	t.Run("failed", func(t *testing.T) {
		a := r.analysis
		a.Status = model.AnalysisFailed
		_ = testRebuildRefused(t, svc, a)
	})
	t.Run("no preview", func(t *testing.T) {
		a := r.analysis
		a.Status = model.AnalysisNoPreview
		_ = testRebuildRefused(t, svc, a)
	})
	t.Run("pull request", func(t *testing.T) {
		a := r.analysis
		a.Kind = model.AnalysisPullRequest
		a.PullRequest = &model.PullRequest{RepoURL: fakeRepo, Number: 7}
		err := testRebuildRefused(t, svc, a)
		fakeContains(t, err.Error(), "only baselines are rebuilt")
	})
	t.Run("input of a pull request", func(t *testing.T) {
		a := r.analysis
		a.Inputs = slices.Clone(a.Inputs)
		a.Inputs[0].Key.PullRequest = 7
		_ = testRebuildRefused(t, svc, a)
	})
	t.Run("input of an unregistered source", func(t *testing.T) {
		a := r.analysis
		a.Inputs = slices.Clone(a.Inputs)
		a.Inputs[0].Key.Source = "prod/t/ghost"
		_ = testRebuildRefused(t, svc, a)
	})
	t.Run("other fingerprint", func(t *testing.T) {
		a := r.analysis
		a.Fingerprint = model.Digest("sha256:" + strings.Repeat("0", 64))
		_ = testRebuildRefused(t, svc, a)
	})
}

func TestRebuildRefusesARuleSetThatIsGone(t *testing.T) {
	rs := model.RuleSet{Version: 3}
	h, r := testRebuildTwo(t, func(c *testRebuildCase) { c.rules = rs })
	t.Run("no rule store", func(t *testing.T) {
		_ = testRebuildRefused(t, h.open(t), r.analysis)
	})
	t.Run("version not found", func(t *testing.T) {
		rules := &fakeRuleStore{get: func(int64) (model.RuleSet, error) { return model.RuleSet{}, store.ErrNotFound }}
		err := testRebuildRefused(t, h.open(t, func(c *inputsConfig) { c.RuleStore = rules }), r.analysis)
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("error = %v, want it to wrap store.ErrNotFound too", err)
		}
	})
	t.Run("another version returned", func(t *testing.T) {
		rules := &fakeRuleStore{get: func(int64) (model.RuleSet, error) { return model.RuleSet{Version: 4}, nil }}
		_ = testRebuildRefused(t, h.open(t, func(c *inputsConfig) { c.RuleStore = rules }), r.analysis)
	})
}

func TestRebuildReturnsOtherStoreErrorsPlain(t *testing.T) {
	boom := errors.New("disk on fire")
	t.Run("read store", func(t *testing.T) {
		h, r := testRebuildTwo(t, nil)
		svc := h.open(t)
		fakeFailSnapshot(h.reads, boom)
		_, err := svc.Rebuild(context.Background(), r.analysis.ToModel(t))
		if err == nil || errors.Is(err, inputs.ErrNotRebuildable) {
			t.Fatalf("Rebuild = %v, want an error that is not ErrNotRebuildable", err)
		}
		if !errors.Is(err, boom) {
			t.Errorf("error = %v, want it to wrap the store's", err)
		}
	})
	t.Run("rule store", func(t *testing.T) {
		rs := model.RuleSet{Version: 3}
		h, r := testRebuildTwo(t, func(c *testRebuildCase) { c.rules = rs })
		rules := &fakeRuleStore{get: func(int64) (model.RuleSet, error) { return model.RuleSet{}, boom }}
		_, err := h.open(t, func(c *inputsConfig) { c.RuleStore = rules }).Rebuild(context.Background(), r.analysis.ToModel(t))
		if err == nil || errors.Is(err, inputs.ErrNotRebuildable) || !errors.Is(err, boom) {
			t.Errorf("Rebuild = %v, want the rule store's error, not ErrNotRebuildable", err)
		}
	})
	t.Run("analysis store during the fallback walk", func(t *testing.T) {
		h, chain := testRebuildChain(t)
		svc := h.reopen(t, h.yaml, func(c *inputsConfig) { c.AnalysisStore = fakeBrokenAnalyses{h.analyses, boom} })
		_, err := svc.Rebuild(context.Background(), chain[1].analysis.ToModel(t))
		if err == nil || errors.Is(err, inputs.ErrNotRebuildable) || !errors.Is(err, boom) {
			t.Errorf("Rebuild = %v, want the analysis store's error, not ErrNotRebuildable", err)
		}
	})
}

// fakeBrokenAnalyses fails Analysis reads, which the fallback walk makes.
type fakeBrokenAnalyses struct {
	*fakeAnalyses
	err error
}

func (s fakeBrokenAnalyses) Analysis(context.Context, model.AnalysisID) (model.Analysis, error) {
	return model.Analysis{}, s.err
}

// testRebuildX is a harness over one application, prod/t/x.
func testRebuildX(t *testing.T) *testServiceHarness {
	t.Helper()
	return testServiceSetup(t, testRegistrations([]string{"prod"}, fakeApp("x", "prod")))
}

// testRebuildBroken is a read of prod/t/x that renders with a failure, so its
// namespaces must come from an older analysis.
func testRebuildBroken(t *testing.T) model.Snapshot {
	t.Helper()
	return testRebuildRead(t, "prod/t/x", []model.Problem{
		{Reason: model.ReasonRenderFailed, Subject: "prod/t/x", Message: "chart does not render"},
	}, "c")
}

// testRebuildClusterOnly is a usable read of prod/t/x with no namespaced object.
func testRebuildClusterOnly(t *testing.T) model.Snapshot {
	t.Helper()
	s := testutil.Snapshot(t, model.ReadKey{Source: "prod/t/x"}, "app.yaml", testRebuildNamespaceDoc)
	s.Revision = "rev-t/x"
	return fakeRehash(t, s)
}

const testRebuildNamespaceDoc = "apiVersion: v1\nkind: Namespace\nmetadata: {name: cluster-one}\n"

func testRebuildIDString(a testutil.Listed) string { return strconv.FormatInt(int64(a.ID), 10) }

// testRebuildEdit stores a copy of r's analysis changed by edit and returns it
// as stored, with r's Bundle.
func testRebuildEdit(t *testing.T, h *testServiceHarness, r testRebuilt, edit func(*model.Analysis)) testRebuilt {
	t.Helper()
	a := r.analysis
	a.Inputs = slices.Clone(a.Inputs)
	a.Problems = slices.Clone(a.Problems)
	edit(&a.Analysis)
	id, err := h.analyses.SaveAnalysis(context.Background(), a.ToModel(t))
	if err != nil {
		t.Fatalf("SaveAnalysis(edited): %v", err)
	}
	return testRebuilt{bundle: r.bundle, analysis: testRebuildStored(t, h, id)}
}

// testRebuildLinks stores n baselines of prod/t/x: the first reads namespaces a and
// b; each later one reads prod/t/x with a failure, carries a and b as extras and is
// compared with the one before.
func testRebuildLinks(t *testing.T, h *testServiceHarness, n int) []testRebuilt {
	t.Helper()
	extra := map[model.SourceID][]string{"prod/t/x": {"a", "b"}}
	out := []testRebuilt{testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})}
	for len(out) < n {
		prev := out[len(out)-1]
		out = append(out, testRebuildStore(t, h, testRebuildCase{
			snaps: []model.Snapshot{testRebuildBroken(t)}, used: extra, before: &prev.analysis,
		}))
	}
	return out
}

func TestRebuildProfileListsAreSortedUniqueAndNonNil(t *testing.T) {
	profile := model.ClusterProfile{NodeGroups: []model.NodeGroup{
		{Name: "w1", Subnets: []string{"subnet-a", "subnet-b"}, SecurityGroups: []string{"sg-1", "sg-2"}},
		{Name: "w2", Subnets: []string{}, SecurityGroups: []string{}},
	}}
	h, r := testRebuildTwo(t, func(c *testRebuildCase) { c.profile = profile })
	a := r.analysis
	a.Profile.NodeGroups = []model.NodeGroup{
		{Name: "w1", Subnets: []string{"subnet-b", "subnet-a", "subnet-b"}, SecurityGroups: []string{"sg-2", "sg-1", "sg-1", "sg-2"}},
		{Name: "w2"},
	}
	got := testRebuildOK(t, h, h.open(t), a)
	testRebuildSame(t, got, r)
	if len(got.Profile.NodeGroups) != 2 {
		t.Fatalf("Profile.NodeGroups = %+v, want 2", got.Profile.NodeGroups)
	}
	w1, w2 := got.Profile.NodeGroups[0], got.Profile.NodeGroups[1]
	if !slices.Equal(w1.Subnets, []string{"subnet-a", "subnet-b"}) || !slices.Equal(w1.SecurityGroups, []string{"sg-1", "sg-2"}) {
		t.Errorf("w1 = %+v, want sorted unique lists", w1)
	}
	if w2.Subnets == nil || w2.SecurityGroups == nil || len(w2.Subnets) != 0 || len(w2.SecurityGroups) != 0 {
		t.Errorf("w2 = %#v, want empty non-nil lists", w2)
	}
}

func TestRebuildFallbackHopLimit(t *testing.T) {
	h := testRebuildX(t)
	links := testRebuildLinks(t, h, 17)
	last := links[16]
	svc := h.open(t)
	// Baseline 17 reads 16 analyses, the 16th being baseline 1.
	testRebuildSame(t, testRebuildOK(t, h, svc, last.analysis), last)

	extra := map[model.SourceID][]string{"prod/t/x": {"a", "b"}}
	carried := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildBroken(t)}, used: extra, before: &last.analysis})
	_ = testRebuildRefused(t, svc, carried.analysis)
	bare := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildBroken(t)}, before: &last.analysis})
	got := testRebuildOK(t, h, svc, bare.analysis)
	if ns, ok := got.UsedNamespaces["prod/t/x"]; ok {
		t.Errorf("UsedNamespaces[prod/t/x] = %v, want none past the hop limit", ns)
	}
}

func TestRebuildFallbackPassesOverUnusableRefs(t *testing.T) {
	tests := []struct {
		name string
		edit func(t *testing.T, h *testServiceHarness, snap model.Snapshot, a *model.Analysis)
	}{
		{"pull request ref", func(t *testing.T, h *testServiceHarness, snap model.Snapshot, a *model.Analysis) {
			pr := snap
			pr.Key.PullRequest = 7
			h.reads.preload(t, pr)
			a.Inputs[0].Key.PullRequest = 7
		}},
		{"ref without a body", func(_ *testing.T, _ *testServiceHarness, _ model.Snapshot, a *model.Analysis) {
			a.Inputs[0].Digest = model.Digest("sha256:" + strings.Repeat("0", 64))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := testRebuildX(t)
			a1 := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
			s2 := testRebuildRead(t, "prod/t/x", nil, "c")
			a2 := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{s2}, before: &a1.analysis})
			skipped := testRebuildEdit(t, h, a2, func(a *model.Analysis) { tt.edit(t, h, s2, a) })

			older := testRebuildStore(t, h, testRebuildCase{
				snaps: []model.Snapshot{testRebuildBroken(t)}, before: &skipped.analysis,
				used: map[model.SourceID][]string{"prod/t/x": {"a", "b"}},
			})
			skippedNS := testRebuildStore(t, h, testRebuildCase{
				snaps: []model.Snapshot{testRebuildBroken(t)}, before: &skipped.analysis,
				used: map[model.SourceID][]string{"prod/t/x": {"c"}},
			})
			svc := h.open(t)
			testRebuildSame(t, testRebuildOK(t, h, svc, older.analysis), older)
			_ = testRebuildRefused(t, svc, skippedNS.analysis)
		})
	}
}

func TestRebuildFallbackStopsAtAReadWithoutNamespaces(t *testing.T) {
	h := testRebuildX(t)
	a1 := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
	a2 := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildClusterOnly(t)}, before: &a1.analysis})

	bare := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildBroken(t)}, before: &a2.analysis})
	older := testRebuildStore(t, h, testRebuildCase{
		snaps: []model.Snapshot{testRebuildBroken(t)}, before: &a2.analysis,
		used: map[model.SourceID][]string{"prod/t/x": {"a", "b"}},
	})
	svc := h.open(t)
	got := testRebuildOK(t, h, svc, bare.analysis)
	testRebuildSame(t, got, bare)
	if ns, ok := got.UsedNamespaces["prod/t/x"]; ok {
		t.Errorf("UsedNamespaces[prod/t/x] = %v, want no entry", ns)
	}
	_ = testRebuildRefused(t, svc, older.analysis)
}

func TestRebuildFallbackEndsQuietlyAtAMissingBase(t *testing.T) {
	h := testRebuildX(t)
	a1 := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildBroken(t)}})
	orphan := testRebuildEdit(t, h, a1, func(a *model.Analysis) { a.Base = 9999 })
	bare := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildBroken(t)}, before: &orphan.analysis})
	got := testRebuildOK(t, h, h.open(t), bare.analysis)
	testRebuildSame(t, got, bare)
}

func TestRebuildFallbackNamespacesAreSortedUniqueAndNamespaced(t *testing.T) {
	h := testRebuildX(t)
	mixed := testRebuildRead(t, "prod/t/x", nil, "z", "b", "a")
	mixed.Objects = append(slices.Clone(mixed.Objects), testRebuildClusterOnly(t).Objects...)
	a1 := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{fakeRehash(t, mixed)}})
	a2 := testRebuildStore(t, h, testRebuildCase{
		snaps: []model.Snapshot{testRebuildBroken(t)}, before: &a1.analysis,
		used: map[model.SourceID][]string{"prod/t/x": {"a", "b", "z"}},
	})
	got := testRebuildOK(t, h, h.open(t), a2.analysis)
	testRebuildSame(t, got, a2)
	if want := []string{"a", "b", "z"}; !slices.Equal(got.UsedNamespaces["prod/t/x"], want) {
		t.Errorf("UsedNamespaces[prod/t/x] = %q, want %q", got.UsedNamespaces["prod/t/x"], want)
	}
}

func TestRebuildBeforeIDFromTheBeforeOutdatedProblem(t *testing.T) {
	h := testRebuildX(t)
	a1 := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildRead(t, "prod/t/x", nil, "a", "b")}})
	extra := map[model.SourceID][]string{"prod/t/x": {"a", "b"}}
	outdated := func(subject string) []model.Problem {
		return []model.Problem{
			// Sorts before before-outdated, so it comes first in the analysis.
			{Reason: model.ReasonAWSReadStale, Subject: "99999", Message: "the AWS read is stale"},
			{Reason: model.ReasonBeforeOutdated, Subject: subject, Message: "the before analysis is outdated"},
		}
	}
	t.Run("a numeric subject", func(t *testing.T) {
		a2 := testRebuildStore(t, h, testRebuildCase{
			snaps: []model.Snapshot{testRebuildBroken(t)}, used: extra, problems: outdated(testRebuildIDString(a1.analysis)),
		})
		if a2.analysis.Base != 0 {
			t.Fatalf("Base = %d, want 0", a2.analysis.Base)
		}
		got := testRebuildOK(t, h, h.open(t), a2.analysis)
		testRebuildSame(t, got, a2)
		if want := []string{"a", "b"}; !slices.Equal(got.UsedNamespaces["prod/t/x"], want) {
			t.Errorf("UsedNamespaces[prod/t/x] = %v, want %v", got.UsedNamespaces["prod/t/x"], want)
		}
	})
	t.Run("a subject that is not a number", func(t *testing.T) {
		svc := h.open(t)
		none := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildBroken(t)}, problems: outdated("not-a-number")})
		testRebuildSame(t, testRebuildOK(t, h, svc, none.analysis), none)
		carried := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{testRebuildBroken(t)}, used: extra, problems: outdated("not-a-number")})
		_ = testRebuildRefused(t, svc, carried.analysis)
	})
}

func TestRebuildRefusesInputsWithTheirBodiesPresent(t *testing.T) {
	tests := []struct {
		name string
		edit func(a *model.Analysis)
	}{
		{"pull request ref", func(a *model.Analysis) { a.Inputs[0].Key.PullRequest = 7 }},
		{"unregistered source", func(a *model.Analysis) { a.Inputs[0].Key.Source = "prod/t/ghost" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, r := testRebuildTwo(t, nil)
			a := r.analysis
			a.Inputs = slices.Clone(a.Inputs)
			orig, err := h.reads.Snapshot(context.Background(), a.Inputs[0].Key, a.Inputs[0].Digest)
			if err != nil {
				t.Fatal(err)
			}
			tt.edit(&a.Analysis)
			orig.Key = a.Inputs[0].Key
			h.reads.preload(t, orig)
			err = testRebuildRefused(t, h.open(t), a)
			if errors.Is(err, store.ErrNotFound) {
				t.Errorf("error = %v, want a refusal that is not a missing body", err)
			}
		})
	}
}

func TestRebuildTakesTheRevisionOfTheRef(t *testing.T) {
	h := testRebuildX(t)
	s1 := testRebuildRead(t, "prod/t/x", nil, "a")
	s1.Revision = "r1"
	a1 := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{s1}})
	s2 := testRebuildRead(t, "prod/t/x", nil, "b")
	s2.Revision = "r2"
	again := s1
	again.Revision = "r3"
	h.reads.preload(t, s2, again)
	if a1.analysis.Inputs[0].Revision != "r1" {
		t.Fatalf("stored ref revision = %q, want r1", a1.analysis.Inputs[0].Revision)
	}
	got := testRebuildOK(t, h, h.open(t), a1.analysis)
	testRebuildSame(t, got, a1)
	if len(got.Snapshots) != 1 || got.Snapshots[0].Revision != "r1" {
		t.Errorf("Snapshots = %+v, want one at revision r1", got.Snapshots)
	}
}

func TestRebuildKeepsTheToolVersionOfTheStoredAnalysis(t *testing.T) {
	h, r := testRebuildTwo(t, nil)
	b := r.bundle
	b.ToolVersion = "v0.0.0-other"
	fp, err := model.ComputeFingerprint(b, testServiceLimits)
	if err != nil {
		t.Fatal(err)
	}
	a := r.analysis
	a.ToolVersion, a.Fingerprint = "v0.0.0-other", fp
	got := testRebuildOK(t, h, h.open(t), a)
	if got.ToolVersion != "v0.0.0-other" || got.Fingerprint != fp {
		t.Errorf("ToolVersion, Fingerprint = %q, %q, want v0.0.0-other, %q", got.ToolVersion, got.Fingerprint, fp)
	}
}

func TestRebuildReturnsCopiesOfTheProblems(t *testing.T) {
	origin := &model.Origin{Source: "prod/t/a", File: "deploy/app.yaml"}
	h, r := testRebuildTwo(t, func(c *testRebuildCase) {
		c.problems = []model.Problem{{Reason: model.ReasonSourceStale, Subject: "prod/t/a", Message: "stale", Origin: origin}}
	})
	a := r.analysis
	got := testRebuildOK(t, h, h.open(t), a)
	i := slices.IndexFunc(got.Problems, func(p model.Problem) bool { return p.Origin != nil })
	if i < 0 {
		t.Fatalf("Problems = %+v, want one with an origin", got.Problems)
	}
	got.Problems[i].Origin.File = "scribbled"
	for _, p := range a.Problems {
		if p.Origin != nil && p.Origin.File != "deploy/app.yaml" {
			t.Errorf("changing a rebuilt problem changed the analysis's: %+v", p.Origin)
		}
	}
}

// inputsConfig shortens the mods' signatures.
type inputsConfig = inputs.Config
