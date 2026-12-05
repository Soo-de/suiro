package gitcollector

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// ---- helpers shared by the Service tests ----

// testRun is a Watch started by testStart.
type testRun struct {
	em     *fakeEmits
	done   <-chan error
	cancel context.CancelFunc
}

// testStart starts a Watch of srcs and cancels it when the test ends.
func testStart(t *testing.T, s *testSvc, srcs ...model.Source) *testRun {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	em := fakeNewEmits(t)
	return &testRun{em: em, done: testWatch(ctx, t, s.Service, srcs, em), cancel: cancel}
}

// testStartHB starts a Watch and waits for its heartbeat timer, returning the
// clock's value at the start.
func testStartHB(t *testing.T, s *testSvc, srcs ...model.Source) (*testRun, time.Time) {
	t.Helper()
	start := s.clock.Now()
	run := testStart(t, s, srcs...)
	s.clock.waitTimer(t, start.Add(s.cfg.Heartbeat))
	return run, start
}

// testCloneSource is a deep copy of src.
func testCloneSource(src model.Source) model.Source {
	out := src
	if src.Git != nil {
		g := *src.Git
		if src.Git.Helm != nil {
			h := *src.Git.Helm
			h.ValueFiles = slices.Clone(h.ValueFiles)
			h.Parameters = slices.Clone(h.Parameters)
			g.Helm = &h
		}
		out.Git = &g
	}
	return out
}

// testHelmSrcOf is a Helm source of id with every Helm field set.
func testHelmSrcOf(id string) model.Source {
	s := testSrcOf(id)
	s.Git.Render = model.RenderHelm
	s.Git.Helm = &model.HelmSource{
		ReleaseName: "rel",
		ValueFiles:  []string{"a.yaml", "b.yaml"},
		Parameters:  []model.HelmParameter{{Name: "x", Value: "1"}, {Name: "y", Value: "2", ForceString: true}},
	}
	return s
}

// testWaitSnapshot waits until GetSnapshot of id answers and returns it.
func testWaitSnapshot(t *testing.T, s *testSvc, id model.SourceID) model.Snapshot {
	t.Helper()
	var snap model.Snapshot
	testEventually(t, "a snapshot of "+string(id), func() bool {
		var err error
		snap, err = s.GetSnapshot(context.Background(), model.ReadKey{Source: id})
		return err == nil
	})
	return snap
}

// testWantNoReads fails unless st is a bare connecting status: no reason, no
// message, no read.
func testWantNoReads(t *testing.T, st model.SourceStatus) {
	t.Helper()
	if st.State != model.SourceConnecting || st.Reason != "" || st.Message != "" ||
		!st.LastCompleteRead.IsZero() || st.Reads != nil {
		t.Errorf("status = %+v, want a bare connecting status", st)
	}
}

// ---- TestNewService ----

func TestNewService(t *testing.T) {
	rd := fakeNewReader()
	ok := ServiceConfig{Reader: rd, PollInterval: 30 * time.Second, Heartbeat: time.Minute, Workers: 1}
	for _, tc := range []struct {
		name    string
		mod     func(*ServiceConfig)
		wantErr bool
	}{
		{"nil reader", func(c *ServiceConfig) { c.Reader = nil }, true},
		{"poll 29s", func(c *ServiceConfig) { c.PollInterval = 29 * time.Second }, true},
		{"heartbeat 0", func(c *ServiceConfig) { c.Heartbeat = 0 }, true},
		{"heartbeat -1s", func(c *ServiceConfig) { c.Heartbeat = -time.Second }, true},
		{"workers 0", func(c *ServiceConfig) { c.Workers = 0 }, true},
		{"poll exactly 30s and nil clock", func(c *ServiceConfig) {}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ok
			tc.mod(&cfg)
			svc, err := NewService(cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("NewService error = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil {
				svc.Close()
			}
		})
	}
}

func TestServiceCloseTwice(t *testing.T) {
	svc := testNewSvc(t, nil)
	done := make(chan struct{})
	go func() {
		svc.Close()
		svc.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(testWait):
		t.Fatal("Close did not return")
	}
}

// ---- TestWatchList ----

