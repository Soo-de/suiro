package inputs_test

import (
	"context"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// fakeLoopSave is one SaveAnalysis call: the analysis given, the ID it got
// and the error returned.
type fakeLoopSave struct {
	analysis model.Analysis
	id       model.AnalysisID
	err      error
}

// fakeLoopAnalyses wraps an AnalysisStore. LatestBaseline and SaveAnalysis
// can be made to fail, and every SaveAnalysis call is logged.
type fakeLoopAnalyses struct {
	store.AnalysisStore

	mu          sync.Mutex
	latestErr   error
	saveErr     error
	latestCalls int
	attempts    []fakeLoopSave
	saveEvents  chan fakeLoopSave
}

func fakeNewLoopAnalyses(inner store.AnalysisStore) *fakeLoopAnalyses {
	return &fakeLoopAnalyses{AnalysisStore: inner, saveEvents: make(chan fakeLoopSave, 1000)}
}

func (s *fakeLoopAnalyses) LatestBaseline(ctx context.Context, env string) (model.Analysis, error) {
	s.mu.Lock()
	s.latestCalls++
	err := s.latestErr
	s.mu.Unlock()
	if err != nil {
		return model.Analysis{}, err
	}
	return s.AnalysisStore.LatestBaseline(ctx, env)
}

func (s *fakeLoopAnalyses) SaveAnalysis(ctx context.Context, a model.Analysis) (model.AnalysisID, error) {
	s.mu.Lock()
	err := s.saveErr
	s.mu.Unlock()
	var id model.AnalysisID
	if err == nil {
		id, err = s.AnalysisStore.SaveAnalysis(ctx, a)
	}
	rec := fakeLoopSave{analysis: a, id: id, err: err}
	s.mu.Lock()
	s.attempts = append(s.attempts, rec)
	s.mu.Unlock()
	s.saveEvents <- rec
	return id, err
}

func (s *fakeLoopAnalyses) setLatestErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latestErr = err
}

func (s *fakeLoopAnalyses) setSaveErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveErr = err
}

// saves returns every SaveAnalysis call so far, failed ones included.
func (s *fakeLoopAnalyses) saves() []fakeLoopSave {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.attempts)
}

func (s *fakeLoopAnalyses) latestBaselineCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latestCalls
}

// fakeAnalyzer wraps an analyzer. It records each Bundle, whether the ctx had
// a deadline and the most calls in flight at once, and can block, fail or
// return a result with other Limits.
type fakeAnalyzer struct {
	core.Analyzer

	mu          sync.Mutex
	bundles     []model.Bundle
	deadlines   []bool
	inflight    int
	maxInflight int
	gate        chan struct{} // set: Analyze waits for it to close
	untilDone   bool          // Analyze waits for its ctx to be done
	ignoreCtx   bool          // a gated Analyze waits for the gate only
	err         error
	limits      *model.Limits
	entered     chan struct{}

	linger         time.Duration // time Analyze takes to return once its ctx is done
	firstUntilDone bool          // the first call waits for its ctx, later ones run normally
	left           []time.Duration
}

func fakeNewAnalyzer(inner core.Analyzer) *fakeAnalyzer {
	return &fakeAnalyzer{Analyzer: inner, entered: make(chan struct{}, 1000)}
}

func (a *fakeAnalyzer) Analyze(ctx context.Context, b model.Bundle) (model.Analysis, error) {
	_, hasDeadline := ctx.Deadline()
	a.mu.Lock()
	a.bundles = append(a.bundles, b)
	a.deadlines = append(a.deadlines, hasDeadline)
	a.inflight++
	a.maxInflight = max(a.maxInflight, a.inflight)
	gate, untilDone, err, limits := a.gate, a.untilDone, a.err, a.limits
	ignoreCtx := a.ignoreCtx
	untilDone = untilDone || (a.firstUntilDone && len(a.bundles) == 1)
	linger := a.linger
	dl, _ := ctx.Deadline()
	a.left = append(a.left, time.Until(dl))
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.inflight--
		a.mu.Unlock()
	}()
	a.entered <- struct{}{}

	if untilDone {
		<-ctx.Done()
		time.Sleep(linger)
		return model.Analysis{}, ctx.Err()
	}
	if gate != nil && ignoreCtx {
		<-gate
	} else if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			time.Sleep(linger)
			return model.Analysis{}, ctx.Err()
		}
	}
	if err != nil {
		return model.Analysis{}, err
	}
	res, err := a.Analyzer.Analyze(ctx, b)
	if err == nil && limits != nil {
		res.Limits = *limits
	}
	return res, err
}

