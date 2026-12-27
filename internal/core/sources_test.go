package core_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/testutil"
)

// The expected results follow the docs of model.Change, model.Finding,
// model.Limits and model.Analysis.Paths.

// sourceWorkloads is one open Deployment per name in namespace "default".
func sourceWorkloads(t testing.TB, names ...string) model.Bundle {
	t.Helper()
	// A Namespace object keeps the source non-empty when there is no name.
	docs := []string{namespaceDoc("default", "")}
	for _, n := range names {
		docs = append(docs, deploy("default", n, "", ""))
	}
	return lab(t, docs...)
}

// wantRemovedChanges is the Changes of a comparison in which every path is
// Allow on both sides and only the removed endpoints differ: each path of
// before with a removed end is closed, in before's order.
func wantRemovedChanges(t testing.TB, got, before testutil.Listed, removed ...model.EndpointKey) {
	t.Helper()
	var expected []model.PathKey
	for _, p := range before.Paths {
		if slices.Contains(removed, p.Key.Source) || slices.Contains(removed, p.Key.Destination) {
			if p.Verdict != model.Allow {
				t.Fatalf("setup: %s is %s before", p.Key, p.Verdict)
			}
			expected = append(expected, p.Key)
		}
	}
	for _, key := range removed {
		if !slices.ContainsFunc(expected, func(k model.PathKey) bool { return k.Source == key }) {
			t.Fatalf("setup: removed %s is the source of no path before", key)
		}
	}
	keys := make([]model.PathKey, len(got.Changes))
	for i, c := range got.Changes {
		keys[i] = c.Key
	}
	if !slices.Equal(keys, expected) {
		t.Fatalf("%d changes, want %d: got %.20v, want %.20v", len(keys), len(expected), keys, expected)
	}
	for _, c := range got.Changes {
		if c.Before != model.Allow || c.After != "" || len(c.Closed) != 1 ||
			len(c.Opened)+len(c.PossiblyOpened)+len(c.PossiblyClosed)+len(c.Undetermined) != 0 {
			t.Fatalf("change %+v, want Allow removed with its one class pair closed", c)
		}
	}
}

func TestSourcesRemovedSincePreviousResult(t *testing.T) {
	all := []string{"b", "f", "m", "r", "x"}
	before := testBefore(t, sourceWorkloads(t, all...))
	for name, removed := range map[string][]string{
		"first workload":  {"b"},
		"middle":          {"m"},
		"last source":     {"x"},
		"all three":       {"b", "m", "x"},
		"neighbours":      {"f", "m", "r"},
		"every workload":  all,
		"the only middle": {"f", "r"},
	} {
		t.Run(name, func(t *testing.T) {
			var kept []string
			var gone []model.EndpointKey
			for _, n := range all {
				if slices.Contains(removed, n) {
					gone = append(gone, dep("default", n))
				} else {
					kept = append(kept, n)
				}
			}
			got := analyze(t, testWithBefore(t, sourceWorkloads(t, kept...), before))
			wantRemovedChanges(t, got, before, gone...)
			// The paths are those of the after side alone.
			if bare := analyze(t, sourceWorkloads(t, kept...)); !reflect.DeepEqual(got.Paths, bare.Paths) {
				t.Errorf("paths differ from the run with no previous result")
			}
		})
	}
}

// A previous result can hold a source sorting before every source the after
// side has, here before external-private.
func TestSourcesRemovedSortingBeforeEverySource(t *testing.T) {
	before := testBefore(t, sourceWorkloads(t, "a", "b"))
	old, renamed := dep("default", "a"), model.EndpointKey("aaa:removed")
	rename := func(k *model.EndpointKey) {
		if *k == old {
			*k = renamed
		}
	}
	for i := range before.Endpoints {
		rename(&before.Endpoints[i].Key)
	}
	for i := range before.Paths {
		rename(&before.Paths[i].Key.Source)
		rename(&before.Paths[i].Key.Destination)
	}
	slices.SortFunc(before.Endpoints, func(x, y model.Endpoint) int { return cmp.Compare(x.Key, y.Key) })
	slices.SortStableFunc(before.Paths, func(x, y model.Path) int {
		return cmp.Or(cmp.Compare(x.Key.Source, y.Key.Source), cmp.Compare(x.Key.Destination, y.Key.Destination))
	})
	if err := before.Validate(); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if before.Paths[0].Key.Source != renamed {
		t.Fatalf("setup: first source %s", before.Paths[0].Key.Source)
	}
	got := analyze(t, testWithBefore(t, sourceWorkloads(t, "b"), before))
	wantRemovedChanges(t, got, before, renamed)
}

