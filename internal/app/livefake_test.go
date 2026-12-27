package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Soo-de/suiro/internal/core"
	"github.com/Soo-de/suiro/internal/core/adapter/k8s"
	"github.com/Soo-de/suiro/internal/core/sets"
	"github.com/Soo-de/suiro/internal/inputs"
	"github.com/Soo-de/suiro/internal/model"
	"github.com/Soo-de/suiro/internal/rpc"
	"github.com/Soo-de/suiro/internal/store"
	"github.com/Soo-de/suiro/internal/testutil"
)

// testLiveWait bounds every wait for something that must happen.
const testLiveWait = 5 * time.Second

// testLiveRegistrations declares environment "lab" with one plain-render git
// application "api" of team "payments"; its source is "lab/payments/api". path is
// where in the repository it reads.
func testLiveRegistrations(path string) string {
	return fmt.Sprintf(`apiVersion: suiro/v1
kind: Registrations
environments:
  - name: "lab"
applications:
  - name: "api"
    team: "payments"
    environment: "lab"
    source: {repoURL: "https://github.com/acme/payments", path: %q, targetRevision: main, render: plain}
    destination: {namespace: "payments"}
`, path)
}

// testLiveWriteFile writes data into a new file of the test's temporary
// directory and returns its path.
func testLiveWriteFile(t *testing.T, name, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// fakeLiveSnapshot is a complete read of source "lab/payments/api": two
// Deployments, which give the analysis paths between them.
func fakeLiveSnapshot(t *testing.T) model.Snapshot {
	t.Helper()
	return testutil.Snapshot(t, model.ReadKey{Source: "lab/payments/api"}, "api.yaml", testAPIManifests)
}

// fakeLiveAnalyzer is the real analyzer over limits.
func fakeLiveAnalyzer(t testing.TB, l model.Limits) core.Analyzer {
	t.Helper()
	an, err := core.NewAnalyzer([]core.Adapter{k8s.New(), k8s.NewCluster()}, sets.NewIntervalSpace, core.Options{Limits: l})
	if err != nil {
		t.Fatalf("NewAnalyzer: %v", err)
	}
	return an
}

// fakeLiveWatch is one Watch call of a fakeLiveCollector.
type fakeLiveWatch struct {
	sources []model.Source
	emit    func(model.SourceStatus)
}

// fakeLiveCollector is an in-process rpc.Collector. Its Watch calls are
// handed to the test, which emits statuses through them.
type fakeLiveCollector struct {
	watches chan fakeLiveWatch
	// hold, when set, keeps Watch from returning after its context is done
	// until it is closed.
	hold chan struct{}

	mu    sync.Mutex
	snaps map[model.SourceID]model.Snapshot
}

var _ rpc.Collector = (*fakeLiveCollector)(nil)

func fakeLiveNewCollector() *fakeLiveCollector {
	return &fakeLiveCollector{watches: make(chan fakeLiveWatch, 100), snaps: map[model.SourceID]model.Snapshot{}}
}

func (c *fakeLiveCollector) Watch(ctx context.Context, sources []model.Source, emit func(model.SourceStatus)) error {
	c.watches <- fakeLiveWatch{sources: slices.Clone(sources), emit: emit}
	<-ctx.Done()
	if c.hold != nil {
		<-c.hold
	}
	return ctx.Err()
}

func (c *fakeLiveCollector) GetSnapshot(_ context.Context, key model.ReadKey) (model.Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.snaps[key.Source]; ok && key.PullRequest == 0 {
		return s, nil
	}
	return model.Snapshot{}, rpc.ErrNoCompleteRead
}

func (c *fakeLiveCollector) Refresh(context.Context, model.SourceID) error { return nil }

// nextWatch returns the next Watch call.
func (c *fakeLiveCollector) nextWatch(t *testing.T) fakeLiveWatch {
	t.Helper()
	select {
	case w := <-c.watches:
		return w
	case <-time.After(testLiveWait):
		t.Fatal("timed out waiting for a Watch call")
		panic("unreachable")
	}
}

// publish serves s and emits a connected status that announces it.
func (c *fakeLiveCollector) publish(w fakeLiveWatch, s model.Snapshot) {
	c.mu.Lock()
	c.snaps[s.Key.Source] = s
	c.mu.Unlock()
	w.emit(model.SourceStatus{
		Source: s.Key.Source,
		State:  model.SourceConnected,
		Reads:  []model.ReadVersion{{Digest: s.Digest, CompletedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}},
	})
}

// fakeLiveClock is an inputs.Clock that fires only when the test says. Every
// requested wait is kept, by duration, until fire takes it.
type fakeLiveClock struct {
	asked chan struct{} // cap 1; a wait was requested since the last receive

	mu      sync.Mutex
	pending map[time.Duration][]chan time.Time
	seen    map[time.Duration]int
}

var _ inputs.Clock = (*fakeLiveClock)(nil)

func fakeLiveNewClock() *fakeLiveClock {
	return &fakeLiveClock{
		asked:   make(chan struct{}, 1),
		pending: map[time.Duration][]chan time.Time{},
		seen:    map[time.Duration]int{},
	}
}

func (c *fakeLiveClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.mu.Lock()
	c.pending[d] = append(c.pending[d], ch)
	c.seen[d]++
	c.mu.Unlock()
	select {
	case c.asked <- struct{}{}:
	default:
	}
	return ch
}

// requests returns how many waits of d have been requested so far.
func (c *fakeLiveClock) requests(d time.Duration) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen[d]
}

// fire releases every wait of d requested and not yet released.
func (c *fakeLiveClock) fire(d time.Duration) {
	c.mu.Lock()
	chans := c.pending[d]
	delete(c.pending, d)
	c.mu.Unlock()
	for _, ch := range chans {
		ch <- time.Time{}
	}
}

// fireUntil releases the waits of d each time a new wait is requested, and
// otherwise every 10ms, until cond holds. The quiet period and the
// registrations reload share one duration, so both are released.
func (c *fakeLiveClock) fireUntil(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.After(testLiveWait)
	for {
		c.fire(d)
		if cond() {
			return
		}
		select {
		case <-c.asked:
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// fakeLiveGet requests url and returns the status, header and body.
func fakeLiveGet(t *testing.T, client *http.Client, url string) (int, http.Header, []byte) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	return resp.StatusCode, resp.Header, body
}

// fakeLiveAnalyses wraps an AnalysisStore. A set error makes Analyses fail:
// baselineErr the call with Completed, attemptErr the one without. none makes
// every page empty.
type fakeLiveAnalyses struct {
	store.AnalysisStore

	baselineErr error
	attemptErr  error
	none        bool
}

func (s fakeLiveAnalyses) Analyses(ctx context.Context, f store.AnalysisFilter, before model.AnalysisID,
	limit int,
) (store.AnalysisPage, error) {
	err := s.attemptErr
	if f.Completed {
		err = s.baselineErr
	}
	if err != nil {
		return store.AnalysisPage{}, err
	}
	if s.none {
		return store.AnalysisPage{}, nil
	}
	return s.AnalysisStore.Analyses(ctx, f, before, limit)
}

// fakeLiveExplainer is a core.Analyzer whose Explain is explain.
type fakeLiveExplainer struct {
	core.Analyzer
	explain func(context.Context, model.Bundle, model.PathKey) (model.PathDetail, error)
}

func (a fakeLiveExplainer) Explain(ctx context.Context, b model.Bundle, k model.PathKey) (model.PathDetail, error) {
	return a.explain(ctx, b, k)
}
