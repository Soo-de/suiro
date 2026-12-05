package gitcollector

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// ---- TestWatchHeartbeat ----

func TestWatchHeartbeatEveryRound(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Heartbeat = time.Minute })
	run, _ := testStartHB(t, s, testSrcOf("a"), testSrcOf("b"), testSrcOf("c"))
	for range 3 {
		run.em.next(t)
	}
	for round := 1; round <= 2; round++ {
		s.clock.Advance(time.Minute)
		for _, id := range []model.SourceID{"a", "b", "c"} {
			if st := run.em.next(t); st.Source != id {
				t.Fatalf("round %d: heartbeat source = %s, want %s", round, st.Source, id)
			}
		}
		run.em.none(t)
	}
}

func TestWatchHeartbeatNotBeforeItsTime(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Heartbeat = time.Minute })
	run, _ := testStartHB(t, s, testSrcOf("a"))
	run.em.next(t)
	s.clock.Advance(time.Minute - time.Second)
	run.em.none(t)
	s.clock.Advance(time.Second)
	if st := run.em.next(t); st.Source != "a" {
		t.Errorf("heartbeat source = %s", st.Source)
	}
}

func TestWatchHeartbeatLongJumpIsOneRound(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Heartbeat = time.Minute })
	run, _ := testStartHB(t, s, testSrcOf("a"), testSrcOf("b"))
	run.em.next(t)
	run.em.next(t)
	s.clock.Advance(3 * time.Minute)
	run.em.next(t)
	run.em.next(t)
	run.em.none(t)
	// The next round is a Heartbeat after this one, not already due.
	s.clock.Advance(time.Minute)
	run.em.next(t)
	run.em.next(t)
	run.em.none(t)
}

// ---- TestWatchEmit ----

func TestWatchEmitCompletedRead(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	testWantNoReads(t, run.em.next(t))
	snap := testCompleteRead(t, s, "a", testSHA(1))
	st := run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.State == model.SourceConnected })
	testWantConnected(t, st, snap)
}

func TestWatchEmitBlockedEmitDoesNotHoldBackReads(t *testing.T) {
	s := testNewSvc(t, nil)
	em := fakeNewEmits(t)
	release := em.hold()
	t.Cleanup(release)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := testWatch(ctx, t, s.Service, []model.Source{testSrcOf("a")}, em)
	em.entered(t)

	snap := testCompleteRead(t, s, "a", testSHA(1))
	got := testWaitSnapshot(t, s, "a")
	if got.Digest != snap.Digest {
		t.Fatalf("GetSnapshot digest = %s, want %s", got.Digest, snap.Digest)
	}
	release()
	testWantNoReads(t, em.next(t))
	testWantConnected(t, em.next(t), snap)
	em.none(t)
	cancel()
	_ = testResult(t, done)
}

func TestWatchEmitPileUpArrivesAsTheLatestOnce(t *testing.T) {
	s := testNewSvc(t, nil)
	em := fakeNewEmits(t)
	release := em.hold()
	t.Cleanup(release)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := testWatch(ctx, t, s.Service, []model.Source{testSrcOf("a")}, em)
	em.entered(t)

	testCompleteRead(t, s, "a", testSHA(1))
	first := testWaitSnapshot(t, s, "a")
	if err := s.Refresh(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(2))
	c := s.rd.waitCall(t, fakeOpReadAt, "a")
	latest := testSnap("a", testSHA(2), s.clock.Now())
	c.read(latest)
	testEventually(t, "the second read", func() bool {
		g, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: "a"})
		return err == nil && g.Digest == latest.Digest
	})
	if first.Digest == latest.Digest {
		t.Fatal("test snapshots share a digest")
	}
	release()
	testWantNoReads(t, em.next(t))
	testWantConnected(t, em.next(t), latest)
	em.none(t)
	cancel()
	_ = testResult(t, done)
}

