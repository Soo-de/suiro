package inputs_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
)

// testLoads records what was loaded, as "latest:<env>", "snapshot:<env>",
// "profile:<env>", "rules" and "pathset", and can hold one load until the test
// ends it.
type testLoads struct {
	mu    sync.Mutex
	seen  []string
	gates map[string]*testGate
}

type testGate struct {
	reached chan struct{}
	end     chan error
}

func testNewLoads() *testLoads { return &testLoads{gates: map[string]*testGate{}} }

// hold makes the next load of key wait for an error (or nil) sent to the gate.
func (l *testLoads) hold(key string) *testGate {
	g := &testGate{reached: make(chan struct{}), end: make(chan error, 1)}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.gates[key] = g
	return g
}

func (l *testLoads) load(ctx context.Context, key string) error {
	l.mu.Lock()
	l.seen = append(l.seen, key)
	g := l.gates[key]
	delete(l.gates, key)
	l.mu.Unlock()
	if g == nil {
		return nil
	}
	close(g.reached)
	select {
	case err := <-g.end:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *testLoads) mark() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.seen)
}

func (l *testLoads) since(mark int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.seen[mark:])
}

// sinceOf is since, for the loads that name env.
func (l *testLoads) sinceOf(mark int, env string) []string {
	return slices.DeleteFunc(l.since(mark), func(k string) bool { return !strings.HasSuffix(k, ":"+env) })
}

type testLoadAnalyses struct {
	store.AnalysisStore
	l *testLoads
}

func (s testLoadAnalyses) LatestBaseline(ctx context.Context, env string) (model.Analysis, error) {
	if err := s.l.load(ctx, "latest:"+env); err != nil {
		return model.Analysis{}, err
	}
	return s.AnalysisStore.LatestBaseline(ctx, env)
}

func (s testLoadAnalyses) PathSet(ctx context.Context, id model.AnalysisID) (model.PathSet, error) {
	if err := s.l.load(ctx, "pathset"); err != nil {
		return model.PathSet{}, err
	}
	return s.AnalysisStore.PathSet(ctx, id)
}

type testLoadReads struct {
	store.ReadStore
	l *testLoads
}

func (s testLoadReads) Snapshot(ctx context.Context, key model.ReadKey, d model.Digest) (model.Snapshot, error) {
	env, _, _ := strings.Cut(string(key.Source), "/")
	if err := s.l.load(ctx, "snapshot:"+env); err != nil {
		return model.Snapshot{}, err
	}
	return s.ReadStore.Snapshot(ctx, key, d)
}

type testLoadProfiles struct {
	store.ProfileStore
	l *testLoads
}

func (s testLoadProfiles) Profile(ctx context.Context, env string) (model.ClusterProfile, error) {
	return model.ClusterProfile{}, s.l.load(ctx, "profile:"+env)
}

type testLoadRules struct {
	store.RuleStore
	l *testLoads
}

func (s testLoadRules) RuleSet(ctx context.Context, _ int64) (model.RuleSet, error) {
	return model.RuleSet{}, s.l.load(ctx, "rules")
}

// testHeld is an analyzer whose every call waits for the test to end it.
type testHeld struct {
	core.Analyzer
	calls chan *testHeldCall

	mu       sync.Mutex
	inflight int
	most     int
	deaf     bool // calls wait for the test even once their ctx is done
	all      []*testHeldCall
}

type testHeldCall struct {
	bundle model.Bundle
	left   time.Duration // time to the deadline when the call started
	end    chan testHeldEnd
}

type testHeldEnd struct {
	err         error
	otherLimits bool
}

func (c *testHeldCall) finish(e testHeldEnd) {
	select {
	case c.end <- e:
	default:
	}
}

func (c *testHeldCall) release()    { c.finish(testHeldEnd{}) }
func (c *testHeldCall) env() string { return c.bundle.Environment }

func (a *testHeld) Analyze(ctx context.Context, b model.Bundle) (model.Analysis, error) {
	dl, _ := ctx.Deadline()
	call := &testHeldCall{bundle: b, left: time.Until(dl), end: make(chan testHeldEnd, 1)}
	a.mu.Lock()
	a.inflight++
	a.most = max(a.most, a.inflight)
	a.all = append(a.all, call)
	done := ctx.Done()
	if a.deaf {
		done = nil
	}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.inflight--
		a.mu.Unlock()
	}()
	a.calls <- call

	select {
	case e := <-call.end:
		if e.err != nil {
			return model.Analysis{}, e.err
		}
		res, err := a.Analyzer.Analyze(ctx, b)
		if e.otherLimits {
			res.Limits.Evaluations++
		}
		return res, err
	case <-done:
		return model.Analysis{}, ctx.Err()
	}
}