// The networks have no computed pair among themselves, so with no workload no
// endpoint is the source of a path.
func TestSourcesWithoutComputedPair(t *testing.T) {
	b := sourceWorkloads(t)
	got := analyze(t, b)
	if len(got.Endpoints) != 3 || len(got.Paths) != 0 || len(got.Changes) != 0 || got.Status != model.AnalysisDone {
		t.Errorf("endpoints %v, %d paths, %d changes, status %s; want the 3 networks, none, done",
			keys(got), len(got.Paths), len(got.Changes), got.Status)
	}

	before := testBefore(t, sourceWorkloads(t, "a", "z"))
	compared := analyze(t, testWithBefore(t, b, before))
	if len(compared.Paths) != 0 {
		t.Errorf("%d paths, want none", len(compared.Paths))
	}
	wantRemovedChanges(t, compared, before, dep("default", "a"), dep("default", "z"))

	// link-local is never a source, with workloads or without.
	for _, p := range analyze(t, sourceWorkloads(t, "a")).Paths {
		if p.Key.Source == model.EndpointLinkLocal {
			t.Fatalf("path from link-local: %s", p.Key)
		}
	}
}

// sourceMany is the workloads s0 to s5 and server, which admits on every port
// only pods labeled ok: "yes"; every source but those of closed carries it.
func sourceMany(t testing.TB, closed ...int) model.Bundle {
	t.Helper()
	docs := []string{
		deploy("default", "server", "", ""),
		ingressFrom("default", "in", "server", `{podSelector: {matchLabels: {ok: "yes"}}}`),
	}
	for i := range 6 {
		labels := `ok: "yes"`
		if slices.Contains(closed, i) {
			labels = `ok: "no"`
		}
		docs = append(docs, deploy("default", fmt.Sprintf("s%d", i), labels, ""))
	}
	return lab(t, docs...)
}

func TestSourcesExpectationOverManyWithOneViolating(t *testing.T) {
	var sources []model.EndpointKey
	for i := range 6 {
		sources = append(sources, dep("default", fmt.Sprintf("s%d", i)))
	}
	e := required(only(sources...), only(dep("default", "server")))
	violation := func(i int) model.PathKey {
		return pathKey(sources[i], dep("default", "server"), model.ProtocolTCP, 0, 65535)
	}
	previous := func(t *testing.T, b model.Bundle) testutil.Listed {
		a := withExpectations(t, b, roomy(), e)
		a.ID = testBeforeID
		return a
	}
	for _, bad := range []int{0, 3, 5} {
		t.Run(fmt.Sprintf("source %d violates", bad), func(t *testing.T) {
			b := sourceMany(t, bad)
			wantFindings(t, withExpectations(t, b, roomy(), e), finding(model.Violated, nil, violation(bad)))

			anyOf := e
			anyOf.SourceQuantifier = model.QuantifyAny
			wantFindings(t, withExpectations(t, b, roomy(), anyOf))

			satisfied := previous(t, sourceMany(t))
			if len(satisfied.Findings) != 0 {
				t.Fatalf("setup: findings before %+v", satisfied.Findings)
			}
			opened := withExpectations(t, testWithBefore(t, b, satisfied), roomy(), e)
			wantFindings(t, opened, finding(model.Violated, nil, violation(bad)))

			// Violated before by another source: the status is not worse.
			other := previous(t, sourceMany(t, (bad+1)%6))
			if len(other.Findings) != 1 || !slices.Equal(other.Findings[0].Paths, []model.PathKey{violation((bad + 1) % 6)}) {
				t.Fatalf("setup: findings before %+v", other.Findings)
			}
			old := finding(model.Violated, nil, violation(bad))
			old.New = false
			wantFindings(t, withExpectations(t, testWithBefore(t, b, other), roomy(), e), old)
		})
	}
	t.Run("several violate", func(t *testing.T) {
		a := withExpectations(t, sourceMany(t, 1, 4), roomy(), e)
		wantFindings(t, a, finding(model.Violated, nil, violation(1), violation(4)))
	})
}

