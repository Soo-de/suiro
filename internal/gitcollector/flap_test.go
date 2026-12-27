package gitcollector

// A source with a complete read reports a read error only on the third failed
// read in a row; one without reports its first.

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// testFlap is source "a" with one complete read and its next poll armed.
type testFlap struct {
	*testSvc
	run    *testRun
	snap   model.Snapshot
	before model.SourceStatus
}

func testNewFlap(t *testing.T) *testFlap {
	t.Helper()
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	snap, _ := testFirstRead(t, s, "a", testSHA(1))
	before := run.em.nextWhere(t, "a", testIsConnected)
	return &testFlap{testSvc: s, run: run, snap: snap, before: before}
}

// armed waits until the next poll is scheduled, which shows the attempt is over.
func (f *testFlap) armed(t *testing.T) {
	t.Helper()
	f.clock.waitTimer(t, f.clock.Now().Add(testPoll))
}

// resolveCall fires the armed poll and returns its Resolve.
func (f *testFlap) resolveCall(t *testing.T) *fakeCall {
	t.Helper()
	f.clock.Advance(testPoll)
	return f.rd.waitCall(t, fakeOpResolve, "a")
}

// refreshCall starts a Refresh. The clock moves first, so the poll armed after
// the attempt has a deadline of its own.
func (f *testFlap) refreshCall(t *testing.T) *fakeCall {
	t.Helper()
	f.clock.Advance(time.Second)
	if err := f.Refresh(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	return f.rd.waitCall(t, fakeOpResolve, "a")
}

// The four ways one read attempt can fail.
func testPollResolveFails(t *testing.T, f *testFlap, err error) {
	t.Helper()
	f.resolveCall(t).fail(err)
}

func testPollReadAtFails(t *testing.T, f *testFlap, err error) {
	t.Helper()
	f.resolveCall(t).resolved(testSHA(9))
	f.rd.waitCall(t, fakeOpReadAt, "a").fail(err)
}

func testRefreshResolveFails(t *testing.T, f *testFlap, err error) {
	t.Helper()
	f.refreshCall(t).fail(err)
}

func testRefreshReadAtFails(t *testing.T, f *testFlap, err error) {
	t.Helper()
	f.refreshCall(t).resolved(testSHA(1))
	f.rd.waitCall(t, fakeOpReadAt, "a").fail(err)
}

// unreported checks that the attempt just answered changed nothing.
func (f *testFlap) unreported(t *testing.T) {
	t.Helper()
	f.armed(t)
	f.run.em.none(t)
	got, err := f.GetSnapshot(context.Background(), testKey("a"))
	if err != nil || !reflect.DeepEqual(got, f.snap) {
		t.Fatalf("GetSnapshot = %s, %v; want the earlier snapshot", got.Digest, err)
	}
}

// reported checks that the next status is err's, over the reads of before.
func (f *testFlap) reported(t *testing.T, state model.SourceState, reason model.ReasonCode, err error) {
	t.Helper()
	st := f.run.em.nextFor(t, "a")
	if st.State != state || st.Reason != reason || st.Message != err.Error() {
		t.Errorf("status = %s/%q/%q, want %s/%q/%q", st.State, st.Reason, st.Message, state, reason, err)
	}
	if !reflect.DeepEqual(st.Reads, f.before.Reads) || !st.LastCompleteRead.Equal(f.before.LastCompleteRead) {
		t.Errorf("reads = %+v / %v, want %+v / %v", st.Reads, st.LastCompleteRead, f.before.Reads, f.before.LastCompleteRead)
	}
}

// twoUnreported fails two polls and checks that neither shows.
func (f *testFlap) twoUnreported(t *testing.T) {
	t.Helper()
	for _, msg := range []string{"gitcollector: one", "gitcollector: two"} {
		testPollResolveFails(t, f, errors.New(msg))
		f.unreported(t)
	}
}

func TestFlapThirdFailureIsReportedWithItsOwnError(t *testing.T) {
	f := testNewFlap(t)
	// Three kinds of error: only the third shows.
	testPollResolveFails(t, f, ErrAccessDenied)
	f.unreported(t)
	testPollResolveFails(t, f, ErrReadTimeout)
	f.unreported(t)
	third := errors.New("gitcollector: third")
	testPollResolveFails(t, f, third)
	f.reported(t, model.SourceReadError, "", third)
	f.armed(t)

	testPollResolveFails(t, f, githubapp.ErrSuspended)
	f.reported(t, model.SourceAccessError, model.ReasonAccessDenied, githubapp.ErrSuspended)
	f.armed(t)
	fifth := errors.New("gitcollector: fifth")
	testPollResolveFails(t, f, fifth)
	f.reported(t, model.SourceReadError, "", fifth)
}

func TestFlapHeartbeatRepeatsTheUnchangedStatus(t *testing.T) {
	// Polls fail at 3 and 6 minutes; the heartbeat at 7 comes before the next.
	s := testNewSvc(t, func(c *ServiceConfig) { c.Heartbeat = 7 * time.Minute })
	run, _ := testStartHB(t, s, testSrcOf("a"))
	snap, _ := testFirstRead(t, s, "a", testSHA(1))
	before := run.em.nextWhere(t, "a", testIsConnected)
	f := &testFlap{testSvc: s, run: run, snap: snap, before: before}
	f.twoUnreported(t)
	s.clock.Advance(time.Minute)
	testWantConnected(t, run.em.nextFor(t, "a"), snap)
}

func TestFlapAPublishedReadResetsTheCount(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reported bool
	}{{"after two failures", false}, {"after a reported error", true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := testNewFlap(t)
			f.twoUnreported(t)
			if tc.reported {
				third := errors.New("gitcollector: third")
				testPollResolveFails(t, f, third)
				f.reported(t, model.SourceReadError, "", third)
				f.armed(t)
			}
			f.resolveCall(t).resolved(testSHA(2))
			c := f.rd.waitCall(t, fakeOpReadAt, "a")
			f.snap = testSnap("a", testSHA(2), f.clock.Now())
			c.read(f.snap)
			f.before = f.run.em.nextWhere(t, "a", func(st model.SourceStatus) bool {
				return st.State == model.SourceConnected && len(st.Reads) == 1 && st.Reads[0].Revision == testSHA(2)
			})
			testWantConnected(t, f.before, f.snap)
			f.armed(t)

			f.twoUnreported(t)
			again := errors.New("gitcollector: again")
			testPollResolveFails(t, f, again)
			f.reported(t, model.SourceReadError, "", again)
		})
	}
}

