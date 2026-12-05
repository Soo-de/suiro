package gitcollector

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
)

// testWait bounds every channel wait; it only fails a hung test and never
// lets scheduled time pass.
const testWait = 10 * time.Second

// testQuietFor is how long a "nothing happens" check lets the service run.
const testQuietFor = 40 * time.Millisecond

// testEventually polls cond until it holds; the bound only fails a hang.
func testEventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(testWait)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// ---- scheduling clock ----

type fakeTimer struct {
	at   time.Time
	ch   chan time.Time
	live bool
	seq  int
}

// fakeSchedClock is a Clock whose timers fire only when Advance passes them.
type fakeSchedClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
	seq    int
}

var _ Clock = (*fakeSchedClock)(nil)

func fakeNewSchedClock() *fakeSchedClock {
	return &fakeSchedClock{now: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeSchedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeSchedClock) Timer(at time.Time) (<-chan time.Time, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tm := &fakeTimer{at: at, ch: make(chan time.Time, 1), seq: c.seq}
	c.seq++
	if !at.After(c.now) {
		tm.ch <- c.now
		return tm.ch, func() {}
	}
	tm.live = true
	c.timers = append(c.timers, tm)
	return tm.ch, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		tm.live = false
	}
}

// Advance moves the clock by d, firing the timers it passes in deadline order.
func (c *fakeSchedClock) Advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	for {
		var next *fakeTimer
		for _, tm := range c.timers {
			if !tm.live || tm.at.After(target) {
				continue
			}
			if next == nil || tm.at.Before(next.at) || (tm.at.Equal(next.at) && tm.seq < next.seq) {
				next = tm
			}
		}
		if next == nil {
			break
		}
		next.live = false
		if next.at.After(c.now) {
			c.now = next.at
		}
		next.ch <- c.now
	}
	c.now = target
	c.timers = slices.DeleteFunc(c.timers, func(tm *fakeTimer) bool { return !tm.live })
	c.mu.Unlock()
}

// liveTimers returns the deadlines of the timers not yet fired or stopped.
func (c *fakeSchedClock) liveTimers() []time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []time.Time
	for _, tm := range c.timers {
		if tm.live {
			out = append(out, tm.at)
		}
	}
	return out
}

// waitTimer blocks until a live timer with exactly this deadline exists.
func (c *fakeSchedClock) waitTimer(t *testing.T, at time.Time) {
	t.Helper()
	testEventually(t, fmt.Sprintf("a timer at %s (live: %v)", at.Format(time.TimeOnly), c.liveTimers()), func() bool {
		return slices.ContainsFunc(c.liveTimers(), at.Equal)
	})
}

// ---- reader ----

const (
	fakeOpResolve = "resolve"
	fakeOpReadAt  = "readat"
)

// fakeAnswer is what the test answers a reader call with.
type fakeAnswer struct {
	sha  string
	snap model.Snapshot
	err  error
}

// fakeCall is one Resolve or ReadAt call waiting for the test's answer.
type fakeCall struct {
	Op       string
	Source   model.SourceID
	Src      model.Source // the source as the reader got it
	Revision string       // ReadAt only
	Ctx      context.Context

	reply    chan fakeAnswer
	once     sync.Once
	deaf     atomic.Bool   // ignores cancellation, see ignoreCancel
	returned chan struct{} // closed when the call has returned to the service
}

// ignoreCancel makes the call return only what the test answers, even after its
// ctx is done. Set it before anything cancels the ctx. A call still unanswered
// when the test ends is released, so the service can close.
func (c *fakeCall) ignoreCancel(t *testing.T) {
	t.Helper()
	c.deaf.Store(true)
	t.Cleanup(func() { c.fail(errors.New("released at the end of the test")) })
}

// waitReturned waits until the answer has been handed back to the service.
func (c *fakeCall) waitReturned(t *testing.T) {
	t.Helper()
	select {
	case <-c.returned:
	case <-time.After(testWait):
		t.Fatalf("the %s call for %s did not return", c.Op, c.Source)
	}
}

func (c *fakeCall) answer(a fakeAnswer) { c.once.Do(func() { c.reply <- a }) }

