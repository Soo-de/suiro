package core_test

import (
	"fmt"
	"net/netip"
	"slices"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The expected verdicts follow the Kubernetes documentation ("Network
// Policies" and "Service") and the frozen model docs.

// ingressFrom is a policy on the pods labeled app=selected that admits the
// peers, a flow sequence body.
func ingressFrom(namespace, name, selected, peers string) string {
	return policy(namespace, name, fmt.Sprintf(
		"podSelector: {matchLabels: {app: %s}}, policyTypes: [Ingress], ingress: [{from: [%s]}]", selected, peers))
}

// ingressPorts is a policy on the pods labeled app=selected that admits
// anyone on the ports, a flow sequence body.
func ingressPorts(namespace, name, selected, ports string) string {
	return policy(namespace, name, fmt.Sprintf(
		"podSelector: {matchLabels: {app: %s}}, policyTypes: [Ingress], ingress: [{ports: [%s]}]", selected, ports))
}

// egressPorts is the egress counterpart of ingressPorts.
func egressPorts(namespace, name, selected, ports string) string {
	return policy(namespace, name, fmt.Sprintf(
		"podSelector: {matchLabels: {app: %s}}, policyTypes: [Egress], egress: [{ports: [%s]}]", selected, ports))
}

// clientServer is the two workloads most cases are about.
func clientServer(more ...string) []string {
	return append([]string{deploy("default", "client", "", ""), deploy("default", "server", "", "")}, more...)
}

var client, server = dep("default", "client"), dep("default", "server")

func TestNoPolicySelectingEitherEnd(t *testing.T) {
	a := run(t, clientServer(
		deploy("default", "bystander", "", ""),
		policy("default", "elsewhere", "podSelector: {matchLabels: {app: bystander}}, policyTypes: [Ingress, Egress]"),
	)...)
	wantAll(t, a, client, server, model.Allow)
	wantAll(t, a, server, client, model.Allow)
	wantAll(t, a, client, model.EndpointInternet, model.Allow)
	wantAll(t, a, model.EndpointInternet, server, model.Allow)
	wantAll(t, a, client, model.EndpointLinkLocal, model.Allow)
}

func TestPoliciesAreAdditive(t *testing.T) {
	a := run(t, clientServer(
		denyIngress("default"),
		ingressPorts("default", "web", "server", "{port: 80}"),
		ingressPorts("default", "dns", "server", "{protocol: UDP, port: 53}"),
	)...)
	wantTCP(t, a, client, server, 80, model.Allow)
	want(t, a, client, server, model.ProtocolUDP, 53, model.Allow)
	wantTCP(t, a, client, server, 53, model.Deny)
	want(t, a, client, server, model.ProtocolUDP, 80, model.Deny)
	wantTCP(t, a, model.EndpointInternet, server, 80, model.Allow)
	wantAll(t, a, server, client, model.Deny)
	wantAll(t, a, client, model.EndpointInternet, model.Allow)
}

// A port without a number matches every port of its protocol.
func TestPortWithoutNumber(t *testing.T) {
	a := run(t, clientServer(ingressPorts("default", "udp", "server", "{protocol: UDP}"))...)
	want(t, a, client, server, model.ProtocolUDP, 0, model.Allow)
	want(t, a, client, server, model.ProtocolUDP, 65535, model.Allow)
	wantTCP(t, a, client, server, 80, model.Deny)
}

func TestEgressAndIngressMustBothAllow(t *testing.T) {
	a := run(t, clientServer(
		egressPorts("default", "out", "client", "{port: 80, endPort: 81}"),
		ingressPorts("default", "in", "server", "{port: 81, endPort: 82}"),
	)...)
	wantTCP(t, a, client, server, 80, model.Deny)
	wantTCP(t, a, client, server, 81, model.Allow)
	wantTCP(t, a, client, server, 82, model.Deny)
	wantTCP(t, a, client, server, 83, model.Deny)
	// Each policy isolates its own direction only.
	wantAll(t, a, server, client, model.Allow)
}

// peerCluster holds sources in three namespaces whose labels git declares.
func peerCluster(rule string) []string {
	return []string{
		namespaceDoc("default", "team: home"),
		namespaceDoc("blue", "team: x"),
		namespaceDoc("green", "team: z, extra: here"),
		deploy("default", "server", "", ""),
		deploy("default", "web", "tier: web, env: prod", ""),
		deploy("default", "db", "tier: db", ""),
		deploy("blue", "web", "tier: web", ""),
		deploy("green", "cache", "tier: cache, env: dev", ""),
		rule,
	}
}

func TestPeerSelectors(t *testing.T) {
	var (
		web   = dep("default", "web")
		db    = dep("default", "db")
		blue  = dep("blue", "web")
		green = dep("green", "cache")
	)
	all := []model.EndpointKey{web, db, blue, green}
	tests := map[string]struct {
		peers   string
		allowed []model.EndpointKey
		// networks says the peer admits external addresses.
		networks bool
	}{
		"matchLabels stays in the policy's namespace": {
			peers: "{podSelector: {matchLabels: {tier: web}}}", allowed: []model.EndpointKey{web}},
		"all pod labels must match": {
			peers: "{podSelector: {matchLabels: {tier: web, env: dev}}}"},
		"empty pod selector": {
			peers: "{podSelector: {}}", allowed: []model.EndpointKey{web, db}},
		"In": {
			peers:   "{podSelector: {matchExpressions: [{key: tier, operator: In, values: [db, cache]}]}}",
			allowed: []model.EndpointKey{db}},
		"NotIn matches a pod without the key": {
			peers:   "{podSelector: {matchExpressions: [{key: env, operator: NotIn, values: [prod]}]}}",
			allowed: []model.EndpointKey{db}},
		"Exists": {
			peers:   "{podSelector: {matchExpressions: [{key: env, operator: Exists}]}}",
			allowed: []model.EndpointKey{web}},
		"DoesNotExist": {
			peers:   "{podSelector: {matchExpressions: [{key: env, operator: DoesNotExist}]}}",
			allowed: []model.EndpointKey{db}},
		"labels and expressions are anded": {
			peers: "{podSelector: {matchLabels: {tier: web}, " +
				"matchExpressions: [{key: env, operator: In, values: [dev]}]}}"},
		"namespace selector alone": {
			peers: "{namespaceSelector: {matchLabels: {team: x}}}", allowed: []model.EndpointKey{blue}},
		"empty namespace selector": {
			peers: "{namespaceSelector: {}}", allowed: all},
		"namespace expression": {
			peers:   "{namespaceSelector: {matchExpressions: [{key: extra, operator: DoesNotExist}]}}",
			allowed: []model.EndpointKey{web, db, blue}},
		"namespace and pod selector are anded": {
			peers: "{namespaceSelector: {matchExpressions: [{key: team, operator: In, values: [x, z]}]}, " +
				"podSelector: {matchLabels: {tier: web}}}",
			allowed: []model.EndpointKey{blue}},
		"separate peers are ored": {
			peers:   "{namespaceSelector: {matchLabels: {team: z}}}, {podSelector: {matchLabels: {tier: db}}}",
			allowed: []model.EndpointKey{db, green}},
		"namespace name label": {
			peers:   "{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: green}}}",
			allowed: []model.EndpointKey{green}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			a := run(t, peerCluster(ingressFrom("default", "in", "server", tt.peers))...)
			for _, source := range all {
				verdict := model.Deny
				if slices.Contains(tt.allowed, source) {
					verdict = model.Allow
				}
				wantAll(t, a, source, server, verdict)
			}
			wantAll(t, a, model.EndpointInternet, server, model.Deny)
		})
	}
}

func TestPodSelectorOfThePolicy(t *testing.T) {
	a := run(t,
		deploy("default", "client", "", ""),
		deploy("default", "db", "tier: db", ""),
		deploy("default", "web", "tier: web", ""),
		deploy("other", "db", "tier: db", ""),
		policy("default", "dbs", "podSelector: {matchExpressions: [{key: tier, operator: In, values: [db]}]}, "+
			"policyTypes: [Ingress]"),
	)
	wantAll(t, a, client, dep("default", "db"), model.Deny)
	wantAll(t, a, client, dep("default", "web"), model.Allow)
	wantAll(t, a, client, dep("other", "db"), model.Allow)
}

// labelled analyzes a default-namespace server that admits namespaces
// matching selector, with a client in namespace "jobs" whose labels come from
// the given sources.
func labelled(t *testing.T, selector string, profile map[string]map[string]string,
	cluster string, problems []model.Problem, gits ...string) testutil.Listed {
	t.Helper()
	p := testutil.LabProfile()
	p.NamespaceLabels = profile
	docs := []string{
		deploy("default", "server", "", ""),
		deploy("jobs", "worker", "", ""),
		ingressFrom("default", "in", "server", "{namespaceSelector: "+selector+"}"),
	}
	b := testutil.NewBundle("lab").Profile(p).Git(snap(t, appSource, docs...), "default")
	if cluster != "" {
		b.Cluster(snap(t, clusterSource, cluster))
	}
	for i, declared := range gits {
		id := model.SourceID(fmt.Sprintf("team/ns%d", i))
		b.Git(snap(t, id, declared), fmt.Sprintf("ns%d", i))
	}
	for _, problem := range problems {
		b.Problem(problem)
	}
	return analyze(t, b.Build(t))
}

func TestNamespaceLabelSources(t *testing.T) {
	const wantsX = "{matchLabels: {team: x}}"
	worker := dep("jobs", "worker")
	profile := func(team string) map[string]map[string]string {
		return map[string]map[string]string{"jobs": {"team": team}}
	}
	cluster := func(team string) string { return namespaceDoc("jobs", "team: "+team) }
	stale := []model.Problem{{Reason: model.ReasonClusterReadStale, Subject: string(clusterSource)}}
	denied := []model.Problem{{Reason: model.ReasonAccessDenied, Subject: string(clusterSource)}}
	unknown := []model.ReasonCode{model.ReasonNamespaceLabelsUnknown}

	tests := map[string]struct {
		profile  map[string]map[string]string
		cluster  string
		problems []model.Problem
		gits     []string
		verdict  model.Verdict
		reasons  []model.ReasonCode
	}{
		"nothing has the namespace": {verdict: model.Unknown, reasons: unknown},
		"profile":                   {profile: profile("x"), verdict: model.Allow},
		"profile, no match":         {profile: profile("z"), verdict: model.Deny},
		"cluster beats profile":     {profile: profile("z"), cluster: cluster("x"), verdict: model.Allow},
		"cluster beats profile too": {profile: profile("x"), cluster: cluster("z"), verdict: model.Deny},
		"git beats cluster":         {cluster: cluster("z"), gits: []string{cluster("x")}, verdict: model.Allow},
		"git beats cluster and profile": {profile: profile("x"), cluster: cluster("x"),
			gits: []string{cluster("z")}, verdict: model.Deny},
		"stale cluster falls back to profile": {profile: profile("x"), cluster: cluster("z"), problems: stale,
			verdict: model.Allow},
		"stale cluster without profile": {cluster: cluster("x"), problems: stale, verdict: model.Unknown,
			reasons: unknown},
		"unusable cluster falls back to profile": {profile: profile("x"), cluster: cluster("z"), problems: denied,
			verdict: model.Allow},
		"unusable cluster without profile": {cluster: cluster("x"), problems: denied, verdict: model.Unknown,
			reasons: unknown},
		"git declaration with a stale cluster": {cluster: cluster("z"), problems: stale,
			gits: []string{cluster("x")}, verdict: model.Allow},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			a := labelled(t, wantsX, tt.profile, tt.cluster, tt.problems, tt.gits...)
			wantAll(t, a, worker, server, tt.verdict, tt.reasons...)
			// A cluster problem covers no path.
			wantAll(t, a, server, worker, model.Allow)
		})
	}
}

