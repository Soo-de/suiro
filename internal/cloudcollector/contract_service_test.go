package cloudcollector_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/awsread"
	"github.com/Soo-de/suiro/internal/cloudcollector"
	"github.com/Soo-de/suiro/internal/collector"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

var _ rpc.Collector = (*collector.Service)(nil)

const (
	// testWait only fails a hung test; scheduled time moves with testClock alone.
	testWait = 10 * time.Second
	// testQuietFor is how long a "nothing happens" check lets the service run.
	testQuietFor = 40 * time.Millisecond
	testPoll     = 5 * time.Minute
)

// ---- clock ----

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

// ---- fake AWS and cluster readers ----

// testSources records the reads of both fake readers, per source.
type testSources struct {
	// answer is the error of the nth (from 1) read of a source, or nil.
	answer func(id model.SourceID, n int) error

	mu     sync.Mutex
	reads  map[model.SourceID]int
	now    map[model.SourceID]int
	peak   map[model.SourceID]int
	gates  map[model.SourceID]chan struct{}
	labels string
	// objects overrides what an aws source holds.
	objects []model.Object
}

func testNewSources() *testSources {
	return &testSources{
		reads: map[model.SourceID]int{}, now: map[model.SourceID]int{}, peak: map[model.SourceID]int{},
		gates: map[model.SourceID]chan struct{}{}, labels: "one",
	}
}

// hold makes reads of id wait until the returned release is called.
func (s *testSources) hold(t *testing.T, id model.SourceID) (release func()) {
	gate := make(chan struct{})
	s.mu.Lock()
	s.gates[id] = gate
	s.mu.Unlock()
	release = sync.OnceFunc(func() {
		s.mu.Lock()
		delete(s.gates, id)
		s.mu.Unlock()
		close(gate)
	})
	t.Cleanup(release)
	return release
}

func (s *testSources) count(id model.SourceID) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads[id]
}

func (s *testSources) waitCount(t *testing.T, id model.SourceID, n int) {
	t.Helper()
	testEventually(t, fmt.Sprintf("read %d of %s", n, id), func() bool { return s.count(id) >= n })
}

// wantCount fails unless id has been read exactly n times, after letting the
// service run for a moment.
func (s *testSources) wantCount(t *testing.T, id model.SourceID, n int) {
	t.Helper()
	time.Sleep(testQuietFor)
	if got := s.count(id); got != n {
		t.Errorf("%s was read %d times, want %d", id, got, n)
	}
}

func (s *testSources) read(ctx context.Context, id model.SourceID) error {
	s.mu.Lock()
	s.reads[id]++
	n := s.reads[id]
	s.now[id]++
	s.peak[id] = max(s.peak[id], s.now[id])
	gate, answer := s.gates[id], s.answer
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.now[id]--
		s.mu.Unlock()
	}()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if answer != nil {
		return answer(id, n)
	}
	return nil
}

func testObject(kind model.ObjectKind, id model.SourceID, name, body string) model.Object {
	return model.Object{
		Kind: kind, Key: model.NewObjectKey(kind, "", name),
		Origin: model.Origin{Source: id}, Body: json.RawMessage(body),
	}
}

type testAWS struct{ s *testSources }

func (a testAWS) Read(ctx context.Context, src model.Source) (awsread.Result, error) {
	if err := a.s.read(ctx, src.ID); err != nil {
		return awsread.Result{}, err
	}
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	if a.s.objects != nil {
		return awsread.Result{Objects: slices.Clone(a.s.objects)}, nil
	}
	return awsread.Result{Objects: []model.Object{
		testObject(model.KindVPC, src.ID, "vpc-0aaa", `{"VpcId":"vpc-0aaa"}`),
	}}, nil
}

type testCluster struct{ s *testSources }

func (c testCluster) Read(ctx context.Context, id model.SourceID) ([]model.Object, error) {
	if err := c.s.read(ctx, id); err != nil {
		return nil, err
	}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	return []model.Object{testObject(model.KindNamespace, id, "payments",
		`{"metadata":{"labels":{"team":"`+c.s.labels+`"},"name":"payments"}}`)}, nil
}

