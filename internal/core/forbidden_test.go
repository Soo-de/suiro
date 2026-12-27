package core_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The expectations follow the frozen docs of model.ExpectationStatus,
// model.EndpointSelector and model.Finding, and the contract of A1-5c-1.

const (
	testWarn  = model.ModeWarn
	testBlock = model.ModeBlock
)

// testOpenEighty admits only TCP 80 into the server, so the paths from the
// client are tcp/0-79 and tcp/81-65535 (denied), tcp/80 (allowed) and udp
// (denied).
func testOpenEighty(t testing.TB) model.Bundle {
	t.Helper()
	return lab(t, clientServer(ingressPorts("default", "in", "server", "{port: 80}"))...)
}

// testPathReasons is the reasons of the path of the plain analysis covering a
// port; a rule's finding repeats them.
func testPathReasons(t testing.TB, b model.Bundle, source, destination model.EndpointKey, protocol model.Protocol,
	port uint16) []model.ReasonCode {
	t.Helper()
	r := at(t, analyze(t, b), source, destination, protocol, port).Reasons
	if len(r) == 0 {
		return nil
	}
	return r
}

func TestForbiddenFindingPerOpenPath(t *testing.T) {
	b := testOpenEighty(t)
	open := pathKey(client, server, model.ProtocolTCP, 80, 80)
	for name, tt := range map[string]struct {
		mode, want model.RuleMode
	}{"empty mode is written warn": {"", testWarn}, "warn": {testWarn, testWarn}, "block": {testBlock, testBlock}} {
		t.Run(name, func(t *testing.T) {
			a := testAnalyzeRules(t, b, testRules([]model.Expectation{
				testForbid("no-client-server", only(client), only(server), tt.mode)}))
			testWantFindings(t, a, testForbiddenFinding("no-client-server", tt.want, model.Violated, nil, open))
		})
	}
	t.Run("a satisfied rule has no finding", func(t *testing.T) {
		a := testAnalyzeRules(t, b, testRules([]model.Expectation{
			testForbid("f", only(client), only(server), "", tcpPorts(81, 90))}))
		testWantFindings(t, a)
	})
	t.Run("only the open one of several paths of a pair", func(t *testing.T) {
		a := testAnalyzeRules(t, b, testRules([]model.Expectation{
			testForbid("f", only(client), only(server), "", tcpPorts(0, 100))}))
		testWantFindings(t, a, testForbiddenFinding("f", testWarn, model.Violated, nil, open))
	})
	t.Run("the other direction is judged on its own", func(t *testing.T) {
		a := testAnalyzeRules(t, b, testRules([]model.Expectation{
			testForbid("f", only(server), only(client), "")}))
		testWantFindings(t, a,
			testForbiddenFinding("f", testWarn, model.Violated, nil, pathKey(server, client, model.ProtocolTCP, 0, 65535)),
			testForbiddenFinding("f", testWarn, model.Violated, nil, pathKey(server, client, model.ProtocolUDP, 0, 65535)))
	})
	t.Run("rules are independent", func(t *testing.T) {
		a := testAnalyzeRules(t, b, testRules([]model.Expectation{
			testForbid("one", only(client), only(server), testBlock, tcpPorts(80, 80)),
			testForbid("two", only(client), only(server), "", tcpPorts(81, 81)),
		}))
		testWantFindings(t, a, testForbiddenFinding("one", testBlock, model.Violated, nil, open))
	})
	t.Run("several forms of one side are a union", func(t *testing.T) {
		a := testAnalyzeRules(t, b, testRules([]model.Expectation{
			testForbid("f", selector{Internet: true, Endpoints: []model.EndpointKey{client}}, only(server), "",
				tcpPorts(80, 80))}))
		testWantFindings(t, a,
			testForbiddenFinding("f", testWarn, model.Violated, nil, open),
			testForbiddenFinding("f", testWarn, model.Violated, nil,
				pathKey(model.EndpointInternet, server, model.ProtocolTCP, 80, 80)))
	})
	t.Run("All to All leaves the blocked pairs out", func(t *testing.T) {
		a := testAnalyzeRules(t, closed(t), testRules([]model.Expectation{
			testForbid("f", selector{All: true}, selector{All: true}, "")}))
		testWantFindings(t, a)
	})
}

