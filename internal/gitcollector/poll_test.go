package gitcollector

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

const testPoll = 3 * time.Minute

// testFirstRead completes the first read of id at sha and waits for the
// publication and the poll timer; it returns the snapshot and the finish time.
func testFirstRead(t *testing.T, s *testSvc, id model.SourceID, sha string) (model.Snapshot, time.Time) {
	t.Helper()
	snap := testCompleteRead(t, s, id, sha)
	testWaitSnapshot(t, s, id)
	finished := s.clock.Now()
	s.clock.waitTimer(t, finished.Add(s.cfg.PollInterval))
	return snap, finished
}

func testIsConnected(st model.SourceStatus) bool { return st.State == model.SourceConnected }

// ---- TestPoll ----

func TestPollArmedFromTheFinishOfTheRead(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	testFirstRead(t, s, "a", testSHA(1))
	s.clock.Advance(testPoll - time.Second)
	s.rd.quiet(t)
	s.clock.Advance(time.Second)
	s.rd.waitCall(t, fakeOpResolve, "a")
}

func TestPollOnTheStoredRevisionStopsAfterResolving(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	_, t0 := testFirstRead(t, s, "a", testSHA(1))
	run.em.nextWhere(t, "a", testIsConnected)
	run.em.drain()

	s.clock.Advance(testPoll)
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	s.clock.waitTimer(t, t0.Add(2*testPoll))
	s.rd.quiet(t)
	run.em.none(t)
	if n := s.rd.count(fakeOpReadAt, "a"); n != 1 {
		t.Errorf("ReadAt calls = %d, want 1", n)
	}
}

func TestPollOnANewCommitReads(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	testFirstRead(t, s, "a", testSHA(1))
	run.em.nextWhere(t, "a", testIsConnected)

	s.clock.Advance(testPoll)
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(2))
	c := s.rd.waitCall(t, fakeOpReadAt, "a")
	if c.Revision != testSHA(2) {
		t.Fatalf("ReadAt revision = %s, want %s", c.Revision, testSHA(2))
	}
	fresh := testSnap("a", testSHA(2), s.clock.Now())
	c.read(fresh)
	st := run.em.nextWhere(t, "a", func(st model.SourceStatus) bool {
		return len(st.Reads) == 1 && st.Reads[0].Revision == testSHA(2)
	})
	testWantConnected(t, st, fresh)
}

func TestPollAfterAFailureWithoutAReadResolvesAndReads(t *testing.T) {
	for _, failure := range []error{errors.New("gitcollector: network down"), fmt.Errorf("gitcollector: render: %w", errors.New("renderer unreachable"))} {
		t.Run(failure.Error(), func(t *testing.T) {
			s := testNewSvc(t, nil)
			testStart(t, s, testSrcOf("a"))
			s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
			s.rd.waitCall(t, fakeOpReadAt, "a").fail(failure)
			s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
			s.clock.Advance(testPoll)
			s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
			s.rd.waitCall(t, fakeOpReadAt, "a")
		})
	}
}

func TestPollSkipClearsAnEarlierFailure(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	snap, _ := testFirstRead(t, s, "a", testSHA(1))
	run.em.nextWhere(t, "a", testIsConnected)

	for range 3 { // the third failure in a row is reported
		s.clock.Advance(testPoll)
		s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(2))
		s.rd.waitCall(t, fakeOpReadAt, "a").fail(errors.New("gitcollector: render: boom"))
		s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
	}
	run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.State == model.SourceReadError })

	s.clock.Advance(testPoll)
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1)) // back on the stored revision
	st := run.em.nextWhere(t, "a", testIsConnected)
	testWantConnected(t, st, snap)
	s.rd.quiet(t)
	if n := s.rd.count(fakeOpReadAt, "a"); n != 4 {
		t.Errorf("ReadAt calls = %d, want 4 (the first read and the three failed ones)", n)
	}
}