func TestWatchEmitNeverOverlapsAndEndsOnTheFinalState(t *testing.T) {
	const n = 8
	s := testNewSvc(t, func(c *ServiceConfig) {
		c.Workers = 4
		c.Heartbeat = time.Minute
	})
	var srcs []model.Source
	for i := range n {
		srcs = append(srcs, testSrcOf("s"+strconv.Itoa(i)))
	}
	s.rd.setAuto(func(c *fakeCall) (fakeAnswer, bool) {
		if c.Op == fakeOpResolve {
			return fakeAnswer{sha: testSHA(1)}, true
		}
		return fakeAnswer{snap: testSnap(c.Source, c.Revision, s.clock.Now())}, true
	})
	run := testStart(t, s, srcs...)
	for _, src := range srcs {
		testWaitSnapshot(t, s, src.ID)
	}

	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 20 {
				s.clock.Advance(time.Minute)
				if g%2 == 0 {
					_ = s.Refresh(context.Background(), model.SourceID("s"+strconv.Itoa((g+i)%n)))
				}
			}
		}()
	}
	wg.Wait()
	for _, src := range srcs {
		id := src.ID
		testEventually(t, "a Refresh to settle", func() bool { return s.rd.count(fakeOpReadAt, id) >= 1 })
	}
	s.rd.quiet(t) // auto-answered calls never reach the test; this only checks the channel is clean
	time.Sleep(testQuietFor)
	s.clock.Advance(time.Minute) // one more heartbeat round with the settled state
	time.Sleep(testQuietFor)

	last := map[model.SourceID]model.SourceStatus{}
	testEventually(t, "a final heartbeat of every source", func() bool {
		for _, st := range run.em.drain() {
			last[st.Source] = st
		}
		if len(last) != n {
			return false
		}
		for id, st := range last {
			g, err := s.GetSnapshot(context.Background(), id2key(id))
			if err != nil || len(st.Reads) != 1 || st.Reads[0].Digest != g.Digest {
				return false
			}
		}
		return true
	})
}

func id2key(id model.SourceID) model.ReadKey { return model.ReadKey{Source: id} }

// ---- TestWatchDefinition ----

func TestWatchDefinitionNewSourceIsReadAtOnce(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	c := s.rd.waitCall(t, fakeOpResolve, "a")
	if c.Src.Git == nil || c.Src.Git.RepoURL != "https://github.com/acme/a" {
		t.Errorf("Resolve got source %+v", c.Src)
	}
}

func TestWatchDefinitionChangeRereadsAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		base func() model.Source
		edit func(g *model.GitSource)
	}{
		{"RepoURL", func() model.Source { return testSrcOf("b") }, func(g *model.GitSource) { g.RepoURL = "https://github.com/acme/other" }},
		{"Path", func() model.Source { return testSrcOf("b") }, func(g *model.GitSource) { g.Path = "deploy" }},
		{"TargetRevision", func() model.Source { return testSrcOf("b") }, func(g *model.GitSource) { g.TargetRevision = "release" }},
		{"Render", func() model.Source { return testSrcOf("b") }, func(g *model.GitSource) { g.Render = model.RenderKustomize }},
		{"Namespace", func() model.Source { return testSrcOf("b") }, func(g *model.GitSource) { g.Namespace = "prod" }},
		{"Helm nil to set", func() model.Source { return testSrcOf("b") }, func(g *model.GitSource) { g.Helm = &model.HelmSource{ReleaseName: "x"} }},
		{"Helm.ReleaseName", func() model.Source { return testHelmSrcOf("b") }, func(g *model.GitSource) { g.Helm.ReleaseName = "other" }},
		{"Helm.ValueFiles entry", func() model.Source { return testHelmSrcOf("b") }, func(g *model.GitSource) { g.Helm.ValueFiles[1] = "c.yaml" }},
		{"Helm.Parameters entry", func() model.Source { return testHelmSrcOf("b") }, func(g *model.GitSource) { g.Helm.Parameters[0].Value = "9" }},
		{"Helm.Parameters ForceString", func() model.Source { return testHelmSrcOf("b") }, func(g *model.GitSource) { g.Helm.Parameters[0].ForceString = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testNewSvc(t, nil)
			testStart(t, s, tc.base())
			testCompleteRead(t, s, "b", testSHA(1))
			testWaitSnapshot(t, s, "b")

			changed := testCloneSource(tc.base())
			tc.edit(changed.Git)
			run := testStart(t, s, changed)

			testWantNoReads(t, run.em.next(t))
			if _, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: "b"}); !errors.Is(err, rpc.ErrNoCompleteRead) {
				t.Errorf("GetSnapshot = %v, want ErrNoCompleteRead", err)
			}
			c := s.rd.waitCall(t, fakeOpResolve, "b")
			if !reflect.DeepEqual(c.Src.Git, changed.Git) {
				t.Errorf("Resolve got %+v, want the new definition %+v", c.Src.Git, changed.Git)
			}
			// The old read is gone, so the same commit is read in full again.
			c.resolved(testSHA(1))
			s.rd.waitCall(t, fakeOpReadAt, "b")
		})
	}
}