// blockUntilReleased makes Analyze wait until the returned function is
// called; the function may be called more than once.
func (a *fakeAnalyzer) blockUntilReleased() (release func()) {
	gate := make(chan struct{})
	a.mu.Lock()
	a.gate = gate
	a.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(gate) }) }
}

// blockIgnoringCtx is blockUntilReleased for an Analyze that does not return
// when its ctx is done, only when released.
func (a *fakeAnalyzer) blockIgnoringCtx() (release func()) {
	a.mu.Lock()
	a.ignoreCtx = true
	a.mu.Unlock()
	return a.blockUntilReleased()
}

// blockUntilCtxDone makes Analyze return its ctx's error once it is done.
func (a *fakeAnalyzer) blockUntilCtxDone() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.untilDone = true
}

func (a *fakeAnalyzer) failWith(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.err = err
}

// returnLimits makes the analyzer's results carry l instead of their own.
func (a *fakeAnalyzer) returnLimits(l model.Limits) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.limits = &l
}

func (a *fakeAnalyzer) calls() []model.Bundle {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.bundles)
}

func (a *fakeAnalyzer) callCount() int { return len(a.calls()) }

// hadDeadline tells, per call, whether Analyze's ctx had a deadline.
func (a *fakeAnalyzer) hadDeadline() []bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.deadlines)
}

// lingerAfterDone makes Analyze take d to return once its ctx is done.
func (a *fakeAnalyzer) lingerAfterDone(d time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.linger = d
}

// firstBlocksUntilCtxDone makes only the first Analyze call wait for its ctx.
func (a *fakeAnalyzer) firstBlocksUntilCtxDone() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.firstUntilDone = true
}

func (a *fakeAnalyzer) inFlight() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.inflight
}

// deadlineLeft is, per call, the time between the call and its ctx deadline.
func (a *fakeAnalyzer) deadlineLeft() []time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.left)
}

func (a *fakeAnalyzer) mostInFlight() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.maxInflight
}

// awaitCall waits until one more Analyze call has started, and returns its
// Bundle.
func (a *fakeAnalyzer) awaitCall(t *testing.T) model.Bundle {
	t.Helper()
	fakeAwait(t, a.entered, "an Analyze call")
	calls := a.calls()
	return calls[len(calls)-1]
}

// testLoopRun is a Service whose Run is going, with its fakes.
type testLoopRun struct {
	h       *testServiceHarness
	svc     *inputs.Service
	logs    *fakeLogs
	an      *fakeAnalyzer
	st      *fakeLoopAnalyses
	cancel  context.CancelFunc
	done    chan error
	stopped bool

	mu    sync.Mutex
	snaps map[model.SourceID]model.Snapshot
}

// newLoop builds the Service with the loop's fakes, without running it. The
// analyzer and the analysis store wrap the harness's, so h.analyses still
// sees every save.
func (h *testServiceHarness) newLoop(t *testing.T, mods ...func(*inputs.Config)) *testLoopRun {
	t.Helper()
	lr := &testLoopRun{
		h: h, logs: &fakeLogs{},
		an:    fakeNewAnalyzer(h.analyzer),
		st:    fakeNewLoopAnalyses(h.analyses),
		snaps: map[model.SourceID]model.Snapshot{},
	}
	all := append([]func(*inputs.Config){func(c *inputs.Config) {
		c.Log, c.Analyzer, c.AnalysisStore = lr.logs.logger(), lr.an, lr.st
	}}, mods...)
	lr.svc = h.open(t, all...)
	h.git.setGet(func(_ context.Context, key model.ReadKey) (model.Snapshot, error) {
		lr.mu.Lock()
		defer lr.mu.Unlock()
		return lr.snaps[key.Source], nil
	})
	return lr
}

