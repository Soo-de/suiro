package gitcollector

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

func testKey(id model.SourceID) model.ReadKey { return model.ReadKey{Source: id} }

// ---- TestGetSnapshot ----

func TestGetSnapshotWithoutRead(t *testing.T) {
	s := testNewSvc(t, nil)
	ctx := context.Background()
	if _, err := s.GetSnapshot(ctx, testKey("a")); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("before any Watch: %v, want ErrUnknownSource", err)
	}
	run := testStart(t, s, testSrcOf("a"))
	run.em.next(t) // the opening emit: the list is installed
	if _, err := s.GetSnapshot(ctx, testKey("nope")); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("unwatched ID: %v, want ErrUnknownSource", err)
	}
	if _, err := s.GetSnapshot(ctx, testKey("a")); !errors.Is(err, rpc.ErrNoCompleteRead) {
		t.Errorf("no complete read: %v, want ErrNoCompleteRead", err)
	}
}

func TestGetSnapshotPullRequestKey(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	run.em.next(t) // the opening emit: the list is installed
	pr := model.ReadKey{Source: "a", PullRequest: 1}
	if _, err := s.GetSnapshot(context.Background(), pr); !errors.Is(err, rpc.ErrNoCompleteRead) {
		t.Errorf("before a read: %v, want ErrNoCompleteRead", err)
	}
	testCompleteRead(t, s, "a", testSHA(1))
	testWaitSnapshot(t, s, "a")
	if _, err := s.GetSnapshot(context.Background(), pr); !errors.Is(err, rpc.ErrNoCompleteRead) {
		t.Errorf("after a read: %v, want ErrNoCompleteRead", err)
	}
}

func TestGetSnapshotEqualsWhatTheReaderReturned(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	snap := testCompleteRead(t, s, "a", testSHA(1))
	got := testWaitSnapshot(t, s, "a")
	if !reflect.DeepEqual(got, snap) {
		t.Errorf("GetSnapshot = %+v, want %+v", got, snap)
	}
}

func TestGetSnapshotReturnsACopy(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	snap := testSnap("a", testSHA(1), s.clock.Now())
	origin := model.Origin{Source: "a", File: "x.yaml"}
	snap.Problems = []model.Problem{{Reason: model.ReasonAccessDenied, Subject: "a", Message: "m", Origin: &origin}}
	want := testCloneSnapshot(snap)
	s.rd.waitCall(t, fakeOpReadAt, "a").read(snap)
	testWaitSnapshot(t, s, "a")

	got, _ := s.GetSnapshot(context.Background(), testKey("a"))
	got.Objects[0].Body[0] ^= 0xff
	got.Problems[0].Message = "changed"
	got.Problems[0].Origin.File = "changed.yaml"
	got.Objects[0].Origin.File = "changed.yaml"

	again, err := s.GetSnapshot(context.Background(), testKey("a"))
	if err != nil || !reflect.DeepEqual(again, want) {
		t.Errorf("second GetSnapshot changed with the first copy: %v\n got %+v\nwant %+v", err, again, want)
	}
}

// testCloneSnapshot is a deep copy of snap's byte slices and problem origins.
func testCloneSnapshot(snap model.Snapshot) model.Snapshot {
	out := snap
	out.Objects = make([]model.Object, len(snap.Objects))
	for i, o := range snap.Objects {
		o.Body = bytes.Clone(o.Body)
		out.Objects[i] = o
	}
	out.Problems = make([]model.Problem, len(snap.Problems))
	for i, p := range snap.Problems {
		if p.Origin != nil {
			o := *p.Origin
			p.Origin = &o
		}
		out.Problems[i] = p
	}
	return out
}

func TestEmitsAreCopies(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Heartbeat = time.Minute })
	run, _ := testStartHB(t, s, testSrcOf("a"))
	snap := testCompleteRead(t, s, "a", testSHA(1))
	first := run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.State == model.SourceConnected })
	first.Reads[0].Digest = "sha256:changed"
	first.Reads[0].Revision = "changed"
	s.clock.Advance(time.Minute)
	testWantConnected(t, run.em.nextFor(t, "a"), snap)
}

// ---- TestRefresh ----

func TestRefreshUnknownSource(t *testing.T) {
	s := testNewSvc(t, nil)
	if err := s.Refresh(context.Background(), "a"); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("before a Watch: %v", err)
	}
	run := testStart(t, s, testSrcOf("a"))
	run.em.next(t) // the opening emit: the list is installed
	if err := s.Refresh(context.Background(), "b"); !errors.Is(err, rpc.ErrUnknownSource) {
		t.Errorf("unwatched: %v", err)
	}
}