func TestFlapAPollOnTheStoredRevisionResetsTheCount(t *testing.T) {
	for name, fail := range map[string]func(*testing.T, *testFlap, error){
		"resolve failures": testPollResolveFails,
		"readat failures":  testPollReadAtFails,
	} {
		t.Run(name, func(t *testing.T) {
			f := testNewFlap(t)
			for range 2 {
				for range 2 {
					fail(t, f, errors.New("gitcollector: flaky"))
					f.unreported(t)
				}
				f.resolveCall(t).resolved(testSHA(1))
				f.unreported(t)
				f.rd.quiet(t)
			}
		})
	}
}

func TestFlapEveryKindOfAttemptCountsTogether(t *testing.T) {
	type attempt = func(*testing.T, *testFlap, error)
	for name, attempts := range map[string][3]attempt{
		"resolve, readat, resolve":  {testPollResolveFails, testPollReadAtFails, testPollResolveFails},
		"resolve, resolve, readat":  {testPollResolveFails, testPollResolveFails, testPollReadAtFails},
		"poll, refresh, poll":       {testPollResolveFails, testRefreshReadAtFails, testPollResolveFails},
		"refresh, refresh, poll":    {testRefreshResolveFails, testRefreshReadAtFails, testPollResolveFails},
		"poll, poll, refresh":       {testPollReadAtFails, testPollResolveFails, testRefreshResolveFails},
		"refresh, refresh, refresh": {testRefreshReadAtFails, testRefreshReadAtFails, testRefreshReadAtFails},
	} {
		t.Run(name, func(t *testing.T) {
			f := testNewFlap(t)
			for _, fail := range attempts[:2] {
				fail(t, f, errors.New("gitcollector: flaky"))
				f.unreported(t)
			}
			third := errors.New("gitcollector: third")
			attempts[2](t, f, third)
			f.reported(t, model.SourceReadError, "", third)
		})
	}
}

func TestFlapNeverReadReportsTheFirstFailure(t *testing.T) {
	s := testNewSvc(t, nil)
	run := testStart(t, s, testSrcOf("a"))
	s.rd.waitCall(t, fakeOpResolve, "a").resolved(testSHA(1))
	s.rd.waitCall(t, fakeOpReadAt, "a").fail(errors.New("gitcollector: render: boom"))
	st := run.em.nextWhere(t, "a", func(st model.SourceStatus) bool { return st.State != model.SourceConnecting })
	if st.State != model.SourceReadError || st.Message != "gitcollector: render: boom" || st.Reads != nil {
		t.Errorf("status = %+v, want the first failure with no read", st)
	}
}