// ---- service wiring ----

type testService struct {
	*collector.Service
	clock *testClock
	src   *testSources
}

type testOptions struct {
	workers int
	limits  collector.Limits
	// aws and cluster replace the fake readers.
	aws       cloudcollector.AWSReader
	cluster   cloudcollector.ClusterReader
	noCluster bool
}

func testNewService(t *testing.T, o testOptions) *testService {
	t.Helper()
	clock, src := testNewClock(), testNewSources()
	if o.workers == 0 {
		o.workers = 2
	}
	if o.limits == (collector.Limits{}) {
		o.limits = collector.Limits{Objects: 1000, Message: 4 << 20}
	}
	if o.aws == nil {
		o.aws = testAWS{src}
	}
	if o.cluster == nil && !o.noCluster {
		o.cluster = testCluster{src}
	}
	reader, err := cloudcollector.NewReader(cloudcollector.ReaderConfig{
		AWS: o.aws, Cluster: o.cluster, Limits: o.limits, Now: clock.Now,
	})
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	svc, err := cloudcollector.NewService(cloudcollector.ServiceConfig{
		Reader: reader, PollInterval: testPoll, Heartbeat: 24 * time.Hour, Workers: o.workers, Clock: clock,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(svc.Close)
	return &testService{Service: svc, clock: clock, src: src}
}

// testRun is a running Watch and the statuses it has emitted.
type testRun struct {
	statuses chan model.SourceStatus
	done     chan error
}

func testWatch(t *testing.T, s *testService, sources ...model.Source) *testRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	run := &testRun{statuses: make(chan model.SourceStatus, 4096), done: make(chan error, 1)}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		run.done <- s.Watch(ctx, sources, func(st model.SourceStatus) { run.statuses <- st })
	}()
	t.Cleanup(func() {
		cancel()
		<-finished
	})
	return run
}

func (r *testRun) next(t *testing.T) model.SourceStatus {
	t.Helper()
	select {
	case st := <-r.statuses:
		return st
	case <-time.After(testWait):
		t.Fatal("timed out waiting for a status")
		return model.SourceStatus{}
	}
}

// until waits for a status of id for which ok holds, skipping the others.
func (r *testRun) until(t *testing.T, id model.SourceID, ok func(model.SourceStatus) bool) model.SourceStatus {
	t.Helper()
	for {
		if st := r.next(t); st.Source == id && ok(st) {
			return st
		}
	}
}

func (r *testRun) state(t *testing.T, id model.SourceID, state model.SourceState) model.SourceStatus {
	t.Helper()
	return r.until(t, id, func(st model.SourceStatus) bool { return st.State == state })
}

// unchanged fails when a status emitted in the next moments differs from want
// in state or read.
func (r *testRun) unchanged(t *testing.T, want model.SourceStatus) {
	t.Helper()
	quiet := time.After(testQuietFor)
	for {
		select {
		case st := <-r.statuses:
			if st.Source == want.Source && (st.State != want.State || st.Reason != want.Reason ||
				st.Message != want.Message || !st.LastCompleteRead.Equal(want.LastCompleteRead)) {
				t.Errorf("status changed to %+v, was %+v", st, want)
			}
		case <-quiet:
			return
		}
	}
}

// poll lets one poll interval pass and waits for read n of id to end, which is
// when the next poll is scheduled. It is for a Watch of one source.
func (s *testService) poll(t *testing.T, id model.SourceID, n int) {
	t.Helper()
	s.clock.advance(testPoll)
	s.src.waitCount(t, id, n)
	s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
}

func testAWSSource(env string) model.Source {
	return model.Source{
		ID: model.SourceID("aws/" + env), Kind: model.SourceAWS, Environment: env,
		AWS: &model.AWSSource{Region: "eu-central-1", VPCID: "vpc-0aaa", ClusterName: "lab"},
	}
}

