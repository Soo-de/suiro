package inputs_test

// Expectations come from the freshness criteria of the cloud-collector
// contract (25-35): a read is stale only when older than the limit, measured
// by the server's clock at start and once per heartbeat.

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/testutil"
)

const (
	wantStaleLimit   = time.Hour
	wantStaleMessage = "the last complete read is older than the freshness limit"
	wantCluster      = model.SourceID("cluster/prod")
	wantAWS          = model.SourceID("aws/prod")
	wantGit          = model.SourceID("prod/t/a")
)

// testNow is the server's clock, moved by the test.
type testNow struct {
	mu sync.Mutex
	at time.Time
}

func (n *testNow) now() time.Time {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.at
}

// set puts the clock d after fakeEpoch.
func (n *testNow) set(d time.Duration) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.at = fakeEpoch.Add(d)
}

// testReadAt is a complete read of id, holding docs, finished minute minutes
// after fakeEpoch.
func testReadAt(t *testing.T, id model.SourceID, docs string, minute int) model.Snapshot {
	t.Helper()
	s := testutil.Snapshot(t, model.ReadKey{Source: id}, "live.yaml", docs)
	s.ReadFinishedAt = fakeEpoch.Add(time.Duration(minute) * time.Minute)
	s.ReadStartedAt = s.ReadFinishedAt.Add(-time.Second)
	return s
}

func testNamespaceDoc(name, team string) string {
	return "apiVersion: v1\nkind: Namespace\nmetadata: {name: " + name + ", labels: {team: " + team + "}}\n"
}

// testLater is s read again, unchanged, at minute.
func testLater(s model.Snapshot, minute int) model.Snapshot {
	s.ReadFinishedAt = fakeEpoch.Add(time.Duration(minute) * time.Minute)
	s.ReadStartedAt = s.ReadFinishedAt.Add(-time.Second)
	return s
}

func testConnected(s model.Snapshot) model.SourceStatus {
	v := model.ReadVersion{Digest: s.Digest, CompletedAt: s.ReadFinishedAt}
	st := fakeStatus(s.Key.Source, model.SourceConnected, v)
	st.LastCompleteRead = s.ReadFinishedAt
	return st
}

func testRecord(t *testing.T, s *fakeStore, id model.SourceID) store.ReadRecord {
	t.Helper()
	records, err := s.LatestReads(context.Background())
	if err != nil {
		t.Fatalf("LatestReads: %v", err)
	}
	for _, r := range records {
		if r.Key == (model.ReadKey{Source: id}) {
			return r
		}
	}
	t.Fatalf("no stored read of %s", id)
	return store.ReadRecord{}
}

func testStaleReason(id model.SourceID) model.ReasonCode {
	if id == wantAWS {
		return model.ReasonAWSReadStale
	}
	return model.ReasonClusterReadStale
}

// Reads level.

type testStaleReads struct {
	*testReadsHarness
	now  *testNow
	beat *fakeTimer
	w    *fakeWatch // the cloud Watch
	gitW *fakeWatch
}

// testStaleSetup prepares a Reads over prod with one git application and the
// given layers, with the limit set and the clock at fakeEpoch.
func testStaleSetup(t *testing.T, layers string) (*testReadsHarness, *testNow) {
	t.Helper()
	h := testReadsSetup(t, fakeLayers(t, testReadsProd(fakeApp("a", "prod")), "prod", layers))
	now := &testNow{}
	now.set(0)
	h.cfg.StaleAfter, h.cfg.Now = wantStaleLimit, now.now
	return h, now
}

func testStaleStart(t *testing.T, h *testReadsHarness, now *testNow) *testStaleReads {
	t.Helper()
	s := &testStaleReads{testReadsHarness: h, now: now}
	s.gitW = h.start(t)
	s.w = h.cloud.nextWatch(t)
	s.beat = h.clock.next(t, fakeHeartbeat)
	return s
}

