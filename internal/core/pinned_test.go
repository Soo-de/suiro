package core_test

// The digests in testdata/pinned.json are a recording of what Analyze answered
// for large comparisons, not expected verdicts: they hold the engine to the
// same answers, byte for byte as JSON, while the way it computes them changes.
// A difference is a defect unless the answer was meant to change.

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

var updatePinned = flag.Bool("update-pinned", false, "record testdata/pinned.json again from this engine")

const pinnedFile = "testdata/pinned.json"

// pinnedTeams is large enough that the pairs exceed 65,536, so a result is
// put together from more than one window of sources.
const pinnedTeams = 44

// pinnedMiddle is the team namespace only the previous result has.
const pinnedMiddle = "team-22"

// pinned is what is recorded of one scenario: counts a person can read and one
// digest per part of the result.
type pinned struct {
	Endpoints int               `json:"endpoints"`
	Paths     int               `json:"paths"`
	Changes   int               `json:"changes"`
	Findings  int               `json:"findings"`
	Problems  int               `json:"problems"`
	Digests   map[string]string `json:"digests"`
}

// testEnvelope is every field of model.Analysis with its tag, in order: the
// bytes of the "envelope" digest. The fields pin records apart stay zero.
type testEnvelope struct {
	ID               model.AnalysisID     `json:"id,omitempty"`
	Base             model.AnalysisID     `json:"base,omitempty"`
	Kind             model.AnalysisKind   `json:"kind"`
	Environment      string               `json:"environment"`
	PullRequest      *model.PullRequest   `json:"pullRequest,omitempty"`
	Status           model.AnalysisStatus `json:"status"`
	Fingerprint      model.Digest         `json:"fingerprint"`
	ToolVersion      string               `json:"toolVersion"`
	SchemaVersion    int                  `json:"schemaVersion"`
	AlgorithmVersion int                  `json:"algorithmVersion"`
	RuleSetVersion   int64                `json:"ruleSetVersion"`
	CreatedAt        time.Time            `json:"createdAt,omitzero"`
	Inputs           []model.SnapshotRef  `json:"inputs"`
	Profile          model.ClusterProfile `json:"profile"`
	Endpoints        []model.Endpoint     `json:"endpoints"`
	Paths            []model.Path         `json:"paths"`
	Changes          []model.Change       `json:"changes,omitempty"`
	Findings         []model.Finding      `json:"findings,omitempty"`
	Problems         []model.Problem      `json:"problems,omitempty"`
	Unexamined       []model.Unexamined   `json:"unexamined"`
	Limits           model.Limits         `json:"limits"`
}

