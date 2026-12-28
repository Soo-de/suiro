package inputs_test

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/store/memory"
	"github.com/Soo-de/suiro/internal/testutil"
)

const (
	// The two intervals differ, so a clock wait says who asked for it.
	fakeHeartbeat = 11 * time.Second
	fakeReload    = 7 * time.Second
	// fakeDeadline bounds every wait for something that must happen.
	fakeDeadline = 5 * time.Second
	// fakeQuiet is how long something that must not happen is watched for.
	fakeQuiet = 100 * time.Millisecond

	fakeRepo = "https://github.com/acme/payments"
)

// fakeAwait receives from c or fails t.
func fakeAwait[T any](t *testing.T, c <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(fakeDeadline):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// fakeNever fails t when c delivers within the quiet period.
func fakeNever[T any](t *testing.T, c <-chan T, what string) {
	t.Helper()
	select {
	case <-c:
		t.Fatalf("unexpected %s", what)
	case <-time.After(fakeQuiet):
	}
}

// fakeCollector is an rpc.Collector driven by the test.
type fakeCollector struct {
	watches chan *fakeWatch
	quit    chan struct{}
	once    sync.Once

	mu       sync.Mutex
	nWatches int
	gets     []model.ReadKey
	get      func(context.Context, model.ReadKey) (model.Snapshot, error)
	refresh  []model.SourceID
	scribble bool // Watch overwrites the elements of the list it receives
}

var _ rpc.Collector = (*fakeCollector)(nil)

type fakeCmd struct {
	status model.SourceStatus
	done   chan struct{}
}

// fakeWatch is one Watch call. Statuses are emitted from the goroutine that
// called Watch, as a real collector client does.
type fakeWatch struct {
	ctx       context.Context
	sources   []model.Source
	cmds      chan fakeCmd
	end       chan error
	returned  chan struct{}
	lingering atomic.Bool
}

func fakeNewCollector() *fakeCollector {
	return &fakeCollector{watches: make(chan *fakeWatch, 100), quit: make(chan struct{})}
}

func (f *fakeCollector) Watch(ctx context.Context, sources []model.Source, emit func(model.SourceStatus)) error {
	f.mu.Lock()
	scribble := f.scribble
	f.mu.Unlock()
	if scribble {
		// A careless collector writes into the list it was given.
		for i := range sources {
			sources[i].ID, sources[i].Environment = "prod/t/zzz", "nowhere"
			if sources[i].Git != nil {
				sources[i].Git.Path = "scribbled"
			}
		}
	}
	w := &fakeWatch{
		ctx: ctx, sources: slices.Clone(sources),
		cmds: make(chan fakeCmd), end: make(chan error, 1), returned: make(chan struct{}),
	}
	defer close(w.returned)
	f.mu.Lock()
	f.nWatches++
	f.mu.Unlock()
	f.watches <- w

	done := ctx.Done()
	for {
		select {
		case c := <-w.cmds:
			emit(c.status)
			close(c.done)
		case err := <-w.end:
			return err
		case <-done:
			if !w.lingering.Load() {
				return ctx.Err()
			}
			done = nil
		case <-f.quit:
			return ctx.Err()
		}
	}
}

func (f *fakeCollector) GetSnapshot(ctx context.Context, key model.ReadKey) (model.Snapshot, error) {
	f.mu.Lock()
	f.gets = append(f.gets, key)
	get := f.get
	f.mu.Unlock()
	if get == nil {
		return model.Snapshot{}, rpc.ErrNoCompleteRead
	}
	return get(ctx, key)
}

func (f *fakeCollector) Refresh(_ context.Context, id model.SourceID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refresh = append(f.refresh, id)
	return nil
}

func (f *fakeCollector) setGet(get func(context.Context, model.ReadKey) (model.Snapshot, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.get = get
}

// serve makes GetSnapshot answer with s whatever the key is.
func (f *fakeCollector) serve(s model.Snapshot) {
	f.setGet(func(context.Context, model.ReadKey) (model.Snapshot, error) { return s, nil })
}

// fail makes GetSnapshot return err.
func (f *fakeCollector) fail(err error) {
	f.setGet(func(context.Context, model.ReadKey) (model.Snapshot, error) { return model.Snapshot{}, err })
}

func (f *fakeCollector) getCalls() []model.ReadKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.gets)
}

func (f *fakeCollector) watchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nWatches
}

func (f *fakeCollector) nextWatch(t *testing.T) *fakeWatch {
	t.Helper()
	return fakeAwait(t, f.watches, "a Watch call")
}

func (f *fakeCollector) noWatch(t *testing.T) {
	t.Helper()
	fakeNever(t, f.watches, "Watch call")
}

func (f *fakeCollector) shutdown() { f.once.Do(func() { close(f.quit) }) }

