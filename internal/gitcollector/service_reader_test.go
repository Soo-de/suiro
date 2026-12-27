package gitcollector

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/githubapp"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
)

// testRealEnv runs a Service over the real Reader and the fake GitHub, with
// the Reader reading time from the service's scheduling clock.
type testRealEnv struct {
	*testSvc
	env *testEnv
	run *testRun
}

func testNewRealEnv(t *testing.T) *testRealEnv {
	t.Helper()
	e := testNewEnv(t, testApp())
	e.renderer.result = rpc.RenderResult{Objects: []model.Object{testObject("a")}}
	svc := testNewSvc(t, func(c *ServiceConfig) {
		e.cfg.Now = c.Clock.Now
		c.Reader = e.reader()
	})
	return &testRealEnv{testSvc: svc, env: e}
}

// start watches the demo source and waits until it is connected.
func (r *testRealEnv) start(t *testing.T) model.SourceStatus {
	t.Helper()
	r.run = testStart(t, r.testSvc, testSource("app"))
	return r.run.em.nextWhere(t, testSourceID, testIsConnected)
}

func (r *testRealEnv) requests(endpoint string) int { return len(r.env.gh.requestsTo(endpoint)) }

// failed waits for a status that is not connecting or connected.
func (r *testRealEnv) failed(t *testing.T) model.SourceStatus {
	t.Helper()
	return r.run.em.nextWhere(t, testSourceID, func(st model.SourceStatus) bool {
		return st.State == model.SourceAccessError || st.State == model.SourceReadError
	})
}

func TestServiceWithReaderWatchConnects(t *testing.T) {
	r := testNewRealEnv(t)
	st := r.start(t)
	snap, err := r.GetSnapshot(context.Background(), testKey(testSourceID))
	if err != nil {
		t.Fatal(err)
	}
	if snap.Revision != testSHA(1) {
		t.Errorf("Revision = %s, want %s", snap.Revision, testSHA(1))
	}
	want, err := model.ComputeDigest(snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Reads) != 1 || st.Reads[0].Digest != want || st.Reads[0].Revision != testSHA(1) {
		t.Errorf("Reads = %+v, want digest %s", st.Reads, want)
	}
}

func TestServiceWithReaderPollOnTheSameCommit(t *testing.T) {
	r := testNewRealEnv(t)
	r.start(t)
	r.clock.waitTimer(t, r.clock.Now().Add(testPoll))
	r.clock.Advance(testPoll)
	testEventually(t, "the poll's commits request", func() bool { return r.requests(fakeEndpointCommits) == 2 })
	time.Sleep(testQuietFor)
	if tree, tarball, rend := r.requests(fakeEndpointTree), r.requests(fakeEndpointTarball), len(r.env.renderer.requests()); tree != 1 || tarball != 1 || rend != 1 {
		t.Errorf("tree %d, tarball %d, renderer %d requests; want 1 each", tree, tarball, rend)
	}
}

func TestServiceWithReaderRefreshReadsInFull(t *testing.T) {
	r := testNewRealEnv(t)
	r.start(t)
	if err := r.Refresh(context.Background(), testSourceID); err != nil {
		t.Fatal(err)
	}
	testEventually(t, "a full second read", func() bool {
		return r.requests(fakeEndpointTree) == 2 && r.requests(fakeEndpointTarball) == 2 && len(r.env.renderer.requests()) == 2
	})
}

func TestServiceWithReaderAccessErrors(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(r *testRealEnv)
	}{
		{"suspended installation", func(r *testRealEnv) { r.env.tokens.err = githubapp.ErrSuspended }},
		{"403 not accessible by integration", func(r *testRealEnv) {
			r.env.gh.reply(fakeEndpointCommits, fakeReply{
				Status: http.StatusForbidden,
				Header: http.Header{"X-Ratelimit-Remaining": {"4999"}},
				Body:   `{"message":"Resource not accessible by integration"}`,
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testNewRealEnv(t)
			tc.setup(r)
			r.run = testStart(t, r.testSvc, testSource("app"))
			st := r.failed(t)
			if st.State != model.SourceAccessError || st.Reason != model.ReasonAccessDenied || st.Message == "" {
				t.Errorf("status = %s %q %q, want access-error with access-denied", st.State, st.Reason, st.Message)
			}
			testNoLeak(t, errors.New(st.Message))
		})
	}
}

func TestServiceWithReaderRateLimitWaits(t *testing.T) {
	r := testNewRealEnv(t)
	r.env.gh.reply(fakeEndpointCommits, fakeReply{Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"600"}}})
	r.run = testStart(t, r.testSvc, testSource("app"))
	st := r.failed(t)
	if st.State != model.SourceReadError || st.Reason != "" {
		t.Errorf("status = %s %q, want read-error with no reason", st.State, st.Reason)
	}
	if n := r.requests(fakeEndpointCommits); n != 1 {
		t.Fatalf("commits requests = %d, want 1", n)
	}
	r.clock.waitTimer(t, r.clock.Now().Add(10*time.Minute))
	for range 3 {
		r.clock.Advance(testPoll)
		time.Sleep(testQuietFor)
	}
	r.clock.Advance(time.Minute - time.Second) // 9m59s
	time.Sleep(testQuietFor)
	if n := r.requests(fakeEndpointCommits); n != 1 {
		t.Fatalf("commits requests before the end of the wait = %d, want 1", n)
	}
	r.clock.Advance(time.Second)
	testEventually(t, "the request after the wait", func() bool { return r.requests(fakeEndpointCommits) == 2 })
}

func TestServiceWithReaderRevisionNotFound(t *testing.T) {
	r := testNewRealEnv(t)
	r.env.gh.reply(fakeEndpointCommits, fakeReply{Status: http.StatusNotFound}, fakeReply{Status: http.StatusNotFound})
	r.run = testStart(t, r.testSvc, testSource("app"))
	st := r.failed(t)
	if st.State != model.SourceReadError || !strings.Contains(st.Message, `"main"`) {
		t.Errorf("status = %s %q, want read-error naming \"main\"", st.State, st.Message)
	}
}

func TestServiceWithReaderRendererErrorKeepsTheEarlierRead(t *testing.T) {
	r := testNewRealEnv(t)
	connected := r.start(t)
	r.env.renderer.mu.Lock()
	r.env.renderer.err = errors.New("renderer unreachable")
	r.env.renderer.mu.Unlock()
	for i := range 3 { // the third failure in a row is reported
		r.clock.Advance(time.Second) // a poll deadline of its own
		if err := r.Refresh(context.Background(), testSourceID); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			r.clock.waitTimer(t, r.clock.Now().Add(testPoll))
			r.run.em.none(t)
		}
	}
	st := r.failed(t)
	if st.State != model.SourceReadError {
		t.Errorf("state = %s, want read-error", st.State)
	}
	if len(st.Reads) != 1 || st.Reads[0].Digest != connected.Reads[0].Digest {
		t.Errorf("Reads = %+v, want the earlier read", st.Reads)
	}
	snap, err := r.GetSnapshot(context.Background(), testKey(testSourceID))
	if err != nil || snap.Digest != connected.Reads[0].Digest {
		t.Errorf("GetSnapshot = %s, %v; want the earlier snapshot", snap.Digest, err)
	}
}
