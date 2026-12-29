package collector_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/collector"
	"github.com/Soo-de/suiro/internal/model"
)

// testWait only fails a hung test; scheduled time moves with testClock alone.
const testWait = 10 * time.Second

type testTimer struct {
	at   time.Time
	ch   chan time.Time
	live bool
}

type testClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*testTimer
}

func testNewClock() *testClock {
	return &testClock{now: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Timer(at time.Time) (<-chan time.Time, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tm := &testTimer{at: at, ch: make(chan time.Time, 1)}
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

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	for _, tm := range c.timers {
		if tm.live && !tm.at.After(c.now) {
			tm.live = false
			tm.ch <- c.now
		}
	}
	c.timers = slices.DeleteFunc(c.timers, func(tm *testTimer) bool { return !tm.live })
}

// waitTimer waits until the service waits for exactly at.
func (c *testClock) waitTimer(t *testing.T, at time.Time) {
	t.Helper()
	testEventually(t, "a timer at "+at.Format(time.TimeOnly), func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return slices.ContainsFunc(c.timers, func(tm *testTimer) bool { return tm.live && tm.at.Equal(at) })
	})
}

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

// testReader answers every read at once; fail names the error of the nth
// (from 1) read of a source.
type testReader struct {
	clock   *testClock
	fail    func(id model.SourceID, n int) error
	resolve func(id model.SourceID) error // nil = resolves at once

	mu    sync.Mutex
	reads map[model.SourceID]int
}

func (r *testReader) Resolve(_ context.Context, src model.Source) (string, error) {
	if r.resolve != nil {
		return "", r.resolve(src.ID)
	}
	return "", nil
}

func (r *testReader) ReadAt(_ context.Context, src model.Source, _ string) (model.Snapshot, error) {
	r.mu.Lock()
	r.reads[src.ID]++
	n := r.reads[src.ID]
	fail := r.fail
	r.mu.Unlock()
	if fail != nil {
		if err := fail(src.ID, n); err != nil {
			return model.Snapshot{}, err
		}
	}
	now := r.clock.Now()
	return collector.Read{Source: src.ID, Started: now, Finished: now}.Snapshot()
}

func (r *testReader) count(id model.SourceID) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reads[id]
}

func testCluster(id model.SourceID) model.Source {
	return model.Source{ID: id, Kind: model.SourceCluster, Environment: "prod", Cluster: &model.ClusterSource{}}
}

func testConfig(clock *testClock, reader *testReader) collector.Config {
	return collector.Config{
		Kinds:        []model.SourceKind{model.SourceCluster},
		Reader:       reader,
		Failure:      func(error) collector.Failure { return collector.Failure{State: model.SourceReadError} },
		PollInterval: time.Minute,
		Heartbeat:    24 * time.Hour,
		Workers:      2,
		Clock:        clock,
	}
}

func testWatch(t *testing.T, svc *collector.Service, sources ...model.Source) <-chan model.SourceStatus {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	statuses := make(chan model.SourceStatus, 1024)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = svc.Watch(ctx, sources, func(st model.SourceStatus) { statuses <- st })
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return statuses
}

func testNext(t *testing.T, statuses <-chan model.SourceStatus, id model.SourceID, state model.SourceState) model.SourceStatus {
	t.Helper()
	deadline := time.After(testWait)
	for {
		select {
		case st := <-statuses:
			if st.Source == id && st.State == state {
				return st
			}
		case <-deadline:
			t.Fatalf("no %s status of %s", state, id)
		}
	}
}

func TestNewRefusesBadConfig(t *testing.T) {
	ok := testConfig(testNewClock(), &testReader{reads: map[model.SourceID]int{}})
	for _, tc := range []struct {
		name string
		mod  func(*collector.Config)
	}{
		{"no kinds", func(c *collector.Config) { c.Kinds = nil }},
		{"no reader", func(c *collector.Config) { c.Reader = nil }},
		{"no failure", func(c *collector.Config) { c.Failure = nil }},
		{"poll 29s", func(c *collector.Config) { c.PollInterval = 29 * time.Second }},
		{"heartbeat 0", func(c *collector.Config) { c.Heartbeat = 0 }},
		{"no workers", func(c *collector.Config) { c.Workers = 0 }},
	} {
		cfg := ok
		tc.mod(&cfg)
		if svc, err := collector.New(cfg); err == nil {
			svc.Close()
			t.Errorf("%s: New accepted it", tc.name)
		}
	}
	cfg := ok
	cfg.PollInterval, cfg.Group, cfg.Clock = 30*time.Second, nil, nil
	svc, err := collector.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc.Close()
}