// emitAsync emits s and returns a channel closed once emit has returned.
func (w *fakeWatch) emitAsync(t *testing.T, s model.SourceStatus) <-chan struct{} {
	t.Helper()
	c := fakeCmd{status: s, done: make(chan struct{})}
	select {
	case w.cmds <- c:
	case <-w.returned:
		t.Fatalf("emit of %s: the Watch has already returned", s.Source)
	case <-time.After(fakeDeadline):
		t.Fatalf("emit of %s: the Watch is busy", s.Source)
	}
	return c.done
}

// emit emits s and waits until the server has handled it.
func (w *fakeWatch) emit(t *testing.T, s model.SourceStatus) {
	t.Helper()
	fakeAwait(t, w.emitAsync(t, s), "emit of "+string(s.Source)+" to return")
}

func (w *fakeWatch) ids() []model.SourceID { return testSourceIDs(w.sources) }

// fakeTimer is one Clock.After call.
type fakeTimer struct{ c chan time.Time }

func (tm *fakeTimer) fire() { tm.c <- time.Time{} }

// fakeClock hands every requested wait to the test, by duration.
type fakeClock struct {
	mu        sync.Mutex
	waits     map[time.Duration]chan *fakeTimer
	requested []time.Duration
}

var _ inputs.Clock = (*fakeClock)(nil)

func (c *fakeClock) queue(d time.Duration) chan *fakeTimer {
	if c.waits == nil {
		c.waits = map[time.Duration]chan *fakeTimer{}
	}
	if c.waits[d] == nil {
		c.waits[d] = make(chan *fakeTimer, 1000)
	}
	return c.waits[d]
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	tm := &fakeTimer{c: make(chan time.Time, 1)}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requested = append(c.requested, d)
	c.queue(d) <- tm
	return tm.c
}

func (c *fakeClock) pending(d time.Duration) chan *fakeTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.queue(d)
}

// next returns the oldest wait of d the test has not taken yet.
func (c *fakeClock) next(t *testing.T, d time.Duration) *fakeTimer {
	t.Helper()
	return fakeAwait(t, c.pending(d), fmt.Sprintf("a clock wait of %s", d))
}

func (c *fakeClock) durations() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.requested)
}

type fakeRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

func (r fakeRecord) String() string { return fmt.Sprintf("%s %q %v", r.level, r.msg, r.attrs) }

// fakeLogs records every log record.
type fakeLogs struct {
	mu      sync.Mutex
	records []fakeRecord
}

type fakeHandler struct {
	logs  *fakeLogs
	attrs []slog.Attr
}

func (h fakeHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h fakeHandler) Handle(_ context.Context, r slog.Record) error {
	rec := fakeRecord{level: r.Level, msg: r.Message, attrs: map[string]string{}}
	for _, a := range h.attrs {
		rec.attrs[a.Key] = a.Value.Resolve().String()
	}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs[a.Key] = a.Value.Resolve().String()
		return true
	})
	h.logs.mu.Lock()
	defer h.logs.mu.Unlock()
	h.logs.records = append(h.logs.records, rec)
	return nil
}

func (h fakeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.attrs = append(slices.Clone(h.attrs), attrs...)
	return h
}

func (h fakeHandler) WithGroup(string) slog.Handler { return h }

func (l *fakeLogs) logger() *slog.Logger { return slog.New(fakeHandler{logs: l}) }

// at returns the records of exactly level.
func (l *fakeLogs) at(level slog.Level) []fakeRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []fakeRecord
	for _, r := range l.records {
		if r.level == level {
			out = append(out, r)
		}
	}
	return out
}

// named returns the records with message msg.
func (l *fakeLogs) named(msg string) []fakeRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []fakeRecord
	for _, r := range l.records {
		if r.msg == msg {
			out = append(out, r)
		}
	}
	return out
}

// fakeStore is a memory store whose SaveRead and Snapshot can be made to fail.
type fakeStore struct {
	store.ReadStore

	mu          sync.Mutex
	saveErr     error
	snapshotErr error
	// damaged fails Snapshot of a digest until a read of it is saved.
	damaged   map[model.Digest]error
	saves     []model.Snapshot // every SaveRead call, failed ones included
	afterSave func()           // runs after a successful save, ignoring ctx
	held      map[model.Digest]func()
}

func fakeNewStore() *fakeStore {
	return &fakeStore{
		ReadStore: memory.New(time.Now),
		damaged:   map[model.Digest]error{},
		held:      map[model.Digest]func(){},
	}
}

func (s *fakeStore) SaveRead(ctx context.Context, snap model.Snapshot) error {
	s.mu.Lock()
	s.saves = append(s.saves, snap)
	err := s.saveErr
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err := s.ReadStore.SaveRead(ctx, snap); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.damaged, snap.Digest)
	hook := s.afterSave
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return nil
}

