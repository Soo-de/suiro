package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"weak"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// An Analyzer that keeps prepared environments answers as one that does not:
// every expectation here is the answer of a fresh Analyzer or of Analyze.

// testKeptSpaces counts the newSpace calls, one per build, and runs hook in
// each.
type testKeptSpaces struct {
	calls atomic.Int32
	hook  func()
}

func (s *testKeptSpaces) new() sets.Space {
	s.calls.Add(1)
	if s.hook != nil {
		s.hook()
	}
	return sets.NewIntervalSpace()
}

func testKeptAnalyzer(t testing.TB, list []core.Adapter, newSpace func() sets.Space) core.Analyzer {
	t.Helper()
	an, err := core.NewAnalyzer(list, newSpace, core.Options{Limits: roomy()})
	if err != nil {
		t.Fatalf("NewAnalyzer: %v", err)
	}
	return an
}

// testKeptLab is client and server with docs.
func testKeptLab(t testing.TB, docs ...string) model.Bundle {
	t.Helper()
	return lab(t, clientServer(docs...)...)
}

// testKeptKey is the one TCP path from client to server of testKeptLab with no
// policy or with every ingress denied.
func testKeptKey() model.PathKey { return pathKey(client, server, model.ProtocolTCP, 0, 65535) }

type testKeptAnswer struct {
	detail model.PathDetail
	err    error
}

// testKeptGo explains in a goroutine and returns once everything is blocked.
func testKeptGo(ctx context.Context, an core.Analyzer, b model.Bundle, k model.PathKey) <-chan testKeptAnswer {
	out := make(chan testKeptAnswer, 1)
	go func() {
		d, err := an.Explain(ctx, b, k)
		out <- testKeptAnswer{d, err}
	}()
	synctest.Wait()
	return out
}

// wantKeptAnswer waits for everything to block and takes the answer, which
// must be there.
func wantKeptAnswer(t *testing.T, who string, out <-chan testKeptAnswer) testKeptAnswer {
	t.Helper()
	synctest.Wait()
	select {
	case a := <-out:
		return a
	default:
		t.Fatalf("%s has not been answered", who)
		return testKeptAnswer{}
	}
}

func wantKeptPending(t *testing.T, who string, out <-chan testKeptAnswer) {
	t.Helper()
	synctest.Wait()
	select {
	case a := <-out:
		t.Fatalf("%s was answered early: %+v %v", who, a.detail, a.err)
	default:
	}
}

// wantKeptVerdict explains testKeptKey of b.
func wantKeptVerdict(t testing.TB, an core.Analyzer, b model.Bundle, verdict model.Verdict) {
	t.Helper()
	d, err := an.Explain(context.Background(), b, testKeptKey())
	if err != nil {
		t.Fatalf("Explain: %v", err)
	}
	if d.Verdict != verdict {
		t.Errorf("verdict %s, want %s", d.Verdict, verdict)
	}
}

