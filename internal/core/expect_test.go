package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The expected findings follow the frozen docs of model.ExpectationStatus,
// model.EndpointSelector and model.Finding. Most expectations are put into the
// fragment directly, since the expectations file rejects the forms that only
// forbidden rules write.

const expectationsOf = appSource + "#e"

var expectationOrigin = model.Origin{Source: appSource, File: model.ExpectationsFileName, Line: 4}

// required is a required expectation of appSource over TCP 80 that takes both
// ends with "all".
func required(sources, destinations model.EndpointSelector, ports ...model.PortRange) model.Expectation {
	if len(ports) == 0 {
		ports = []model.PortRange{tcpPorts(80, 80)}
	}
	return model.Expectation{
		ID: string(expectationsOf), Kind: model.ExpectRequired, Name: "e",
		Sources: sources, Destinations: destinations, Ports: ports,
		SourceQuantifier: model.QuantifyAll, DestinationQuantifier: model.QuantifyAll,
		Mode: model.ModeWarn, Origin: expectationOrigin,
	}
}

func tcpPorts(from, to uint16) model.PortRange {
	return model.PortRange{Protocol: model.ProtocolTCP, From: from, To: to}
}

type selector = model.EndpointSelector

func only(keys ...model.EndpointKey) selector { return selector{Endpoints: keys} }

var internetOnly = selector{Internet: true}

// withExpectations analyzes b with the expectations added to the fragment of
// the source each one's origin names.
func withExpectations(t testing.TB, b model.Bundle, limits model.Limits,
	expectations ...model.Expectation) model.Analysis {
	t.Helper()
	adapter := fakeAdapter{change: func(f *model.Fragment) {
		for _, e := range expectations {
			if e.Origin.Source == f.Source {
				f.Expectations = append(f.Expectations, e)
			}
		}
	}}
	an := newAnalyzerWith(t, []core.Adapter{adapter, k8s.NewCluster()}, limits)
	a, err := try(context.Background(), t, an, b)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if err := a.Validate(); err != nil {
		t.Fatalf("result does not validate: %v", err)
	}
	return a
}

// findings returns the findings with empty lists written as nil.
func findings(a model.Analysis) []model.Finding {
	var out []model.Finding
	for _, f := range a.Findings {
		if len(f.Paths) == 0 {
			f.Paths = nil
		}
		if len(f.Reasons) == 0 {
			f.Reasons = nil
		}
		out = append(out, f)
	}
	return out
}

// finding is the finding of the required expectation "e".
func finding(status model.ExpectationStatus, reasons []model.ReasonCode, paths ...model.PathKey) model.Finding {
	return model.Finding{
		Kind: model.FindingRequired, Rule: string(expectationsOf), Subject: string(expectationsOf),
		Status: status, New: true, Mode: model.ModeWarn, Paths: paths, Reasons: reasons,
		Origin: expectationOrigin,
	}
}

// unmatched is the finding of an expectation with a form, named by locator,
// that picks nothing, or with no pair left when locator is "".
func unmatched(locator string) model.Finding {
	origin := expectationOrigin
	if locator != "" {
		origin.Locator = locator
	}
	return model.Finding{
		Kind: model.FindingUnmatched, Rule: string(expectationsOf), Subject: string(expectationsOf),
		Status: model.Unverifiable, New: true, Mode: model.ModeWarn, Origin: origin,
	}
}

// wantFindings checks the findings of a, comparing the paths of each as a
// set that must not repeat a key.
func wantFindings(t testing.TB, a model.Analysis, expected ...model.Finding) {
	t.Helper()
	got := findings(a)
	normalize := func(list []model.Finding) []model.Finding {
		var out []model.Finding
		for _, f := range list {
			if f.Paths != nil {
				paths := make([]string, len(f.Paths))
				for i, k := range f.Paths {
					paths[i] = k.String()
				}
				slices.Sort(paths)
				f.Paths = nil
				for _, s := range paths {
					k, err := model.ParsePathKey(s)
					if err != nil {
						t.Fatal(err)
					}
					f.Paths = append(f.Paths, k)
				}
			}
			out = append(out, f)
		}
		return out
	}
	if g, w := normalize(got), normalize(expected); !reflect.DeepEqual(g, w) {
		t.Errorf("findings:\n got %+v\nwant %+v", g, w)
	}
	for _, f := range got {
		for i := 1; i < len(f.Paths); i++ {
			if f.Paths[i-1] == f.Paths[i] {
				t.Errorf("path %s is listed twice", f.Paths[i])
			}
		}
	}
}

var (
	web         = dep("default", "web")
	api         = dep("default", "api")
	dupDeploy   = dep("default", "dup")
	dupSet      = model.EndpointKey(model.NewObjectKey(model.ObjectKind("k8s:apps/StatefulSet"), "default", "dup"))
	batch       = dep("jobs", "batch")
	guest       = dep("default", "guest")
	otherAPI    = dep("other", "api")
	ownAll      = []model.EndpointKey{web, api, dupDeploy, dupSet, batch}
	allWorkload = []model.EndpointKey{web, api, dupDeploy, dupSet, batch, guest, otherAPI}
)