func (s *fakeStore) setAfterSave(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.afterSave = f
}

func (s *fakeStore) Snapshot(ctx context.Context, key model.ReadKey, d model.Digest) (model.Snapshot, error) {
	s.mu.Lock()
	err := cmp.Or(s.snapshotErr, s.damaged[d])
	wait := s.held[d]
	delete(s.held, d)
	s.mu.Unlock()
	if wait != nil {
		wait()
	}
	if err != nil {
		return model.Snapshot{}, fmt.Errorf("fake store: %w", err)
	}
	return s.ReadStore.Snapshot(ctx, key, d)
}

func (s *fakeStore) damage(d model.Digest, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.damaged[d] = err
}

// holdSnapshot makes the next Snapshot of d wait for release; entered delivers
// once it waits. The test's end releases it too.
func (s *fakeStore) holdSnapshot(t *testing.T, d model.Digest) (entered <-chan struct{}, release func()) {
	t.Helper()
	in, gate := make(chan struct{}, 1), make(chan struct{})
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held[d] = func() {
		in <- struct{}{}
		<-gate
	}
	return in, release
}

func (s *fakeStore) setSaveErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveErr = err
}

func (s *fakeStore) saveCalls() []model.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.saves)
}

// latest returns the latest stored digest of key, "" when none.
func (s *fakeStore) latest(t *testing.T, key model.ReadKey) model.Digest {
	t.Helper()
	records, err := s.LatestReads(context.Background())
	if err != nil {
		t.Fatalf("LatestReads: %v", err)
	}
	for _, r := range records {
		if r.Key == key {
			return r.Digest
		}
	}
	return ""
}

func (s *fakeStore) preload(t *testing.T, snaps ...model.Snapshot) {
	t.Helper()
	for _, snap := range snaps {
		if err := s.ReadStore.SaveRead(context.Background(), snap); err != nil {
			t.Fatalf("SaveRead: %v", err)
		}
	}
}

// fakeChanged records the calls of ReadsConfig.Changed.
type fakeChanged struct {
	mu    sync.Mutex
	calls []string
	hook  func(string)
}

func (c *fakeChanged) changed(env string) {
	c.mu.Lock()
	c.calls = append(c.calls, env)
	hook := c.hook
	c.mu.Unlock()
	if hook != nil {
		hook(env)
	}
}

func (c *fakeChanged) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls)
}

// take returns the calls so far and forgets them.
func (c *fakeChanged) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.calls
	c.calls = nil
	return out
}

// Status builders.

var fakeEpoch = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// fakeTarget announces a target-branch read finished minute minutes after the
// epoch.
func fakeTarget(d model.Digest, minute int) model.ReadVersion {
	return model.ReadVersion{Digest: d, CompletedAt: fakeEpoch.Add(time.Duration(minute) * time.Minute)}
}

func fakePRRead(number int, d model.Digest, minute int) model.ReadVersion {
	v := fakeTarget(d, minute)
	v.PullRequest = testPR()
	v.PullRequest.Number = number
	return v
}

func fakeStatus(id model.SourceID, state model.SourceState, reads ...model.ReadVersion) model.SourceStatus {
	return model.SourceStatus{Source: id, State: state, Reads: reads}
}

func fakeError(id model.SourceID, state model.SourceState, reason model.ReasonCode, message string, reads ...model.ReadVersion) model.SourceStatus {
	s := fakeStatus(id, state, reads...)
	s.Reason, s.Message = reason, message
	return s
}

// Snapshot builders.

// fakeSnapshot is a complete read of id holding one Service in namespace and
// the given snapshot problems.
func fakeSnapshot(t *testing.T, id model.SourceID, namespace string, problems ...model.Problem) model.Snapshot {
	t.Helper()
	s := testutil.Snapshot(t, model.ReadKey{Source: id}, "app.yaml",
		"apiVersion: v1\nkind: Service\nmetadata: {name: svc, namespace: "+namespace+"}\n")
	s.Problems = problems
	return fakeRehash(t, s)
}

func fakeRehash(t *testing.T, s model.Snapshot) model.Snapshot {
	t.Helper()
	d, err := model.ComputeDigest(s)
	if err != nil {
		t.Fatalf("ComputeDigest: %v", err)
	}
	s.Digest = d
	return s
}

// Registration file fixtures.

func fakeApp(name, env string) testApp {
	return testApp{"t", name, env, fakeRepo, name, name}
}

// fakeLayers adds the YAML lines in layers to the declaration of env.
func fakeLayers(t *testing.T, yaml, env, layers string) string {
	t.Helper()
	line := fmt.Sprintf("  - name: %q\n", env)
	return testReplace(t, yaml, line, line+layers)
}