// tick lets one heartbeat pass and returns once its stale check is over, which
// the next requested wait shows.
func (s *testStaleReads) tick(t *testing.T) {
	t.Helper()
	s.beat.fire()
	s.beat = s.clock.next(t, fakeHeartbeat)
}

func (s *testStaleReads) read(t *testing.T, snap model.Snapshot) {
	t.Helper()
	s.cloud.serve(snap)
	s.w.emit(t, testConnected(snap))
}

func testWantStale(t *testing.T, h *testReadsHarness, id model.SourceID) {
	t.Helper()
	got := h.wantProblems(t, "prod", id, testStaleReason(id))
	if got[0].Message != wantStaleMessage {
		t.Errorf("Message = %q, want %q", got[0].Message, wantStaleMessage)
	}
}

func TestFreshnessOlderThanTheLimitIsStrict(t *testing.T) {
	for _, tc := range []struct {
		name, layers string
		id           model.SourceID
	}{
		{"cluster", fakeClusterLayer, wantCluster},
		{"aws", fakeAWSLayer, wantAWS},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, now := testStaleSetup(t, tc.layers)
			s := testStaleStart(t, h, now)
			s.read(t, testReadAt(t, tc.id, testNamespaceDoc("b", "x"), 0))
			h.wantProblems(t, "prod", tc.id)

			for _, age := range []time.Duration{time.Minute, wantStaleLimit} {
				now.set(age)
				s.tick(t)
				h.wantProblems(t, "prod", tc.id)
			}
			h.changed.take()
			now.set(wantStaleLimit + time.Second)
			s.tick(t)
			testWantStale(t, h, tc.id)
			if got := h.changed.take(); !slices.Contains(got, "prod") {
				t.Errorf("Changed(%q) after going stale, want prod", got)
			}
			s.tick(t)
			s.tick(t)
			testWantStale(t, h, tc.id)
			if got := h.changed.take(); len(got) != 0 {
				t.Errorf("Changed(%q) on further checks, want none", got)
			}
		})
	}
}

func TestFreshnessZeroLimitNeverStale(t *testing.T) {
	h, now := testStaleSetup(t, fakeClusterLayer)
	h.cfg.StaleAfter = 0
	old := testReadAt(t, wantCluster, testNamespaceDoc("b", "x"), 0)
	h.store.preload(t, old)
	now.set(10000 * time.Hour)
	h.start(t)
	w := h.cloud.nextWatch(t)
	w.emit(t, testConnected(old))
	h.wantProblems(t, "prod", wantCluster)
}

// Criterion 25.
func TestFreshnessUnchangedReadMovesTheTimeQuietly(t *testing.T) {
	h, now := testStaleSetup(t, fakeClusterLayer)
	s := testStaleStart(t, h, now)
	first := testReadAt(t, wantCluster, testNamespaceDoc("b", "x"), 0)
	s.read(t, first)
	h.changed.take()
	infos := len(h.logs.at(slog.LevelInfo))
	saves, gets := len(h.store.saveCalls()), len(h.cloud.getCalls())

	now.set(5 * time.Minute)
	later := testLater(first, 5)
	s.read(t, later)

	if got := testRecord(t, h.store, wantCluster); !got.LastCompleteReadAt.Equal(later.ReadFinishedAt) || got.Digest != first.Digest {
		t.Errorf("record = %+v, want LastCompleteReadAt %s", got, later.ReadFinishedAt)
	}
	if got := h.source(t, "prod", wantCluster).ReadAt; !got.Equal(later.ReadFinishedAt) {
		t.Errorf("View ReadAt = %s, want %s", got, later.ReadFinishedAt)
	}
	if got := h.changed.take(); len(got) != 0 {
		t.Errorf("Changed(%q), want no call", got)
	}
	if n := len(h.store.saveCalls()) - saves; n != 1 {
		t.Errorf("SaveRead called %d times, want 1", n)
	}
	if n := len(h.cloud.getCalls()) - gets; n != 1 {
		t.Errorf("GetSnapshot called %d times, want 1", n)
	}
	if got := h.logs.at(slog.LevelInfo)[infos:]; len(got) != 0 {
		t.Errorf("Info records = %v, want none", got)
	}
	confirmed := h.logs.named("read confirmed")
	if len(confirmed) != 1 || confirmed[0].level != slog.LevelDebug {
		t.Errorf(`"read confirmed" records = %v, want one at Debug`, confirmed)
	}

	// The limit counts from the confirmation, not the first read.
	now.set(5*time.Minute + wantStaleLimit)
	s.tick(t)
	h.wantProblems(t, "prod", wantCluster)
}