// sourceTiers is one open workload per name, the picked ones labeled tier: x.
func sourceTiers(t testing.TB, rules model.RuleSet, names []string, picked ...string) model.Bundle {
	t.Helper()
	docs := []string{deploy("default", "server", "", "")}
	for _, n := range names {
		labels := "tier: none"
		if slices.Contains(picked, n) {
			labels = "tier: x"
		}
		docs = append(docs, deploy("default", n, labels, ""))
	}
	return testWithRules(lab(t, docs...), rules)
}

func TestSourcesForbiddenRuleWithOtherSourcesBefore(t *testing.T) {
	gone := dep("default", "gone")
	tier := selector{
		Namespaces: []string{"default"}, Labels: labels("tier", "x"),
		Endpoints: []model.EndpointKey{gone},
	}
	rules := testRules([]model.Expectation{
		testForbid("f", tier, only(dep("default", "server")), testBlock, tcpPorts(80, 80)),
	})
	// Before picks a, b, gone and z; after picks b, c and new.
	before := testBefore(t, sourceTiers(t, rules, []string{"a", "b", "c", "gone", "z"}, "a", "b", "z"))
	after := sourceTiers(t, rules, []string{"a", "b", "c", "new", "z"}, "b", "c", "new")
	subject := func(n string) string {
		return pathKey(dep("default", n), dep("default", "server"), model.ProtocolTCP, 0, 65535).String()
	}
	testWantNew(t, before, model.FindingForbidden, "f", map[string]bool{
		subject("a"): true, subject("b"): true, subject("gone"): true, subject("z"): true,
	})

	got := analyze(t, testWithBefore(t, after, before))
	testWantStatus(t, got, model.FindingForbidden, "f", model.Violated)
	testWantNew(t, got, model.FindingForbidden, "f", map[string]bool{
		subject("b"): false, subject("c"): true, subject("new"): true,
	})
	// The form naming gone picked it before and picks nothing now.
	testWantNew(t, got, model.FindingUnmatched, "f", map[string]bool{"f@sources.endpoints[0]": true})

	// Stale on both sides, the unmatched form is not New.
	again := got
	again.ID = testBeforeID
	stale := analyze(t, testWithBefore(t, after, again))
	testWantNew(t, stale, model.FindingUnmatched, "f", map[string]bool{"f@sources.endpoints[0]": false})
	testWantNew(t, stale, model.FindingForbidden, "f", map[string]bool{
		subject("b"): false, subject("c"): false, subject("new"): false,
	})
}

// The rule's only pair before is b to a; after, its sides pick a alone, which
// is no computed pair.
func TestSourcesForbiddenRuleLosingEveryComputedPair(t *testing.T) {
	a, b := dep("default", "a"), dep("default", "b")
	rules := testRules([]model.Expectation{testForbid("f",
		selector{Namespaces: []string{"default"}, Labels: labels("tier", "x")}, only(a),
		testBlock, tcpPorts(80, 80))})
	before := testBefore(t, sourceTiers(t, rules, []string{"a", "b"}, "a", "b"))
	testWantFindings(t, before, testForbiddenFinding("f", testBlock, model.Violated, nil,
		pathKey(b, a, model.ProtocolTCP, 0, 65535)))

	for name, after := range map[string]model.Bundle{
		"the other source relabeled": sourceTiers(t, rules, []string{"a", "b"}, "a"),
		"the other source removed":   sourceTiers(t, rules, []string{"a"}, "a"),
	} {
		t.Run(name, func(t *testing.T) {
			got := analyze(t, testWithBefore(t, after, before))
			testWantFindings(t, got, testUnmatchedFinding("f", testBlock, ""))

			again := got
			again.ID = testBeforeID
			old := testUnmatchedFinding("f", testBlock, "")
			old.New = false
			testWantFindings(t, analyze(t, testWithBefore(t, after, again)), old)
		})
	}
}