func testClusterSource(env string) model.Source {
	return model.Source{
		ID: model.SourceID("cluster/" + env), Kind: model.SourceCluster, Environment: env,
		Cluster: &model.ClusterSource{},
	}
}

func testSnapshot(t *testing.T, s *testService, id model.SourceID) model.Snapshot {
	t.Helper()
	snap, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: id})
	if err != nil {
		t.Fatalf("GetSnapshot(%s): %v", id, err)
	}
	return snap
}

// ---- criteria ----

// Criterion 1.
func TestWatchReadsBothKinds(t *testing.T) {
	s := testNewService(t, testOptions{})
	awsSrc, clusterSrc := testAWSSource("prod"), testClusterSource("prod")
	releaseAWS := s.src.hold(t, awsSrc.ID)
	releaseCluster := s.src.hold(t, clusterSrc.ID)
	run := testWatch(t, s, awsSrc, clusterSrc)
	for _, id := range []model.SourceID{awsSrc.ID, clusterSrc.ID} {
		st := run.next(t)
		if st.Source != id || st.State != model.SourceConnecting || len(st.Reads) != 0 ||
			!st.LastCompleteRead.IsZero() || st.Reason != "" {
			t.Errorf("first status = %+v, want a bare connecting status of %s", st, id)
		}
	}
	releaseAWS()
	releaseCluster()
	got := map[model.SourceID]model.SourceStatus{}
	for len(got) < 2 {
		if st := run.next(t); st.State == model.SourceConnected {
			got[st.Source] = st
		}
	}
	for id, st := range got {
		snap := testSnapshot(t, s, id)
		if len(st.Reads) != 1 || st.Reads[0].Digest != snap.Digest || st.Reads[0].PullRequest != nil ||
			st.Reads[0].Revision != "" || snap.Revision != "" || st.Reason != "" || st.Message != "" {
			t.Errorf("%s: status %+v, snapshot digest %s revision %q", id, st, snap.Digest, snap.Revision)
		}
		if d, err := model.ComputeDigest(snap); err != nil || d != snap.Digest {
			t.Errorf("%s: digest %s, computed %s (%v)", id, snap.Digest, d, err)
		}
		if snap.Key != (model.ReadKey{Source: id}) || len(snap.Objects) != 1 {
			t.Errorf("%s: snapshot %+v", id, snap)
		}
	}
}

// Criterion 2.
func TestWatchRefusesInvalidSources(t *testing.T) {
	git := model.Source{ID: "prod/a/app", Kind: model.SourceGit, Git: &model.GitSource{
		RepoURL: "https://github.com/acme/app", TargetRevision: "main", Render: model.RenderPlain, Namespace: "a",
	}}
	noAWS := testAWSSource("dev")
	noAWS.AWS = nil
	noCluster := testClusterSource("dev")
	noCluster.Cluster = nil
	wrongSettings := testClusterSource("dev")
	wrongSettings.Cluster, wrongSettings.AWS = nil, &model.AWSSource{}
	two := testAWSSource("dev")
	two.Cluster = &model.ClusterSource{}
	twoGit := testClusterSource("dev")
	twoGit.Git = git.Git
	emptyID := testAWSSource("dev")
	emptyID.ID = ""
	ok := testAWSSource("ok")
	for name, list := range map[string][]model.Source{
		"git":                {ok, git},
		"aws without AWS":    {ok, noAWS},
		"cluster without it": {ok, noCluster},
		"cluster with AWS":   {ok, wrongSettings},
		"aws with Cluster":   {ok, two},
		"cluster with Git":   {ok, twoGit},
		"empty ID":           {ok, emptyID},
		"repeated ID":        {ok, testClusterSource("dev"), testClusterSource("dev")},
	} {
		t.Run(name, func(t *testing.T) {
			s := testNewService(t, testOptions{})
			running := testWatch(t, s, testClusterSource("prod"))
			running.state(t, "cluster/prod", model.SourceConnected)

			emitted := 0
			ctx, cancel := context.WithTimeout(context.Background(), testWait)
			defer cancel()
			err := s.Watch(ctx, list, func(model.SourceStatus) { emitted++ })
			if !errors.Is(err, collector.ErrInvalidSource) {
				t.Fatalf("Watch = %v, want ErrInvalidSource", err)
			}
			if emitted != 0 {
				t.Errorf("%d statuses emitted for a refused list", emitted)
			}
			s.src.wantCount(t, "aws/ok", 0)
			select {
			case err := <-running.done:
				t.Fatalf("the running Watch ended: %v", err)
			default:
			}
			if err := s.Refresh(context.Background(), "cluster/prod"); err != nil {
				t.Errorf("Refresh: %v", err)
			}
			s.src.waitCount(t, "cluster/prod", 2)
			testSnapshot(t, s, "cluster/prod")
		})
	}
}