// startLoop builds the Service and starts Run; the test's end stops it.
func (h *testServiceHarness) startLoop(t *testing.T, mods ...func(*inputs.Config)) *testLoopRun {
	t.Helper()
	lr := h.newLoop(t, mods...)
	ctx, cancel := context.WithCancel(context.Background())
	lr.cancel, lr.done = cancel, make(chan error, 1)
	go func() { lr.done <- lr.svc.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		h.git.shutdown()
		if lr.stopped {
			return
		}
		select {
		case err := <-lr.done:
			if err != nil {
				t.Errorf("Run = %v, want nil", err)
			}
		case <-time.After(fakeDeadline):
			t.Errorf("Run did not return after its context was cancelled")
		}
	})
	// A change that lands before a worker exists is not signalled to it, so
	// the test publishes only once every worker has asked for its first wait.
	lr.awaitWorkers(t, testLoopEnvironments(h.yaml))
	return lr
}

// stop cancels Run and requires it to return nil.
func (lr *testLoopRun) stop(t *testing.T) {
	t.Helper()
	lr.cancel()
	err := fakeAwait(t, lr.done, "Run to return")
	lr.stopped = true
	if err != nil {
		t.Errorf("Run = %v after cancel, want nil", err)
	}
}

// publish serves snap and emits a connected status announcing it as the
// target read; it returns once Reads has handled the status and the read.
func (lr *testLoopRun) publish(t *testing.T, w *fakeWatch, snap model.Snapshot, minute int) {
	t.Helper()
	lr.mu.Lock()
	lr.snaps[snap.Key.Source] = snap
	lr.mu.Unlock()
	w.emit(t, fakeStatus(snap.Key.Source, model.SourceConnected, fakeTarget(snap.Digest, minute)))
}

// publishAll publishes a read of namespace ns for each id.
func (lr *testLoopRun) publishAll(t *testing.T, w *fakeWatch, minute int, ns string, ids ...model.SourceID) {
	t.Helper()
	for _, id := range ids {
		lr.publish(t, w, fakeSnapshot(t, id, ns), minute)
	}
}

// testLoopEnvironments counts the environments a registrations fixture
// declares (the "- name:" lines before "applications:").
func testLoopEnvironments(yaml string) int {
	head, _, _ := strings.Cut(yaml, "\napplications:")
	return strings.Count(head, "\n  - name:")
}