// Criterion 30.
func TestFreshnessGitIsNeverStale(t *testing.T) {
	h, now := testStaleSetup(t, fakeClusterLayer)
	s := testStaleStart(t, h, now)
	snap := testReadAt(t, wantGit, "apiVersion: v1\nkind: Service\nmetadata: {name: svc, namespace: a}\n", 0)
	h.git.serve(snap)
	s.gitW.emit(t, testConnected(snap))
	gets, saves := len(h.git.getCalls()), len(h.store.saveCalls())
	if gets != 1 {
		t.Fatalf("GetSnapshot called %d times for the first read, want 1", gets)
	}

	now.set(1000 * time.Hour)
	s.tick(t)
	h.wantProblems(t, "prod", wantGit)
	later := testLater(snap, 600)
	h.git.serve(later)
	s.gitW.emit(t, testConnected(later))
	h.wantProblems(t, "prod", wantGit)
	if n := len(h.git.getCalls()); n != gets {
		t.Errorf("GetSnapshot called %d times, want %d", n, gets)
	}
	if n := len(h.store.saveCalls()); n != saves {
		t.Errorf("SaveRead called %d times, want %d", n, saves)
	}
}

// Criterion 28, as View shows it: Run checks when it starts.
func TestFreshnessStoredReadAtStart(t *testing.T) {
	for _, tc := range []struct {
		name  string
		age   time.Duration
		stale bool
	}{
		{"older", wantStaleLimit + time.Second, true},
		{"at the limit", wantStaleLimit, false},
		{"younger", time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, now := testStaleSetup(t, fakeClusterLayer)
			h.store.preload(t, testReadAt(t, wantCluster, testNamespaceDoc("b", "x"), 0))
			now.set(tc.age)
			// The reason is there as soon as NewReads returns, before Run.
			h.open(t)
			if tc.stale {
				testWantStale(t, h, wantCluster)
			} else {
				h.wantProblems(t, "prod", wantCluster)
			}
			testStaleStart(t, h, now) // returns after the first heartbeat wait is asked for
			if !tc.stale {
				time.Sleep(fakeQuiet)
				h.wantProblems(t, "prod", wantCluster)
				return
			}
			deadline := time.Now().Add(fakeDeadline)
			for len(h.problems(t, "prod", wantCluster)) == 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			testWantStale(t, h, wantCluster)
		})
	}
}

// Criterion 26: the collector being down does not hide the age.
func TestFreshnessStaleWhileTheWatchIsDown(t *testing.T) {
	h, now := testStaleSetup(t, fakeClusterLayer)
	h.start(t)
	w := h.cloud.nextWatch(t)
	snap := testReadAt(t, wantCluster, testNamespaceDoc("b", "x"), 0)
	h.cloud.serve(snap)
	w.emit(t, testConnected(snap))
	w.end <- errors.New("collector down")
	fakeAwait(t, w.returned, "the Watch to end")

	now.set(wantStaleLimit + time.Second)
	deadline := time.Now().Add(fakeDeadline)
	for {
		has := slices.ContainsFunc(h.problems(t, "prod", wantCluster), func(p model.Problem) bool {
			return p.Reason == model.ReasonClusterReadStale
		})
		if has {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("problems = %+v, want cluster-read-stale", h.problems(t, "prod", wantCluster))
		}
		select {
		case tm := <-h.clock.pending(fakeHeartbeat):
			tm.fire()
		case <-time.After(time.Millisecond):
		}
	}
}

