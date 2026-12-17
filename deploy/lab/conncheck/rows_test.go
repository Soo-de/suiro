package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/api"
	"github.com/Soo-de/suiro/internal/model"
)

func testConnWorkload(ns, name string, labels map[string]string) workload {
	return workload{Key: model.EndpointKey(ns + "/" + name), Namespace: ns, Name: name, Labels: labels}
}

func testConnPod(ns, name, ip string, labels map[string]string, ports ...port) pod {
	return pod{Namespace: ns, Name: name, IP: ip, Labels: labels, Ports: ports}
}

func testConnName(w workload) string { return w.Namespace + "/" + w.Name }

func testConnPodNames(pods []pod) []string {
	var out []string
	for _, p := range pods {
		out = append(out, p.Namespace+"/"+p.Name)
	}
	slices.Sort(out)
	return out
}

const testConnPodsJSON = `{"apiVersion":"v1","kind":"List","items":[
 {"metadata":{"namespace":"web","name":"web-1","labels":{"app":"web","tier":"fe"}},
  "status":{"phase":"Running","podIP":"10.244.1.5"},
  "spec":{"containers":[
    {"name":"a","ports":[{"name":"http","containerPort":3000,"protocol":"TCP"},{"containerPort":53,"protocol":"UDP"}]},
    {"name":"b","ports":[{"containerPort":9000},{"name":"dup","containerPort":3000,"protocol":"TCP"}]}]}},
 {"metadata":{"namespace":"web","name":"pending"},
  "status":{"phase":"Pending","podIP":"10.244.1.6"},
  "spec":{"containers":[{"name":"a","ports":[{"containerPort":80}]}]}},
 {"metadata":{"namespace":"web","name":"noip"},
  "status":{"phase":"Running"},
  "spec":{"containers":[{"name":"a","ports":[{"containerPort":80}]}]}},
 {"metadata":{"namespace":"web","name":"done"},
  "status":{"phase":"Succeeded","podIP":"10.244.1.7"},
  "spec":{"containers":[{"name":"a"}]}},
 {"metadata":{"namespace":"ledger","name":"ledger-1","labels":{"app":"ledger"}},
  "status":{"phase":"Running","podIP":"10.244.2.9"},
  "spec":{"containers":[{"name":"l","ports":[{"name":"metrics","containerPort":9090,"protocol":"TCP"},{"name":"http","containerPort":8080}]}]}},
 {"metadata":{"namespace":"web","name":"udp-only"},
  "status":{"phase":"Running","podIP":"10.244.1.8"},
  "spec":{"containers":[{"name":"d","ports":[{"containerPort":53,"protocol":"UDP"}]}]}}
]}`

func TestParsePods(t *testing.T) {
	pods, err := parsePods([]byte(testConnPodsJSON))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := testConnPodNames(pods), []string{"ledger/ledger-1", "web/udp-only", "web/web-1"}; !slices.Equal(got, want) {
		t.Fatalf("pods %v, want %v (only Running pods with an IP)", got, want)
	}
	byName := map[string]pod{}
	for _, p := range pods {
		byName[p.Namespace+"/"+p.Name] = p
	}

	web := byName["web/web-1"]
	if web.IP != "10.244.1.5" {
		t.Errorf("IP %q, want 10.244.1.5", web.IP)
	}
	if web.Labels["app"] != "web" || web.Labels["tier"] != "fe" || len(web.Labels) != 2 {
		t.Errorf("labels %v, want app=web tier=fe", web.Labels)
	}
	// 3000 appears in two containers (one named), UDP 53 is dropped, 9000 has no protocol.
	if len(web.Ports) != 2 || web.Ports[0].Number != 3000 || web.Ports[1] != (port{Number: 9000}) {
		t.Fatalf("ports %v, want [3000 9000] without duplicates and UDP", web.Ports)
	}
	if web.Ports[0].Name != "http" && web.Ports[0].Name != "dup" {
		t.Errorf("port 3000 name %q, want a declared name", web.Ports[0].Name)
	}

	led := byName["ledger/ledger-1"]
	if want := []port{{Name: "http", Number: 8080}, {Name: "metrics", Number: 9090}}; !slices.Equal(led.Ports, want) {
		t.Errorf("ledger ports %v, want ascending %v", led.Ports, want)
	}
	if got := byName["web/udp-only"].Ports; len(got) != 0 {
		t.Errorf("UDP-only pod has ports %v, want none", got)
	}
}