func TestWatchDefinitionIrrelevantChangeKeepsTheRead(t *testing.T) {
	plain := func() model.Source { return testSrcOf("b") }
	emptied := func() model.Source {
		s := testSrcOf("b")
		s.Git.Render = model.RenderHelm
		s.Git.Helm = &model.HelmSource{ReleaseName: "rel"}
		return s
	}
	for _, tc := range []struct {
		name string
		base func() model.Source
		edit func(s *model.Source)
	}{
		{"Environment", plain, func(s *model.Source) { s.Environment = "prod" }},
		{"Owner", plain, func(s *model.Source) { s.Owner = model.Owner{Team: "t", Application: "app"} }},
		{"ValueFiles nil vs empty", emptied, func(s *model.Source) { s.Git.Helm.ValueFiles = []string{} }},
		{"Parameters nil vs empty", emptied, func(s *model.Source) { s.Git.Helm.Parameters = []model.HelmParameter{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testNewSvc(t, nil)
			testStart(t, s, tc.base())
			snap := testCompleteRead(t, s, "b", testSHA(1))
			testWaitSnapshot(t, s, "b")

			changed := testCloneSource(tc.base())
			tc.edit(&changed)
			run := testStart(t, s, changed)
			testWantConnected(t, run.em.next(t), snap)
			s.rd.quiet(t)
			got, err := s.GetSnapshot(context.Background(), model.ReadKey{Source: "b"})
			if err != nil || !reflect.DeepEqual(got, snap) {
				t.Errorf("GetSnapshot = %v, %v; want the kept snapshot", got.Digest, err)
			}
		})
	}
}

func TestWatchDefinitionCallerEditsDoNotReachReads(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Workers = 1 })
	list := []model.Source{testSrcOf("z"), testHelmSrcOf("a")}
	want := testCloneSource(list[1])
	run := testStart(t, s, list...)
	run.em.next(t)
	run.em.next(t)
	z := s.rd.waitCall(t, fakeOpResolve, "z") // holds the only worker

	list[1].ID = "renamed"
	list[1].Git.RepoURL = "https://github.com/evil/x"
	list[1].Git.Path = "elsewhere"
	list[1].Git.Helm.ValueFiles[0] = "evil.yaml"
	list[1].Git.Helm.Parameters[0].Name = "evil"
	list[0].Git.Path = "elsewhere"

	z.fail(errors.New("stop"))
	c := s.rd.waitCall(t, fakeOpResolve, "a")
	if !reflect.DeepEqual(c.Src, want) {
		t.Errorf("Resolve got %+v (git %+v), want %+v (git %+v)", c.Src, c.Src.Git, want, want.Git)
	}
}

// ---- order, interrupted batches, pile-ups ----

func TestWatchKeepsTheListOrder(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Heartbeat = time.Minute })
	run, _ := testStartHB(t, s, testSrcOf("z"), testSrcOf("a"), testSrcOf("m"))
	for _, round := range []string{"opening", "heartbeat"} {
		if round == "heartbeat" {
			s.clock.Advance(time.Minute)
		}
		for _, id := range []model.SourceID{"z", "a", "m"} {
			if st := run.em.next(t); st.Source != id {
				t.Fatalf("%s: emit source = %s, want %s", round, st.Source, id)
			}
		}
	}
}

func TestWatchHeartbeatNotMovedByChangeEmits(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Heartbeat = time.Minute })
	run, _ := testStartHB(t, s, testSrcOf("a"), testSrcOf("b"))
	run.em.next(t)
	run.em.next(t)
	s.clock.Advance(30 * time.Second)
	testCompleteRead(t, s, "a", testSHA(1))
	run.em.nextWhere(t, "a", testIsConnected)
	run.em.none(t)
	s.clock.Advance(30 * time.Second)
	for _, id := range []model.SourceID{"a", "b"} {
		if st := run.em.next(t); st.Source != id {
			t.Fatalf("heartbeat source = %s, want %s", st.Source, id)
		}
	}
}

func TestWatchSystemClockHeartbeats(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) {
		c.Clock = nil
		c.Heartbeat = 50 * time.Millisecond
	})
	run := testStart(t, s, testSrcOf("a"))
	run.em.next(t) // opening
	if st := run.em.next(t); st.Source != "a" {
		t.Errorf("heartbeat source = %s, want a", st.Source)
	}
}

// testBlockedBatch starts a Watch of a, b, c and holds it inside emit(a).
func testBlockedBatch(t *testing.T, s *testSvc) (run *testRun, release func()) {
	t.Helper()
	em := fakeNewEmits(t)
	release = em.hold()
	t.Cleanup(release)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := testWatch(ctx, t, s.Service, []model.Source{testSrcOf("a"), testSrcOf("b"), testSrcOf("c")}, em)
	em.entered(t)
	return &testRun{em: em, done: done, cancel: cancel}, release
}

// testWantOnlyA fails unless em received the status of a and nothing else.
func testWantOnlyA(t *testing.T, em *fakeEmits) {
	t.Helper()
	got := em.drain()
	if len(got) != 1 || got[0].Source != "a" {
		t.Errorf("old emit got %+v, want only the status of a", got)
	}
}

