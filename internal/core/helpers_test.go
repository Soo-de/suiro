package core_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

const (
	appSource     = model.SourceID("team/app")
	clusterSource = model.SourceID("cluster/lab")
)

// roomy returns limits no test input comes near.
func roomy() model.Limits {
	return model.Limits{
		Endpoints:           1 << 20,
		Rules:               1 << 20,
		PrefixesPerEndpoint: 1 << 20,
		PortRangesPerPair:   1 << 20,
		Evaluations:         1 << 30,
	}
}

func adapters() []core.Adapter { return []core.Adapter{k8s.New(), k8s.NewCluster()} }

// newAnalyzerWith returns an analyzer over the given adapters and limits and
// fails t when it cannot, a panic included.
func newAnalyzerWith(t testing.TB, a []core.Adapter, limits model.Limits) (analyzer core.Analyzer) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("NewAnalyzer panicked: %v", r)
		}
	}()
	analyzer, err := core.NewAnalyzer(a, sets.NewIntervalSpace, core.Options{Limits: limits})
	if err != nil {
		t.Fatalf("NewAnalyzer: %v", err)
	}
	if analyzer == nil {
		t.Fatal("NewAnalyzer returned a nil Analyzer and no error")
	}
	return analyzer
}

// try runs Analyze and turns a panic into a test failure.
func try(ctx context.Context, t testing.TB, an core.Analyzer, b model.Bundle) (a model.Analysis, err error) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Analyze panicked: %v", r)
		}
	}()
	return an.Analyze(ctx, b)
}

// analyzeLimits analyzes b under limits; the result must pass Validate.
func analyzeLimits(t testing.TB, b model.Bundle, limits model.Limits) testutil.Listed {
	t.Helper()
	a, err := try(context.Background(), t, newAnalyzerWith(t, adapters(), limits), b)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	l := testutil.List(t, a)
	if err := l.Validate(); err != nil {
		t.Fatalf("result does not validate: %v", err)
	}
	return l
}

func analyze(t testing.TB, b model.Bundle) testutil.Listed {
	t.Helper()
	return analyzeLimits(t, b, roomy())
}

// snap reads docs as the read of source.
func snap(t testing.TB, source model.SourceID, docs ...string) model.Snapshot {
	t.Helper()
	return testutil.Snapshot(t, model.ReadKey{Source: source}, "manifests.yaml", join(docs...))
}

func join(docs ...string) string { return strings.Join(docs, "\n---\n") }

// app builds a Bundle of one git source, registered on namespace "default",
// under profile.
func app(t testing.TB, profile model.ClusterProfile, docs ...string) model.Bundle {
	t.Helper()
	return testutil.NewBundle("lab").Profile(profile).
		Git(snap(t, appSource, docs...), "default").Build(t)
}

// run analyzes docs under the lab profile.
func run(t testing.TB, docs ...string) testutil.Listed {
	t.Helper()
	return analyze(t, app(t, testutil.LabProfile(), docs...))
}

func runWith(t testing.TB, profile model.ClusterProfile, docs ...string) testutil.Listed {
	t.Helper()
	return analyze(t, app(t, profile, docs...))
}

// deploy is a Deployment whose pods carry the label app=name plus labels, a
// YAML flow mapping body such as "tier: db", and whose container declares
// ports, a flow sequence body such as "{containerPort: 80, name: http}".
func deploy(namespace, name, labels, ports string) string {
	all := "app: " + name
	if labels != "" {
		all += ", " + labels
	}
	return fmt.Sprintf(`apiVersion: apps/v1
kind: Deployment
metadata: {name: %s, namespace: %s}
spec: {template: {metadata: {labels: {%s}}, spec: {containers: [{name: app, ports: [%s]}]}}}`,
		name, namespace, all, ports)
}

// hostDeploy is a Deployment on the node's network.
func hostDeploy(namespace, name string) string {
	return fmt.Sprintf(`apiVersion: apps/v1
kind: Deployment
metadata: {name: %s, namespace: %s}
spec: {template: {metadata: {labels: {app: %s}}, spec: {hostNetwork: true, containers: [{name: app}]}}}`,
		name, namespace, name)
}

// policy is a NetworkPolicy; spec is the YAML of its spec as a flow mapping
// body.
func policy(namespace, name, spec string) string {
	return fmt.Sprintf(`apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: %s, namespace: %s}
spec: {%s}`, name, namespace, spec)
}