func TestPollAfterAFailedRefreshStillReadsInFull(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	testFirstRead(t, s, "a", testSHA(1))

	// The clock moves before the refresh, so the poll the failed attempt arms
	// has a deadline the first read's timer cannot share.
	s.clock.Advance(10 * time.Second)
	if err := s.Refresh(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	s.rd.waitCall(t, fakeOpReadAt, "a").fail(errors.New("gitcollector: render: renderer unreachable"))
	s.clock.waitTimer(t, s.clock.Now().Add(testPoll))

	s.clock.Advance(testPoll)
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	s.rd.waitCall(t, fakeOpReadAt, "a") // the revision is unchanged but a full read is still owed
}

func TestPollRefreshDuringAResolveMakesItFull(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	testFirstRead(t, s, "a", testSHA(1))

	s.clock.Advance(testPoll)
	poll := s.rd.waitCall(t, fakeOpResolve, "a")
	if err := s.Refresh(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	poll.resolved(testSHA(1))
	s.rd.waitCall(t, fakeOpReadAt, "a")
}

func TestPollEachSourceFromItsOwnFinish(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"), testSrcOf("b"))
	_, ta := testFirstRead(t, s, "a", testSHA(1))
	s.clock.Advance(10 * time.Second)
	testCompleteRead(t, s, "b", testSHA(2))
	// Only the earliest due poll has a timer, so b's finish shows by its status.
	run.em.nextWhere(t, "b", testIsConnected)
	tb := s.clock.Now()

	s.clock.Advance(testPoll - 10*time.Second) // ta + P
	s.rd.waitCall(t, fakeOpResolve, "a")
	s.rd.quiet(t)
	s.clock.waitTimer(t, tb.Add(testPoll))
	s.clock.Advance(10 * time.Second) // tb + P
	s.rd.waitCall(t, fakeOpResolve, "b")
	if !tb.Equal(ta.Add(10 * time.Second)) {
		t.Fatalf("finish times %v and %v", ta, tb)
	}
}

func TestPollWorkersLimitConcurrency(t *testing.T) {
	s := testNewSvc(t, nil) // 2 workers
	testStart(t, s, testSrcOf("a"), testSrcOf("b"), testSrcOf("c"))
	first := s.rd.waitAny(t)
	second := s.rd.waitAny(t)
	// The two workers race to the reader, so a and b may arrive in either order.
	if got := map[model.SourceID]bool{first.Source: true, second.Source: true}; len(got) != 2 || !got["a"] || !got["b"] {
		t.Errorf("first two calls are for %s and %s, want a and b in either order", first.Source, second.Source)
	}
	s.rd.quiet(t)
	first.fail(errors.New("stop"))
	if third := s.rd.waitAny(t); third.Source != "c" {
		t.Errorf("third call is for %s, want c", third.Source)
	}
	if m := s.rd.maxConcurrent(); m != 2 {
		t.Errorf("highest concurrency = %d, want 2", m)
	}
}

func TestPollStress(t *testing.T) {
	const n = 20
	s := testNewSvc(t, func(c *ServiceConfig) {
		c.Workers = 4
		c.Heartbeat = time.Minute
	})
	var all []model.Source
	for i := range n {
		all = append(all, testSrcOf("s"+strconv.Itoa(i)))
	}
	s.rd.setAuto(func(c *fakeCall) (fakeAnswer, bool) {
		if testIntN(5) == 0 {
			return fakeAnswer{err: errors.New("gitcollector: random failure")}, true
		}
		if c.Op == fakeOpResolve {
			return fakeAnswer{sha: testSHA(1 + testIntN(3))}, true
		}
		return fakeAnswer{snap: testSnap(c.Source, c.Revision, s.clock.Now())}, true
	})

	// Emits are serial per Watch call only: a replaced stream may finish an
	// emit while the next one starts, so each call gets its own overlap counter.
	testNewEmit := func() func(model.SourceStatus) {
		var overlap atomic.Int32
		return func(model.SourceStatus) {
			if overlap.Add(1) != 1 {
				t.Error("emit of one Watch call called concurrently")
			}
			overlap.Add(-1)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg, watches sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 60 {
				switch g {
				case 0: // Watch swaps; each ends when the next one replaces it
					list := all[testIntN(n/2) : n/2+testIntN(n/2)+1]
					wctx, wcancel := context.WithCancel(ctx)
					emit := testNewEmit()
					watches.Add(1)
					go func() { defer watches.Done(); _ = s.Watch(wctx, list, emit); wcancel() }()
				case 1:
					_ = s.Refresh(ctx, model.SourceID("s"+strconv.Itoa(testIntN(n))))
				default:
					s.clock.Advance(time.Duration(1+testIntN(90)) * time.Second)
				}
				if i%10 == 0 {
					time.Sleep(time.Millisecond)
				}
			}
		}()
	}
	wg.Wait()
	cancel()
	watched := make(chan struct{})
	go func() { watches.Wait(); close(watched) }()
	select {
	case <-watched:
	case <-time.After(testWait):
		t.Fatal("a Watch call did not return after cancellation")
	}
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(testWait):
		t.Fatal("Close did not return: deadlock")
	}
}

// testIntN is a random int in [0, n).
func testIntN(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(err)
	}
	return int(v.Int64())
}