func TestForbiddenPorts(t *testing.T) {
	b := lab(t, clientServer()...)
	tcp := pathKey(client, server, model.ProtocolTCP, 0, 65535)
	udp := pathKey(client, server, model.ProtocolUDP, 0, 65535)
	udp53 := model.PortRange{Protocol: model.ProtocolUDP, From: 53, To: 53}
	rule := func(ports ...model.PortRange) model.RuleSet {
		return testRules([]model.Expectation{testForbid("f", only(client), only(server), "", ports...)})
	}
	for name, tt := range map[string]struct {
		ports []model.PortRange
		want  []model.PathKey
	}{
		"the subject keeps the paths whole range": {[]model.PortRange{tcpPorts(5432, 5432)}, []model.PathKey{tcp}},
		"a range inside":                  {[]model.PortRange{tcpPorts(100, 200)}, []model.PathKey{tcp}},
		"udp only":                        {[]model.PortRange{udp53}, []model.PathKey{udp}},
		"protocol all covers tcp and udp": {[]model.PortRange{model.AllPorts()}, []model.PathKey{tcp, udp}},
		"all ports of tcp":                {[]model.PortRange{tcpPorts(0, 65535)}, []model.PathKey{tcp}},
		"the top port":                    {[]model.PortRange{tcpPorts(65535, 65535)}, []model.PathKey{tcp}},
		"port zero":                       {[]model.PortRange{tcpPorts(0, 0)}, []model.PathKey{tcp}},
		"tcp and udp ranges":              {[]model.PortRange{tcpPorts(80, 80), udp53}, []model.PathKey{tcp, udp}},
		"overlapping ranges do not repeat": {
			[]model.PortRange{tcpPorts(80, 90), tcpPorts(85, 95), tcpPorts(80, 90)}, []model.PathKey{tcp}},
		"all beside tcp does not repeat": {[]model.PortRange{model.AllPorts(), tcpPorts(80, 80)}, []model.PathKey{tcp, udp}},
	} {
		t.Run(name, func(t *testing.T) {
			var expected []model.Finding
			for _, k := range tt.want {
				expected = append(expected, testForbiddenFinding("f", testWarn, model.Violated, nil, k))
			}
			testWantFindings(t, testAnalyzeRules(t, b, rule(tt.ports...)), expected...)
		})
	}
	t.Run("a path outside the ports is left alone", func(t *testing.T) {
		tcpOnly := lab(t, clientServer(ingressPorts("default", "in", "server", "{protocol: TCP}"))...)
		testWantFindings(t, testAnalyzeRules(t, tcpOnly, rule(udp53)))
	})
	t.Run("a split path is named by its own range", func(t *testing.T) {
		a := testAnalyzeRules(t, testOpenEighty(t), rule(tcpPorts(70, 85)))
		testWantFindings(t, a, testForbiddenFinding("f", testWarn, model.Violated, nil,
			pathKey(client, server, model.ProtocolTCP, 80, 80)))
	})
}