// Criterion 3.
func TestUnchangedReadIsAnnounced(t *testing.T) {
	for _, src := range []model.Source{testAWSSource("prod"), testClusterSource("prod")} {
		t.Run(string(src.Kind), func(t *testing.T) {
			s := testNewService(t, testOptions{})
			run := testWatch(t, s, src)
			first := run.state(t, src.ID, model.SourceConnected)
			s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
			s.clock.advance(testPoll)
			second := run.until(t, src.ID, func(st model.SourceStatus) bool {
				return st.LastCompleteRead.After(first.LastCompleteRead)
			})
			if second.State != model.SourceConnected || len(second.Reads) != 1 ||
				second.Reads[0].Digest != first.Reads[0].Digest ||
				!second.Reads[0].CompletedAt.Equal(second.LastCompleteRead) ||
				!second.LastCompleteRead.Equal(first.LastCompleteRead.Add(testPoll)) {
				t.Errorf("second status %+v after %+v", second, first)
			}
			if got := testSnapshot(t, s, src.ID); !got.ReadFinishedAt.Equal(second.LastCompleteRead) {
				t.Errorf("snapshot finished at %v, want %v", got.ReadFinishedAt, second.LastCompleteRead)
			}
		})
	}
}

// Criterion 4.
func TestRefresh(t *testing.T) {
	t.Run("running read", func(t *testing.T) {
		s := testNewService(t, testOptions{workers: 4})
		src := testAWSSource("prod")
		release := s.src.hold(t, src.ID)
		run := testWatch(t, s, src)
		s.src.waitCount(t, src.ID, 1)
		for range 3 {
			if err := s.Refresh(context.Background(), src.ID); err != nil {
				t.Fatalf("Refresh: %v", err)
			}
		}
		s.src.wantCount(t, src.ID, 1)
		release()
		run.state(t, src.ID, model.SourceConnected)
		time.Sleep(testQuietFor)
		s.src.mu.Lock()
		defer s.src.mu.Unlock()
		if s.src.peak[src.ID] != 1 {
			t.Errorf("%d reads of one source at once", s.src.peak[src.ID])
		}
	})
	t.Run("queued read", func(t *testing.T) {
		s := testNewService(t, testOptions{workers: 1})
		busy, queued := testAWSSource("busy"), testClusterSource("queued")
		releaseBusy := s.src.hold(t, busy.ID)
		releaseQueued := s.src.hold(t, queued.ID)
		run := testWatch(t, s, busy, queued)
		// One worker: one of the two is running, the other queued.
		testEventually(t, "a read", func() bool { return s.src.count(busy.ID)+s.src.count(queued.ID) == 1 })
		for range 3 {
			for _, id := range []model.SourceID{busy.ID, queued.ID} {
				if err := s.Refresh(context.Background(), id); err != nil {
					t.Fatalf("Refresh: %v", err)
				}
			}
		}
		releaseBusy()
		releaseQueued()
		connected := map[model.SourceID]bool{}
		for len(connected) < 2 {
			if st := run.next(t); st.State == model.SourceConnected {
				connected[st.Source] = true
			}
		}
		s.src.wantCount(t, busy.ID, 1)
		s.src.wantCount(t, queued.ID, 1)
	})
	t.Run("idle source", func(t *testing.T) {
		s := testNewService(t, testOptions{})
		src := testClusterSource("prod")
		run := testWatch(t, s, src)
		run.state(t, src.ID, model.SourceConnected)
		s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
		if err := s.Refresh(context.Background(), src.ID); err != nil {
			t.Fatalf("Refresh: %v", err)
		}
		s.src.waitCount(t, src.ID, 2)
	})
	t.Run("unknown ID", func(t *testing.T) {
		s := testNewService(t, testOptions{})
		run := testWatch(t, s, testClusterSource("prod"))
		run.state(t, "cluster/prod", model.SourceConnected)
		if err := s.Refresh(context.Background(), "aws/none"); !errors.Is(err, rpc.ErrUnknownSource) {
			t.Errorf("Refresh = %v, want rpc.ErrUnknownSource", err)
		}
	})
}

