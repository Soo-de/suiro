package core_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The expected details follow the frozen docs of core.Analyzer and
// model.PathDetail, and the Kubernetes documentation for what a step allows.

// tryExplain runs Explain and turns a panic into a test failure.
func tryExplain(ctx context.Context, t testing.TB, an core.Analyzer, b model.Bundle,
	k model.PathKey) (d model.PathDetail, err error) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Explain panicked: %v", r)
		}
	}()
	return an.Explain(ctx, b, k)
}

func explainLimits(t testing.TB, b model.Bundle, limits model.Limits, k model.PathKey) model.PathDetail {
	t.Helper()
	d, err := tryExplain(context.Background(), t, newAnalyzerWith(t, adapters(), limits), b, k)
	if err != nil {
		t.Fatalf("Explain(%s): %v", k, err)
	}
	return d
}

func pathKey(source, destination model.EndpointKey, protocol model.Protocol, from, to uint16) model.PathKey {
	return model.PathKey{Source: source, Destination: destination,
		Ports: model.PortRange{Protocol: protocol, From: from, To: to}}
}

// kleene is the strong Kleene AND of the steps.
func kleene(gates []model.GateResult) model.Outcome {
	out := model.Pass
	for _, g := range gates {
		switch g.Outcome {
		case model.Block:
			return model.Block
		case model.Undetermined:
			out = model.Undetermined
		}
	}
	return out
}

// outcomeOf is the outcome the summary p gives its class pair i.
func outcomeOf(p model.Path, i int) model.Outcome {
	if p.Outcomes != "" {
		switch p.Outcomes[i] {
		case 'P':
			return model.Pass
		case 'B':
			return model.Block
		}
		return model.Undetermined
	}
	switch p.Verdict {
	case model.Allow:
		return model.Pass
	case model.Deny:
		return model.Block
	}
	return model.Undetermined
}