// resolved answers a Resolve with sha.
func (c *fakeCall) resolved(sha string) { c.answer(fakeAnswer{sha: sha}) }

// read answers a ReadAt with snap.
func (c *fakeCall) read(snap model.Snapshot) { c.answer(fakeAnswer{snap: snap}) }

// fail answers with err.
func (c *fakeCall) fail(err error) { c.answer(fakeAnswer{err: err}) }

// fakeReader is a SourceReader the test answers call by call. An unanswered
// call returns ctx.Err() once its ctx is done, unless it ignores cancellation.
type fakeReader struct {
	calls chan *fakeCall

	mu      sync.Mutex
	pending []*fakeCall // received from calls but not yet taken by a wait
	log     []fakeLogged
	cur     int
	max     int
	auto    func(c *fakeCall) (fakeAnswer, bool)
}

// fakeLogged is the record of one call.
type fakeLogged struct {
	Op       string
	Source   model.SourceID
	Revision string
}

var _ SourceReader = (*fakeReader)(nil)

func fakeNewReader() *fakeReader { return &fakeReader{calls: make(chan *fakeCall, 4096)} }

// setAuto answers calls on its own when fn returns true; others reach the test.
func (r *fakeReader) setAuto(fn func(c *fakeCall) (fakeAnswer, bool)) {
	r.mu.Lock()
	r.auto = fn
	r.mu.Unlock()
}

func (r *fakeReader) do(ctx context.Context, op string, src model.Source, rev string) (fakeAnswer, error) {
	c := &fakeCall{Op: op, Source: src.ID, Src: src, Revision: rev, Ctx: ctx, reply: make(chan fakeAnswer, 1), returned: make(chan struct{})}
	defer close(c.returned)
	r.mu.Lock()
	r.log = append(r.log, fakeLogged{op, src.ID, rev})
	r.cur++
	r.max = max(r.max, r.cur)
	auto := r.auto
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.cur--
		r.mu.Unlock()
	}()
	if auto != nil {
		if a, ok := auto(c); ok {
			return a, a.err
		}
	}
	r.calls <- c
	select {
	case a := <-c.reply:
		return a, a.err
	case <-ctx.Done():
		if c.deaf.Load() {
			a := <-c.reply
			return a, a.err
		}
		return fakeAnswer{}, ctx.Err()
	}
}

func (r *fakeReader) Resolve(ctx context.Context, src model.Source) (string, error) {
	a, err := r.do(ctx, fakeOpResolve, src, "")
	return a.sha, err
}

func (r *fakeReader) ReadAt(ctx context.Context, src model.Source, revision string) (model.Snapshot, error) {
	a, err := r.do(ctx, fakeOpReadAt, src, revision)
	return a.snap, err
}

// take waits for a call matching ok, keeping the others for later waits.
func (r *fakeReader) take(t *testing.T, what string, ok func(*fakeCall) bool) *fakeCall {
	t.Helper()
	deadline := time.After(testWait)
	for {
		r.mu.Lock()
		for i, c := range r.pending {
			if ok(c) {
				r.pending = slices.Delete(r.pending, i, i+1)
				r.mu.Unlock()
				return c
			}
		}
		r.mu.Unlock()
		select {
		case c := <-r.calls:
			r.mu.Lock()
			r.pending = append(r.pending, c)
			r.mu.Unlock()
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
			return nil
		}
	}
}

// waitCall waits for the next call of op for source id.
func (r *fakeReader) waitCall(t *testing.T, op string, id model.SourceID) *fakeCall {
	t.Helper()
	return r.take(t, op+" "+string(id), func(c *fakeCall) bool { return c.Op == op && c.Source == id })
}

// waitAny waits for the next call of any source and op, in arrival order.
func (r *fakeReader) waitAny(t *testing.T) *fakeCall {
	t.Helper()
	return r.take(t, "any call", func(*fakeCall) bool { return true })
}