// closed is three sources in which no workload may send or receive anything,
// so the paths of a finding show every pair that was judged. appSource and
// team/guest are registered on "default", team/other on "other".
func closed(t testing.TB) model.Bundle {
	t.Helper()
	statefulSet := `apiVersion: apps/v1
kind: StatefulSet
metadata: {name: dup, namespace: default}
spec: {template: {metadata: {labels: {app: dup-set}}, spec: {containers: [{name: app}]}}}`
	var own []string
	own = append(own,
		deploy("default", "web", "", ""), deploy("default", "api", "", ""), deploy("default", "dup", "", ""),
		statefulSet, deploy("jobs", "batch", "", ""),
		service("default", "api", "api", "{port: 80, targetPort: 8080}"),
		service("default", "empty", "nobody", "{port: 80}"),
	)
	for _, ns := range []string{"default", "jobs", "other"} {
		own = append(own, denyIngress(ns), denyEgress(ns))
	}
	return testutil.NewBundle("lab").Profile(testutil.LabProfile()).
		Git(snap(t, appSource, own...), "default").
		Git(snap(t, "team/guest", deploy("default", "guest", "", "")), "default").
		Git(snap(t, "team/other", deploy("other", "api", "", ""),
			service("other", "api", "api", "{port: 80, targetPort: 8080}")), "other").
		Build(t)
}

// blockedPairs is the TCP path of every computed pair of the two lists, under
// closed.
func blockedPairs(sources, destinations []model.EndpointKey) []model.PathKey {
	workload := func(k model.EndpointKey) bool { return strings.HasPrefix(string(k), "k8s:") }
	var out []model.PathKey
	for _, s := range sources {
		for _, d := range destinations {
			if s != d && s != model.EndpointLinkLocal && (workload(s) || workload(d)) {
				out = append(out, pathKey(s, d, model.ProtocolTCP, 0, 65535))
			}
		}
	}
	return out
}

func labels(key, value string) *model.LabelSelector {
	return &model.LabelSelector{MatchLabels: map[string]string{key: value}}
}

func TestExpectationForms(t *testing.T) {
	b := closed(t)
	keys := func(k ...model.EndpointKey) []model.EndpointKey { return k }
	everyEndpoint := append(slices.Clone(allWorkload),
		model.EndpointInternet, model.EndpointExternalPrivate, model.EndpointLinkLocal)
	for name, tt := range map[string]struct {
		form   selector
		picked []model.EndpointKey
	}{
		"all":                   {selector{All: true}, everyEndpoint},
		"internet":              {internetOnly, keys(model.EndpointInternet)},
		"endpoints":             {only(api, otherAPI), keys(api, otherAPI)},
		"self":                  {selector{Self: true}, ownAll},
		"workload":              {selector{Workload: "web"}, keys(web)},
		"workload and kind":     {selector{Workload: "web", WorkloadKind: "Deployment"}, keys(web)},
		"deployment of a name":  {selector{Workload: "dup", WorkloadKind: "Deployment"}, keys(dupDeploy)},
		"stateful set":          {selector{Workload: "dup", WorkloadKind: "StatefulSet"}, keys(dupSet)},
		"application":           {selector{Application: "team/other"}, keys(otherAPI)},
		"namespace":             {selector{Namespaces: []string{"default"}}, keys(web, api, dupDeploy, dupSet, guest)},
		"two namespaces":        {selector{Namespaces: []string{"jobs", "other"}}, keys(batch, otherAPI)},
		"namespaces and labels": {selector{Namespaces: []string{"default", "other"}, Labels: labels("app", "api")}, keys(api, otherAPI)},
		"union of forms":        {selector{Workload: "web", Application: "team/other"}, keys(web, otherAPI)},
	} {
		t.Run("sources "+name, func(t *testing.T) {
			destinations := selector{Workload: "web"}
			a := withExpectations(t, b, roomy(), required(tt.form, destinations))
			paths := blockedPairs(tt.picked, keys(web))
			expected := finding(model.Violated, nil, paths...)
			if len(paths) == 0 {
				expected = unmatched("")
			}
			wantFindings(t, a, expected)
		})
		if name == "all" {
			continue
		}
		t.Run("destinations "+name, func(t *testing.T) {
			a := withExpectations(t, b, roomy(), required(selector{Workload: "web"}, tt.form))
			paths := blockedPairs(keys(web), tt.picked)
			expected := finding(model.Violated, nil, paths...)
			if len(paths) == 0 {
				expected = unmatched("")
			}
			wantFindings(t, a, expected)
		})
	}
	t.Run("destinations all", func(t *testing.T) {
		a := withExpectations(t, b, roomy(), required(selector{Workload: "web"}, selector{All: true}))
		wantFindings(t, a, finding(model.Violated, nil, blockedPairs(keys(web), everyEndpoint)...))
	})
	for name, tt := range map[string]struct {
		service string
		backend model.EndpointKey
	}{
		"in the registered namespace": {"api", api},
		"namespaced":                  {"default/api", api},
		"of another namespace":        {"other/api", otherAPI},
	} {
		t.Run("service "+name, func(t *testing.T) {
			a := withExpectations(t, b, roomy(), required(selector{Workload: "web"}, selector{Service: tt.service}))
			wantFindings(t, a, finding(model.Violated, nil, blockedPairs(keys(web), keys(tt.backend))...))
		})
	}
	// self and workload mean the expectation's own source.
	t.Run("own source", func(t *testing.T) {
		for _, form := range []selector{{Self: true}, {Workload: "api"}} {
			e := required(form, internetOnly)
			e.ID, e.Origin.Source = "team/other#e", "team/other"
			a := withExpectations(t, b, roomy(), e)
			want := finding(model.Violated, nil, blockedPairs(keys(otherAPI), keys(model.EndpointInternet))...)
			want.Rule, want.Subject, want.Origin = e.ID, e.ID, e.Origin
			wantFindings(t, a, want)
		}
	})
}