func TestRefreshReturnsWhileTheReadIsBlocked(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	c := s.rd.waitCall(t, fakeOpResolve, "a")
	done := make(chan error, 1)
	go func() { done <- s.Refresh(context.Background(), "a") }()
	if err := testResult(t, done); err != nil {
		t.Fatalf("Refresh = %v", err)
	}
	select {
	case <-c.Ctx.Done():
		t.Error("the blocked read was canceled by Refresh")
	default:
	}
}

func TestRefreshReadsInFullEvenOnTheSameCommit(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	old := testCompleteRead(t, s, "a", testSHA(1))
	run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.State == model.SourceConnected })

	s.clock.Advance(time.Minute)
	if err := s.Refresh(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	c := s.rd.waitCall(t, fakeOpReadAt, "a")
	if c.Revision != testSHA(1) {
		t.Errorf("ReadAt revision = %s", c.Revision)
	}
	fresh := testSnap("a", testSHA(1), s.clock.Now())
	c.read(fresh)
	st := run.em.nextWhere(t, "a", func(st model.SourceStatus) bool {
		return len(st.Reads) == 1 && st.Reads[0].Digest == fresh.Digest
	})
	testWantConnected(t, st, fresh)
	if st.Reads[0].CompletedAt.Equal(old.ReadFinishedAt) {
		t.Error("CompletedAt is the old read's")
	}
	if got, _ := s.GetSnapshot(context.Background(), testKey("a")); got.Digest != fresh.Digest {
		t.Errorf("GetSnapshot digest = %s, want the new one", got.Digest)
	}
}

func TestRefreshCallsAreMergedWhileQueued(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Workers = 1 })
	run := testStart(t, s, testSrcOf("blocker"), testSrcOf("a"))
	blocker := s.rd.waitCall(t, fakeOpResolve, "blocker")
	run.em.next(t)
	run.em.next(t)
	for range 2 {
		if err := s.Refresh(context.Background(), "a"); err != nil {
			t.Fatal(err)
		}
	}
	blocker.fail(errors.New("stop"))
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	s.rd.waitCall(t, fakeOpReadAt, "a").read(testSnap("a", testSHA(1), s.clock.Now()))
	testEventually(t, "the read to publish", func() bool {
		_, err := s.GetSnapshot(context.Background(), testKey("a"))
		return err == nil
	})
	s.rd.quiet(t)
	if r, ra := s.rd.count(fakeOpResolve, "a"), s.rd.count(fakeOpReadAt, "a"); r != 1 || ra != 1 {
		t.Errorf("a got %d Resolve and %d ReadAt, want 1 and 1", r, ra)
	}
}