// ---- TestBackoff ----

func testRateLimited(d time.Duration) error {
	return fmt.Errorf("gitcollector: resolve revision: %w", &githubapp.RateLimitError{RetryAfter: d})
}

func TestBackoffLongerThanThePollInterval(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	s.rd.waitCall(t, fakeOpResolve, "a").fail(testRateLimited(10 * time.Minute))
	s.clock.waitTimer(t, s.clock.Now().Add(10*time.Minute))
	for range 3 {
		s.clock.Advance(testPoll)
		s.rd.quiet(t)
	}
	s.clock.Advance(time.Minute - time.Second) // 9m59s
	s.rd.quiet(t)
	s.clock.Advance(time.Second)
	s.rd.waitCall(t, fakeOpResolve, "a")
}

func TestBackoffShorterThanThePollIntervalWaitsForThePoll(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	s.rd.waitCall(t, fakeOpResolve, "a").fail(testRateLimited(time.Minute))
	s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
	s.clock.Advance(time.Minute)
	s.rd.quiet(t)
	s.clock.Advance(testPoll - time.Minute - time.Second)
	s.rd.quiet(t)
	s.clock.Advance(time.Second)
	s.rd.waitCall(t, fakeOpResolve, "a")
}

func TestBackoffRefreshWaitsForItsEnd(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	testFirstRead(t, s, "a", testSHA(1))
	s.clock.Advance(testPoll)
	s.rd.waitCall(t, fakeOpResolve, "a").fail(testRateLimited(10 * time.Minute))
	s.clock.waitTimer(t, s.clock.Now().Add(10*time.Minute))

	if err := s.Refresh(context.Background(), "a"); err != nil {
		t.Fatalf("Refresh during the backoff = %v", err)
	}
	s.rd.quiet(t)
	s.clock.Advance(10*time.Minute - time.Second)
	s.rd.quiet(t)
	s.clock.Advance(time.Second)
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	s.rd.waitCall(t, fakeOpReadAt, "a")
}

func TestBackoffPausesTheWholeAccount(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Workers = 3 })
	b := testSrcOf("b")
	b.Git.RepoURL = "https://github.com/Acme/y"
	c := testSrcOf("c")
	c.Git.RepoURL = "https://github.com/other/z"
	a := testSrcOf("a")
	a.Git.RepoURL = "https://github.com/acme/x"

	testStart(t, s, b, c)
	testFirstRead(t, s, "b", testSHA(1))
	testFirstRead(t, s, "c", testSHA(1))
	start := s.clock.Now()
	run := testStart(t, s, a, b, c) // a is new and gets rate-limited at once
	s.rd.waitCall(t, fakeOpResolve, "a").fail(testRateLimited(10 * time.Minute))
	run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.State == model.SourceReadError })

	// Another account polls on time at every interval; b waits with a.
	for round := 1; round <= 3; round++ {
		s.clock.waitTimer(t, start.Add(time.Duration(round)*testPoll))
		s.clock.Advance(testPoll)
		s.rd.waitCall(t, fakeOpResolve, "c").resolved(testSHA(1))
		s.rd.quiet(t)
	}
	s.clock.waitTimer(t, start.Add(10*time.Minute))
	s.clock.Advance(time.Minute - time.Second) // 9m59s
	s.rd.quiet(t)
	s.clock.Advance(time.Second)
	s.rd.waitCall(t, fakeOpResolve, "b")
}