// Criteria 27 (Reads side) and 34.
func TestFreshnessUnchangedReadThatCannotBeSaved(t *testing.T) {
	for _, stale := range []bool{false, true} {
		name := "fresh"
		if stale {
			name = "stale"
		}
		t.Run(name, func(t *testing.T) {
			h, now := testStaleSetup(t, fakeClusterLayer)
			s := testStaleStart(t, h, now)
			first := testReadAt(t, wantCluster, testNamespaceDoc("b", "x"), 0)
			s.read(t, first)
			minute := 5
			if stale {
				now.set(2 * time.Hour)
				s.tick(t)
				testWantStale(t, h, wantCluster)
				minute = 120
			}
			h.changed.take()
			problems := h.problems(t, "prod", wantCluster)

			h.store.setSaveErr(errors.New("disk full"))
			later := testLater(first, minute)
			s.read(t, later)
			if got := testRecord(t, h.store, wantCluster).LastCompleteReadAt; !got.Equal(first.ReadFinishedAt) {
				t.Errorf("LastCompleteReadAt = %s after a failed save, want %s", got, first.ReadFinishedAt)
			}
			if got := h.source(t, "prod", wantCluster).ReadAt; !got.Equal(first.ReadFinishedAt) {
				t.Errorf("ReadAt = %s after a failed save, want %s", got, first.ReadFinishedAt)
			}
			if got := h.problems(t, "prod", wantCluster); !slices.EqualFunc(got, problems, func(a, b model.Problem) bool { return a.Reason == b.Reason }) {
				t.Errorf("problems = %+v after a failed save, want %+v", got, problems)
			}

			h.store.setSaveErr(nil)
			s.w.emit(t, testConnected(later)) // the next status
			if got := testRecord(t, h.store, wantCluster).LastCompleteReadAt; !got.Equal(later.ReadFinishedAt) {
				t.Errorf("LastCompleteReadAt = %s, want %s", got, later.ReadFinishedAt)
			}
			if got := h.source(t, "prod", wantCluster).ReadAt; !got.Equal(later.ReadFinishedAt) {
				t.Errorf("ReadAt = %s, want %s", got, later.ReadFinishedAt)
			}
			h.wantProblems(t, "prod", wantCluster)
			if got := h.changed.take(); stale != slices.Contains(got, "prod") {
				t.Errorf("Changed(%q), want a call only when the reason goes (%t)", got, stale)
			}
		})
	}
}

// Criterion 35.
func TestFreshnessRepeatedStatusDoesNothing(t *testing.T) {
	h, now := testStaleSetup(t, fakeClusterLayer)
	s := testStaleStart(t, h, now)
	snap := testReadAt(t, wantCluster, testNamespaceDoc("b", "x"), 0)
	s.read(t, snap)
	gets, saves := len(h.cloud.getCalls()), len(h.store.saveCalls())
	h.changed.take()

	for range 3 {
		s.w.emit(t, testConnected(snap))
		s.tick(t)
	}
	if n := len(h.cloud.getCalls()); n != gets {
		t.Errorf("GetSnapshot called %d times, want %d", n, gets)
	}
	if n := len(h.store.saveCalls()); n != saves {
		t.Errorf("SaveRead called %d times, want %d", n, saves)
	}
	if got := h.changed.take(); len(got) != 0 {
		t.Errorf("Changed(%q), want no call", got)
	}
}

// Service level.