func TestWatchListFirstEmitsInOrder(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"), testSrcOf("b"))
	for _, id := range []model.SourceID{"a", "b"} {
		st := run.em.next(t)
		if st.Source != id {
			t.Fatalf("emit source = %s, want %s", st.Source, id)
		}
		testWantNoReads(t, st)
	}
}

func TestWatchListRejectsInvalidSources(t *testing.T) {
	aws := model.Source{ID: "x", Kind: model.SourceAWS, AWS: &model.AWSSource{Region: "eu-west-1", VPCID: "vpc-1"}}
	cluster := model.Source{ID: "x", Kind: model.SourceCluster, Cluster: &model.ClusterSource{}}
	noGit := testSrcOf("x")
	noGit.Git = nil
	extraAWS := testSrcOf("x")
	extraAWS.AWS = &model.AWSSource{}
	extraCluster := testSrcOf("x")
	extraCluster.Cluster = &model.ClusterSource{}
	emptyID := testSrcOf("x")
	emptyID.ID = ""

	for _, tc := range []struct {
		name string
		list []model.Source
	}{
		{"kind aws", []model.Source{testSrcOf("ok"), aws}},
		{"kind cluster", []model.Source{testSrcOf("ok"), cluster}},
		{"git nil", []model.Source{testSrcOf("ok"), noGit}},
		{"git with AWS set", []model.Source{testSrcOf("ok"), extraAWS}},
		{"git with Cluster set", []model.Source{testSrcOf("ok"), extraCluster}},
		{"empty ID", []model.Source{testSrcOf("ok"), emptyID}},
		{"repeated ID", []model.Source{testSrcOf("ok"), testSrcOf("dup"), testSrcOf("dup")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testNewSvc(t, nil)
			em := fakeNewEmits(t)
			err := testResult(t, testWatch(context.Background(), t, s.Service, tc.list, em))
			if !errors.Is(err, ErrInvalidSource) {
				t.Fatalf("Watch error = %v, want ErrInvalidSource", err)
			}
			em.none(t)
			s.rd.quiet(t)
			if n := s.rd.count("", ""); n != 0 {
				t.Errorf("reader got %d call(s)", n)
			}
		})
	}
}

func TestWatchListInvalidListKeepsTheRunningWatch(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Heartbeat = time.Minute })
	run, _ := testStartHB(t, s, testSrcOf("a"))
	testWantNoReads(t, run.em.next(t))

	bad := testSrcOf("b")
	bad.Git = nil
	err := testResult(t, testWatch(context.Background(), t, s.Service, []model.Source{testSrcOf("a"), bad}, fakeNewEmits(t)))
	if !errors.Is(err, ErrInvalidSource) {
		t.Fatalf("Watch error = %v, want ErrInvalidSource", err)
	}
	select {
	case err := <-run.done:
		t.Fatalf("Watch #1 ended: %v", err)
	default:
	}
	s.clock.Advance(time.Minute)
	if st := run.em.next(t); st.Source != "a" {
		t.Errorf("heartbeat source = %s, want a", st.Source)
	}
	run.em.none(t)
	if _, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: "a"}); !errors.Is(err, rpc.ErrNoCompleteRead) {
		t.Errorf("GetSnapshot(a) = %v, want ErrNoCompleteRead", err)
	}
	if err := s.Refresh(context.Background(), "a"); err != nil {
		t.Errorf("Refresh(a) = %v", err)
	}
	if _, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: "b"}); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("GetSnapshot(b) = %v, want ErrUnknownSource", err)
	}
}

func TestWatchListCancelWhileStreaming(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	run.em.next(t)
	run.cancel()
	if err := testResult(t, run.done); !errors.Is(err, context.Canceled) {
		t.Fatalf("Watch error = %v, want context.Canceled", err)
	}
	s.clock.Advance(time.Hour)
	run.em.none(t)
}

func TestWatchListCanceledContextKeepsThePreviousList(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	run.em.next(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	em := fakeNewEmits(t)
	err := testResult(t, testWatch(ctx, t, s.Service, []model.Source{testSrcOf("b")}, em))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Watch error = %v, want context.Canceled", err)
	}
	em.none(t)
	select {
	case err := <-run.done:
		t.Fatalf("Watch #1 ended: %v", err)
	default:
	}
	if _, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: "b"}); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("GetSnapshot(b) = %v, want ErrUnknownSource", err)
	}
	if _, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: "a"}); !errors.Is(err, rpc.ErrNoCompleteRead) {
		t.Errorf("GetSnapshot(a) = %v, want ErrNoCompleteRead", err)
	}
}

