package core_test

import (
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The expectations follow the frozen docs of model.HygieneCheck and
// model.Finding, and the contract of A1-5c-1.

// testObjectOrigin is the origin of the object key in the snapshots of b.
func testObjectOrigin(t testing.TB, b model.Bundle, key model.ObjectKey) model.Origin {
	t.Helper()
	for _, s := range b.Snapshots {
		for _, o := range s.Objects {
			if o.Key == key {
				return o.Origin
			}
		}
	}
	t.Fatalf("no object %s", key)
	return model.Origin{}
}

func testNamespaceKey(name string) model.ObjectKey {
	return model.NewObjectKey(model.KindNamespace, "", name)
}

// testSources is a bundle of git sources, each registered on the namespace
// its name gives, with the cluster read if any.
func testSources(t testing.TB, cluster *model.Snapshot, problems []model.Problem,
	sources map[string][]string) model.Bundle {
	t.Helper()
	b := testutil.NewBundle("lab").Profile(testutil.LabProfile())
	for _, id := range []string{"team/a", "team/b", "team/c"} {
		docs, ok := sources[id]
		if !ok {
			continue
		}
		namespace := "default"
		if id == "team/b" {
			namespace = "jobs"
		}
		if id == "team/c" {
			namespace = "other"
		}
		b.Git(snap(t, model.SourceID(id), docs...), namespace)
	}
	if cluster != nil {
		b.Cluster(*cluster)
	}
	for _, p := range problems {
		b.Problem(p)
	}
	return b.Build(t)
}

func TestHygieneHostNetworkPod(t *testing.T) {
	agent, other := dep("default", "agent"), dep("jobs", "daemon")
	b := testSources(t, nil, nil, map[string][]string{
		"team/a": {hostDeploy("default", "agent"), deploy("default", "web", "", "")},
		"team/b": {hostDeploy("jobs", "daemon"), deploy("jobs", "batch", "", "")},
	})
	t.Run("one finding per workload with hostNetwork", func(t *testing.T) {
		a := testAnalyzeRules(t, b, testRules(nil, testHygiene("host", model.CheckHostNetworkPod)))
		testWantFindings(t, a,
			testHygieneFinding("host", model.ObjectKey(agent), model.Violated, nil,
				testObjectOrigin(t, b, model.ObjectKey(agent))),
			testHygieneFinding("host", model.ObjectKey(other), model.Violated, nil,
				testObjectOrigin(t, b, model.ObjectKey(other))))
		for _, f := range a.Findings {
			if f.Mode != "" || len(f.Paths) != 0 || !f.New || f.Kind != model.FindingHygiene {
				t.Errorf("finding %+v, want kind hygiene, no mode, no paths, new", f)
			}
		}
	})
	t.Run("the subject is the object key", func(t *testing.T) {
		a := testAnalyzeRules(t, b, testRules(nil, testHygiene("host", model.CheckHostNetworkPod)))
		var subjects []string
		for _, f := range a.Findings {
			subjects = append(subjects, f.Subject)
		}
		want := []string{"k8s:apps/Deployment/default/agent", "k8s:apps/Deployment/jobs/daemon"}
		if !slices.Equal(subjects, want) {
			t.Errorf("subjects %v, want %v", subjects, want)
		}
	})
	t.Run("no workload on the host network", func(t *testing.T) {
		plain := testSources(t, nil, nil, map[string][]string{"team/a": {deploy("default", "web", "", "")}})
		testWantFindings(t, testAnalyzeRules(t, plain, testRules(nil, testHygiene("host", model.CheckHostNetworkPod))))
	})
	t.Run("a bare pod on the host network", func(t *testing.T) {
		pod := `apiVersion: v1
kind: Pod
metadata: {name: hp, namespace: default}
spec: {hostNetwork: true, containers: [{name: app}]}`
		bp := testSources(t, nil, nil, map[string][]string{"team/a": {pod}})
		a := testAnalyzeRules(t, bp, testRules(nil, testHygiene("host", model.CheckHostNetworkPod)))
		k := podKey("default", "hp")
		testWantFindings(t, a, testHygieneFinding("host", model.ObjectKey(k), model.Violated, nil,
			testObjectOrigin(t, bp, model.ObjectKey(k))))
	})
	t.Run("the same check twice gives findings under each ID", func(t *testing.T) {
		a := testAnalyzeRules(t, b, testRules(nil,
			testHygiene("one", model.CheckHostNetworkPod), testHygiene("two", model.CheckHostNetworkPod)))
		var got []string
		for _, f := range a.Findings {
			got = append(got, f.Rule+" "+f.Subject)
		}
		want := []string{"one " + string(agent), "one " + string(other), "two " + string(agent), "two " + string(other)}
		if !slices.Equal(got, want) {
			t.Errorf("findings %v, want %v", got, want)
		}
	})
}

func TestHygieneNamespaceWithoutPolicy(t *testing.T) {
	rules := testRules(nil, testHygiene("ns", model.CheckNamespaceWithoutPolicy))
	web := deploy("default", "web", "", "")

	t.Run("a namespace with a workload and no policy", func(t *testing.T) {
		b := testSources(t, nil, nil, map[string][]string{"team/a": {web}})
		testWantFindings(t, testAnalyzeRules(t, b, rules),
			testHygieneFinding("ns", testNamespaceKey("default"), model.Violated, nil, model.Origin{}))
	})
	t.Run("the subject is the namespace key", func(t *testing.T) {
		b := testSources(t, nil, nil, map[string][]string{"team/a": {web}})
		a := testAnalyzeRules(t, b, rules)
		if len(a.Findings) != 1 || a.Findings[0].Subject != "k8s:core/Namespace/default" {
			t.Errorf("findings %+v", a.Findings)
		}
	})
	t.Run("any policy makes it fine", func(t *testing.T) {
		for name, doc := range map[string]string{
			"deny ingress":      denyIngress("default"),
			"deny egress":       denyEgress("default"),
			"selecting no pod":  policy("default", "none", "podSelector: {matchLabels: {app: nobody}}, policyTypes: [Ingress]"),
			"egress only":       policy("default", "eg", "podSelector: {}, policyTypes: [Egress], egress: [{}]"),
			"allow all ingress": policy("default", "all", "podSelector: {}, policyTypes: [Ingress], ingress: [{}]"),
		} {
			t.Run(name, func(t *testing.T) {
				b := testSources(t, nil, nil, map[string][]string{"team/a": {web, doc}})
				testWantFindings(t, testAnalyzeRules(t, b, rules))
			})
		}
	})
	t.Run("a policy elsewhere does not help", func(t *testing.T) {
		b := testSources(t, nil, nil, map[string][]string{
			"team/a": {web},
			"team/b": {deploy("jobs", "batch", "", ""), denyIngress("jobs")},
		})
		testWantFindings(t, testAnalyzeRules(t, b, rules),
			testHygieneFinding("ns", testNamespaceKey("default"), model.Violated, nil, model.Origin{}))
	})
	t.Run("a namespace without workloads", func(t *testing.T) {
		b := testSources(t, nil, nil, map[string][]string{
			"team/a": {service("default", "svc", "nobody", "{port: 80}"), namespaceDoc("default", "")},
		})
		testWantFindings(t, testAnalyzeRules(t, b, rules))
	})
	t.Run("every such namespace has its own finding", func(t *testing.T) {
		b := testSources(t, nil, nil, map[string][]string{
			"team/a": {web},
			"team/b": {deploy("jobs", "batch", "", "")},
			"team/c": {deploy("other", "x", "", ""), denyEgress("other")},
		})
		testWantFindings(t, testAnalyzeRules(t, b, rules),
			testHygieneFinding("ns", testNamespaceKey("default"), model.Violated, nil, model.Origin{}),
			testHygieneFinding("ns", testNamespaceKey("jobs"), model.Violated, nil, model.Origin{}))
	})
}

func TestHygieneNamespaceOrigin(t *testing.T) {
	rules := testRules(nil, testHygiene("ns", model.CheckNamespaceWithoutPolicy))
	web := deploy("default", "web", "", "")
	key := testNamespaceKey("default")

	t.Run("git declares it", func(t *testing.T) {
		b := testSources(t, nil, nil, map[string][]string{"team/a": {web, namespaceDoc("default", "team: a")}})
		testWantFindings(t, testAnalyzeRules(t, b, rules),
			testHygieneFinding("ns", key, model.Violated, nil, testObjectOrigin(t, b, key)))
	})
	t.Run("a cluster read declares it", func(t *testing.T) {
		cluster := snap(t, clusterSource, namespaceDoc("jobs", ""), namespaceDoc("default", "team: a"))
		b := testSources(t, &cluster, nil, map[string][]string{"team/a": {web}})
		testWantFindings(t, testAnalyzeRules(t, b, rules),
			testHygieneFinding("ns", key, model.Violated, nil, testObjectOrigin(t, b, key)))
	})
	t.Run("git before the cluster", func(t *testing.T) {
		cluster := snap(t, clusterSource, namespaceDoc("default", "from: cluster"))
		b := testSources(t, &cluster, nil, map[string][]string{"team/a": {web, namespaceDoc("default", "from: git")}})
		a := testAnalyzeRules(t, b, rules)
		if len(a.Findings) != 1 || a.Findings[0].Origin.Source != "team/a" {
			t.Errorf("findings %+v, want the origin of the git Namespace object", a.Findings)
		}
		if len(a.Findings) == 1 && a.Findings[0].Origin.Line == 0 {
			t.Errorf("origin %+v has no line", a.Findings[0].Origin)
		}
	})
	t.Run("no declaration", func(t *testing.T) {
		cluster := snap(t, clusterSource, namespaceDoc("jobs", ""))
		b := testSources(t, &cluster, nil, map[string][]string{"team/a": {web}})
		a := testAnalyzeRules(t, b, rules)
		if len(a.Findings) != 1 || a.Findings[0].Origin != (model.Origin{}) {
			t.Errorf("findings %+v, want a zero origin", a.Findings)
		}
	})
	t.Run("an unusable cluster read declares nothing", func(t *testing.T) {
		cluster := snap(t, clusterSource, namespaceDoc("default", ""))
		b := testSources(t, &cluster,
			[]model.Problem{{Reason: model.ReasonAccessDenied, Subject: string(clusterSource)}},
			map[string][]string{"team/a": {web}})
		a := testAnalyzeRules(t, b, rules)
		if len(a.Findings) != 1 || a.Findings[0].Origin != (model.Origin{}) {
			t.Errorf("findings %+v, want a zero origin", a.Findings)
		}
	})
}

func TestHygieneNamespaceCoveredByAProblem(t *testing.T) {
	rules := testRules(nil, testHygiene("ns", model.CheckNamespaceWithoutPolicy))
	web := deploy("default", "web", "", "")
	invalid := policy("default", "bad", "podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{ipBlock: {cidr: nope}}]}]")
	key := testNamespaceKey("default")
	unverifiable := func(reasons ...model.ReasonCode) model.Finding {
		return testHygieneFinding("ns", key, model.Unverifiable, reasons, model.Origin{})
	}

	t.Run("an invalid policy in it", func(t *testing.T) {
		b := testSources(t, nil, nil, map[string][]string{"team/a": {web, invalid}})
		a := testAnalyzeRules(t, b, rules)
		if len(problems(a, model.ReasonObjectInvalid)) != 1 {
			t.Fatalf("problems %+v, want one object-invalid", a.Problems)
		}
		testWantFindings(t, a, unverifiable(model.ReasonObjectInvalid))
	})
	t.Run("an invalid policy in another namespace", func(t *testing.T) {
		bad := policy("jobs", "bad", "podSelector: {}, policyTypes: [Ingress], ingress: [{from: [{ipBlock: {cidr: nope}}]}]")
		b := testSources(t, nil, nil, map[string][]string{
			"team/a": {web},
			"team/b": {deploy("jobs", "batch", "", ""), bad},
		})
		testWantFindings(t, testAnalyzeRules(t, b, rules),
			testHygieneFinding("ns", key, model.Violated, nil, model.Origin{}),
			testHygieneFinding("ns", testNamespaceKey("jobs"), model.Unverifiable,
				[]model.ReasonCode{model.ReasonObjectInvalid}, model.Origin{}))
	})
	t.Run("a policy of an unsupported kind in it", func(t *testing.T) {
		b := testSources(t, nil, nil, map[string][]string{
			"team/a": {deploy("calico", "c", "", ""), calico},
		})
		testWantFindings(t, testAnalyzeRules(t, b, rules),
			testHygieneFinding("ns", testNamespaceKey("calico"), model.Unverifiable,
				[]model.ReasonCode{model.ReasonPolicyKindUnsupported}, model.Origin{}))
	})
	t.Run("an unsupported policy of another namespace", func(t *testing.T) {
		b := testSources(t, nil, nil, map[string][]string{
			"team/a": {web, deploy("calico", "c", "", ""), calico},
		})
		testWantFindings(t, testAnalyzeRules(t, b, rules),
			testHygieneFinding("ns", key, model.Violated, nil, model.Origin{}),
			testHygieneFinding("ns", testNamespaceKey("calico"), model.Unverifiable,
				[]model.ReasonCode{model.ReasonPolicyKindUnsupported}, model.Origin{}))
	})
	t.Run("a cluster-scoped unsupported policy covers every namespace", func(t *testing.T) {
		b := testSources(t, nil, nil, map[string][]string{
			"team/a": {web, calicoGlobal},
			"team/b": {deploy("jobs", "batch", "", "")},
			"team/c": {deploy("other", "x", "", ""), denyIngress("other")},
		})
		testWantFindings(t, testAnalyzeRules(t, b, rules),
			testHygieneFinding("ns", key, model.Unverifiable,
				[]model.ReasonCode{model.ReasonPolicyKindUnsupported}, model.Origin{}),
			testHygieneFinding("ns", testNamespaceKey("jobs"), model.Unverifiable,
				[]model.ReasonCode{model.ReasonPolicyKindUnsupported}, model.Origin{}))
	})
	t.Run("a source problem covers its namespace", func(t *testing.T) {
		b := testSources(t, nil,
			[]model.Problem{{Reason: model.ReasonRenderFailed, Subject: "team/a"}},
			map[string][]string{"team/a": {web}, "team/b": {deploy("jobs", "batch", "", "")}})
		testWantFindings(t, testAnalyzeRules(t, b, rules),
			unverifiable(model.ReasonRenderFailed),
			testHygieneFinding("ns", testNamespaceKey("jobs"), model.Violated, nil, model.Origin{}))
	})
	t.Run("a policy still keeps a covered namespace quiet", func(t *testing.T) {
		b := testSources(t, nil, nil, map[string][]string{
			"team/a": {web, denyIngress("default"), calicoGlobal},
		})
		testWantFindings(t, testAnalyzeRules(t, b, rules))
	})
}

func TestHygieneShadowedRuleChecksNothingWithoutAWS(t *testing.T) {
	b := testSources(t, nil, nil, map[string][]string{"team/a": {hostDeploy("default", "agent")}})
	a := testAnalyzeRules(t, b, testRules(nil, testHygiene("acl", model.CheckShadowedRule)))
	testWantFindings(t, a)
	if !slices.Contains(a.Unexamined, model.UnexaminedCloudLayer) {
		t.Errorf("unexamined %v, want cloud-layer", a.Unexamined)
	}
	t.Run("beside the other checks", func(t *testing.T) {
		a := testAnalyzeRules(t, b, testRules(nil, testHygiene("acl", model.CheckShadowedRule),
			testHygiene("host", model.CheckHostNetworkPod)))
		if len(a.Findings) != 1 || a.Findings[0].Rule != "host" {
			t.Errorf("findings %+v, want the host-network-pod one only", a.Findings)
		}
	})
}

func TestHygieneFindingsAreInCanonicalOrder(t *testing.T) {
	b := testSources(t, nil, nil, map[string][]string{
		"team/a": {hostDeploy("default", "zed"), hostDeploy("default", "alpha")},
		"team/b": {deploy("jobs", "batch", "", "")},
	})
	a := testAnalyzeRules(t, b, testRules(nil,
		testHygiene("z-ns", model.CheckNamespaceWithoutPolicy),
		testHygiene("a-host", model.CheckHostNetworkPod),
		testHygiene("m-host", model.CheckHostNetworkPod)))
	var got []string
	for _, f := range a.Findings {
		got = append(got, f.Rule+" "+f.Subject)
	}
	want := []string{
		"a-host k8s:apps/Deployment/default/alpha", "a-host k8s:apps/Deployment/default/zed",
		"m-host k8s:apps/Deployment/default/alpha", "m-host k8s:apps/Deployment/default/zed",
		"z-ns k8s:core/Namespace/default", "z-ns k8s:core/Namespace/jobs",
	}
	if !slices.Equal(got, want) {
		t.Errorf("findings %q, want %q", got, want)
	}
}

func TestHygieneAndForbiddenFindingsTogether(t *testing.T) {
	b := testSources(t, nil, nil, map[string][]string{
		"team/a": {hostDeploy("default", "agent"), deploy("default", "web", "", "")},
	})
	a := testAnalyzeRules(t, b, testRules(
		[]model.Expectation{testForbid("m-forbid", only(dep("default", "agent")), only(dep("default", "web")), "", tcpPorts(80, 80))},
		testHygiene("z-host", model.CheckHostNetworkPod), testHygiene("a-ns", model.CheckNamespaceWithoutPolicy)))
	var got []string
	for _, f := range a.Findings {
		got = append(got, string(f.Kind)+" "+f.Rule)
	}
	want := []string{"hygiene a-ns", "forbidden m-forbid", "hygiene z-host"}
	if !slices.Equal(got, want) {
		t.Errorf("findings %q, want %q", got, want)
	}
}

func TestHygieneNamespaceOriginIsTheFirstGitDeclaration(t *testing.T) {
	rules := testRules(nil, testHygiene("ns", model.CheckNamespaceWithoutPolicy))
	key := testNamespaceKey("default")
	b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
		Git(snap(t, "team/a", deploy("default", "web", "", ""), namespaceDoc("default", "from: a")), "default").
		Git(snap(t, "team/b", namespaceDoc("default", "from: b")), "default").Build(t)
	a := testAnalyzeRules(t, b, rules)
	if len(a.Findings) != 1 {
		t.Fatalf("findings %+v, want one", a.Findings)
	}
	want := testObjectOrigin(t, b, key)
	if want.Source != "team/a" {
		t.Fatalf("first declaration %+v, want team/a's", want)
	}
	if got := a.Findings[0].Origin; got != want {
		t.Errorf("origin %+v, want the first declaration %+v", got, want)
	}
}