func TestNamespaceNameLabelIsAlwaysKnown(t *testing.T) {
	worker := dep("jobs", "worker")
	a := labelled(t, "{matchLabels: {kubernetes.io/metadata.name: jobs}}", nil, "", nil)
	wantAll(t, a, worker, server, model.Allow)
	a = labelled(t, "{matchLabels: {kubernetes.io/metadata.name: reports}}", nil, "", nil)
	wantAll(t, a, worker, server, model.Deny)
	a = labelled(t, "{matchExpressions: [{key: kubernetes.io/metadata.name, operator: NotIn, values: [jobs]}]}",
		nil, "", nil)
	wantAll(t, a, worker, server, model.Deny)
}

func TestNamespaceDeclaredTwice(t *testing.T) {
	worker := dep("jobs", "worker")
	x, y := namespaceDoc("jobs", "team: x"), namespaceDoc("jobs", "team: z")
	conflict := []model.ReasonCode{model.ReasonNamespaceLabelsConflict}

	t.Run("different labels", func(t *testing.T) {
		a := labelled(t, "{matchLabels: {team: x}}", nil, namespaceDoc("jobs", "team: x"), nil, x, y)
		wantAll(t, a, worker, server, model.Unknown, conflict...)
		wantAll(t, a, server, worker, model.Allow)
		got := problems(a, model.ReasonNamespaceLabelsConflict)
		if len(got) != 2 {
			t.Fatalf("conflict problems %+v, want one per declaring source", got)
		}
		for _, p := range got {
			if p.Subject != "jobs" {
				t.Errorf("subject %q, want the namespace", p.Subject)
			}
		}
		if n := len(problems(a, model.ReasonConflictingResource)); n != 0 {
			t.Errorf("%d conflicting-resource problems for a Namespace object", n)
		}
	})
	t.Run("different labels keep the name label", func(t *testing.T) {
		a := labelled(t, "{matchLabels: {kubernetes.io/metadata.name: jobs}}", nil, "", nil, x, y)
		wantAll(t, a, worker, server, model.Allow)
	})
	t.Run("equal labels", func(t *testing.T) {
		a := labelled(t, "{matchLabels: {team: x}}", nil, "", nil, x, x)
		wantAll(t, a, worker, server, model.Allow)
		if n := len(problems(a, model.ReasonDuplicateResource)); n != 2 {
			t.Errorf("%d duplicate-resource problems, want one per source: %+v", n, a.Problems)
		}
		if n := len(problems(a, model.ReasonNamespaceLabelsConflict)); n != 0 {
			t.Errorf("%d conflicts for equal labels", n)
		}
	})
}