func TestForbiddenStatusFromThePath(t *testing.T) {
	rule := func(sources, destinations selector, ports ...model.PortRange) model.RuleSet {
		return testRules([]model.Expectation{testForbid("f", sources, destinations, testBlock, ports...)})
	}
	t.Run("placement dependent is violated", func(t *testing.T) {
		b := lab(t, clientServer(egressTo("out", "{cidr: 10.0.0.0/24}"))...)
		k := pathKey(client, model.EndpointExternalPrivate, model.ProtocolTCP, 0, 65535)
		if p := at(t, analyze(t, b), client, model.EndpointExternalPrivate, model.ProtocolTCP, 80); p.Verdict != model.PlacementDependent {
			t.Fatalf("path %+v, want placement-dependent", p)
		}
		a := testAnalyzeRules(t, b, rule(only(client), only(model.EndpointExternalPrivate), tcpPorts(80, 80)))
		testWantFindings(t, a, testForbiddenFinding("f", testBlock, model.Violated, nil, k))
	})
	t.Run("unknown without a pass is unverifiable with the path's reasons", func(t *testing.T) {
		lone := podKey("default", "lone")
		b := lab(t, barePod("default", "lone"), `apiVersion: v1
kind: Service
metadata: {name: public, namespace: default}
spec: {type: LoadBalancer, selector: {app: lone}, ports: [{port: 80}]}`,
			ingressFrom("default", "in", "lone", "{ipBlock: {cidr: 8.8.8.0/24}}"))
		plain := at(t, analyze(t, b), model.EndpointInternet, lone, model.ProtocolTCP, 80)
		if !strings.Contains(plain.Outcomes, "B") || !strings.Contains(plain.Outcomes, "U") || strings.Contains(plain.Outcomes, "P") {
			t.Fatalf("path %+v, want a blocked and an undetermined class pair and no pass", plain)
		}
		a := testAnalyzeRules(t, b, rule(internetOnly, only(lone), tcpPorts(80, 80)))
		testWantFindings(t, a, testForbiddenFinding("f", testBlock, model.Unverifiable, plain.Reasons, plain.Key))
	})
	t.Run("standalone pod is unverifiable", func(t *testing.T) {
		lone := podKey("default", "lone")
		b := lab(t, clientServer(barePod("default", "lone"))...)
		reasons := testPathReasons(t, b, client, lone, model.ProtocolTCP, 80)
		if !slices.Contains(reasons, model.ReasonStandalonePod) {
			t.Fatalf("reasons %v, want standalone-pod", reasons)
		}
		a := testAnalyzeRules(t, b, rule(only(client), only(lone), tcpPorts(80, 80)))
		testWantFindings(t, a, testForbiddenFinding("f", testBlock, model.Unverifiable, reasons,
			pathKey(client, lone, model.ProtocolTCP, 0, 65535)))
	})
	t.Run("an input-level reason makes it unverifiable with that reason", func(t *testing.T) {
		b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
			Git(snap(t, appSource, clientServer()...), "default").
			Problem(model.Problem{Reason: model.ReasonRenderFailed, Subject: string(appSource)}).Build(t)
		a := testAnalyzeRules(t, b, rule(only(client), only(server), tcpPorts(80, 80)))
		testWantFindings(t, a, testForbiddenFinding("f", testBlock, model.Unverifiable,
			[]model.ReasonCode{model.ReasonRenderFailed}, pathKey(client, server, model.ProtocolTCP, 0, 65535)))
	})
	t.Run("an input-level reason beats a blocking policy", func(t *testing.T) {
		b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
			Git(snap(t, appSource, clientServer(denyIngress("default"))...), "default").
			Problem(model.Problem{Reason: model.ReasonRenderFailed, Subject: string(appSource)}).Build(t)
		a := testAnalyzeRules(t, b, rule(only(client), only(server), tcpPorts(80, 80)))
		testWantFindings(t, a, testForbiddenFinding("f", testBlock, model.Unverifiable,
			[]model.ReasonCode{model.ReasonRenderFailed}, pathKey(client, server, model.ProtocolTCP, 0, 65535)))
	})
	t.Run("a pair cut by a limit is unverifiable", func(t *testing.T) {
		b := lab(t, clientServer()...)
		a := analyzeLimits(t, testWithRules(b, rule(only(client), only(server), tcpPorts(80, 80))),
			limited(func(l *model.Limits) { l.Evaluations = 1 }))
		testWantFindings(t, a, testForbiddenFinding("f", testBlock, model.Unverifiable,
			[]model.ReasonCode{model.ReasonAnalysisLimit}, pathKey(client, server, model.ProtocolTCP, 0, 65535)))
	})
}