// denyIngress and denyEgress isolate every pod of namespace with no rule.
func denyIngress(namespace string) string {
	return policy(namespace, "deny-ingress", "podSelector: {}, policyTypes: [Ingress]")
}

func denyEgress(namespace string) string {
	return policy(namespace, "deny-egress", "podSelector: {}, policyTypes: [Egress]")
}

// namespaceDoc is a Namespace object; labels is a flow mapping body.
func namespaceDoc(name, labels string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Namespace
metadata: {name: %s, labels: {%s}}`, name, labels)
}

// service is a Service selecting the pods whose app label is selected; ports
// is a flow sequence body.
func service(namespace, name, selected, ports string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Service
metadata: {name: %s, namespace: %s}
spec: {selector: {app: %s}, ports: [%s]}`, name, namespace, selected, ports)
}

func dep(namespace, name string) model.EndpointKey {
	return model.EndpointKey(model.NewObjectKey(model.KindDeployment, namespace, name))
}

// pairPaths returns the paths from source to destination in result order.
func pairPaths(a testutil.Listed, source, destination model.EndpointKey) []model.Path {
	var out []model.Path
	for _, p := range a.Paths {
		if p.Key.Source == source && p.Key.Destination == destination {
			out = append(out, p)
		}
	}
	return out
}

// at returns the one path from source to destination that covers the port.
func at(t testing.TB, a testutil.Listed, source, destination model.EndpointKey, protocol model.Protocol, port uint16) model.Path {
	t.Helper()
	var found []model.Path
	for _, p := range pairPaths(a, source, destination) {
		if p.Key.Ports.Protocol == protocol && p.Key.Ports.From <= port && port <= p.Key.Ports.To {
			found = append(found, p)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s → %s %s/%d: %d paths cover it, want 1", source, destination, protocol, port, len(found))
	}
	return found[0]
}

// want checks the verdict and the exact reasons of the path covering one
// port.
func want(t testing.TB, a testutil.Listed, source, destination model.EndpointKey, protocol model.Protocol, port uint16,
	verdict model.Verdict, reasons ...model.ReasonCode) {
	t.Helper()
	p := at(t, a, source, destination, protocol, port)
	if p.Verdict != verdict || !slices.Equal(p.Reasons, reasons) {
		t.Errorf("%s: verdict %s reasons %v, want %s %v", p.Key, p.Verdict, p.Reasons, verdict, reasons)
	}
}

func wantTCP(t testing.TB, a testutil.Listed, source, destination model.EndpointKey, port uint16,
	verdict model.Verdict, reasons ...model.ReasonCode) {
	t.Helper()
	want(t, a, source, destination, model.ProtocolTCP, port, verdict, reasons...)
}

// wantAll checks every path of the pair, which must exist.
func wantAll(t testing.TB, a testutil.Listed, source, destination model.EndpointKey,
	verdict model.Verdict, reasons ...model.ReasonCode) {
	t.Helper()
	paths := pairPaths(a, source, destination)
	if len(paths) == 0 {
		t.Errorf("%s → %s: no paths", source, destination)
	}
	for _, p := range paths {
		if p.Verdict != verdict || !slices.Equal(p.Reasons, reasons) {
			t.Errorf("%s: verdict %s reasons %v, want %s %v", p.Key, p.Verdict, p.Reasons, verdict, reasons)
		}
	}
}

// ranges writes the port ranges of the pair's paths, "tcp/0-79=deny".
func ranges(a testutil.Listed, source, destination model.EndpointKey) []string {
	var out []string
	for _, p := range pairPaths(a, source, destination) {
		r := p.Key.Ports
		out = append(out, fmt.Sprintf("%s/%d-%d=%s", r.Protocol, r.From, r.To, p.Verdict))
	}
	return out
}

func endpoint(t testing.TB, a testutil.Listed, key model.EndpointKey) model.Endpoint {
	t.Helper()
	for _, e := range a.Endpoints {
		if e.Key == key {
			return e
		}
	}
	t.Fatalf("no endpoint %s", key)
	return model.Endpoint{}
}

// problems returns the problems of a with the reason.
func problems(a testutil.Listed, reason model.ReasonCode) []model.Problem {
	var out []model.Problem
	for _, p := range a.Problems {
		if p.Reason == reason {
			out = append(out, p)
		}
	}
	return out
}