func TestExpectationUnmatched(t *testing.T) {
	b := closed(t)
	for name, tt := range map[string]struct {
		form    selector
		locator string
	}{
		"resource kind":            {selector{ResourceKinds: []model.ResourceKind{model.ResourceDatabase}}, "resourceKinds[0]"},
		"rds":                      {selector{RDS: "orders-db"}, "rds"},
		"arn":                      {selector{ARN: "arn:aws:rds:eu-central-1:000000000000:db:orders-db"}, "arn"},
		"tags":                     {selector{Tags: map[string]string{"team": "x"}}, "tags"},
		"unknown endpoint":         {only(api, dep("default", "gone")), "endpoints[1]"},
		"unknown workload":         {selector{Workload: "gone"}, "workload"},
		"another namespace":        {selector{Workload: "batch"}, "workload"},
		"another source":           {selector{Workload: "guest"}, "workload"},
		"ambiguous name":           {selector{Workload: "dup"}, "workload"},
		"wrong kind":               {selector{Workload: "web", WorkloadKind: "StatefulSet"}, "workload"},
		"unknown application":      {selector{Application: "team/gone"}, "application"},
		"empty namespace":          {selector{Namespaces: []string{"default", "empty"}}, "namespaces[1]"},
		"labels matching nothing":  {selector{Namespaces: []string{"default"}, Labels: labels("app", "gone")}, "namespaces[0]"},
		"labels in one namespace":  {selector{Namespaces: []string{"default", "jobs"}, Labels: labels("app", "api")}, "namespaces[1]"},
		"one of two forms":         {selector{Workload: "web", Application: "team/gone"}, "application"},
		"field order":              {selector{RDS: "x", Workload: "gone"}, "workload"},
		"field order of two lists": {selector{Namespaces: []string{"empty"}, Application: "team/gone"}, "application"},
	} {
		t.Run("sources "+name, func(t *testing.T) {
			a := withExpectations(t, b, roomy(), required(tt.form, selector{Workload: "web"}))
			wantFindings(t, a, unmatched("sources."+tt.locator))
		})
		t.Run("destinations "+name, func(t *testing.T) {
			a := withExpectations(t, b, roomy(), required(selector{Workload: "web"}, tt.form))
			wantFindings(t, a, unmatched("destinations."+tt.locator))
		})
	}
	for name, tt := range map[string]struct {
		sources, destinations selector
		locator               string
	}{
		"sources come first": {selector{RDS: "x"}, selector{Workload: "gone"}, "sources.rds"},
		"service in sources": {selector{Service: "api"}, selector{Workload: "web"}, "sources.service"},
		"missing service":    {selector{Workload: "web"}, selector{Service: "gone"}, "destinations.service"},
		"service selecting nothing": {selector{Workload: "web"}, selector{Service: "empty"},
			"destinations.service"},
		"service beside another form": {selector{Workload: "web"}, selector{Internet: true, Service: "api"},
			"destinations.service"},
		"one workload to itself":  {selector{Workload: "web"}, selector{Workload: "web"}, ""},
		"between networks":        {internetOnly, only(model.EndpointExternalPrivate), ""},
		"from a link-local block": {only(model.EndpointLinkLocal), selector{Workload: "web"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			a := withExpectations(t, b, roomy(), required(tt.sources, tt.destinations))
			wantFindings(t, a, unmatched(tt.locator))
		})
	}
}

// quad is two source and two destination workloads of "default" with the
// ingress policies given.
func quad(t testing.TB, more ...string) model.Bundle {
	t.Helper()
	return lab(t, append([]string{
		deploy("default", "a", "side: from", ""), deploy("default", "b", "side: from", ""),
		deploy("default", "p", "side: to", ""), deploy("default", "q", "side: to", ""),
	}, more...)...)
}

func side(name string) selector {
	return selector{Namespaces: []string{"default"}, Labels: labels("side", name)}
}

// admit lets only the source reach the destination.
func admit(destination, source string) string {
	return ingressFrom("default", "in-"+destination, destination, "{podSelector: {matchLabels: {app: "+source+"}}}")
}

func TestExpectationQuantifiers(t *testing.T) {
	const all, any = model.QuantifyAll, model.QuantifyAny
	blocked := func(source, destination string) model.PathKey {
		return pathKey(dep("default", source), dep("default", destination), model.ProtocolTCP, 0, 65535)
	}
	check := func(t *testing.T, b model.Bundle, sq, dq model.Quantifier, paths ...model.PathKey) {
		t.Helper()
		e := required(side("from"), side("to"))
		e.SourceQuantifier, e.DestinationQuantifier = sq, dq
		a := withExpectations(t, b, roomy(), e)
		if len(paths) == 0 {
			wantFindings(t, a)
			return
		}
		wantFindings(t, a, finding(model.Violated, nil, paths...))
	}
	t.Run("one blocked pair", func(t *testing.T) {
		b := quad(t, admit("p", "b"))
		check(t, b, all, all, blocked("a", "p"))
		check(t, b, all, any)
		check(t, b, any, all)
		check(t, b, any, any)
	})
	// a reaches only q and b only p.
	t.Run("crossed", func(t *testing.T) {
		b := quad(t, admit("p", "b"), admit("q", "a"))
		check(t, b, all, all, blocked("a", "p"), blocked("b", "q"))
		check(t, b, all, any)
		check(t, b, any, all, blocked("a", "p"), blocked("b", "q"))
		check(t, b, any, any)
	})
	// Neither source reaches p.
	t.Run("one closed destination", func(t *testing.T) {
		b := quad(t, admit("p", "nobody"))
		check(t, b, all, any)
		check(t, b, any, all, blocked("a", "p"), blocked("b", "p"))
	})
	t.Run("a source with no computed destination is skipped", func(t *testing.T) {
		b := quad(t)
		e := required(only(dep("default", "a"), dep("default", "p")), only(dep("default", "p")))
		wantFindings(t, withExpectations(t, b, roomy(), e))
	})
}