func TestRefreshDuringASuccessfulReadIsMergedIntoIt(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"))
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	c := s.rd.waitCall(t, fakeOpReadAt, "a")
	if err := s.Refresh(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	snap := testSnap("a", testSHA(1), s.clock.Now())
	c.read(snap)
	testWaitSnapshot(t, s, "a")
	s.clock.waitTimer(t, s.clock.Now().Add(3*time.Minute))
	s.rd.quiet(t)
	if n := s.rd.count("", "a"); n != 2 {
		t.Errorf("reader calls = %d, want 2 (Resolve and ReadAt)", n)
	}
}

// ---- TestStatus ----

func TestStatusMapping(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		state  model.SourceState
		reason model.ReasonCode
		has    string
	}{
		{"not installed", fmt.Errorf("gitcollector: token: %w", githubapp.ErrNotInstalled), model.SourceAccessError, model.ReasonAccessDenied, ""},
		{"suspended", fmt.Errorf("gitcollector: token: %w", githubapp.ErrSuspended), model.SourceAccessError, model.ReasonAccessDenied, ""},
		{"access denied", ErrAccessDenied, model.SourceAccessError, model.ReasonAccessDenied, ""},
		{"rate limit", fmt.Errorf("gitcollector: token: %w", &githubapp.RateLimitError{RetryAfter: 10 * time.Minute}), model.SourceReadError, "", ""},
		{"revision not found", fmt.Errorf("%w: %q", ErrRevisionNotFound, "main"), model.SourceReadError, "", `"main"`},
		{"timeout", ErrReadTimeout, model.SourceReadError, "", ""},
		{"502", errors.New("gitcollector: resolve revision: GitHub answered 502"), model.SourceReadError, "", ""},
		{"render", fmt.Errorf("gitcollector: render: %w", errors.New("renderer unreachable")), model.SourceReadError, "", ""},
	} {
		for _, withRead := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/earlier read %v", tc.name, withRead), func(t *testing.T) {
				s := testNewSvc(t, nil)
				run := testStart(t, s, testSrcOf("a"))
				var earlier model.Snapshot
				var before model.SourceStatus
				if withRead {
					earlier = testCompleteRead(t, s, "a", testSHA(1))
					before = run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.State == model.SourceConnected })
					s.clock.Advance(time.Minute)
					if err := s.Refresh(context.Background(), "a"); err != nil {
						t.Fatal(err)
					}
				}
				s.rd.waitCall(t, fakeOpResolve, "a").fail(tc.err)
				if withRead {
					// An earlier read hides two failures; the third is reported.
					wait := testPoll
					var limit *githubapp.RateLimitError
					if errors.As(tc.err, &limit) {
						wait = limit.RetryAfter
					}
					for range 2 {
						s.clock.waitTimer(t, s.clock.Now().Add(wait))
						run.em.none(t)
						s.clock.Advance(wait)
						s.rd.waitCall(t, fakeOpResolve, "a").fail(tc.err)
					}
				}
				st := run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.State == tc.state })
				if st.Reason != tc.reason {
					t.Errorf("Reason = %q, want %q", st.Reason, tc.reason)
				}
				if st.Message != tc.err.Error() || !strings.Contains(st.Message, tc.has) {
					t.Errorf("Message = %q, want %q", st.Message, tc.err.Error())
				}
				if withRead {
					if !reflect.DeepEqual(st.Reads, before.Reads) || !st.LastCompleteRead.Equal(before.LastCompleteRead) {
						t.Errorf("reads changed: %+v / %v, was %+v / %v", st.Reads, st.LastCompleteRead, before.Reads, before.LastCompleteRead)
					}
					got, err := s.GetSnapshot(context.Background(), testKey("a"))
					if err != nil || !reflect.DeepEqual(got, earlier) {
						t.Errorf("GetSnapshot = %v, %v; want the earlier snapshot", got.Digest, err)
					}
				} else {
					if st.Reads != nil || !st.LastCompleteRead.IsZero() {
						t.Errorf("reads = %+v, last %v; want none", st.Reads, st.LastCompleteRead)
					}
					if _, err := s.GetSnapshot(context.Background(), testKey("a")); !errors.Is(err, rpc.ErrNoCompleteRead) {
						t.Errorf("GetSnapshot = %v, want ErrNoCompleteRead", err)
					}
				}

				// A successful read after the error clears it.
				if err := s.Refresh(context.Background(), "a"); err != nil {
					t.Fatal(err)
				}
				s.clock.Advance(time.Hour) // past any backoff
				s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(2))
				fresh := testSnap("a", testSHA(2), s.clock.Now())
				s.rd.waitCall(t, fakeOpReadAt, "a").read(fresh)
				ok := run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.State == model.SourceConnected })
				testWantConnected(t, ok, fresh)
			})
		}
	}
}

func TestStatusProblemSnapshotIsACompleteRead(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	snap := testSnap("a", testSHA(1), s.clock.Now())
	snap.Objects = nil
	snap.Problems = []model.Problem{testSourceProblem(model.ReasonRenderLimit, "too big")}
	s.rd.waitCall(t, fakeOpReadAt, "a").read(snap)
	st := run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.State == model.SourceConnected })
	testWantConnected(t, st, snap)
	got, err := s.GetSnapshot(context.Background(), testKey("a"))
	if err != nil || !reflect.DeepEqual(got, snap) {
		t.Errorf("GetSnapshot = %+v, %v; want the snapshot as is", got, err)
	}
}

func TestStatusUnparsableRepoURL(t *testing.T) {
	s := testNewSvc(t, nil)
	src := testSrcOf("a")
	src.Git.RepoURL = "not a url"
	run := testStart(t, s, src)
	readErr := errors.New("gitcollector: repository URL is not valid")
	s.rd.waitCall(t, fakeOpResolve, "a").fail(readErr)
	st := run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.State != model.SourceConnecting })
	if st.State != model.SourceReadError || st.Message != readErr.Error() {
		t.Errorf("status = %s %q, want read-error with the reader's text", st.State, st.Message)
	}
}

// ---- TestRemoval ----