// testKeptSame compares one shared Analyzer with a fresh one for every path of
// b under limits, asked from the last path first and then again, and checks
// each against Analyze.
func testKeptSame(t *testing.T, b model.Bundle, limits model.Limits, step int) testutil.Listed {
	t.Helper()
	a := analyzeLimits(t, b, limits)
	shared := newAnalyzerWith(t, adapters(), limits)
	var fresh []testKeptAnswer
	var keys []model.PathKey
	var paths []model.Path
	for i := len(a.Paths) - 1; i >= 0; i -= step {
		p := a.Paths[i]
		narrower := p.Key
		narrower.Ports.To--
		for _, k := range []model.PathKey{p.Key, narrower} {
			d, err := newAnalyzerWith(t, adapters(), limits).Explain(context.Background(), b, k)
			fresh, keys, paths = append(fresh, testKeptAnswer{d, err}), append(keys, k), append(paths, p)
		}
	}
	for round := range 2 {
		for i, k := range keys {
			d, err := shared.Explain(context.Background(), b, k)
			want := fresh[i]
			if fmt.Sprint(err) != fmt.Sprint(want.err) || !reflect.DeepEqual(d, want.detail) {
				t.Fatalf("limits %+v, round %d, %s:\nshared %+v %v\n fresh %+v %v",
					limits, round, k, d, err, want.detail, want.err)
			}
			if k != paths[i].Key {
				if !errors.Is(err, core.ErrNoPath) {
					t.Fatalf("%s: error %v, want ErrNoPath", k, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("limits %+v: Explain(%s): %v", limits, k, err)
			}
			checkDetail(t, a, paths[i], d)
			if slices.Contains(paths[i].Reasons, model.ReasonAnalysisLimit) {
				for _, c := range d.Classes {
					if len(c.Gates) != 0 {
						t.Errorf("limits %+v: %s is cut in the analysis and has steps %+v", limits, k, c.Gates)
					}
				}
			}
			if t.Failed() {
				t.FailNow()
			}
		}
	}
	return a
}

func testKeptSpent(a testutil.Listed) bool {
	return slices.ContainsFunc(problems(a, model.ReasonAnalysisLimit), func(p model.Problem) bool {
		return p.Subject == "evaluations"
	})
}

func TestKeptDetailsAreThoseOfAFreshAnalyzer(t *testing.T) {
	split := egressTo("out", "{cidr: 10.0.0.0/24}", "{cidr: 192.168.1.0/24}")
	for name, tt := range map[string]struct {
		docs   []string
		limits model.Limits
	}{
		"no limit reached": {[]string{intoB(), split}, roomy()},
		// The last pairs, from link-local, are cut by this limit alone.
		"endpoints": {[]string{intoB()}, limited(func(l *model.Limits) { l.Endpoints = 4 })},
		"rules":     {[]string{intoB(), split}, limited(func(l *model.Limits) { l.Rules = 1 })},
		// The first pairs, from external-private, are cut by this limit alone.
		"prefixes":    {[]string{intoB(), split}, limited(func(l *model.Limits) { l.PrefixesPerEndpoint = 1 })},
		"port ranges": {[]string{intoB()}, limited(func(l *model.Limits) { l.PortRangesPerPair = 3 })},
		"evaluations": {[]string{intoB(), split}, limited(func(l *model.Limits) { l.Evaluations = 9 })},
	} {
		t.Run(name, func(t *testing.T) {
			testKeptSame(t, twoWorkloads(t, tt.docs...), tt.limits, 1)
		})
	}
}

// Every budget from one evaluation to the first that cuts nothing puts the
// first cut pair everywhere, alone and beside each per-endpoint limit.
func TestKeptDetailsAtEveryBudget(t *testing.T) {
	split := egressTo("out", "{cidr: 10.0.0.0/24}", "{cidr: 192.168.1.0/24}")
	for name, tt := range map[string]struct {
		docs   []string
		limits func(*model.Limits)
	}{
		"plain":             {[]string{intoB()}, func(*model.Limits) {}},
		"split classes":     {[]string{intoB(), split}, func(*model.Limits) {}},
		"first pairs cut":   {[]string{intoB(), split}, func(l *model.Limits) { l.PrefixesPerEndpoint = 1 }},
		"last pairs cut":    {[]string{intoB()}, func(l *model.Limits) { l.Endpoints = 4 }},
		"pairs into b cut":  {[]string{intoB()}, func(l *model.Limits) { l.PortRangesPerPair = 3 }},
		"split and dropped": {[]string{split}, func(l *model.Limits) { l.Endpoints = 3 }},
	} {
		t.Run(name, func(t *testing.T) {
			b := twoWorkloads(t, tt.docs...)
			for budget := 1; ; budget++ {
				limits := limited(tt.limits)
				limits.Evaluations = budget
				if a := testKeptSame(t, b, limits, 1); !testKeptSpent(a) {
					break
				}
				if budget > 500 {
					t.Fatal("the budget is never enough")
				}
			}
		})
	}
}

func TestKeptDetailsOfABusyEnvironment(t *testing.T) {
	testKeptSame(t, busy(t), model.Limits{Endpoints: 25, Rules: 1000, PrefixesPerEndpoint: 3,
		PortRangesPerPair: 4, Evaluations: 900}, 23)
}

func TestKeptOneBuildForFiftyCallers(t *testing.T) {
	b := testKeptLab(t)
	var spaces testKeptSpaces
	an := testKeptAnalyzer(t, adapters(), spaces.new)
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			d, err := an.Explain(context.Background(), b, testKeptKey())
			if err != nil || d.Verdict != model.Allow {
				t.Errorf("%+v %v, want allow", d, err)
			}
		})
	}
	wg.Wait()
	for _, p := range analyze(t, b).Paths {
		if _, err := an.Explain(context.Background(), b, p.Key); err != nil {
			t.Fatalf("Explain(%s): %v", p.Key, err)
		}
	}
	if n := spaces.calls.Load(); n != 1 {
		t.Errorf("newSpace called %d times, want 1", n)
	}
}