// A certain answer survives Undetermined pairs.
func TestExpectationThreeValues(t *testing.T) {
	const all, any = model.QuantifyAll, model.QuantifyAny
	a, x, y := dep("default", "a"), dep("default", "p"), dep("default", "q")
	lone := podKey("default", "lone")
	b := quad(t, barePod("default", "lone"), admit("p", "nobody"))
	standalone := []model.ReasonCode{model.ReasonStandalonePod}
	to := func(d model.EndpointKey) model.PathKey { return pathKey(a, d, model.ProtocolTCP, 0, 65535) }
	for name, tt := range map[string]struct {
		destinations []model.EndpointKey
		quantifier   model.Quantifier
		finding      []model.Finding
	}{
		"all with a block and an unknown": {[]model.EndpointKey{x, lone}, all,
			[]model.Finding{finding(model.Violated, standalone, to(x), to(lone))}},
		"all with a pass and an unknown": {[]model.EndpointKey{y, lone}, all,
			[]model.Finding{finding(model.Unverifiable, standalone, to(lone))}},
		"any with a pass and an unknown": {[]model.EndpointKey{y, lone}, any, nil},
		"any with a block and an unknown": {[]model.EndpointKey{x, lone}, any,
			[]model.Finding{finding(model.Unverifiable, standalone, to(x), to(lone))}},
	} {
		t.Run(name, func(t *testing.T) {
			e := required(only(a), only(tt.destinations...))
			e.DestinationQuantifier = tt.quantifier
			wantFindings(t, withExpectations(t, b, roomy(), e), tt.finding...)
		})
	}
}

func TestExpectationPorts(t *testing.T) {
	b := lab(t, clientServer(ingressPorts("default", "in", "server", "{port: 80}"))...)
	from, to := only(client), only(server)
	denied := pathKey(client, server, model.ProtocolTCP, 81, 65535)
	udp := pathKey(client, server, model.ProtocolUDP, 0, 65535)

	t.Run("allowed port", func(t *testing.T) {
		wantFindings(t, withExpectations(t, b, roomy(), required(from, to)))
	})
	t.Run("range over two paths", func(t *testing.T) {
		a := withExpectations(t, b, roomy(), required(from, to, tcpPorts(80, 81)))
		wantFindings(t, a, finding(model.Violated, nil, denied))
	})
	t.Run("two ranges on one path list it once", func(t *testing.T) {
		a := withExpectations(t, b, roomy(), required(from, to, tcpPorts(81, 81), tcpPorts(90, 90)))
		wantFindings(t, a, finding(model.Violated, nil, denied))
	})
	t.Run("every port range", func(t *testing.T) {
		a := withExpectations(t, b, roomy(), required(from, to, tcpPorts(80, 80),
			model.PortRange{Protocol: model.ProtocolUDP, From: 53, To: 53}))
		wantFindings(t, a, finding(model.Violated, nil, udp))
	})
	t.Run("protocol all", func(t *testing.T) {
		tcpOnly := lab(t, clientServer(ingressPorts("default", "in", "server", "{protocol: TCP}"))...)
		wantFindings(t, withExpectations(t, tcpOnly, roomy(), required(from, to, tcpPorts(0, 65535))))
		a := withExpectations(t, tcpOnly, roomy(), required(from, to, model.AllPorts()))
		wantFindings(t, a, finding(model.Violated, nil, udp))
	})
}

func TestExpectationOnPlacementAndUnknownPaths(t *testing.T) {
	private := only(model.EndpointExternalPrivate)
	split := pathKey(client, model.EndpointExternalPrivate, model.ProtocolTCP, 0, 65535)

	t.Run("placement dependent", func(t *testing.T) {
		b := lab(t, clientServer(egressTo("out", "{cidr: 10.0.0.0/24}"))...)
		a := withExpectations(t, b, roomy(), required(only(client), private))
		wantFindings(t, a, finding(model.Violated, nil, split))
	})
	t.Run("input covered", func(t *testing.T) {
		b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
			Git(snap(t, appSource, clientServer(denyIngress("default"))...), "default").
			Problem(model.Problem{Reason: model.ReasonRenderFailed, Subject: string(appSource)}).Build(t)
		a := withExpectations(t, b, roomy(), required(only(client), only(server)))
		wantFindings(t, a, finding(model.Unverifiable, []model.ReasonCode{model.ReasonRenderFailed},
			pathKey(client, server, model.ProtocolTCP, 0, 65535)))
	})
	t.Run("cut off", func(t *testing.T) {
		b := lab(t, clientServer()...)
		limits := limited(func(l *model.Limits) { l.Evaluations = 1 })
		a := withExpectations(t, b, limits, required(only(client), only(server)))
		wantFindings(t, a, finding(model.Unverifiable, []model.ReasonCode{model.ReasonAnalysisLimit},
			pathKey(client, server, model.ProtocolTCP, 0, 65535)))
	})
}

func TestExpectationReasonsOfEveryPath(t *testing.T) {
	lone, agent := podKey("default", "lone"), dep("default", "agent")
	b := lab(t, clientServer(barePod("default", "lone"), hostDeploy("default", "agent"),
		ingressPorts("default", "in", "agent", "{port: 80}"))...)
	a := withExpectations(t, b, roomy(), required(only(client), only(lone, agent)))
	wantFindings(t, a, finding(model.Unverifiable,
		[]model.ReasonCode{model.ReasonHostNetwork, model.ReasonStandalonePod},
		pathKey(client, agent, model.ProtocolTCP, 0, 65535),
		pathKey(client, lone, model.ProtocolTCP, 0, 65535)))
}