// testFreshDocs: web in namespace a admits only namespaces labelled team=x;
// client runs in namespace b, which no git source declares.
const (
	testFreshWeb = `apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: a}
spec:
  selector: {matchLabels: {app: web}}
  template:
    metadata: {labels: {app: web}}
    spec: {containers: [{name: c, image: i, ports: [{containerPort: 80}]}]}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: web, namespace: a}
spec:
  podSelector: {matchLabels: {app: web}}
  policyTypes: [Ingress]
  ingress:
    - from: [{namespaceSelector: {matchLabels: {team: x}}}]
      ports: [{protocol: TCP, port: 80}]
`
	testFreshClient = `apiVersion: apps/v1
kind: Deployment
metadata: {name: client, namespace: b}
spec:
  selector: {matchLabels: {app: client}}
  template:
    metadata: {labels: {app: client}}
    spec: {containers: [{name: c, image: i}]}
`
)

type testFresh struct {
	h           *testServiceHarness
	lr          *testLoopRun
	now         *testNow
	cloud       *fakeCollector
	gitW, w     *fakeWatch
	beat        *fakeTimer
	cluster     model.Snapshot
	global      model.ClusterProfile
	web, client model.Snapshot
}

func testFreshSetup(t *testing.T, profileTeam string) *testFresh {
	t.Helper()
	yaml := fakeLayers(t, testRegistrations([]string{"prod"}, fakeApp("a", "prod"), fakeApp("b", "prod")), "prod", fakeClusterLayer)
	f := &testFresh{
		h: testServiceSetup(t, yaml), now: &testNow{}, cloud: fakeNewCollector(),
		cluster: testReadAt(t, wantCluster, testNamespaceDoc("b", "x"), 0),
		web:     testReadAt(t, "prod/t/a", testFreshWeb, 0),
		client:  testReadAt(t, "prod/t/b", testFreshClient, 0),
		global:  model.ClusterProfile{CNI: "calico", NetworkPolicyEnforcement: model.ToggleOn},
	}
	if profileTeam != "" {
		f.global.NamespaceLabels = map[string]map[string]string{"b": {"team": profileTeam}}
	}
	f.now.set(0)
	t.Cleanup(f.cloud.shutdown)
	return f
}

// start runs the Service and takes both Watches and the first heartbeat wait.
func (f *testFresh) start(t *testing.T) {
	t.Helper()
	f.lr = f.h.startLoop(t, func(c *inputs.Config) {
		c.Cloud, c.StaleAfter, c.Now, c.GlobalProfile = f.cloud, wantStaleLimit, f.now.now, f.global
	})
	f.cloud.setGet(func(_ context.Context, key model.ReadKey) (model.Snapshot, error) {
		f.lr.mu.Lock()
		defer f.lr.mu.Unlock()
		return f.lr.snaps[key.Source], nil
	})
	f.gitW = f.h.git.nextWatch(t)
	f.w = f.cloud.nextWatch(t)
	f.beat = f.h.clock.next(t, fakeHeartbeat)
}

func (f *testFresh) publish(t *testing.T, w *fakeWatch, s model.Snapshot) {
	t.Helper()
	f.lr.mu.Lock()
	f.lr.snaps[s.Key.Source] = s
	f.lr.mu.Unlock()
	w.emit(t, testConnected(s))
}

// first publishes all three reads and returns the saved first baseline.
func (f *testFresh) first(t *testing.T) fakeLoopSave {
	t.Helper()
	f.start(t)
	f.publish(t, f.gitW, f.web)
	f.publish(t, f.gitW, f.client)
	f.publish(t, f.w, f.cluster)
	return f.next(t)
}

// next returns the next saved analysis.
func (f *testFresh) next(t *testing.T) fakeLoopSave {
	t.Helper()
	f.lr.untilAnalysis(t)
	rec := f.lr.awaitSave(t)
	if rec.err != nil {
		t.Fatalf("SaveAnalysis: %v", rec.err)
	}
	return rec
}

func (f *testFresh) tick(t *testing.T) {
	t.Helper()
	f.beat.fire()
	f.beat = f.h.clock.next(t, fakeHeartbeat)
}

func (f *testFresh) lastBundle() model.Bundle {
	calls := f.lr.an.calls()
	return calls[len(calls)-1]
}