// awaitWorkers waits until n FirstBaselineWait requests exist, one per
// worker started; the requests stay queued for the test to take.
func (lr *testLoopRun) awaitWorkers(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(fakeDeadline)
	for testLoopCount(lr, inputs.FirstBaselineWait) < n {
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d workers asked for FirstBaselineWait", testLoopCount(lr, inputs.FirstBaselineWait), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// propagate gives a Changed call time to reach a worker: nothing the Service
// exposes tells when it has. The pause grows with the scheduler lag a timer
// shows, so a loaded machine gets a longer one.
func (lr *testLoopRun) propagate() {
	const pause = 20 * time.Millisecond
	start := time.Now()
	time.Sleep(pause)
	if lag := time.Since(start) - pause; lag > 0 {
		time.Sleep(4 * lag)
	}
	runtime.Gosched()
}

// untilAnalysis fires QuietPeriod waits, each time the worker asks for one,
// until an Analyze call starts, and returns its Bundle. A change that
// arrived while a wait was pending makes the worker ask for a second one.
func (lr *testLoopRun) untilAnalysis(t *testing.T) model.Bundle {
	t.Helper()
	// entered may hold tokens of earlier calls; only a call beyond the ones
	// counted now is the one asked for.
	seen := lr.an.callCount()
	tm := lr.h.clock.next(t, inputs.QuietPeriod)
	for {
		tm.fire()
		timeout := time.After(fakeDeadline)
	wait:
		for {
			select {
			case <-lr.an.entered:
				if calls := lr.an.calls(); len(calls) > seen {
					return calls[seen]
				}
			case tm = <-lr.h.clock.pending(inputs.QuietPeriod):
				break wait
			case <-timeout:
				t.Fatal("no Analyze call and no further QuietPeriod wait")
			}
		}
	}
}

// awaitSave waits for the next SaveAnalysis call not yet awaited.
func (lr *testLoopRun) awaitSave(t *testing.T) fakeLoopSave {
	t.Helper()
	return fakeAwait(t, lr.st.saveEvents, "a SaveAnalysis call")
}

// firstBaseline fires waits until one baseline is analyzed and saved, and
// returns the saved analysis (as stored).
func (lr *testLoopRun) firstBaseline(t *testing.T) model.Analysis {
	t.Helper()
	lr.untilAnalysis(t)
	rec := lr.awaitSave(t)
	if rec.err != nil {
		t.Fatalf("SaveAnalysis: %v", rec.err)
	}
	fakeAwaitLog(t, lr.logs, "baseline saved", 1)
	got, err := lr.st.Analysis(context.Background(), rec.id)
	if err != nil {
		t.Fatalf("Analysis(%d): %v", rec.id, err)
	}
	return got
}

// quiesce lets in-transit change signals land and fires the QuietPeriod
// waits they asked for, until the worker asks for none.
func (lr *testLoopRun) quiesce(t *testing.T) {
	t.Helper()
	for {
		lr.propagate()
		select {
		case tm := <-lr.h.clock.pending(inputs.QuietPeriod):
			tm.fire()
		default:
			return
		}
	}
}

// nudge changes the Message of a source that has no read, so Reads reports
// a change of env; after the worker has reacted to the one before, it asks
// for a QuietPeriod wait. The returned timer is that wait.
func (lr *testLoopRun) nudge(t *testing.T, w *fakeWatch, id model.SourceID, n int) *fakeTimer {
	t.Helper()
	w.emit(t, fakeError(id, model.SourceConnecting, "", "nudge "+strconv.Itoa(n)))
	return lr.h.clock.next(t, inputs.QuietPeriod)
}

// fakeAwaitLog waits until logs holds at least n records with message msg.
func fakeAwaitLog(t *testing.T, logs *fakeLogs, msg string, n int) []fakeRecord {
	t.Helper()
	deadline := time.Now().Add(fakeDeadline)
	for {
		if got := logs.named(msg); len(got) >= n {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d log record(s) %q; have %v", n, msg, fakeAllRecords(logs))
		}
		time.Sleep(time.Millisecond)
	}
}

// testLoopReasons returns the reasons of the problems of b about subject.
func testLoopReasons(b model.Bundle, subject string) []model.ReasonCode {
	var out []model.ReasonCode
	for _, p := range b.Problems {
		if p.Subject == subject {
			out = append(out, p.Reason)
		}
	}
	return out
}

// testLoopTwoSources is a file with one environment, prod, and two sources.
func testLoopTwoSources() string {
	return testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod"))
}

// testLoopTwoEnvironments is a file with prod (source prod/t/a) and dev (dev/t/b).
func testLoopTwoEnvironments() string {
	return testRegistrations([]string{"prod", "dev"}, fakeApp("a", "prod"), fakeApp("b", "dev"))
}

// testLoopStart starts the loop over yaml and returns it with the git Watch.
func testLoopStart(t *testing.T, yaml string, mods ...func(*inputs.Config)) (*testLoopRun, *fakeWatch) {
	t.Helper()
	h := testServiceSetup(t, yaml)
	lr := h.startLoop(t, mods...)
	return lr, h.git.nextWatch(t)
}

func fakeAllRecords(l *fakeLogs) []fakeRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.records)
}