// The Service has port 80 and not 81, so the expectation is unverifiable
// although one of its sources reaches the backend.
func TestSourcesAnyThroughServiceWithUntranslatablePort(t *testing.T) {
	good, bad := dep("default", "good"), dep("default", "bad")
	backend := dep("default", "server")
	b := lab(t, deploy("default", "good", "", ""), deploy("default", "bad", "", ""),
		deploy("default", "server", "", ""), admit("server", "good"),
		service("default", "api", "server", "{port: 80}"))
	need := func(ports ...model.PortRange) model.Expectation {
		e := required(only(bad, good), selector{Service: "api"}, ports...)
		e.SourceQuantifier = model.QuantifyAny
		return e
	}
	// Setup: good satisfies the translatable port alone, and bad is denied it.
	a := withExpectations(t, b, roomy(), need(tcpPorts(80, 80)))
	wantFindings(t, a)
	wantAll(t, a, good, backend, model.Allow)
	wantAll(t, a, bad, backend, model.Deny)

	got := withExpectations(t, b, roomy(), need(tcpPorts(80, 80), tcpPorts(81, 81)))
	wantFindings(t, got, finding(model.Unverifiable,
		[]model.ReasonCode{model.ReasonServicePortUnresolved},
		pathKey(bad, backend, model.ProtocolTCP, 0, 65535)))
}

// sourceCheckCut checks that exactly the pairs from index first on are cut off
// and the others are those of full, in one pass over both.
func sourceCheckCut(t testing.TB, got, full testutil.Listed, first int) {
	t.Helper()
	index, cuts, j := -1, 0, 0
	var last ends
	for i := 0; i < len(full.Paths); {
		e := ends{full.Paths[i].Key.Source, full.Paths[i].Key.Destination}
		start := i
		for i < len(full.Paths) && full.Paths[i].Key.Source == e.source && full.Paths[i].Key.Destination == e.destination {
			i++
		}
		if e != last {
			index, last = index+1, e
		}
		expected := full.Paths[start:i]
		if index >= first {
			cuts++
			expected = nil
			for _, protocol := range []model.Protocol{model.ProtocolTCP, model.ProtocolUDP} {
				expected = append(expected, model.Path{
					Key:     pathKey(e.source, e.destination, protocol, 0, 65535),
					Verdict: model.Unknown, Reasons: []model.ReasonCode{model.ReasonAnalysisLimit},
				})
			}
		}
		if j+len(expected) > len(got.Paths) || !reflect.DeepEqual(got.Paths[j:j+len(expected)], expected) {
			t.Fatalf("pair %d %v (cut from %d): paths differ, want %+v", index, e, first, expected)
		}
		j += len(expected)
	}
	if j != len(got.Paths) || cuts == 0 {
		t.Fatalf("%d paths, want %d; %d pairs cut", len(got.Paths), j, cuts)
	}
}

// sourceCheckNumbers checks the one analysis-limit problem of an evaluation
// limit: the limit, and a need above it and at most total.
func sourceCheckNumbers(t testing.TB, a testutil.Listed, limit, total int) {
	t.Helper()
	p := problems(a, model.ReasonAnalysisLimit)
	if len(p) != 1 || p[0].Subject != "evaluations" || a.Status != model.AnalysisPartial {
		t.Fatalf("problems %+v, status %s; want one of evaluations, partial", p, a.Status)
	}
	rest, ok := strings.CutPrefix(p[0].Message, fmt.Sprintf("limit %d; ", limit))
	_, number, found := strings.Cut(rest, "at least ")
	digits := number
	if end := strings.IndexFunc(number, func(r rune) bool { return r < '0' || r > '9' }); end >= 0 {
		digits = number[:end]
	}
	need, err := strconv.Atoi(digits)
	if !ok || !found || err != nil || need <= limit || need > total {
		t.Errorf("message %q: want limit %d and \"at least N\" with %d < N <= %d", p[0].Message, limit, limit, total)
	}
}