// view returns when prod's View says source id was read, and the reasons of its
// problems about id.
func (f *testFresh) view(t *testing.T, id model.SourceID) (time.Time, []model.ReasonCode) {
	t.Helper()
	v, err := f.lr.svc.View("prod")
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	var reasons []model.ReasonCode
	for _, p := range v.Problems {
		if p.Subject == string(id) {
			reasons = append(reasons, p.Reason)
		}
	}
	for _, s := range v.Sources {
		if s.Source.ID == id {
			return s.ReadAt, reasons
		}
	}
	t.Fatalf("View has no source %s: %+v", id, v.Sources)
	return time.Time{}, nil
}

// wantNoMore requires that nothing since the analysis count n is analyzed.
func (f *testFresh) wantNoMore(t *testing.T, n int) {
	t.Helper()
	f.lr.quiesce(t)
	if got := f.lr.an.callCount(); got != n {
		t.Errorf("Analyze called %d times, want %d", got, n)
	}
	if got := len(f.lr.st.saves()); got != n {
		t.Errorf("SaveAnalysis called %d times, want %d", got, n)
	}
}

// testClientToWeb is the verdict of client to web on TCP 80.
func testClientToWeb(t *testing.T, a model.Analysis) model.Path {
	t.Helper()
	l := testutil.List(t, a)
	for _, p := range l.Paths {
		k := p.Key.String()
		if strings.HasPrefix(k, "k8s:apps/Deployment/b/client → k8s:apps/Deployment/a/web : ") &&
			p.Key.Ports.Protocol == model.ProtocolTCP && p.Key.Ports.From <= 80 && p.Key.Ports.To >= 80 {
			return p
		}
	}
	t.Fatalf("no path from client to web on TCP 80 among %d paths", len(l.Paths))
	return model.Path{}
}

// Criteria 26, 27, 29, 33.
func TestFreshnessStaleAndBack(t *testing.T) {
	for _, tc := range []struct {
		name, profileTeam string
		stale             model.Verdict
	}{
		{"no profile labels: unknown", "", model.Unknown},
		{"profile labels that match", "x", model.Allow},
		{"profile labels that do not match", "y", model.Deny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := testFreshSetup(t, tc.profileTeam)
			first := f.first(t)
			if got := testClientToWeb(t, first.analysis); got.Verdict != model.Allow {
				t.Fatalf("fresh cluster read: client → web = %+v, want Allow from the cluster's label", got)
			}
			f.wantNoMore(t, 1)

			// A read exactly at the limit is not stale.
			f.now.set(wantStaleLimit)
			f.tick(t)
			f.wantNoMore(t, 1)

			f.now.set(wantStaleLimit + time.Second)
			f.tick(t)
			stale := f.next(t)
			if got := testLoopReasons(f.lastBundle(), string(wantCluster)); !slices.Equal(got, []model.ReasonCode{model.ReasonClusterReadStale}) {
				t.Errorf("reasons of %s = %q, want cluster-read-stale", wantCluster, got)
			}
			got := testClientToWeb(t, stale.analysis)
			if got.Verdict != tc.stale {
				t.Errorf("stale cluster read: client → web = %+v, want %v", got, tc.stale)
			}
			if tc.stale == model.Unknown && !slices.Contains(got.Reasons, model.ReasonNamespaceLabelsUnknown) {
				t.Errorf("Reasons = %q, want namespace-labels-unknown", got.Reasons)
			}
			tr := stale.analysis.Transition
			if tr == nil || !slices.ContainsFunc(tr.Causes, func(c model.Cause) bool {
				return c.Kind == model.CauseSource && c.Subject == string(wantCluster)
			}) {
				t.Errorf("Transition = %+v, want a source cause naming %s", tr, wantCluster)
			}
			for range 3 {
				f.tick(t)
				f.wantNoMore(t, 2)
			}

			later := testLater(f.cluster, 61)
			f.publish(t, f.w, later)
			back := f.next(t)
			if got := testLoopReasons(f.lastBundle(), string(wantCluster)); len(got) != 0 {
				t.Errorf("reasons of %s = %q after a new read, want none", wantCluster, got)
			}
			if got := testClientToWeb(t, back.analysis); got.Verdict != model.Allow {
				t.Errorf("after a new read: client → web = %+v, want Allow", got)
			}
			f.wantNoMore(t, 3)
			f.tick(t)
			f.wantNoMore(t, 3)
		})
	}
}