// Criteria 6 and 7: the number of failures is 3 for every collector.
func TestThirdFailureInARow(t *testing.T) {
	clock := testNewClock()
	rd := &testReader{clock: clock, reads: map[model.SourceID]int{}}
	rd.fail = func(id model.SourceID, n int) error {
		if id == "cluster/new" || n > 1 {
			return errors.New("boom")
		}
		return nil
	}
	svc, err := collector.New(testConfig(clock, rd))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(svc.Close)
	statuses := testWatch(t, svc, testCluster("cluster/prod"))
	good := testNext(t, statuses, "cluster/prod", model.SourceConnected)
	clock.waitTimer(t, clock.Now().Add(time.Minute))

	for n := 2; n <= 3; n++ {
		clock.advance(time.Minute)
		clock.waitTimer(t, clock.Now().Add(time.Minute))
		if rd.count("cluster/prod") != n {
			t.Fatalf("%d reads, want %d", rd.count("cluster/prod"), n)
		}
		select {
		case st := <-statuses:
			if st.State != model.SourceConnected || !st.LastCompleteRead.Equal(good.LastCompleteRead) {
				t.Errorf("failure %d changed the status: %+v", n-1, st)
			}
		case <-time.After(40 * time.Millisecond):
		}
	}
	clock.advance(time.Minute)
	st := testNext(t, statuses, "cluster/prod", model.SourceReadError)
	if len(st.Reads) != 1 || st.Reads[0].Digest != good.Reads[0].Digest {
		t.Errorf("Reads = %+v, want the earlier read", st.Reads)
	}

	// A source with no complete read reports its first failure.
	statuses = testWatch(t, svc, testCluster("cluster/new"))
	testNext(t, statuses, "cluster/new", model.SourceReadError)
	if rd.count("cluster/new") != 1 {
		t.Errorf("%d reads before the error was reported, want 1", rd.count("cluster/new"))
	}
}

func TestRetryAfterPausesTheGroupOnly(t *testing.T) {
	clock := testNewClock()
	rd := &testReader{clock: clock, reads: map[model.SourceID]int{}}
	rd.fail = func(id model.SourceID, n int) error {
		if id == "cluster/a" && n == 1 {
			return errors.New("slow down")
		}
		return nil
	}
	cfg := testConfig(clock, rd)
	cfg.Failure = func(err error) collector.Failure {
		if err == nil {
			t.Error("Failure was given nil")
		}
		return collector.Failure{State: model.SourceReadError, RetryAfter: time.Hour}
	}
	cfg.Group = func(src model.Source) string {
		if src.ID == "cluster/free" {
			return ""
		}
		return "shared"
	}
	cfg.Workers = 1
	svc, err := collector.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(svc.Close)
	statuses := testWatch(t, svc, testCluster("cluster/a"))
	testNext(t, statuses, "cluster/a", model.SourceReadError)

	statuses = testWatch(t, svc, testCluster("cluster/a"), testCluster("cluster/b"), testCluster("cluster/free"))
	testNext(t, statuses, "cluster/free", model.SourceConnected)
	time.Sleep(40 * time.Millisecond)
	if n := rd.count("cluster/b"); n != 0 {
		t.Errorf("a source of the paused group was read %d times", n)
	}
	clock.advance(time.Hour)
	testNext(t, statuses, "cluster/b", model.SourceConnected)
}