// sourceEvaluations returns limits with the given evaluation budget.
func sourceEvaluations(n int) model.Limits {
	return limited(func(l *model.Limits) { l.Evaluations = n })
}

func TestSourcesEvaluationLimitAtAndInsideASource(t *testing.T) {
	b := sourceWorkloads(t, "a", "b", "c")
	full := analyze(t, b)
	// external-private and internet have 3 pairs each, a, b and c have 5.
	all := pairs(full)
	if len(all) != 21 || all[10].source != dep("default", "a") || all[11].source != dep("default", "b") ||
		all[15].source != dep("default", "b") || all[16].source != dep("default", "c") {
		t.Fatalf("setup: pairs %v", all)
	}
	// Every pair takes 2 evaluations.
	for name, tt := range map[string]struct{ limit, first int }{
		"last pair of a source": {20, 10},
		"at a source's start":   {22, 11},
		"one past a boundary":   {23, 11},
		"inside a source":       {26, 13},
		"inside, odd budget":    {27, 13},
		"the last source":       {32, 16},
	} {
		t.Run(name, func(t *testing.T) {
			got := analyzeLimits(t, b, sourceEvaluations(tt.limit))
			sourceCheckCut(t, got, full, tt.first)
			sourceCheckNumbers(t, got, tt.limit, 42)
		})
	}
}

// sourceJSON is the result of b under limits with procs processors.
func sourceJSON(t testing.TB, b model.Bundle, limits model.Limits, procs int) []byte {
	t.Helper()
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(procs))
	out, err := json.Marshal(analyzeLimits(t, b, limits))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// sourceMixed compares b with a previous result under a forbidden rule and a
// hygiene check, with sources removed, added and kept.
func sourceMixed(t testing.TB) model.Bundle {
	t.Helper()
	rules := testRules([]model.Expectation{
		testForbid("f", selector{All: true}, only(dep("default", "server")), testBlock, tcpPorts(80, 80)),
	}, testHygiene("host", model.CheckHostNetworkPod))
	before := testBefore(t, sourceTiers(t, rules, []string{"a", "c", "m", "z"}))
	after := testWithRules(lab(t, deploy("default", "server", "", ""), deploy("default", "b", "", ""),
		deploy("default", "c", "", ""), hostDeploy("default", "node-agent"),
		ingressPorts("default", "in", "server", "{port: 80}"),
		denyEgress("default")), rules)
	return testWithBefore(t, after, before)
}

func TestSourcesSameResultAtEveryParallelism(t *testing.T) {
	b := sourceMixed(t)
	a := analyze(t, b)
	if len(a.Changes) == 0 || len(a.Findings) == 0 {
		t.Fatalf("setup: %d changes, %d findings", len(a.Changes), len(a.Findings))
	}
	for name, limits := range map[string]model.Limits{"unlimited": roomy(), "cut": sourceEvaluations(31)} {
		t.Run(name, func(t *testing.T) {
			one := sourceJSON(t, b, limits, 1)
			if many := sourceJSON(t, b, limits, 8); !bytes.Equal(one, many) {
				t.Errorf("results differ:\n%s\n%s", one, many)
			}
		})
	}
}

// sourceContext is a context that becomes canceled at its at-th Err call, so
// the point of the cancellation does not depend on timing.
type sourceContext struct {
	context.Context
	cancel context.CancelFunc
	calls  atomic.Int64
	at     int64
}

// sourceCancelAt returns a context canceled at its at-th Err call; 0 never
// cancels, which counts the calls of a whole run.
func sourceCancelAt(at int64) *sourceContext {
	ctx, cancel := context.WithCancel(context.Background())
	return &sourceContext{Context: ctx, cancel: cancel, at: at}
}

func (c *sourceContext) Err() error {
	if c.calls.Add(1) == c.at {
		c.cancel()
	}
	return c.Context.Err()
}