// Criterion 25, the analysis side.
func TestFreshnessUnchangedReadRunsNoAnalysis(t *testing.T) {
	f := testFreshSetup(t, "")
	f.first(t)
	f.wantNoMore(t, 1)
	saves := len(f.h.reads.saveCalls())

	f.now.set(10 * time.Minute)
	f.publish(t, f.w, testLater(f.cluster, 10))
	if n := len(f.h.reads.saveCalls()) - saves; n != 1 {
		t.Fatalf("SaveRead called %d times for the unchanged read, want 1", n)
	}
	f.wantNoMore(t, 1)
	// Criterion 35.
	f.publish(t, f.w, testLater(f.cluster, 10))
	f.tick(t)
	if n := len(f.h.reads.saveCalls()) - saves; n != 1 {
		t.Errorf("SaveRead called %d times after a repeated status, want 1", n)
	}
	f.wantNoMore(t, 1)
}

// Criterion 28.
func TestFreshnessRestartFirstBaseline(t *testing.T) {
	for _, tc := range []struct {
		name string
		age  time.Duration // of the first read of the stored content
		// confirmed, when set, is the minute the same content was last read.
		confirmed int
		stale     bool
	}{
		{"older than the limit", wantStaleLimit + time.Second, 0, true},
		{"younger", time.Minute, 0, false},
		{"first read long ago, confirmed since", 3 * time.Hour, 179, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := testFreshSetup(t, "")
			f.h.reads.preload(t, f.cluster)
			last := f.cluster.ReadFinishedAt
			if tc.confirmed != 0 {
				later := testLater(f.cluster, tc.confirmed)
				f.h.reads.preload(t, later)
				last = later.ReadFinishedAt
			}
			f.now.set(tc.age)
			f.start(t)
			f.publish(t, f.gitW, f.web)
			f.publish(t, f.gitW, f.client)
			// The collector is up and cannot read.
			f.w.emit(t, fakeError(wantCluster, model.SourceReadError, "", "no answer"))
			rec := f.next(t)
			got := testLoopReasons(f.lastBundle(), string(wantCluster))
			if slices.Contains(got, model.ReasonClusterReadStale) != tc.stale {
				t.Errorf("reasons of %s = %q, want stale %t", wantCluster, got, tc.stale)
			}
			want := model.Allow
			if tc.stale {
				want = model.Unknown
			}
			if p := testClientToWeb(t, rec.analysis); p.Verdict != want {
				t.Errorf("client → web = %+v, want %v", p, want)
			}
			if at, _ := f.view(t, wantCluster); !at.Equal(last) {
				t.Errorf("View ReadAt = %s, want %s", at, last)
			}
		})
	}
}

// Criterion 31.
func TestFreshnessStaleReadWithALostBody(t *testing.T) {
	f := testFreshSetup(t, "")
	f.h.reads.preload(t, f.cluster)
	f.h.reads.damage(f.cluster.Digest, store.ErrNotFound)
	f.now.set(2 * time.Hour)
	f.start(t)
	f.publish(t, f.gitW, f.web)
	f.publish(t, f.gitW, f.client)
	f.w.emit(t, fakeError(wantCluster, model.SourceReadError, "", "no answer"))
	f.next(t)

	want := []model.ReasonCode{model.ReasonSourceUnread}
	if got := testLoopReasons(f.lastBundle(), string(wantCluster)); !slices.Equal(got, want) {
		t.Errorf("Bundle reasons = %q, want %q", got, want)
	}
	f.tick(t)
	f.lr.quiesce(t)
	if _, got := f.view(t, wantCluster); !slices.Equal(got, want) {
		t.Errorf("View reasons = %q, want %q", got, want)
	}
}