// quiet fails when a call arrives in the next moments.
func (r *fakeReader) quiet(t *testing.T) {
	t.Helper()
	time.Sleep(testQuietFor)
	r.mu.Lock()
	n := len(r.pending)
	r.mu.Unlock()
	select {
	case c := <-r.calls:
		t.Fatalf("unexpected %s call for %s", c.Op, c.Source)
	default:
	}
	if n > 0 {
		t.Fatalf("%d unexpected call(s) are waiting", n)
	}
}

// logged returns every call so far, in arrival order.
func (r *fakeReader) logged() []fakeLogged {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.log)
}

// count is the number of calls so far of op for source id ("" = any).
func (r *fakeReader) count(op string, id model.SourceID) int {
	n := 0
	for _, l := range r.logged() {
		if (op == "" || l.Op == op) && (id == "" || l.Source == id) {
			n++
		}
	}
	return n
}

func (r *fakeReader) maxConcurrent() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.max
}

// ---- emit recorder ----

// fakeEmits receives a Watch's statuses and fails the test on overlap, on a
// call after the Watch returned, and on a status that goes back to an older one.
type fakeEmits struct {
	t  *testing.T
	ch chan model.SourceStatus

	mu       sync.Mutex
	active   bool
	returned bool
	gate     chan struct{}
}

func fakeNewEmits(t *testing.T) *fakeEmits {
	return &fakeEmits{t: t, ch: make(chan model.SourceStatus, 8192)}
}

func (e *fakeEmits) emit(st model.SourceStatus) {
	e.mu.Lock()
	if e.active {
		e.t.Errorf("emit called concurrently (status of %s)", st.Source)
	}
	if e.returned {
		e.t.Errorf("emit called after Watch returned (status of %s)", st.Source)
	}
	e.active = true
	gate := e.gate
	e.mu.Unlock()
	if gate != nil {
		<-gate
	}
	e.ch <- st
	e.mu.Lock()
	e.active = false
	e.mu.Unlock()
}

// hold makes every emit block until the returned release is called.
func (e *fakeEmits) hold() (release func()) {
	g := make(chan struct{})
	e.mu.Lock()
	e.gate = g
	e.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			e.mu.Lock()
			e.gate = nil
			e.mu.Unlock()
			close(g)
		})
	}
}

// entered waits until an emit is blocked in the hold.
func (e *fakeEmits) entered(t *testing.T) {
	t.Helper()
	testEventually(t, "an emit to block", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.active
	})
}

func (e *fakeEmits) markReturned() {
	e.mu.Lock()
	e.returned = true
	e.mu.Unlock()
}

// next waits for the next status.
func (e *fakeEmits) next(t *testing.T) model.SourceStatus {
	t.Helper()
	select {
	case st := <-e.ch:
		return st
	case <-time.After(testWait):
		t.Fatal("timed out waiting for an emit")
		return model.SourceStatus{}
	}
}

// nextFor waits for the next status of source id, skipping others.
func (e *fakeEmits) nextFor(t *testing.T, id model.SourceID) model.SourceStatus {
	t.Helper()
	for {
		if st := e.next(t); st.Source == id {
			return st
		}
	}
}

// nextWhere waits for the next status of source id for which ok holds.
func (e *fakeEmits) nextWhere(t *testing.T, id model.SourceID, ok func(model.SourceStatus) bool) model.SourceStatus {
	t.Helper()
	for {
		if st := e.nextFor(t, id); ok(st) {
			return st
		}
	}
}

// none fails when a status arrives in the next moments.
func (e *fakeEmits) none(t *testing.T) {
	t.Helper()
	select {
	case st := <-e.ch:
		t.Fatalf("unexpected emit: %+v", st)
	case <-time.After(testQuietFor):
	}
}

// drain returns every status received so far.
func (e *fakeEmits) drain() []model.SourceStatus {
	var out []model.SourceStatus
	for {
		select {
		case st := <-e.ch:
			out = append(out, st)
		default:
			return out
		}
	}
}

// ---- running a Watch ----

// testWatch runs svc.Watch on its own goroutine; the result arrives on done.
func testWatch(ctx context.Context, t *testing.T, svc *Service, srcs []model.Source, em *fakeEmits) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		err := svc.Watch(ctx, srcs, em.emit)
		em.markReturned()
		done <- err
	}()
	return done
}