// Criterion 5.
func TestNewWatchListKeepsOrReplacesEntries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*model.Source)
	}{
		{"kept tag keys", func(s *model.Source) { s.KeptTagKeys = []string{"team", "app"} }},
		{"region", func(s *model.Source) { s.AWS.Region = "eu-west-1" }},
		{"VPC", func(s *model.Source) { s.AWS.VPCID = "vpc-0bbb" }},
		{"cluster name", func(s *model.Source) { s.AWS.ClusterName = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testNewService(t, testOptions{})
			changing, kept, cluster := testAWSSource("prod"), testAWSSource("dev"), testClusterSource("prod")
			changing.KeptTagKeys, kept.KeptTagKeys = []string{"team"}, []string{"team"}
			first := testWatch(t, s, changing, kept, cluster)
			before := map[model.SourceID]model.SourceStatus{}
			for len(before) < 3 {
				if st := first.next(t); st.State == model.SourceConnected {
					before[st.Source] = st
				}
			}

			changed := testAWSSource("prod")
			changed.KeptTagKeys = []string{"team"}
			tc.change(&changed)
			// Equal settings behind new pointers and slices.
			same := testAWSSource("dev")
			same.KeptTagKeys = []string{"team"}
			release := s.src.hold(t, changed.ID)
			s.clock.advance(time.Second)
			second := testWatch(t, s, changed, same, testClusterSource("prod"))
			select {
			case err := <-first.done:
				if !errors.Is(err, collector.ErrWatchReplaced) {
					t.Errorf("first Watch = %v, want ErrWatchReplaced", err)
				}
			case <-time.After(testWait):
				t.Fatal("the first Watch did not end")
			}
			after := map[model.SourceID]model.SourceStatus{}
			for len(after) < 3 {
				st := second.next(t)
				after[st.Source] = st
			}
			if st := after[changed.ID]; st.State != model.SourceConnecting || len(st.Reads) != 0 || !st.LastCompleteRead.IsZero() {
				t.Errorf("changed source = %+v, want a new entry", st)
			}
			if _, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: changed.ID}); !errors.Is(err, rpc.ErrNoCompleteRead) {
				t.Errorf("GetSnapshot of the changed source = %v, want ErrNoCompleteRead", err)
			}
			for _, id := range []model.SourceID{same.ID, cluster.ID} {
				st := after[id]
				if st.State != model.SourceConnected || len(st.Reads) != 1 || st.Reads[0].Digest != before[id].Reads[0].Digest ||
					!st.LastCompleteRead.Equal(before[id].LastCompleteRead) {
					t.Errorf("unchanged %s = %+v, want %+v", id, st, before[id])
				}
			}
			s.src.waitCount(t, changed.ID, 2)
			release()
			second.state(t, changed.ID, model.SourceConnected)
			s.src.wantCount(t, same.ID, 1)
			s.src.wantCount(t, cluster.ID, 1)
		})
	}
}