func sourceWantStopped(t testing.TB, ctx context.Context, b model.Bundle, limits model.Limits, target error) {
	t.Helper()
	got, err := try(ctx, t, newAnalyzerWith(t, adapters(), limits), b)
	if !errors.Is(err, target) || !reflect.DeepEqual(got, model.Analysis{}) {
		t.Fatalf("error %v with %d paths and %d changes; want %v and no result",
			err, len(testutil.List(t, got).Paths), len(testutil.List(t, got).Changes), target)
	}
}

// sourceCalls is the Err calls of one whole run.
func sourceCalls(t testing.TB, b model.Bundle, limits model.Limits) int64 {
	t.Helper()
	ctx := sourceCancelAt(0)
	defer ctx.cancel()
	if _, err := try(ctx, t, newAnalyzerWith(t, adapters(), limits), b); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	return ctx.calls.Load()
}

func TestSourcesContextDoneBeforeTheCall(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	for name, b := range map[string]model.Bundle{"mixed": sourceMixed(t), "no workload": sourceWorkloads(t)} {
		t.Run(name, func(t *testing.T) {
			sourceWantStopped(t, canceled, b, roomy(), context.Canceled)
			sourceWantStopped(t, expired, b, roomy(), context.DeadlineExceeded)
		})
	}
}

// Cancels at every point where Analyze looks at the context, one call each.
func TestSourcesContextDoneDuringTheCall(t *testing.T) {
	var names []string
	for i := range 16 {
		names = append(names, fmt.Sprintf("w%02d", i))
	}
	plain := sourceWorkloads(t, names...)
	for name, b := range map[string]model.Bundle{"evaluation": plain, "comparison and rules": sourceMixed(t)} {
		t.Run(name, func(t *testing.T) {
			total := sourceCalls(t, b, roomy())
			if total == 0 {
				t.Fatal("setup: Analyze never looked at the context")
			}
			for at := int64(1); at <= total; at++ {
				ctx := sourceCancelAt(at)
				sourceWantStopped(t, ctx, b, roomy(), context.Canceled)
				ctx.cancel()
			}
		})
	}
}

// Past 65,536 pairs, the engine takes more than one window of them. 260
// workloads make 68,640 pairs: 260 from each network and 262 from each
// workload, so the second window starts near the 248th workload.
func TestSourcesBeyondOneWindow(t *testing.T) {
	const workloads, total = 260, 260 * 264
	var names []string
	for i := range workloads {
		names = append(names, fmt.Sprintf("w%03d", i))
	}
	b := sourceWorkloads(t, names...)
	full := analyze(t, b)
	if n := len(pairs(full)); n != total {
		t.Fatalf("setup: %d pairs, want %d", n, total)
	}

	t.Run("limit inside the second window", func(t *testing.T) {
		const first = 66_000
		got := analyzeLimits(t, b, sourceEvaluations(2*first+1))
		sourceCheckCut(t, got, full, first)
		sourceCheckNumbers(t, got, 2*first+1, 2*total)
	})

	t.Run("sources removed around the windows", func(t *testing.T) {
		extra := []string{"w000a", "w247a", "w248a", "w259a"}
		before := testBefore(t, sourceWorkloads(t, slices.Concat(names, extra)...))
		var gone []model.EndpointKey
		for _, n := range extra {
			gone = append(gone, dep("default", n))
		}
		compared := testWithBefore(t, b, before)
		got := analyze(t, compared)
		wantRemovedChanges(t, got, before, gone...)
		if !reflect.DeepEqual(got.Paths, full.Paths) {
			t.Error("paths differ from the run with no previous result")
		}
		if !bytes.Equal(sourceJSON(t, compared, roomy(), 1), sourceJSON(t, compared, roomy(), 8)) {
			t.Error("results differ between GOMAXPROCS 1 and 8")
		}
	})

	t.Run("context done", func(t *testing.T) {
		calls := sourceCalls(t, b, roomy())
		for _, at := range []int64{calls / 2, calls * 95 / 100, calls * 97 / 100, calls - 1, calls} {
			ctx := sourceCancelAt(at)
			sourceWantStopped(t, ctx, b, roomy(), context.Canceled)
			ctx.cancel()
		}
	})
}