func TestKeptAnalyzeNeitherUsesNorFills(t *testing.T) {
	b := testKeptLab(t)
	var spaces testKeptSpaces
	an := testKeptAnalyzer(t, adapters(), spaces.new)
	for i, step := range []struct {
		explain bool
		calls   int32
	}{{false, 1}, {true, 2}, {false, 3}, {true, 3}} {
		var err error
		if step.explain {
			_, err = an.Explain(context.Background(), b, testKeptKey())
		} else {
			_, err = an.Analyze(context.Background(), b)
		}
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if n := spaces.calls.Load(); n != step.calls {
			t.Fatalf("step %d: %d newSpace calls, want %d", i, n, step.calls)
		}
	}
}

func TestKeptOtherInputsGetTheirOwnAnswer(t *testing.T) {
	open := testKeptLab(t)
	// denied differs from open in one snapshot digest.
	denied := testKeptLab(t, denyIngress("default"))
	if open.Snapshots[0].Digest == denied.Snapshots[0].Digest {
		t.Fatal("the two bundles have one digest")
	}
	fingerprint, err := model.ComputeFingerprint(open, roomy())
	if err != nil {
		t.Fatal(err)
	}
	var spaces testKeptSpaces
	an := testKeptAnalyzer(t, adapters(), spaces.new)
	wantKeptVerdict(t, an, open, model.Allow)
	for name, claimed := range map[string]model.Digest{"another bundle's": fingerprint, "garbage": "sha256:00", "none": ""} {
		t.Run(name, func(t *testing.T) {
			d, o := denied, open
			d.Fingerprint, o.Fingerprint = claimed, claimed
			wantKeptVerdict(t, an, d, model.Deny)
			wantKeptVerdict(t, an, o, model.Allow)
		})
	}
	if n := spaces.calls.Load(); n != 2 {
		t.Errorf("newSpace called %d times, want one per content", n)
	}

	// Other inputs than the snapshots count too.
	off := testutil.LabProfile()
	off.NetworkPolicyEnforcement = model.ToggleOff
	unenforced := app(t, off, clientServer(denyIngress("default"))...)
	wantKeptVerdict(t, an, unenforced, model.Allow)
	wantKeptVerdict(t, an, denied, model.Deny)
	broken := open
	broken.Problems = []model.Problem{{Reason: model.ReasonRenderFailed, Subject: string(appSource)}}
	wantKeptVerdict(t, an, broken, model.Unknown)
	wantKeptVerdict(t, an, open, model.Allow)
}

// The fingerprint names a rule set by its version and leaves a baseline's
// Before out, so these share it with the bundle that was answered.
func TestKeptEnvironmentDoesNotSkipTheChecks(t *testing.T) {
	good := testWithRules(testBeforeBundle(t), testRulesBoth())
	key := testExplainKey()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()

	type bad struct {
		ctx    context.Context
		change func(*model.Bundle)
	}
	rules := func(change func(*model.RuleSet)) bad {
		return bad{change: func(b *model.Bundle) {
			r := testRulesBoth()
			change(&r)
			b.Rules = r
		}}
	}
	cases := map[string]bad{
		"schema version":    {change: func(b *model.Bundle) { b.SchemaVersion++ }},
		"algorithm version": {change: func(b *model.Bundle) { b.AlgorithmVersion++ }},
		"cancelled":         {ctx: canceled},
		"expired":           {ctx: expired},
		"forbidden without ports": rules(func(r *model.RuleSet) {
			r.Forbidden = []model.Expectation{testForbid("f", only(client), only(server), testBlock)}
			r.Forbidden[0].Ports = nil
		}),
		"reversed ports": rules(func(r *model.RuleSet) {
			r.Forbidden = []model.Expectation{testForbid("f", only(client), only(server), testBlock, tcpPorts(81, 80))}
		}),
		"unknown hygiene check": rules(func(r *model.RuleSet) {
			r.Hygiene = append(r.Hygiene, testHygiene("unheard-of", "unheard-of"))
		}),
		"empty rule id": rules(func(r *model.RuleSet) {
			r.Forbidden = []model.Expectation{testForbid("", only(client), only(server), testBlock)}
		}),
	}
	for _, broken := range testBrokenBefores() {
		before := broken.broken(t)
		cases["before: "+broken.name] = bad{change: func(b *model.Bundle) { *b = testWithBefore(t, *b, before) }}
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := tt.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			b := good
			if tt.change != nil {
				tt.change(&b)
			}
			fresh := newAnalyzerWith(t, adapters(), roomy())
			wantDetail, wantErr := fresh.Explain(ctx, b, key)
			shared := newAnalyzerWith(t, adapters(), roomy())
			if _, err := shared.Explain(context.Background(), good, key); err != nil {
				t.Fatalf("the good bundle: %v", err)
			}
			d, err := shared.Explain(ctx, b, key)
			if wantErr == nil {
				t.Fatalf("a fresh Analyzer answers %+v", wantDetail)
			}
			if err == nil || err.Error() != wantErr.Error() {
				t.Errorf("error %v, a fresh Analyzer gives %v", err, wantErr)
			}
			if !reflect.DeepEqual(d, model.PathDetail{}) {
				t.Errorf("a detail came with the error: %+v", d)
			}
		})
	}
}