func TestRegistrationNamespaceMissing(t *testing.T) {
	stale := model.Problem{Reason: model.ReasonClusterReadStale, Subject: string(clusterSource)}
	tests := map[string]struct {
		cluster string
		problem *model.Problem
		want    []string
	}{
		"missing":       {cluster: namespaceDoc("other", ""), want: []string{string(appSource)}},
		"present":       {cluster: namespaceDoc("default", "")},
		"no cluster":    {},
		"stale cluster": {cluster: namespaceDoc("other", ""), problem: &stale},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
				Git(snap(t, appSource, deploy("default", "web", "", "")), "default")
			if tt.cluster != "" {
				b.Cluster(snap(t, clusterSource, tt.cluster))
			}
			if tt.problem != nil {
				b.Problem(*tt.problem)
			}
			a := analyze(t, b.Build(t))
			var got []string
			for _, p := range problems(a, model.ReasonRegistrationNamespaceMissing) {
				got = append(got, p.Subject)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("subjects %v, want %v", got, tt.want)
			}
		})
	}
}

// namedPorts is destinations that resolve "http" differently, and a client.
func namedPorts(rule ...string) []string {
	return append([]string{
		deploy("default", "client", "", ""),
		deploy("default", "a", "group: g", "{containerPort: 8080, name: http}"),
		deploy("default", "b", "group: g", "{containerPort: 8081, name: http}"),
		deploy("default", "c", "group: g", "{containerPort: 8082, name: http, protocol: UDP}"),
	}, rule...)
}

func TestNamedPortOnIngress(t *testing.T) {
	a := run(t, namedPorts(policy("default", "in",
		"podSelector: {matchLabels: {group: g}}, policyTypes: [Ingress], ingress: [{ports: [{port: http}]}]"))...)
	wantTCP(t, a, client, dep("default", "a"), 8080, model.Allow)
	wantTCP(t, a, client, dep("default", "a"), 8081, model.Deny)
	wantTCP(t, a, client, dep("default", "b"), 8081, model.Allow)
	wantTCP(t, a, client, dep("default", "b"), 8080, model.Deny)
	wantTCP(t, a, model.EndpointInternet, dep("default", "b"), 8081, model.Allow)
	// c declares the name for UDP only.
	wantAll(t, a, client, dep("default", "c"), model.Deny)
	if n := len(problems(a, model.ReasonNamedPortUnresolved)); n != 1 {
		t.Errorf("%d named-port warnings, want one for c: %+v", n, a.Problems)
	}
	if a.Status != model.AnalysisDone {
		t.Errorf("status %s, want done", a.Status)
	}
}

func TestNamedPortWarningsPerRulePortAndWorkload(t *testing.T) {
	// Rule 0 names http and metrics: a and b lack metrics, c lacks both.
	// Rule 1 names metrics: all three lack it.
	a := run(t, namedPorts(policy("default", "in",
		"podSelector: {matchLabels: {group: g}}, policyTypes: [Ingress], "+
			"ingress: [{ports: [{port: http}, {port: metrics}]}, {ports: [{port: metrics}]}]"))...)
	if n := len(problems(a, model.ReasonNamedPortUnresolved)); n != 7 {
		t.Errorf("%d named-port warnings, want 7: %+v", n, a.Problems)
	}
}

func TestNamedPortOnEgress(t *testing.T) {
	a := run(t, namedPorts(egressPorts("default", "out", "client", "{port: http}, {port: nothing}"))...)
	wantTCP(t, a, client, dep("default", "a"), 8080, model.Allow)
	wantTCP(t, a, client, dep("default", "a"), 8081, model.Deny)
	wantTCP(t, a, client, dep("default", "b"), 8081, model.Allow)
	wantAll(t, a, client, dep("default", "c"), model.Deny)
	wantAll(t, a, client, model.EndpointInternet, model.Deny)
	// Some workload declares http, none declares "nothing".
	if n := len(problems(a, model.ReasonNamedPortUnresolved)); n != 1 {
		t.Errorf("%d named-port warnings, want one: %+v", n, a.Problems)
	}
}

