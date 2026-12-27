package core_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// twoWorkloads gives the endpoints external-private, internet, a, b and
// link-local, in key order.
func twoWorkloads(t *testing.T, more ...string) model.Bundle {
	t.Helper()
	docs := append([]string{deploy("default", "a", "", ""), deploy("default", "b", "", "")}, more...)
	return app(t, testutil.LabProfile(), docs...)
}

var limitB = dep("default", "b")

// wantCut checks that exactly the pairs cut names were cut off, each with
// one Unknown path per protocol over every port, and that the limit changed
// no other pair of full.
func wantCut(t *testing.T, got, full testutil.Listed, cut func(i int, e ends) bool, reasons ...model.ReasonCode) {
	t.Helper()
	if len(reasons) == 0 {
		reasons = []model.ReasonCode{model.ReasonAnalysisLimit}
	}
	if !slices.Equal(pairs(got), pairs(full)) {
		t.Fatalf("pairs %v, want %v", pairs(got), pairs(full))
	}
	cuts := 0
	for i, e := range pairs(full) {
		paths := pairPaths(got, e.source, e.destination)
		if !cut(i, e) {
			if expected := pairPaths(full, e.source, e.destination); !reflect.DeepEqual(paths, expected) {
				t.Errorf("%v changed: %+v, want %+v", e, paths, expected)
			}
			continue
		}
		cuts++
		var expected []model.Path
		for _, protocol := range []model.Protocol{model.ProtocolTCP, model.ProtocolUDP} {
			expected = append(expected, model.Path{
				Key: model.PathKey{Source: e.source, Destination: e.destination,
					Ports: model.PortRange{Protocol: protocol, From: 0, To: 65535}},
				Verdict: model.Unknown, Reasons: reasons,
			})
		}
		if !reflect.DeepEqual(paths, expected) {
			t.Errorf("%v: %+v, want cut off %+v", e, paths, expected)
		}
	}
	if cuts == 0 {
		t.Error("the case cuts no pair")
	}
}

// wantLimit checks the one problem of a reached limit. need, when set, is the
// value the input needed.
func wantLimit(t *testing.T, a testutil.Listed, name string, limit int, need string) {
	t.Helper()
	got := problems(a, model.ReasonAnalysisLimit)
	if len(got) != 1 {
		t.Fatalf("analysis-limit problems %+v, want one", got)
	}
	p := got[0]
	prefix := fmt.Sprintf("limit %d; ", limit)
	if p.Subject != name || p.Origin != nil || !strings.HasPrefix(p.Message, prefix) ||
		!strings.Contains(strings.TrimPrefix(p.Message, prefix), need) {
		t.Errorf("problem %+v, want subject %s, no origin, %q… naming %q", p, name, prefix, need)
	}
	if a.Status != model.AnalysisPartial {
		t.Errorf("status %s", a.Status)
	}
}

// wantUnlimited checks that a limit at the input's need cuts nothing.
func wantUnlimited(t *testing.T, got, full testutil.Listed) {
	t.Helper()
	if !reflect.DeepEqual(got.Paths, full.Paths) || !reflect.DeepEqual(got.Endpoints, full.Endpoints) {
		t.Errorf("result differs from the unlimited run: %+v", got.Problems)
	}
	if got.Status != model.AnalysisDone || len(problems(got, model.ReasonAnalysisLimit)) != 0 {
		t.Errorf("status %s problems %+v", got.Status, got.Problems)
	}
}

func limited(change func(*model.Limits)) model.Limits {
	l := roomy()
	change(&l)
	return l
}

func TestEndpointLimit(t *testing.T) {
	b := twoWorkloads(t)
	full := analyze(t, b)
	of := func(n int) model.Limits { return limited(func(l *model.Limits) { l.Endpoints = n }) }

	wantUnlimited(t, analyzeLimits(t, b, of(5)), full)
	for n, beyond := range map[int][]model.EndpointKey{
		4: {model.EndpointLinkLocal},
		3: {limitB, model.EndpointLinkLocal},
	} {
		got := analyzeLimits(t, b, of(n))
		wantCut(t, got, full, func(_ int, e ends) bool {
			return slices.Contains(beyond, e.source) || slices.Contains(beyond, e.destination)
		})
		wantLimit(t, got, "endpoints", n, "5")
		if !slices.Equal(keys(got), keys(full)) {
			t.Errorf("limit %d lists endpoints %v", n, keys(got))
		}
	}
}

func TestEndpointBeyondLimitKeepsUnsplitClass(t *testing.T) {
	b := twoWorkloads(t, egressTo("out", "{cidr: 169.254.169.254/32}", "{cidr: 10.0.0.0/24}"))
	got := analyzeLimits(t, b, limited(func(l *model.Limits) { l.Endpoints = 4 }))
	wantClasses(t, got, model.EndpointLinkLocal, pfx("169.254.0.0/16"))
	if n := len(endpoint(t, got, model.EndpointExternalPrivate).Classes); n != 2 {
		t.Errorf("external-private, within the limit, has %d classes, want 2", n)
	}
}