func TestKeptFailedBuildIsNotKept(t *testing.T) {
	b := testKeptLab(t)
	t.Run("panic", func(t *testing.T) {
		var spaces testKeptSpaces
		spaces.hook = func() {
			if spaces.calls.Load() == 1 {
				panic("testKeptBoom")
			}
		}
		an := testKeptAnalyzer(t, adapters(), spaces.new)
		d, err := an.Explain(context.Background(), b, testKeptKey())
		if err == nil || !strings.Contains(err.Error(), "testKeptBoom") || !reflect.DeepEqual(d, model.PathDetail{}) {
			t.Fatalf("%+v %v, want the panic as an error", d, err)
		}
		wantKeptVerdict(t, an, b, model.Allow)
	})
	t.Run("adapter error", func(t *testing.T) {
		list := adapters()
		failing := &testKeptAdapter{Adapter: list[0], err: errors.New("adapter failure")}
		list[0] = failing
		var spaces testKeptSpaces
		an := testKeptAnalyzer(t, list, spaces.new)
		if _, err := an.Explain(context.Background(), b, testKeptKey()); !errors.Is(err, failing.err) {
			t.Fatalf("error %v, want the adapter's", err)
		}
		failing.err = nil
		wantKeptVerdict(t, an, b, model.Allow)
	})
}

type testKeptAdapter struct {
	core.Adapter
	err error
}

func (a *testKeptAdapter) Translate(ctx context.Context, s model.Snapshot) (model.Fragment, error) {
	if a.err != nil {
		return model.Fragment{}, a.err
	}
	return a.Adapter.Translate(ctx, s)
}

func TestKeptCancelledFirstCallerDoesNotBreakTheSecond(t *testing.T) {
	b := testKeptLab(t)
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var spaces testKeptSpaces
		spaces.hook = func() { <-release }
		an := testKeptAnalyzer(t, adapters(), spaces.new)
		ctx, cancel := context.WithCancel(t.Context())
		first := testKeptGo(ctx, an, b, testKeptKey())
		second := testKeptGo(t.Context(), an, b, testKeptKey())
		cancel()
		a := wantKeptAnswer(t, "the cancelled caller", first)
		if !errors.Is(a.err, context.Canceled) || !reflect.DeepEqual(a.detail, model.PathDetail{}) {
			t.Errorf("cancelled caller: %+v %v", a.detail, a.err)
		}
		wantKeptPending(t, "the second caller", second)
		close(release)
		a = wantKeptAnswer(t, "the second caller", second)
		if a.err != nil || a.detail.Verdict != model.Allow {
			t.Errorf("second caller: %+v %v, want allow", a.detail, a.err)
		}
		if n := spaces.calls.Load(); n != 1 {
			t.Errorf("newSpace called %d times, want 1", n)
		}
	})
}