func TestIPBlockAgainstNetworks(t *testing.T) {
	t.Run("egress splits a network", func(t *testing.T) {
		a := run(t, clientServer(egressTo("out", "{cidr: 10.0.0.0/16, except: [10.0.0.0/24]}"))...)
		p := at(t, a, client, model.EndpointExternalPrivate, model.ProtocolTCP, 80)
		// Classes: the except block, the rest of the cidr, everything else.
		if p.Verdict != model.PlacementDependent || p.Outcomes != "BPB" || p.Reasons != nil {
			t.Errorf("%+v, want placement BPB", p)
		}
		wantAll(t, a, client, model.EndpointInternet, model.Deny)
		wantAll(t, a, client, server, model.Deny)
	})
	t.Run("ingress from part of the internet", func(t *testing.T) {
		a := run(t, clientServer(ingressFrom("default", "in", "server", "{ipBlock: {cidr: 8.8.8.0/24}}"))...)
		p := at(t, a, model.EndpointInternet, server, model.ProtocolTCP, 80)
		if p.Verdict != model.PlacementDependent || p.Outcomes != "BP" {
			t.Errorf("%+v, want placement BP", p)
		}
		wantAll(t, a, model.EndpointExternalPrivate, server, model.Deny)
	})
	t.Run("covering a whole network", func(t *testing.T) {
		p := testutil.LabProfile()
		p.PrivateNetworks = []model.NamedNetwork{{Name: "office", Prefixes: pfx("10.1.0.0/16")}}
		a := runWith(t, p, clientServer(egressTo("out", "{cidr: 0.0.0.0/0, except: [10.0.0.0/8]}"))...)
		wantAll(t, a, client, model.EndpointInternet, model.Allow)
		wantAll(t, a, client, "external-private:office", model.Deny)
		wantAll(t, a, client, model.EndpointLinkLocal, model.Allow)
		got := at(t, a, client, model.EndpointExternalPrivate, model.ProtocolTCP, 80)
		if got.Verdict != model.PlacementDependent {
			t.Errorf("%+v, want placement", got)
		}
	})
}

func TestIPBlockAgainstPods(t *testing.T) {
	unknownMatch := model.ReasonIPBlockPodMatchUnknown
	noAddresses := model.ReasonPodAddressesUnknown
	cidrs := map[string][]netip.Prefix{
		"":        pfx("10.244.0.0/16"),
		"two":     pfx("10.244.0.0/16", "10.245.0.0/16"),
		"unknown": nil,
	}
	const (
		whole    = "{cidr: 10.0.0.0/8}"
		exact    = "{cidr: 10.244.0.0/16}"
		part     = "{cidr: 10.244.1.0/24}"
		holed    = "{cidr: 10.0.0.0/8, except: [10.244.1.0/24]}"
		removed  = "{cidr: 10.0.0.0/8, except: [10.244.0.0/16]}"
		disjoint = "{cidr: 192.168.0.0/24}"
	)
	tests := []struct {
		toggle model.Toggle
		// pods names the pod CIDRs: "" for one, "two" or "unknown".
		pods    string
		block   string
		verdict model.Verdict
		reason  model.ReasonCode
	}{
		{toggle: model.ToggleOff, block: whole, verdict: model.Deny},
		{toggle: model.ToggleOff, block: part, verdict: model.Deny},
		{toggle: model.ToggleOff, pods: "unknown", block: whole, verdict: model.Deny},
		{toggle: model.ToggleOn, pods: "unknown", block: whole, verdict: model.Unknown, reason: noAddresses},
		{toggle: model.ToggleUnknown, pods: "unknown", block: disjoint, verdict: model.Unknown,
			reason: noAddresses},
		{toggle: model.ToggleUnknown, block: disjoint, verdict: model.Deny},
		{toggle: model.ToggleUnknown, block: removed, verdict: model.Deny},
		{toggle: model.ToggleUnknown, block: whole, verdict: model.Unknown, reason: unknownMatch},
		{toggle: model.ToggleUnknown, block: part, verdict: model.Unknown, reason: unknownMatch},
		{toggle: model.ToggleUnknown, block: holed, verdict: model.Unknown, reason: unknownMatch},
		{toggle: model.ToggleOn, block: whole, verdict: model.Allow},
		{toggle: model.ToggleOn, block: exact, verdict: model.Allow},
		{toggle: model.ToggleOn, block: disjoint, verdict: model.Deny},
		{toggle: model.ToggleOn, block: removed, verdict: model.Deny},
		{toggle: model.ToggleOn, block: part, verdict: model.Unknown, reason: noAddresses},
		{toggle: model.ToggleOn, block: holed, verdict: model.Unknown, reason: noAddresses},
		{toggle: model.ToggleOn, pods: "two", block: whole, verdict: model.Allow},
		{toggle: model.ToggleOn, pods: "two", block: exact, verdict: model.Unknown, reason: noAddresses},
	}
	for _, tt := range tests {
		profile := testutil.LabProfile()
		profile.IPBlockAppliesToPods = tt.toggle
		name := fmt.Sprintf("toggle %q block %s", tt.toggle, tt.block)
		profile.PodCIDRs = cidrs[tt.pods]
		if tt.pods != "" {
			name += " pods " + tt.pods
		}
		var reasons []model.ReasonCode
		if tt.reason != "" {
			reasons = []model.ReasonCode{tt.reason}
		}
		t.Run(name+" egress", func(t *testing.T) {
			a := runWith(t, profile, clientServer(egressTo("out", tt.block))...)
			wantAll(t, a, client, server, tt.verdict, reasons...)
		})
		t.Run(name+" ingress", func(t *testing.T) {
			a := runWith(t, profile, clientServer(ingressFrom("default", "in", "server", "{ipBlock: "+tt.block+"}"))...)
			wantAll(t, a, client, server, tt.verdict, reasons...)
		})
	}
}

// An allowing rule settles the step whatever an undetermined peer would say.
func TestUndeterminedPeerBesideAllowingRule(t *testing.T) {
	a := run(t, clientServer(
		ingressFrom("default", "block", "server", "{ipBlock: {cidr: 10.0.0.0/8}}"),
		ingressFrom("default", "pods", "server", "{podSelector: {matchLabels: {app: client}}}"),
	)...)
	wantAll(t, a, client, server, model.Allow)
}