func (a *testHeld) next(t *testing.T) *testHeldCall {
	t.Helper()
	return fakeAwait(t, a.calls, "an Analyze call")
}

// nextOf is next, for a call that must be of env.
func (a *testHeld) nextOf(t *testing.T, env string) *testHeldCall {
	t.Helper()
	c := a.next(t)
	if c.env() != env {
		t.Fatalf("Analyze called for %q, want %q", c.env(), env)
	}
	return c
}

func (a *testHeld) none(t *testing.T) {
	t.Helper()
	fakeNever(t, a.calls, "Analyze call while every slot is held")
}

func (a *testHeld) mostAtOnce() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.most
}

func (a *testHeld) releaseAll() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range a.all {
		c.release()
	}
}

type testParallel struct {
	lr    *testLoopRun
	w     *fakeWatch
	loads *testLoads
	an    *testHeld
}

// testParallelYAML declares envs, each with one application named after it.
func testParallelYAML(envs ...string) string {
	apps := make([]testApp, len(envs))
	for i, e := range envs {
		apps[i] = fakeApp(e, e)
	}
	return testRegistrations(envs, apps...)
}

func testParallelSource(env string) model.SourceID { return model.SourceID(env + "/t/" + env) }

// testParallelRun starts the loop of h with limit slots, every load recorded
// and every Analyze held.
func testParallelRun(t *testing.T, h *testServiceHarness, limit int, mods ...func(*inputs.Config)) *testParallel {
	t.Helper()
	p := &testParallel{
		loads: testNewLoads(),
		an:    &testHeld{Analyzer: h.analyzer, calls: make(chan *testHeldCall, 100)},
	}
	all := append([]func(*inputs.Config){func(c *inputs.Config) {
		c.ParallelAnalyses = limit
		c.Analyzer = p.an
		c.AnalysisStore = testLoadAnalyses{c.AnalysisStore, p.loads}
		c.ReadStore = testLoadReads{c.ReadStore, p.loads}
		c.ProfileStore = testLoadProfiles{l: p.loads}
		c.RuleStore = testLoadRules{l: p.loads}
	}}, mods...)
	p.lr = h.startLoop(t, all...)
	p.w = h.git.nextWatch(t)
	// Runs before the loop is stopped, so a deaf call cannot hang Run.
	t.Cleanup(p.an.releaseAll)
	return p
}

func testParallelStart(t *testing.T, limit int, envs []string, mods ...func(*inputs.Config)) *testParallel {
	t.Helper()
	return testParallelRun(t, testServiceSetup(t, testParallelYAML(envs...)), limit, mods...)
}

// ask publishes a read of env's source and fires its worker's quiet waits, so
// that the worker is running or waiting for its turn on return.
func (p *testParallel) ask(t *testing.T, env string) {
	t.Helper()
	p.askWith(t, fakeSnapshot(t, testParallelSource(env), "x"), 1)
}

func (p *testParallel) askWith(t *testing.T, snap model.Snapshot, minute int) {
	t.Helper()
	p.lr.publish(t, p.w, snap, minute)
	p.lr.propagate()
	p.lr.h.clock.next(t, inputs.QuietPeriod).fire()
	p.lr.quiesce(t)
}

func (p *testParallel) awaitSaves(t *testing.T, n int) []fakeLoopSave {
	t.Helper()
	var out []fakeLoopSave
	for range n {
		rec := p.lr.awaitSave(t)
		if rec.err != nil {
			t.Fatalf("SaveAnalysis: %v", rec.err)
		}
		out = append(out, rec)
	}
	return out
}

func testWantNoLoads(t *testing.T, got []string, what string) {
	t.Helper()
	if len(got) != 0 {
		t.Errorf("loaded %v %s, want nothing", got, what)
	}
}