// Criterion 6.
func TestErrorOnThirdFailureInARow(t *testing.T) {
	for _, src := range []model.Source{testAWSSource("prod"), testClusterSource("prod")} {
		t.Run(string(src.Kind), func(t *testing.T) {
			s := testNewService(t, testOptions{})
			// Reads 1 and 7 succeed, as does read 10; the fourth of each failing
			// run is the only access error.
			script := map[int]error{
				2: awsread.ErrThrottled, 3: awsread.ErrThrottled, 4: awsread.ErrAccessDenied,
				6: awsread.ErrThrottled, 7: awsread.ErrThrottled, 9: awsread.ErrThrottled,
				10: awsread.ErrThrottled, 11: awsread.ErrThrottled,
			}
			s.src.answer = func(_ model.SourceID, n int) error { return script[n] }
			run := testWatch(t, s, src)
			good := run.state(t, src.ID, model.SourceConnected)
			s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
			digest := testSnapshot(t, s, src.ID).Digest

			for n := 2; n <= 3; n++ {
				s.poll(t, src.ID, n)
				run.unchanged(t, good)
			}
			s.poll(t, src.ID, 4)
			failed := run.until(t, src.ID, func(st model.SourceStatus) bool { return st.State != model.SourceConnected })
			if failed.State != model.SourceAccessError || failed.Reason != model.ReasonAccessDenied {
				t.Errorf("third failure = %+v, want the third read's error", failed)
			}
			if len(failed.Reads) != 1 || failed.Reads[0].Digest != digest || !failed.LastCompleteRead.Equal(good.LastCompleteRead) {
				t.Errorf("the earlier read is gone: %+v", failed)
			}
			if got := testSnapshot(t, s, src.ID); got.Digest != digest {
				t.Errorf("snapshot digest %s, want %s", got.Digest, digest)
			}

			// The next success clears the error.
			s.poll(t, src.ID, 5)
			good = run.state(t, src.ID, model.SourceConnected)
			if good.Reason != "" || good.Message != "" {
				t.Errorf("after a success: %+v", good)
			}
			// Two failures, a success, two failures: the count restarted.
			for n := 6; n <= 7; n++ {
				s.poll(t, src.ID, n)
				run.unchanged(t, good)
			}
			s.poll(t, src.ID, 8)
			good = run.until(t, src.ID, func(st model.SourceStatus) bool {
				return st.LastCompleteRead.After(good.LastCompleteRead)
			})
			for n := 9; n <= 10; n++ {
				s.poll(t, src.ID, n)
				run.unchanged(t, good)
			}
			s.poll(t, src.ID, 11)
			run.state(t, src.ID, model.SourceReadError)
			if got := testSnapshot(t, s, src.ID); got.Digest != digest {
				t.Errorf("snapshot digest %s, want %s", got.Digest, digest)
			}
		})
	}
}

// Criterion 7.
func TestFirstFailureWithoutACompleteRead(t *testing.T) {
	s := testNewService(t, testOptions{})
	s.src.answer = func(model.SourceID, int) error { return awsread.ErrThrottled }
	src := testAWSSource("prod")
	run := testWatch(t, s, src)
	st := run.state(t, src.ID, model.SourceReadError)
	if len(st.Reads) != 0 || !st.LastCompleteRead.IsZero() {
		t.Errorf("status = %+v, want no read", st)
	}
	s.src.wantCount(t, src.ID, 1)
	if _, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: src.ID}); !errors.Is(err, rpc.ErrNoCompleteRead) {
		t.Errorf("GetSnapshot = %v, want ErrNoCompleteRead", err)
	}
}