func TestForbiddenFormsThatPickNothing(t *testing.T) {
	b := testOpenEighty(t)
	open := pathKey(client, server, model.ProtocolTCP, 80, 80)
	gone := dep("default", "gone")
	for name, tt := range map[string]struct {
		form    selector
		locator string
	}{
		"rds":                 {selector{RDS: "orders-db"}, "rds"},
		"arn":                 {selector{ARN: "arn:aws:rds:eu-central-1:000000000000:db:orders-db"}, "arn"},
		"tags":                {selector{Tags: map[string]string{"team": "x"}}, "tags"},
		"resource kind":       {selector{ResourceKinds: []model.ResourceKind{model.ResourceDatabase}}, "resourceKinds[0]"},
		"workload":            {selector{Workload: "web"}, "workload"},
		"self":                {selector{Self: true}, "self"},
		"missing endpoint":    {only(gone), "endpoints[0]"},
		"unknown application": {selector{Application: "team/gone"}, "application"},
	} {
		t.Run("sources "+name+" beside a picking form", func(t *testing.T) {
			form := tt.form
			form.Endpoints = append(slices.Clone(form.Endpoints), client)
			a := testAnalyzeRules(t, b, testRules([]model.Expectation{
				testForbid("f", form, only(server), testBlock, tcpPorts(80, 80))}))
			testWantFindings(t, a,
				testForbiddenFinding("f", testBlock, model.Violated, nil, open),
				testUnmatchedFinding("f", testBlock, "sources."+tt.locator))
		})
		t.Run("destinations "+name+" beside a picking form", func(t *testing.T) {
			form := tt.form
			form.Endpoints = append(slices.Clone(form.Endpoints), server)
			a := testAnalyzeRules(t, b, testRules([]model.Expectation{
				testForbid("f", only(client), form, "", tcpPorts(80, 80))}))
			testWantFindings(t, a,
				testForbiddenFinding("f", testWarn, model.Violated, nil, open),
				testUnmatchedFinding("f", testWarn, "destinations."+tt.locator))
		})
		t.Run("sources "+name+" alone", func(t *testing.T) {
			a := testAnalyzeRules(t, b, testRules([]model.Expectation{
				testForbid("f", tt.form, selector{All: true}, testBlock)}))
			testWantFindings(t, a, testUnmatchedFinding("f", testBlock, "sources."+tt.locator))
		})
		t.Run("destinations "+name+" alone", func(t *testing.T) {
			a := testAnalyzeRules(t, b, testRules([]model.Expectation{
				testForbid("f", selector{All: true}, tt.form, "")}))
			testWantFindings(t, a, testUnmatchedFinding("f", testWarn, "destinations."+tt.locator))
		})
	}
	t.Run("both sides pick nothing", func(t *testing.T) {
		a := testAnalyzeRules(t, b, testRules([]model.Expectation{
			testForbid("f", selector{RDS: "x"}, selector{RDS: "y"}, "")}))
		testWantFindings(t, a,
			testUnmatchedFinding("f", testWarn, "destinations.rds"),
			testUnmatchedFinding("f", testWarn, "sources.rds"))
	})
	t.Run("a stale form never hides a violation", func(t *testing.T) {
		a := testAnalyzeRules(t, b, testRules([]model.Expectation{
			testForbid("f", selector{Endpoints: []model.EndpointKey{client}, RDS: "x", Application: "team/gone"},
				only(server), "", tcpPorts(80, 80))}))
		testWantFindings(t, a,
			testForbiddenFinding("f", testWarn, model.Violated, nil, open),
			testUnmatchedFinding("f", testWarn, "sources.application"),
			testUnmatchedFinding("f", testWarn, "sources.rds"))
	})
}

func TestForbiddenNoPairLeft(t *testing.T) {
	b := testOpenEighty(t)
	for name, e := range map[string]model.Expectation{
		"one workload to itself":  testForbid("f", only(client), only(client), testBlock),
		"a link-local source":     testForbid("f", only(model.EndpointLinkLocal), only(server), testBlock),
		"between networks":        testForbid("f", internetOnly, only(model.EndpointExternalPrivate), ""),
		"internet to itself":      testForbid("f", internetOnly, internetOnly, testBlock),
		"a link-local to itself":  testForbid("f", only(model.EndpointLinkLocal), only(model.EndpointLinkLocal), ""),
		"a source set to itself":  testForbid("f", only(client), only(client), ""),
		"link-local and internet": testForbid("f", only(model.EndpointLinkLocal), internetOnly, testBlock),
	} {
		t.Run(name, func(t *testing.T) {
			mode := e.Mode
			if mode == "" {
				mode = testWarn
			}
			a := testAnalyzeRules(t, b, testRules([]model.Expectation{e}))
			testWantFindings(t, a, testUnmatchedFinding("f", mode, ""))
		})
	}
}