func TestWatchCancelMidBatchStopsTheBatch(t *testing.T) {
	s := testNewSvc(t, nil)
	run, release := testBlockedBatch(t, s)
	run.cancel()
	release()
	if err := testResult(t, run.done); !errors.Is(err, context.Canceled) {
		t.Fatalf("Watch error = %v, want context.Canceled", err)
	}
	testWantOnlyA(t, run.em)
}

func TestWatchReplacedMidBatch(t *testing.T) {
	for _, alsoCancel := range []bool{false, true} {
		t.Run("old also canceled "+strconv.FormatBool(alsoCancel), func(t *testing.T) {
			s := testNewSvc(t, func(c *ServiceConfig) { c.Heartbeat = time.Minute })
			first, release := testBlockedBatch(t, s)
			start := s.clock.Now()
			list := []model.Source{testSrcOf("a"), testSrcOf("b"), testSrcOf("c"), testSrcOf("d")}
			second := testStart(t, s, list...)
			testEventually(t, "the second list to be installed", func() bool {
				_, err := s.GetSnapshot(context.Background(), id2key("d"))
				return errors.Is(err, rpc.ErrNoCompleteRead)
			})
			if alsoCancel {
				first.cancel()
			}
			release()
			err := testResult(t, first.done)
			if !errors.Is(err, ErrWatchReplaced) && (!alsoCancel || !errors.Is(err, context.Canceled)) {
				t.Fatalf("first Watch error = %v", err)
			}
			testWantOnlyA(t, first.em)
			for _, src := range list {
				if st := second.em.next(t); st.Source != src.ID {
					t.Fatalf("opening emit source = %s, want %s", st.Source, src.ID)
				}
			}

			snap := testCompleteRead(t, s, "a", testSHA(1))
			testWantConnected(t, second.em.nextWhere(t, "a", testIsConnected), snap)
			s.clock.waitTimer(t, start.Add(time.Minute))
			s.clock.Advance(time.Minute)
			for _, src := range list {
				if st := second.em.next(t); st.Source != src.ID {
					t.Fatalf("heartbeat source = %s, want %s", st.Source, src.ID)
				}
			}
			first.em.none(t)
		})
	}
}

func TestWatchEmitTwoSourcesChangedWhileBlocked(t *testing.T) {
	s := testNewSvc(t, nil) // heartbeat 1h
	em := fakeNewEmits(t)
	release := em.hold()
	t.Cleanup(release)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	testWatch(ctx, t, s.Service, []model.Source{testSrcOf("a"), testSrcOf("b")}, em)
	em.entered(t)

	want := map[model.SourceID]model.Snapshot{
		"a": testCompleteRead(t, s, "a", testSHA(1)),
		"b": testCompleteRead(t, s, "b", testSHA(2)),
	}
	testWaitSnapshot(t, s, "a")
	testWaitSnapshot(t, s, "b")
	release()
	last := map[model.SourceID]model.SourceStatus{}
	for last["a"].State != model.SourceConnected || last["b"].State != model.SourceConnected {
		st := em.next(t) // fails the test if either latest status never arrives
		last[st.Source] = st
	}
	for id, snap := range want {
		testWantConnected(t, last[id], snap)
	}
}

// ---- invalid kinds and unwrapped cancellation ----

func TestWatchRejectsNonGitKindWithGitSet(t *testing.T) {
	for _, kind := range []model.SourceKind{model.SourceAWS, model.SourceCluster} {
		t.Run(string(kind), func(t *testing.T) {
			s := testNewSvc(t, nil)
			bad := testSrcOf("x")
			bad.Kind = kind
			em := fakeNewEmits(t)
			err := testResult(t, testWatch(context.Background(), t, s.Service, []model.Source{testSrcOf("ok"), bad}, em))
			if !errors.Is(err, ErrInvalidSource) {
				t.Fatalf("Watch error = %v, want ErrInvalidSource", err)
			}
			em.none(t)
			s.rd.quiet(t)
		})
	}
}

func TestWatchCancellationIsUnwrapped(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	run.em.next(t)
	run.cancel()
	if err := testResult(t, run.done); err != context.Canceled { //nolint:errorlint // the contract returns ctx.Err() unwrapped
		t.Errorf("while streaming: Watch error = %#v, want context.Canceled itself", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := testWatch(ctx, t, s.Service, []model.Source{testSrcOf("a")}, fakeNewEmits(t))
	if err := testResult(t, done); err != context.Canceled { //nolint:errorlint // as above
		t.Errorf("already canceled: Watch error = %#v, want context.Canceled itself", err)
	}
}