func TestKeptBuildsRunOneAtATime(t *testing.T) {
	open, denied, kept := testKeptLab(t), testKeptLab(t, denyIngress("default")),
		testKeptLab(t, denyEgress("default"))
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var blocking atomic.Bool
		var spaces testKeptSpaces
		spaces.hook = func() {
			if blocking.Load() {
				<-release
			}
		}
		an := testKeptAnalyzer(t, adapters(), spaces.new)
		wantKeptVerdict(t, an, kept, model.Deny)
		blocking.Store(true)

		first := testKeptGo(t.Context(), an, open, testKeptKey())
		second := testKeptGo(t.Context(), an, denied, testKeptKey())
		if n := spaces.calls.Load(); n != 2 {
			t.Fatalf("%d builds started, want the kept one and one of the two", n)
		}
		third := testKeptGo(t.Context(), an, kept, testKeptKey())
		if a := wantKeptAnswer(t, "the kept environment", third); a.err != nil || a.detail.Verdict != model.Deny {
			t.Errorf("kept: %+v %v", a.detail, a.err)
		}
		release <- struct{}{}
		if a := wantKeptAnswer(t, "the first build", first); a.err != nil || a.detail.Verdict != model.Allow {
			t.Errorf("first: %+v %v", a.detail, a.err)
		}
		wantKeptPending(t, "the second build", second)
		if n := spaces.calls.Load(); n != 3 {
			t.Fatalf("%d builds started, want 3", n)
		}
		release <- struct{}{}
		if a := wantKeptAnswer(t, "the second build", second); a.err != nil || a.detail.Verdict != model.Deny {
			t.Errorf("second: %+v %v", a.detail, a.err)
		}
	})
}

func TestKeptCallerThatLeavesWhileWaitingForATurn(t *testing.T) {
	open, denied := testKeptLab(t), testKeptLab(t, denyIngress("default"))
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var spaces testKeptSpaces
		spaces.hook = func() { <-release }
		an := testKeptAnalyzer(t, adapters(), spaces.new)
		first := testKeptGo(t.Context(), an, open, testKeptKey())
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		second := testKeptGo(ctx, an, denied, testKeptKey())
		time.Sleep(11 * time.Second)
		a := wantKeptAnswer(t, "the waiting caller", second)
		if !errors.Is(a.err, context.DeadlineExceeded) {
			t.Errorf("waiting caller: %v, want its deadline", a.err)
		}
		close(release)
		if a := wantKeptAnswer(t, "the first build", first); a.err != nil {
			t.Errorf("first: %v", a.err)
		}
		synctest.Wait()
		if n := spaces.calls.Load(); n != 2 {
			t.Fatalf("%d builds, want the abandoned one too", n)
		}
		wantKeptVerdict(t, an, denied, model.Deny)
		if n := spaces.calls.Load(); n != 2 {
			t.Errorf("%d builds, want the abandoned one kept", n)
		}
	})
}

// The wait for a turn is part of the build's one minute.
func TestKeptWaitForATurnCountsAgainstTheBuild(t *testing.T) {
	open, denied := testKeptLab(t), testKeptLab(t, denyIngress("default"))
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var spaces testKeptSpaces
		spaces.hook = func() { <-release }
		an := testKeptAnalyzer(t, adapters(), spaces.new)
		testKeptGo(t.Context(), an, open, testKeptKey())
		second := testKeptGo(t.Context(), an, denied, testKeptKey())
		time.Sleep(59 * time.Second)
		wantKeptPending(t, "the waiting caller", second)
		time.Sleep(2 * time.Second)
		a := wantKeptAnswer(t, "the waiting caller", second)
		if !errors.Is(a.err, context.DeadlineExceeded) {
			t.Errorf("waiting caller: %v, want the build's deadline", a.err)
		}
		close(release)
		synctest.Wait()
	})
}

func TestKeptEnvironmentIsDroppedAfterAnIdleHour(t *testing.T) {
	b := testKeptLab(t)
	synctest.Test(t, func(t *testing.T) {
		var spaces testKeptSpaces
		an := testKeptAnalyzer(t, adapters(), spaces.new)
		for i, step := range []struct {
			after time.Duration
			calls int32
		}{{0, 1}, {50 * time.Minute, 1}, {50 * time.Minute, 1}, {61 * time.Minute, 2}} {
			time.Sleep(step.after)
			synctest.Wait()
			wantKeptVerdict(t, an, b, model.Allow)
			if n := spaces.calls.Load(); n != step.calls {
				t.Errorf("step %d: %d builds, want %d", i, n, step.calls)
			}
		}
	})
}