func TestParallelAnalysesLimit(t *testing.T) {
	for name, tt := range map[string]struct {
		limit int
		envs  []string
	}{
		"one at a time": {1, []string{"a", "b"}},
		"two at once":   {2, []string{"a", "b", "c"}},
		"three at once": {3, []string{"a", "b", "c", "d"}},
	} {
		t.Run(name, func(t *testing.T) {
			p := testParallelStart(t, tt.limit, tt.envs)
			var held []*testHeldCall
			for _, env := range tt.envs[:tt.limit] {
				p.ask(t, env)
				held = append(held, p.an.nextOf(t, env))
			}
			last := tt.envs[tt.limit]
			mark := p.loads.mark()
			p.ask(t, last)
			p.an.none(t)
			testWantNoLoads(t, p.loads.since(mark), "while "+last+" waits")

			held[0].release()
			c := p.an.nextOf(t, last)
			for _, kind := range []string{"latest:", "snapshot:", "profile:"} {
				if !slices.Contains(p.loads.since(mark), kind+last) {
					t.Errorf("%s%s was not loaded after it got its turn: %v", kind, last, p.loads.since(mark))
				}
			}
			c.release()
			p.an.releaseAll()
			p.awaitSaves(t, len(tt.envs))
			if got := p.an.mostAtOnce(); got != tt.limit {
				t.Errorf("%d Analyze calls at most at once, want %d", got, tt.limit)
			}
		})
	}
}

func TestParallelWaitingEnvironmentsRunInTheOrderTheyAsked(t *testing.T) {
	p := testParallelStart(t, 1, []string{"a", "b", "c", "d", "e"})
	order := []string{"a", "c", "e", "b", "d"}
	p.ask(t, order[0])
	running := p.an.nextOf(t, order[0])
	for _, env := range order[1:] {
		p.ask(t, env)
		time.Sleep(fakeQuiet)
	}
	for _, env := range order[1:] {
		running.release()
		running = p.an.nextOf(t, env)
	}
	running.release()
	p.awaitSaves(t, len(order))
}

func TestParallelWaitingEnvironmentAnalyzesTheReadHeldAtItsTurn(t *testing.T) {
	p := testParallelStart(t, 1, []string{"a", "b"})
	p.ask(t, "a")
	first := p.an.nextOf(t, "a")
	old := fakeSnapshot(t, testParallelSource("b"), "x")
	p.askWith(t, old, 1)
	p.an.none(t)

	newer := fakeSnapshot(t, testParallelSource("b"), "ns-y")
	p.lr.publish(t, p.w, newer, 2)
	p.lr.propagate()
	if got := p.lr.h.reads.latest(t, newer.Key); got != newer.Digest {
		t.Fatalf("stored read = %s, want the new one %s", got, newer.Digest)
	}
	first.release()
	second := p.an.nextOf(t, "b")
	if got, want := testLoopBundleDigests(second.bundle), []model.Digest{newer.Digest}; !slices.Equal(got, want) {
		t.Errorf("first Analyze of b got %v, want the new read %v", got, want)
	}
	second.release()
}

func TestParallelStopWhileWaiting(t *testing.T) {
	p := testParallelStart(t, 1, []string{"a", "b", "c", "d"})
	p.ask(t, "a")
	p.an.nextOf(t, "a")
	mark := p.loads.mark()
	for _, env := range []string{"b", "c", "d"} {
		p.ask(t, env)
	}
	p.an.none(t)

	p.lr.stop(t)
	testWantNoLoads(t, p.loads.since(mark), "for environments that waited when the Service stopped")
	if n := len(p.an.calls); n != 0 {
		t.Errorf("%d Analyze calls for environments that waited", n)
	}
	if got := p.lr.st.saves(); len(got) != 0 {
		t.Errorf("saves after stop: %+v", got)
	}
	testLoopSilentAfterRun(t, p.lr, p.w)
}

func TestParallelRemovedWhileWaiting(t *testing.T) {
	p := testParallelStart(t, 1, []string{"a", "b", "c"})
	p.ask(t, "a")
	first := p.an.nextOf(t, "a")
	mark := p.loads.mark()
	p.ask(t, "b")
	p.ask(t, "c")
	p.an.none(t)

	testLoopReload(t, p.lr, testParallelYAML("a", "c"))
	p.lr.propagate()
	first.release()
	p.an.nextOf(t, "c").release()
	for _, rec := range p.awaitSaves(t, 2) {
		if rec.analysis.Environment == "b" {
			t.Errorf("saved an analysis of the removed environment")
		}
	}
	p.an.none(t)
	testWantNoLoads(t, p.loads.sinceOf(mark, "b"), "for the removed environment")
}