func pinnedDigest(t *testing.T, v any) string {
	t.Helper()
	h := sha256.New()
	if err := json.NewEncoder(h).Encode(v); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func pin(t *testing.T, a testutil.Listed) pinned {
	t.Helper()
	rest := testEnvelope{
		ID: a.ID, Kind: a.Kind, Environment: a.Environment, PullRequest: a.PullRequest,
		Fingerprint: a.Fingerprint, ToolVersion: a.ToolVersion,
		SchemaVersion: a.SchemaVersion, AlgorithmVersion: a.AlgorithmVersion,
		RuleSetVersion: a.RuleSetVersion, CreatedAt: a.CreatedAt, Inputs: a.Inputs,
		Profile: a.Profile, Unexamined: a.Unexamined, Limits: a.Limits,
	}
	return pinned{
		Endpoints: len(a.Endpoints), Paths: len(a.Paths), Changes: len(a.Changes),
		Findings: len(a.Findings), Problems: len(a.Problems),
		Digests: map[string]string{
			"endpoints":                 pinnedDigest(t, a.Endpoints),
			"paths":                     pinnedDigest(t, a.Paths),
			"changes":                   pinnedDigest(t, a.Changes),
			"findings":                  pinnedDigest(t, a.Findings),
			"problems, status and base": pinnedDigest(t, []any{a.Problems, a.Status, a.Base}),
			"envelope":                  pinnedDigest(t, rest),
		},
	}
}

// pinnedWorld is one of the two states of the cluster that are compared.
type pinnedWorld struct {
	// teams are the team namespaces present, each a git source.
	teams []string
	// without drops the template's documents of a namespace by object name.
	without map[string][]string
	// extra adds documents to a namespace.
	extra   map[string][]string
	profile model.ClusterProfile
}

// pinnedNames are every team namespace of either world. ${next} of a namespace
// is the one after it here, so it does not move when namespaces come or go.
func pinnedNames() []string {
	names := []string{"aaa"}
	for i := range pinnedTeams {
		names = append(names, fmt.Sprintf("team-%02d", i+1))
	}
	return append(names, "bbb", "zzz")
}

func pinnedProfile(private, linkLocal string, prefix string) model.ClusterProfile {
	p := testutil.LabProfile()
	p.PrivateNetworks = []model.NamedNetwork{
		{Name: "office", Prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.10.0/24")}},
		{Name: private, Prefixes: []netip.Prefix{netip.MustParsePrefix(prefix)}},
	}
	p.LinkLocalNetworks = []model.NamedNetwork{
		{Name: linkLocal, Prefixes: []netip.Prefix{netip.MustParsePrefix("169.254.20.10/32")}},
	}
	return p
}

func pinnedIPBlock(namespace, name, app, cidr string) string {
	return policy(namespace, name, fmt.Sprintf(`podSelector: {matchLabels: {app: %s}}, policyTypes: [Egress],
		egress: [{to: [{ipBlock: {cidr: %s}}], ports: [{port: 5432}]}]`, app, cidr))
}

// pinnedWorlds are the state of the previous result and the one analyzed.
func pinnedWorlds() (old, now pinnedWorld) {
	present := func(absent ...string) []string {
		return slices.DeleteFunc(pinnedNames(), func(n string) bool { return slices.Contains(absent, n) })
	}
	old = pinnedWorld{
		teams: present("bbb"),
		without: map[string][]string{
			"team-03": {"allow-dns"},
			"team-05": {"default-deny"}, // closed by the change
			"team-09": {"api-ingress"},
			"team-15": {"default-deny", "allow-dns", "frontend-ingress", "api-ingress", "db-ingress",
				"cache-ingress", "backend-egress", "frontend-egress", "api-external"},
		},
		extra: map[string][]string{
			"team-02": {pinnedIPBlock("team-02", "ledger", "worker", "10.20.0.0/16")},
			"team-04": {hostDeploy("team-04", "agent")},
		},
		profile: pinnedProfile("old-vpn", "dns-cache", "172.20.0.0/16"),
	}
	now = pinnedWorld{
		teams: present("aaa", pinnedMiddle, "zzz"),
		without: map[string][]string{
			"team-07": {"default-deny"}, // opened by the change
			"team-11": {"db-ingress"},
			"team-13": {"cache"},
			"team-15": {"default-deny", "allow-dns", "frontend-ingress", "api-ingress", "db-ingress",
				"cache-ingress", "backend-egress", "frontend-egress", "api-external"},
		},
		extra: map[string][]string{
			"team-02": {pinnedIPBlock("team-02", "ledger", "worker", "10.30.0.0/16")},
			"team-04": {hostDeploy("team-04", "agent")},
			"team-06": {hostDeploy("team-06", "probe")},
			"team-08": {deploy("team-08", "mailer", "tier: backend", "{containerPort: 25}")},
			// A named port no container declares leaves the rule undetermined.
			"team-10": {policy("team-10", "odd", `podSelector: {matchLabels: {app: worker}},
				policyTypes: [Ingress], ingress: [{ports: [{port: nosuch}]}]`)},
		},
		profile: pinnedProfile("new-vpn", "dns-cache", "172.21.0.0/16"),
	}
	return old, now
}

// pinnedExpectations are added to the template's expectations of some
// namespaces: every quantifier, Service form and unmatched form.
const pinnedExpectations = `
  - name: all-all
    sources: {workload: api}
    destinations: {namespaces: ["${ns}", "${next}"]}
    ports: [{protocol: tcp, from: 8080, to: 8080}]
    sourceQuantifier: all
    destinationQuantifier: all
  - name: all-any
    sources: {namespaces: ["${ns}", "${next}"]}
    destinations: {self: true}
    ports: [{protocol: tcp, from: 5432, to: 5432}]
    sourceQuantifier: all
    destinationQuantifier: any
  - name: any-all
    sources: {self: true}
    destinations: {namespaces: ["${next}"], labels: {matchLabels: {tier: backend}}}
    ports: [{protocol: tcp, from: 8080, to: 8080}]
    sourceQuantifier: any
    destinationQuantifier: all
  - name: any-any
    sources: {application: "bench/${ns}"}
    destinations: {workload: db}
    ports: [{protocol: tcp, from: 5432, to: 5432}, {protocol: udp, from: 1, to: 100}]
    sourceQuantifier: any
    destinationQuantifier: any
  - name: removed-and-added
    sources: {namespaces: [aaa, team-22, zzz, bbb]}
    destinations: {self: true}
    ports: [{protocol: tcp, from: 8080, to: 8080}]
    sourceQuantifier: all
    destinationQuantifier: any
  - name: internet
    sources: {self: true}
    destinations: {internet: true}
    ports: [{protocol: tcp, from: 443, to: 443}]
    sourceQuantifier: any
    destinationQuantifier: all
  - name: other-service
    sources: {workload: frontend}
    destinations: {service: "${next}/api"}
    ports: [{protocol: tcp, from: 80, to: 80}]
    sourceQuantifier: all
    destinationQuantifier: all
  - name: unresolved-port
    sources: {workload: frontend}
    destinations: {service: api}
    ports: [{protocol: tcp, from: 80, to: 81}]
    sourceQuantifier: all
    destinationQuantifier: all
  - name: no-such-workload
    sources: {workload: nosuch}
    destinations: {service: nosuch}
    ports: [{protocol: tcp, from: 80, to: 80}]
    sourceQuantifier: all
    destinationQuantifier: all
  - name: no-such-forms
    sources: {workload: api}
    destinations: {namespaces: [nowhere], rds: db, arn: "arn:aws:s3:::x", tags: {a: b}}
    ports: [{protocol: tcp, from: 80, to: 80}]
    sourceQuantifier: all
    destinationQuantifier: all
  - name: no-computed-pair
    sources: {workload: worker}
    destinations: {workload: worker}
    ports: [{protocol: tcp, from: 80, to: 80}]
    sourceQuantifier: all
    destinationQuantifier: all
`

func pinnedRules() model.RuleSet {
	in := func(namespaces ...string) selector { return selector{Namespaces: namespaces} }
	app := func(app string, namespaces ...string) selector {
		return selector{Namespaces: namespaces, Labels: &model.LabelSelector{MatchLabels: map[string]string{"app": app}}}
	}
	internet := selector{Internet: true}
	tcp := func(from, to uint16) model.PortRange {
		return model.PortRange{Protocol: model.ProtocolTCP, From: from, To: to}
	}
	one := func(id string) selector {
		return selector{Endpoints: []model.EndpointKey{dep(id, "api")}}
	}
	return testRules([]model.Expectation{
		testForbid("internet-to-db", internet,
			app("db", "aaa", "team-05", "team-07", "team-11", pinnedMiddle, "zzz"), model.ModeBlock),
		testForbid("cross", in("aaa", "team-05", "team-07", "bbb", "zzz"), in("team-06", "team-08", "bbb"),
			model.ModeWarn, tcp(8000, 9100), tcp(5000, 8079), model.AllPorts()),
		testForbid("narrow", in("team-09", "team-11", pinnedMiddle), in("team-09", "team-11", "team-12"),
			model.ModeBlock, tcp(5432, 5432), tcp(8080, 8080)),
		testForbid("service", in("team-04", "team-05", "zzz"), selector{Service: "team-05/api"},
			model.ModeBlock, tcp(80, 81), tcp(9090, 9090)),
		testForbid("to-internet", app("api", "aaa", "team-01", "team-02", "bbb"), internet, model.ModeWarn),
		testForbid("to-private", in("team-02", "zzz"),
			selector{Endpoints: []model.EndpointKey{model.EndpointExternalPrivate}}, model.ModeWarn),
		testForbid("before-only", in("aaa"), in("team-01"), model.ModeWarn),
		testForbid("after-only", in("bbb"), in("team-07"), model.ModeWarn),
		testForbid("unmatched", selector{RDS: "db", Namespaces: []string{"nowhere"}},
			selector{Workload: "nosuch"}, model.ModeWarn),
		testForbid("no-form", selector{}, selector{All: true}, model.ModeWarn),
		testForbid("no-pair", one("team-01"), one("team-01"), model.ModeWarn),
	},
		testHygiene("h-ns", model.CheckNamespaceWithoutPolicy),
		testHygiene("h-host", model.CheckHostNetworkPod),
		testHygiene("h-acl", model.CheckShadowedRule),
	)
}

// pinnedBundle instantiates the benchmark's templates (see benchBundle, which
// takes only a *testing.B) for the namespaces of w.
func pinnedBundle(t *testing.T, w pinnedWorld) model.Bundle {
	t.Helper()
	read := func(file string) string {
		data, err := os.ReadFile("testdata/bench/" + file) //nolint:gosec // the names are the constants below
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	manifests, expectations := read("namespace.yaml"), read("expectations.yaml")
	declaration := read("cluster.yaml")
	names := pinnedNames()
	bundle := testutil.NewBundle("lab").Profile(w.profile).Rules(pinnedRules())
	declared := []string{strings.NewReplacer("${ns}", "kube-system", "${stage}", "system").Replace(declaration)}
	for i, ns := range names {
		if !slices.Contains(w.teams, ns) {
			continue
		}
		stage := "dev"
		if i%2 == 1 {
			stage = "prod"
		}
		fill := strings.NewReplacer("${ns}", ns, "${next}", names[(i+1)%len(names)], "${stage}", stage)
		var docs []string
		for _, doc := range strings.Split(fill.Replace(manifests), "\n---\n") {
			if !slices.ContainsFunc(w.without[ns], func(name string) bool {
				return strings.Contains(doc, "metadata: {name: "+name+",")
			}) {
				docs = append(docs, doc)
			}
		}
		source := model.SourceID("bench/" + ns)
		s := testutil.Snapshot(t, model.ReadKey{Source: source}, "manifests.yaml",
			join(append(docs, w.extra[ns]...)...))
		expected := expectations
		if i%9 == 1 || ns == "bbb" || ns == "zzz" {
			expected += pinnedExpectations
		}
		s = testutil.Expectations(t, s, model.ExpectationsFileName, fill.Replace(expected))
		bundle.Git(s, ns)
		declared = append(declared, fill.Replace(declaration))
	}
	bundle.Git(testutil.Snapshot(t, model.ReadKey{Source: "bench/kube-system"}, "manifests.yaml",
		read("kube-system.yaml")), "kube-system")
	bundle.Cluster(testutil.Snapshot(t, model.ReadKey{Source: "cluster/bench"}, "namespaces.yaml",
		join(declared...)))
	return bundle.Build(t)
}

// pinnedCut are limits that cut single pairs by their port ranges and every
// pair from some source on by the evaluations.
func pinnedCut() model.Limits {
	l := roomy()
	l.PortRangesPerPair = 4
	l.Evaluations = 300_000
	return l
}

// pinnedFacts is what a scenario must hold to be worth pinning.
type pinnedFacts struct {
	compared, cut bool
}

// pinnedCheck fails t when a lacks what the scenario is meant to pin.
func pinnedCheck(t *testing.T, a testutil.Listed, f pinnedFacts) {
	t.Helper()
	pairs, cutPairs := 0, 0
	for i, x := range a.Paths {
		if i > 0 && x.Key.Source == a.Paths[i-1].Key.Source && x.Key.Destination == a.Paths[i-1].Key.Destination {
			continue
		}
		pairs++
		if slices.Contains(x.Reasons, model.ReasonAnalysisLimit) {
			cutPairs++
		}
	}
	t.Logf("%d endpoints, %d pairs, %d of them cut off", len(a.Endpoints), pairs, cutPairs)
	if len(a.Endpoints) < 250 || pairs <= 65536 {
		t.Errorf("%d endpoints and %d pairs: too few for more than one window", len(a.Endpoints), pairs)
	}
	if f.cut && (cutPairs == 0 || cutPairs == pairs) {
		t.Errorf("%d of %d pairs are cut off, want some", cutPairs, pairs)
	}
	seen := map[string]bool{}
	for _, x := range a.Findings {
		seen[fmt.Sprintf("%s %s new=%t", x.Kind, x.Status, x.New)] = true
		if x.Kind == model.FindingUnmatched && x.Origin.Locator != "" {
			seen["locator"] = true
		}
	}
	for _, p := range a.Problems {
		seen[string(p.Reason)] = true
		if p.Reason == model.ReasonAnalysisLimit {
			seen[p.Subject] = true
		}
	}
	expected := []string{
		"required violated new=true", "required unverifiable new=true", "forbidden violated new=true",
		"forbidden unverifiable new=true", "hygiene violated new=true", "unmatched unverifiable new=true",
		"locator", string(model.ReasonServicePortUnresolved),
	}
	if f.compared {
		expected = append(expected, "required violated new=false", "required unverifiable new=false",
			"forbidden violated new=false", "forbidden unverifiable new=false", "hygiene violated new=false",
			"unmatched unverifiable new=false")
	}
	if f.cut {
		expected = append(expected, "portRangesPerPair", "evaluations")
	}
	for _, want := range expected {
		if !seen[want] {
			t.Errorf("the result has no %q", want)
		}
	}
	if !f.compared {
		if a.Base != 0 || len(a.Changes) != 0 {
			t.Errorf("base %d and %d changes without a previous result", a.Base, len(a.Changes))
		}
		return
	}
	pinnedCheckChanges(t, a)
}

// pinnedCheckEndpoints wants endpoints that came, that went and that changed
// their classes between the two results.
func pinnedCheckEndpoints(t *testing.T, before, after testutil.Listed) {
	t.Helper()
	old := map[model.EndpointKey]string{}
	for _, e := range before.Endpoints {
		old[e.Key] = pinnedDigest(t, e.Classes)
	}
	came, changed := 0, 0
	for _, e := range after.Endpoints {
		classes, both := old[e.Key]
		if !both {
			came++
		} else if classes != pinnedDigest(t, e.Classes) {
			changed++
		}
	}
	if went := len(old) - (len(after.Endpoints) - came); came == 0 || went == 0 || changed == 0 {
		t.Errorf("%d endpoints came, %d went and %d changed classes, want each", came, went, changed)
	}
}

// pinnedCheckChanges wants every list of model.Change in use, and changes of
// sources that came and of sources that went first, in the middle and last.
func pinnedCheckChanges(t *testing.T, a testutil.Listed) {
	t.Helper()
	var workloads []model.EndpointKey
	after := map[model.EndpointKey]bool{}
	for _, e := range a.Endpoints {
		after[e.Key] = true
		if e.Kind == model.EndpointKindWorkload {
			workloads = append(workloads, e.Key)
		}
	}
	seen := map[string]bool{}
	for _, c := range a.Changes {
		for name, list := range testLists(c) {
			if len(list) > 0 {
				seen[name] = true
			}
		}
		source := c.Key.Source
		switch {
		case c.After == "" && !after[source] && source < workloads[0]:
			seen["a removed source sorting first"] = true
		case c.After == "" && !after[source] && source > workloads[len(workloads)-1]:
			seen["a removed source sorting last"] = true
		case c.After == "" && !after[source]:
			seen["a removed source in the middle"] = true
		case c.Before == "" && strings.Contains(string(source), "/bbb/"):
			seen["an added source"] = true
		}
	}
	for _, c := range []model.Change{{Opened: []model.ClassPair{{}}, Closed: []model.ClassPair{{}},
		PossiblyOpened: []model.ClassPair{{}}, PossiblyClosed: []model.ClassPair{{}},
		Undetermined: []model.ClassPair{{}}}} {
		for name := range testLists(c) {
			if !seen[name] {
				t.Errorf("no change lists %s pairs", name)
			}
		}
	}
	for _, want := range []string{"a removed source sorting first", "a removed source in the middle",
		"a removed source sorting last", "an added source"} {
		if !seen[want] {
			t.Errorf("no change of %s", want)
		}
	}
}

func TestPinnedResults(t *testing.T) {
	old, now := pinnedWorlds()
	oldBundle, nowBundle := pinnedBundle(t, old), pinnedBundle(t, now)
	previous := analyzeLimits(t, oldBundle, roomy())
	previous.ID = 7
	previous7 := previous.ToModel(t)

	scenarios := []struct {
		name   string
		limits model.Limits
		before *model.Analysis
		facts  pinnedFacts
	}{
		{"no previous result", roomy(), nil, pinnedFacts{}},
		{"compared", roomy(), &previous7, pinnedFacts{compared: true}},
		{"compared and cut off by limits", pinnedCut(), &previous7, pinnedFacts{compared: true, cut: true}},
	}
	recorded := map[string]pinned{}
	if !*updatePinned {
		data, err := os.ReadFile(pinnedFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &recorded); err != nil {
			t.Fatal(err)
		}
		if len(recorded) != len(scenarios) {
			t.Errorf("%d scenarios are recorded, %d are run", len(recorded), len(scenarios))
		}
	}

	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))
	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			b := nowBundle
			b.Before = s.before
			for _, procs := range []int{1, 8} {
				runtime.GOMAXPROCS(procs)
				// Not analyzeLimits: one validation per scenario is enough, both runs
				// having to match one record.
				res, err := try(t.Context(), t, newAnalyzerWith(t, adapters(), s.limits), b)
				if err != nil {
					t.Fatalf("Analyze: %v", err)
				}
				a := testutil.List(t, res)
				if procs == 1 {
					pinnedCheck(t, a, s.facts)
					if err := a.Validate(); err != nil {
						t.Fatalf("result does not validate: %v", err)
					}
					if s.before != nil {
						pinnedCheckEndpoints(t, testutil.List(t, *s.before), a)
					}
				}
				got := pin(t, a)
				if *updatePinned && procs == 1 {
					recorded[s.name] = got
				}
				pinnedCompare(t, procs, got, recorded[s.name])
			}
		})
	}

	if *updatePinned && !t.Failed() {
		data, err := json.MarshalIndent(recorded, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pinnedFile, append(data, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// pinnedCompare names each count and part of got that differs from the record.
func pinnedCompare(t *testing.T, procs int, got, want pinned) {
	t.Helper()
	for _, c := range []struct {
		name      string
		got, want int
	}{
		{"endpoints", got.Endpoints, want.Endpoints}, {"paths", got.Paths, want.Paths},
		{"changes", got.Changes, want.Changes}, {"findings", got.Findings, want.Findings},
		{"problems", got.Problems, want.Problems},
	} {
		if c.got != c.want {
			t.Errorf("GOMAXPROCS %d: %d %s, recorded %d", procs, c.got, c.name, c.want)
		}
	}
	for part, digest := range got.Digests {
		if digest != want.Digests[part] {
			t.Errorf("GOMAXPROCS %d: the %s differ from the recorded ones", procs, part)
		}
	}
}