// Criterion 26: a read can arrive already past the limit.
func TestFreshnessDeliveredReadAlreadyStale(t *testing.T) {
	f := testFreshSetup(t, "")
	f.now.set(2 * time.Hour)
	f.start(t)
	f.publish(t, f.gitW, f.web)
	f.publish(t, f.gitW, f.client)
	f.publish(t, f.w, f.cluster)

	want := []model.ReasonCode{model.ReasonClusterReadStale}
	if _, got := f.view(t, wantCluster); !slices.Equal(got, want) {
		t.Errorf("View reasons after the read = %q, want %q", got, want)
	}
	rec := f.next(t)
	if got := testLoopReasons(f.lastBundle(), string(wantCluster)); !slices.Equal(got, want) {
		t.Errorf("first Bundle reasons = %q, want %q", got, want)
	}
	if p := testClientToWeb(t, rec.analysis); p.Verdict != model.Unknown {
		t.Errorf("client → web = %+v, want Unknown", p)
	}
	f.tick(t)
	f.wantNoMore(t, 1)
}

// Criterion 31: the body goes missing after the held read has gone stale.
func TestFreshnessBodyLostAfterGoingStale(t *testing.T) {
	f := testFreshSetup(t, "")
	f.first(t)
	f.now.set(wantStaleLimit + time.Second)
	f.tick(t)
	f.next(t)
	stale := []model.ReasonCode{model.ReasonClusterReadStale}
	if got := testLoopReasons(f.lastBundle(), string(wantCluster)); !slices.Equal(got, stale) {
		t.Fatalf("Bundle reasons before the loss = %q, want %q", got, stale)
	}

	f.h.reads.damage(f.cluster.Digest, store.ErrNotFound)
	// A git change asks for the next analysis.
	changed := strings.Replace(testFreshClient, "labels: {app: client}}", "labels: {app: client, v: two}}", 1)
	f.publish(t, f.gitW, testReadAt(t, "prod/t/b", changed, 61))
	f.next(t)

	want := []model.ReasonCode{model.ReasonSourceUnread}
	if got := testLoopReasons(f.lastBundle(), string(wantCluster)); !slices.Equal(got, want) {
		t.Errorf("Bundle reasons = %q, want %q", got, want)
	}
	f.tick(t)
	f.lr.quiesce(t)
	if _, got := f.view(t, wantCluster); !slices.Equal(got, want) {
		t.Errorf("View reasons = %q, want %q", got, want)
	}
}

// Criterion 32.
func TestFreshnessRebuildOfAStaleAnalysis(t *testing.T) {
	f := testFreshSetup(t, "y")
	f.first(t)
	f.now.set(2 * time.Hour)
	f.tick(t)
	rec := f.next(t)

	rebuild := func(when string) {
		t.Helper()
		a, err := f.h.analyses.Analysis(context.Background(), rec.id)
		if err != nil {
			t.Fatalf("Analysis: %v", err)
		}
		b, err := f.lr.svc.Rebuild(context.Background(), a)
		if err != nil {
			t.Fatalf("Rebuild %s: %v", when, err)
		}
		if b.Fingerprint != a.Fingerprint {
			t.Errorf("Rebuild %s: Fingerprint = %q, want %q", when, b.Fingerprint, a.Fingerprint)
		}
		if got := testLoopReasons(b, string(wantCluster)); !slices.Equal(got, []model.ReasonCode{model.ReasonClusterReadStale}) {
			t.Errorf("Rebuild %s: reasons = %q, want cluster-read-stale", when, got)
		}
	}
	rebuild("while stale")
	f.publish(t, f.w, testLater(f.cluster, 120))
	f.next(t)
	rebuild("after a new read")
}