func TestRemovalCancelsTheBlockedRead(t *testing.T) {
	for _, op := range []string{fakeOpResolve, fakeOpReadAt} {
		t.Run(op, func(t *testing.T) {
			s := testNewSvc(t, func(c *ServiceConfig) { c.Workers = 1 })
			first := testStart(t, s, testSrcOf("a"), testSrcOf("b"))
			var c *fakeCall
			if op == fakeOpResolve {
				c = s.rd.waitCall(t, fakeOpResolve, "a")
			} else {
				s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
				c = s.rd.waitCall(t, fakeOpReadAt, "a")
			}
			first.em.next(t)
			first.em.next(t)

			c.ignoreCancel(t)
			second := testStart(t, s, testSrcOf("b"))
			select {
			case <-c.Ctx.Done():
			case <-time.After(testWait):
				t.Fatal("the removed source's read was not canceled")
			}
			// A reader that answers anyway must not publish anything.
			if op == fakeOpResolve {
				c.resolved(testSHA(1))
			} else {
				c.read(testSnap("a", testSHA(1), s.clock.Now()))
			}
			c.waitReturned(t)
			if _, err := s.GetSnapshot(context.Background(), testKey("a")); !errors.Is(err, rpc.ErrUnknownSource) {
				t.Errorf("GetSnapshot(a) = %v, want ErrUnknownSource", err)
			}
			// The only worker is free again for the next queued source.
			s.rd.waitCall(t, fakeOpResolve, "b")
			if n := s.rd.count(fakeOpReadAt, "a"); op == fakeOpResolve && n != 0 {
				t.Errorf("ReadAt calls for the removed source = %d, want 0", n)
			}
			for _, st := range second.em.drain() {
				if st.Source == "a" {
					t.Errorf("emitted %+v for the removed source", st)
				}
			}
		})
	}
}

func TestRemovalChangedSourceDropsTheOldResult(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("b"))
	s.rd.waitCall(t, fakeOpResolve, "b").resolved(testSHA(1))
	old := s.rd.waitCall(t, fakeOpReadAt, "b")

	old.ignoreCancel(t)
	changed := testSrcOf("b")
	changed.Git.Path = "other"
	second := testStart(t, s, changed)
	select {
	case <-old.Ctx.Done():
	case <-time.After(testWait):
		t.Fatal("the old read was not canceled")
	}
	old.read(testSnap("b", testSHA(1), s.clock.Now()))
	old.waitReturned(t)
	n := s.rd.waitCall(t, fakeOpResolve, "b")
	if n.Src.Git.Path != "other" {
		t.Errorf("Resolve got path %q, want the new definition", n.Src.Git.Path)
	}
	// The new Watch opens with the new definition's bare status and nothing else.
	st := second.em.next(t)
	if st.Source != "b" {
		t.Errorf("opening emit source = %s, want b", st.Source)
	}
	testWantNoReads(t, st)
	second.em.none(t)
	if _, err := s.GetSnapshot(context.Background(), testKey("b")); !errors.Is(err, rpc.ErrNoCompleteRead) {
		t.Errorf("GetSnapshot = %v, want ErrNoCompleteRead (the old result was published)", err)
	}
}

// ---- TestServiceClose ----

func TestServiceCloseCancelsReads(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"), testSrcOf("b"))
	inResolve := s.rd.waitCall(t, fakeOpResolve, "a")
	s.rd.waitCall(t, fakeOpResolve, "b").resolved(testSHA(1))
	inReadAt := s.rd.waitCall(t, fakeOpReadAt, "b")

	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(testWait):
		t.Fatal("Close did not return")
	}
	for _, c := range []*fakeCall{inResolve, inReadAt} {
		select {
		case <-c.Ctx.Done():
		default:
			t.Errorf("%s of %s: ctx is not done after Close", c.Op, c.Source)
		}
	}
	before := len(s.rd.logged())
	s.clock.Advance(time.Hour)
	s.rd.quiet(t)
	if after := len(s.rd.logged()); after != before {
		t.Errorf("%d reader call(s) started after Close", after-before)
	}
}

// With one worker, the new definition's Resolve shows that the old, late answer
// has been dealt with.
func TestRemovalLateAnswerOfTheOldDefinitionIsDropped(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Workers = 1 })
	testStart(t, s, testSrcOf("b"))
	s.rd.waitCall(t, fakeOpResolve, "b").resolved(testSHA(1))
	old := s.rd.waitCall(t, fakeOpReadAt, "b")
	old.ignoreCancel(t)

	changed := testSrcOf("b")
	changed.Git.Path = "other"
	second := testStart(t, s, changed)
	testWantNoReads(t, second.em.next(t))
	select {
	case <-old.Ctx.Done():
	case <-time.After(testWait):
		t.Fatal("the old read was not canceled")
	}
	old.read(testSnap("b", testSHA(1), s.clock.Now()))
	s.rd.waitCall(t, fakeOpResolve, "b")
	if _, err := s.GetSnapshot(context.Background(), testKey("b")); !errors.Is(err, rpc.ErrNoCompleteRead) {
		t.Errorf("GetSnapshot = %v, want ErrNoCompleteRead", err)
	}
	second.em.none(t)
}