func TestFlapUnchangedDefinitionKeepsTheCount(t *testing.T) {
	f := testNewFlap(t)
	f.twoUnreported(t)
	f.run = testStart(t, f.testSvc, testSrcOf("a"))
	testWantConnected(t, f.run.em.next(t), f.snap)
	third := errors.New("gitcollector: third")
	testPollResolveFails(t, f, third)
	f.reported(t, model.SourceReadError, "", third)
}

func TestFlapChangedOrRemovedSourceDropsTheCount(t *testing.T) {
	changed := testSrcOf("a")
	changed.Git.Path = "other"
	for _, tc := range []struct {
		name      string
		lists     [][]model.Source
		readAgain bool
	}{
		{"changed definition, first failure", [][]model.Source{{changed}}, false},
		{"changed definition, read again", [][]model.Source{{changed}}, true},
		{"removed and added, first failure", [][]model.Source{{}, {testSrcOf("a")}}, false},
		{"removed and added, read again", [][]model.Source{{}, {testSrcOf("a")}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := testNewFlap(t)
			f.twoUnreported(t)
			for _, list := range tc.lists {
				f.run = testStart(t, f.testSvc, list...)
				if len(list) > 0 {
					testWantNoReads(t, f.run.em.next(t))
					continue
				}
				// An empty list emits nothing; wait until it is in place.
				testEventually(t, "the removal", func() bool {
					_, err := f.GetSnapshot(context.Background(), testKey("a"))
					return errors.Is(err, rpc.ErrUnknownSource)
				})
			}
			if !tc.readAgain {
				f.rd.waitCall(t, fakeOpResolve, "a").fail(errors.New("gitcollector: new"))
				st := f.run.em.next(t)
				if st.State != model.SourceReadError || st.Message != "gitcollector: new" {
					t.Errorf("status = %s %q, want the first failure reported", st.State, st.Message)
				}
				return
			}
			f.snap = testCompleteRead(t, f.testSvc, "a", testSHA(2))
			f.before = f.run.em.nextWhere(t, "a", testIsConnected)
			f.armed(t)
			f.twoUnreported(t)
		})
	}
}

func TestFlapUnreportedRateLimitPausesTheAccount(t *testing.T) {
	for _, op := range []string{fakeOpResolve, fakeOpReadAt} {
		t.Run(op, func(t *testing.T) {
			// One worker: the second call cannot start before the first is dealt with.
			s := testNewSvc(t, func(c *ServiceConfig) { c.Workers = 1 })
			run := testStart(t, s, testSrcOf("a"), testSrcOf("b"))
			testFirstRead(t, s, "a", testSHA(1))
			testFirstRead(t, s, "b", testSHA(1))
			run.em.nextWhere(t, "b", testIsConnected)
			run.em.drain()

			s.clock.Advance(testPoll)
			first := s.rd.waitAny(t)
			end := s.clock.Now().Add(10 * time.Minute)
			if op == fakeOpReadAt {
				first.resolved(testSHA(2))
				first = s.rd.waitCall(t, fakeOpReadAt, first.Source)
			}
			first.fail(testRateLimited(10 * time.Minute))
			s.rd.quiet(t)
			run.em.none(t)
			if err := s.Refresh(context.Background(), first.Source); err != nil {
				t.Fatal(err)
			}
			testQuietUntil(t, s, end)
			s.rd.waitAny(t).fail(errors.New("stop"))
			s.rd.waitAny(t)
		})
	}
}

// An attempt put off by another source's rate limit is neither a failure nor a
// success: the next real failure is still the third.
func TestFlapAPutOffAttemptDoesNotCount(t *testing.T) {
	for _, tc := range []struct {
		name    string
		midRead bool
	}{{"not started", false}, {"stopped after resolve", true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := testNewFlap(t)
			f.twoUnreported(t)
			var held *fakeCall
			if tc.midRead {
				held = f.resolveCall(t)
			}
			// b is new, on a's account, and is rate-limited at once.
			f.run = testStart(t, f.testSvc, testSrcOf("a"), testSrcOf("b"))
			end := f.clock.Now().Add(10 * time.Minute)
			f.rd.waitCall(t, fakeOpResolve, "b").fail(testRateLimited(10 * time.Minute))
			f.run.em.nextWhere(t, "b", testIsReadError)
			if tc.midRead {
				held.resolved(testSHA(2))
			} else {
				f.clock.Advance(testPoll) // a's poll comes due during the pause
			}
			f.rd.quiet(t)
			f.run.em.none(t)

			testQuietUntil(t, f.testSvc, end)
			third := errors.New("gitcollector: third")
			f.rd.waitCall(t, fakeOpResolve, "a").fail(third)
			f.reported(t, model.SourceReadError, "", third)
		})
	}
}