// An entry's size is its endpoints plus its filter rules. At 2.25 MiB of Go
// memory limit the kept environments hold 70 in all.
func TestKeptEnvironmentsAreBoundedByTheirSize(t *testing.T) {
	var many []string
	for i := range 80 {
		many = append(many, deploy("default", fmt.Sprintf("w%02d", i), "", ""))
	}
	entries := strings.TrimSuffix(strings.Repeat("{ports: [{port: 80}]}, ", 80), ", ")
	small, other := testKeptLab(t), testKeptLab(t, denyEgress("default"))
	endpoints := testKeptLab(t, many...)
	rules := testKeptLab(t, policy("default", "many",
		"podSelector: {matchLabels: {app: server}}, policyTypes: [Ingress], ingress: ["+entries+"]"))

	for name, tt := range map[string]struct {
		limit int64
		large model.Bundle
		// builds counts them after small, other, small, large, small.
		builds int32
	}{
		"many endpoints":     {9 << 18, endpoints, 4},
		"many rules":         {9 << 18, rules, 4},
		"endpoints, roomier": {900 << 20, endpoints, 3},
		"rules, roomier":     {900 << 20, rules, 3},
	} {
		t.Run(name, func(t *testing.T) {
			var spaces testKeptSpaces
			previous := debug.SetMemoryLimit(tt.limit)
			an := testKeptAnalyzer(t, adapters(), spaces.new)
			// The limit is read once, by NewAnalyzer.
			debug.SetMemoryLimit(previous)
			for _, b := range []model.Bundle{small, other, small, tt.large, small} {
				k := analyze(t, b).Paths[0].Key
				if _, err := an.Explain(context.Background(), b, k); err != nil {
					t.Fatalf("Explain: %v", err)
				}
			}
			if n := spaces.calls.Load(); n != tt.builds {
				t.Errorf("%d builds, want %d", n, tt.builds)
			}
		})
	}
}

// testKeptDetailed has paths with services, mappings, rules, origins, reasons
// and split classes.
func testKeptDetailed(t testing.TB) model.Bundle {
	t.Helper()
	return testKeptLab(t,
		service("default", "api", "server", "{port: 80, targetPort: 8080}"),
		egressPorts("default", "out", "client", "{port: 8080}"),
		ingressPorts("default", "in", "server", "{port: 8080}"),
		ingressFrom("default", "block", "server", "{ipBlock: {cidr: 8.8.8.0/24}}"),
		hostDeploy("default", "agent"), barePod("default", "lone"),
	)
}

// testKeptScribble overwrites every list of d.
func testKeptScribble(d model.PathDetail) {
	for _, c := range d.Classes {
		scribble(c)
		for i := range c.Gates {
			c.Gates[i] = model.GateResult{Reason: "changed"}
		}
		for _, addresses := range [][]netip.Prefix{c.Pair.Source.Addresses, c.Pair.Destination.Addresses} {
			clear(addresses)
		}
	}
	clear(d.Classes)
	clear(d.GateOrigins)
	for i := range d.Reasons {
		d.Reasons[i] = "changed"
	}
}

func TestKeptDetailsBelongToTheirCaller(t *testing.T) {
	b := testKeptDetailed(t)
	a := analyze(t, b)
	an := newAnalyzerWith(t, adapters(), roomy())
	first := map[model.PathKey][]byte{}
	for round := range 2 {
		for _, p := range a.Paths {
			d, err := an.Explain(context.Background(), b, p.Key)
			if err != nil {
				t.Fatalf("Explain(%s): %v", p.Key, err)
			}
			got, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			if round == 0 {
				first[p.Key] = got
			} else if string(got) != string(first[p.Key]) {
				t.Fatalf("%s after its caller wrote to it:\n got %s\nwant %s", p.Key, got, first[p.Key])
			}
			testKeptScribble(d)
		}
	}
}