const (
	fakeAWSLayer     = "    aws: {region: \"eu-central-1\", vpcID: \"vpc-1\"}\n"
	fakeClusterLayer = "    cluster: {}\n"
)

// fakeWriteRegistrations makes dir the registrations folder of fixture.
func fakeWriteRegistrations(t *testing.T, dir, fixture string) {
	t.Helper()
	testutil.WriteRegistrations(t, dir, fixture)
}

// testReadsHarness is one Reads with everything around it faked.
type testReadsHarness struct {
	path    string
	git     *fakeCollector
	cloud   *fakeCollector
	clock   *fakeClock
	logs    *fakeLogs
	store   *fakeStore
	changed *fakeChanged
	cfg     inputs.ReadsConfig
	r       *inputs.Reads

	cancel  context.CancelFunc
	done    chan error
	stopped bool
}

// testReadsSetup writes yaml and prepares a config with both collectors.
func testReadsSetup(t *testing.T, yaml string) *testReadsHarness {
	t.Helper()
	h := &testReadsHarness{
		path: filepath.Join(t.TempDir(), "registrations"),
		git:  fakeNewCollector(), cloud: fakeNewCollector(),
		clock: &fakeClock{}, logs: &fakeLogs{}, store: fakeNewStore(), changed: &fakeChanged{},
	}
	fakeWriteRegistrations(t, h.path, yaml)
	h.cfg = inputs.ReadsConfig{
		RegistrationsDir: h.path,
		ReloadInterval:   fakeReload,
		Git:              h.git,
		Cloud:            h.cloud,
		Heartbeat:        fakeHeartbeat,
		Store:            h.store,
		Changed:          h.changed.changed,
		Log:              h.logs.logger(),
		Clock:            h.clock,
	}
	return h
}

func (h *testReadsHarness) open(t *testing.T) *testReadsHarness {
	t.Helper()
	r, err := inputs.NewReads(context.Background(), h.cfg)
	if err != nil {
		t.Fatalf("NewReads: %v", err)
	}
	h.r = r
	return h
}

// run starts Run and stops it when the test ends.
func (h *testReadsHarness) run(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel, h.done = cancel, make(chan error, 1)
	go func() { h.done <- h.r.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		h.git.shutdown()
		h.cloud.shutdown()
		if h.stopped {
			return
		}
		select {
		case err := <-h.done:
			if err != nil {
				t.Errorf("Run = %v, want nil", err)
			}
		case <-time.After(fakeDeadline):
			t.Errorf("Run did not return after its context was cancelled")
		}
	})
}

// stop cancels Run and requires it to return nil.
func (h *testReadsHarness) stop(t *testing.T) {
	t.Helper()
	h.cancel()
	err := fakeAwait(t, h.done, "Run to return")
	h.stopped = true
	if err != nil {
		t.Errorf("Run = %v after cancel, want nil", err)
	}
}

// start opens and runs the harness and returns the first git Watch.
func (h *testReadsHarness) start(t *testing.T) *fakeWatch {
	t.Helper()
	h.open(t).run(t)
	return h.git.nextWatch(t)
}

func (h *testReadsHarness) view(t *testing.T, env string) inputs.View {
	t.Helper()
	v, err := h.r.View(env)
	if err != nil {
		t.Fatalf("View(%q): %v", env, err)
	}
	return v
}

// source returns the SourceView of id in env.
func (h *testReadsHarness) source(t *testing.T, env string, id model.SourceID) inputs.SourceView {
	t.Helper()
	v := h.view(t, env)
	for _, s := range v.Sources {
		if s.Source.ID == id {
			return s
		}
	}
	t.Fatalf("View(%q) has no source %s: %+v", env, id, v.Sources)
	return inputs.SourceView{}
}

// problems returns the problems of env about subject, registration overlap
// warnings left out.
func (h *testReadsHarness) problems(t *testing.T, env string, subject model.SourceID) []model.Problem {
	t.Helper()
	var out []model.Problem
	for _, p := range h.view(t, env).Problems {
		if p.Subject == string(subject) && p.Reason != model.ReasonRegistrationOverlap {
			out = append(out, p)
		}
	}
	return out
}

// wantProblems requires the problems about subject to have exactly these
// reasons, in order, and returns them.
func (h *testReadsHarness) wantProblems(t *testing.T, env string, subject model.SourceID, reasons ...model.ReasonCode) []model.Problem {
	t.Helper()
	got := h.problems(t, env, subject)
	var have []model.ReasonCode
	for _, p := range got {
		have = append(have, p.Reason)
	}
	if !slices.Equal(have, reasons) {
		t.Fatalf("problems of %s = %+v, want reasons %q", subject, got, reasons)
	}
	return got
}

// fakeContains fails t for each of parts that s lacks.
func fakeContains(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("%q does not contain %q", s, p)
		}
	}
}
