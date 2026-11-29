package core_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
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