// testResult waits for a Watch's result.
func testResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(testWait):
		t.Fatal("timed out waiting for Watch to return")
		return nil
	}
}

// ---- service wiring ----

// testSvc is a Service on a fake reader and a scheduling clock.
type testSvc struct {
	*Service
	rd    *fakeReader
	clock *fakeSchedClock
	cfg   ServiceConfig
}

// testNewSvc builds a Service with the test defaults: poll 3 min, heartbeat 1 h
// (never sharing a deadline with a poll), 2 workers. mod edits the config first.
func testNewSvc(t *testing.T, mod func(*ServiceConfig)) *testSvc {
	t.Helper()
	rd, clock := fakeNewReader(), fakeNewSchedClock()
	cfg := ServiceConfig{Reader: rd, PollInterval: 3 * time.Minute, Heartbeat: time.Hour, Workers: 2, Clock: clock}
	if mod != nil {
		mod(&cfg)
	}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(svc.Close)
	if r, ok := cfg.Reader.(*fakeReader); ok {
		rd = r
	}
	return &testSvc{Service: svc, rd: rd, clock: clock, cfg: cfg}
}

// testSrcOf is a git source with its own repository, owner "acme".
func testSrcOf(id string) model.Source {
	s := testSource("app")
	s.ID = model.SourceID(id)
	s.Git.RepoURL = "https://github.com/acme/" + id
	return s
}

// ---- snapshot builder ----

var (
	fakeSnapMu  sync.Mutex
	fakeSnapSeq int
)

// testSnap is a complete snapshot of id at revision: key {id}, one object and
// a digest distinct per call. finished is its ReadFinishedAt.
func testSnap(id model.SourceID, revision string, finished time.Time) model.Snapshot {
	fakeSnapMu.Lock()
	fakeSnapSeq++
	n := fakeSnapSeq
	fakeSnapMu.Unlock()
	obj := testObject(fmt.Sprintf("cm-%d", n))
	obj.Origin.Source = id
	return model.Snapshot{
		Key:             model.ReadKey{Source: id},
		Revision:        revision,
		ContractVersion: model.ContractVersion,
		Digest:          model.Digest(fmt.Sprintf("sha256:%064x", n)),
		ReadStartedAt:   finished.Add(-time.Second),
		ReadFinishedAt:  finished,
		Objects:         []model.Object{obj},
	}
}

// testCompleteRead drives the first read of id: Resolve answered with sha,
// ReadAt with a snapshot finished at the clock's Now. It returns the snapshot.
func testCompleteRead(t *testing.T, s *testSvc, id model.SourceID, sha string) model.Snapshot {
	t.Helper()
	s.rd.waitCall(t, fakeOpResolve, id).resolved(sha)
	c := s.rd.waitCall(t, fakeOpReadAt, id)
	if c.Revision != sha {
		t.Fatalf("ReadAt revision = %q, want %q", c.Revision, sha)
	}
	snap := testSnap(id, sha, s.clock.Now())
	c.read(snap)
	return snap
}

// testWantStatus fails unless st is connected with one read of snap.
func testWantConnected(t *testing.T, st model.SourceStatus, snap model.Snapshot) {
	t.Helper()
	if st.State != model.SourceConnected || st.Reason != "" || st.Message != "" {
		t.Errorf("status = %s/%q/%q, want connected with no reason", st.State, st.Reason, st.Message)
	}
	if !st.LastCompleteRead.Equal(snap.ReadFinishedAt) {
		t.Errorf("LastCompleteRead = %v, want %v", st.LastCompleteRead, snap.ReadFinishedAt)
	}
	want := []model.ReadVersion{{Revision: snap.Revision, Digest: snap.Digest, CompletedAt: snap.ReadFinishedAt}}
	if len(st.Reads) != 1 || st.Reads[0].PullRequest != nil || st.Reads[0].Revision != want[0].Revision ||
		st.Reads[0].Digest != want[0].Digest || !st.Reads[0].CompletedAt.Equal(want[0].CompletedAt) {
		t.Errorf("Reads = %+v, want %+v", st.Reads, want)
	}
}