// A source dropped from the list while it resolves still pauses its group, and
// says nothing itself.
func TestRetryAfterOfADroppedSource(t *testing.T) {
	clock := testNewClock()
	rd := &testReader{clock: clock, reads: map[model.SourceID]int{}}
	entered, release := make(chan struct{}), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	rd.resolve = func(id model.SourceID) error {
		if id != "cluster/a" {
			return nil
		}
		close(entered)
		<-release
		return errors.New("slow down")
	}
	cfg := testConfig(clock, rd)
	cfg.Failure = func(error) collector.Failure {
		return collector.Failure{State: model.SourceReadError, RetryAfter: time.Hour}
	}
	cfg.Group = func(src model.Source) string {
		if src.ID == "cluster/free" {
			return ""
		}
		return "shared"
	}
	cfg.Workers = 1
	svc, err := collector.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(svc.Close)
	t.Cleanup(free) // runs before Close, which waits for the worker

	old := testWatch(t, svc, testCluster("cluster/a"))
	select {
	case <-entered:
	case <-time.After(testWait):
		t.Fatal("cluster/a was not resolved")
	}
	statuses := testWatch(t, svc, testCluster("cluster/b"), testCluster("cluster/free"))
	testNext(t, statuses, "cluster/b", model.SourceConnecting) // the new list is in force
	free()
	testNext(t, statuses, "cluster/free", model.SourceConnected)
	clock.advance(time.Hour - time.Second)
	time.Sleep(40 * time.Millisecond)
	if n := rd.count("cluster/b"); n != 0 {
		t.Errorf("a source of the paused group was read %d times", n)
	}
	for _, ch := range []<-chan model.SourceStatus{old, statuses} {
		for len(ch) > 0 {
			if st := <-ch; st.Source == "cluster/a" && st.State != model.SourceConnecting {
				t.Errorf("the dropped source announced %+v", st)
			}
		}
	}
	clock.advance(time.Second)
	testNext(t, statuses, "cluster/b", model.SourceConnected)
}

// The group "" is no group: a RetryAfter there pauses no other source.
func TestRetryAfterWithoutAGroupPausesNoOther(t *testing.T) {
	for name, group := range map[string]func(model.Source) string{
		"no Group func": nil,
		"group empty":   func(model.Source) string { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			clock := testNewClock()
			rd := &testReader{clock: clock, reads: map[model.SourceID]int{}}
			rd.fail = func(id model.SourceID, _ int) error {
				if id == "cluster/a" {
					return errors.New("slow down")
				}
				return nil
			}
			cfg := testConfig(clock, rd)
			cfg.Failure = func(error) collector.Failure {
				return collector.Failure{State: model.SourceReadError, RetryAfter: time.Hour}
			}
			cfg.Group = group
			cfg.Workers = 1
			svc, err := collector.New(cfg)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			t.Cleanup(svc.Close)
			statuses := testWatch(t, svc, testCluster("cluster/a"))
			testNext(t, statuses, "cluster/a", model.SourceReadError)

			// The clock stands still, so only an unpaused source can connect.
			statuses = testWatch(t, svc, testCluster("cluster/a"), testCluster("cluster/b"))
			testNext(t, statuses, "cluster/b", model.SourceConnected)
		})
	}
}

func testObject(name, body string) model.Object {
	return model.Object{
		Kind:   model.KindNamespace,
		Key:    model.NewObjectKey(model.KindNamespace, "", name),
		Origin: model.Origin{Source: "cluster/prod"},
		Body:   json.RawMessage(body),
	}
}

func testRead(objects ...model.Object) collector.Read {
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.FixedZone("x", 3*3600))
	return collector.Read{
		Source:  "cluster/prod",
		Started: at, Finished: at.Add(time.Second),
		Objects: objects,
	}
}