// A blocking step decides its class pair, and no other step's reason stays.
func TestBlockWinsOverUndetermined(t *testing.T) {
	t.Run("over an undetermined peer", func(t *testing.T) {
		a := run(t, clientServer(
			ingressFrom("default", "in", "server", "{ipBlock: {cidr: 10.0.0.0/8}}"),
			denyEgress("default"),
		)...)
		wantAll(t, a, client, server, model.Deny)
	})
	t.Run("over an endpoint step", func(t *testing.T) {
		a := run(t, deploy("default", "client", "", ""), barePod("default", "lone"), denyEgress("default"))
		wantAll(t, a, client, podKey("default", "lone"), model.Deny)
	})
}

func TestPolicyEnforcement(t *testing.T) {
	reason := model.ReasonPolicyEnforcementUnknown
	docs := clientServer(ingressPorts("default", "in", "server", "{port: 80}"), denyEgress("other"),
		deploy("other", "x", "", ""))
	t.Run("off", func(t *testing.T) {
		p := testutil.LabProfile()
		p.NetworkPolicyEnforcement = model.ToggleOff
		a := runWith(t, p, docs...)
		wantAll(t, a, client, server, model.Allow)
		wantAll(t, a, dep("other", "x"), server, model.Allow)
		wantAll(t, a, model.EndpointInternet, server, model.Allow)
	})
	t.Run("unknown", func(t *testing.T) {
		p := testutil.LabProfile()
		p.NetworkPolicyEnforcement = model.ToggleUnknown
		a := runWith(t, p, docs...)
		wantTCP(t, a, client, server, 80, model.Allow)
		wantTCP(t, a, client, server, 81, model.Unknown, reason)
		wantAll(t, a, dep("other", "x"), client, model.Unknown, reason)
		wantAll(t, a, client, dep("other", "x"), model.Allow)
	})
	t.Run("unknown with a passing and a blocking class", func(t *testing.T) {
		p := testutil.LabProfile()
		p.NetworkPolicyEnforcement = model.ToggleUnknown
		a := runWith(t, p, clientServer(egressTo("out", "{cidr: 10.0.0.0/24}"))...)
		got := at(t, a, client, model.EndpointExternalPrivate, model.ProtocolTCP, 80)
		if got.Verdict != model.Unknown || got.Outcomes != "PU" || !slices.Equal(got.Reasons, []model.ReasonCode{reason}) {
			t.Errorf("%+v, want unknown PU", got)
		}
	})
}

func TestHostNetwork(t *testing.T) {
	host := dep("default", "agent")
	docs := func(more ...string) []string {
		return clientServer(append(more, hostDeploy("default", "agent"))...)
	}
	reason := model.ReasonHostNetwork

	t.Run("no policy selects either end", func(t *testing.T) {
		a := run(t, docs()...)
		wantAll(t, a, host, server, model.Allow)
		wantAll(t, a, client, host, model.Allow)
	})
	t.Run("policy selects the host pod", func(t *testing.T) {
		a := run(t, docs(ingressPorts("default", "in", "agent", "{port: 80}"))...)
		wantTCP(t, a, client, host, 80, model.Unknown, reason)
		wantTCP(t, a, client, host, 81, model.Unknown, reason)
		wantAll(t, a, model.EndpointInternet, host, model.Unknown, reason)
		wantAll(t, a, host, server, model.Allow)
	})
	t.Run("policy selects the other end", func(t *testing.T) {
		a := run(t, docs(ingressPorts("default", "in", "server", "{port: 80}"),
			egressPorts("default", "out", "client", "{port: 80}"))...)
		wantTCP(t, a, host, server, 80, model.Unknown, reason)
		wantTCP(t, a, host, server, 81, model.Unknown, reason)
		wantTCP(t, a, client, host, 80, model.Unknown, reason)
		wantTCP(t, a, client, host, 81, model.Unknown, reason)
		wantTCP(t, a, client, server, 81, model.Deny)
	})
}

const calico = `apiVersion: crd.projectcalico.org/v1
kind: NetworkPolicy
metadata: {name: calico-deny, namespace: calico}
spec: {selector: all(), types: [Ingress]}`

const calicoGlobal = `apiVersion: crd.projectcalico.org/v1
kind: GlobalNetworkPolicy
metadata: {name: everything}
spec: {selector: all(), types: [Ingress]}`

func TestUnsupportedPolicyKinds(t *testing.T) {
	inside, outside, blocked := dep("calico", "c"), dep("default", "client"), dep("closed", "x")
	docs := []string{
		deploy("calico", "c", "", ""), deploy("default", "client", "", ""), deploy("default", "server", "", ""),
		deploy("closed", "x", "", ""), denyEgress("closed"),
	}
	reason := model.ReasonPolicyKindUnsupported

	t.Run("namespaced", func(t *testing.T) {
		a := run(t, append(slices.Clone(docs), calico)...)
		wantAll(t, a, outside, inside, model.Unknown, reason)
		wantAll(t, a, inside, outside, model.Unknown, reason)
		wantAll(t, a, inside, model.EndpointInternet, model.Unknown, reason)
		wantAll(t, a, model.EndpointInternet, inside, model.Unknown, reason)
		wantAll(t, a, outside, server, model.Allow)
		wantAll(t, a, outside, model.EndpointInternet, model.Allow)
		// The other end's own step still blocks.
		wantAll(t, a, blocked, inside, model.Deny)
	})
	t.Run("cluster scoped", func(t *testing.T) {
		a := run(t, append(slices.Clone(docs), calicoGlobal)...)
		wantAll(t, a, outside, inside, model.Unknown, reason)
		wantAll(t, a, outside, server, model.Unknown, reason)
		wantAll(t, a, blocked, server, model.Unknown, reason)
		wantAll(t, a, outside, model.EndpointInternet, model.Unknown, reason)
		wantAll(t, a, model.EndpointInternet, server, model.Unknown, reason)
	})
}