func TestRuleLimit(t *testing.T) {
	b := twoWorkloads(t,
		policy("default", "in", "podSelector: {matchLabels: {app: b}}, policyTypes: [Ingress], "+
			"ingress: [{ports: [{port: 80}]}, {ports: [{port: 81}]}]"),
		egressTo("out", "{cidr: 10.0.0.0/24}"),
	)
	full := analyze(t, b)
	of := func(n int) model.Limits { return limited(func(l *model.Limits) { l.Rules = n }) }

	wantUnlimited(t, analyzeLimits(t, b, of(3)), full)
	got := analyzeLimits(t, b, of(2))
	wantCut(t, got, full, func(int, ends) bool { return true })
	wantLimit(t, got, "rules", 2, "3")
	// No endpoint is split.
	wantClasses(t, got, model.EndpointExternalPrivate, less(model.PrivateIPv4(), testutil.LabProfile().PodCIDRs))
}

func TestPrefixLimit(t *testing.T) {
	b := twoWorkloads(t, egressTo("out", "{cidr: 10.0.0.0/24}", "{cidr: 192.168.1.0/24}"))
	full := analyze(t, b)
	of := func(n int) model.Limits { return limited(func(l *model.Limits) { l.PrefixesPerEndpoint = n }) }

	wantUnlimited(t, analyzeLimits(t, b, of(2)), full)
	got := analyzeLimits(t, b, of(1))
	wantCut(t, got, full, func(_ int, e ends) bool {
		return e.source == model.EndpointExternalPrivate || e.destination == model.EndpointExternalPrivate
	})
	wantLimit(t, got, "prefixesPerEndpoint", 1, "2")
	wantClasses(t, got, model.EndpointExternalPrivate, less(model.PrivateIPv4(), testutil.LabProfile().PodCIDRs))
}

func TestPrefixLimitIsOneProblem(t *testing.T) {
	b := twoWorkloads(t, egressTo("out", "{cidr: 10.0.0.0/24}", "{cidr: 192.168.1.0/24}",
		"{cidr: 8.8.8.0/24}", "{cidr: 9.9.9.0/24}"))
	got := analyzeLimits(t, b, limited(func(l *model.Limits) { l.PrefixesPerEndpoint = 1 }))
	wantLimit(t, got, "prefixesPerEndpoint", 1, "2")
	for _, key := range []model.EndpointKey{model.EndpointExternalPrivate, model.EndpointInternet} {
		if c := endpoint(t, got, key).Classes; len(c) != 1 || c[0].Name != string(key) {
			t.Errorf("%s: classes %+v, want the unsplit one", key, c)
		}
	}
}

// A prefix several rules name splits an endpoint once.
func TestPrefixLimitCountsDistinctPrefixes(t *testing.T) {
	const block = "{cidr: 10.0.0.0/24}"
	for name, docs := range map[string][]string{
		"two policies":   {egressTo("a", block), egressTo("b", block)},
		"two directions": {egressTo("a", block), ingressFrom("default", "in", "b", "{ipBlock: "+block+"}")},
		"two peers":      {egressTo("a", block, block)},
	} {
		t.Run(name, func(t *testing.T) {
			b := twoWorkloads(t, docs...)
			got := analyzeLimits(t, b, limited(func(l *model.Limits) { l.PrefixesPerEndpoint = 1 }))
			wantUnlimited(t, got, analyze(t, b))
			if n := len(endpoint(t, got, model.EndpointExternalPrivate).Classes); n != 2 {
				t.Errorf("%d classes, want the split", n)
			}
		})
	}
}

// intoB admits TCP 80 on b, so every pair into b has four paths and every
// other pair two.
func intoB() string { return ingressPorts("default", "in", "b", "{port: 80}") }

func TestPortRangeLimit(t *testing.T) {
	b := twoWorkloads(t, intoB())
	full := analyze(t, b)
	of := func(n int) model.Limits { return limited(func(l *model.Limits) { l.PortRangesPerPair = n }) }

	wantUnlimited(t, analyzeLimits(t, b, of(4)), full)
	got := analyzeLimits(t, b, of(3))
	wantCut(t, got, full, func(_ int, e ends) bool { return e.destination == limitB })
	wantLimit(t, got, "portRangesPerPair", 3, "4")
}

func TestEvaluationLimit(t *testing.T) {
	of := func(n int) model.Limits { return limited(func(l *model.Limits) { l.Evaluations = n }) }
	from := func(first int) func(int, ends) bool {
		return func(i int, _ ends) bool { return i >= first }
	}

	t.Run("spent in pair order", func(t *testing.T) {
		// Twelve pairs of two evaluations each.
		b := twoWorkloads(t)
		full := analyze(t, b)
		if n := len(pairs(full)); n != 12 {
			t.Fatalf("%d pairs, want 12", n)
		}
		wantUnlimited(t, analyzeLimits(t, b, of(24)), full)
		for limit, first := range map[int]int{23: 11, 22: 11, 21: 10, 3: 1, 1: 0} {
			got := analyzeLimits(t, b, of(limit))
			wantCut(t, got, full, from(first))
			wantLimit(t, got, "evaluations", limit, "")
		}
	})
	t.Run("a later cheaper pair does not get the rest", func(t *testing.T) {
		b := twoWorkloads(t, intoB())
		full := analyze(t, b)
		// The first pair takes 2 of 5, the second needs 4.
		got := analyzeLimits(t, b, of(5))
		wantCut(t, got, full, from(1))
		wantLimit(t, got, "evaluations", 5, "")
	})
	t.Run("class pairs count", func(t *testing.T) {
		// The first pair, from external-private, has two class pairs.
		b := twoWorkloads(t, egressTo("out", "{cidr: 10.0.0.0/24}"))
		full := analyze(t, b)
		wantCut(t, analyzeLimits(t, b, of(3)), full, from(0))
		wantCut(t, analyzeLimits(t, b, of(4)), full, from(1))
	})
}