// testHoldLog holds the goroutine that logs msg until release is closed.
type testHoldLog struct {
	slog.Handler
	msg     string
	release <-chan struct{}
}

func (h testHoldLog) Handle(ctx context.Context, r slog.Record) error {
	err := h.Handler.Handle(ctx, r)
	if r.Message == h.msg {
		<-h.release
	}
	return err
}

// A reload logs after the new registrations are in force and before it names
// the changed environments, so holding that line keeps every worker's ctx live.
func TestParallelRemovedWaiterGetsTheSlotBeforeItsCancel(t *testing.T) {
	release := make(chan struct{})
	p := testParallelStart(t, 1, []string{"a", "b", "c"}, func(c *inputs.Config) {
		c.Log = slog.New(testHoldLog{c.Log.Handler(), "registrations reloaded", release})
	})
	// Runs before the loop is stopped, which waits for the held reload.
	t.Cleanup(func() { close(release) })
	p.ask(t, "a")
	first := p.an.nextOf(t, "a")
	mark := p.loads.mark()
	p.ask(t, "b")
	p.ask(t, "c")
	p.an.none(t)

	fakeWriteRegistrations(t, p.lr.h.path, testParallelYAML("c"))
	p.lr.h.clock.next(t, fakeReload).fire()
	fakeAwaitLog(t, p.lr.logs, "registrations reloaded", 1)

	// b is ahead of c, so c's call shows that b had the slot and gave it up.
	first.release()
	p.an.nextOf(t, "c").release()
	testWantNoLoads(t, p.loads.sinceOf(mark, "b"), "for the removed environment")
	for {
		rec := p.awaitSaves(t, 1)[0]
		if rec.analysis.Environment == "b" {
			t.Errorf("saved an analysis of the removed environment")
		}
		if rec.analysis.Environment == "c" {
			break
		}
	}
}

func TestParallelRemovedWhileRunningFreesItsSlot(t *testing.T) {
	p := testParallelStart(t, 1, []string{"a", "b"})
	p.ask(t, "a")
	p.an.nextOf(t, "a")
	p.ask(t, "b")
	p.an.none(t)

	testLoopReload(t, p.lr, testParallelYAML("b"))
	p.an.nextOf(t, "b").release()
	if rec := p.awaitSaves(t, 1)[0]; rec.analysis.Environment != "b" {
		t.Errorf("saved %q, want only b", rec.analysis.Environment)
	}
}

func TestParallelNoSourcesTakesNoSlot(t *testing.T) {
	p := testParallelStart(t, 1, []string{"a"})
	p.ask(t, "a")
	first := p.an.nextOf(t, "a")

	testLoopReload(t, p.lr, testRegistrations([]string{"a", "empty"}, fakeApp("a", "a")))
	got := fakeAwaitLog(t, p.lr.logs, "environment has no sources; no baseline", 1)
	if got[0].attrs["environment"] != "empty" {
		t.Errorf("record = %v, want one naming empty", got[0])
	}
	first.release()
}

// testParallelPrepare asks for prod, whose run stops at its first
// LatestBaseline, then for dev, which queues behind it.
func testParallelPrepare(t *testing.T, p *testParallel) *testGate {
	t.Helper()
	gate := p.loads.hold("latest:prod")
	p.ask(t, "prod")
	fakeAwait(t, gate.reached, "prod to load")
	mark := p.loads.mark()
	p.ask(t, "dev")
	p.an.none(t)
	testWantNoLoads(t, p.loads.sinceOf(mark, "dev"), "while dev waits")
	return gate
}