func TestForbiddenServiceDestination(t *testing.T) {
	from, to := only(client), selector{Service: "default/group"}
	backendA, backendB := dep("default", "a"), dep("default", "b")
	rule := func(mode model.RuleMode, ports ...model.PortRange) model.RuleSet {
		return testRules([]model.Expectation{testForbid("f", from, to, mode, ports...)})
	}
	t.Run("every backend on its own target port", func(t *testing.T) {
		a := testAnalyzeRules(t, group(t), rule("", tcpPorts(80, 80)))
		testWantFindings(t, a,
			testForbiddenFinding("f", testWarn, model.Violated, nil, pathKey(client, backendA, model.ProtocolTCP, 0, 65535)),
			testForbiddenFinding("f", testWarn, model.Violated, nil, pathKey(client, backendB, model.ProtocolTCP, 0, 65535)))
		if p := problems(a, model.ReasonServicePortUnresolved); len(p) != 0 {
			t.Errorf("problems %+v", p)
		}
	})
	t.Run("only the backend whose target port is open", func(t *testing.T) {
		a := testAnalyzeRules(t, group(t, groupIngress("{port: 8080}")), rule(testBlock, tcpPorts(80, 80)))
		testWantFindings(t, a, testForbiddenFinding("f", testBlock, model.Violated, nil,
			pathKey(client, backendA, model.ProtocolTCP, 8080, 8080)))
	})
	t.Run("a port the service lacks", func(t *testing.T) {
		a := testAnalyzeRules(t, group(t), rule(testBlock, tcpPorts(81, 81)))
		unmatched := testUnmatchedFinding("f", testBlock, "destinations.service")
		unmatched.Reasons = []model.ReasonCode{model.ReasonServicePortUnresolved}
		testWantFindings(t, a, unmatched)
		p := problems(a, model.ReasonServicePortUnresolved)
		if len(p) != 1 || p[0].Subject != "f" {
			t.Fatalf("problems %+v, want one with the rule ID as its subject", p)
		}
		if p[0].Origin == nil || *p[0].Origin != wantRuleOrigin {
			t.Errorf("problem origin %+v, want the rule's", p[0].Origin)
		}
		if a.Status != model.AnalysisDone {
			t.Errorf("status %s, want done", a.Status)
		}
	})
	t.Run("a mapped and a missing port", func(t *testing.T) {
		a := testAnalyzeRules(t, group(t), rule("", tcpPorts(80, 80), tcpPorts(81, 81)))
		unmatched := testUnmatchedFinding("f", testWarn, "destinations.service")
		unmatched.Reasons = []model.ReasonCode{model.ReasonServicePortUnresolved}
		testWantFindings(t, a,
			testForbiddenFinding("f", testWarn, model.Violated, nil, pathKey(client, backendA, model.ProtocolTCP, 0, 65535)),
			testForbiddenFinding("f", testWarn, model.Violated, nil, pathKey(client, backendB, model.ProtocolTCP, 0, 65535)),
			unmatched)
		if p := problems(a, model.ReasonServicePortUnresolved); len(p) != 1 {
			t.Errorf("problems %+v, want one per rule", p)
		}
	})
	t.Run("a service that does not exist", func(t *testing.T) {
		a := testAnalyzeRules(t, group(t), testRules([]model.Expectation{
			testForbid("f", from, selector{Service: "default/gone"}, "", tcpPorts(80, 80))}))
		testWantFindings(t, a, testUnmatchedFinding("f", testWarn, "destinations.service"))
	})
}