// barePod is a Pod without a controller.
func barePod(namespace, name string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata: {name: %s, namespace: %s, labels: {app: %s}}
spec: {containers: [{name: app}]}`, name, namespace, name)
}

func podKey(namespace, name string) model.EndpointKey {
	return model.EndpointKey(model.NewObjectKey(model.KindPod, namespace, name))
}

func rollout(namespace string) string {
	return `apiVersion: argoproj.io/v1alpha1
kind: Rollout
metadata: {name: canary, namespace: ` + namespace + `}
spec: {template: {metadata: {labels: {app: canary}}, spec: {containers: [{name: app}]}}}`
}

func TestEndpointSteps(t *testing.T) {
	lone := podKey("default", "lone")
	t.Run("standalone pod", func(t *testing.T) {
		a := run(t, clientServer(barePod("default", "lone"))...)
		for _, other := range []model.EndpointKey{client, model.EndpointInternet, model.EndpointExternalPrivate} {
			wantAll(t, a, other, lone, model.Unknown, model.ReasonStandalonePod)
			wantAll(t, a, lone, other, model.Unknown, model.ReasonStandalonePod)
		}
		wantAll(t, a, lone, model.EndpointLinkLocal, model.Unknown, model.ReasonStandalonePod)
		wantAll(t, a, client, server, model.Allow)
	})
	t.Run("unsupported workload kind covers its namespace", func(t *testing.T) {
		x := dep("canary", "x")
		a := run(t, clientServer(deploy("canary", "x", "", ""), rollout("canary"))...)
		reason := model.ReasonWorkloadKindUnsupported
		wantAll(t, a, client, x, model.Unknown, reason)
		wantAll(t, a, x, client, model.Unknown, reason)
		wantAll(t, a, model.EndpointInternet, x, model.Unknown, reason)
		wantAll(t, a, x, model.EndpointInternet, model.Unknown, reason)
		wantAll(t, a, client, server, model.Allow)
		wantAll(t, a, client, model.EndpointInternet, model.Allow)
	})
	t.Run("reasons of both ends, sorted", func(t *testing.T) {
		x := dep("canary", "x")
		a := run(t, deploy("canary", "x", "", ""), rollout("canary"), barePod("default", "lone"))
		wantAll(t, a, lone, x, model.Unknown, model.ReasonStandalonePod, model.ReasonWorkloadKindUnsupported)
		wantAll(t, a, x, lone, model.Unknown, model.ReasonStandalonePod, model.ReasonWorkloadKindUnsupported)
	})
}

func TestAWSControllerEffect(t *testing.T) {
	loadBalancer := `apiVersion: v1
kind: Service
metadata: {name: public, namespace: default}
spec: {type: LoadBalancer, selector: {app: server}, ports: [{port: 80, targetPort: 8080}]}`
	ingress := `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: default}
spec: {ingressClassName: alb}`
	binding := `apiVersion: elbv2.k8s.aws/v1beta1
kind: TargetGroupBinding
metadata: {name: web, namespace: default}
spec: {serviceRef: {name: web, port: 80}}`
	reason := model.ReasonAWSControllerEffect
	other := dep("other", "server")
	docs := func(object string) []string {
		return clientServer(deploy("other", "server", "", ""), object)
	}

	for name, object := range map[string]string{
		"load balancer service": loadBalancer, "ingress": ingress, "target group binding": binding,
	} {
		t.Run(name, func(t *testing.T) {
			a := run(t, docs(object)...)
			wantAll(t, a, model.EndpointInternet, server, model.Unknown, reason)
			// A Service exposes its pods; the others every pod of the namespace.
			if object == loadBalancer {
				wantAll(t, a, model.EndpointInternet, client, model.Allow)
			} else {
				wantAll(t, a, model.EndpointInternet, client, model.Unknown, reason)
			}
			wantAll(t, a, model.EndpointInternet, other, model.Allow)
			wantAll(t, a, model.EndpointExternalPrivate, server, model.Allow)
			wantAll(t, a, client, server, model.Allow)
			wantAll(t, a, server, model.EndpointInternet, model.Allow)
		})
	}
	t.Run("a blocking policy still denies", func(t *testing.T) {
		a := run(t, append(docs(loadBalancer), denyIngress("default"))...)
		wantAll(t, a, model.EndpointInternet, server, model.Deny)
	})
}

func TestServicePortMismatch(t *testing.T) {
	vpc := testutil.LabProfile()
	vpc.CNI = "vpc-cni"
	reason := model.ReasonServicePortMismatch
	mapped := service("default", "api", "server", "{port: 80, targetPort: 8080}")
	egress := egressPorts("default", "out", "client", "{port: 8080}, {port: 9090}, {port: 80}, {protocol: UDP, port: 8080}")
	other := deploy("default", "other", "", "")

	t.Run("mapped port of the destination", func(t *testing.T) {
		a := runWith(t, vpc, clientServer(other, mapped, egress)...)
		wantTCP(t, a, client, server, 8080, model.Unknown, reason)
		wantTCP(t, a, client, server, 9090, model.Allow)
		wantTCP(t, a, client, server, 80, model.Allow)
		wantTCP(t, a, client, server, 8081, model.Deny)
		want(t, a, client, server, model.ProtocolUDP, 8080, model.Allow)
		wantTCP(t, a, client, dep("default", "other"), 8080, model.Allow)
		wantAll(t, a, server, client, model.Allow)
	})
	t.Run("an egress step that would block", func(t *testing.T) {
		a := runWith(t, vpc, clientServer(mapped, denyEgress("default"))...)
		wantTCP(t, a, client, server, 8080, model.Unknown, reason)
		wantTCP(t, a, client, server, 8081, model.Deny)
	})
	t.Run("same port", func(t *testing.T) {
		a := runWith(t, vpc, clientServer(service("default", "api", "server", "{port: 8080}"), egress)...)
		wantTCP(t, a, client, server, 8080, model.Allow)
	})
	t.Run("named target port", func(t *testing.T) {
		a := runWith(t, vpc, deploy("default", "client", "", ""),
			deploy("default", "server", "", "{containerPort: 8080, name: http}"),
			service("default", "api", "server", "{port: 80, targetPort: http}"), egress)
		wantTCP(t, a, client, server, 8080, model.Unknown, reason)
	})
	t.Run("no egress policy", func(t *testing.T) {
		a := runWith(t, vpc, clientServer(mapped, ingressPorts("default", "in", "server", "{port: 8080}"))...)
		wantTCP(t, a, client, server, 8080, model.Allow)
		wantTCP(t, a, client, server, 8081, model.Deny)
	})
	t.Run("another CNI", func(t *testing.T) {
		a := run(t, clientServer(mapped, egress)...)
		wantTCP(t, a, client, server, 8080, model.Allow)
	})
}

func TestAWSOnlyCodesChangeNoPath(t *testing.T) {
	groups := `apiVersion: vpcresources.k8s.aws/v1beta1