func TestParallelEveryEndOfARunFreesTheSlot(t *testing.T) {
	boom := errors.New("boom")
	// Each case ends prod's run; dev is queued behind it.
	for name, end := range map[string]func(t *testing.T, p *testParallel, prod *testHeldCall){
		"saved": func(t *testing.T, p *testParallel, prod *testHeldCall) {
			prod.release()
			p.awaitSaves(t, 1)
		},
		"failed": func(t *testing.T, p *testParallel, prod *testHeldCall) {
			prod.finish(testHeldEnd{err: boom})
			fakeAwaitLog(t, p.lr.logs, "baseline failed", 1)
			p.awaitSaves(t, 1)
		},
		"timed out": func(t *testing.T, p *testParallel, _ *testHeldCall) {
			fakeAwaitLog(t, p.lr.logs, "baseline timed out", 1)
			p.awaitSaves(t, 1)
		},
		"save failed": func(t *testing.T, p *testParallel, prod *testHeldCall) {
			p.lr.st.setSaveErr(boom)
			prod.release()
			p.lr.awaitSave(t)
			fakeAwaitLog(t, p.lr.logs, "saving the baseline failed", 1)
			p.lr.st.setSaveErr(nil)
		},
		"failed record not saved": func(t *testing.T, p *testParallel, prod *testHeldCall) {
			p.lr.st.setSaveErr(boom)
			prod.finish(testHeldEnd{err: boom})
			p.lr.awaitSave(t)
			fakeAwaitLog(t, p.lr.logs, "saving the failed baseline failed", 1)
			p.lr.st.setSaveErr(nil)
		},
		"other limits": func(t *testing.T, p *testParallel, prod *testHeldCall) {
			prod.finish(testHeldEnd{otherLimits: true})
			fakeAwaitLog(t, p.lr.logs, "analyzer limits differ from Config.Limits", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var mods []func(*inputs.Config)
			if name == "timed out" {
				mods = append(mods, func(c *inputs.Config) { c.AnalysisTimeout = 500 * time.Millisecond })
			}
			p := testParallelStart(t, 1, []string{"prod", "dev"}, mods...)
			gate := testParallelPrepare(t, p)
			gate.end <- nil
			end(t, p, p.an.nextOf(t, "prod"))
			p.an.nextOf(t, "dev").release()
			p.awaitSaves(t, 1)
		})
	}
}

func TestParallelPostponedRunFreesTheSlot(t *testing.T) {
	p := testParallelStart(t, 1, []string{"prod", "dev"})
	gate := testParallelPrepare(t, p)
	gate.end <- errors.New("disk on fire")
	fakeAwaitLog(t, p.lr.logs, "baseline postponed", 1)
	// prod's retry wait is not fired: dev must not depend on it.
	p.an.nextOf(t, "dev").release()
	p.awaitSaves(t, 1)
}

func TestParallelSkippedRunFreesTheSlot(t *testing.T) {
	p := testParallelStart(t, 1, []string{"prod", "dev"})
	p.ask(t, "prod")
	p.an.nextOf(t, "prod").release()
	p.awaitSaves(t, 1)

	// A new read and back again before the quiet wait ends: nothing changed.
	gate := p.loads.hold("latest:prod")
	p.lr.publish(t, p.w, fakeSnapshot(t, testParallelSource("prod"), "ns-y"), 2)
	p.lr.publish(t, p.w, fakeSnapshot(t, testParallelSource("prod"), "x"), 3)
	p.lr.propagate()
	p.lr.h.clock.next(t, inputs.QuietPeriod).fire()
	p.lr.quiesce(t)
	fakeAwait(t, gate.reached, "prod to load")
	p.ask(t, "dev")
	p.an.none(t)
	gate.end <- nil

	fakeAwaitLog(t, p.lr.logs, "baseline unchanged", 1)
	p.an.nextOf(t, "dev").release()
	p.awaitSaves(t, 1)
}

func TestParallelOutdatedBaselineKeepsOneSlot(t *testing.T) {
	h := testServiceSetup(t, testParallelYAML("prod", "dev"))
	stored := testRebuildRead(t, testParallelSource("prod"), nil, "a")
	r := testRebuildStore(t, h, testRebuildCase{snaps: []model.Snapshot{stored}})
	b := r.bundle
	b.AlgorithmVersion = model.AlgorithmVersion + 1
	fp, err := model.ComputeFingerprint(b, testServiceLimits)
	if err != nil {
		t.Fatal(err)
	}
	testRebuildEdit(t, h, r, func(a *model.Analysis) {
		a.AlgorithmVersion, a.Fingerprint = model.AlgorithmVersion+1, fp
	})
	p := testParallelRun(t, h, 1)

	p.askWith(t, testRebuildRead(t, testParallelSource("prod"), nil, "other"), 2)
	again := p.an.nextOf(t, "prod")
	if again.bundle.Before != nil {
		t.Fatalf("first call has Before %d, want the re-analysis with none", again.bundle.Before.ID)
	}
	mark := p.loads.mark()
	p.ask(t, "dev")
	p.an.none(t)
	testWantNoLoads(t, p.loads.sinceOf(mark, "dev"), "during the re-analysis")

	again.release()
	current := p.an.nextOf(t, "prod")
	if current.bundle.Before == nil {
		t.Errorf("second call has no Before")
	}
	p.an.none(t)
	current.release()
	p.an.nextOf(t, "dev").release()
	p.awaitSaves(t, 3)
}