// group is a Service on port 80 whose target port "http" is 8080 on a and
// 8081 on b, a client, and any further documents.
func group(t testing.TB, more ...string) model.Bundle {
	t.Helper()
	return lab(t, append([]string{
		deploy("default", "client", "", ""),
		deploy("default", "a", "group: g", "{containerPort: 8080, name: http}"),
		deploy("default", "b", "group: g", "{containerPort: 8081, name: http}"),
		`apiVersion: v1
kind: Service
metadata: {name: group, namespace: default}
spec: {selector: {group: g}, ports: [{port: 80, targetPort: http}]}`,
	}, more...)...)
}

func groupIngress(ports string) string {
	return policy("default", "in", "podSelector: {matchLabels: {group: g}}, policyTypes: [Ingress], "+
		"ingress: [{ports: ["+ports+"]}]")
}

func TestExpectationServiceDestination(t *testing.T) {
	to := selector{Service: "group"}
	from := selector{Workload: "client"}
	b8081 := dep("default", "b")

	t.Run("no policy", func(t *testing.T) {
		wantFindings(t, withExpectations(t, group(t), roomy(), required(from, to)))
	})
	t.Run("judged on each backend's target port", func(t *testing.T) {
		b := group(t, groupIngress("{port: 8080}, {port: 8081}"))
		wantFindings(t, withExpectations(t, b, roomy(), required(from, to)))
	})
	t.Run("every backend, whatever the quantifier", func(t *testing.T) {
		e := required(from, to)
		e.DestinationQuantifier = model.QuantifyAny
		a := withExpectations(t, group(t, groupIngress("{port: 8080}")), roomy(), e)
		got := findings(a)
		if len(got) != 1 || got[0].Status != model.Violated || got[0].Kind != model.FindingRequired ||
			len(got[0].Paths) != 1 || got[0].Paths[0].Destination != b8081 ||
			got[0].Paths[0].Ports.From > 8081 || got[0].Paths[0].Ports.To < 8081 || got[0].Reasons != nil {
			t.Errorf("findings %+v, want violated by the path to b over 8081", got)
		}
	})
	t.Run("numeric target port needs no declaration", func(t *testing.T) {
		b := lab(t, clientServer(service("default", "api", "server", "{port: 80, targetPort: 9999}"))...)
		a := withExpectations(t, b, roomy(), required(from, selector{Service: "api"}))
		wantFindings(t, a)
		if p := problems(a, model.ReasonServicePortUnresolved); len(p) != 0 {
			t.Errorf("problems %+v", p)
		}
	})

	unnamed := deploy("default", "c", "group: g", "")
	udp80 := model.PortRange{Protocol: model.ProtocolUDP, From: 80, To: 80}
	for name, tt := range map[string]struct {
		docs  []string
		ports []model.PortRange
		// names and omits are ports the problem's message must and must not
		// name.
		names, omits string
	}{
		"missing port":                    {ports: []model.PortRange{tcpPorts(81, 81)}, names: "81"},
		"first of two missing ports":      {ports: []model.PortRange{tcpPorts(81, 81), tcpPorts(82, 82)}, names: "81", omits: "82"},
		"missing protocol":                {ports: []model.PortRange{udp80}, names: "80"},
		"undeclared name":                 {docs: []string{unnamed}},
		"missing port beside a block":     {docs: []string{denyIngress("default")}, ports: []model.PortRange{tcpPorts(80, 80), tcpPorts(81, 81)}, names: "81"},
		"undeclared name beside a block":  {docs: []string{unnamed, denyIngress("default")}},
		"undeclared name on two backends": {docs: []string{unnamed, deploy("default", "d", "group: g", "")}},
	} {
		t.Run(name, func(t *testing.T) {
			a := withExpectations(t, group(t, tt.docs...), roomy(), required(from, to, tt.ports...))
			got := findings(a)
			if len(got) != 1 {
				t.Fatalf("findings %+v, want one", got)
			}
			f := got[0]
			if f.Kind != model.FindingRequired || f.Status != model.Unverifiable || !f.New ||
				f.Mode != model.ModeWarn || f.Rule != string(expectationsOf) || f.Subject != string(expectationsOf) ||
				f.Origin != expectationOrigin || !slices.Contains(f.Reasons, model.ReasonServicePortUnresolved) {
				t.Errorf("finding %+v, want unverifiable with service-port-unresolved", f)
			}
			p := problems(a, model.ReasonServicePortUnresolved)
			if len(p) != 1 {
				t.Fatalf("problems %+v, want one per expectation", p)
			}
			if p[0].Subject != string(expectationsOf) || p[0].Origin == nil || *p[0].Origin != expectationOrigin {
				t.Errorf("problem %+v", p[0])
			}
			if !strings.Contains(p[0].Message, tt.names) || tt.omits != "" && strings.Contains(p[0].Message, tt.omits) {
				t.Errorf("message %q, want it to name %q and not %q", p[0].Message, tt.names, tt.omits)
			}
			if a.Status != model.AnalysisDone {
				t.Errorf("status %s, want done", a.Status)
			}
		})
	}
}