func TestCutOffPairKeepsInputReasons(t *testing.T) {
	b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
		Git(snap(t, appSource, deploy("default", "a", "", "")), "default").
		Problem(model.Problem{Reason: model.ReasonRenderFailed, Subject: string(appSource)}).Build(t)
	got := analyzeLimits(t, b, limited(func(l *model.Limits) { l.Evaluations = 1 }))
	full := analyze(t, b)
	wantCut(t, got, full, func(int, ends) bool { return true },
		model.ReasonAnalysisLimit, model.ReasonRenderFailed)
}

// busy is a Bundle with many pairs, splits, conflicts and problems of every
// origin.
func busy(t *testing.T) model.Bundle {
	t.Helper()
	var a, b []string
	for i := range 12 {
		name := fmt.Sprintf("w%02d", i)
		a = append(a, deploy("alpha", name, fmt.Sprintf("group: g%d", i%3), "{containerPort: 8080, name: http}"))
		b = append(b, deploy("beta", name, fmt.Sprintf("group: g%d", i%4), "{containerPort: 9090, name: http}"),
			service("beta", "svc-"+name, name, "{name: first, port: 80, targetPort: http}, {name: second, port: 81}"))
	}
	a = append(a,
		policy("alpha", "in", "podSelector: {matchLabels: {group: g1}}, policyTypes: [Ingress, Egress], "+
			"ingress: [{from: [{namespaceSelector: {matchLabels: {team: x}}}], ports: [{port: http}, {port: none}]}], "+
			"egress: [{to: [{ipBlock: {cidr: 10.0.0.0/16, except: [10.0.1.0/24]}}], ports: [{port: 53, protocol: UDP}]}]"),
		namespaceDoc("jobs", "team: x"),
	)
	b = append(b,
		egressTo("out", "{cidr: 8.8.8.0/24}", "{cidr: 192.168.0.0/24}"),
		namespaceDoc("jobs", "team: z"),
		hostDeploy("beta", "agent"),
		barePod("beta", "lone"),
	)
	profile := testutil.LabProfile()
	profile.NodeGroups = []model.NodeGroup{{Name: "n", Subnets: []string{"s2", "s1"}, SecurityGroups: []string{"g2", "g1"}}}
	profile.PrivateNetworks = []model.NamedNetwork{{Name: "office", Prefixes: pfx("10.1.0.0/16")}}
	return testutil.NewBundle("lab").Profile(profile).
		Git(snap(t, "team/b", b...), "beta").
		Git(snap(t, "team/a", a...), "alpha").
		Git(snap(t, "team/c", deploy("gamma", "c", "", ""), denyIngress("shared")), "gamma").
		Git(snap(t, "team/d", deploy("delta", "d", "", ""),
			policy("shared", "deny-ingress", "podSelector: {}, policyTypes: [Egress]")), "delta").
		Cluster(snap(t, clusterSource, namespaceDoc("gamma", "team: x"))).
		Problem(model.Problem{Reason: model.ReasonSourceStale, Subject: "team/c"}).
		Problem(model.Problem{Reason: model.ReasonRegistrationOverlap, Subject: "team/a"}).
		Build(t)
}

func TestDeterministicAndLeavesTheBundleAlone(t *testing.T) {
	previous := runtime.GOMAXPROCS(0)
	defer runtime.GOMAXPROCS(previous)

	for name, limits := range map[string]model.Limits{
		"unlimited": roomy(),
		"limited": {Endpoints: 25, Rules: 1000, PrefixesPerEndpoint: 3, PortRangesPerPair: 4,
			Evaluations: 900},
	} {
		t.Run(name, func(t *testing.T) {
			b, untouched := busy(t), busy(t)
			var first []byte
			for run, procs := range []int{1, 8, 1, 8, 8, 8} {
				runtime.GOMAXPROCS(procs)
				got, err := json.Marshal(analyzeLimits(t, b, limits))
				if err != nil {
					t.Fatal(err)
				}
				if first == nil {
					first = got
				} else if !bytes.Equal(first, got) {
					t.Fatalf("run %d with GOMAXPROCS %d differs from the first", run, procs)
				}
			}
			if !reflect.DeepEqual(b, untouched) {
				t.Error("Analyze changed its Bundle")
			}
		})
	}
}