// ---- the account pause ----

func testIsReadError(st model.SourceStatus) bool { return st.State == model.SourceReadError }

// testQuietUntil advances to end-1s and checks that no reader call starts, then
// advances the last second.
func testQuietUntil(t *testing.T, s *testSvc, end time.Time) {
	t.Helper()
	s.clock.waitTimer(t, end)
	s.clock.Advance(end.Sub(s.clock.Now()) - time.Second)
	s.rd.quiet(t)
	s.clock.Advance(time.Second)
}

func TestBackoffNoReadAtAfterAResolveDuringThePause(t *testing.T) {
	s := testNewSvc(t, nil) // 2 workers; a and b share the account
	run := testStart(t, s, testSrcOf("a"), testSrcOf("b"))
	run.em.next(t)
	run.em.next(t)
	a := s.rd.waitCall(t, fakeOpResolve, "a")
	b := s.rd.waitCall(t, fakeOpResolve, "b")
	end := s.clock.Now().Add(10 * time.Minute)
	a.fail(testRateLimited(10 * time.Minute))
	run.em.nextWhere(t, "a", testIsReadError)
	b.resolved(testSHA(2))

	s.rd.quiet(t)
	run.em.none(t)
	s.clock.waitTimer(t, end)
	s.clock.Advance(10*time.Minute - time.Second)
	s.rd.quiet(t)
	run.em.none(t)
	if _, err := s.GetSnapshot(context.Background(), testKey("b")); !errors.Is(err, rpc.ErrNoCompleteRead) {
		t.Errorf("GetSnapshot(b) = %v, want ErrNoCompleteRead", err)
	}
	s.clock.Advance(time.Second)
	s.rd.waitCall(t, fakeOpResolve, "b").resolved(testSHA(3))
	if c := s.rd.waitCall(t, fakeOpReadAt, "b"); c.Revision != testSHA(3) {
		t.Errorf("ReadAt revision = %s, want %s", c.Revision, testSHA(3))
	}
}