// withFile is a bundle of two sources that each declare expectations in their
// expectations file.
func withFile(t testing.TB) model.Bundle {
	t.Helper()
	file := func(entries ...string) string {
		out := "apiVersion: suiro/v1\nkind: Expectations\nexpectations:\n"
		for _, e := range entries {
			name, ports, _ := strings.Cut(e, " ")
			out += "  - name: " + name + "\n    sources: {self: true}\n    destinations: {internet: true}\n" +
				"    ports: [{protocol: tcp, from: " + ports + ", to: " + ports + "}]\n" +
				"    sourceQuantifier: all\n    destinationQuantifier: all\n"
		}
		return out
	}
	own := testutil.Expectations(t, snap(t, appSource, deploy("default", "web", "", ""),
		egressPorts("default", "out", "web", "{port: 443}")), model.ExpectationsFileName,
		file("zeta 80", "https 443", "alpha 81"))
	other := testutil.Expectations(t, snap(t, "team/other", deploy("other", "api", "", ""), denyEgress("other")),
		model.ExpectationsFileName, file("web 443"))
	return testutil.NewBundle("lab").Profile(testutil.LabProfile()).
		Git(own, "default").Git(other, "other").Build(t)
}

func TestExpectationsOfEverySource(t *testing.T) {
	b := withFile(t)
	a := analyze(t, b)
	var got []string
	for _, f := range a.Findings {
		got = append(got, f.Rule+" "+string(f.Status))
		if f.Subject != f.Rule || f.Kind != model.FindingRequired || f.Origin.File != model.ExpectationsFileName ||
			f.Origin.Line == 0 || f.Origin.Locator != "" {
			t.Errorf("finding %+v", f)
		}
	}
	slices.Sort(got)
	want := []string{"team/app#alpha violated", "team/app#zeta violated", "team/other#web violated"}
	if !slices.Equal(got, want) {
		t.Errorf("findings %v, want %v", got, want)
	}
}

func TestExpectationsChangeOnlyFindingsAndProblems(t *testing.T) {
	b := group(t, groupIngress("{port: 8080}"))
	plain := analyze(t, b)
	if len(plain.Findings) != 0 {
		t.Errorf("findings without expectations: %+v", plain.Findings)
	}
	a := withExpectations(t, b, roomy(), required(selector{Workload: "client"}, selector{Service: "group"},
		tcpPorts(81, 81)))
	if len(a.Findings) != 1 {
		t.Errorf("findings %+v, want one", a.Findings)
	}
	a.Findings, plain.Findings = nil, nil
	a.Problems = slices.DeleteFunc(a.Problems, func(p model.Problem) bool {
		return p.Reason == model.ReasonServicePortUnresolved
	})
	if len(a.Problems) == 0 && len(plain.Problems) == 0 {
		a.Problems = plain.Problems
	}
	if !reflect.DeepEqual(a, plain) {
		t.Errorf("expectations changed more than findings and problems:\n%+v\n%+v", a, plain)
	}
}