kind: SecurityGroupPolicy
metadata: {name: pods, namespace: default}
spec: {securityGroups: {groupIds: [sg-0123]}}`
	networking := `apiVersion: crd.k8s.amazonaws.com/v1alpha1
kind: ENIConfig
metadata: {name: zone-a}
spec: {subnet: subnet-0123}`
	plain := run(t, clientServer(ingressPorts("default", "in", "server", "{port: 80}"))...)
	a := run(t, clientServer(ingressPorts("default", "in", "server", "{port: 80}"), groups, networking)...)
	if got, expected := ranges(a, client, server), ranges(plain, client, server); !slices.Equal(got, expected) {
		t.Errorf("paths %v, want %v", got, expected)
	}
	wantAll(t, a, client, model.EndpointInternet, model.Allow)
	if len(problems(a, model.ReasonPodSecurityGroups)) != 1 || len(problems(a, model.ReasonCustomNetworking)) != 1 {
		t.Errorf("problems %+v", a.Problems)
	}
	if a.Status != model.AnalysisDone {
		t.Errorf("status %s", a.Status)
	}
}

// The backends of a LoadBalancer Service without a selector are not known, so
// every pod of its namespace may be exposed.
func TestSelectorlessLoadBalancer(t *testing.T) {
	reason := model.ReasonAWSControllerEffect
	other := dep("other", "api")
	for name, spec := range map[string]string{
		"no selector":    "{type: LoadBalancer, ports: [{port: 80}]}",
		"empty selector": "{type: LoadBalancer, selector: {}, ports: [{port: 80}]}",
	} {
		loadBalancer := `apiVersion: v1