func TestWatchListSecondWatchReplacesTheFirst(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Heartbeat = time.Minute })
	first, _ := testStartHB(t, s, testSrcOf("a"))
	first.em.next(t)
	second := testStart(t, s, testSrcOf("a"))
	if err := testResult(t, first.done); !errors.Is(err, ErrWatchReplaced) {
		t.Fatalf("first Watch error = %v, want ErrWatchReplaced", err)
	}
	second.em.next(t)
	first.em.drain()
	s.clock.Advance(time.Minute)
	if st := second.em.next(t); st.Source != "a" {
		t.Errorf("heartbeat source = %s", st.Source)
	}
	first.em.none(t)
}

func TestWatchListReplacedListDropsRemovedSources(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"), testSrcOf("b"))
	testCompleteRead(t, s, "a", testSHA(1))
	snapB := testCompleteRead(t, s, "b", testSHA(2))
	testWaitSnapshot(t, s, "a")
	testWaitSnapshot(t, s, "b")

	second := testStart(t, s, testSrcOf("b"), testSrcOf("c"))
	// The opening emits, in list order, show that the new list is installed.
	stB, stC := second.em.next(t), second.em.next(t)
	if stB.Source != "b" || stC.Source != "c" {
		t.Fatalf("opening emits for %s then %s, want b then c", stB.Source, stC.Source)
	}
	testWantConnected(t, stB, snapB)
	testWantNoReads(t, stC)
	if _, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: "a"}); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("GetSnapshot(a) = %v, want ErrUnknownSource", err)
	}
	if err := s.Refresh(context.Background(), "a"); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("Refresh(a) = %v, want ErrUnknownSource", err)
	}
	got, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: "b"})
	if err != nil || got.Digest != snapB.Digest {
		t.Errorf("GetSnapshot(b) = %v, %v; want digest %s", got.Digest, err, snapB.Digest)
	}
	s.rd.waitCall(t, fakeOpResolve, "c")
	s.rd.quiet(t)
}

func TestWatchListEmptyList(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Heartbeat = time.Minute })
	run := testStart(t, s)
	run.em.none(t)
	s.clock.Advance(5 * time.Minute)
	run.em.none(t)
	run.cancel()
	if err := testResult(t, run.done); !errors.Is(err, context.Canceled) {
		t.Fatalf("Watch error = %v, want context.Canceled", err)
	}
}

func TestWatchListClose(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	run.em.next(t)
	s.Close()
	if err := testResult(t, run.done); !errors.Is(err, ErrClosed) {
		t.Fatalf("Watch error = %v, want ErrClosed", err)
	}
	em := fakeNewEmits(t)
	if err := testResult(t, testWatch(context.Background(), t, s.Service, []model.Source{testSrcOf("a")}, em)); !errors.Is(err, ErrClosed) {
		t.Errorf("Watch after Close = %v, want ErrClosed", err)
	}
	if err := s.Refresh(context.Background(), "a"); !errors.Is(err, ErrClosed) {
		t.Errorf("Refresh after Close = %v, want ErrClosed", err)
	}
	if _, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: "a"}); !errors.Is(err, ErrClosed) {
		t.Errorf("GetSnapshot after Close = %v, want ErrClosed", err)
	}
	em.none(t)
}

func TestWatchListPollsContinueAfterTheWatchEnds(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	snap := testCompleteRead(t, s, "a", testSHA(1))
	testWaitSnapshot(t, s, "a")
	s.clock.waitTimer(t, s.clock.Now().Add(3*time.Minute))
	run.cancel()
	_ = testResult(t, run.done)

	s.clock.Advance(3 * time.Minute)
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	s.rd.quiet(t)
	got, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: "a"})
	if err != nil || got.Digest != snap.Digest {
		t.Fatalf("GetSnapshot = %s, %v; want %s", got.Digest, err, snap.Digest)
	}

	again := testStart(t, s, testSrcOf("a"))
	testWantConnected(t, again.em.next(t), snap)
	s.rd.quiet(t)
}