func TestExpectationsDeterministicAndLeaveTheBundleAlone(t *testing.T) {
	previous := runtime.GOMAXPROCS(0)
	defer runtime.GOMAXPROCS(previous)
	b, untouched := withFile(t), withFile(t)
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

func TestExpectationsWithRulesAreStillRefused(t *testing.T) {
	for name, change := range map[string]func(*model.Bundle){
		"before": func(b *model.Bundle) {
			b.Before = &model.Analysis{ID: 3, SchemaVersion: model.SchemaVersion,
				AlgorithmVersion: model.AlgorithmVersion}
		},
		"hygiene": func(b *model.Bundle) {
			b.Rules = model.RuleSet{Version: 1, Hygiene: []model.HygieneRule{{
				ID: "host", Name: "host network", Check: model.CheckHostNetworkPod}}}
		},
		"forbidden": func(b *model.Bundle) {
			e := required(internetOnly, selector{All: true})
			e.Kind, e.ID = model.ExpectForbidden, "no-internet"
			b.Rules = model.RuleSet{Version: 1, Forbidden: []model.Expectation{e}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := withFile(t)
			change(&b)
			a, err := try(context.Background(), t, newAnalyzerWith(t, adapters(), roomy()), b)
			if err == nil || !reflect.DeepEqual(a, model.Analysis{}) {
				t.Errorf("error %v, result %+v; want an error and no findings", err, a)
			}
		})
	}
}

// A source whose only destination is itself has no computed destination, so it
// is skipped rather than satisfying ∃ or leaving ∀ undetermined.
func TestExpectationSkipsPairsNotComputed(t *testing.T) {
	a, p := dep("default", "a"), dep("default", "p")
	t.Run("a skipped source does not satisfy any", func(t *testing.T) {
		e := required(only(a, p), only(p))
		e.SourceQuantifier = model.QuantifyAny
		got := withExpectations(t, quad(t, admit("p", "nobody")), roomy(), e)
		wantFindings(t, got, finding(model.Violated, nil, pathKey(a, p, model.ProtocolTCP, 0, 65535)))
	})
	t.Run("self pairs do not leave all undetermined", func(t *testing.T) {
		both := only(a, dep("default", "b"))
		wantFindings(t, withExpectations(t, quad(t), roomy(), required(both, both)))
	})
}

func TestExpectationPortBetweenServicePorts(t *testing.T) {
	b := lab(t, clientServer(service("default", "api", "server",
		"{name: a, port: 80}, {name: b, port: 90}"))...)
	a := withExpectations(t, b, roomy(), required(only(client), selector{Service: "api"}, tcpPorts(80, 90)))
	got := findings(a)
	if len(got) != 1 || got[0].Status != model.Unverifiable ||
		!slices.Contains(got[0].Reasons, model.ReasonServicePortUnresolved) {
		t.Errorf("findings %+v, want unverifiable with service-port-unresolved", got)
	}
	p := problems(a, model.ReasonServicePortUnresolved)
	if len(p) != 1 || !strings.Contains(p[0].Message, "81") {
		t.Errorf("problems %+v, want one naming port 81", p)
	}
}

// A blocking class pair decides a path that also has an undetermined one.
func TestExpectationBlockDecidesOverUndetermined(t *testing.T) {
	lone := podKey("default", "lone")
	b := lab(t, barePod("default", "lone"), `apiVersion: v1
kind: Service
metadata: {name: public, namespace: default}
spec: {type: LoadBalancer, selector: {app: lone}, ports: [{port: 80}]}`,
		ingressFrom("default", "in", "lone", "{ipBlock: {cidr: 8.8.8.0/24}}"))
	e := required(internetOnly, only(lone))
	a := withExpectations(t, b, roomy(), e)
	p := at(t, a, model.EndpointInternet, lone, model.ProtocolTCP, 80)
	if !strings.Contains(p.Outcomes, "B") || !strings.Contains(p.Outcomes, "U") || strings.Contains(p.Outcomes, "P") {
		t.Fatalf("path %+v, want one blocked and one undetermined class pair", p)
	}
	wantFindings(t, a, finding(model.Violated,
		[]model.ReasonCode{model.ReasonAWSControllerEffect, model.ReasonStandalonePod}, p.Key))
}

func TestExpectationSeveralPortRanges(t *testing.T) {
	b := lab(t, clientServer(ingressPorts("default", "in", "server", "{port: 80}"))...)
	from, to := only(client), only(server)
	tcpDenied := pathKey(client, server, model.ProtocolTCP, 81, 65535)
	udpDenied := pathKey(client, server, model.ProtocolUDP, 0, 65535)
	udp53 := model.PortRange{Protocol: model.ProtocolUDP, From: 53, To: 53}

	t.Run("a later allowed range does not undo a block", func(t *testing.T) {
		a := withExpectations(t, b, roomy(), required(from, to, tcpPorts(81, 81), tcpPorts(80, 80)))
		wantFindings(t, a, finding(model.Violated, nil, tcpDenied))
	})
	t.Run("every blocked path is listed", func(t *testing.T) {
		a := withExpectations(t, b, roomy(), required(from, to, tcpPorts(81, 81), udp53))
		wantFindings(t, a, finding(model.Violated, nil, tcpDenied, udpDenied))
	})
}

// Another Service of the same backend lends the named one no port.
func TestExpectationUsesTheNamedServicesPorts(t *testing.T) {
	b := lab(t, clientServer(
		service("default", "alt", "server", "{port: 90}"),
		service("default", "api", "server", "{port: 80}"))...)
	from, to := only(client), selector{Service: "api"}

	t.Run("its own port", func(t *testing.T) {
		a := withExpectations(t, b, roomy(), required(from, to))
		wantFindings(t, a)
		if p := problems(a, model.ReasonServicePortUnresolved); len(p) != 0 {
			t.Errorf("problems %+v", p)
		}
	})
	t.Run("the other Service's port", func(t *testing.T) {
		got := findings(withExpectations(t, b, roomy(), required(from, to, tcpPorts(90, 90))))
		if len(got) != 1 || got[0].Status != model.Unverifiable ||
			!slices.Contains(got[0].Reasons, model.ReasonServicePortUnresolved) {
			t.Errorf("findings %+v, want unverifiable with service-port-unresolved", got)
		}
	})
}

func TestExpectationCanonicalOrder(t *testing.T) {
	b := lab(t, clientServer(denyIngress("default"))...)

	t.Run("paths", func(t *testing.T) {
		udp53 := model.PortRange{Protocol: model.ProtocolUDP, From: 53, To: 53}
		a := withExpectations(t, b, roomy(), required(only(client), only(server), udp53, tcpPorts(80, 80)))
		want := []model.PathKey{
			pathKey(client, server, model.ProtocolTCP, 0, 65535),
			pathKey(client, server, model.ProtocolUDP, 0, 65535),
		}
		if len(a.Findings) != 1 || !slices.Equal(a.Findings[0].Paths, want) {
			t.Errorf("findings %+v, want paths %v in this order", a.Findings, want)
		}
	})
	t.Run("findings", func(t *testing.T) {
		var list []model.Expectation
		for _, name := range []string{"b", "a"} {
			e := required(only(client), only(server))
			e.ID, e.Name = string(appSource)+"#"+name, name
			list = append(list, e)
		}
		a := withExpectations(t, b, roomy(), list...)
		var got []string
		for _, f := range a.Findings {
			got = append(got, f.Rule)
		}
		if want := []string{string(appSource) + "#a", string(appSource) + "#b"}; !slices.Equal(got, want) {
			t.Errorf("rules %v, want %v", got, want)
		}
	})
}

func TestExpectationMessageNamesTheFirstBackend(t *testing.T) {
	// Declared out of key order.
	b := group(t, deploy("default", "omega-lacking", "group: g", ""),
		deploy("default", "alpha-lacking", "group: g", ""))
	a := withExpectations(t, b, roomy(), required(selector{Workload: "client"}, selector{Service: "group"}))
	p := problems(a, model.ReasonServicePortUnresolved)
	if len(p) != 1 {
		t.Fatalf("problems %+v, want one", p)
	}
	if !strings.Contains(p[0].Message, "alpha-lacking") || strings.Contains(p[0].Message, "omega-lacking") {
		t.Errorf("message %q, want it to name alpha-lacking only", p[0].Message)
	}
}

// The first form in field order that picks nothing names the finding.
func TestExpectationFirstFailingFormInFieldOrder(t *testing.T) {
	b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
		Git(snap(t, appSource, deploy("default", "web", "", "")), "default").
		Git(snap(t, "team/empty", namespaceDoc("empty", "")), "empty").
		Build(t)
	web := selector{Workload: "web"}
	for name, tt := range map[string]struct {
		source                model.SourceID
		sources, destinations selector
		locator               string
	}{
		"rds before arn": {appSource, selector{RDS: "x", ARN: "arn:aws:rds:eu-central-1:000000000000:db:x"}, web,
			"sources.rds"},
		"workload before application": {appSource, selector{Workload: "gone", Application: "team/gone"}, web,
			"sources.workload"},
		"endpoints before self": {"team/empty",
			selector{Endpoints: []model.EndpointKey{dep("default", "gone")}, Self: true}, internetOnly,
			"sources.endpoints[0]"},
		"service before rds": {appSource, web, selector{Service: "api", RDS: "x"}, "destinations.service"},
	} {
		t.Run(name, func(t *testing.T) {
			e := required(tt.sources, tt.destinations)
			e.ID, e.Origin.Source = string(tt.source)+"#e", tt.source
			want := unmatched(tt.locator)
			want.Rule, want.Subject = e.ID, e.ID
			want.Origin.Source = tt.source
			wantFindings(t, withExpectations(t, b, roomy(), e), want)
		})
	}
}

func TestExpectationWithNothingEvaluatedRaisesNoPortProblem(t *testing.T) {
	b := lab(t, clientServer(service("default", "api", "server", "{port: 80}"))...)
	a := withExpectations(t, b, roomy(), required(only(server), selector{Service: "api"}, tcpPorts(81, 81)))
	wantFindings(t, a, unmatched(""))
	if p := problems(a, model.ReasonServicePortUnresolved); len(p) != 0 {
		t.Errorf("problems %+v, want none", p)
	}
}

func TestExpectationOnePortProblemEach(t *testing.T) {
	b := lab(t, clientServer(service("default", "api", "server", "{port: 80}"))...)
	var list []model.Expectation
	for _, name := range []string{"a", "b"} {
		e := required(only(client), selector{Service: "api"}, tcpPorts(81, 81))
		e.ID, e.Name = string(appSource)+"#"+name, name
		list = append(list, e)
	}
	var got []string
	for _, p := range problems(withExpectations(t, b, roomy(), list...), model.ReasonServicePortUnresolved) {
		got = append(got, p.Subject)
	}
	if want := []string{string(appSource) + "#a", string(appSource) + "#b"}; !slices.Equal(got, want) {
		t.Errorf("problem subjects %v, want %v", got, want)
	}
}

// The Ports entries order the failures before the backends do: alpha comes
// first in key order, but it fails only on the second entry's port.
func TestExpectationMessageOrdersPortEntriesBeforeBackends(t *testing.T) {
	b := lab(t,
		deploy("default", "client", "", ""),
		deploy("default", "alpha", "group: g", "{containerPort: 8080, name: http}"),
		deploy("default", "omega", "group: g", "{containerPort: 9090, name: metrics}"),
		`apiVersion: v1
kind: Service
metadata: {name: group, namespace: default}
spec:
  selector: {group: g}
  ports: [{name: first, port: 80, targetPort: http}, {name: second, port: 90, targetPort: metrics}]`)
	a := withExpectations(t, b, roomy(), required(selector{Workload: "client"}, selector{Service: "group"},
		tcpPorts(80, 80), tcpPorts(90, 90)))
	p := problems(a, model.ReasonServicePortUnresolved)
	if len(p) != 1 {
		t.Fatalf("problems %+v, want one", p)
	}
	for _, name := range []string{"omega", "http"} {
		if !strings.Contains(p[0].Message, name) {
			t.Errorf("message %q, want it to name %q", p[0].Message, name)
		}
	}
	for _, name := range []string{"alpha", "metrics"} {
		if strings.Contains(p[0].Message, name) {
			t.Errorf("message %q, want it not to name %q", p[0].Message, name)
		}
	}
}

// tags is the last of these AWS forms in field order.
func TestExpectationTagsComeAfterRDSAndARN(t *testing.T) {
	b := closed(t)
	web := selector{Workload: "web"}
	tags := map[string]string{"k": "v"}
	for name, tt := range map[string]struct {
		form    selector
		locator string
	}{
		"arn before tags": {selector{ARN: "arn:aws:rds:eu-central-1:000000000000:db:x", Tags: tags}, "arn"},
		"rds before tags": {selector{RDS: "x", Tags: tags}, "rds"},
	} {
		t.Run("sources "+name, func(t *testing.T) {
			a := withExpectations(t, b, roomy(), required(tt.form, web))
			wantFindings(t, a, unmatched("sources."+tt.locator))
		})
		t.Run("destinations "+name, func(t *testing.T) {
			a := withExpectations(t, b, roomy(), required(web, tt.form))
			wantFindings(t, a, unmatched("destinations."+tt.locator))
		})
	}
}

// An application is picked by its whole source ID, not by a prefix of it.
func TestExpectationApplicationIsAnExactSource(t *testing.T) {
	b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
		Git(snap(t, appSource, deploy("default", "web", "", ""), denyEgress("default")), "default").
		Git(snap(t, "team/app-two", deploy("two", "other", "", ""), denyEgress("two")), "two").
		Build(t)
	for application, picked := range map[string]model.EndpointKey{
		"team/app":     dep("default", "web"),
		"team/app-two": dep("two", "other"),
	} {
		t.Run(application, func(t *testing.T) {
			a := withExpectations(t, b, roomy(), required(selector{Application: application}, internetOnly))
			wantFindings(t, a, finding(model.Violated, nil,
				pathKey(picked, model.EndpointInternet, model.ProtocolTCP, 0, 65535)))
		})
	}
}