func compareRule(p, q model.RuleRef) int {
	back := func(r model.RuleRef) int {
		if r.Return {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(p.Gate, q.Gate), cmp.Compare(p.Origin.Locator, q.Origin.Locator),
		cmp.Compare(back(p), back(q)))
}

func compareMapping(p, q model.MappingRef) int {
	return cmp.Or(cmp.Compare(p.Gate, q.Gate), cmp.Compare(p.Mapping.Protocol, q.Mapping.Protocol),
		cmp.Compare(p.Mapping.Port, q.Mapping.Port))
}

// strictlySorted reports whether s is sorted with no two entries tied.
func strictlySorted[T any](s []T, compare func(T, T) int) bool {
	for i := 1; i < len(s); i++ {
		if compare(s[i-1], s[i]) >= 0 {
			return false
		}
	}
	return true
}

// inputCovered reports whether a reason makes every class pair Undetermined
// whatever its steps say.
func inputCovered(reasons []model.ReasonCode) bool {
	return slices.ContainsFunc(reasons, func(r model.ReasonCode) bool {
		return model.LevelOf(r) == model.LevelInput || r == model.ReasonAnalysisLimit
	})
}

// checkDetail checks that d agrees with the summary p of analysis a and
// holds the invariants every PathDetail has.
func checkDetail(t testing.TB, a model.Analysis, p model.Path, d model.PathDetail) {
	t.Helper()
	if d.Key != p.Key || d.Verdict != p.Verdict || !slices.Equal(d.Reasons, p.Reasons) {
		t.Errorf("detail %s %s %v, summary %s %s %v", d.Key, d.Verdict, d.Reasons, p.Key, p.Verdict, p.Reasons)
	}
	source, destination := endpoint(t, a, p.Key.Source), endpoint(t, a, p.Key.Destination)
	if n := len(source.Classes) * len(destination.Classes); len(d.Classes) != n {
		t.Errorf("%s: %d class results, want %d", p.Key, len(d.Classes), n)
		return
	}
	var members []model.GateID
	for i, c := range d.Classes {
		pair := model.ClassPair{
			Source:      source.Classes[i/len(destination.Classes)],
			Destination: destination.Classes[i%len(destination.Classes)],
		}
		if !reflect.DeepEqual(c.Pair, pair) {
			t.Errorf("%s class %d: pair %+v, want %+v", p.Key, i, c.Pair, pair)
		}
		if want := outcomeOf(p, i); c.Outcome != want {
			t.Errorf("%s class %d: outcome %s, summary says %s", p.Key, i, c.Outcome, want)
		}
		if c.Gates == nil {
			t.Errorf("%s class %d: nil Gates", p.Key, i)
		}
		if !inputCovered(d.Reasons) && c.Outcome != kleene(c.Gates) {
			t.Errorf("%s class %d: outcome %s, its steps give %s", p.Key, i, c.Outcome, kleene(c.Gates))
		}
		for _, g := range c.Gates {
			if g.Gate.Members == nil || !slices.IsSorted(g.Gate.Members) {
				t.Errorf("%s: members %#v are nil or unsorted", p.Key, g.Gate.Members)
			}
			if (g.Outcome == model.Undetermined) != (g.Reason != "") {
				t.Errorf("%s: step %+v: Reason is set exactly when Undetermined", p.Key, g)
			}
			if kleene(c.Gates) == model.Undetermined && g.Outcome == model.Undetermined &&
				!slices.Contains(d.Reasons, g.Reason) {
				t.Errorf("%s: step reason %s is not among %v", p.Key, g.Reason, d.Reasons)
			}
			if !strictlySorted(g.Rules, compareRule) {
				t.Errorf("%s: rules unsorted or repeated: %+v", p.Key, g.Rules)
			}
			if !slices.IsSortedFunc(g.Mappings, compareMapping) {
				t.Errorf("%s: mappings unsorted: %+v", p.Key, g.Mappings)
			}
			if g.TranslatedTo != nil || g.Gate.Redacted || len(g.Gate.Owners) != 0 {
				t.Errorf("%s: core set owners, redaction or a translation: %+v", p.Key, g)
			}
			for _, m := range g.Gate.Members {
				if !strings.HasPrefix(string(m), "endpoint:") {
					members = append(members, m)
				}
			}
		}
	}
	slices.Sort(members)
	members = slices.Compact(members)
	var origins []model.GateID
	for _, o := range d.GateOrigins {
		origins = append(origins, o.ID)
	}
	if !slices.Equal(origins, members) {
		t.Errorf("%s: gate origins %v, want one per member %v", p.Key, origins, members)
	}
	if len(members) == 0 && d.GateOrigins != nil {
		t.Errorf("%s: GateOrigins %#v, want nil", p.Key, d.GateOrigins)
	}
}

// agree explains every step-th path of the analysis of b and checks it
// against its summary.
func agree(t testing.TB, b model.Bundle, limits model.Limits, step int) {
	t.Helper()
	an := newAnalyzerWith(t, adapters(), limits)
	a := analyzeLimits(t, b, limits)
	if len(a.Paths) == 0 {
		t.Fatal("no paths")
	}
	for i := 0; i < len(a.Paths); i += step {
		d, err := tryExplain(context.Background(), t, an, b, a.Paths[i].Key)
		if err != nil {
			t.Fatalf("Explain(%s): %v", a.Paths[i].Key, err)
		}
		checkDetail(t, a, a.Paths[i], d)
		if t.Failed() {
			t.FailNow()
		}
	}
}

func TestExplainAgreesWithAnalyze(t *testing.T) {
	t.Run("busy", func(t *testing.T) { agree(t, busy(t), roomy(), 7) })
	t.Run("busy under limits", func(t *testing.T) {
		agree(t, busy(t), model.Limits{Endpoints: 25, Rules: 1000, PrefixesPerEndpoint: 3,
			PortRangesPerPair: 4, Evaluations: 900}, 7)
	})
	t.Run("services, policies and special endpoints", func(t *testing.T) {
		agree(t, app(t, testutil.LabProfile(), clientServer(
			barePod("default", "lone"), hostDeploy("default", "agent"),
			service("default", "api", "server", "{port: 80, targetPort: 8080}"),
			ingressPorts("default", "in", "server", "{port: 8080}"),
			egressTo("out", "{cidr: 10.0.0.0/24}"),
		)...), roomy(), 1)
	})
}

func TestExplainNoPath(t *testing.T) {
	b := twoWorkloads(t, intoB())
	a, bk := dep("default", "a"), limitB
	an := newAnalyzerWith(t, adapters(), roomy())
	const tcp, udp = model.ProtocolTCP, model.ProtocolUDP
	// The paths of a → b are tcp/0-79, tcp/80, tcp/81-65535 and udp/0-65535.
	if d := explainLimits(t, b, roomy(), pathKey(a, bk, tcp, 0, 79)); d.Verdict != model.Deny {
		t.Fatalf("control path: %+v", d)
	}
	private, internet, local := model.EndpointExternalPrivate, model.EndpointInternet, model.EndpointLinkLocal
	for name, k := range map[string]model.PathKey{
		"unknown source":                 pathKey(dep("default", "nobody"), bk, tcp, 80, 80),
		"unknown destination":            pathKey(a, dep("default", "nobody"), tcp, 0, 65535),
		"workload to itself":             pathKey(bk, bk, tcp, 0, 65535),
		"internet to itself":             pathKey(internet, internet, tcp, 0, 65535),
		"network to network":             pathKey(internet, private, tcp, 0, 65535),
		"network to link-local":          pathKey(private, local, tcp, 0, 65535),
		"from link-local":                pathKey(local, a, tcp, 0, 65535),
		"sub-range":                      pathKey(a, bk, tcp, 0, 78),
		"sub-range of one port":          pathKey(a, bk, tcp, 81, 81),
		"superset":                       pathKey(a, bk, tcp, 0, 80),
		"every port of a split protocol": pathKey(a, bk, tcp, 0, 65535),
		"across two paths":               pathKey(a, bk, tcp, 79, 81),
		"other protocol":                 pathKey(a, bk, udp, 80, 80),
		"protocol all":                   pathKey(a, bk, model.Protocol("all"), 0, 65535),
		"no protocol":                    pathKey(a, bk, "", 0, 65535),
		"reversed range":                 pathKey(a, bk, tcp, 79, 0),
		"empty key":                      {},
	} {
		t.Run(name, func(t *testing.T) {
			d, err := tryExplain(context.Background(), t, an, b, k)
			if !errors.Is(err, core.ErrNoPath) {
				t.Fatalf("error %v, want ErrNoPath", err)
			}
			if !strings.HasPrefix(err.Error(), "core: explain: ") {
				t.Errorf("error %q is not wrapped as core: explain", err)
			}
			if !reflect.DeepEqual(d, model.PathDetail{}) {
				t.Errorf("a detail came with the error: %+v", d)
			}
		})
	}
}

// Explain fails as Analyze does, before it looks at the key.
func TestExplainCannotRun(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	adapterFailure := errors.New("adapter failure")

	awsBundle := func(t *testing.T) model.Bundle {
		return testutil.NewBundle("lab").
			AWS(model.Snapshot{Key: model.ReadKey{Source: "aws/lab"}, ContractVersion: model.ContractVersion,
				Digest: "sha256:0000", Objects: []model.Object{}}).
			Build(t)
	}
	changed := func(change func(*model.Bundle)) func(*testing.T) model.Bundle {
		return func(t *testing.T) model.Bundle {
			b := plainBundle(t)
			change(&b)
			return b
		}
	}
	tests := []struct {
		name     string
		ctx      context.Context
		adapters []core.Adapter
		bundle   func(t *testing.T) model.Bundle
		is       error
	}{
		{name: "schema version", is: core.ErrVersion,
			bundle: changed(func(b *model.Bundle) { b.SchemaVersion++ })},
		{name: "algorithm version", is: core.ErrVersion,
			bundle: changed(func(b *model.Bundle) { b.AlgorithmVersion = 0 })},
		{name: "version before context", ctx: canceled, is: core.ErrVersion,
			bundle: changed(func(b *model.Bundle) { b.SchemaVersion++ })},
		{name: "canceled", ctx: canceled, is: context.Canceled, bundle: plainBundle},
		{name: "expired", ctx: expired, is: context.DeadlineExceeded, bundle: plainBundle},
		{name: "aws source", bundle: awsBundle},
		{name: "source of a kind no adapter reads", adapters: []core.Adapter{k8s.NewCluster()}, bundle: plainBundle},
		{name: "adapter error", is: adapterFailure,
			adapters: []core.Adapter{fakeAdapter{err: adapterFailure}}, bundle: plainBundle},
		{name: "invalid fragment", adapters: []core.Adapter{fakeAdapter{change: func(f *model.Fragment) {
			f.Gates = append(f.Gates, model.Gate{ID: "broken", Layer: model.LayerKubernetes, Type: model.GateTransform})
		}}}, bundle: plainBundle},
		{name: "before side", bundle: changed(func(b *model.Bundle) {
			b.Before = &model.Analysis{ID: 3, SchemaVersion: model.SchemaVersion,
				AlgorithmVersion: model.AlgorithmVersion}
		})},
		{name: "forbidden rules", bundle: changed(func(b *model.Bundle) {
			b.Rules = model.RuleSet{Version: 1, Forbidden: []model.Expectation{{
				ID: "no-internet", Kind: model.ExpectForbidden, Name: "no internet",
				Sources:      model.EndpointSelector{Internet: true},
				Destinations: model.EndpointSelector{All: true},
				Ports:        []model.PortRange{model.AllPorts()},
			}}}
		})},
		{name: "hygiene rules", bundle: changed(func(b *model.Bundle) {
			b.Rules = model.RuleSet{Version: 1, Hygiene: []model.HygieneRule{{
				ID: "host", Name: "host network", Check: model.CheckHostNetworkPod,
			}}}
		})},
	}
	keys := map[string]model.PathKey{
		"a path":  pathKey(dep("default", "web"), model.EndpointInternet, model.ProtocolTCP, 0, 65535),
		"no path": {},
	}
	for _, tt := range tests {
		for which, k := range keys {
			t.Run(tt.name+", "+which, func(t *testing.T) {
				ctx, list := tt.ctx, tt.adapters
				if ctx == nil {
					ctx = context.Background()
				}
				if list == nil {
					list = adapters()
				}
				d, err := tryExplain(ctx, t, newAnalyzerWith(t, list, roomy()), tt.bundle(t), k)
				if err == nil {
					t.Fatal("no error")
				}
				if tt.is != nil && !errors.Is(err, tt.is) {
					t.Errorf("error %v is not %v", err, tt.is)
				}
				if errors.Is(err, core.ErrNoPath) {
					t.Errorf("error %v is ErrNoPath", err)
				}
				if !strings.HasPrefix(err.Error(), "core: explain: ") {
					t.Errorf("error %q is not wrapped as core: explain", err)
				}
				if !reflect.DeepEqual(d, model.PathDetail{}) {
					t.Errorf("a detail came with the error: %+v", d)
				}
			})
		}
	}
}

func TestExplainDeterministicAndLeavesTheBundleAlone(t *testing.T) {
	previous := runtime.GOMAXPROCS(0)
	defer runtime.GOMAXPROCS(previous)
	b, untouched := busy(t), busy(t)
	a := analyze(t, b)
	an := newAnalyzerWith(t, adapters(), roomy())
	for i := 0; i < len(a.Paths); i += 97 {
		var first []byte
		for run, procs := range []int{1, 8, 1, 8} {
			runtime.GOMAXPROCS(procs)
			d, err := tryExplain(context.Background(), t, an, b, a.Paths[i].Key)
			if err != nil {
				t.Fatalf("Explain(%s): %v", a.Paths[i].Key, err)
			}
			got, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			if first == nil {
				first = got
			} else if !bytes.Equal(first, got) {
				t.Fatalf("%s: run %d with GOMAXPROCS %d differs", a.Paths[i].Key, run, procs)
			}
		}
	}
	if !reflect.DeepEqual(b, untouched) {
		t.Error("Explain changed its Bundle")
	}
}

// npID is the GateID of a NetworkPolicy of namespace "default".
func npID(name string, d model.Direction) model.GateID {
	return model.GateID("k8s:networking.k8s.io/NetworkPolicy/default/" + name + "#" + string(d))
}

func svcID(name string) model.GateID { return model.GateID("k8s:core/Service/default/" + name) }

func ids(list ...model.GateID) []model.GateID { return list }

// rule names a deciding rule by its gate and locator.
func rule(gate model.GateID, locator string) model.RuleRef {
	return model.RuleRef{Gate: gate, Origin: model.Origin{Locator: locator}}
}

// filter is the Kubernetes filter step of one direction.
func filter(d model.Direction, outcome model.Outcome, reason model.ReasonCode, members []model.GateID,
	rules ...model.RuleRef) model.GateResult {
	if members == nil {
		members = []model.GateID{}
	}
	return model.GateResult{
		Gate:    model.GateRef{Layer: model.LayerKubernetes, Type: model.GateFilter, Direction: d, Members: members},
		Outcome: outcome, Reason: reason, Rules: rules,
	}
}

// openStep is the step of a direction in which no policy selects the target.
func openStep(d model.Direction) model.GateResult { return filter(d, model.Pass, "", nil) }

func endpointStep(key model.EndpointKey, reason model.ReasonCode) model.GateResult {
	return filter("", model.Undetermined, reason, ids(model.GateID("endpoint:"+string(key))))
}

func serviceStep(members []model.GateID, mappings ...model.MappingRef) model.GateResult {
	return model.GateResult{
		Gate:    model.GateRef{Layer: model.LayerKubernetes, Type: model.GateTransform, Members: members},
		Outcome: model.Pass, Mappings: mappings,
	}
}

// mapping is a TCP Service port with its resolved target port.
func mapping(service, name string, port, target uint16, targetName string) model.MappingRef {
	return model.MappingRef{Gate: svcID(service), Mapping: model.PortMapping{
		Name: name, Protocol: model.ProtocolTCP, Port: port, TargetPort: target, TargetPortName: targetName}}
}

// bare reduces every rule's origin to its locator, after checking that it
// names a file and line, and writes empty rules and mappings as nil.
func bare(t testing.TB, gates []model.GateResult) []model.GateResult {
	t.Helper()
	out := []model.GateResult{}
	for _, g := range gates {
		var rules []model.RuleRef
		for _, r := range g.Rules {
			if r.Origin.Source == "" || r.Origin.File == "" || r.Origin.Line == 0 {
				t.Errorf("rule %+v does not say where it is declared", r)
			}
			r.Origin = model.Origin{Locator: r.Origin.Locator}
			rules = append(rules, r)
		}
		g.Rules = rules
		if len(g.Mappings) == 0 {
			g.Mappings = nil
		}
		out = append(out, g)
	}
	return out
}

// explainAt explains the one path of b covering the port and checks it
// against its summary.
func explainAt(t testing.TB, b model.Bundle, source, destination model.EndpointKey, protocol model.Protocol,
	port uint16) model.PathDetail {
	t.Helper()
	a := analyze(t, b)
	p := at(t, a, source, destination, protocol, port)
	d := explainLimits(t, b, roomy(), p.Key)
	checkDetail(t, a, p, d)
	return d
}

// wantSteps checks the steps of the TCP path covering the port, which has one
// class pair.
func wantSteps(t testing.TB, b model.Bundle, source, destination model.EndpointKey, port uint16,
	expected ...model.GateResult) {
	t.Helper()
	d := explainAt(t, b, source, destination, model.ProtocolTCP, port)
	if len(d.Classes) != 1 {
		t.Fatalf("%s: %d classes, want 1", d.Key, len(d.Classes))
	}
	if got := bare(t, d.Classes[0].Gates); !reflect.DeepEqual(got, expected) {
		t.Errorf("%s steps:\n got %+v\nwant %+v", d.Key, got, expected)
	}
}

func lab(t testing.TB, docs ...string) model.Bundle {
	t.Helper()
	return app(t, testutil.LabProfile(), docs...)
}

func TestExplainFilterSteps(t *testing.T) {
	in, eg := model.Ingress, model.Egress

	t.Run("no policy", func(t *testing.T) {
		b := lab(t, clientServer()...)
		wantSteps(t, b, client, server, 80, openStep(eg), openStep(in))
		wantSteps(t, b, client, model.EndpointInternet, 80, openStep(eg))
		wantSteps(t, b, model.EndpointInternet, server, 80, openStep(in))
		out, err := json.Marshal(explainAt(t, b, client, server, model.ProtocolTCP, 80))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(out, []byte(`"members":[]`)) || bytes.Contains(out, []byte("null")) ||
			bytes.Contains(out, []byte("gateOrigins")) {
			t.Errorf("JSON %s, want empty member lists and no gate origins", out)
		}
	})
	t.Run("one allowing policy and a block", func(t *testing.T) {
		b := lab(t, clientServer(ingressPorts("default", "in", "server", "{port: 80}"))...)
		member := ids(npID("in", in))
		wantSteps(t, b, client, server, 80, openStep(eg),
			filter(in, model.Pass, "", member, rule(npID("in", in), "spec.ingress[0]")))
		wantSteps(t, b, client, server, 81, openStep(eg), filter(in, model.Block, "", member))
	})
	t.Run("every allowing rule of both directions", func(t *testing.T) {
		b := lab(t, clientServer(
			policy("default", "b", "podSelector: {matchLabels: {app: server}}, policyTypes: [Ingress], "+
				"ingress: [{ports: [{port: 80}]}, {ports: [{port: 90}]}, "+
				"{from: [{podSelector: {}}], ports: [{port: 80}]}]"),
			ingressPorts("default", "a", "server", "{port: 80}"),
			egressPorts("default", "out", "client", "{port: 80}, {port: 90}"),
		)...)
		wantSteps(t, b, client, server, 80,
			filter(eg, model.Pass, "", ids(npID("out", eg)), rule(npID("out", eg), "spec.egress[0]")),
			filter(in, model.Pass, "", ids(npID("a", in), npID("b", in)),
				rule(npID("a", in), "spec.ingress[0]"),
				rule(npID("b", in), "spec.ingress[0]"),
				rule(npID("b", in), "spec.ingress[2]")))
	})
	t.Run("rules matching part of a merged range", func(t *testing.T) {
		b := lab(t, clientServer(
			ingressPorts("default", "a", "server", "{port: 80}"),
			ingressPorts("default", "b", "server", "{port: 81}"),
		)...)
		d := explainAt(t, b, client, server, model.ProtocolTCP, 80)
		if d.Key.Ports.From != 80 || d.Key.Ports.To != 81 {
			t.Fatalf("path %s, want the merged range 80-81", d.Key)
		}
		wantSteps(t, b, client, server, 81, openStep(eg),
			filter(in, model.Pass, "", ids(npID("a", in), npID("b", in)),
				rule(npID("a", in), "spec.ingress[0]"), rule(npID("b", in), "spec.ingress[0]")))
	})
}

// undeterminedRules is a server whose ingress rules are undetermined for two
// reasons toward the worker of namespace jobs, whose labels nothing declares.
func undeterminedRules(t testing.TB, more ...string) model.Bundle {
	t.Helper()
	return lab(t, append([]string{
		deploy("default", "server", "", ""), deploy("jobs", "worker", "", ""),
		ingressFrom("default", "block", "server", "{ipBlock: {cidr: 10.0.0.0/8}}"),
		ingressFrom("default", "labels", "server", "{namespaceSelector: {matchLabels: {team: x}}}"),
		ingressFrom("default", "nobody", "server", "{podSelector: {matchLabels: {app: nobody}}}"),
	}, more...)...)
}

func TestExplainUndeterminedRules(t *testing.T) {
	in, eg, worker := model.Ingress, model.Egress, dep("jobs", "worker")
	block, labels, nobody := npID("block", in), npID("labels", in), npID("nobody", in)

	t.Run("two reasons", func(t *testing.T) {
		b := undeterminedRules(t)
		wantSteps(t, b, worker, server, 80, openStep(eg),
			filter(in, model.Undetermined, model.ReasonIPBlockPodMatchUnknown, ids(block, labels, nobody),
				rule(block, "spec.ingress[0]"), rule(labels, "spec.ingress[0]")))
		d := explainAt(t, b, worker, server, model.ProtocolTCP, 80)
		want := []model.ReasonCode{model.ReasonIPBlockPodMatchUnknown, model.ReasonNamespaceLabelsUnknown}
		if !slices.Equal(d.Reasons, want) {
			t.Errorf("reasons %v, want %v", d.Reasons, want)
		}
	})
	t.Run("an allowing rule beside them", func(t *testing.T) {
		b := undeterminedRules(t, ingressPorts("default", "web", "server", "{port: 80}"))
		web := npID("web", in)
		wantSteps(t, b, worker, server, 80, openStep(eg),
			filter(in, model.Pass, "", ids(block, labels, nobody, web), rule(web, "spec.ingress[0]")))
	})
}

func TestExplainOverrides(t *testing.T) {
	in, eg := model.Ingress, model.Egress
	allow := ingressPorts("default", "in", "server", "{port: 80}")
	member := ids(npID("in", in))

	t.Run("enforcement off", func(t *testing.T) {
		p := testutil.LabProfile()
		p.NetworkPolicyEnforcement = model.ToggleOff
		b := app(t, p, clientServer(allow)...)
		wantSteps(t, b, client, server, 80, openStep(eg), filter(in, model.Pass, "", member))
	})
	t.Run("enforcement unknown", func(t *testing.T) {
		p := testutil.LabProfile()
		p.NetworkPolicyEnforcement = model.ToggleUnknown
		b := app(t, p, clientServer(allow)...)
		wantSteps(t, b, client, server, 80, openStep(eg),
			filter(in, model.Pass, "", member, rule(npID("in", in), "spec.ingress[0]")))
		wantSteps(t, b, client, server, 81, openStep(eg),
			filter(in, model.Undetermined, model.ReasonPolicyEnforcementUnknown, member))
	})
	t.Run("host network", func(t *testing.T) {
		agent := dep("default", "agent")
		b := lab(t, clientServer(hostDeploy("default", "agent"),
			ingressPorts("default", "in", "agent", "{port: 80}"))...)
		wantSteps(t, b, client, agent, 80, openStep(eg),
			filter(in, model.Undetermined, model.ReasonHostNetwork, member))
	})
	t.Run("unsupported policy kind", func(t *testing.T) {
		b := lab(t, deploy("calico", "c", "", ""), deploy("calico", "d", "", ""), calico,
			policy("calico", "in", "podSelector: {matchLabels: {app: d}}, policyTypes: [Ingress], ingress: [{}]"))
		wantSteps(t, b, dep("calico", "c"), dep("calico", "d"), 80,
			filter(eg, model.Undetermined, model.ReasonPolicyKindUnsupported, nil),
			filter(in, model.Undetermined, model.ReasonPolicyKindUnsupported,
				ids("k8s:networking.k8s.io/NetworkPolicy/calico/in#ingress")))
	})
	t.Run("service port mismatch", func(t *testing.T) {
		p := testutil.LabProfile()
		p.CNI = "vpc-cni"
		b := app(t, p, clientServer(
			service("default", "api", "server", "{port: 80, targetPort: 8080}"),
			egressPorts("default", "out", "client", "{port: 8080}"), allow)...)
		// The ingress policy admits port 80 only, so it blocks whatever the
		// egress step is.
		wantSteps(t, b, client, server, 8080,
			serviceStep(ids(svcID("api")), mapping("api", "", 80, 8080, "")),
			filter(eg, model.Undetermined, model.ReasonServicePortMismatch, ids(npID("out", eg))),
			filter(in, model.Block, "", member))
	})
}

func TestExplainEndpointSteps(t *testing.T) {
	in, eg := model.Ingress, model.Egress
	lone, other := podKey("default", "lone"), podKey("default", "other")
	b := lab(t, deploy("default", "server", "", ""), barePod("default", "lone"), barePod("default", "other"),
		`apiVersion: v1
kind: Service
metadata: {name: public, namespace: default}
spec: {type: LoadBalancer, selector: {app: lone}, ports: [{port: 80}]}`)
	public := serviceStep(ids(svcID("public")), mapping("public", "", 80, 80, ""))
	standalone := model.ReasonStandalonePod

	// Every path here covers all ports, port 80 included.
	wantSteps(t, b, model.EndpointInternet, lone, 80,
		public, openStep(in), endpointStep(lone, model.ReasonAWSControllerEffect))
	wantSteps(t, b, lone, server, 80, endpointStep(lone, standalone), openStep(eg), openStep(in))
	wantSteps(t, b, server, lone, 80, public, openStep(eg), openStep(in), endpointStep(lone, standalone))
	wantSteps(t, b, other, lone, 80, endpointStep(other, standalone), public, openStep(eg), openStep(in),
		endpointStep(lone, standalone))
	wantSteps(t, b, lone, model.EndpointInternet, 80, endpointStep(lone, standalone), openStep(eg))

	d := explainAt(t, b, model.EndpointInternet, lone, model.ProtocolTCP, 80)
	want := []model.ReasonCode{model.ReasonAWSControllerEffect, standalone}
	if !slices.Equal(d.Reasons, want) {
		t.Errorf("reasons %v, want %v", d.Reasons, want)
	}
}

func TestExplainServiceStep(t *testing.T) {
	in, eg := model.Ingress, model.Egress
	both := ids(svcID("alt"), svcID("api"))

	t.Run("only the mappings into the range", func(t *testing.T) {
		b := lab(t, deploy("default", "client", "", ""),
			deploy("default", "server", "", "{containerPort: 8080, name: http}"),
			service("default", "api", "server", "{port: 80, targetPort: http}"),
			service("default", "alt", "server", "{port: 8000, targetPort: 9000}"),
			ingressPorts("default", "in", "server", "{port: 8080}, {port: 7000}, {port: 9000}"))
		member := ids(npID("in", in))
		allowed := filter(in, model.Pass, "", member, rule(npID("in", in), "spec.ingress[0]"))
		api, alt := mapping("api", "", 80, 8080, "http"), mapping("alt", "", 8000, 9000, "")
		wantSteps(t, b, client, server, 8080, serviceStep(both, api), openStep(eg), allowed)
		wantSteps(t, b, client, server, 9000, serviceStep(both, alt), openStep(eg), allowed)
		wantSteps(t, b, model.EndpointInternet, server, 8080, serviceStep(both, api), allowed)
		wantSteps(t, b, client, server, 7000, openStep(eg), allowed)
		wantSteps(t, b, client, server, 80, openStep(eg), filter(in, model.Block, "", member))
	})
	t.Run("every mapping of an uncut range, and no other protocol", func(t *testing.T) {
		b := lab(t, clientServer(
			service("default", "api", "server",
				"{name: b, port: 81, targetPort: 8081}, {name: a, port: 80, targetPort: 8080}"),
			service("default", "alt", "server", "{port: 90}"))...)
		wantSteps(t, b, client, server, 1,
			serviceStep(both, mapping("alt", "", 90, 90, ""), mapping("api", "a", 80, 8080, ""),
				mapping("api", "b", 81, 8081, "")),
			openStep(eg), openStep(in))
		d := explainAt(t, b, client, server, model.ProtocolUDP, 80)
		if got := bare(t, d.Classes[0].Gates); !reflect.DeepEqual(got, []model.GateResult{openStep(eg), openStep(in)}) {
			t.Errorf("udp steps %+v, want no Service step", got)
		}
		// A path to a network endpoint has none.
		wantSteps(t, b, server, model.EndpointInternet, 80, openStep(eg))
	})
	t.Run("undeclared target port name", func(t *testing.T) {
		b := lab(t, clientServer(service("default", "api", "server", "{port: 80, targetPort: nothing}"))...)
		wantSteps(t, b, client, server, 80, openStep(eg), openStep(in))
	})
	t.Run("each destination's own target port", func(t *testing.T) {
		b := lab(t, namedPorts(`apiVersion: v1
kind: Service
metadata: {name: group, namespace: default}
spec: {selector: {group: g}, ports: [{port: 80, targetPort: http}]}`)...)
		for name, port := range map[string]uint16{"a": 8080, "b": 8081} {
			wantSteps(t, b, client, dep("default", name), port,
				serviceStep(ids(svcID("group")), mapping("group", "", 80, port, "http")), openStep(eg), openStep(in))
		}
	})
}

func TestExplainGateOrigins(t *testing.T) {
	b := lab(t, clientServer(
		service("default", "api", "server", "{port: 8080}"),
		egressPorts("default", "out", "client", "{port: 8080}"),
		ingressPorts("default", "in", "server", "{port: 8080}"),
		ingressPorts("default", "unrelated", "client", "{port: 1}"),
	)...)
	fragment, err := k8s.New().Translate(context.Background(), b.Snapshots[0])
	if err != nil {
		t.Fatal(err)
	}
	var expected []model.GateOrigin
	for _, id := range ids(svcID("api"), npID("in", model.Ingress), npID("out", model.Egress)) {
		i := slices.IndexFunc(fragment.Gates, func(g model.Gate) bool { return g.ID == id })
		if i < 0 {
			t.Fatalf("the adapter has no gate %s", id)
		}
		g := fragment.Gates[i]
		expected = append(expected, model.GateOrigin{ID: g.ID, Object: g.Object, Origin: g.Origin})
	}
	d := explainAt(t, b, client, server, model.ProtocolTCP, 8080)
	if !reflect.DeepEqual(d.GateOrigins, expected) {
		t.Errorf("gate origins %+v, want %+v", d.GateOrigins, expected)
	}
}

func TestExplainInputCoveredPath(t *testing.T) {
	b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
		Git(snap(t, appSource, clientServer(denyIngress("default"))...), "default").
		Problem(model.Problem{Reason: model.ReasonRenderFailed, Subject: string(appSource)}).Build(t)
	d := explainAt(t, b, client, server, model.ProtocolTCP, 80)
	if d.Verdict != model.Unknown || len(d.Classes) != 1 || d.Classes[0].Outcome != model.Undetermined {
		t.Fatalf("detail %+v, want unknown", d)
	}
	want := []model.GateResult{openStep(model.Egress),
		filter(model.Ingress, model.Block, "", ids(npID("deny-ingress", model.Ingress)))}
	if got := bare(t, d.Classes[0].Gates); !reflect.DeepEqual(got, want) {
		t.Errorf("steps %+v, want the evaluated ones %+v", got, want)
	}
}

func TestExplainSplitClass(t *testing.T) {
	eg := model.Egress
	b := lab(t, clientServer(egressTo("out", "{cidr: 10.0.0.0/24}"))...)
	d := explainAt(t, b, client, model.EndpointExternalPrivate, model.ProtocolTCP, 80)
	if d.Verdict != model.PlacementDependent || len(d.Classes) != 2 {
		t.Fatalf("detail %+v, want placement over two classes", d)
	}
	member := ids(npID("out", eg))
	for i, want := range []model.GateResult{
		filter(eg, model.Pass, "", member, rule(npID("out", eg), "spec.egress[0]")),
		filter(eg, model.Block, "", member),
	} {
		c := d.Classes[i]
		if got := bare(t, c.Gates); c.Outcome != want.Outcome || !reflect.DeepEqual(got, []model.GateResult{want}) {
			t.Errorf("class %d: %s %+v, want %+v", i, c.Outcome, got, want)
		}
		if inside := slices.Equal(c.Pair.Destination.Addresses, pfx("10.0.0.0/24")); inside != (i == 0) {
			t.Errorf("class %d holds %v", i, c.Pair.Destination.Addresses)
		}
	}
}

func TestExplainClassesOwnTheirLists(t *testing.T) {
	b := lab(t, clientServer(
		service("default", "api", "server", "{port: 80}"),
		ingressPorts("default", "all", "server", "{port: 80}"),
		ingressFrom("default", "block", "server", "{ipBlock: {cidr: 8.8.8.0/24}}"),
	)...)
	d := explainAt(t, b, model.EndpointInternet, server, model.ProtocolTCP, 80)
	if len(d.Classes) != 2 {
		t.Fatalf("%d classes, want 2", len(d.Classes))
	}
	for changed, other := range []int{1, 0} {
		before, err := json.Marshal(d.Classes[other])
		if err != nil {
			t.Fatal(err)
		}
		entries := 0
		for _, g := range d.Classes[changed].Gates {
			for i := range g.Gate.Members {
				g.Gate.Members[i] = "changed"
				entries++
			}
			for i := range g.Rules {
				g.Rules[i] = model.RuleRef{Gate: "changed"}
				entries++
			}
			for i := range g.Mappings {
				g.Mappings[i] = model.MappingRef{Gate: "changed"}
				entries++
			}
		}
		after, err := json.Marshal(d.Classes[other])
		if err != nil {
			t.Fatal(err)
		}
		if entries == 0 || !bytes.Equal(before, after) {
			t.Errorf("changing %d entries of class %d changed class %d:\n%s\n%s",
				entries, changed, other, before, after)
		}
	}
}

// checkCutOff explains every cut-off path of b under limits and checks its
// shape, then that every path agrees with its summary.
func checkCutOff(t *testing.T, b model.Bundle, limits model.Limits) {
	t.Helper()
	a := analyzeLimits(t, b, limits)
	an := newAnalyzerWith(t, adapters(), limits)
	cuts := 0
	for _, p := range a.Paths {
		if !slices.Contains(p.Reasons, model.ReasonAnalysisLimit) {
			continue
		}
		cuts++
		d := explainLimits(t, b, limits, p.Key)
		checkDetail(t, a, p, d)
		if d.Verdict != model.Unknown || d.GateOrigins != nil || len(d.Classes) == 0 {
			t.Errorf("%s: %+v, want an unknown path with classes and no gate origins", p.Key, d)
		}
		for _, c := range d.Classes {
			if c.Outcome != model.Undetermined || c.Gates == nil || len(c.Gates) != 0 {
				t.Errorf("%s: class %+v, want undetermined with an empty step list", p.Key, c)
			}
		}
		out, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(out, []byte(`"gates":[]`)) {
			t.Errorf("%s: JSON %s, want gates []", p.Key, out)
		}
		for _, other := range []model.PortRange{
			{Protocol: model.ProtocolTCP, From: 80, To: 80},
			{Protocol: model.ProtocolTCP, From: 0, To: 79},
			{Protocol: model.ProtocolUDP, From: 1, To: 65535},
		} {
			k := p.Key
			k.Ports = other
			if _, err := tryExplain(context.Background(), t, an, b, k); !errors.Is(err, core.ErrNoPath) {
				t.Errorf("%s: error %v, want ErrNoPath", k, err)
			}
		}
		if t.Failed() {
			t.FailNow()
		}
	}
	if cuts == 0 {
		t.Fatal("the case cuts no pair")
	}
	agree(t, b, limits, 1)
}

func TestExplainCutOffPairs(t *testing.T) {
	split := egressTo("out", "{cidr: 10.0.0.0/24}", "{cidr: 192.168.1.0/24}")
	for name, tt := range map[string]struct {
		docs   []string
		limits model.Limits
	}{
		"endpoints":   {limits: limited(func(l *model.Limits) { l.Endpoints = 3 })},
		"rules":       {docs: []string{intoB(), split}, limits: limited(func(l *model.Limits) { l.Rules = 1 })},
		"prefixes":    {docs: []string{split}, limits: limited(func(l *model.Limits) { l.PrefixesPerEndpoint = 1 })},
		"port ranges": {docs: []string{intoB()}, limits: limited(func(l *model.Limits) { l.PortRangesPerPair = 3 })},
		// The first pair takes 2 of 5 and the second needs 4.
		"evaluations": {docs: []string{intoB()}, limits: limited(func(l *model.Limits) { l.Evaluations = 5 })},
		// Ten pairs fit; the eleventh and twelfth do not.
		"evaluations boundary": {limits: limited(func(l *model.Limits) { l.Evaluations = 21 })},
	} {
		t.Run(name, func(t *testing.T) { checkCutOff(t, twoWorkloads(t, tt.docs...), tt.limits) })
	}
}

func TestExplainCutOffPairKeepsInputReasons(t *testing.T) {
	b := testutil.NewBundle("lab").Profile(testutil.LabProfile()).
		Git(snap(t, appSource, deploy("default", "a", "", "")), "default").
		Problem(model.Problem{Reason: model.ReasonRenderFailed, Subject: string(appSource)}).Build(t)
	limits := limited(func(l *model.Limits) { l.Evaluations = 1 })
	d := explainLimits(t, b, limits, pathKey(dep("default", "a"), model.EndpointInternet,
		model.ProtocolUDP, 0, 65535))
	want := []model.ReasonCode{model.ReasonAnalysisLimit, model.ReasonRenderFailed}
	if d.Verdict != model.Unknown || !slices.Equal(d.Reasons, want) {
		t.Errorf("%s %v, want unknown %v", d.Verdict, d.Reasons, want)
	}
}

// Each class of a split network lists only the rule whose ipBlock holds it,
// and the class outside every block lists none.
func TestExplainRulesPerClass(t *testing.T) {
	const blocks = "[{%[1]s: [{ipBlock: {cidr: %[2]s}}]}, {%[1]s: [{ipBlock: {cidr: %[3]s}}]}]"
	for name, tt := range map[string]struct {
		direction           model.Direction
		spec                string
		source, destination model.EndpointKey
		first, second       string
		locator             string
	}{
		"egress": {model.Egress,
			"podSelector: {matchLabels: {app: client}}, policyTypes: [Egress], egress: " +
				fmt.Sprintf(blocks, "to", "10.0.0.0/24", "10.0.1.0/24"),
			client, model.EndpointExternalPrivate, "10.0.0.0/24", "10.0.1.0/24", "spec.egress"},
		"ingress": {model.Ingress,
			"podSelector: {matchLabels: {app: server}}, policyTypes: [Ingress], ingress: " +
				fmt.Sprintf(blocks, "from", "8.8.8.0/24", "9.9.9.0/24"),
			model.EndpointInternet, server, "8.8.8.0/24", "9.9.9.0/24", "spec.ingress"},
	} {
		t.Run(name, func(t *testing.T) {
			b := lab(t, clientServer(policy("default", "split", tt.spec))...)
			d := explainAt(t, b, tt.source, tt.destination, model.ProtocolTCP, 80)
			if len(d.Classes) != 3 {
				t.Fatalf("%d classes, want 3", len(d.Classes))
			}
			id := npID("split", tt.direction)
			member := ids(id)
			seen := map[string]bool{}
			for _, c := range d.Classes {
				network := c.Pair.Destination
				if tt.direction == model.Ingress {
					network = c.Pair.Source
				}
				block := "rest"
				want := filter(tt.direction, model.Block, "", member)
				for i, cidr := range []string{tt.first, tt.second} {
					if slices.Equal(network.Addresses, pfx(cidr)) {
						block = cidr
						want = filter(tt.direction, model.Pass, "", member,
							rule(id, fmt.Sprintf("%s[%d]", tt.locator, i)))
					}
				}
				seen[block] = true
				if got := bare(t, c.Gates); !reflect.DeepEqual(got, []model.GateResult{want}) {
					t.Errorf("class %s: steps %+v, want %+v", block, got, want)
				}
			}
			if len(seen) != 3 {
				t.Errorf("classes seen %v, want both blocks and the rest", seen)
			}
		})
	}
}

// A Service port mismatch overrides the step, so the undetermined rules it
// would otherwise list are not named.
func TestExplainPortMismatchOverUndeterminedRules(t *testing.T) {
	eg := model.Egress
	p := testutil.LabProfile()
	p.CNI = "vpc-cni"
	p.IPBlockAppliesToPods = model.ToggleUnknown
	b := app(t, p, clientServer(
		service("default", "api", "server", "{port: 80, targetPort: 8080}"),
		egressTo("out", "{cidr: 10.0.0.0/8}"))...)
	member := ids(npID("out", eg))
	// Off the mapped port the same rule is what leaves the step undetermined.
	wantSteps(t, b, client, server, 9090,
		filter(eg, model.Undetermined, model.ReasonIPBlockPodMatchUnknown, member,
			rule(npID("out", eg), "spec.egress[0]")),
		openStep(model.Ingress))
	wantSteps(t, b, client, server, 8080,
		serviceStep(ids(svcID("api")), mapping("api", "", 80, 8080, "")),
		filter(eg, model.Undetermined, model.ReasonServicePortMismatch, member),
		openStep(model.Ingress))
}

// scribble overwrites every entry of every list of c and returns how many it
// wrote.
func scribble(c model.ClassResult) int {
	written := 0
	for _, g := range c.Gates {
		for i := range g.Gate.Members {
			g.Gate.Members[i] = "changed"
			written++
		}
		for i := range g.Rules {
			g.Rules[i] = model.RuleRef{Gate: "changed"}
			written++
		}
		for i := range g.Mappings {
			g.Mappings[i] = model.MappingRef{Gate: "changed"}
			written++
		}
	}
	for _, addresses := range [][]netip.Prefix{c.Pair.Source.Addresses, c.Pair.Destination.Addresses} {
		for i := range addresses {
			addresses[i] = netip.MustParsePrefix("203.0.113.7/32")
			written++
		}
	}
	return written
}

// Class results with equal lists, and an end whose class they share, still own
// them.
func TestExplainClassesOwnEqualListsAndAddresses(t *testing.T) {
	for name, tt := range map[string]struct {
		docs                []string
		source, destination model.EndpointKey
	}{
		// A rule on another workload splits the source network, so both class
		// pairs have the same steps and the same destination class.
		"shared destination class": {[]string{
			service("default", "api", "server", "{port: 80}"),
			ingressPorts("default", "in", "server", "{port: 80}"),
			ingressFrom("default", "split", "client", "{ipBlock: {cidr: 8.8.8.0/24}}"),
		}, model.EndpointInternet, server},
		// The same toward a network, where the source class is shared.
		"shared source class": {[]string{
			egressPorts("default", "out", "client", "{port: 80}"),
			policy("default", "split", "podSelector: {matchLabels: {app: server}}, policyTypes: [Egress], "+
				"egress: [{to: [{ipBlock: {cidr: 10.0.0.0/24}}]}]"),
		}, client, model.EndpointExternalPrivate},
	} {
		t.Run(name, func(t *testing.T) {
			b := lab(t, clientServer(tt.docs...)...)
			for changed, other := range []int{1, 0} {
				d := explainAt(t, b, tt.source, tt.destination, model.ProtocolTCP, 80)
				if len(d.Classes) != 2 || !reflect.DeepEqual(d.Classes[0].Gates, d.Classes[1].Gates) {
					t.Fatalf("classes %+v, want two with equal steps", d.Classes)
				}
				before, err := json.Marshal(d.Classes[other])
				if err != nil {
					t.Fatal(err)
				}
				written := scribble(d.Classes[changed])
				after, err := json.Marshal(d.Classes[other])
				if err != nil {
					t.Fatal(err)
				}
				if written == 0 || !bytes.Equal(before, after) {
					t.Errorf("writing %d entries of class %d changed class %d:\n%s\n%s",
						written, changed, other, before, after)
				}
			}
		})
	}
}

// Rules are ordered by locator as text, so rules 10 and 11 come before
// rules 1 and 2.
func TestExplainRulesInCanonicalOrder(t *testing.T) {
	in := model.Ingress
	entries := strings.TrimSuffix(strings.Repeat("{ports: [{port: 80}]}, ", 12), ", ")
	b := lab(t, clientServer(policy("default", "many",
		"podSelector: {matchLabels: {app: server}}, policyTypes: [Ingress], ingress: ["+entries+"]"))...)
	id := npID("many", in)
	var rules []model.RuleRef
	for _, i := range []int{0, 10, 11, 1, 2, 3, 4, 5, 6, 7, 8, 9} {
		rules = append(rules, rule(id, fmt.Sprintf("spec.ingress[%d]", i)))
	}
	wantSteps(t, b, client, server, 80, openStep(model.Egress), filter(in, model.Pass, "", ids(id), rules...))
}