// The deadline starts at the Analyze call, whatever waiting and loading took.
func TestParallelDeadlineStartsAtTheAnalyzeCall(t *testing.T) {
	const timeout = 800 * time.Millisecond
	p := testParallelStart(t, 1, []string{"prod", "dev"}, func(c *inputs.Config) { c.AnalysisTimeout = timeout })
	p.an.deaf = true
	p.ask(t, "prod")
	first := p.an.nextOf(t, "prod")
	gate := p.loads.hold("latest:dev")
	p.ask(t, "dev")

	time.Sleep(timeout + 100*time.Millisecond) // dev waits for its turn
	first.release()
	fakeAwait(t, gate.reached, "dev to load")
	time.Sleep(timeout / 2) // dev is loading
	gate.end <- nil
	second := p.an.nextOf(t, "dev")
	if second.left < timeout*3/4 {
		t.Errorf("deadline left = %v, want about %v", second.left, timeout)
	}
	second.release()
}

func TestParallelRebuildNeedsNoSlot(t *testing.T) {
	for name, limit := range map[string]int{"one slot": 1, "two slots": 2} {
		t.Run(name, func(t *testing.T) {
			envs := []string{"a", "b", "kept"}
			h := testServiceSetup(t, testParallelYAML(envs...))
			r := testRebuildStore(t, h, testRebuildCase{env: "kept", snaps: []model.Snapshot{
				testRebuildRead(t, testParallelSource("kept"), nil, "ns-n"),
			}})
			p := testParallelRun(t, h, limit, func(c *inputs.Config) { c.ProfileStore, c.RuleStore = nil, nil })
			for _, env := range envs[:limit] {
				p.ask(t, env)
				p.an.nextOf(t, env)
			}
			done := make(chan error, 1)
			a := r.analysis.ToModel(t)
			go func() {
				_, err := p.lr.svc.Rebuild(context.Background(), a)
				done <- err
			}()
			if err := fakeAwait(t, done, "Rebuild while every slot is held"); err != nil {
				t.Errorf("Rebuild = %v", err)
			}
		})
	}
}

func TestNewServiceParallelAnalyses(t *testing.T) {
	const want = "inputs: Config.ParallelAnalyses must be at least 1"
	for _, n := range []int{0, -1, -100} {
		h := testServiceSetup(t, testServiceYAML())
		svc, err := h.try(func(c *inputs.Config) { c.ParallelAnalyses = n })
		if err == nil || err.Error() != want {
			t.Errorf("New with %d = %v, want %q", n, err, want)
		}
		if svc != nil {
			t.Errorf("New with %d returned a Service", n)
		}
	}
	for _, n := range []int{1, 2, 16, 17, 1000} {
		h := testServiceSetup(t, testServiceYAML())
		h.open(t, func(c *inputs.Config) { c.ParallelAnalyses = n })
	}
}

func TestNewServiceParallelAnalysesIsCheckedLast(t *testing.T) {
	for want, mod := range map[string]func(*inputs.Config){
		"inputs: Config.AnalysisStore is required":           func(c *inputs.Config) { c.AnalysisStore = nil },
		"inputs: Config.Analyzer is required":                func(c *inputs.Config) { c.Analyzer = nil },
		"inputs: Config.AnalysisTimeout must be positive":    func(c *inputs.Config) { c.AnalysisTimeout = 0 },
		"inputs: every Config.Limits field must be positive": func(c *inputs.Config) { c.Limits.Rules = 0 },
	} {
		h := testServiceSetup(t, testServiceYAML())
		_, err := h.try(mod, func(c *inputs.Config) { c.ParallelAnalyses = 0 })
		if err == nil || err.Error() != want {
			t.Errorf("New = %v, want %q", err, want)
		}
	}
}