func TestBackoffPauseKeepsAnOwedFullRead(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	testFirstRead(t, s, "a", testSHA(1))
	// Two failures of a, so that its rate limit below is the third and shows.
	for range 2 {
		s.clock.Advance(time.Second) // a poll deadline of its own
		if err := s.Refresh(context.Background(), "a"); err != nil {
			t.Fatal(err)
		}
		s.rd.waitCall(t, fakeOpResolve, "a").fail(errors.New("stop"))
		s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
	}
	run := testStart(t, s, testSrcOf("a"), testSrcOf("b"))
	testFirstRead(t, s, "b", testSHA(1))
	run.em.nextWhere(t, "b", testIsConnected)
	for _, id := range []model.SourceID{"a", "b"} {
		if err := s.Refresh(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	a := s.rd.waitCall(t, fakeOpResolve, "a")
	b := s.rd.waitCall(t, fakeOpResolve, "b")
	run.em.drain()
	end := s.clock.Now().Add(10 * time.Minute)
	a.fail(testRateLimited(10 * time.Minute))
	run.em.nextWhere(t, "a", testIsReadError)
	b.resolved(testSHA(1))
	s.rd.quiet(t)
	run.em.none(t)

	testQuietUntil(t, s, end)
	s.rd.waitCall(t, fakeOpResolve, "b").resolved(testSHA(1))
	s.rd.waitCall(t, fakeOpReadAt, "b") // the Refresh is still owed
}

func TestBackoffFromReadAtPausesTheAccount(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Workers = 1 })
	run := testStart(t, s, testSrcOf("a"), testSrcOf("b"))
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	c := s.rd.waitCall(t, fakeOpReadAt, "a")
	end := s.clock.Now().Add(10 * time.Minute)
	c.fail(testRateLimited(10 * time.Minute))
	run.em.nextWhere(t, "a", testIsReadError)
	s.rd.quiet(t) // b was queued behind a
	if err := s.Refresh(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	s.rd.quiet(t)

	testQuietUntil(t, s, end)
	first := s.rd.waitAny(t)
	if first.Op != fakeOpResolve {
		t.Errorf("first call after the pause = %s, want resolve", first.Op)
	}
	first.fail(errors.New("stop"))
	s.rd.waitAny(t)
}

func TestBackoffOverlappingLimitsEndAtTheLaterOne(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second time.Duration
	}{
		{"longer first", 10 * time.Minute, time.Minute},
		{"longer second", time.Minute, 10 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testNewSvc(t, nil)
			run := testStart(t, s, testSrcOf("a"), testSrcOf("b"))
			a := s.rd.waitCall(t, fakeOpResolve, "a")
			b := s.rd.waitCall(t, fakeOpResolve, "b")
			end := s.clock.Now().Add(10 * time.Minute)
			a.fail(testRateLimited(tc.first))
			run.em.nextWhere(t, "a", testIsReadError)
			b.fail(testRateLimited(tc.second))
			run.em.nextWhere(t, "b", testIsReadError)

			// Step through the shorter limit and the poll interval.
			for range 3 {
				s.clock.Advance(testPoll)
				s.rd.quiet(t)
			}
			testQuietUntil(t, s, end)
			s.rd.waitAny(t)
			s.rd.waitAny(t)
		})
	}
}

func TestBackoffSurvivesANewWatch(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run("changed definition "+strconv.FormatBool(changed), func(t *testing.T) {
			s := testNewSvc(t, nil)
			run := testStart(t, s, testSrcOf("a"))
			end := s.clock.Now().Add(10 * time.Minute)
			s.rd.waitCall(t, fakeOpResolve, "a").fail(testRateLimited(10 * time.Minute))
			run.em.nextWhere(t, "a", testIsReadError)

			a := testSrcOf("a")
			if changed {
				a.Git.Path = "other"
			}
			other := testSrcOf("o")
			other.Git.RepoURL = "https://github.com/other/o"
			second := testStart(t, s, a, testSrcOf("d"), other)
			for range 3 {
				second.em.next(t)
			}
			// Another account is not paused; its call shows the new list is being read.
			s.rd.waitCall(t, fakeOpResolve, "o").fail(errors.New("stop"))
			s.rd.quiet(t)
			s.clock.Advance(testPoll)
			s.rd.waitCall(t, fakeOpResolve, "o").fail(errors.New("stop"))
			s.rd.quiet(t)

			// o's next poll is due before the pause ends.
			s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
			s.clock.Advance(testPoll)
			s.rd.waitCall(t, fakeOpResolve, "o").fail(errors.New("stop"))
			s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
			s.clock.Advance(testPoll)
			s.rd.waitCall(t, fakeOpResolve, "o").fail(errors.New("stop"))
			s.clock.waitTimer(t, end)
			s.clock.Advance(end.Sub(s.clock.Now()) - time.Second)
			s.rd.quiet(t)
			s.clock.Advance(time.Second)
			s.rd.waitCall(t, fakeOpResolve, "d")
			if changed {
				if c := s.rd.waitCall(t, fakeOpResolve, "a"); c.Src.Git.Path != "other" {
					t.Errorf("Resolve got path %q, want the new definition", c.Src.Git.Path)
				}
			} else {
				s.rd.waitCall(t, fakeOpResolve, "a")
			}
		})
	}
}