func TestParsePodsEmptyAndInvalid(t *testing.T) {
	pods, err := parsePods([]byte(`{"items":[]}`))
	if err != nil || len(pods) != 0 {
		t.Errorf("empty list = %v, %v; want no pods and no error", pods, err)
	}
	for _, bad := range []string{"", "not json", `{"items": 3}`} {
		if _, err := parsePods([]byte(bad)); err == nil {
			t.Errorf("parsePods(%q) succeeded, want an error", bad)
		}
	}
}

func TestWorkloads(t *testing.T) {
	eps := []model.Endpoint{
		{Key: model.EndpointInternet, Kind: model.EndpointKindInternet, Name: "internet"},
		{Key: "k8s:web/web", Kind: model.EndpointKindWorkload, Namespace: "web", Name: "web", Labels: map[string]string{"app": "web"}},
		{Key: model.EndpointExternalPrivate, Kind: model.EndpointKindExternalPrivate, Name: "external-private"},
		{Key: "k8s:finance/ledger", Kind: model.EndpointKindWorkload, Namespace: "finance", Name: "ledger", Labels: map[string]string{"app": "ledger"}},
		{Key: model.EndpointLinkLocal, Kind: model.EndpointKindLinkLocal, Name: "link-local"},
		{Key: "k8s:web/api", Kind: model.EndpointKindWorkload, Namespace: "web", Name: "api"},
		{Key: "aws:database/db", Kind: model.EndpointKindResource, Name: "db"},
	}
	got := workloadsOf(eps)
	want := []workload{
		{Key: "k8s:finance/ledger", Namespace: "finance", Name: "ledger", Labels: map[string]string{"app": "ledger"}},
		{Key: "k8s:web/api", Namespace: "web", Name: "api"},
		{Key: "k8s:web/web", Namespace: "web", Name: "web", Labels: map[string]string{"app": "web"}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d workloads %+v, want %d (only workload endpoints, sorted by namespace then name)", len(got), got, len(want))
	}
	for i := range want {
		if got[i].Key != want[i].Key || got[i].Namespace != want[i].Namespace || got[i].Name != want[i].Name ||
			len(got[i].Labels) != len(want[i].Labels) || got[i].Labels["app"] != want[i].Labels["app"] {
			t.Errorf("workload %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if got := workloadsOf(nil); len(got) != 0 {
		t.Errorf("workloadsOf(nil) = %v, want none", got)
	}
}

func TestWorkloadsSortByNamespaceBeforeName(t *testing.T) {
	got := workloadsOf([]model.Endpoint{
		{Key: "k:b/a", Kind: model.EndpointKindWorkload, Namespace: "b", Name: "a"},
		{Key: "k:a/z", Kind: model.EndpointKindWorkload, Namespace: "a", Name: "z"},
		{Key: "k:a/b", Kind: model.EndpointKindWorkload, Namespace: "a", Name: "b"},
	})
	var names []string
	for _, w := range got {
		names = append(names, testConnName(w))
	}
	if want := []string{"a/b", "a/z", "b/a"}; !slices.Equal(names, want) {
		t.Errorf("order %v, want %v", names, want)
	}
}

func TestPodsOf(t *testing.T) {
	pods := []pod{
		testConnPod("web", "w1", "10.0.0.1", map[string]string{"app": "web", "tier": "fe"}),
		testConnPod("web", "w2", "10.0.0.2", map[string]string{"app": "web"}),
		testConnPod("web", "other", "10.0.0.3", map[string]string{"app": "other"}),
		testConnPod("web", "unlabeled", "10.0.0.4", nil),
		testConnPod("elsewhere", "w1", "10.0.0.5", map[string]string{"app": "web", "tier": "fe"}),
	}
	tests := []struct {
		name string
		w    workload
		want []string
	}{
		{"one label", testConnWorkload("web", "web", map[string]string{"app": "web"}), []string{"web/w1", "web/w2"}},
		{"all labels required", testConnWorkload("web", "web", map[string]string{"app": "web", "tier": "fe"}), []string{"web/w1"}},
		{"pod labels may be a superset", testConnWorkload("web", "web", map[string]string{"tier": "fe"}), []string{"web/w1"}},
		{"no match", testConnWorkload("web", "web", map[string]string{"app": "nope"}), nil},
		{"other namespace", testConnWorkload("elsewhere", "web", map[string]string{"app": "web"}), []string{"elsewhere/w1"}},
		{"namespace without pods", testConnWorkload("empty", "web", map[string]string{"app": "web"}), nil},
		{"value must equal", testConnWorkload("web", "web", map[string]string{"app": "we"}), nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := testConnPodNames(podsOf(tc.w, pods))
			if !slices.Equal(got, tc.want) {
				t.Errorf("pods %v, want %v", got, tc.want)
			}
		})
	}
}

type testConnRow struct{ src, dst, port string }

func testConnRows(rows []row) []testConnRow {
	var out []testConnRow
	for _, r := range rows {
		out = append(out, testConnRow{testConnName(r.Source), testConnName(r.Destination), fmt.Sprintf("%d", r.Port.Number)})
	}
	return out
}

func testConnThreeApps() ([]workload, []pod) {
	ws := []workload{
		testConnWorkload("ledger", "ledger", map[string]string{"app": "ledger"}),
		testConnWorkload("payments", "payments-api", map[string]string{"app": "payments"}),
		testConnWorkload("web", "web", map[string]string{"app": "web"}),
	}
	pods := []pod{
		testConnPod("web", "web-1", "10.0.0.1", map[string]string{"app": "web"}, port{"http", 3000}),
		testConnPod("payments", "pay-1", "10.0.0.2", map[string]string{"app": "payments"}, port{"http", 8080}),
		testConnPod("ledger", "led-1", "10.0.0.3", map[string]string{"app": "ledger"}, port{"http", 8080}, port{"metrics", 9090}),
	}
	return ws, pods
}

func TestPlanRows(t *testing.T) {
	ws, pods := testConnThreeApps()
	want := []testConnRow{
		{"ledger/ledger", "payments/payments-api", "8080"},
		{"ledger/ledger", "web/web", "3000"},
		{"payments/payments-api", "ledger/ledger", "8080"},
		{"payments/payments-api", "ledger/ledger", "9090"},
		{"payments/payments-api", "web/web", "3000"},
		{"web/web", "ledger/ledger", "8080"},
		{"web/web", "ledger/ledger", "9090"},
		{"web/web", "payments/payments-api", "8080"},
	}
	rows := planRows(ws, pods)
	if got := testConnRows(rows); !slices.Equal(got, want) {
		t.Fatalf("rows\n%v\nwant\n%v", got, want)
	}
	for _, r := range rows {
		if r.Source.Key == r.Destination.Key {
			t.Errorf("self row %v", testConnName(r.Source))
		}
		if r.Measured == none {
			t.Errorf("row %s -> %s measured none although the source runs", testConnName(r.Source), testConnName(r.Destination))
		}
	}
	for _, r := range rows {
		if r.Destination.Name == "ledger" && r.Port.Number == 9090 && r.Port.Name != "metrics" {
			t.Errorf("port 9090 name %q, want metrics", r.Port.Name)
		}
	}
}

func TestPlanRowsInputOrderDoesNotMatter(t *testing.T) {
	ws, pods := testConnThreeApps()
	want := testConnRows(planRows(ws, pods))
	rev := slices.Clone(ws)
	slices.Reverse(rev)
	revPods := slices.Clone(pods)
	slices.Reverse(revPods)
	if got := testConnRows(planRows(rev, revPods)); !slices.Equal(got, want) {
		t.Errorf("reordered input gives\n%v\nwant\n%v", got, want)
	}
}

func TestPlanRowsNotRunning(t *testing.T) {
	ws, pods := testConnThreeApps()
	// payments has no running pod.
	pods = slices.DeleteFunc(pods, func(p pod) bool { return p.Namespace == "payments" })
	rows := planRows(ws, pods)
	want := []testConnRow{
		{"ledger/ledger", "web/web", "3000"},
		{"payments/payments-api", "ledger/ledger", "8080"},
		{"payments/payments-api", "ledger/ledger", "9090"},
		{"payments/payments-api", "web/web", "3000"},
		{"web/web", "ledger/ledger", "8080"},
		{"web/web", "ledger/ledger", "9090"},
	}
	if got := testConnRows(rows); !slices.Equal(got, want) {
		t.Fatalf("rows\n%v\nwant\n%v", got, want)
	}
	for _, r := range rows {
		isNone := r.Source.Name == "payments-api"
		if (r.Measured == none) != isNone {
			t.Errorf("row %s -> %s measured %q, want none only for the source without pods", testConnName(r.Source), testConnName(r.Destination), r.Measured)
		}
	}
}

func TestPlanRowsPortsOfDestination(t *testing.T) {
	ws := []workload{
		testConnWorkload("a", "src", map[string]string{"app": "src"}),
		testConnWorkload("b", "dst", map[string]string{"app": "dst"}),
		testConnWorkload("c", "silent", map[string]string{"app": "silent"}),
	}
	pods := []pod{
		testConnPod("a", "s1", "10.0.0.1", map[string]string{"app": "src"}, port{"", 22}),
		// Two pods of the destination: ports are united, deduplicated and ascending.
		testConnPod("b", "d1", "10.0.0.2", map[string]string{"app": "dst"}, port{"metrics", 9090}, port{"http", 80}),
		testConnPod("b", "d2", "10.0.0.3", map[string]string{"app": "dst"}, port{"http", 80}, port{"", 443}),
		// Running but declares no port.
		testConnPod("c", "q1", "10.0.0.4", map[string]string{"app": "silent"}),
	}
	rows := planRows(ws, pods)
	var toDst []row
	for _, r := range rows {
		if r.Destination.Name == "silent" {
			t.Errorf("row to a destination that declares no port: %+v", r)
		}
		if r.Source.Name == "src" {
			toDst = append(toDst, r)
		}
	}
	if len(toDst) != 3 {
		t.Fatalf("%d rows from src, want 3 (80, 443, 9090): %v", len(toDst), testConnRows(toDst))
	}
	for i, n := range []uint16{80, 443, 9090} {
		if toDst[i].Destination.Name != "dst" || toDst[i].Port.Number != n {
			t.Errorf("row %d = %s port %d, want dst port %d", i, toDst[i].Destination.Name, toDst[i].Port.Number, n)
		}
	}
	if toDst[0].Port.Name != "http" || toDst[2].Port.Name != "metrics" {
		t.Errorf("port names %q %q, want http, metrics", toDst[0].Port.Name, toDst[2].Port.Name)
	}
}

func TestPlanRowsEmpty(t *testing.T) {
	if rows := planRows(nil, nil); len(rows) != 0 {
		t.Errorf("rows %v, want none", rows)
	}
	ws, _ := testConnThreeApps()
	if rows := planRows(ws, nil); len(rows) != 0 {
		t.Errorf("rows %v with no pods, want none (nobody is a destination)", testConnRows(rows))
	}
	if rows := planRows(ws[:1], []pod{testConnPod("ledger", "l", "10.0.0.1", map[string]string{"app": "ledger"}, port{"", 80})}); len(rows) != 0 {
		t.Errorf("a single workload gives rows %v, want none", testConnRows(rows))
	}
}

func TestMeasure(t *testing.T) {
	tests := []struct {
		name string
		in   []outcome
		want measurement
	}{
		{"none", nil, none},
		{"empty", []outcome{}, none},
		{"connected", []outcome{connected}, open},
		{"refused", []outcome{refused}, open},
		{"connected and refused", []outcome{connected, refused, connected}, open},
		{"timeout", []outcome{timeout}, blocked},
		{"all timeout", []outcome{timeout, timeout, timeout}, blocked},
		{"connected and timeout", []outcome{connected, timeout}, mixed},
		{"refused and timeout", []outcome{timeout, refused}, mixed},
		{"all three", []outcome{connected, refused, timeout}, mixed},
		{"error alone", []outcome{errored}, measureError},
		{"error among open", []outcome{connected, errored, refused}, measureError},
		{"error among timeouts", []outcome{timeout, errored}, measureError},
		{"error among mixed", []outcome{connected, timeout, errored}, measureError},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := measure(tc.in); got != tc.want {
				t.Errorf("measure(%v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCompare(t *testing.T) {
	tests := []struct {
		v    model.Verdict
		m    measurement
		want result
	}{
		{model.Allow, open, agree},
		{model.Allow, blocked, differ},
		{model.Allow, mixed, differ},
		{model.Allow, measureError, notMeasured},
		{model.Allow, none, notMeasured},
		{model.Deny, blocked, agree},
		{model.Deny, open, differ},
		{model.Deny, mixed, differ},
		{model.Deny, measureError, notMeasured},
		{model.Deny, none, notMeasured},
		{model.PlacementDependent, open, undetermined},
		{model.PlacementDependent, blocked, undetermined},
		{model.PlacementDependent, mixed, undetermined},
		{model.PlacementDependent, measureError, notMeasured},
		{model.PlacementDependent, none, notMeasured},
		{model.Unknown, open, undetermined},
		{model.Unknown, blocked, undetermined},
		{model.Unknown, mixed, undetermined},
		{model.Unknown, measureError, notMeasured},
		{model.Unknown, none, notMeasured},
		{"", open, differ},
		{"", blocked, differ},
		{"", mixed, differ},
		{"", measureError, notMeasured},
		{"", none, notMeasured},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprintf("%q+%s", tc.v, tc.m), func(t *testing.T) {
			if got := compare(tc.v, tc.m); got != tc.want {
				t.Errorf("compare(%q, %q) = %q, want %q", tc.v, tc.m, got, tc.want)
			}
		})
	}
}

func TestClassify(t *testing.T) {
	boom := errors.New("exit status 1")
	tests := []struct {
		name   string
		err    error
		stderr string
		want   outcome
	}{
		{"success", nil, "", connected},
		{"success with noise", nil, "some log\n", connected},
		{"timeout", boom, "TIMEOUT: dial tcp 10.0.0.1:80: i/o timeout", timeout},
		{"timeout inside text", boom, "FAIL\nTIMEOUT\n", timeout},
		{"refused", boom, "REFUSED: connection refused", refused},
		{"refused inside text", boom, "x REFUSED y", refused},
		{"other failure", boom, "no route to host", errored},
		{"no output", boom, "", errored},
		{"lower case is not the marker", boom, "timeout refused", errored},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classify(tc.err, tc.stderr); got != tc.want {
				t.Errorf("classify(%v, %q) = %q, want %q", tc.err, tc.stderr, got, tc.want)
			}
		})
	}
}

func testConnHeader() header {
	return header{
		Environment: "lab",
		Baseline:    api.AnalysisRef{ID: 7, Status: model.AnalysisDone, CreatedAt: time.Date(2026, 12, 17, 9, 30, 0, 0, time.UTC)},
		Profile: model.ClusterProfile{
			CNI:                      "calico",
			NetworkPolicyEnforcement: model.ToggleOn,
			PodCIDRs:                 []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16"), netip.MustParsePrefix("10.245.0.0/16")},
		},
		Sources: []api.RegisteredSource{
			{Team: "storefront", Application: "web", Revision: "0123456789abcdef"},
			{Team: "finance", Application: "ledger", Revision: "fedcba9876543210"},
		},
		Timeout: 5 * time.Second,
	}
}

func testConnReportRows() []row {
	web := testConnWorkload("web", "web", nil)
	pay := testConnWorkload("payments", "payments-api", nil)
	led := testConnWorkload("ledger", "ledger", nil)
	return []row{
		{Source: web, Destination: pay, Port: port{"http", 8080}, Verdict: model.Allow, Reasons: nil, Measured: open},
		{Source: web, Destination: led, Port: port{"", 9091}, Verdict: model.PlacementDependent, Reasons: []model.ReasonCode{model.ReasonHostNetwork, model.ReasonStandalonePod}, Measured: open},
		{Source: pay, Destination: led, Port: port{"metrics", 9090}, Verdict: model.Deny, Measured: open},
	}
}

func testConnWrite(t *testing.T, h header, rows []row) []string {
	t.Helper()
	var buf bytes.Buffer
	if err := writeReport(&buf, h, rows); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
}

func testConnCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(strings.TrimSuffix(line, "|"), "|")
	cells := strings.Split(line, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

func TestReportHeader(t *testing.T) {
	lines := testConnWrite(t, testConnHeader(), testConnReportRows())
	want := []string{
		"Environment: lab",
		"Analysis: 7 (done, 2026-12-17T09:30:00Z)",
		"Profile: cni=calico networkPolicyEnforcement=on podCIDRs=10.244.0.0/16,10.245.0.0/16 ipBlockAppliesToPods=unknown",
		"Sources: finance/ledger@fedcba9, storefront/web@0123456",
		"Probe: agnhost connect, 5s timeout, from one pod of the source to every pod of the destination, on each declared TCP container port",
		"Not running: none",
		"",
	}
	if len(lines) < len(want) || !slices.Equal(lines[:len(want)], want) {
		t.Errorf("header lines\n%q\nwant\n%q", lines[:min(len(lines), len(want))], want)
	}
}

func TestReportHeaderOptionalParts(t *testing.T) {
	h := testConnHeader()
	h.LatestAttempt = &api.AnalysisRef{ID: 9, Status: model.AnalysisFailed}
	h.Profile.NetworkPolicyEnforcement = model.ToggleUnknown
	h.Profile.IPBlockAppliesToPods = model.ToggleOff
	h.NotRunning = []workload{testConnWorkload("payments", "payments-api", nil), testConnWorkload("web", "web", nil)}
	lines := testConnWrite(t, h, nil)
	want := []string{
		"Environment: lab",
		"Analysis: 7 (done, 2026-12-17T09:30:00Z)",
		"Latest attempt: 9 (failed)",
		"Profile: cni=calico networkPolicyEnforcement=unknown podCIDRs=10.244.0.0/16,10.245.0.0/16 ipBlockAppliesToPods=off",
		"Sources: finance/ledger@fedcba9, storefront/web@0123456",
		"Probe: agnhost connect, 5s timeout, from one pod of the source to every pod of the destination, on each declared TCP container port",
		"Not running: payments/payments-api, web/web",
		"",
	}
	if len(lines) < len(want) || !slices.Equal(lines[:len(want)], want) {
		t.Errorf("header lines\n%q\nwant\n%q", lines[:min(len(lines), len(want))], want)
	}

	h.Profile.IPBlockAppliesToPods = model.ToggleOn
	for _, l := range testConnWrite(t, h, nil) {
		if strings.HasPrefix(l, "Profile:") && !strings.HasSuffix(l, "ipBlockAppliesToPods=on") {
			t.Errorf("profile line %q, want ipBlockAppliesToPods=on", l)
		}
	}
}

func TestReportTable(t *testing.T) {
	lines := testConnWrite(t, testConnHeader(), testConnReportRows())
	i := slices.Index(lines, "")
	if i < 0 || len(lines) < i+6 {
		t.Fatalf("no table after the header: %q", lines)
	}
	table := lines[i+1:]
	wantHead := []string{"Source", "Destination", "Port", "Suiro", "Measured", "Result", "Reasons"}
	if got := testConnCells(table[0]); !slices.Equal(got, wantHead) {
		t.Errorf("table head %q, want %q", got, wantHead)
	}
	sep := testConnCells(table[1])
	if len(sep) != 7 {
		t.Fatalf("separator %q has %d cells, want 7", table[1], len(sep))
	}
	for _, c := range sep {
		if c == "" || strings.Trim(c, "-: ") != "" {
			t.Errorf("separator cell %q, want dashes", c)
		}
	}
	if len(table) != 2+3+1 {
		t.Fatalf("table has %d lines, want head, separator, 3 rows and the summary: %q", len(table), table)
	}

	type wantRow struct{ src, dst, port, suiro, measured, result, reasons string }
	wants := []wantRow{
		{"web/web", "payments/payments-api", "tcp/8080 (http)", "allow", "open", "agree", ""},
		{"web/web", "ledger/ledger", "tcp/9091", "placement", "open", "undetermined", "host-network,standalone-pod"},
		{"payments/payments-api", "ledger/ledger", "tcp/9090 (metrics)", "deny", "open", "differ", ""},
	}
	for n, w := range wants {
		cells := testConnCells(table[2+n])
		if len(cells) != 7 {
			t.Fatalf("row %d %q has %d cells, want 7", n, table[2+n], len(cells))
		}
		if !strings.HasSuffix(cells[0], w.src) || !strings.HasSuffix(cells[1], w.dst) {
			t.Errorf("row %d endpoints %q -> %q, want to end in %s -> %s", n, cells[0], cells[1], w.src, w.dst)
		}
		if cells[2] != w.port {
			t.Errorf("row %d port %q, want %q", n, cells[2], w.port)
		}
		if !strings.EqualFold(cells[3], w.suiro) {
			t.Errorf("row %d Suiro %q, want %q", n, cells[3], w.suiro)
		}
		if cells[4] != w.measured || cells[5] != w.result {
			t.Errorf("row %d measured/result %q/%q, want %q/%q", n, cells[4], cells[5], w.measured, w.result)
		}
		if w.reasons != "" && cells[6] != w.reasons {
			t.Errorf("row %d reasons %q, want %q", n, cells[6], w.reasons)
		}
	}
	if got, want := table[len(table)-1], "SUMMARY rows=3 agree=1 undetermined=1 differ=1 not-measured=0"; got != want {
		t.Errorf("last line %q, want %q", got, want)
	}
}

func TestReportWords(t *testing.T) {
	a := testConnWorkload("a", "a", nil)
	b := testConnWorkload("b", "b", nil)
	tests := []struct {
		name     string
		verdict  model.Verdict
		measured measurement
		suiro    string
		mWord    string
		rWord    string
	}{
		{"no path", "", open, "none", "open", "differ"},
		{"blocked agrees with deny", model.Deny, blocked, "deny", "blocked", "agree"},
		{"mixed", model.Allow, mixed, "allow", "mixed", "differ"},
		{"error", model.Allow, measureError, "allow", "error", "not-measured"},
		{"measured none", model.Allow, none, "allow", "none", "not-measured"},
		{"measured empty prints none", model.Allow, "", "allow", "none", ""},
		{"unknown", model.Unknown, blocked, "unknown", "blocked", "undetermined"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lines := testConnWrite(t, testConnHeader(), []row{{Source: a, Destination: b, Port: port{Number: 80}, Verdict: tc.verdict, Measured: tc.measured}})
			cells := testConnCells(lines[slices.Index(lines, "")+3])
			if !strings.EqualFold(cells[3], tc.suiro) || cells[4] != tc.mWord || (tc.rWord != "" && cells[5] != tc.rWord) {
				t.Errorf("Suiro/Measured/Result = %q/%q/%q, want %q/%q/%q", cells[3], cells[4], cells[5], tc.suiro, tc.mWord, tc.rWord)
			}
		})
	}
}

func TestReportSummaryCounts(t *testing.T) {
	a := testConnWorkload("a", "a", nil)
	b := testConnWorkload("b", "b", nil)
	mk := func(v model.Verdict, m measurement) row {
		return row{Source: a, Destination: b, Port: port{Number: 80}, Verdict: v, Measured: m}
	}
	rows := []row{
		mk(model.Allow, open), mk(model.Allow, open), mk(model.Deny, blocked),
		mk(model.Unknown, open), mk(model.Allow, blocked), mk(model.Deny, open),
		mk(model.Allow, none), mk(model.Allow, measureError), mk(model.Allow, none),
	}
	lines := testConnWrite(t, testConnHeader(), rows)
	if got, want := lines[len(lines)-1], "SUMMARY rows=9 agree=3 undetermined=1 differ=2 not-measured=3"; got != want {
		t.Errorf("summary %q, want %q", got, want)
	}
	if got, want := len(lines)-slices.Index(lines, "")-1, 2+9+1; got != want {
		t.Errorf("table has %d lines, want %d (head, separator, one per row in input order, summary)", got, want)
	}
}

func TestReportNoRows(t *testing.T) {
	lines := testConnWrite(t, testConnHeader(), nil)
	if got, want := lines[len(lines)-1], "SUMMARY rows=0 agree=0 undetermined=0 differ=0 not-measured=0"; got != want {
		t.Errorf("summary %q, want %q", got, want)
	}
}

func TestReportKeepsInputOrder(t *testing.T) {
	rows := testConnReportRows()
	slices.Reverse(rows)
	lines := testConnWrite(t, testConnHeader(), rows)
	table := lines[slices.Index(lines, "")+3:]
	for i, r := range rows {
		cells := testConnCells(table[i])
		if !strings.HasSuffix(cells[0], testConnName(r.Source)) || !strings.HasSuffix(cells[1], testConnName(r.Destination)) {
			t.Errorf("table row %d is %q -> %q, want %s -> %s", i, cells[0], cells[1], testConnName(r.Source), testConnName(r.Destination))
		}
	}
}