func TestReadSnapshot(t *testing.T) {
	a, b := testObject("a", `{"metadata":{"name":"a"}}`), testObject("b", `{"metadata":{"name":"b"}}`)
	r := testRead(b, a)
	r.Revision = "abc"
	r.Problems = []model.Problem{
		{Reason: model.ReasonSnapshotLimit, Subject: "z"},
		{Reason: model.ReasonSnapshotLimit, Subject: "a"},
	}
	s, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if s.Key != (model.ReadKey{Source: "cluster/prod"}) || s.Revision != "abc" || s.ContractVersion != model.ContractVersion {
		t.Errorf("snapshot header = %+v %q %d", s.Key, s.Revision, s.ContractVersion)
	}
	if s.ReadStartedAt.Location() != time.UTC || s.ReadFinishedAt.Location() != time.UTC ||
		!s.ReadStartedAt.Equal(r.Started) || !s.ReadFinishedAt.Equal(r.Finished) {
		t.Errorf("times = %v %v", s.ReadStartedAt, s.ReadFinishedAt)
	}
	if len(s.Objects) != 2 || s.Objects[0].Key != a.Key || s.Objects[1].Key != b.Key {
		t.Errorf("objects not sorted by key: %+v", s.Objects)
	}
	if len(s.Problems) != 2 || s.Problems[0].Subject != "a" {
		t.Errorf("problems not sorted: %+v", s.Problems)
	}
	if d, err := model.ComputeDigest(s); err != nil || s.Digest != d {
		t.Errorf("digest = %s, want %s (%v)", s.Digest, d, err)
	}

	r = testRead()
	r.Objects, r.Problems = []model.Object{}, []model.Problem{}
	r.Finished = r.Started.Add(-time.Hour)
	s, err = r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if s.Objects != nil || s.Problems != nil {
		t.Errorf("empty lists are %#v and %#v, want nil", s.Objects, s.Problems)
	}
	if s.ReadFinishedAt.Before(s.ReadStartedAt) {
		t.Errorf("finish %v is before start %v", s.ReadFinishedAt, s.ReadStartedAt)
	}

	if _, err := testRead(a, a).Snapshot(); err == nil {
		t.Error("two objects with one key were accepted")
	}
}

// testWantOverLimit fails unless s is what a read over a limit is published as.
func testWantOverLimit(t *testing.T, s model.Snapshot, message string) {
	t.Helper()
	if len(s.Objects) != 0 {
		t.Errorf("%d objects published over the limit", len(s.Objects))
	}
	want := []model.Problem{{Reason: model.ReasonSnapshotLimit, Subject: "cluster/prod", Message: message}}
	if !slices.Equal(s.Problems, want) {
		t.Errorf("problems = %+v, want %+v", s.Problems, want)
	}
	if d, err := model.ComputeDigest(s); err != nil || s.Digest != d {
		t.Errorf("digest = %s, want %s (%v)", s.Digest, d, err)
	}
}

// Criterion 10.
func TestLimits(t *testing.T) {
	r := testRead(testObject("a", `{"metadata":{"name":"a"}}`), testObject("b", `{"metadata":{"name":"b"}}`))
	full, err := r.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}

	s, err := collector.Limits{Objects: 2, Message: len(data)}.Snapshot(r)
	if err != nil || len(s.Objects) != 2 || s.Problems != nil || s.Digest != full.Digest {
		t.Errorf("at both limits: %d objects, %+v, %v", len(s.Objects), s.Problems, err)
	}
	s, err = collector.Limits{Objects: 1, Message: 1 << 20}.Snapshot(r)
	if err != nil {
		t.Fatalf("over the object limit: %v", err)
	}
	testWantOverLimit(t, s, "more objects than the snapshot object limit")
	s, err = collector.Limits{Objects: 2, Message: len(data) - 1}.Snapshot(r)
	if err != nil {
		t.Fatalf("over the message limit: %v", err)
	}
	testWantOverLimit(t, s, "snapshot over the message size limit")
}

func TestSortProblems(t *testing.T) {
	if got := collector.SortProblems([]model.Problem{}); got != nil {
		t.Errorf("SortProblems(empty) = %#v, want nil", got)
	}
	// Canonical order: Reason, Subject, Origin (none first), Message.
	want := []model.Problem{
		{Reason: model.ReasonAccessDenied, Subject: "z"},
		{Reason: model.ReasonSnapshotLimit, Subject: "a", Message: "b"},
		{Reason: model.ReasonSnapshotLimit, Subject: "a", Origin: &model.Origin{Source: "s"}, Message: "a"},
		{Reason: model.ReasonSnapshotLimit, Subject: "b"},
	}
	got := collector.SortProblems([]model.Problem{want[3], want[2], want[0], want[1]})
	if !slices.Equal(got, want) {
		t.Errorf("SortProblems = %+v, want %+v", got, want)
	}
}