// testWithoutFindings drops what rules may add: the findings and the one
// problem of an unresolved Service port.
func testWithoutFindings(a testutil.Listed) testutil.Listed {
	a.Findings = nil
	a.RuleSetVersion = 0 // echoes Bundle.Rules.Version
	a.Problems = slices.DeleteFunc(slices.Clone(a.Problems), func(p model.Problem) bool {
		return p.Reason == model.ReasonServicePortUnresolved
	})
	if len(a.Problems) == 0 {
		a.Problems = nil
	}
	return a
}

func TestRulesNeverChangeAnythingButFindings(t *testing.T) {
	b := group(t, groupIngress("{port: 8080}"), hostDeploy("default", "agent"), barePod("default", "lone"))
	rules := testRules([]model.Expectation{
		testForbid("all", selector{All: true}, selector{All: true}, testBlock),
		testForbid("svc", only(client), selector{Service: "default/group"}, "", tcpPorts(80, 80), tcpPorts(81, 81)),
		testForbid("stale", selector{RDS: "x"}, selector{All: true}, ""),
	}, testHygiene("h1", model.CheckHostNetworkPod), testHygiene("h2", model.CheckNamespaceWithoutPolicy),
		testHygiene("h3", model.CheckShadowedRule))
	plain := analyze(t, b)
	with := testAnalyzeRules(t, b, rules)
	if len(with.Findings) == 0 {
		t.Fatal("no findings")
	}
	if got, want := testWithoutFindings(with), testWithoutFindings(plain); !reflect.DeepEqual(got, want) {
		t.Errorf("rules changed more than findings:\n%+v\n%+v", got, want)
	}
	for _, p := range plain.Paths {
		testExplainAgrees(t, testWithRules(b, rules), b, p.Key)
	}
}