func TestKeptEnvironmentExplainedConcurrently(t *testing.T) {
	b := busy(t)
	a := analyze(t, b)
	fresh := newAnalyzerWith(t, adapters(), roomy())
	var keys []model.PathKey
	var want []model.PathDetail
	for i := 0; i < len(a.Paths); i += 11 {
		d, err := fresh.Explain(context.Background(), b, a.Paths[i].Key)
		if err != nil {
			t.Fatalf("Explain(%s): %v", a.Paths[i].Key, err)
		}
		keys, want = append(keys, a.Paths[i].Key), append(want, d)
	}
	var spaces testKeptSpaces
	an := testKeptAnalyzer(t, adapters(), spaces.new)
	var wg sync.WaitGroup
	const workers = 16
	for w := range workers {
		wg.Go(func() {
			for i := w; i < len(keys); i += workers / 2 {
				d, err := an.Explain(context.Background(), b, keys[i])
				if err != nil || !reflect.DeepEqual(d, want[i]) {
					t.Errorf("%s: %+v %v, want %+v", keys[i], d, err, want[i])
					return
				}
				testKeptScribble(d)
			}
		})
	}
	wg.Wait()
	if n := spaces.calls.Load(); n != 1 {
		t.Errorf("newSpace called %d times, want 1", n)
	}
}

// Sets never cross goroutines (see sets.Space), so what is kept for the next
// caller reaches neither a Space nor a set one built.

type testKeptTracker struct {
	mu    sync.Mutex
	alive []func() bool
}

func testKeptTrack[T any](tr *testKeptTracker, p *T) *T {
	w := weak.Make(p)
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.alive = append(tr.alive, func() bool { return w.Value() != nil })
	return p
}

type testKeptSpace struct {
	inner sets.Space
	tr    *testKeptTracker
}

func (s *testKeptSpace) gates(g sets.GateSet) sets.GateSet {
	return testKeptTrack(s.tr, &testKeptGates{g, s})
}

func (s *testKeptSpace) addrs(a sets.AddrSet) sets.AddrSet {
	return testKeptTrack(s.tr, &testKeptAddrs{a, s})
}

func (s *testKeptSpace) Ports(r ...model.PortRange) sets.GateSet { return s.gates(s.inner.Ports(r...)) }

func (s *testKeptSpace) Addrs(p ...netip.Prefix) sets.AddrSet { return s.addrs(s.inner.Addrs(p...)) }

type testKeptGates struct {
	sets.GateSet
	space *testKeptSpace
}

func (g *testKeptGates) Intersect(o sets.GateSet) sets.GateSet {
	return g.space.gates(g.GateSet.Intersect(o.(*testKeptGates).GateSet))
}

func (g *testKeptGates) Union(o sets.GateSet) sets.GateSet {
	return g.space.gates(g.GateSet.Union(o.(*testKeptGates).GateSet))
}

func (g *testKeptGates) Diff(o sets.GateSet) sets.GateSet {
	return g.space.gates(g.GateSet.Diff(o.(*testKeptGates).GateSet))
}

type testKeptAddrs struct {
	sets.AddrSet
	space *testKeptSpace
}

func (a *testKeptAddrs) Intersect(o sets.AddrSet) sets.AddrSet {
	return a.space.addrs(a.AddrSet.Intersect(o.(*testKeptAddrs).AddrSet))
}

func (a *testKeptAddrs) Union(o sets.AddrSet) sets.AddrSet {
	return a.space.addrs(a.AddrSet.Union(o.(*testKeptAddrs).AddrSet))
}

func (a *testKeptAddrs) Diff(o sets.AddrSet) sets.AddrSet {
	return a.space.addrs(a.AddrSet.Diff(o.(*testKeptAddrs).AddrSet))
}

func TestKeptEnvironmentHoldsNoSets(t *testing.T) {
	b := testKeptDetailed(t)
	a := analyze(t, b)
	tr := &testKeptTracker{}
	builds := 0
	an := testKeptAnalyzer(t, adapters(), func() sets.Space {
		builds++
		return testKeptTrack(tr, &testKeptSpace{sets.NewIntervalSpace(), tr})
	})
	for _, p := range a.Paths {
		if _, err := an.Explain(context.Background(), b, p.Key); err != nil {
			t.Fatalf("Explain(%s): %v", p.Key, err)
		}
	}
	runtime.GC()
	runtime.GC()
	held := 0
	for _, alive := range tr.alive {
		if alive() {
			held++
		}
	}
	if builds != 1 || len(tr.alive) < 2 {
		t.Fatalf("%d builds and %d tracked values", builds, len(tr.alive))
	}
	if held != 0 {
		t.Errorf("%d of %d Spaces and sets are still reachable", held, len(tr.alive))
	}
	runtime.KeepAlive(an)
}