kind: Service
metadata: {name: public, namespace: default}
spec: ` + spec
		bundle := func(t *testing.T, more ...string) model.Bundle {
			docs := clientServer(append(more, loadBalancer)...)
			return testutil.NewBundle("lab").Profile(testutil.LabProfile()).
				Git(snap(t, appSource, docs...), "default").
				Git(snap(t, "team/other", deploy("other", "api", "", "")), "other").Build(t)
		}
		t.Run(name, func(t *testing.T) {
			a := analyze(t, bundle(t))
			wantAll(t, a, model.EndpointInternet, client, model.Unknown, reason)
			wantAll(t, a, model.EndpointInternet, server, model.Unknown, reason)
			wantAll(t, a, model.EndpointInternet, other, model.Allow)
			wantAll(t, a, model.EndpointExternalPrivate, server, model.Allow)
			wantAll(t, a, client, server, model.Allow)
			wantAll(t, a, other, server, model.Allow)
			wantAll(t, a, server, model.EndpointInternet, model.Allow)
			wantAll(t, a, other, model.EndpointInternet, model.Allow)
			if a.Status != model.AnalysisPartial {
				t.Errorf("status %s", a.Status)
			}
		})
		t.Run(name+", a blocking policy still denies", func(t *testing.T) {
			a := analyze(t, bundle(t, denyIngress("default")))
			wantAll(t, a, model.EndpointInternet, server, model.Deny)
		})
	}
}

// A hostNetwork pod that a policy selects is Undetermined even when the
// policy has no rule, which would deny an ordinary pod.
func TestHostNetworkUnderDenyAll(t *testing.T) {
	host := dep("default", "agent")
	a := run(t, clientServer(hostDeploy("default", "agent"), policy("default", "deny",
		"podSelector: {matchLabels: {app: agent}}, policyTypes: [Ingress, Egress]"))...)
	for _, other := range []model.EndpointKey{client, server, model.EndpointInternet, model.EndpointExternalPrivate} {
		wantAll(t, a, host, other, model.Unknown, model.ReasonHostNetwork)
		wantAll(t, a, other, host, model.Unknown, model.ReasonHostNetwork)
	}
	wantAll(t, a, host, model.EndpointLinkLocal, model.Unknown, model.ReasonHostNetwork)
	wantAll(t, a, client, server, model.Allow)
}

// An except narrows its own ipBlock only: another policy naming the same cidr
// without it still allows the addresses.
func TestExceptAppliesToItsOwnPolicy(t *testing.T) {
	const (
		holed = "{ipBlock: {cidr: 10.0.0.0/16, except: [10.0.1.0/24]}}"
		whole = "{ipBlock: {cidr: 10.0.0.0/16}}"
	)
	egress := func(name, peer, ports string) string {
		return policy("default", name, "podSelector: {matchLabels: {app: client}}, policyTypes: [Egress], "+
			"egress: [{to: ["+peer+"], ports: ["+ports+"]}]")
	}
	ingress := func(name, peer, ports string) string {
		return policy("default", name, "podSelector: {matchLabels: {app: server}}, policyTypes: [Ingress], "+
			"ingress: [{from: ["+peer+"], ports: ["+ports+"]}]")
	}
	// The classes are the cidr outside the except, the except, and the rest
	// of the network.
	check := func(t *testing.T, a testutil.Listed, source, destination model.EndpointKey) {
		t.Helper()
		for port, outcomes := range map[uint16]string{80: "PPB", 81: "PBB"} {
			p := at(t, a, source, destination, model.ProtocolTCP, port)
			if p.Verdict != model.PlacementDependent || p.Outcomes != outcomes {
				t.Errorf("%s: %s %q, want placement %s", p.Key, p.Verdict, p.Outcomes, outcomes)
			}
		}
	}
	for name, names := range map[string][2]string{
		"except listed first": {"a", "b"},
		"except listed last":  {"b", "a"},
	} {
		t.Run(name+" egress", func(t *testing.T) {
			a := run(t, clientServer(egress(names[0], holed, "{port: 80}, {port: 81}"),
				egress(names[1], whole, "{port: 80}"))...)
			check(t, a, client, model.EndpointExternalPrivate)
		})
		t.Run(name+" ingress", func(t *testing.T) {
			a := run(t, clientServer(ingress(names[0], holed, "{port: 80}, {port: 81}"),
				ingress(names[1], whole, "{port: 80}"))...)
			check(t, a, model.EndpointExternalPrivate, server)
		})
	}
}

// The port mismatch affects the source's egress step alone, so a blocking
// ingress policy still decides.
func TestServicePortMismatchLeavesIngressAlone(t *testing.T) {
	vpc := testutil.LabProfile()
	vpc.CNI = "vpc-cni"
	a := runWith(t, vpc, clientServer(
		service("default", "api", "server", "{port: 80, targetPort: 8080}"),
		egressPorts("default", "out", "client", "{port: 8080}"),
		policy("default", "deny", "podSelector: {matchLabels: {app: server}}, policyTypes: [Ingress]"),
	)...)
	wantTCP(t, a, client, server, 8080, model.Deny)
}

// A peer that cannot match whatever the unknown labels are matches nothing.
func TestUnknownLabelsInAPeerThatCannotMatch(t *testing.T) {
	worker := dep("jobs", "worker")
	for name, peer := range map[string]string{
		"the name label does not hold": "{namespaceSelector: {matchLabels: " +
			"{team: x, kubernetes.io/metadata.name: reports}}}",
		"the name expression does not hold": "{namespaceSelector: {matchLabels: {team: x}, matchExpressions: " +
			"[{key: kubernetes.io/metadata.name, operator: NotIn, values: [jobs]}]}}",
		"the pod selector does not match": "{namespaceSelector: {matchLabels: {team: x}}, " +
			"podSelector: {matchLabels: {app: nobody}}}",
	} {
		t.Run(name, func(t *testing.T) {
			a := run(t, deploy("default", "server", "", ""), deploy("jobs", "worker", "", ""),
				ingressFrom("default", "in", "server", peer))
			wantAll(t, a, worker, server, model.Deny)
		})
	}
}

func TestProfileLabelsKeepTheNameLabel(t *testing.T) {
	a := labelled(t, "{matchLabels: {team: x, kubernetes.io/metadata.name: jobs}}",
		map[string]map[string]string{"jobs": {"team": "x"}}, "", nil)
	wantAll(t, a, dep("jobs", "worker"), server, model.Allow)
}

func TestNamedPortListedTwiceWarnsOnce(t *testing.T) {
	for name, doc := range map[string]string{
		"ingress": ingressPorts("default", "in", "server", "{port: metrics}, {port: metrics}"),
		"egress":  egressPorts("default", "out", "client", "{port: metrics}, {port: metrics}"),
	} {
		t.Run(name, func(t *testing.T) {
			a := run(t, clientServer(doc)...)
			if n := len(problems(a, model.ReasonNamedPortUnresolved)); n != 1 {
				t.Errorf("%d named-port warnings, want 1: %+v", n, a.Problems)
			}
		})
	}
}

// An unsupported policy kind comes first, then enforcement and member
// policies, then the host network, then the rules.
func TestFilterStepPrecedence(t *testing.T) {
	off := testutil.LabProfile()
	off.NetworkPolicyEnforcement = model.ToggleOff
	host := dep("default", "agent")

	t.Run("enforcement off over a mapped port", func(t *testing.T) {
		p := off
		p.CNI = "vpc-cni"
		a := runWith(t, p, clientServer(service("default", "api", "server", "{port: 80, targetPort: 8080}"),
			egressPorts("default", "out", "client", "{port: 8080}"))...)
		wantTCP(t, a, client, server, 8080, model.Allow)
	})
	t.Run("enforcement off over the host network", func(t *testing.T) {
		a := runWith(t, off, clientServer(hostDeploy("default", "agent"), denyIngress("default"),
			denyEgress("default"))...)
		wantAll(t, a, client, host, model.Allow)
		wantAll(t, a, host, server, model.Allow)
	})
	t.Run("an unsupported kind over enforcement off", func(t *testing.T) {
		a := runWith(t, off, deploy("calico", "c", "", ""), deploy("default", "client", "", ""), calico)
		wantAll(t, a, client, dep("calico", "c"), model.Unknown, model.ReasonPolicyKindUnsupported)
		wantAll(t, a, dep("calico", "c"), client, model.Unknown, model.ReasonPolicyKindUnsupported)
	})
	t.Run("an unsupported kind over the host network", func(t *testing.T) {
		agent := dep("calico", "agent")
		a := run(t, hostDeploy("calico", "agent"), calico,
			policy("calico", "deny", "podSelector: {}, policyTypes: [Ingress, Egress]"))
		wantAll(t, a, agent, model.EndpointInternet, model.Unknown, model.ReasonPolicyKindUnsupported)
		wantAll(t, a, model.EndpointInternet, agent, model.Unknown, model.ReasonPolicyKindUnsupported)
	})
}

// The codes of a Pod's endpoint step do not depend on which source is read
// first.
func TestEndpointStepReasonsAcrossSources(t *testing.T) {
	const first, second = model.SourceID("team/a"), model.SourceID("team/b")
	lone := podKey("default", "lone")
	for name, tt := range map[string]struct{ kind, pod model.SourceID }{
		"unsupported kind read first": {kind: first, pod: second},
		"standalone pod read first":   {kind: second, pod: first},
	} {
		t.Run(name, func(t *testing.T) {
			a := analyze(t, testutil.NewBundle("lab").Profile(testutil.LabProfile()).
				Git(snap(t, tt.kind, rollout("default")), "default").
				Git(snap(t, tt.pod, barePod("default", "lone")), "default").
				Build(t))
			for _, other := range []model.EndpointKey{model.EndpointInternet, model.EndpointExternalPrivate} {
				wantAll(t, a, other, lone, model.Unknown,
					model.ReasonStandalonePod, model.ReasonWorkloadKindUnsupported)
				wantAll(t, a, lone, other, model.Unknown,
					model.ReasonStandalonePod, model.ReasonWorkloadKindUnsupported)
			}
			wantAll(t, a, lone, model.EndpointLinkLocal, model.Unknown,
				model.ReasonStandalonePod, model.ReasonWorkloadKindUnsupported)
		})
	}
}