func TestRulesDeterministicAndLeaveTheBundleAlone(t *testing.T) {
	previous := runtime.GOMAXPROCS(0)
	defer runtime.GOMAXPROCS(previous)
	build := func() model.Bundle {
		return testWithRules(group(t, groupIngress("{port: 8080}"), hostDeploy("default", "agent")), testRules(
			[]model.Expectation{
				testForbid("all", selector{All: true}, selector{All: true}, testBlock),
				testForbid("svc", only(client), selector{Service: "default/group"}, "", tcpPorts(80, 81)),
			}, testHygiene("h1", model.CheckHostNetworkPod), testHygiene("h2", model.CheckNamespaceWithoutPolicy)))
	}
	b, untouched := build(), build()
	var first []byte
	for run, procs := range []int{1, 8, 1, 8, 8} {
		runtime.GOMAXPROCS(procs)
		got, err := json.Marshal(analyze(t, b))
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
}

func TestForbiddenFindingsAreInCanonicalOrder(t *testing.T) {
	// Allowed ports 80 and 10000-65535 leave two open paths whose numeric
	// order is the reverse of their order as strings.
	b := lab(t, clientServer(ingressPorts("default", "in", "server", "{port: 80}, {port: 10000, endPort: 65535}"))...)
	low := pathKey(client, server, model.ProtocolTCP, 80, 80)
	high := pathKey(client, server, model.ProtocolTCP, 10000, 65535)
	subjects := func(a testutil.Listed) []string {
		var out []string
		for _, f := range a.Findings {
			out = append(out, f.Rule+" "+f.Subject+" "+f.Origin.Locator)
		}
		return out
	}

	for name, tt := range map[string]struct {
		rules []model.Expectation
		want  []string
	}{
		"by rule": {
			[]model.Expectation{
				testForbid("b-rule", only(client), only(server), "", tcpPorts(80, 80)),
				testForbid("a-rule", only(client), only(server), "", tcpPorts(80, 80)),
			},
			[]string{"a-rule " + low.String() + " ", "b-rule " + low.String() + " "},
		},
		"by subject as a string": {
			[]model.Expectation{testForbid("f", only(client), only(server), "", tcpPorts(0, 65535))},
			[]string{"f " + high.String() + " ", "f " + low.String() + " "},
		},
		"by rule before subject": {
			[]model.Expectation{
				testForbid("z", only(client), only(server), "", tcpPorts(0, 65535)),
				testForbid("a", only(client), only(server), "", tcpPorts(0, 65535)),
			},
			[]string{"a " + high.String() + " ", "a " + low.String() + " ",
				"z " + high.String() + " ", "z " + low.String() + " "},
		},
		"by locator": {
			[]model.Expectation{testForbid("f", selector{RDS: "x"}, selector{RDS: "y"}, "")},
			[]string{"f f destinations.rds", "f f sources.rds"},
		},
		"a rule ID against a path as strings": {
			[]model.Expectation{testForbid("rule",
				selector{Endpoints: []model.EndpointKey{client, dep("default", "gone")}},
				only(server), "", tcpPorts(80, 80))},
			[]string{"rule " + low.String() + " ", "rule rule sources.endpoints[1]"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := subjects(testAnalyzeRules(t, b, testRules(tt.rules)))
			if !slices.Equal(got, tt.want) {
				t.Errorf("findings %q, want %q", got, tt.want)
			}
		})
	}
}

func TestForbiddenSideWithNoForm(t *testing.T) {
	b := testOpenEighty(t)
	for name, tt := range map[string]struct{ sources, destinations selector }{
		"empty sources":                   {selector{}, only(server)},
		"labels without namespaces":       {selector{Labels: labels("app", "client")}, only(server)},
		"empty destinations":              {only(client), selector{}},
		"destination labels no namespace": {only(client), selector{Labels: labels("app", "server")}},
	} {
		t.Run(name, func(t *testing.T) {
			a := testAnalyzeRules(t, b, testRules([]model.Expectation{
				testForbid("f", tt.sources, tt.destinations, testBlock, tcpPorts(80, 80))}))
			testWantFindings(t, a, testUnmatchedFinding("f", testBlock, ""))
		})
	}
}

func TestForbiddenServiceNextToAnotherForm(t *testing.T) {
	backendA := dep("default", "a")
	both := func(other selector) selector {
		other.Service = "default/group"
		return other
	}
	t.Run("a port the service lacks", func(t *testing.T) {
		a := testAnalyzeRules(t, group(t), testRules([]model.Expectation{
			testForbid("f", only(client), both(only(backendA)), "", tcpPorts(81, 81))}))
		testWantFindings(t, a,
			testUnmatchedFinding("f", testWarn, "destinations.service"),
			testForbiddenFinding("f", testWarn, model.Violated, nil, pathKey(client, backendA, model.ProtocolTCP, 0, 65535)))
		if p := problems(a, model.ReasonServicePortUnresolved); len(p) != 0 {
			t.Errorf("problems %+v, want none", p)
		}
		for _, f := range a.Findings {
			if f.Kind == model.FindingUnmatched && len(f.Reasons) != 0 {
				t.Errorf("unmatched %+v, want no reasons", f)
			}
		}
	})
	t.Run("the rule's port applies as a plain port", func(t *testing.T) {
		a := testAnalyzeRules(t, group(t, groupIngress("{port: 8080}")), testRules([]model.Expectation{
			testForbid("f", only(client), both(only(backendA)), testBlock, tcpPorts(80, 80))}))
		testWantFindings(t, a, testUnmatchedFinding("f", testBlock, "destinations.service"))
	})
	t.Run("the other form picks a non-backend", func(t *testing.T) {
		b := group(t, deploy("default", "server", "", ""))
		a := testAnalyzeRules(t, b, testRules([]model.Expectation{
			testForbid("f", only(client), both(only(server)), "", tcpPorts(80, 80))}))
		testWantFindings(t, a,
			testUnmatchedFinding("f", testWarn, "destinations.service"),
			testForbiddenFinding("f", testWarn, model.Violated, nil, pathKey(client, server, model.ProtocolTCP, 0, 65535)))
		if p := problems(a, model.ReasonServicePortUnresolved); len(p) != 0 {
			t.Errorf("problems %+v, want none", p)
		}
	})
}

func TestForbiddenPassingPairOnAnUnknownPath(t *testing.T) {
	p := testutil.LabProfile()
	p.NetworkPolicyEnforcement = model.ToggleUnknown
	b := app(t, p, clientServer(egressTo("out", "{cidr: 10.0.0.0/24}"))...)
	plain := at(t, analyze(t, b), client, model.EndpointExternalPrivate, model.ProtocolTCP, 80)
	if plain.Verdict != model.Unknown || !strings.Contains(plain.Outcomes, "P") {
		t.Fatalf("path %+v, want unknown with a passing class pair", plain)
	}
	a := testAnalyzeRules(t, b, testRules([]model.Expectation{
		testForbid("f", only(client), only(model.EndpointExternalPrivate), testBlock, tcpPorts(80, 80))}))
	testWantFindings(t, a, testForbiddenFinding("f", testBlock, model.Violated, nil, plain.Key))
}

func TestForbiddenKindOrderOfEqualRuleAndSubject(t *testing.T) {
	b := testOpenEighty(t)
	t.Run("a violated required expectation and an unmatched rule", func(t *testing.T) {
		e := required(only(client), only(server), tcpPorts(81, 81))
		e.ID = "f"
		rules := testRules([]model.Expectation{testForbid("f", selector{RDS: "x"}, selector{All: true}, "")})
		a := withExpectations(t, testWithRules(b, rules), roomy(), e)
		var got []string
		for _, f := range a.Findings {
			got = append(got, f.Rule+"|"+f.Subject+"|"+string(f.Kind))
		}
		if want := []string{"f|f|required", "f|f|unmatched"}; !slices.Equal(got, want) {
			t.Errorf("findings %q, want %q", got, want)
		}
	})
	t.Run("an unmatched required expectation and an unmatched rule order by locator", func(t *testing.T) {
		e := required(selector{RDS: "y"}, only(server))
		e.ID = "f"
		rules := testRules([]model.Expectation{testForbid("f", only(client), selector{RDS: "x"}, "")})
		a := withExpectations(t, testWithRules(b, rules), roomy(), e)
		var got []string
		for _, f := range a.Findings {
			got = append(got, f.Origin.Locator)
		}
		if want := []string{"destinations.rds", "sources.rds"}; !slices.Equal(got, want) {
			t.Errorf("locators %q, want %q", got, want)
		}
	})
}

func TestForbiddenSubjectsSortAsBytes(t *testing.T) {
	b := testOpenEighty(t)
	open := pathKey(client, server, model.ProtocolTCP, 80, 80)
	a := testAnalyzeRules(t, b, testRules([]model.Expectation{
		testForbid("Z", selector{Endpoints: []model.EndpointKey{client}, RDS: "x"}, only(server), "", tcpPorts(80, 80))}))
	var got []string
	for _, f := range a.Findings {
		got = append(got, f.Subject)
	}
	if want := []string{"Z", open.String()}; !slices.Equal(got, want) {
		t.Errorf("subjects %q, want %q (bytes, not case-folded)", got, want)
	}
}

func TestForbiddenProblemSubjectIsTheRuleID(t *testing.T) {
	e := testForbid("rule-id", only(client), selector{Service: "default/group"}, "", tcpPorts(81, 81))
	e.Name = "A readable name"
	a := testAnalyzeRules(t, group(t), testRules([]model.Expectation{e}))
	p := problems(a, model.ReasonServicePortUnresolved)
	if len(p) != 1 || p[0].Subject != "rule-id" {
		t.Errorf("problems %+v, want one with the rule ID as its subject", p)
	}
}

func TestForbiddenNoPairBesideAStaleForm(t *testing.T) {
	b := testOpenEighty(t)
	gone := dep("default", "gone")
	a := testAnalyzeRules(t, b, testRules([]model.Expectation{
		testForbid("f", only(client, gone), only(client), testBlock)}))
	testWantFindings(t, a,
		testUnmatchedFinding("f", testBlock, ""),
		testUnmatchedFinding("f", testBlock, "sources.endpoints[1]"))
}