func TestRemovalLateAnswerDoesNotReplaceTheNewRead(t *testing.T) {
	s := testNewSvc(t, nil) // 2 workers: the new definition reads while the old call is held
	testStart(t, s, testSrcOf("b"))
	s.rd.waitCall(t, fakeOpResolve, "b").resolved(testSHA(1))
	old := s.rd.waitCall(t, fakeOpReadAt, "b")
	old.ignoreCancel(t)

	changed := testSrcOf("b")
	changed.Git.Path = "other"
	second := testStart(t, s, changed)
	fresh := testCompleteRead(t, s, "b", testSHA(2))
	testWantConnected(t, second.em.nextWhere(t, "b", testIsConnected), fresh)

	old.read(testSnap("b", testSHA(1), s.clock.Now()))
	old.waitReturned(t)
	second.em.none(t)
	got, err := s.GetSnapshot(context.Background(), testKey("b"))
	if err != nil || got.Digest != fresh.Digest {
		t.Errorf("GetSnapshot = %s, %v; want the new definition's %s", got.Digest, err, fresh.Digest)
	}
}

func TestRemovedSourceIsNeverPolledAgain(t *testing.T) {
	s := testNewSvc(t, nil)
	testStart(t, s, testSrcOf("a"), testSrcOf("b"))
	testFirstRead(t, s, "a", testSHA(1))
	testFirstRead(t, s, "b", testSHA(1))
	second := testStart(t, s, testSrcOf("b"))
	second.em.next(t) // the new list is installed
	before := s.rd.count("", "a")
	for range 4 {
		s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
		s.clock.Advance(testPoll)
		s.rd.waitCall(t, fakeOpResolve, "b").resolved(testSHA(1))
		s.rd.quiet(t)
	}
	if n := s.rd.count("", "a"); n != before {
		t.Errorf("%d reader call(s) for the removed source", n-before)
	}
}

func TestRemovedQueuedSourceIsNeverRead(t *testing.T) {
	s := testNewSvc(t, func(c *ServiceConfig) { c.Workers = 1 })
	testStart(t, s, testSrcOf("a"), testSrcOf("b"))
	a := s.rd.waitCall(t, fakeOpResolve, "a") // holds the only worker; b is queued
	second := testStart(t, s, testSrcOf("a"))
	second.em.next(t)
	a.fail(errors.New("stop"))
	s.rd.quiet(t)
	s.clock.waitTimer(t, s.clock.Now().Add(testPoll))
	s.clock.Advance(testPoll)
	s.rd.waitCall(t, fakeOpResolve, "a")
	if n := s.rd.count("", "b"); n != 0 {
		t.Errorf("reader calls for the removed queued source = %d, want 0", n)
	}
}

func TestServiceCloseWaitsForARunningCall(t *testing.T) {
	for _, op := range []string{fakeOpResolve, fakeOpReadAt} {
		t.Run(op, func(t *testing.T) {
			s := testNewSvc(t, nil)
			testStart(t, s, testSrcOf("a"))
			c := s.rd.waitCall(t, fakeOpResolve, "a")
			if op == fakeOpReadAt {
				c.resolved(testSHA(1))
				c = s.rd.waitCall(t, fakeOpReadAt, "a")
			}
			c.ignoreCancel(t)

			done := make(chan struct{})
			go func() { s.Close(); close(done) }()
			select {
			case <-c.Ctx.Done():
			case <-time.After(testWait):
				t.Fatal("Close did not cancel the call")
			}
			select {
			case <-done:
				t.Fatal("Close returned while a reader call was still running")
			case <-time.After(5 * testQuietFor):
			}
			c.fail(context.Canceled)
			select {
			case <-done:
			case <-time.After(testWait):
				t.Fatal("Close did not return after the call returned")
			}
		})
	}
}

func TestStatusErrorToAnotherErrorIsEmitted(t *testing.T) {
	s := testNewSvc(t, nil) // heartbeat 1h: only the change can emit
	run := testStart(t, s, testSrcOf("a"))
	s.rd.waitCall(t, fakeOpResolve, "a").fail(errors.New("gitcollector: first failure"))
	run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.Message == "gitcollector: first failure" })
	if err := s.Refresh(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	s.rd.waitCall(t, fakeOpResolve, "a").fail(errors.New("gitcollector: second failure"))
	st := run.em.next(t)
	if st.State != model.SourceReadError || st.Message != "gitcollector: second failure" {
		t.Errorf("status = %s %q, want read-error with the second text", st.State, st.Message)
	}
}