// Criterion 9: no failure pauses another source.
func TestFailingSourceDelaysNoOther(t *testing.T) {
	for name, failure := range map[string]error{
		"throttled": awsread.ErrThrottled,
		"denied":    awsread.ErrAccessDenied,
		"other":     errors.New("boom"),
	} {
		t.Run(name, func(t *testing.T) {
			s := testNewService(t, testOptions{workers: 1})
			bad, other, cluster := testAWSSource("bad"), testAWSSource("good"), testClusterSource("prod")
			s.src.answer = func(id model.SourceID, _ int) error {
				if id == bad.ID {
					return failure
				}
				return nil
			}
			run := testWatch(t, s, bad, other, cluster)
			done := map[model.SourceID]bool{}
			for len(done) < 3 {
				if st := run.next(t); st.State != model.SourceConnecting {
					done[st.Source] = true
				}
			}
			for _, id := range []model.SourceID{other.ID, cluster.ID} {
				if err := s.Refresh(context.Background(), id); err != nil {
					t.Fatalf("Refresh: %v", err)
				}
				s.src.waitCount(t, id, 2)
			}
		})
	}
	t.Run("a read that does not end", func(t *testing.T) {
		s := testNewService(t, testOptions{workers: 2})
		slow, other := testAWSSource("slow"), testAWSSource("good")
		s.src.hold(t, slow.ID)
		run := testWatch(t, s, slow, other)
		run.state(t, other.ID, model.SourceConnected)
		if err := s.Refresh(context.Background(), other.ID); err != nil {
			t.Fatalf("Refresh: %v", err)
		}
		s.src.waitCount(t, other.ID, 2)
	})
}

// Criterion 10.
func TestSnapshotLimits(t *testing.T) {
	src := testAWSSource("prod")
	three := []model.Object{
		testObject(model.KindVPC, src.ID, "vpc-0aaa", `{"VpcId":"vpc-0aaa"}`),
		testObject(model.KindSubnet, src.ID, "subnet-0a", `{"SubnetId":"subnet-0a"}`),
		testObject(model.KindSubnet, src.ID, "subnet-0b", `{"SubnetId":"subnet-0b"}`),
	}
	for _, tc := range []struct {
		name    string
		limits  collector.Limits
		message string
	}{
		{"objects", collector.Limits{Objects: 2, Message: 1 << 20}, "more objects than the snapshot object limit"},
		{"message", collector.Limits{Objects: 100, Message: 400}, "snapshot over the message size limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testNewService(t, testOptions{limits: tc.limits})
			s.src.objects = three
			run := testWatch(t, s, src)
			st := run.state(t, src.ID, model.SourceConnected)
			snap := testSnapshot(t, s, src.ID)
			want := []model.Problem{{Reason: model.ReasonSnapshotLimit, Subject: string(src.ID), Message: tc.message}}
			if len(snap.Objects) != 0 || !slices.Equal(snap.Problems, want) {
				t.Errorf("snapshot: %d objects, problems %+v, want none and %+v", len(snap.Objects), snap.Problems, want)
			}
			if st.Reads[0].Digest != snap.Digest {
				t.Errorf("announced %s, snapshot %s", st.Reads[0].Digest, snap.Digest)
			}
		})
	}
}

// Criterion 11.
func TestSourceWithoutRegion(t *testing.T) {
	rec := testRecording(t)
	reader, err := awsread.NewReader(awsread.Config{Clients: rec.Clients, ReadTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*model.AWSSource){
		"no region": func(a *model.AWSSource) { a.Region = "" },
		"no VPC ID": func(a *model.AWSSource) { a.VPCID = "" },
	} {
		t.Run(name, func(t *testing.T) {
			s := testNewService(t, testOptions{aws: reader})
			good := testRecordedSource(rec, "prod")
			bad := testRecordedSource(rec, "dev")
			change(bad.AWS)
			run := testWatch(t, s, bad, good, testClusterSource("prod"))
			got := map[model.SourceID]model.SourceStatus{}
			for len(got) < 3 {
				if st := run.next(t); st.State != model.SourceConnecting {
					got[st.Source] = st
				}
			}
			if st := got[bad.ID]; st.State != model.SourceReadError || st.Reason != "" {
				t.Errorf("%s = %+v, want read-error", bad.ID, st)
			}
			for _, id := range []model.SourceID{good.ID, "cluster/prod"} {
				if got[id].State != model.SourceConnected {
					t.Errorf("%s = %+v, want connected", id, got[id])
				}
			}
		})
	}
}
